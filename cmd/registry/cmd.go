// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"go.uber.org/zap"

	"github.com/tacplus-dev/tacplus/pkg/protosrc"
	"github.com/tacplus-dev/tacplus/pkg/registry"
	"github.com/tacplus-dev/tacplus/pkg/runner"
)

var (
	protoDir           string
	registerKind       string
	registerContract   string
	registerVisibility string
	registerTenant     bool
	registerProject    bool
	registerProduct    string
	registerFleetBuilt string
)

var rootCmd = &cobra.Command{
	Use:   "registry",
	Short: "Update the service/vservice registry from proto definitions",
	Long: `Scan proto files for (spec.service) and (spec.vservice) declarations
and update registry.yaml with stable ID assignments.

Run this before tagging the proto repo to ensure all services and vservices
have stable, non-overlapping field IDs in the unified registry.

When registry.yaml names its authorities with "registries: [<git URL or path>, ...]",
it is a lock: the authorities are unioned (a name or id in two of them is an
error) and ids are synced from the union, never allocated here. A declared
service missing from every authority is an error naming the registration step
(see "tacplus registry register").`,
	RunE: runRegistry,
}

var registerCmd = &cobra.Command{
	Use:   "register NAME",
	Short: "Register a service or vservice in an authority registry",
	Long: `Add NAME to the authority in --proto-dir (a checkout of a registry repo
whose registry.yaml declares "scope: global" or "scope: private") and allocate
it the next id in that scope's range: global 101-1023, private 1024-2047. The
legacy range 1-99 is frozen. --contract is the home of NAME's proto; it may be
any repo, public or not. Commit the change and merge it; consumers then sync
their locks with "tacplus registry".

--tenant-slice / --project-slice register NAME's field in the generated
TenantConfig / ProjectConfig, which a service that declares a tenant- or
project-scope (spec.config_slice) needs: a build never assigns one. For a
service already registered, give only the slice flag(s); for a new one, give
--contract too and the id and the field(s) are registered together. Global
fields start at 1, private ones at 1024.

--product names the fleet product NAME's code belongs to, the same name its
proto's (spec.service).product declares; the fleet build checks they agree.
For a service already registered, give only --product.

--fleet-built records why every fleet builds NAME against its merged protos.
For a service already registered, give only --fleet-built WHY.`,
	Args: cobra.ExactArgs(1),
	RunE: runRegister,
}

func init() {
	rootCmd.PersistentFlags().StringVar(&protoDir, "proto-dir", ".", "Directory containing proto files (for register: the global registry checkout)")
	registerCmd.Flags().StringVar(&registerKind, "kind", "service", "service | vservice")
	registerCmd.Flags().StringVar(&registerContract, "contract", "", "git URL of the repo that holds NAME's proto (required)")
	registerCmd.Flags().StringVar(&registerVisibility, "visibility", registry.VisibilityPrivate, "public | private: a note on who the contract is for")
	registerCmd.Flags().BoolVar(&registerTenant, "tenant-slice", false, "register NAME's TenantConfig field (its tenant-scope config_slice)")
	registerCmd.Flags().BoolVar(&registerProject, "project-slice", false, "register NAME's ProjectConfig field (its project-scope config_slice)")
	registerCmd.Flags().StringVar(&registerProduct, "product", "", "the fleet product NAME's code belongs to, as its proto's (spec.service).product")
	registerCmd.Flags().StringVar(&registerFleetBuilt, "fleet-built", "", "why every fleet builds NAME against its merged protos")
	rootCmd.AddCommand(registerCmd)
}

func runRegister(cmd *cobra.Command, args []string) error {
	reg, err := registry.Load(protoDir)
	if err != nil {
		return fmt.Errorf("loading registry: %w", err)
	}
	name := args[0]
	var slices []string
	if registerTenant {
		slices = append(slices, registry.SliceTenant)
	}
	if registerProject {
		slices = append(slices, registry.SliceProject)
	}
	if len(slices) > 0 && registerKind != "service" {
		return fmt.Errorf("register: a config slice belongs to a service, not a %s", registerKind)
	}
	if registerProduct != "" && registerKind != "service" {
		return fmt.Errorf("register: a product's code is a service, not a %s", registerKind)
	}
	setFleetBuilt := cmd.Flags().Changed("fleet-built")
	if setFleetBuilt && registerKind != "service" {
		return fmt.Errorf("register: --fleet-built applies only to a service, not a %s", registerKind)
	}
	// Updating a registered service needs no contract. Register a new name first.
	var lines []string
	if _, known := reg.ServiceEntry(name); (len(slices) == 0 && registerProduct == "" && !setFleetBuilt) || !known {
		id, err := reg.Register(registerKind, name, registerContract, registerVisibility)
		if err != nil {
			return err
		}
		lines = append(lines, fmt.Sprintf("%s %s = %d", registerKind, name, id))
	}
	if registerProduct != "" {
		if err := reg.SetProduct(name, registerProduct); err != nil {
			return err
		}
		lines = append(lines, fmt.Sprintf("%s product = %s", name, registerProduct))
	}
	if setFleetBuilt {
		if err := reg.SetFleetBuilt(name, registerFleetBuilt); err != nil {
			return err
		}
		lines = append(lines, fmt.Sprintf("%s fleet_built = %s", name, strings.TrimSpace(registerFleetBuilt)))
	}
	for _, kind := range slices {
		field, err := reg.RegisterSlice(name, kind)
		if err != nil {
			return err
		}
		lines = append(lines, fmt.Sprintf("%s %s_slice_field = %d", name, kind, field))
	}
	if err := reg.Save(); err != nil {
		return fmt.Errorf("saving registry: %w", err)
	}
	for _, l := range lines {
		fmt.Fprintln(cmd.OutOrStdout(), l)
	}
	return nil
}

// GetCmd returns the registry command for use as a subcommand.
func GetCmd() *cobra.Command {
	return rootCmd
}

func runRegistry(cmd *cobra.Command, args []string) error {
	reg, err := registry.Load(protoDir)
	if err != nil {
		return fmt.Errorf("loading registry: %w", err)
	}

	// Discover declarations anywhere in the tree, the way generation does — a
	// service outside services/ must still be assigned an ID. A proto that
	// imports its dependencies' protos (tacplus.yaml depends) is scanned with
	// them present, the way it is generated.
	scanDir, scanCleanup, err := runner.ProtoDirWithDepends(protoDir)
	if err != nil {
		return err
	}
	defer scanCleanup()
	serviceNames, vserviceNames, err := registry.ScanRegistryNames(scanDir)
	if err != nil {
		return fmt.Errorf("scanning proto declarations: %w", err)
	}
	// Only this tree's own declarations are registered or synced; a
	// dependency's names are its own repo's business.
	serviceNames, vserviceNames = runner.OwnDeclarations(protoDir, serviceNames, vserviceNames)
	if reg.IsLock() {
		return syncLock(reg, serviceNames, vserviceNames)
	}
	for _, name := range serviceNames {
		zap.L().Debug("found service declaration", zap.String("name", name))
		if _, err := reg.ServiceID(name); err != nil {
			return fmt.Errorf("assigning service %q: %w", name, err)
		}
	}
	for _, name := range vserviceNames {
		zap.L().Debug("found vservice declaration", zap.String("name", name))
		if _, err := reg.VServiceFieldID(name); err != nil {
			return fmt.Errorf("assigning vservice %q: %w", name, err)
		}
	}

	if err := reg.Save(); err != nil {
		return fmt.Errorf("saving registry: %w", err)
	}

	// Print summary.
	fmt.Printf("Services (%d):\n", len(reg.Services))
	for _, s := range reg.Services {
		fmt.Printf("  %-20s = %d\n", s.Name, s.ID)
	}
	if len(reg.VServices) > 0 {
		fmt.Printf("VServices (%d):\n", len(reg.VServices))
		for _, vs := range reg.VServices {
			fmt.Printf("  %-20s = %d\n", vs.Name, vs.FieldID)
		}
	}

	return nil
}

// syncLock brings a lock up to date with the union of its authorities. The
// lock is saved even when some names are unregistered, so after registering
// them one re-run finishes the job.
func syncLock(lock *registry.Registry, serviceNames, vserviceNames []string) error {
	union, cleanup, err := registry.LoadAuthorities(lock.Registries, resolveRegistry)
	if err != nil {
		return err
	}
	defer cleanup()
	syncErr := lock.SyncFromGlobal(union, serviceNames, vserviceNames)
	if err := lock.Save(); err != nil {
		return fmt.Errorf("saving registry lock: %w", err)
	}
	if syncErr != nil {
		return syncErr
	}
	fmt.Printf("Lock in sync with %s\n", strings.Join(lock.Registries, ", "))
	for _, s := range lock.Services {
		fmt.Printf("  %-20s = %d\n", s.Name, s.ID)
	}
	for _, vs := range lock.VServices {
		fmt.Printf("  %-20s = %d (vservice)\n", vs.Name, vs.FieldID)
	}
	return nil
}

// resolveRegistry fetches a registry reference (git URL or local path) at its
// default branch: an authority is append-only, so HEAD is the right version.
func resolveRegistry(ref string) (string, func(), error) {
	res, err := protosrc.Resolve(ref, "latest")
	if err != nil {
		return "", nil, err
	}
	return res.Dir, res.Cleanup, nil
}
