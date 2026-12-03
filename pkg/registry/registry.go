// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

// Package registry provides stable ID assignment for services and vservices.
// Both share one ID space, since they are assigned as field numbers in the same
// TokenEntitlements proto message (and as ServiceName enum values). Field 100 is
// reserved for azp and enum value 99 for SERVICE_NAME_ANY.
//
// Three kinds of registry.yaml share this code:
//
//   - An AUTHORITY: `scope: global` (github.com/tacplus-dev/registry, the one
//     place ids that must be globally unique come from, 101-1023) or
//     `scope: private` (a registry a fleet owner keeps for services that never
//     need a global id, 1024-2047). Authorities are append-only; ids are
//     allocated by `tacplus registry register` and never reused. An entry names
//     the home of the service's CONTRACT (its proto), which may be any repo,
//     public or not: the registry decides ids, not who may read what.
//   - A LOCK: a per-proto-repo registry.yaml that names its authorities with
//     `registries:` (an ordered list; a fleet typically names the global one and
//     its own private one). `tacplus registry` unions them, refuses any name or
//     id that appears in two, and syncs the lock from the union; builds read
//     only the lock, so generation is reproducible offline. A lock never
//     allocates: an unregistered service is an error naming the registration
//     step.
//
// A registry.yaml with neither `scope:` nor `registries:` keeps the original
// per-repo allocation (1-99 with an optional id_min floor), unchanged.
package registry

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.uber.org/zap"
	"gopkg.in/yaml.v3"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/fsroot"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	pkgproto "github.com/tacplus-dev/tacplus/pkg/proto"
)

// Legacy ids 1-99 were allocated per repo before the registries existed and
// stay exactly as they are, in whichever registry their service sits. New
// registrations come from one of two ranges, by the authority's scope. All of
// it fits in two-byte protobuf field numbers (up to 2047).
const (
	LegacyIDMax       = 99
	ReservedAzpID     = 100
	GlobalIDMin       = 101  // scope: global allocates here ...
	GlobalIDMax       = 1023 // ... up to here
	PrivateIDMin      = 1024 // scope: private allocates here ...
	PrivateIDMax      = 2047 // ... up to here
	ScopeGlobal       = "global"
	ScopePrivate      = "private"
	VisibilityPublic  = "public"
	VisibilityPrivate = "private"
)

// ServiceEntry is a single service entry in the registry. Contract and
// Visibility are set in an authority (where the proto that declares the
// service lives, and a note on who it is for); a lock carries them through.
type ServiceEntry struct {
	Name              string `yaml:"name"`
	ID                int32  `yaml:"id"`
	TenantSliceField  int32  `yaml:"tenant_slice_field,omitempty"`
	ProjectSliceField int32  `yaml:"project_slice_field,omitempty"`
	Contract          string `yaml:"contract,omitempty"` // home of the service's proto (not necessarily its implementation, nor necessarily public)
	Visibility        string `yaml:"visibility,omitempty"`
	// Product is the fleet product whose code the service is, as its proto's
	// (spec.service).product says; the fleet build checks they agree (#475).
	Product string `yaml:"product,omitempty"`
	// FleetBuilt, when set, says why a fleet builds this service from its
	// locked commit against the fleet's merged protos instead of running its
	// release image (it handles the fleet's own types: "holds every service's
	// config and state (states: all)", say), as its tacplus.yaml's
	// fleet-built: true declares (#1038). Empty: its release image runs as is.
	FleetBuilt string `yaml:"fleet_built,omitempty"`
}

// VServiceEntry is a single vservice entry in the registry.
type VServiceEntry struct {
	Name       string `yaml:"name"`
	FieldID    int32  `yaml:"field_id"`
	Contract   string `yaml:"contract,omitempty"`
	Visibility string `yaml:"visibility,omitempty"`
}

// Registry maps service and vservice names to stable numeric IDs.
// Both share the same ID space (1-99). Field 100 is reserved for azp.
// Loaded from registry.yaml in the proto source directory.
type Registry struct {
	// IDMin is the lowest ID this registry may auto-assign.
	//
	// Service IDs share one 1-99 space across every proto repo that is merged
	// into a build, but each repo allocates from its OWN registry. Two repos
	// therefore both pick "max local ID + 1" and collide: that is how the app's
	// echo service was handed 47, the same ID platform had already given
	// operator. The multi-source merge hard-errors on the collision, so nothing
	// ships broken — but the app cannot generate at all until a human picks a
	// free number by hand.
	//
	// Giving each repo a floor removes the collision by construction and needs
	// no cross-repo discovery: platform allocates from 1, an app from (say) 60.
	// The merge's hard error remains the backstop for a misconfigured floor.
	IDMin int32 `yaml:"id_min,omitempty"`
	// Scope marks an authority: "global" allocates 101-1023, "private"
	// 1024-2047. Empty on a lock or a legacy per-repo registry.
	Scope string `yaml:"scope,omitempty"`
	// Registries names this lock's authorities, in order (git URLs or local
	// paths). When set, this file is a lock: ids come only from the union of
	// those registries and nothing is allocated here.
	Registries []string         `yaml:"registries,omitempty"`
	Services   []*ServiceEntry  `yaml:"services"`
	VServices  []*VServiceEntry `yaml:"vservices"`
	// Flock pins the merge rule of every flock field this registry's protos
	// have generated (tacplus#206), sorted by field. A merge rule never changes
	// once released: copies built before the change would merge the field
	// differently and never converge, so PinFlockRules refuses it.
	Flock    []*FlockRuleEntry `yaml:"flock,omitempty"`
	inputDir string
	dirty    bool
	byName   map[string]*ServiceEntry
	vsByName map[string]*VServiceEntry
}

// FlockRuleEntry is one pinned flock merge rule: field is the field's path
// from its entry ("people.Person.links[].added_ms"), rule the rule's name.
type FlockRuleEntry struct {
	Field string `yaml:"field"`
	Rule  string `yaml:"rule"`
}

// PinFlockRules records rules (field path -> rule) in the registry and refuses
// any that differs from the rule already pinned for its field. A field no
// longer declared keeps its pin, so a removed field cannot come back under
// another rule.
func (r *Registry) PinFlockRules(rules map[string]string) error {
	pinned := map[string]*FlockRuleEntry{}
	for _, e := range r.Flock {
		pinned[e.Field] = e
	}
	var changed []string
	for field, rule := range rules {
		e, ok := pinned[field]
		switch {
		case !ok:
			r.Flock = append(r.Flock, &FlockRuleEntry{Field: field, Rule: rule})
			r.dirty = true
		case e.Rule != rule:
			changed = append(changed, fmt.Sprintf("%s: %s, released as %s", field, rule, e.Rule))
		}
	}
	if len(changed) > 0 {
		sort.Strings(changed)
		return fmt.Errorf("flock merge rules never change once released (registry.yaml pins them), but these did:\n  %s",
			strings.Join(changed, "\n  "))
	}
	sort.Slice(r.Flock, func(i, j int) bool { return r.Flock[i].Field < r.Flock[j].Field })
	return nil
}

// Load loads registry.yaml from inputDir.
// If inputDir is empty or registry.yaml does not exist, an empty registry is returned.
func Load(inputDir string) (*Registry, error) {
	r := &Registry{
		inputDir: inputDir,
		byName:   make(map[string]*ServiceEntry),
		vsByName: make(map[string]*VServiceEntry),
	}
	if inputDir == "" {
		return r, nil
	}
	path := filepath.Join(inputDir, "registry.yaml")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		zap.L().Info("registry.yaml not found, using empty registry", zap.String("path", path))
		return r, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading registry.yaml: %w", err)
	}
	if err := yaml.Unmarshal(data, r); err != nil {
		return nil, fmt.Errorf("parsing registry.yaml: %w", err)
	}
	// Duplicate names fail closed: the map keeps only the last entry while the
	// slices keep both, so lookups and iteration would disagree about what the
	// registry says.
	for _, e := range r.Services {
		if _, dup := r.byName[e.Name]; dup {
			return nil, fmt.Errorf("parsing registry.yaml: duplicate service name %q", e.Name)
		}
		r.byName[e.Name] = e
	}
	for _, e := range r.VServices {
		if _, dup := r.vsByName[e.Name]; dup {
			return nil, fmt.Errorf("parsing registry.yaml: duplicate vservice name %q", e.Name)
		}
		r.vsByName[e.Name] = e
	}
	zap.L().Info("loaded registry",
		zap.String("path", path),
		zap.Int("services", len(r.Services)),
		zap.Int("vservices", len(r.VServices)))
	return r, nil
}

// ServiceID returns the stable numeric ID for serviceName.
// If the service is not in the registry, the next sequential ID is auto-assigned.
func (r *Registry) ServiceID(name string) (int32, error) {
	if e, ok := r.byName[name]; ok {
		return e.ID, nil
	}
	if r.inputDir == "" {
		return 0, fmt.Errorf("service %q not in registry and no registry file available", name)
	}
	if r.IsLock() {
		return 0, r.notInLock("service", name)
	}
	next := r.nextID()
	if next >= 100 {
		return 0, fmt.Errorf("registry ID overflow: all IDs 1-99 are taken (100 reserved for azp)")
	}
	zap.L().Warn("service not in registry, auto-assigning ID",
		zap.String("name", name), zap.Int32("id", next))
	e := &ServiceEntry{Name: name, ID: next}
	r.Services = append(r.Services, e)
	r.byName[name] = e
	r.dirty = true
	return next, nil
}

// ServiceIDIfPresent returns the registered ID for name and true if it exists.
// Unlike ServiceID it never auto-assigns a new ID, so callers can probe
// registry membership without mutating the registry.
func (r *Registry) ServiceIDIfPresent(name string) (int32, bool) {
	if e, ok := r.byName[name]; ok {
		return e.ID, true
	}
	return 0, false
}

// VServiceFieldIDIfPresent returns the registered field id for name and true if
// it exists; it never allocates.
func (r *Registry) VServiceFieldIDIfPresent(name string) (int32, bool) {
	if e, ok := r.vsByName[name]; ok {
		return e.FieldID, true
	}
	return 0, false
}

// VServiceFieldID returns the stable TokenEntitlements field number for a vservice.
// If the vservice is not in the registry, the next sequential ID is auto-assigned.
func (r *Registry) VServiceFieldID(name string) (int32, error) {
	if e, ok := r.vsByName[name]; ok {
		return e.FieldID, nil
	}
	if r.inputDir == "" {
		return 0, fmt.Errorf("vservice %q not in registry and no registry file available", name)
	}
	if r.IsLock() {
		return 0, r.notInLock("vservice", name)
	}
	next := r.nextID()
	if next >= 100 {
		return 0, fmt.Errorf("registry ID overflow: all IDs 1-99 are taken (100 reserved for azp)")
	}
	e := &VServiceEntry{Name: name, FieldID: next}
	r.VServices = append(r.VServices, e)
	r.vsByName[name] = e
	r.dirty = true
	return next, nil
}

// AssignTenantSliceField ensures serviceName has a tenant_slice_field.
// ServiceID must have been called for this name first. A lock never assigns
// one: the field is a TenantConfig wire number its authority registers, and
// max+1 over whatever a build loaded is not stable across builds.
func (r *Registry) AssignTenantSliceField(name string) (int32, error) {
	e, ok := r.byName[name]
	if !ok {
		return 0, fmt.Errorf("service %q not in registry — call ServiceID first", name)
	}
	if e.TenantSliceField != 0 {
		return e.TenantSliceField, nil
	}
	if r.IsLock() {
		return 0, r.sliceNotInLock(SliceTenant, name)
	}
	e.TenantSliceField = r.nextTenantSliceField()
	r.dirty = true
	return e.TenantSliceField, nil
}

// TenantSliceFieldIfPresent returns name's registered tenant_slice_field and
// true if it has one. It never assigns one, in a lock or not.
func (r *Registry) TenantSliceFieldIfPresent(name string) (int32, bool) {
	if e, ok := r.byName[name]; ok && e.TenantSliceField != 0 {
		return e.TenantSliceField, true
	}
	return 0, false
}

// TenantSlices returns entries with tenant_slice_field set, sorted by field number.
func (r *Registry) TenantSlices() []*ServiceEntry {
	var out []*ServiceEntry
	for _, e := range r.Services {
		if e.TenantSliceField != 0 {
			out = append(out, e)
		}
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].TenantSliceField < out[j-1].TenantSliceField; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// AssignProjectSliceField ensures serviceName has a project_slice_field.
// ServiceID must have been called for this name first. A lock never assigns
// one, as for AssignTenantSliceField.
func (r *Registry) AssignProjectSliceField(name string) (int32, error) {
	e, ok := r.byName[name]
	if !ok {
		return 0, fmt.Errorf("service %q not in registry — call ServiceID first", name)
	}
	if e.ProjectSliceField != 0 {
		return e.ProjectSliceField, nil
	}
	if r.IsLock() {
		return 0, r.sliceNotInLock(SliceProject, name)
	}
	e.ProjectSliceField = r.nextProjectSliceField()
	r.dirty = true
	return e.ProjectSliceField, nil
}

// ProjectSlices returns entries with project_slice_field set, sorted by field number.
func (r *Registry) ProjectSlices() []*ServiceEntry {
	var out []*ServiceEntry
	for _, e := range r.Services {
		if e.ProjectSliceField != 0 {
			out = append(out, e)
		}
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].ProjectSliceField < out[j-1].ProjectSliceField; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// SaveTo writes this registry's content as dir/registry.yaml unconditionally
// (a synthesized lock, not a loaded file being saved back).
func (r *Registry) SaveTo(dir string) error {
	saved := *r
	saved.inputDir = dir
	saved.dirty = true
	return saved.Save()
}

// Save writes the registry back to registry.yaml if it was modified.
func (r *Registry) Save() error {
	if !r.dirty || r.inputDir == "" {
		return nil
	}
	// IDMin is omitempty because zero is exactly how Load spells "no floor":
	// a registry that never had one must not gain `id_min: 0` on save.
	type registryFile struct {
		IDMin      int32             `yaml:"id_min,omitempty"`
		Scope      string            `yaml:"scope,omitempty"`
		Registries []string          `yaml:"registries,omitempty"`
		Services   []*ServiceEntry   `yaml:"services"`
		VServices  []*VServiceEntry  `yaml:"vservices,omitempty"`
		Flock      []*FlockRuleEntry `yaml:"flock,omitempty"`
	}
	data, err := yaml.Marshal(&registryFile{IDMin: r.IDMin, Scope: r.Scope, Registries: r.Registries, Services: r.Services, VServices: r.VServices, Flock: r.Flock})
	if err != nil {
		return fmt.Errorf("marshaling registry.yaml: %w", err)
	}
	path := filepath.Join(r.inputDir, "registry.yaml")
	return os.WriteFile(path, append([]byte("# Managed by tacplus — do not edit IDs manually.\n"), data...), 0644)
}

// nextID returns max(existing)+1, at or above the registry's floor. Registry
// IDs are TokenEntitlements field numbers, so gap-filling on every allocation
// would risk reusing a retired ID's number for a different service. Only when
// max+1 overflows the 1-99 space do we fall back to scanning for the lowest
// free ID — a single manually assigned entry sitting at 99 must not falsely
// report the whole space exhausted with 98 IDs still free.
func (r *Registry) nextID() int32 {
	// An empty (or low) registry in a repo with a floor starts AT the floor,
	// which is the whole point: the app's first service must not land on 1.
	floor := r.IDMin
	if floor < 1 {
		floor = 1
	}
	used := make(map[int32]bool, len(r.Services)+len(r.VServices))
	max := floor - 1
	for _, e := range r.Services {
		used[e.ID] = true
		if e.ID > max {
			max = e.ID
		}
	}
	for _, e := range r.VServices {
		used[e.FieldID] = true
		if e.FieldID > max {
			max = e.FieldID
		}
	}
	if max+1 <= 99 {
		return max + 1
	}
	for id := floor; id <= 99; id++ {
		if !used[id] {
			return id
		}
	}
	// Field 100 is reserved for azp; callers turn this into the overflow error.
	return 100
}

func (r *Registry) nextTenantSliceField() int32 {
	var max int32
	for _, e := range r.Services {
		if e.TenantSliceField > max {
			max = e.TenantSliceField
		}
	}
	return max + 1
}

func (r *Registry) nextProjectSliceField() int32 {
	var max int32
	for _, e := range r.Services {
		if e.ProjectSliceField > max {
			max = e.ProjectSliceField
		}
	}
	return max + 1
}

// Validate checks that registry.yaml contains entries for all services and
// vservices declared in the proto directory. Returns an error listing any
// missing entries. Does not modify the registry.
func Validate(protoDir string) error {
	reg, err := Load(protoDir)
	if err != nil {
		return err
	}

	var missing []string

	serviceNames, vserviceNames, err := ScanRegistryNames(protoDir)
	if err != nil {
		return fmt.Errorf("scanning proto declarations: %w", err)
	}
	for _, name := range serviceNames {
		if _, ok := reg.byName[name]; !ok {
			missing = append(missing, fmt.Sprintf("service %q (add to registry.yaml services section)", name))
		}
	}
	for _, name := range vserviceNames {
		if _, ok := reg.vsByName[name]; !ok {
			missing = append(missing, fmt.Sprintf("vservice %q (add to registry.yaml vservices section)", name))
		}
	}

	// Services and vservices share one ID space, so every ID must be unique
	// across BOTH kinds and be a legal TokenEntitlements field number: a legacy
	// id 1-99 or a global id 101-2047, with 100 reserved for azp.
	idOwner := make(map[int32]string)
	checkID := func(kind, name string, id int32) {
		who := fmt.Sprintf("%s %q", kind, name)
		if !LegalID(id) {
			missing = append(missing, fmt.Sprintf("illegal ID: %s has ID %d, outside 1-%d and %d-%d (%d is reserved for azp)", who, id, LegacyIDMax, GlobalIDMin, GlobalIDMax, ReservedAzpID))
			return
		}
		if existing, ok := idOwner[id]; ok {
			missing = append(missing, fmt.Sprintf("ID collision: %s has ID %d already used by %s", who, id, existing))
			return
		}
		idOwner[id] = who
	}
	for _, e := range reg.Services {
		checkID("service", e.Name, e.ID)
	}
	for _, e := range reg.VServices {
		checkID("vservice", e.Name, e.FieldID)
	}

	if len(missing) > 0 {
		if reg.IsLock() {
			return fmt.Errorf("registry.yaml (a lock of %s) is incomplete:\n  %s\n\nRun `tacplus registry --proto-dir .` to sync it; register anything missing in an authority first", strings.Join(reg.Registries, ", "), strings.Join(missing, "\n  "))
		}
		return fmt.Errorf("registry.yaml is incomplete:\n  %s\n\nRun `tacplus registry --proto-dir .` to fix, or add entries manually with the next available ID", strings.Join(missing, "\n  "))
	}
	return nil
}

// ScanRegistryNames returns the file-level (spec.service).name and
// (spec.vservice).name declarations anywhere under protoDir, using the same
// descriptor model the generator uses. Scanning only services/ and vservices/
// missed declarations the generator itself finds and consumes — a service
// declared under any other package directory was never assigned an ID nor
// reported missing.
//
// The parse is scoped to the tree's own files (imports are still resolved) so
// it works pre-generation, when generated/*.proto has not been written yet.
func ScanRegistryNames(protoDir string) (services []string, vservices []string, err error) {
	if _, err := os.Stat(protoDir); os.IsNotExist(err) {
		return nil, nil, nil
	}
	var protoFiles []string
	if err := fsroot.Walk(protoDir, func(_ *os.Root, relPath string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(relPath, ".proto") {
			return err
		}
		protoFiles = append(protoFiles, filepath.ToSlash(relPath))
		return nil
	}); err != nil {
		return nil, nil, err
	}
	if len(protoFiles) == 0 {
		return nil, nil, nil
	}
	sort.Strings(protoFiles)
	descriptorRoot, cleanup, err := prepareVServiceDescriptorRoot(protoDir)
	if err != nil {
		return nil, nil, err
	}
	defer cleanup()

	p, err := parser.NewDescriptorParserForFiles(descriptorRoot, protoFiles)
	if err != nil {
		return nil, nil, err
	}
	seenService := make(map[string]bool)
	seenVService := make(map[string]bool)
	for _, path := range protoFiles {
		fd, err := p.GetFileDescriptor(path)
		if err != nil {
			return nil, nil, err
		}
		if fd.ServiceName != "" && !seenService[fd.ServiceName] {
			seenService[fd.ServiceName] = true
			services = append(services, fd.ServiceName)
		}
		if fd.VServiceName != "" && !seenVService[fd.VServiceName] {
			seenVService[fd.VServiceName] = true
			vservices = append(vservices, fd.VServiceName)
		}
	}
	sort.Strings(services)
	sort.Strings(vservices)
	return services, vservices, nil
}

// PrepareDescriptorRoot copies protoDir into a temp root with the embedded
// sys protos and the generated/*.proto stubs beside it, so a descriptor parse
// resolves every import pre-generation. Callers run parser-level validators
// over the root and call cleanup when done.
func PrepareDescriptorRoot(protoDir string) (string, func(), error) {
	return prepareVServiceDescriptorRoot(protoDir)
}

func prepareVServiceDescriptorRoot(protoDir string) (string, func(), error) {
	tempDir, err := os.MkdirTemp("", "tacplus-vservice-registry-*")
	if err != nil {
		return "", func() {}, fmt.Errorf("creating vservice descriptor root: %w", err)
	}
	cleanup := func() {
		_ = os.RemoveAll(tempDir)
	}
	if err := copyProtoTree(protoDir, tempDir); err != nil {
		cleanup()
		return "", func() {}, err
	}
	if err := copyEmbeddedProtoFS(pkgproto.SysProtos, "sys", tempDir, "sys"); err != nil {
		cleanup()
		return "", func() {}, err
	}
	if err := writeDescriptorGeneratedStubs(tempDir); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return tempDir, cleanup, nil
}

func writeDescriptorGeneratedStubs(root string) error {
	stubs := map[string]string{
		"services.proto": "// CODE GENERATED by tacplus — DO NOT EDIT\n" +
			"// Minimal stub for descriptor-only scans.\n\n" +
			"syntax = \"proto3\";\n\npackage services;\n\n" +
			"enum ServiceName {\n  SERVICE_NAME_UNSPECIFIED = 0;\n  SERVICE_NAME_ANY = 99;\n}\n",
		"accounting_method.proto": "// CODE GENERATED by tacplus — DO NOT EDIT\n\n" +
			"syntax = \"proto3\";\n\npackage accounting_method;\n\n" +
			"message AccountingMethod {}\n",
		"entitlements.proto": "// CODE GENERATED by tacplus — DO NOT EDIT\n\n" +
			"syntax = \"proto3\";\n\npackage entitlements;\n\n" +
			"message TokenEntitlements {\n  repeated string grants = 1;\n  repeated string azp = 100;\n}\n",
		"services_config.proto": "// CODE GENERATED by tacplus — DO NOT EDIT\n\n" +
			"syntax = \"proto3\";\n\npackage services_config;\n\n" +
			"message Services {}\n",
		"tenant_config.proto": "// CODE GENERATED by tacplus — DO NOT EDIT\n\n" +
			"syntax = \"proto3\";\n\npackage tenant_config;\n\n" +
			"message TenantConfig {}\n",
		"project_config.proto": "// CODE GENERATED by tacplus — DO NOT EDIT\n\n" +
			"syntax = \"proto3\";\n\npackage project_config;\n\n" +
			"message ProjectConfig {}\n",
	}
	generatedDir := filepath.Join(root, "generated")
	if err := os.MkdirAll(generatedDir, 0755); err != nil {
		return fmt.Errorf("creating generated descriptor stubs dir: %w", err)
	}
	for name, content := range stubs {
		path := filepath.Join(generatedDir, name)
		if _, err := os.Stat(path); err == nil {
			continue
		} else if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("checking generated/%s descriptor stub: %w", name, err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			return fmt.Errorf("writing generated/%s descriptor stub: %w", name, err)
		}
	}
	return nil
}

func copyProtoTree(srcRoot, dstRoot string) error {
	return fsroot.Walk(srcRoot, func(r *os.Root, relPath string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(relPath) != ".proto" {
			return err
		}
		dstPath := filepath.Join(dstRoot, relPath)
		if err := fsroot.MkdirAll(dstRoot, filepath.Dir(dstPath), 0755); err != nil {
			return err
		}
		content, err := r.ReadFile(relPath)
		if err != nil {
			return err
		}
		return fsroot.WriteFile(dstRoot, dstPath, content, 0644)
	})
}

func copyEmbeddedProtoFS(protoFS fs.FS, embedDir, targetDir, targetSubdir string) error {
	entries, err := fs.ReadDir(protoFS, embedDir)
	if err != nil {
		return err
	}
	outDir := filepath.Join(targetDir, targetSubdir)
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".proto") {
			continue
		}
		targetPath := filepath.Join(outDir, entry.Name())
		if _, err := os.Stat(targetPath); err == nil {
			continue
		}
		content, err := fs.ReadFile(protoFS, filepath.Join(embedDir, entry.Name()))
		if err != nil {
			return err
		}
		if err := os.WriteFile(targetPath, content, 0644); err != nil {
			return err
		}
	}
	return nil
}
