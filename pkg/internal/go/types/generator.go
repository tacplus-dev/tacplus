// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.uber.org/zap"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/boundaries"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/fsroot"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/header"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/restdispatch"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/service"
	"github.com/tacplus-dev/tacplus/pkg/internal/consts"
	"github.com/tacplus-dev/tacplus/pkg/internal/proto"
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
	spec "github.com/tacplus-dev/tacplus/target/proto/spec/sys"
)

// injectGoPackage adds an `option go_package` line to a generated proto file
// that does not already carry one, reporting whether the file exists at all.
//
// The generated/*.proto files are written conditionally (e.g.
// GenerateTenantConfig writes nothing when no service declares a tenant config
// slice), so a missing file is a normal outcome and reports exists=false. Any
// OTHER I/O failure is fatal: swallowing it would either drop the file from the
// protoc compilation list or leave it without a go_package, surfacing later as
// a misleading protoc/import failure instead of naming the real cause here.
func injectGoPackage(protoDir, file, protoPackage, goPackage string) (bool, error) {
	root, err := os.OpenRoot(protoDir)
	if err != nil {
		return false, fmt.Errorf("failed to open staged proto dir %s: %w", protoDir, err)
	}
	defer root.Close()
	path := filepath.Join(protoDir, file)
	content, err := root.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to read generated proto %s: %w", path, err)
	}
	if strings.Contains(string(content), "go_package") {
		return true, nil
	}
	modified := strings.Replace(string(content),
		"package "+protoPackage+";",
		fmt.Sprintf("package %s;\noption go_package = %q;", protoPackage, goPackage), 1)
	if err := root.WriteFile(file, []byte(modified), 0644); err != nil {
		return false, fmt.Errorf("failed to inject go_package into %s: %w", path, err)
	}
	return true, nil
}

// Generate generates Go code from proto files
// Implements a multi-pass build system:
// 1. Copy proto files with go_package options
// 2. Generate Go code from proto files using protoc
// 3. Generate gRPC stub code for services
// 4. Generate service wrappers
// 5. Copy generated helper files (helpers.go)
// 6. Copy static packages (utils, interfaces)
// 7. Clean up stale generated files
// 8. Generate HTTP typed clients
func Generate(config *tactype.Config) error {
	// Resolve protoc paths
	if err := config.ResolveProtocPaths(); err != nil {
		return err
	}

	// Create builder temp directory for intermediate files
	builderTempDir, err := os.MkdirTemp("", "tacplus-builder-")
	if err != nil {
		return fmt.Errorf("failed to create builder temp directory: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(builderTempDir); err != nil {
			zap.L().Warn("failed to remove directory", zap.String("path", builderTempDir), zap.Error(err))
		}
	}()

	// Use the de-circularized flat copy of protos (set by builder) for protoc-based
	// parsing that needs the original flat structure without circular import errors.
	flatProtoDir := config.FlatProtoDir

	// Create proto directory for intermediate proto files
	// OutputDir is already the root directory (e.g., "go")
	rootOutputDir := config.OutputDir
	// All generated code goes under types/ subdirectory
	typesOutputDir := filepath.Join(rootOutputDir, "types")
	tempProtoDir := filepath.Join(rootOutputDir, "proto")

	// Delete the entire output directory to ensure a clean slate
	if _, err := os.Stat(rootOutputDir); err == nil {
		if err := os.RemoveAll(rootOutputDir); err != nil {
			return fmt.Errorf("failed to remove existing output directory: %w", err)
		}
		zap.L().Info("Removed existing output directory for clean regeneration", zap.String("dir", rootOutputDir))
	}

	if err := os.MkdirAll(tempProtoDir, 0755); err != nil {
		return fmt.Errorf("failed to create proto directory: %w", err)
	}
	// Note: We keep the proto directory (not deleted) for debugging and reference

	// Copy proto files with go_package options
	zap.L().Info("Copying proto files with go_package options")
	protoFilePaths, err := copyProtoFiles(config, tempProtoDir)
	if err != nil {
		return fmt.Errorf("failed to copy proto files: %w", err)
	}

	// Overlay embedded sys protos into tempProtoDir so protoc can resolve imports.
	// Sys are embedded in tacplus and may not exist in the user's source proto directory.
	if err := proto.CopySysProtos(tempProtoDir); err != nil {
		return fmt.Errorf("failed to copy sys protos to temp dir: %w", err)
	}

	// Add sys protos to the compilation list — they contain types (Error, Lock, etc.)
	// that need .pb.go files in the output.
	sysDir := filepath.Join(tempProtoDir, "sys")
	if entries, err := os.ReadDir(sysDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".proto") && entry.Name() != "servicename.proto" {
				protoFilePaths = append(protoFilePaths, filepath.Join("sys", entry.Name()))
			}
		}
	}

	// Add embedded common protos to the compilation list. These are shared
	// runtime request/response types used by generated identity-manager code.
	commonDir := filepath.Join(tempProtoDir, "common")
	if entries, err := os.ReadDir(commonDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".proto") {
				protoFilePaths = append(protoFilePaths, filepath.Join("common", entry.Name()))
			}
		}
	}

	// Add google/api protos to the compilation list — services that use
	// google.api.http annotations import the generated google/api package.
	googleAPIDir := filepath.Join(tempProtoDir, "google", "api")
	if entries, err := os.ReadDir(googleAPIDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".proto") {
				protoFilePaths = append(protoFilePaths, filepath.Join("google", "api", entry.Name()))
			}
		}
	}

	// Add go_package to any sys protos that were embedded and don't have it yet.
	// copyProtoFiles only processes user-provided protos from InputDir, so embedded
	// sys protos need go_package injection separately.
	if err := addGoPackageToSysProtos(config, tempProtoDir); err != nil {
		return fmt.Errorf("failed to add go_package to sys protos: %w", err)
	}

	// Add go_package to embedded common protos.
	if err := addGoPackageToEmbeddedProtos(config, tempProtoDir, "common"); err != nil {
		return fmt.Errorf("failed to add go_package to common protos: %w", err)
	}

	// Add go_package to embedded google/api protos
	if err := addGoPackageToEmbeddedProtos(config, tempProtoDir, "google/api"); err != nil {
		return fmt.Errorf("failed to add go_package to google/api protos: %w", err)
	}

	// Generate generated/*.proto from grpc_config annotations.
	// Must happen before any descriptor parser runs (service protos may import it).
	_, svcRPCs, vsEntries, err := proto.ScanAndGenerateConfigHolder(config.InputDir, tempProtoDir)
	if err != nil {
		return fmt.Errorf("failed to generate generated/*.proto: %w", err)
	}

	// Inject the MCP session carrier into every service that declares an
	// RPC_PRINCIPAL_MCP tool. It has to be a real rpc in the tree protoc
	// compiles, and this is the first point at which every import a service
	// proto can name (generated/, sys/) resolves, so the descriptor parse it
	// needs succeeds. A tree with no MCP rpc is untouched.
	mcpCarriers, err := proto.AppendMcpCarrierRpcsToProtos(tempProtoDir, config.InputDir)
	if err != nil {
		return fmt.Errorf("failed to inject MCP session carrier rpcs: %w", err)
	}
	if len(mcpCarriers) > 0 {
		// The scan above ran over the un-injected tree, so the carrier is missing
		// from its service's <Svc>RPCs enum and TokenEntitlements mapping. A c2s
		// carrier needs an enum value exactly like the rpcs declared beside it.
		_, svcRPCs, vsEntries, err = proto.ScanAndGenerateConfigHolder(config.InputDir, tempProtoDir)
		if err != nil {
			return fmt.Errorf("failed to regenerate generated/*.proto after MCP carrier injection: %w", err)
		}
	}
	if err := proto.AppendEventBusWrappersToProtos(tempProtoDir, flatProtoDir); err != nil {
		return fmt.Errorf("failed to append eventbus topic wrappers to protos: %w", err)
	}
	if err := proto.AppendRoutingEnvelopesToProtos(tempProtoDir, flatProtoDir); err != nil {
		return fmt.Errorf("failed to append routing envelopes to protos: %w", err)
	}
	eventBusProto, err := proto.PrepareEventBusSupportProto(tempProtoDir, proto.EventBusSupportProtoOptions{
		GoPackage: fmt.Sprintf("%s/types/generated/eventbus_support", config.ModuleBasePath),
	}, flatProtoDir)
	if err != nil {
		return err
	}
	if eventBusProto != "" && !slices.Contains(protoFilePaths, eventBusProto) {
		protoFilePaths = append(protoFilePaths, eventBusProto)
	}

	// Generate virtual service protos into generated/.
	// Must happen before the generated proto registration below so they're
	// included in the compilation list.
	opaEvalProtos, err := proto.GenerateOpaEvalProto(tempProtoDir, flatProtoDir)
	if err != nil {
		return fmt.Errorf("failed to generate OpaEval virtual service proto: %w", err)
	}

	// Validate virtual service import annotations.
	// This checks that opa_import, graph_import, and timeseries_import target
	// services that actually implement the corresponding virtual service.
	if err := proto.ValidateVirtualImports(flatProtoDir); err != nil {
		return err
	}
	if err := proto.ValidateRecordLinkage(flatProtoDir); err != nil {
		return err
	}

	// Auto-derive virtual service clients from proto annotations.
	// Services with opa_import, graph_import, or timeseries_import get
	// corresponding gRPC client entries with TargetService set.
	virtualClients, err := proto.DeriveVirtualServiceClients(flatProtoDir, config.SelfPackage)
	if err != nil {
		return fmt.Errorf("failed to derive virtual service clients: %w", err)
	}

	// Infer gRPC client dependencies from grpc_s2s_client/c2s/w2s proto annotations.
	if err := service.InferGrpcClientsFromAnnotations(config, tempProtoDir); err != nil {
		return fmt.Errorf("failed to infer gRPC clients from proto annotations: %w", err)
	}
	// Derived clients are unioned in AFTER inference, not appended before it:
	// inference skips its explicit-declaration block when GrpcS2SClients is
	// already non-empty, so a service declaring both (spec.record_read) and an
	// explicit (spec.grpc_s2s_client) used to lose the explicit one silently.
	config.GrpcS2SClients = service.MergeGrpcEntries(config.GrpcS2SClients, virtualClients)

	// (spec.rpc).requires_device auto-injects the client to the approval broker on
	// the authoritative token minter, unioned in after inference for exactly the
	// same reason as the derived virtual clients above: the developer writes only
	// the boolean, and a package that also declares an explicit
	// (spec.grpc_s2s_client) must not lose it.
	approvalBrokerClients, err := proto.DeriveApprovalBrokerClient(flatProtoDir, config.SelfPackage)
	if err != nil {
		return fmt.Errorf("failed to derive approval-broker client: %w", err)
	}
	config.GrpcS2SClients = service.MergeGrpcEntries(config.GrpcS2SClients, approvalBrokerClients)

	// Add generated/*.proto files to the compilation list and inject go_package.
	// They are created after the sys scan above, so we add them explicitly.
	type genProtoInfo struct {
		file, goPackage, protoPackage string
	}
	genProtos := []genProtoInfo{
		{"generated/services.proto", fmt.Sprintf("%s/types/generated/services", config.ModuleBasePath), "services"},
		{"generated/entitlements.proto", fmt.Sprintf("%s/types/generated/entitlements", config.ModuleBasePath), "entitlements"},
		{"generated/accounting_method.proto", fmt.Sprintf("%s/types/generated/accounting_method", config.ModuleBasePath), "accounting_method"},
		{"generated/services_config.proto", fmt.Sprintf("%s/types/generated/services_config", config.ModuleBasePath), "services_config"},
	}
	// OpaEval is now appended to the source vservices proto (no separate generated file).
	for _, gp := range genProtos {
		exists, err := injectGoPackage(tempProtoDir, gp.file, gp.protoPackage, gp.goPackage)
		if err != nil {
			return err
		}
		if exists {
			protoFilePaths = append(protoFilePaths, gp.file)
		}
	}

	// Inject per-service ConfigState messages into each service's own proto file.
	// Each grpc_config-annotated Config message gets a corresponding *ConfigState
	// service_state boundary appended to its proto file.
	zap.L().Info("Injecting per-service ConfigState messages")
	feConfigs, err := proto.InjectGrpcConfigState(config.InputDir, tempProtoDir, flatProtoDir)
	if err != nil {
		return fmt.Errorf("failed to inject grpc config state: %w", err)
	}
	if err := proto.GenerateTenantConfig(config.InputDir, flatProtoDir, tempProtoDir); err != nil {
		return fmt.Errorf("failed to generate tenant_config.proto: %w", err)
	}
	if err := proto.GenerateProjectConfig(config.InputDir, flatProtoDir, tempProtoDir); err != nil {
		return fmt.Errorf("failed to generate project_config.proto: %w", err)
	}
	// Inject go_package into the freshly-written tenant_config.proto and add it
	// to the compilation list. Must happen after GenerateTenantConfig since that
	// call overwrites any previously-injected go_package.
	exists, err := injectGoPackage(tempProtoDir, "generated/tenant_config.proto", "tenant_config",
		fmt.Sprintf("%s/types/generated/tenant_config", config.ModuleBasePath))
	if err != nil {
		return err
	}
	if exists && !slices.Contains(protoFilePaths, "generated/tenant_config.proto") {
		protoFilePaths = append(protoFilePaths, "generated/tenant_config.proto")
	}
	// Same for the freshly-written project_config.proto.
	exists, err = injectGoPackage(tempProtoDir, "generated/project_config.proto", "project_config",
		fmt.Sprintf("%s/types/generated/project_config", config.ModuleBasePath))
	if err != nil {
		return err
	}
	if exists && !slices.Contains(protoFilePaths, "generated/project_config.proto") {
		protoFilePaths = append(protoFilePaths, "generated/project_config.proto")
	}
	if err := proto.ResolveServiceStates(config, feConfigs); err != nil {
		return err
	}

	// Append state/store service definitions BEFORE trace injection so that
	// auto-appended message types also receive trace fields.
	// Inject per-field "<field>_redacted" indicator bools before native compilation
	// so they appear in every language's generated type.
	if err := proto.InjectRedactIndicatorFields(tempProtoDir, flatProtoDir); err != nil {
		return fmt.Errorf("failed to inject redact indicator fields: %w", err)
	}
	// flock state (tacplus#206): every flock entry carries its merge metadata.
	if err := proto.InjectFlockMetaFields(tempProtoDir); err != nil {
		return fmt.Errorf("failed to inject flock meta fields: %w", err)
	}
	// <T>Public for every (spec.public_view) message: its SHOW fields only.
	if err := proto.AppendPublicViewMessagesToProtos(tempProtoDir); err != nil {
		return fmt.Errorf("failed to append public view messages: %w", err)
	}
	// Generate the parallel <T>Entitlement proto messages (native compilation then
	// produces the entitlement types in every language).
	if err := proto.AppendEntitlementMessagesToProtos(tempProtoDir, flatProtoDir); err != nil {
		return fmt.Errorf("failed to append entitlement messages: %w", err)
	}

	zap.L().Info("Appending state service definitions to service protos")
	if err := proto.AppendStateServiceToProtos(tempProtoDir, tempProtoDir); err != nil {
		return fmt.Errorf("failed to append state service to protos: %w", err)
	}
	if err := proto.AppendStoreServiceToProtos(tempProtoDir, flatProtoDir); err != nil {
		return fmt.Errorf("failed to append store service to protos: %w", err)
	}
	if err := proto.GenerateTransformationMessages(tempProtoDir, flatProtoDir); err != nil {
		return fmt.Errorf("failed to generate projection messages: %w", err)
	}
	if err := proto.AppendRecordMapServiceToProtos(tempProtoDir, flatProtoDir, config.SelfPackage); err != nil {
		return fmt.Errorf("failed to append record map service to protos: %w", err)
	}
	// The CLIENT-FACING half, after the record plane above because it folds the
	// same criteria and must see the same records. Emits nothing unless a
	// service declares (spec.record_read).c2s.
	if err := proto.AppendRecordC2SServiceToProtos(tempProtoDir, flatProtoDir, config.SelfPackage); err != nil {
		return fmt.Errorf("failed to append client-facing record read plane to protos: %w", err)
	}
	// TimeseriesGroupCounts and TimeseriesQuery used to be injected here, onto
	// the proto of every timeseries_store. Removed 2026-08-25 with the timedb
	// boneyard (BIG GOAL 3, first move #1): there is no timeseries_store in any
	// proto set any more, so both injectors could only ever no-op, and neither
	// ever had a consumer (timedb's own build.rs: "No consumer wires
	// timedb.TimeseriesQuery yet"). The typed query surface is the record plane.
	// If this service is the OPA evaluator, register one OpaEval gRPC server per
	// vservice proto file that contains spec.opa_eval definitions. Each file
	// contributes its own OpaEval service in its own package (e.g. backendtoken.OpaEval,
	// userentitlements.OpaEval), all served on the same gRPC server instance.
	if len(opaEvalProtos) > 0 {
		isOpaServer, err := proto.IsOpaServer(flatProtoDir, config.SelfPackage)
		if err != nil {
			return fmt.Errorf("failed to check OPA server status: %w", err)
		}
		if isOpaServer {
			for _, path := range opaEvalProtos {
				config.GrpcServers = append(config.GrpcServers, tactype.GrpcEntry{
					ProtoFile:   path,
					ServiceName: "OpaEval",
				})
			}
		}
	}

	// Inject trace round fields into all message types.
	// Parse from tempProtoDir so appended types are visible.
	skippedTraceTypes, err := proto.InjectTraceFields(tempProtoDir, tempProtoDir)
	if err != nil {
		return fmt.Errorf("failed to inject trace fields: %w", err)
	}
	// Storage paths read the skipped set to decide which values carry the
	// injected trace_id they must clear before persisting (#313).
	config.SkippedTraceTypes = skippedTraceTypes
	if err := proto.SwapEmptyInputs(tempProtoDir); err != nil {
		return fmt.Errorf("failed to swap empty inputs to TraceRequest: %w", err)
	}

	zap.L().Info("Injecting registry enums into rewritten proto files")
	if err := proto.InjectRegistryEnums(tempProtoDir); err != nil {
		return fmt.Errorf("failed to inject registry enums into protos: %w", err)
	}

	// Add go_package to any existing mcp.proto so it compiles if present in source protos.
	mcpPath := filepath.Join(tempProtoDir, "services", "mcp.proto")
	if _, err := os.Stat(mcpPath); err == nil {
		content, err := os.ReadFile(mcpPath)
		if err == nil && !strings.Contains(string(content), "go_package") {
			goPackage := config.TypesModulePath() + "/types/services/mcp"
			modified := strings.Replace(string(content),
				"package mcp;",
				fmt.Sprintf("package mcp;\noption go_package = \"%s\";", goPackage),
				1)
			if err := fsroot.WriteFile(tempProtoDir, mcpPath, []byte(modified), 0644); err != nil {
				return fmt.Errorf("failed to write mcp.proto with go_package: %w", err)
			}
			protoFilePaths = append(protoFilePaths, filepath.Join("services", "mcp.proto"))
		}
	}

	// Parse all proto files and generate helpers.
	// Runs after all proto modifications (Lock injection, state service appending)
	// so helpers are generated for all messages including auto-generated state types.
	zap.L().Info("Parsing proto files and generating helpers...")
	allParsedFiles, err := processProtoFiles(tempProtoDir, builderTempDir, config)
	if err != nil {
		return fmt.Errorf("failed to process proto files: %w", err)
	}

	// Generate timeseries typed helpers (ToTimeseriesRow/FromTimeseriesRow/DDL/ColumnNames)
	// for messages with (spec.timeseries_type) annotation.
	if err := generateTimeseriesHelpers(allParsedFiles, builderTempDir); err != nil {
		return fmt.Errorf("failed to generate timeseries helpers: %w", err)
	}

	// Generate extraction functions (Extract<Projection>From<Source>) for messages
	// with a (spec.timeseries_type).source annotation.
	if err := generateExtractionHelpers(allParsedFiles, builderTempDir); err != nil {
		return fmt.Errorf("failed to generate extraction helpers: %w", err)
	}

	// Generate store-agnostic event handlers (Handle<Source>) that dispatch source
	// events to all their graph and timeseries projections via callbacks.
	if err := generateEventHandlers(allParsedFiles, builderTempDir); err != nil {
		return fmt.Errorf("failed to generate event handlers: %w", err)
	}

	// Generate Go code from proto files (output to types/ subdirectory)
	zap.L().Info("Generating Go code from proto files")
	if err := generateProtoCode(config, protoFilePaths, tempProtoDir, typesOutputDir); err != nil {
		return fmt.Errorf("failed to generate proto code: %w", err)
	}

	// Generate builtin entitlement profiles from discovered service RPCs
	if len(svcRPCs) > 0 {
		if err := generateBuiltinProfiles(config, svcRPCs, typesOutputDir); err != nil {
			return fmt.Errorf("failed to generate builtin profiles: %w", err)
		}
	}

	// Generate gRPC stub code for services (output to types/ subdirectory)
	zap.L().Info("Generating gRPC stub code for services")
	servicesInfo, err := generateGrpcCode(config, protoFilePaths, tempProtoDir, typesOutputDir)
	if err != nil {
		return fmt.Errorf("failed to generate gRPC code: %w", err)
	}

	// Build grpcName → AccountingInfo mapping for accounting method generation.
	// Methods not in AccountingInfo.RPCs are skipped (e.g., synthesized state
	// service RPCs that share a grpcName but aren't in the accounting enum).
	accountingMap := make(map[string]service.AccountingInfo, len(svcRPCs))
	for _, svc := range svcRPCs {
		rpcs := make(map[string]bool, len(svc.RPCs))
		for _, rpc := range svc.RPCs {
			rpcs[rpc] = true
		}
		accountingMap[svc.GrpcName] = service.AccountingInfo{EnumName: svc.EnumName, RPCs: rpcs}
	}

	// Generate service wrappers for gRPC server services.
	var serverServices []ServiceInfo
	if len(servicesInfo) > 0 {
		serverServices, err = resolveServerServices(config, servicesInfo)
		if err != nil {
			return fmt.Errorf("failed to resolve gRPC server services: %w", err)
		}
		// Additively include own-package c2d daemon services: the ServiceManager
		// hosts them on a local unix-socket c2d server (HasC2DGrpc), never on the
		// TLS gRPC listener. resolveServerServices filters c2d out, so add them
		// back here so the daemon server surface (wrapper + Handler) is generated.
		serverServices = append(serverServices, resolveC2DServerServices(config, servicesInfo)...)
		if len(serverServices) > 0 {
			if _, err := generateServiceWrappers(config, serverServices, tempProtoDir, accountingMap, skippedTraceTypes); err != nil {
				return fmt.Errorf("failed to generate service wrappers: %w", err)
			}
		}
	}

	// Token-minter discovery (service_im / state client) reads spec.* service
	// annotations from a protoc-resolvable tree, so expose the injected,
	// not-yet-stripped tempProtoDir before any discovery runs.
	config.AnnotatedProtoDir = tempProtoDir
	if err := parser.ValidateTokenMinters(config.AnnotatedProtoDir, s2sGenerationEnabled(config, serverServices)); err != nil {
		return err
	}

	// Collect event-bus watches from legacy subscribe, explicit event_watch,
	// and store-derived subscriptions. Parse tempProtoDir (not flatProtoDir):
	// it is a superset that includes the generated projection messages
	// (timeseries_type), so a timeseries_store derives its subscriptions from
	// those projections. Parsing flatProtoDir missed them, so a store
	// silently auto-subscribed to nothing.
	config.Subscriptions, err = collectSubscriptions(config, tempProtoDir)
	if err != nil {
		return fmt.Errorf("failed to collect event-bus subscriptions: %w", err)
	}

	// Generate handler interfaces and service manager: for a program with a
	// gRPC surface or a state root, and for a WORKLOAD — a program that only
	// publishes and subscribes (a pigeon: identity from a minted bootstrap
	// token, its thread on the coop's topic, no config root of its own).
	if len(serverServices) > 0 || len(config.States) > 0 || len(config.Subscriptions) > 0 {
		// Ensure sys/service_im and sys/servicemanager are generated — sm.go imports both.
		// Skip in sys-only mode: no token exchange service proto exists.
		if !config.SysOnly {
			if err := generateIdentityManager(config); err != nil {
				return fmt.Errorf("failed to generate identity manager: %w", err)
			}
			if err := generateStateClientLib(config); err != nil {
				return fmt.Errorf("failed to generate servicemanager lib: %w", err)
			}
		}
		var grpcSvcs []ServiceInfo
		if len(serverServices) > 0 {
			explicit := filterExplicitGrpcServices(config, serverServices)
			if len(explicit) > 0 {
				grpcSvcs = explicit
				// c2d services are never listed in GrpcServers; they are hosted
				// on the c2d socket server whatever the explicit TLS set is.
				for _, svc := range serverServices {
					if svc.IsC2D {
						grpcSvcs = append(grpcSvcs, svc)
					}
				}
			} else {
				for _, svc := range serverServices {
					if svc.GrpcName != "" || svc.HasMcp {
						grpcSvcs = append(grpcSvcs, svc)
					}
				}
			}
		}
		if len(config.Subscriptions) > 0 {
			zap.L().Info("Found event-bus subscriptions", zap.Int("count", len(config.Subscriptions)))
		}

		zap.L().Info("Generating handler interface and service_manager")
		if err := generateHandlerInterfaces(config, grpcSvcs, allParsedFiles); err != nil {
			return fmt.Errorf("failed to generate handler interfaces: %w", err)
		}
		if err := generateServiceManager(config, grpcSvcs, allParsedFiles); err != nil {
			return fmt.Errorf("failed to generate service_manager: %w", err)
		}

		// Generate per-topic event-bus subscriber packages.
		if len(config.Subscriptions) > 0 {
			if err := generateGoSubscribers(config); err != nil {
				return fmt.Errorf("failed to generate subscribers: %w", err)
			}
		}
	}

	// Generate gRPC client wrappers — typed client stubs for gRPC client services
	hasGrpcS2SClients := false
	if len(servicesInfo) > 0 {
		clientServices, err := resolveClientServices(config, servicesInfo)
		if err != nil {
			return fmt.Errorf("failed to resolve s2s gRPC client services: %w", err)
		}
		if len(clientServices) > 0 {
			hasGrpcS2SClients = true
			zap.L().Info("Generating Go gRPC client wrappers", zap.Int("count", len(clientServices)))
			generatedClients, err := generateGrpcClients(config, clientServices, tempProtoDir)
			if err != nil {
				return fmt.Errorf("failed to generate gRPC clients: %w", err)
			}
			if len(generatedClients) > 0 {
				if err := generateGrpcClientRoot(config, generatedClients); err != nil {
					return fmt.Errorf("failed to generate root gRPC clients: %w", err)
				}
			}
			// The advisor's model port and the core's adapter over these
			// clients (tacplus#909).
			if err := generateGoAdvisorPort(config, clientServices, generatedClients); err != nil {
				return err
			}
		}
	}
	// Remote S2S clients (tacplus#204): their own group, never the local one.
	if len(servicesInfo) > 0 && len(config.RemoteGrpcS2SClients) > 0 {
		localClients, err := resolveClientServices(config, servicesInfo)
		if err != nil {
			return fmt.Errorf("failed to resolve s2s gRPC client services: %w", err)
		}
		remoteClients := filterServicesByGrpcEntriesExact(servicesInfo, config.RemoteGrpcS2SClients)
		if err := generateRemoteGrpcClients(config, remoteClients, localClients, tempProtoDir); err != nil {
			return err
		}
	}
	if config.AdvisorDir != "" && !hasGrpcS2SClients {
		// Refused: an advisor with no S2S client to its model service.
		if err := generateGoAdvisorPort(config, nil, nil); err != nil {
			return err
		}
	}

	// Generate grpc aggregator (s2sm/internal/grpc/grpc.go) — needed whenever
	// the service has gRPC servers or clients (s2sm.go imports smgrpc).
	// Auto-discovered server services (from SelfPackage) also count.
	hasGrpcServers := len(config.GrpcServers) > 0 || config.GrpcServerAll || len(serverServices) > 0
	if hasGrpcS2SClients || hasGrpcServers {
		if err := generateGrpcAggregator(config, hasGrpcS2SClients); err != nil {
			return fmt.Errorf("failed to generate gRPC aggregator: %w", err)
		}
	}

	// hasClientManagers tracks whether this build emitted any client-facing
	// service manager (c2sm/c2dm/w2sm). When true the build authenticates as a
	// client (CLI/daemon/webapp) and gets the client identity manager (client_im),
	// which mints via the client-reachable C2S exchanger.
	hasClientManagers := false

	// Generate c2sm (client-to-service) gRPC client wrappers
	if len(servicesInfo) > 0 {
		c2sServices, err := resolveC2SClientServices(config, servicesInfo)
		if err != nil {
			return fmt.Errorf("failed to resolve c2s gRPC client services: %w", err)
		}
		if len(c2sServices) > 0 {
			// Temporarily set SmPrefix to "c2sm" for output path
			origPrefix := config.SmPrefix
			config.SmPrefix = "c2sm"
			zap.L().Info("Generating Go c2s gRPC client wrappers", zap.Int("count", len(c2sServices)))
			generatedClients, err := generateGrpcClients(config, c2sServices, tempProtoDir)
			if err != nil {
				config.SmPrefix = origPrefix
				return fmt.Errorf("failed to generate c2s gRPC clients: %w", err)
			}
			if len(generatedClients) > 0 {
				if err := generateGrpcClientRoot(config, generatedClients); err != nil {
					config.SmPrefix = origPrefix
					return fmt.Errorf("failed to generate root c2s gRPC clients: %w", err)
				}
				if err := generateGrpcAggregator(config, true); err != nil {
					config.SmPrefix = origPrefix
					return fmt.Errorf("failed to generate c2s gRPC aggregator: %w", err)
				}
				if err := generateC2SServiceManager(config, generatedClients); err != nil {
					config.SmPrefix = origPrefix
					return fmt.Errorf("failed to generate c2s service manager: %w", err)
				}
				hasClientManagers = true
			}
			config.SmPrefix = origPrefix
		}
	}

	// Generate c2dm (client-to-daemon) gRPC client wrappers when the proto graph
	// declares in-scope service_c2d services (or an explicit GrpcC2DClients allowlist).
	if c2dServices := resolveC2DClientServices(config, servicesInfo); len(c2dServices) > 0 {
		origPrefix := config.SmPrefix
		config.SmPrefix = "c2dm"
		zap.L().Info("Generating Go c2d gRPC client wrappers", zap.Int("count", len(c2dServices)))
		generatedClients, err := generateGrpcClients(config, c2dServices, tempProtoDir)
		if err != nil {
			config.SmPrefix = origPrefix
			return fmt.Errorf("failed to generate c2d gRPC clients: %w", err)
		}
		if len(generatedClients) > 0 {
			if err := generateGrpcClientRoot(config, generatedClients); err != nil {
				config.SmPrefix = origPrefix
				return fmt.Errorf("failed to generate root c2d gRPC clients: %w", err)
			}
			if err := generateGrpcAggregator(config, true); err != nil {
				config.SmPrefix = origPrefix
				return fmt.Errorf("failed to generate c2d gRPC aggregator: %w", err)
			}
			if err := generateC2DServiceManager(config, generatedClients); err != nil {
				config.SmPrefix = origPrefix
				return fmt.Errorf("failed to generate c2d service manager: %w", err)
			}
			hasClientManagers = true
		}
		config.SmPrefix = origPrefix
	}

	// Generate w2sm (web-to-service) W2S client wrappers
	if len(servicesInfo) > 0 {
		w2sServices, err := resolveW2SClientServices(config, servicesInfo)
		if err != nil {
			return fmt.Errorf("failed to resolve w2s client services: %w", err)
		}
		if len(w2sServices) > 0 {
			origPrefix := config.SmPrefix
			config.SmPrefix = "w2sm"
			zap.L().Info("Generating Go w2s clients", zap.Int("count", len(w2sServices)))
			if err := generateW2SClients(w2sServices, tempProtoDir); err != nil {
				config.SmPrefix = origPrefix
				return fmt.Errorf("failed to generate w2s clients: %w", err)
			}
			if err := generateW2SServiceManager(config); err != nil {
				config.SmPrefix = origPrefix
				return fmt.Errorf("failed to generate w2s service manager: %w", err)
			}
			hasClientManagers = true
			config.SmPrefix = origPrefix
		}
	}

	// Emit the client identity manager (client_im) for builds that authenticate
	// as a client (CLI/daemon/webapp): any c2sm/c2dm/w2sm surface. Skip in
	// sys-only mode. client_im mints via the client-reachable C2S exchanger, not
	// the authoritative S2S mint (service_im).
	if hasClientManagers && !config.SysOnly {
		if err := generateClientIdentityManager(config); err != nil {
			return fmt.Errorf("failed to generate client identity manager: %w", err)
		}
	}

	// Generate per-type HTTP clients
	restPackages := resolveRestClientPackages(config, allParsedFiles)
	if len(restPackages) > 0 {
		zap.L().Info("Generating per-type HTTP clients", zap.Int("packages", len(restPackages)))
		generatedRestClients, err := generateRestClients(config, restPackages)
		if err != nil {
			return fmt.Errorf("failed to generate REST clients: %w", err)
		}
		if len(generatedRestClients) > 0 {
			if err := generateRestClientRoot(config, generatedRestClients); err != nil {
				return fmt.Errorf("failed to generate root REST clients: %w", err)
			}
		}
	}

	// Generate the REST -> gRPC dispatch plane for a (spec.service).rest_dispatch
	// build. The gateway and rest_dispatch options sit on the self package's
	// proto, not in tacplus.yaml.
	if config.SelfPackage != "" && len(servicesInfo) > 0 {
		dp, err := parser.NewDescriptorParser(tempProtoDir)
		if err != nil {
			return fmt.Errorf("failed to create descriptor parser for REST dispatch: %w", err)
		}
		config.IsGateway, config.HasRestDispatch = restdispatch.Detect(dp, config.SelfPackage)
		if config.HasRestDispatch {
			zap.L().Info("Generating Go REST dispatch", zap.Bool("isGateway", config.IsGateway))
			if err := generateGoRestDispatch(config, servicesInfo, tempProtoDir); err != nil {
				return fmt.Errorf("failed to generate REST dispatch: %w", err)
			}
		}
	}

	// Generate per-service_store typed disk-persistence helpers (UC1 snapshot +
	// UC2 redo log), wired to the generated ToJSON/FromJSON/Validate. No-op when
	// there are no service_store types.
	if err := generateDiskStore(config, tempProtoDir); err != nil {
		return fmt.Errorf("failed to generate diskstore helpers: %w", err)
	}

	// Generate the top-level registry for the full tacplus build (under types/).
	if err := generateRegistry(config, servicesInfo, tempProtoDir, typesOutputDir, allParsedFiles); err != nil {
		return fmt.Errorf("failed to generate registry: %w", err)
	}

	// Generate state wrappers — owned service gets mutators, imports get read-only.
	// Uses message-first approach: walks proto files directly for service_state annotations
	// rather than iterating servicesInfo (which can miss multi-state-root protos).
	if len(config.States) > 0 || config.AllStates {
		// Generate the shared IM and State sys.
		// Skip in sys-only mode: no token exchange service proto exists.
		if !config.SysOnly {
			if err := generateIdentityManager(config); err != nil {
				return fmt.Errorf("failed to generate identity manager: %w", err)
			}
			if err := generateStateClientLib(config); err != nil {
				return fmt.Errorf("failed to generate stateclient lib: %w", err)
			}
		}

		generatedClients, err := generateStateWrappers(config, tempProtoDir)
		if err != nil {
			return fmt.Errorf("failed to generate state wrappers: %w", err)
		}
		if len(generatedClients) > 0 {
			if err := generateRootStateWrappers(config, generatedClients); err != nil {
				return fmt.Errorf("failed to generate root state wrappers: %w", err)
			}
		}
	}

	// Copy generated helper files
	zap.L().Info("Copying generated helper files")
	if err := copyHelperFiles(builderTempDir, typesOutputDir); err != nil {
		return fmt.Errorf("failed to copy helper files: %w", err)
	}

	// Copy static packages (utils)
	zap.L().Info("Copying static packages")
	if err := copyStaticPackages(config, typesOutputDir); err != nil {
		return fmt.Errorf("failed to copy static packages: %w", err)
	}

	// Clean up stale generated files
	zap.L().Info("Cleaning up stale generated files")
	if err := cleanupStaleFiles(typesOutputDir); err != nil {
		return fmt.Errorf("failed to clean up stale files: %w", err)
	}

	// Final cleanup: Remove stale directories from previous directory structure
	for _, staleDir := range []string{"spec/utils", "spec/types", "spec/interfaces"} {
		fullDir := filepath.Join(typesOutputDir, staleDir)
		if _, err := os.Stat(fullDir); err == nil {
			if err := os.RemoveAll(fullDir); err != nil {
				zap.L().Warn("failed to remove directory", zap.String("path", fullDir), zap.Error(err))
			}
			zap.L().Info("Removed stale directory", zap.String("dir", staleDir))
		}
	}

	// Remove the old top-level registry/ package (replaced by types/registry.go).
	oldRegistryDir := filepath.Join(config.OutputDir, "registry")
	if _, err := os.Stat(oldRegistryDir); err == nil {
		if err := os.RemoveAll(oldRegistryDir); err != nil {
			zap.L().Warn("failed to remove old registry directory", zap.String("path", oldRegistryDir), zap.Error(err))
		} else {
			zap.L().Info("Removed stale registry/ directory")
		}
	}

	// Write library templates
	zap.L().Info("Writing library templates")
	declaredAuds, err := proto.ScanAcceptedAudiences(config.InputDir, config.ServiceLabel())
	if err != nil {
		return fmt.Errorf("failed to scan (spec.service).accepted_audiences: %w", err)
	}
	if err := writeLibTemplates(config, proto.AcceptedAudiencesForHost(config.ServiceLabel(), vsEntries, declaredAuds), svcRPCs); err != nil {
		return fmt.Errorf("failed to write library templates: %w", err)
	}

	// Strip spec.* annotations from output proto files and remove spec.proto.
	// These annotations have already been consumed by the compiler during code generation.
	zap.L().Info("Stripping spec annotations from output protos")
	if err := proto.StripSpecOptionsFromDir(tempProtoDir); err != nil {
		return fmt.Errorf("failed to strip spec options: %w", err)
	}

	if err := formatGeneratedGoFiles(config.OutputDir); err != nil {
		return fmt.Errorf("failed to format generated Go files: %w", err)
	}

	zap.L().Info("Go generation complete!")
	return nil
}

func formatGeneratedGoFiles(root string) error {
	gofmt, err := exec.LookPath("gofmt")
	if err != nil {
		return fmt.Errorf("gofmt not found in PATH")
	}
	var files []string
	if err := fsroot.Walk(root, func(r *os.Root, rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if rel != "." && d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(rel, ".go") {
			files = append(files, filepath.Join(root, rel))
		}
		return nil
	}); err != nil {
		return err
	}
	if len(files) == 0 {
		return nil
	}
	args := append([]string{"-w"}, files...)
	if output, err := exec.Command(gofmt, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("gofmt failed: %w\n%s", err, string(output))
	}
	return nil
}

// protoPackageForPath reads a proto file and extracts the base package name
// (first component before any dot). Returns empty string on error.
func protoPackageForPath(dir, relPath string) string {
	content, err := os.ReadFile(filepath.Join(dir, relPath))
	if err != nil {
		return ""
	}
	re := regexp.MustCompile(`(?m)^package\s+([\w.]+)\s*;`)
	matches := re.FindStringSubmatch(string(content))
	if len(matches) < 2 {
		return ""
	}
	return strings.SplitN(matches[1], ".", 2)[0]
}

// copyProtoFiles copies proto files with go_package options
func copyProtoFiles(config *tactype.Config, tempProtoDir string) ([]string, error) {
	var protoFiles []string

	err := fsroot.Walk(config.InputDir, func(r *os.Root, relPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() || !strings.HasSuffix(relPath, ".proto") {
			return nil
		}
		path := filepath.Join(config.InputDir, relPath)

		protoFiles = append(protoFiles, relPath)

		// Read proto file
		content, err := r.ReadFile(relPath)
		if err != nil {
			return fmt.Errorf("failed to read %s: %w", path, err)
		}

		// Extract package name for go_package option construction.
		// Supports dotted package names (e.g., "baseball.types") from directory-based splitting.
		packageRegex := regexp.MustCompile(`(?m)^package\s+([\w.]+)\s*;`)
		matches := packageRegex.FindStringSubmatch(string(content))
		if len(matches) < 2 {
			return fmt.Errorf("no package declaration found in %s", path)
		}
		fullPackageName := matches[1]
		// Base package name is the first component (e.g., "baseball" from "baseball.types")
		packageName := strings.SplitN(fullPackageName, ".", 2)[0]

		// Construct go_package option from the declared proto package.
		// Proto types go into the output directory:
		//   sys/jwk.proto          -> {base}/types/sys/jwk
		//   services/baseball.proto -> {base}/types/services/baseball/baseball
		//   sys/errors.proto       -> {base}/types/sys/errors
		parentDir := filepath.Dir(relPath)
		var goPackage string

		// Handle service protos (with types/ root prefix)
		// Use packageName (from proto declaration) for the import path — the proto
		// package is the source of truth, not the filename.
		if serviceName, _ := proto.ServiceProtoParts(relPath); serviceName != "" {
			goPackage = fmt.Sprintf("%s/types/%s/%s", config.ModuleBasePath, parentDir, packageName)
		} else if filepath.Base(parentDir) == packageName {
			goPackage = fmt.Sprintf("%s/types/%s", config.ModuleBasePath, parentDir)
		} else {
			goPackage = fmt.Sprintf("%s/types/%s/%s", config.ModuleBasePath, parentDir, packageName)
		}

		// Create output directory
		outputPath := filepath.Join(tempProtoDir, relPath)
		outputDir := filepath.Dir(outputPath)
		if err := os.MkdirAll(outputDir, 0755); err != nil {
			return err
		}

		// Write proto file with go_package option
		f, err := os.Create(outputPath)
		if err != nil {
			return err
		}
		defer f.Close()

		// Write standard generated code header
		fmt.Fprint(f, header.GeneratedHeader(consts.LangGo, relPath))

		// Strip any existing go_package option before inserting our own
		goPackageStripRegex := regexp.MustCompile(`(?m)^option\s+go_package\s*=\s*"[^"]*"\s*;\s*\n?`)
		strippedContent := goPackageStripRegex.ReplaceAllString(string(content), "")

		// Write content with go_package option inserted after package declaration
		modifiedContent := packageRegex.ReplaceAllString(strippedContent,
			fmt.Sprintf("package %s;\noption go_package = \"%s\";", fullPackageName, goPackage))
		fmt.Fprint(f, modifiedContent)

		zap.L().Debug("Copied proto file", zap.String("src", relPath), zap.String("dst", outputPath))
		return nil
	})

	return protoFiles, err
}

// addGoPackageToSysProtos walks tempProtoDir/sys/ and injects go_package options
// into any proto files that don't already have one (e.g., embedded sys protos).
func addGoPackageToSysProtos(config *tactype.Config, tempProtoDir string) error {
	sysDir := filepath.Join(tempProtoDir, "sys")
	if _, err := os.Stat(sysDir); os.IsNotExist(err) {
		return nil
	}

	packageRegex := regexp.MustCompile(`(?m)^package\s+([\w.]+)\s*;`)
	goPackageRegex := regexp.MustCompile(`(?m)^option\s+go_package\s*=`)

	return fsroot.Walk(sysDir, func(r *os.Root, rel string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(rel, ".proto") {
			return err
		}

		content, err := r.ReadFile(rel)
		if err != nil {
			return err
		}

		// Skip if already has go_package
		if goPackageRegex.Match(content) {
			return nil
		}

		relPath := filepath.Join("sys", rel)

		matches := packageRegex.FindStringSubmatch(string(content))
		if len(matches) < 2 {
			return nil
		}
		packageName := strings.SplitN(matches[1], ".", 2)[0]
		parentDir := filepath.Dir(relPath)

		var goPackage string
		if filepath.Base(parentDir) == packageName {
			goPackage = fmt.Sprintf("%s/types/%s", config.ModuleBasePath, parentDir)
		} else {
			goPackage = fmt.Sprintf("%s/types/%s/%s", config.ModuleBasePath, parentDir, packageName)
		}

		modifiedContent := packageRegex.ReplaceAllString(string(content),
			fmt.Sprintf("package %s;\noption go_package = \"%s\";", matches[1], goPackage))

		if err := r.WriteFile(rel, []byte(modifiedContent), 0644); err != nil {
			return err
		}

		zap.L().Debug("Added go_package to sys proto", zap.String("path", relPath))
		return nil
	})
}

// addGoPackageToEmbeddedProtos injects go_package options into embedded proto files
// under the given subdirectory (e.g., "google/api") that don't already have one.
func addGoPackageToEmbeddedProtos(config *tactype.Config, tempProtoDir, subdir string) error {
	dir := filepath.Join(tempProtoDir, subdir)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil
	}

	packageRegex := regexp.MustCompile(`(?m)^package\s+([\w.]+)\s*;`)
	goPackageRegex := regexp.MustCompile(`(?m)^option\s+go_package\s*=`)

	return fsroot.Walk(dir, func(r *os.Root, rel string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(rel, ".proto") {
			return err
		}

		content, err := r.ReadFile(rel)
		if err != nil {
			return err
		}

		if goPackageRegex.Match(content) {
			return nil
		}

		relPath := filepath.Join(subdir, rel)

		matches := packageRegex.FindStringSubmatch(string(content))
		if len(matches) < 2 {
			return nil
		}
		packageName := strings.SplitN(matches[1], ".", 2)[0]
		parentDir := filepath.Dir(relPath)

		var goPackage string
		if filepath.Base(parentDir) == packageName {
			goPackage = fmt.Sprintf("%s/types/%s", config.ModuleBasePath, parentDir)
		} else {
			goPackage = fmt.Sprintf("%s/types/%s/%s", config.ModuleBasePath, parentDir, packageName)
		}

		modifiedContent := packageRegex.ReplaceAllString(string(content),
			fmt.Sprintf("package %s;\noption go_package = \"%s\";", matches[1], goPackage))

		if err := r.WriteFile(rel, []byte(modifiedContent), 0644); err != nil {
			return err
		}

		zap.L().Debug("Added go_package to embedded proto", zap.String("path", relPath))
		return nil
	})
}

// generateProtoCode runs protoc to generate .pb.go files
func generateProtoCode(config *tactype.Config, protoFiles []string, tempProtoDir string, typesOutputDir string) error {
	// Every directory made and file moved goes through outRoot, so a symlink
	// under typesOutputDir cannot send protoc's output out of it.
	outRoot, err := fsroot.Open(typesOutputDir)
	if err != nil {
		return err
	}
	defer outRoot.Close()
	for _, protoFile := range protoFiles {
		relPath := protoFile

		parentDir := filepath.Dir(relPath)

		// Read the proto file to get the package name (use raw path for file I/O)
		protoPath := filepath.Join(tempProtoDir, relPath)
		content, err := os.ReadFile(protoPath)
		if err != nil {
			return fmt.Errorf("failed to read %s: %w", relPath, err)
		}
		packageRegex := regexp.MustCompile(`(?m)^package\s+([\w.]+)\s*;`)
		matches := packageRegex.FindStringSubmatch(string(content))
		if len(matches) < 2 {
			return fmt.Errorf("no package declaration found in %s", relPath)
		}
		fullPackageName := matches[1]
		packageName := strings.SplitN(fullPackageName, ".", 2)[0]

		// Handle service protos — use proto package name for directory, not filename
		var subdir string
		if serviceName, _ := proto.ServiceProtoParts(relPath); serviceName != "" {
			subdir = filepath.Join(parentDir, packageName)
		} else if filepath.Base(parentDir) == packageName {
			subdir = parentDir
		} else {
			subdir = filepath.Join(parentDir, packageName)
		}
		outputDir := filepath.Join(typesOutputDir, subdir)
		if err := outRoot.MkdirAll(subdir, 0755); err != nil {
			return err
		}

		zap.L().Debug("Building Go", zap.String("proto", protoFile), zap.String("outputDir", outputDir))

		args := []string{
			"--go_out=" + outputDir,
			"--go_opt=paths=source_relative",
			"--proto_path=" + tempProtoDir,
		}
		if config.ProtocGenGo != "" {
			args = append([]string{"--plugin=protoc-gen-go=" + config.ProtocGenGo}, args...)
		}
		args = append(args, relPath)

		cmd := exec.Command(config.ProtocPath, args...)

		// Log the command being executed
		zap.L().Debug("Running protoc", zap.String("cmd", config.ProtocPath), zap.Strings("args", cmd.Args[1:]))

		output, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("protoc failed for %s: %w\n%s", protoFile, err, string(output))
		}

		// Move the generated file from nested path to target location.
		// protoc generates at: outputDir/relPath (with .pb.go instead of .proto).
		// Use the natural protoc output name (e.g., ballsports.pb.go, types.pb.go).
		generatedFile := filepath.Join(subdir, relPath[:len(relPath)-6]+".pb.go")
		baseName := filepath.Base(relPath[:len(relPath)-6]) + ".pb.go"
		targetFile := filepath.Join(outputDir, baseName)
		if err := outRoot.Rename(generatedFile, filepath.Join(subdir, baseName)); err != nil {
			return fmt.Errorf("failed to rename %s to %s: %w", generatedFile, filepath.Base(targetFile), err)
		}

		// Replace protoc-gen-go header with our consistent tacplus header
		if err := header.ReplaceProtocHeader(targetFile, consts.LangGo, "package"); err != nil {
			return fmt.Errorf("failed to replace protoc header in %s: %w", targetFile, err)
		}

		// Remove any subdirectories created by protoc
		if err := removeSubdirs(outRoot, subdir); err != nil {
			return err
		}

	}

	return nil
}

// ServiceInfo holds information about a generated gRPC service
type ServiceInfo struct {
	ProtoFile   string
	PackageName string // Go package name from proto declaration (e.g. "ironmaiden")
	DirName     string // Directory name from proto package (e.g. "ironmaiden"); used in import paths
	ServiceName string
	GrpcName    string // service identity used for routing (defaults to proto package)
	// HasMcp is true when the service publishes MCP tools. An MCP-only service
	// (no service_s2s/service_c2s/service_c2d, so GrpcName is empty) still
	// carries a synthesized MCP session carrier RPC and needs a wrapper, a
	// Handler entry and a ServiceManager mount like any other gRPC service.
	HasMcp        bool
	HostLabel     string // physical service hosting this virtual service, from service_s2s tag
	EventLabel    string // physical service routing label from spec.event_label
	OutputDir     string
	ParentDir     string
	Config        *tactype.Config
	ReadOnly      bool     // true for :ro (accessors only, no mutators)
	WriteOnce     bool     // true for :worm (write-once read-many: set/add/publish but no lock/delete)
	AuthDisabled  bool     // true when authorization is disabled by proto annotations
	AuthAnyUser   bool     // true when service uses auth_any_user (verified token plus fixed namespace gate)
	AuthServices  []string // S2S: allowed caller identities (service-level default)
	HasMethodAuth bool     // true if any per-method auth metadata must be registered
	// RemoteAuthServices: (spec.service_s2s).remote_auth_services, the
	// services admitted from another site (tacplus#204).
	RemoteAuthServices []string
	// HasRequiresDevice is true when any gRPC-callable method declares
	// (spec.rpc).requires_device, so this service's wrapper carries the
	// device-approval gate and the ServiceManager must wire the check into it.
	HasRequiresDevice bool
	// HasTenantRoute is true when any gRPC-callable method declares
	// (spec.rpc).route_field: the wrapper carries the tenant routing backstop,
	// which the ServiceManager wires to the authorizer's CheckRoute.
	HasTenantRoute bool
	IsS2S          bool   // true when this is a service-to-service service
	IsC2D          bool   // true when this is a client-to-daemon service
	C2DSocketPath  string // service_c2d socket_path: unix socket the daemon binds (required, no default)
	IsSMB          bool   // true when this service has spec.smb
	SmbRoot        spec.SmbRoot
	// SynthesizedKind is WHICH tacplus-generated surface this is
	// (parser.SynthesizedKind*), empty for hand-authored services. Carried so the
	// token-minter gate can tell a generated STATE service (the process must reach
	// its state host, so it needs an S2S identity) from a generated STORE service
	// (a c2d daemon may never serve or call one).
	SynthesizedKind string
}

// ImportDirName returns the directory name to use in Go import paths.
// Uses the proto package name (not the filename) as the source of truth.
func (s ServiceInfo) ImportDirName() string {
	if s.DirName != "" {
		return s.DirName
	}
	return s.PackageName
}

// filterServicesByGrpcEntries returns services whose ProtoFile matches any gRPC entry's ProtoFile.
// AuthDisabled from the matching GrpcEntry is propagated to the ServiceInfo.
func filterServicesByGrpcEntries(servicesInfo []ServiceInfo, entries []tactype.GrpcEntry) []ServiceInfo {
	type entryMeta struct {
		match        bool
		authDisabled bool
	}
	protoSet := make(map[string]entryMeta)
	for _, fe := range entries {
		existing := protoSet[fe.ProtoFile]
		existing.match = true
		if fe.AuthDisabled {
			existing.authDisabled = true
		}
		protoSet[fe.ProtoFile] = existing
	}
	var result []ServiceInfo
	for _, svc := range servicesInfo {
		if meta, ok := protoSet[svc.ProtoFile]; ok {
			if meta.authDisabled {
				svc.AuthDisabled = true
			}
			result = append(result, svc)
		}
	}
	return result
}

// filterServicesByGrpcEntriesExact returns services matching explicit proto and
// service entries. W2S uses this to avoid accidentally generating unrelated
// services that share a proto file with a selected client dependency.
func filterServicesByGrpcEntriesExact(servicesInfo []ServiceInfo, entries []tactype.GrpcEntry) []ServiceInfo {
	type key struct{ proto, svc string }
	type entryMeta struct {
		match        bool
		authDisabled bool
	}
	wanted := make(map[key]entryMeta)
	for _, fe := range entries {
		k := key{proto: fe.ProtoFile, svc: fe.ServiceName}
		existing := wanted[k]
		existing.match = true
		if fe.AuthDisabled {
			existing.authDisabled = true
		}
		wanted[k] = existing
	}
	var result []ServiceInfo
	for _, svc := range servicesInfo {
		meta, ok := wanted[key{proto: svc.ProtoFile, svc: svc.ServiceName}]
		if !ok {
			meta, ok = wanted[key{proto: svc.ProtoFile, svc: ""}]
		}
		if !ok || !meta.match {
			continue
		}
		if meta.authDisabled {
			svc.AuthDisabled = true
		}
		result = append(result, svc)
	}
	return result
}

// resolveServerServices returns the services that should get server wrappers.
// If GrpcServerAll, returns all services from gRPC-annotated proto files.
// If GrpcServers is set, filters to matching services.
// Otherwise returns nil.
func resolveServerServices(config *tactype.Config, servicesInfo []ServiceInfo) ([]ServiceInfo, error) {
	// A topic's synthesized <Record>BusStateService is hosted by the EventBus
	// broker its label names, never by the package that declares the record.
	// The owner keeps the publish client only; a wrapper, handler method and
	// registration here would also run the store-epoch refusal on a streamed
	// write (issue #112). Ordinary state roots are still hosted by their owner.
	var hostable []ServiceInfo
	for _, svc := range servicesInfo {
		if svc.SynthesizedKind == parser.SynthesizedKindState && svc.EventLabel != "" {
			continue
		}
		hostable = append(hostable, svc)
	}
	servicesInfo = hostable

	if config.GrpcServerAll {
		return filterGrpcAnnotated(config, servicesInfo)
	}
	// Auto-discover own-package services, plus HOSTED VSERVICES — services
	// defined in another package whose (spec.service_s2s).label names this
	// package as their physical host — when SelfPackage is set. Both halves are
	// what Java and Rust resolve through service.ResolveServerServices; Go
	// carries a ServiceInfo of its own shape and so cannot call it, but the
	// "is this mine to host" question is answered once, by
	// service.IsHostedVService, rather than re-derived here.
	//
	// Synthetic GrpcServers entries (auto-injected for store services like
	// timeseries_mutation) are additive so other own-package services aren't
	// silently dropped.
	var result []ServiceInfo
	if config.SelfPackage != "" {
		for _, svc := range servicesInfo {
			// An MCP-only service has no GrpcName but a synthesized session
			// carrier RPC to host; mount it like any other gRPC service.
			if (svc.GrpcName == "" && !svc.HasMcp) || svc.IsC2D {
				continue
			}
			if svc.PackageName != config.SelfPackage &&
				!service.IsHostedVService(svc.HostLabel, svc.PackageName, config.SelfPackage) {
				continue
			}
			result = append(result, svc)
		}
	}
	if len(config.GrpcServers) > 0 {
		for _, extra := range filterServicesByGrpcEntries(servicesInfo, config.GrpcServers) {
			if extra.IsC2D {
				continue
			}
			dup := false
			for _, r := range result {
				if r.ProtoFile == extra.ProtoFile && r.ServiceName == extra.ServiceName {
					dup = true
					break
				}
			}
			if !dup {
				result = append(result, extra)
			}
		}
	}
	return result, nil
}

// resolveClientServices returns the services that should get s2s gRPC client wrappers.
func resolveClientServices(config *tactype.Config, servicesInfo []ServiceInfo) ([]ServiceInfo, error) {
	if config.GrpcS2SClientAll {
		all, err := filterGrpcAnnotated(config, servicesInfo)
		return dropRefusedS2SClients(config, all), err
	}
	if len(config.GrpcS2SClients) > 0 {
		return filterServicesByGrpcEntries(servicesInfo, config.GrpcS2SClients), nil
	}
	return nil, nil
}

// dropRefusedS2SClients leaves out of all_grpc_s2s_clients' set the services
// the product layer refuses this service (tactype.Config.S2SClientRefused):
// all clients are never a client for a refused edge.
func dropRefusedS2SClients(config *tactype.Config, servicesInfo []ServiceInfo) []ServiceInfo {
	var result []ServiceInfo
	for _, svc := range servicesInfo {
		if !config.S2SClientRefused(svc.ProtoFile, svc.ServiceName) {
			result = append(result, svc)
		}
	}
	return result
}

// resolveC2SClientServices returns the services that should get c2s gRPC client wrappers.
func resolveC2SClientServices(config *tactype.Config, servicesInfo []ServiceInfo) ([]ServiceInfo, error) {
	if len(config.GrpcC2SClients) > 0 {
		return filterServicesByGrpcEntries(servicesInfo, config.GrpcC2SClients), nil
	}
	return nil, nil
}

// resolveW2SClientServices returns the services that should get w2s gRPC client wrappers.
func resolveW2SClientServices(config *tactype.Config, servicesInfo []ServiceInfo) ([]ServiceInfo, error) {
	if len(config.GrpcW2SClients) > 0 {
		return filterServicesByGrpcEntriesExact(servicesInfo, config.GrpcW2SClients), nil
	}
	return nil, nil
}

// resolveC2DClientServices returns the services that should get c2d
// (client-to-daemon) gRPC client wrappers.
func resolveC2DClientServices(config *tactype.Config, servicesInfo []ServiceInfo) []ServiceInfo {
	if len(config.GrpcC2DClients) > 0 {
		return filterC2DAnnotated(filterServicesByGrpcEntriesExact(servicesInfo, config.GrpcC2DClients))
	}

	var result []ServiceInfo
	for _, svc := range servicesInfo {
		if !svc.IsC2D {
			continue
		}
		if config.SelfPackage == "" || svc.PackageName == config.SelfPackage {
			result = append(result, svc)
		}
	}
	return result
}

// resolveC2DServerServices returns the own-package service_c2d services the
// ServiceManager hosts on its c2d socket server (see
// service.ResolveC2DServerServices, which Java and Rust resolve through).
func resolveC2DServerServices(config *tactype.Config, servicesInfo []ServiceInfo) []ServiceInfo {
	var result []ServiceInfo
	for _, svc := range servicesInfo {
		if service.IsC2DServer(svc.IsC2D, svc.GrpcName != "", svc.PackageName, config.SelfPackage) {
			result = append(result, svc)
		}
	}
	return result
}

func filterC2DAnnotated(servicesInfo []ServiceInfo) []ServiceInfo {
	var result []ServiceInfo
	for _, svc := range servicesInfo {
		if svc.IsC2D {
			result = append(result, svc)
		}
	}
	return result
}

// filterGrpcAnnotated returns all services from proto files that have gRPC annotations
// or event-annotated messages (service_event). Event messages generate
// gRPC-accessible state services, unlike plain service_state messages which are
// consumed only through the state client layer.
func filterGrpcAnnotated(config *tactype.Config, servicesInfo []ServiceInfo) ([]ServiceInfo, error) {
	if config.FlatProtoDir == "" {
		return nil, nil
	}
	p, err := parser.NewDescriptorParser(config.FlatProtoDir)
	if err != nil {
		return nil, fmt.Errorf("failed to create descriptor parser for gRPC service detection: %w", err)
	}

	// Find proto files that have at least one S2S/C2S gRPC service
	// OR at least one message with a service_event annotation (events generate
	// gRPC-accessible state services). Plain service_state is excluded — those
	// services are consumed through the state client layer, not gRPC wrappers.
	// C2D services are local daemon IPC and must not be hosted by S2SM.
	grpcProtos := make(map[string]bool)
	for _, svc := range servicesInfo {
		if svc.IsC2D {
			continue
		}
		if grpcProtos[svc.ProtoFile] {
			continue
		}
		protoPath := filepath.Join(config.FlatProtoDir, svc.ProtoFile)
		fd, err := p.GetFileDescriptor(protoPath)
		if err != nil {
			continue
		}
		for _, s := range fd.Services {
			if s.GrpcName != "" {
				grpcProtos[svc.ProtoFile] = true
				break
			}
		}
		if !grpcProtos[svc.ProtoFile] {
			for _, msg := range fd.Messages {
				if ann, ok := msg.Annotations["service_event"]; ok && ann.StringValue != "" {
					grpcProtos[svc.ProtoFile] = true
					break
				}
			}
		}
	}

	var result []ServiceInfo
	for _, svc := range servicesInfo {
		if !svc.IsC2D && grpcProtos[svc.ProtoFile] {
			result = append(result, svc)
		}
	}
	return result, nil
}

// deriveGoServiceAuthFlags derives a service's auth_any_user and
// HasMethodAuth flags from its own annotation plus its methods'.
//
// auth_any_user: true if the service or ANY non-MCP method has it (the service
// needs authenticate-at-or-below wiring).
//
// hasMethodAuth answers one question only: will generateServiceWrapper emit a
// Register<Svc>MethodAuth function for this service? The ServiceManager
// template calls that function whenever the flag is set, so the conditions
// below must mirror the methodAuthLines conditions in servicewrapper.go
// exactly — a flag set for a method the wrapper writes no line for makes the
// generated ServiceManager call a function that was never defined.
func deriveGoServiceAuthFlags(service parser.ServiceDescriptor) (anyUser bool, hasMethodAuth bool) {
	anyUser = service.AuthAnyUser
	for _, m := range service.Methods {
		// An MCP tool has no generated gRPC wrapper, so it contributes
		// nothing to the wrapper's auth surface — no per-method auth
		// registration, no service-level any-user widening.
		if m.IsMcp {
			continue
		}
		if m.AuthAnyUser {
			anyUser = true
		}
		// A service-level auth_services default is written as one SetMethodAuth
		// line per gRPC-callable rpc, so it is claimed here per surviving
		// method rather than once for the service: a service with no RPCs at
		// all — or none left after the MCP skip above — produces no line, and
		// claiming HasMethodAuth for it would make the ServiceManager call a
		// Register<Svc>MethodAuth that was never generated.
		if len(service.AuthServices) > 0 {
			hasMethodAuth = true
		}
		if len(m.AuthServices) > 0 {
			hasMethodAuth = true
		}
		if len(m.AuthActors) > 0 {
			hasMethodAuth = true
		}
		// Mirrors the SetMethodRemoteAuth line (tacplus#204).
		if len(parser.RemoteAuthForMethod(service.RemoteAuthServices, m.AuthServices)) > 0 {
			hasMethodAuth = true
		}
		// Mirrors the SetMethodTargetNamespaceField condition in
		// servicewrapper.go: an auth_any_user method uses
		// target_namespace_field as a fixed namespace literal in its own gate
		// and registers nothing, so it must not set the flag here.
		if m.TargetNamespaceField != "" && !m.AuthAnyUser {
			hasMethodAuth = true
		}
		// Mirrors the SetMethodRouteField / SetMethodAnyTenant lines.
		if m.RouteField != nil || m.AnyTenant {
			hasMethodAuth = true
		}
	}
	return anyUser, hasMethodAuth
}

// goServiceHasTenantRoute reports whether any of a service's gRPC-callable
// methods declares (spec.rpc).route_field, so its wrapper carries the tenant
// routing backstop and the ServiceManager must wire it. An MCP tool is skipped
// for the same reason as in deriveGoServiceAuthFlags.
func goServiceHasTenantRoute(service parser.ServiceDescriptor) bool {
	for _, m := range service.Methods {
		if m.IsMcp {
			continue
		}
		if m.RouteField != nil {
			return true
		}
	}
	return false
}

// goServiceHasRequiresDevice reports whether any of a service's gRPC-callable
// methods declares (spec.rpc).requires_device. An MCP tool is skipped for the
// same reason it is skipped in deriveGoServiceAuthFlags: it has no generated
// gRPC wrapper, so it contributes nothing to the wrapper's gate surface.
func goServiceHasRequiresDevice(service parser.ServiceDescriptor) bool {
	for _, m := range service.Methods {
		if m.IsMcp {
			continue
		}
		if m.HasDeviceGate() {
			return true
		}
	}
	return false
}

// generateGrpcCode runs protoc-gen-go-grpc to generate gRPC service stubs.
// gRPC stubs are placed in the services/ subdirectory alongside wrappers.
// Uses comprehensive M= flags so protoc-gen-go-grpc generates correct imports natively.
// Returns a list of services that were generated.
func generateGrpcCode(config *tactype.Config, protoFiles []string, tempProtoDir string, typesOutputDir string) ([]ServiceInfo, error) {
	// The staged protos are rewritten through protoRoot and protoc's output
	// placed through outRoot: a symlink under either cannot redirect a write.
	protoRoot, err := os.OpenRoot(tempProtoDir)
	if err != nil {
		return nil, err
	}
	defer protoRoot.Close()
	outRoot, err := fsroot.Open(typesOutputDir)
	if err != nil {
		return nil, err
	}
	defer outRoot.Close()
	// Check if protoc-gen-go-grpc is available
	if _, err := exec.LookPath("protoc-gen-go-grpc"); err != nil {
		return nil, fmt.Errorf("protoc-gen-go-grpc not found in PATH; install with: go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest")
	}

	// Create DescriptorParser for robust proto parsing
	parser, err := parser.NewDescriptorParser(tempProtoDir)
	if err != nil {
		return nil, fmt.Errorf("failed to create descriptor parser: %w", err)
	}

	var servicesInfo []ServiceInfo

	for _, protoFile := range protoFiles {
		relPath := protoFile

		// Use DescriptorParser to check for proto-buddy generation annotation
		// This is the robust, accurate way - no regex fragility, no directory assumptions
		protoPath := filepath.Join(tempProtoDir, relPath)
		fileDesc, err := parser.GetFileDescriptor(protoPath)
		if err != nil {
			return nil, fmt.Errorf("failed to parse %s: %w", relPath, err)
		}

		// Generate gRPC stubs for all proto files that have service definitions.
		if len(fileDesc.Services) == 0 {
			continue
		}

		isLibWithService := strings.HasPrefix(relPath, "sys/")
		isVirtualService := proto.IsVirtualServiceProto(relPath)

		parentDir := filepath.Dir(relPath)
		filename := strings.TrimSuffix(filepath.Base(relPath), ".proto")
		fullPackageName := fileDesc.Package
		// Base package name: first component of dotted package (e.g., "baseball" from "baseball.services")
		packageName := strings.SplitN(fullPackageName, ".", 2)[0]

		// Dead check removed: no proto files use `package services;` or
		// `package clients;`. The proto package name is always the real
		// service name (e.g., `package baseball;`).

		dirPackageName := packageName

		// Handle service protos and other patterns
		// Use proto package name for directory, not filename
		var subdir string
		if serviceName, _ := proto.ServiceProtoParts(relPath); serviceName != "" {
			subdir = filepath.Join(parentDir, dirPackageName)
		} else if isVirtualService {
			// Virtual service gRPC stubs go in same package as types (like service protos)
			subdir = filepath.Join(parentDir, dirPackageName)
		} else if isLibWithService {
			// Lib gRPC stubs go in same package as types
			subdir = filepath.Join(parentDir, dirPackageName)
		} else if filepath.Base(parentDir) == dirPackageName {
			subdir = filepath.Join(parentDir, "services")
		} else {
			subdir = filepath.Join(parentDir, dirPackageName, "services")
		}
		outputDir := filepath.Join(typesOutputDir, subdir)
		if err := outRoot.MkdirAll(subdir, 0755); err != nil {
			return nil, err
		}

		zap.L().Debug("Building gRPC", zap.String("proto", protoFile), zap.String("outputDir", outputDir))

		// Construct go_package paths (with types/ root prefix)
		// Use proto package name for import paths, not filename
		var grpcImportPath string
		if serviceName, _ := proto.ServiceProtoParts(relPath); serviceName != "" {
			grpcImportPath = fmt.Sprintf("%s/types/%s/%s", config.ModuleBasePath, parentDir, dirPackageName)
		} else if isVirtualService {
			// Virtual service gRPC stubs go in same package as types
			grpcImportPath = fmt.Sprintf("%s/types/%s/%s", config.ModuleBasePath, parentDir, dirPackageName)
		} else if isLibWithService {
			// Lib gRPC stubs go in same package as types — no separate services/ dir
			grpcImportPath = fmt.Sprintf("%s/types/%s/%s", config.ModuleBasePath, parentDir, dirPackageName)
		} else if filepath.Base(parentDir) == dirPackageName {
			grpcImportPath = fmt.Sprintf("%s/types/%s/services", config.ModuleBasePath, parentDir)
		} else {
			grpcImportPath = fmt.Sprintf("%s/types/%s/%s/services", config.ModuleBasePath, parentDir, dirPackageName)
		}
		// Lib gRPC stubs are same-package — use lib package name, not "services"
		// Main service gRPC stubs are same-package (merged proto file)
		// Virtual service gRPC stubs are same-package
		// Watch proto gRPC stubs stay in "services" package
		grpcPackageName := "services"
		if isLibWithService {
			grpcPackageName = dirPackageName
		}
		if isVirtualService {
			grpcPackageName = packageName
		}
		if serviceName, _ := proto.ServiceProtoParts(relPath); serviceName != "" {
			grpcPackageName = packageName
		}

		// Read proto file content for go_package modification
		content, err := protoRoot.ReadFile(relPath)
		if err != nil {
			return nil, fmt.Errorf("failed to read %s: %w", protoPath, err)
		}

		// REGEX USAGE RATIONALE: Modify go_package option in proto file
		//
		// Why regex here:
		// - We need to temporarily modify the go_package option in a proto file
		// - This is a simple find-replace of one line: 'option go_package = "...";'
		// - The modified file is used for protoc generation, then we restore it
		// - This is a build-time text substitution on a well-defined line
		// - Parsing the entire proto with DescriptorParser would be overkill for changing one line
		//
		// What we're doing:
		// - Change: option go_package = "X";
		// - To:     option go_package = "grpc_import_path;services";
		// - This forces protoc-gen-go-grpc to generate code in a different package
		// - Which makes it import the types package (instead of being in the same package)
		//
		// Pattern explanation: `option go_package = "[^"]+";`
		// - Matches the entire go_package option line
		// - [^"]+: Any characters except quotes (the import path)
		//
		// Alternative considered: Proto file parsing
		// - Would require parsing entire file just to change one line
		// - Regex is simpler and faster for this specific use case
		//
		// Temporarily modify the proto file to use the grpc package with "services" Go name
		// This forces protoc-gen-go-grpc to import the types package
		goPackageRegex := regexp.MustCompile(`option go_package = "[^"]+";`)
		modifiedContent := goPackageRegex.ReplaceAllString(string(content),
			fmt.Sprintf(`option go_package = "%s;%s";`, grpcImportPath, grpcPackageName))

		// Save original content before modifying go_package
		originalContent := content

		// Write modified content back to the temp proto file
		if err := protoRoot.WriteFile(relPath, []byte(modifiedContent), 0644); err != nil {
			return nil, err
		}

		// Build comprehensive M= flags for ALL proto files so protoc-gen-go-grpc
		// generates correct import paths natively (no post-processing needed).
		args := []string{
			"--go-grpc_out=" + outputDir,
			"--go-grpc_opt=paths=source_relative",
		}
		// Map the current proto to its gRPC output path (where the generated code goes)
		moduleMapping := fmt.Sprintf("M%s=%s", relPath, grpcImportPath)
		args = append(args, "--go-grpc_opt="+moduleMapping)
		// Add M= flags for all imported protos to ensure correct cross-package imports.
		// Use proto package names for import paths, not filenames.
		for _, pf := range protoFiles {
			if pf == relPath {
				continue // already mapped above
			}
			pfNorm := filepath.ToSlash(pf)
			var mPath string
			if sn, _ := proto.ServiceProtoParts(pf); sn != "" {
				// Use proto package name for the import path
				pfPkg := protoPackageForPath(tempProtoDir, pf)
				if pfPkg == "" || pfPkg == "services" {
					pfPkg = sn // fallback for package services; or unparseable
				}
				pfParent := filepath.Dir(filepath.ToSlash(pf))
				mPath = fmt.Sprintf("%s/types/%s/%s", config.ModuleBasePath, pfParent, pfPkg)
			} else if proto.IsVirtualServiceProto(pf) {
				// Virtual service protos: same-package gRPC stubs (like service protos)
				pfPkg := protoPackageForPath(tempProtoDir, pf)
				if pfPkg == "" {
					pfPkg = strings.TrimSuffix(filepath.Base(pf), ".proto")
				}
				pfParent := filepath.Dir(filepath.ToSlash(pf))
				mPath = fmt.Sprintf("%s/types/%s/%s", config.ModuleBasePath, pfParent, pfPkg)
			} else if strings.HasPrefix(pfNorm, "sys/") {
				pfPkg := protoPackageForPath(tempProtoDir, pf)
				if pfPkg == "" {
					pfPkg = strings.TrimSuffix(filepath.Base(pf), ".proto")
				}
				mPath = fmt.Sprintf("%s/types/sys/%s", config.ModuleBasePath, pfPkg)
			} else if strings.HasPrefix(pfNorm, "common/") {
				pfPkg := protoPackageForPath(tempProtoDir, pf)
				if pfPkg == "" {
					pfPkg = strings.TrimSuffix(filepath.Base(pf), ".proto")
				}
				pfParentDir := filepath.Dir(pfNorm)
				if filepath.Base(pfParentDir) == pfPkg {
					mPath = fmt.Sprintf("%s/types/%s", config.ModuleBasePath, pfParentDir)
				} else {
					mPath = fmt.Sprintf("%s/types/%s/%s", config.ModuleBasePath, pfParentDir, pfPkg)
				}
			}
			if mPath != "" {
				args = append(args, fmt.Sprintf("--go-grpc_opt=M%s=%s", pf, mPath))
			}
		}
		args = append(args, "--proto_path="+tempProtoDir, relPath)

		// Run protoc with go-grpc plugin
		cmd := exec.Command(config.ProtocPath, args...)

		// Log the command being executed
		zap.L().Debug("Running protoc-gen-go-grpc", zap.String("cmd", config.ProtocPath), zap.Strings("args", cmd.Args[1:]))

		output, err := cmd.CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("protoc-gen-go-grpc failed for %s: %w\n%s", protoFile, err, string(output))
		}

		// Move the generated file from nested path to target location.
		generatedFile := filepath.Join(subdir, relPath[:len(relPath)-6]+"_grpc.pb.go") // Remove .proto, add _grpc.pb.go
		if err := outRoot.Rename(generatedFile, filepath.Join(subdir, filename+"_grpc.pb.go")); err != nil {
			// File might already be in the correct location
			if !os.IsNotExist(err) {
				return nil, fmt.Errorf("failed to rename %s: %w", generatedFile, err)
			}
		}

		// Remove any subdirectories created by protoc
		if err := removeSubdirs(outRoot, subdir); err != nil {
			return nil, err
		}

		// Replace protoc-gen-go-grpc header with our consistent tacplus header
		grpcFile := filepath.Join(outputDir, filename+"_grpc.pb.go")
		if err := header.ReplaceProtocHeader(grpcFile, consts.LangGo, "package"); err != nil {
			return nil, fmt.Errorf("failed to replace protoc header in %s: %w", grpcFile, err)
		}

		// Restore original proto file content so subsequent iterations see correct go_package
		if err := protoRoot.WriteFile(relPath, originalContent, 0644); err != nil {
			return nil, fmt.Errorf("failed to restore original proto file %s: %w", protoPath, err)
		}

		// Record service information for each service found (from DescriptorParser).
		protoFileForInfo := protoFile
		parentDirForInfo := parentDir
		dirNameForInfo := dirPackageName
		if serviceName, _ := proto.ServiceProtoParts(relPath); serviceName != "" {
			// Service/client protos: use actual parent dir to avoid double nesting.
			parentDirForInfo = parentDir
			// DirName uses proto package name for directory paths
			dirNameForInfo = dirPackageName
		}
		for _, service := range fileDesc.Services {
			anyUser, hasMethodAuth := deriveGoServiceAuthFlags(service)
			servicesInfo = append(servicesInfo, ServiceInfo{
				ProtoFile:          protoFileForInfo,
				PackageName:        packageName,
				DirName:            dirNameForInfo,
				ServiceName:        service.Name,
				GrpcName:           service.GrpcName,
				HasMcp:             service.HasMcpRpcs,
				HostLabel:          service.HostLabel,
				EventLabel:         service.EventLabel,
				OutputDir:          outputDir,
				ParentDir:          parentDirForInfo,
				Config:             config,
				AuthDisabled:       service.AuthDisabled,
				AuthAnyUser:        anyUser,
				AuthServices:       service.AuthServices,
				RemoteAuthServices: service.RemoteAuthServices,
				HasMethodAuth:      hasMethodAuth,
				HasRequiresDevice:  goServiceHasRequiresDevice(service),
				HasTenantRoute:     goServiceHasTenantRoute(service),
				IsS2S:              service.IsS2S,
				IsC2D:              service.IsC2D,
				C2DSocketPath:      service.C2DSocketPath,
				IsSMB:              service.IsSMB,
				SmbRoot:            service.SmbRoot,
				SynthesizedKind:    service.SynthesizedKind,
			})
		}
	}

	if len(servicesInfo) == 0 {
		zap.L().Info("No services found in proto files, skipping gRPC generation")
	}

	return servicesInfo, nil
}

// s2sGenerationEnabled reports whether this build emits a service-to-service
// surface, and therefore whether the generated ServiceManager will need an S2S
// identity (which is what ValidateTokenMinters polices).
//
// Synthesized STORE services do not count. spec.service_store synthesizes one
// <Msg>StoreService per record and emits each as S2S, so a c2d-only daemon that
// declares records — and uses only the s2sm/diskstore helpers, never the store
// services — was reported as having an S2S surface and hard-failed generation
// with "no authoritative (spec.token_minter) service is declared". sideband2 is
// the concrete case.
//
// Synthesized STATE services DO count, which is why this tests the kind rather
// than Synthesized: a service with a state root must reach its state host, so it
// genuinely needs an S2S identity, and dropping every synthesized service from
// this gate would have silently stopped requiring a minter for that whole class.
func s2sGenerationEnabled(config *tactype.Config, serverServices []ServiceInfo) bool {
	if config.GrpcS2SClientAll || len(config.GrpcS2SClients) > 0 {
		return true
	}
	for _, svc := range serverServices {
		if svc.IsS2S && svc.SynthesizedKind != parser.SynthesizedKindStore {
			return true
		}
	}
	return false
}

// copyHelperFiles copies generated helper files from builder output
func copyHelperFiles(builderTempDir, outputDir string) error {
	golangDir := filepath.Join(builderTempDir, "golang")
	if _, err := os.Stat(golangDir); os.IsNotExist(err) {
		zap.L().Info("No helper files generated")
		return nil
	}

	// Walk through all generated files
	return fsroot.Walk(golangDir, func(r *os.Root, relPath string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		// Only copy helpers.go, graph_*.go, timeseries_*.go, extraction_*.go, and test files
		isTestFile := strings.HasSuffix(relPath, "_test.go")
		isGeneratedCode := strings.HasSuffix(relPath, "helpers.go")
		isTimeseriesHelper := strings.HasPrefix(filepath.Base(relPath), "timeseries_") && strings.HasSuffix(relPath, ".go")
		isExtractionHelper := strings.HasPrefix(filepath.Base(relPath), "extraction_") && strings.HasSuffix(relPath, ".go")

		if !isGeneratedCode && !isTestFile && !isTimeseriesHelper && !isExtractionHelper {
			return nil
		}

		dstFile := filepath.Join(outputDir, relPath)
		if err := fsroot.MkdirAll(outputDir, filepath.Dir(dstFile), 0755); err != nil {
			return err
		}

		if err := copyFile(r, relPath, outputDir, dstFile); err != nil {
			return err
		}
		zap.L().Debug("Copied helper file", zap.String("path", relPath))
		return nil
	})
}

// copyStaticPackages copies static packages to the output directory.
// - errors.go → types/sys/errors/ (error constructors, depends on Error proto type)
// - utils.go, validation.go, validation_test.go → utils/ (common utilities, sibling to types/)
func copyStaticPackages(config *tactype.Config, outputDir string) error {
	// Resolve the errors import path for template substitution
	errorsImportPath := config.TypesModulePath() + "/types/sys/errors"

	// errors.go goes to types/sys/errors/ (same package as errors.pb.go)
	errorsDir := filepath.Join(outputDir, "sys", "errors")
	if err := os.MkdirAll(errorsDir, 0755); err != nil {
		return fmt.Errorf("failed to create directory %s: %w", errorsDir, err)
	}
	errorsFile := filepath.Join(errorsDir, "errors.go")
	if err := os.WriteFile(errorsFile, []byte(ErrorsGoTmpl()), 0644); err != nil {
		return fmt.Errorf("failed to write %s: %w", errorsFile, err)
	}
	zap.L().Debug("Copied static package", zap.String("path", "sys/errors/errors.go"))

	// utils.go, validation.go, validation_test.go go to utils/ (sibling to types/)
	utilsDir := filepath.Join(filepath.Dir(outputDir), "utils")
	if err := os.MkdirAll(utilsDir, 0755); err != nil {
		return fmt.Errorf("failed to create directory %s: %w", utilsDir, err)
	}

	utilsTemplates := map[string]string{
		"utils.go.tmpl":           UtilsGoTmpl(),
		"validation.go.tmpl":      ValidationGoTmpl(),
		"validation_test.go.tmpl": ValidationTestGoTmpl(),
		"publicsuffix.go.tmpl":    PublicSuffixGo(),
	}

	for filename, content := range utilsTemplates {
		// Replace placeholder with actual errors import path
		content = strings.ReplaceAll(content, "ERRORS_IMPORT_PATH", errorsImportPath)

		dstFile := strings.TrimSuffix(filename, ".tmpl")
		fullPath := filepath.Join(utilsDir, dstFile)
		if err := os.WriteFile(fullPath, []byte(content), 0644); err != nil {
			return fmt.Errorf("failed to write %s: %w", fullPath, err)
		}
		zap.L().Debug("Copied static package", zap.String("path", "utils/"+dstFile))
	}

	return nil
}

// cleanupStaleFiles removes generated Go files that are no longer produced by templates
func cleanupStaleFiles(outputDir string) error {
	// Define stale files to remove (files that were previously generated but are no longer)
	staleFiles := map[string][]string{
		"spec/key": {
			"publickey.go", // Merged into spec.go
		},
		"spec/x509": {
			"cert.go",     // Merged into spec.go
			"certpair.go", // Merged into spec.go
		},
	}

	// Also remove entire stale directories from previous layout
	staleDirs := []string{
		"spec/errors",     // Removed - no longer using spec errors package
		"utils/errors",    // Removed - errors merged into utils
		"spec/utils",      // Removed - utils files moved to sys/errors/
		"spec/types",      // Removed - types now directly in their packages
		"spec/interfaces", // Removed - interfaces now at top-level interfaces/
	}

	for dir, files := range staleFiles {
		fullDir := filepath.Join(outputDir, dir)
		for _, file := range files {
			fullPath := filepath.Join(fullDir, file)
			if _, err := os.Stat(fullPath); err == nil {
				// File exists, remove it
				if err := os.Remove(fullPath); err != nil {
					return fmt.Errorf("failed to remove stale file %s: %w", fullPath, err)
				}
				zap.L().Debug("Removed stale file", zap.String("dir", dir), zap.String("file", file))
			}
		}
	}

	// Remove stale directories
	for _, dir := range staleDirs {
		fullDir := filepath.Join(outputDir, dir)
		if _, err := os.Stat(fullDir); err == nil {
			// Directory exists, remove it recursively
			if err := os.RemoveAll(fullDir); err != nil {
				return fmt.Errorf("failed to remove stale directory %s: %w", fullDir, err)
			}
			zap.L().Debug("Removed stale directory", zap.String("dir", dir))
		}
	}

	// Clean up old layout subdirectories within any top-level proto-generated dir.
	// Old layout had: {dir}/*/types/, {dir}/*/clients/, etc.
	// Scan all top-level dirs instead of hardcoding "sys" and "services".
	staleSubdirNames := []string{"types"}
	allTopEntries, _ := os.ReadDir(outputDir)
	for _, topEntry := range allTopEntries {
		if !topEntry.IsDir() {
			continue
		}
		// Skip known output directories
		if topEntry.Name() == "types" || topEntry.Name() == "s2sm" || topEntry.Name() == "c2sm" || topEntry.Name() == "c2dm" || topEntry.Name() == "w2sm" || topEntry.Name() == "utils" {
			continue
		}
		topPath := filepath.Join(outputDir, topEntry.Name())
		entries, err := os.ReadDir(topPath)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			for _, staleName := range staleSubdirNames {
				staleDir := filepath.Join(topPath, entry.Name(), staleName)
				if _, err := os.Stat(staleDir); err == nil {
					if err := os.RemoveAll(staleDir); err != nil {
						return fmt.Errorf("failed to remove stale directory %s: %w", staleDir, err)
					}
					zap.L().Debug("Removed stale subdirectory", zap.String("dir", filepath.Join(topEntry.Name(), entry.Name(), staleName)))
				}
			}
		}
	}

	// Clean up stale types.pb.go files in any top-level proto-generated dir.
	// Protobuf files are now named after their proto file (e.g., errors.pb.go, not types.pb.go).
	// Scan all top-level dirs instead of hardcoding "sys" and "common".
	for _, topEntry := range allTopEntries {
		if !topEntry.IsDir() {
			continue
		}
		if topEntry.Name() == "types" || topEntry.Name() == "s2sm" || topEntry.Name() == "c2sm" || topEntry.Name() == "c2dm" || topEntry.Name() == "w2sm" || topEntry.Name() == "utils" {
			continue
		}
		topPath := filepath.Join(outputDir, topEntry.Name())
		subEntries, err := os.ReadDir(topPath)
		if err != nil {
			continue
		}
		for _, entry := range subEntries {
			if !entry.IsDir() {
				continue
			}
			staleFile := filepath.Join(topPath, entry.Name(), "types.pb.go")
			// Only remove if the properly-named .pb.go file exists alongside
			properFile := filepath.Join(topPath, entry.Name(), entry.Name()+".pb.go")
			if _, err := os.Stat(staleFile); err == nil {
				if _, err := os.Stat(properFile); err == nil {
					if err := os.Remove(staleFile); err != nil {
						return fmt.Errorf("failed to remove stale file %s: %w", staleFile, err)
					}
					zap.L().Debug("Removed stale types.pb.go", zap.String("package", entry.Name()))
				}
			}
		}
	}

	return nil
}

// Helper functions

// removeSubdirs removes the directories under subdir of root.
func removeSubdirs(root *os.Root, subdir string) error {
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(subdir))
	if err != nil {
		return err
	}

	// Remove all subdirectories (they were created by protoc but we've already moved the .pb.go file out)
	for _, entry := range entries {
		if entry.IsDir() {
			if err := root.RemoveAll(filepath.Join(subdir, entry.Name())); err != nil {
				return err
			}
		}
	}

	return nil
}

// copyFile copies src, relative to r, to dst, which must be under dstDir.
func copyFile(r *os.Root, src, dstDir, dst string) error {
	content, err := r.ReadFile(src)
	if err != nil {
		return err
	}
	return fsroot.WriteFile(dstDir, dst, content, 0644)
}

// generateBuiltinProfiles writes builtins.go into the generated/entitlements
// package directory. It generates a BuiltinGrantAll() function returning a
// TokenEntitlements with every discovered exact RPC grant token.
func generateBuiltinProfiles(config *tactype.Config, svcRPCs []proto.ServiceRPCEntry, typesOutputDir string) error {
	outputDir := filepath.Join(typesOutputDir, "generated", "entitlements")
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("failed to create generated/entitlements dir: %w", err)
	}

	var buf strings.Builder
	buf.WriteString("// CODE GENERATED by tacplus — DO NOT EDIT\n\n")
	buf.WriteString("package entitlements\n\n")

	buf.WriteString("// BuiltinGrantAll returns a TokenEntitlements that grants every discovered\n")
	buf.WriteString("// exact C2S RPC. Used for admin-level tokens.\n")
	buf.WriteString("func BuiltinGrantAll() *TokenEntitlements {\n")
	buf.WriteString("\treturn &TokenEntitlements{\n")
	buf.WriteString("\t\tGrants: []string{\n")
	for _, svc := range svcRPCs {
		for _, token := range svc.GrantTokens {
			buf.WriteString(fmt.Sprintf("\t\t\t%q,\n", token))
		}
	}
	buf.WriteString("\t\t},\n")
	buf.WriteString("\t}\n")
	buf.WriteString("}\n")

	outputPath := filepath.Join(outputDir, "builtins.go")
	if err := os.WriteFile(outputPath, []byte(buf.String()), 0644); err != nil {
		return fmt.Errorf("failed to write builtins.go: %w", err)
	}

	zap.L().Info("Generated builtins.go",
		zap.String("path", outputPath),
		zap.Int("services", len(svcRPCs)))
	return nil
}

// collectSubscriptions scans actor-owned protos for legacy subscribe and
// explicit event_watch annotations, plus store-derived watches, and returns
// them as tactype.SubscriptionEntry.
func collectSubscriptions(config *tactype.Config, protoDir string) ([]tactype.SubscriptionEntry, error) {
	if protoDir == "" {
		protoDir = config.FlatProtoDir
	}
	if protoDir == "" {
		return nil, nil
	}
	p, err := parser.NewDescriptorParser(protoDir)
	if err != nil {
		return nil, fmt.Errorf("create descriptor parser for subscription detection: %w", err)
	}

	seen := make(map[string]bool)
	var protoFiles []string
	for _, state := range config.States {
		if !seen[state.ProtoFile] {
			seen[state.ProtoFile] = true
			protoFiles = append(protoFiles, state.ProtoFile)
		}
	}
	for _, grpc := range config.GrpcServers {
		if !seen[grpc.ProtoFile] {
			seen[grpc.ProtoFile] = true
			protoFiles = append(protoFiles, grpc.ProtoFile)
		}
	}

	subs, err := boundaries.CollectActorSubscriptions(p, protoDir, protoFiles, config.SelfPackage)
	if err != nil {
		return nil, err
	}
	result := make([]tactype.SubscriptionEntry, 0, len(subs))
	for _, sd := range subs {
		res := boundaries.ResolveSubscriptionSource(p, protoDir, sd)
		entry := tactype.SubscriptionEntry{
			SourcePackage:   sd.SourcePackage,
			SourceStateRoot: sd.SourceStateRoot,
			SourceField:     sd.SourceField,
			TargetService:   sd.BrokerLabel,
			SourceTypeFqn:   res.TypeFqn,
			SourceProtoDir:  res.ProtoDir,

			// A store-derived subscription is the store's write path: the
			// dispatch clears the source's injected trace_id before the store
			// sees it (#313). A declared one keeps the trace to propagate.
			StoreIngest:        sd.Origin == "store_derived",
			SourceCarriesTrace: proto.CarriesInjectedTrace(p, res.TypeFqn, config.SkippedTraceTypes),
		}
		if err := boundaries.ApplyRoutingEnvelope(p, config.SelfPackage, &entry); err != nil {
			return nil, err
		}
		result = append(result, entry)
		if sd.Origin == "store_derived" {
			zap.L().Info("Auto-derived store subscription",
				zap.String("source", sd.Source),
				zap.String("type", res.TypeFqn))
		}
	}

	return result, nil
}
