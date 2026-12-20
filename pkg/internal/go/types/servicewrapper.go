// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"bytes"
	"fmt"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/header"
	"github.com/tacplus-dev/tacplus/pkg/internal/consts"
	"go/format"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"go.uber.org/zap"
	"golang.org/x/tools/imports"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/boundaries"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/service"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/strutil"
	"github.com/tacplus-dev/tacplus/pkg/internal/proto"
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
	"github.com/tacplus-dev/tacplus/templates"
)

// wellKnownGoType maps google.protobuf type names to their Go import alias and path.
var wellKnownGoType = map[string]struct{ alias, importPath string }{
	"Empty":       {"emptypb", "google.golang.org/protobuf/types/known/emptypb"},
	"Any":         {"anypb", "google.golang.org/protobuf/types/known/anypb"},
	"Timestamp":   {"timestamppb", "google.golang.org/protobuf/types/known/timestamppb"},
	"Duration":    {"durationpb", "google.golang.org/protobuf/types/known/durationpb"},
	"Struct":      {"structpb", "google.golang.org/protobuf/types/known/structpb"},
	"Value":       {"structpb", "google.golang.org/protobuf/types/known/structpb"},
	"ListValue":   {"structpb", "google.golang.org/protobuf/types/known/structpb"},
	"FieldMask":   {"fieldmaskpb", "google.golang.org/protobuf/types/known/fieldmaskpb"},
	"BoolValue":   {"wrapperspb", "google.golang.org/protobuf/types/known/wrapperspb"},
	"BytesValue":  {"wrapperspb", "google.golang.org/protobuf/types/known/wrapperspb"},
	"DoubleValue": {"wrapperspb", "google.golang.org/protobuf/types/known/wrapperspb"},
	"FloatValue":  {"wrapperspb", "google.golang.org/protobuf/types/known/wrapperspb"},
	"Int32Value":  {"wrapperspb", "google.golang.org/protobuf/types/known/wrapperspb"},
	"Int64Value":  {"wrapperspb", "google.golang.org/protobuf/types/known/wrapperspb"},
	"StringValue": {"wrapperspb", "google.golang.org/protobuf/types/known/wrapperspb"},
	"UInt32Value": {"wrapperspb", "google.golang.org/protobuf/types/known/wrapperspb"},
	"UInt64Value": {"wrapperspb", "google.golang.org/protobuf/types/known/wrapperspb"},
}

// generatedServiceWrapper tracks info about a generated service wrapper for the aggregators.
type generatedServiceWrapper struct {
	PackageName      string // e.g. "baseball"
	ServerName       string // e.g. "BaseballService"
	ServiceName      string // proto service name: "BaseballService"
	ImportAlias      string // e.g. "baseball_fe"
	ImportPath       string // e.g. "example.com/myproj/tacplus/sm/internal/grpc_servers/services/baseball"
	TypesImportAlias string // e.g. "baseball_types"
	TypesImportPath  string // e.g. "example.com/myproj/tacplus/types/services/baseball"
	ParentDir        string // e.g. "services"
}

// generateServiceWrappers generates server.go for each service in the types directory
func generateServiceWrappers(config *tactype.Config, servicesInfo []ServiceInfo, inputDir string, accountingMap map[string]service.AccountingInfo, skippedTraceTypes proto.SkippedTraceTypes) ([]generatedServiceWrapper, error) {
	// Create descriptor parser with the proto root directory
	descriptorParser, err := parser.NewDescriptorParser(inputDir)
	if err != nil {
		return nil, fmt.Errorf("failed to create descriptor parser: %w", err)
	}

	// Build the egress-sanitize oracle over the (entitlement-augmented) descriptor
	// set, mirroring the helpers emitter's file set (non-infra), so the wrapper
	// emits a Sanitize<T> call exactly where the helpers emitted one.
	var allFiles []model.ProtoFile
	for relPath := range descriptorParser.GetAllFiles() {
		if proto.IsInfraProto(relPath) {
			continue
		}
		mf, err := descriptorParser.ConvertToProtoFile(relPath)
		if err != nil {
			return nil, fmt.Errorf("convert %s for egress sanitize resolution: %w", relPath, err)
		}
		allFiles = append(allFiles, mf)
	}
	san := newEgressSanitizer(allFiles)
	san.tenantPins, err = proto.TenantPinnedRPCIndex(descriptorParser.GetAllFiles())
	if err != nil {
		return nil, err
	}
	san.deploymentConfigWrites, err = proto.DeploymentConfigWriteRPCIndex(descriptorParser.GetAllFiles())
	if err != nil {
		return nil, err
	}

	// Q2: resolve the accounting topic once so every wrapper can drop that
	// topic's own publish RPC from its accounting map. See
	// accounting_exclusion.go for why this exclusion is mandatory.
	accountingTopic, hasAccountingTopic, err := boundaries.LookupAccountingRecordTopic(descriptorParser)
	if err != nil {
		return nil, fmt.Errorf("resolve accounting record topic: %w", err)
	}

	var generated []generatedServiceWrapper
	// Track directories where sanitizedContext helper has been written
	sanitizedContextDirs := make(map[string]bool)

	for _, svc := range servicesInfo {
		// Skip lib services (e.g., LockService, MapService, GrpcServerService) —
		// they are internal infrastructure and don't need wrappers. A sys
		// contract this service hosts by label (minter.Minter at "kernel",
		// redolog.Redo at "redo") is not infrastructure: the ServiceManager
		// serves it, so it gets its wrapper like any hosted surface.
		fileDesc, err := descriptorParser.GetFileDescriptor(svc.ProtoFile)
		if err != nil {
			return nil, fmt.Errorf("failed to parse descriptor for %s: %w", svc.ProtoFile, err)
		}
		if proto.IsInfraProtoFile(svc.ProtoFile, fileDesc) &&
			!service.IsHostedVService(svc.HostLabel, svc.PackageName, config.SelfPackage) {
			continue
		}
		// Parse the proto file to get method information
		protoPath := filepath.Join(inputDir, svc.ProtoFile)

		protoInfo, err := descriptorParser.ConvertToProtoInfo(protoPath)
		if err != nil {
			return nil, fmt.Errorf("failed to parse %s: %w", svc.ProtoFile, err)
		}

		// Generate service wrapper in the gRPC servers output directory
		svcAccountingMap := excludeAccountingSelfPublish(
			accountingMap, svc.GrpcName, protoInfo.Package, svc.ServiceName,
			accountingTopic, hasAccountingTopic)
		if err := generateServiceWrapper(svc, protoInfo, svcAccountingMap, skippedTraceTypes, san); err != nil {
			return nil, fmt.Errorf("failed to generate service wrapper for %s: %w", svc.ServiceName, err)
		}

		// Write sanitizedContext helper once per output directory
		wrapperOutputDir := filepath.Join(svc.Config.OutputDir, svc.Config.GetSmPrefix(), "grpc", "servers", svc.ParentDir, svc.ImportDirName())
		if !sanitizedContextDirs[wrapperOutputDir] {
			sanitizedContextDirs[wrapperOutputDir] = true
			if err := writeSanitizedContextHelper(wrapperOutputDir, svc.PackageName, svc.Config.ModuleBasePath+"/chassis/am"); err != nil {
				return nil, fmt.Errorf("failed to write sanitizedContext helper: %w", err)
			}
		}

		wrapperRelPath := svc.ParentDir + "/" + svc.ImportDirName()
		var typesImportPath string
		if svc.ParentDir == "services" {
			typesImportPath = fmt.Sprintf("%s/types/services/%s", config.ModuleBasePath, svc.ImportDirName())
		} else {
			typesImportPath = fmt.Sprintf("%s/types/%s/%s", config.ModuleBasePath, svc.ParentDir, svc.ImportDirName())
		}
		generated = append(generated, generatedServiceWrapper{
			PackageName:      svc.PackageName,
			ServerName:       svc.ServiceName,
			ServiceName:      svc.ServiceName,
			ImportAlias:      svc.PackageName + "_fe",
			ImportPath:       config.ModuleBasePath + "/" + config.GetSmPrefix() + "/grpc/servers/" + wrapperRelPath,
			TypesImportAlias: svc.PackageName + "_types",
			TypesImportPath:  typesImportPath,
			ParentDir:        svc.ParentDir,
		})
	}

	return generated, nil
}

// loadTemplate loads a template from the embedded templates filesystem.
func loadTemplate(name string) (string, error) {
	typeFS, err := fs.Sub(templates.FS, "go/types")
	if err != nil {
		return "", fmt.Errorf("failed to create sub filesystem: %w", err)
	}
	content, err := fs.ReadFile(typeFS, name)
	if err != nil {
		return "", fmt.Errorf("failed to read template %s: %w", name, err)
	}
	return string(content), nil
}

// loadChassisTemplate loads a template from the embedded go/chassis tree
// (e.g. "service_im/service_im.go.tmpl"). Chassis identity-manager templates
// (service_im, client_im) that require richer template data than the generic
// chassis walker supplies are generated by dedicated functions and read here.
func loadChassisTemplate(name string) (string, error) {
	chassisFS, err := fs.Sub(templates.FS, "go/chassis")
	if err != nil {
		return "", fmt.Errorf("failed to create sub filesystem: %w", err)
	}
	content, err := fs.ReadFile(chassisFS, name)
	if err != nil {
		return "", fmt.Errorf("failed to read template %s: %w", name, err)
	}
	return string(content), nil
}

// generateServiceWrapper creates the service wrapper file for a service
func generateServiceWrapper(svc ServiceInfo, info *parser.ProtoInfo, accountingMap map[string]service.AccountingInfo, skippedTraceTypes proto.SkippedTraceTypes, san *egressSanitizer) error {
	// Output to sm/internal/grpc_servers/{parentDir}/{name}/
	wrapperOutputDir := filepath.Join(svc.Config.OutputDir, svc.Config.GetSmPrefix(), "grpc", "servers", svc.ParentDir, svc.ImportDirName())
	if err := os.MkdirAll(wrapperOutputDir, 0755); err != nil {
		return fmt.Errorf("failed to create wrapper output directory: %w", err)
	}
	// Determine filename, stripping redundant package prefix
	// (e.g., IdentityService in identity/ → service.go, not identity_service.go)
	serverFile := strutil.StripPackagePrefix(strutil.ToSnakeCase(svc.ServiceName), svc.ImportDirName()) + ".go"
	outputPath := filepath.Join(wrapperOutputDir, serverFile)

	zap.L().Debug("Generated service server", zap.String("path", outputPath))

	// Filter to only the service being wrapped
	var targetServices []*parser.ServiceInfo
	for _, service := range info.Services {
		if service.Name == svc.ServiceName {
			targetServices = append(targetServices, service)
		}
	}

	// Build handler interface and gRPC method wrappers with validation
	var handlerInterface strings.Builder
	var grpcWrappers strings.Builder
	var methodAuthLines []string
	var tenantPins []proto.TenantPinnedRPC
	hasRequiresDevice := false
	for _, service := range targetServices {
		handlerInterface.WriteString(generateGoHandlerInterface(service, info.Package))
		for _, method := range service.Methods {
			if pin, ok := san.tenantPin(info.Package, service.Name, method.Name); ok {
				if err := goTenantPinShapeError(method, pin); err != nil {
					return fmt.Errorf("%s.%s: %w", service.Name, method.Name, err)
				}
				tenantPins = append(tenantPins, pin)
			}
			// An RPC_PRINCIPAL_MCP rpc is a tool, not a gRPC call: it gets no
			// method on the wrapper and no per-method auth registration. The
			// wrapper embeds types.Unimplemented<Service>Server, so a method the
			// wrapper does not define already answers UNIMPLEMENTED — like
			// Java's ImplBase and unlike Rust's tonic trait, nothing has to be
			// emitted in its place.
			//
			// It DOES get a handler-interface method: that is what the generated
			// MCP dispatch calls (mcp_dispatch_gen.go). Only the gRPC-callable
			// surface is suppressed.
			if method.IsMcp {
				continue
			}
			// (spec.record).min_group_size: a size-only response over fewer
			// than the declared number of records is a membership disclosure,
			// and the wrapper refuses it (mingroupsize_gen.go). A method
			// carrying a threshold this wrapper cannot guard must fail
			// generation, not ship the size-only RPC unguarded.
			if why := goMinGroupSizeUnenforceable(method, san, info.Package); why != "" {
				return fmt.Errorf("%s.%s carries (spec.min_group_size) = %d but %s",
					service.Name, method.Name, method.MinGroupSize, why)
			}
			// (spec.record).mutability = MUTABILITY_APPEND_ONLY: a row mutation
			// over a write-once record has no guard to render in ANY language,
			// so hosting it is a generation failure here too. Same refusal the
			// Java wrapper makes (javaAppendOnlyUnenforceable), reached through
			// the same definition of "row-mutating".
			if t := goAppendOnlyRecordOnMethod(method, san, info.Package); t != "" {
				return fmt.Errorf("%s.%s must not be generated: it carries %s, which declares (spec.record).mutability = MUTABILITY_APPEND_ONLY; an append-only record's rows are written once, so no row-mutating RPC may be hosted for the type",
					service.Name, method.Name, t)
			}
			// (spec.store_epoch): the row's last-write clock is the store's,
			// and the wrapper stamps it before the handler runs
			// (storeepoch_gen.go). A write whose store epoch this wrapper
			// cannot stamp must fail generation, not reach a handler with an
			// unstamped epoch — a row the purge measures as infinitely old.
			if why := goStoreEpochUnenforceable(method, san, info.Package); why != "" {
				return fmt.Errorf("%s.%s carries a (spec.store_epoch) field on %s but %s",
					service.Name, method.Name, method.FullInputType, why)
			}
			// (spec.owner_default): what the row's OWNER may do with its own
			// rows. The guard rides the request-validation seam, immediately
			// after the (spec.principal) stamp, because that is the only point
			// where both halves of the comparison exist — the authenticated
			// caller and the request's bound principal. A method that would be
			// refused but has no such seam (streaming, PAGE, or an empty
			// request) cannot make the comparison, so refuse to generate rather
			// than under-enforce silently, exactly as the (spec.store_principal)
			// read filter does for the same shapes. Twin of the Rust wrapper's
			// check, refusing the same set for the same reasons.
			ownerDefaultGuard, err := goOwnerDefaultGuard(method, san, info.Package, "caller", goOwnerDefaultGrpcDeny)
			if err != nil {
				return err
			}
			if ownerDefaultGuard != "" &&
				(isEmptyType(method.FullInputType) || isTraceRequestType(method.FullInputType) ||
					method.ClientStreaming || method.ServerStreaming || method.IsPageCollection()) {
				return fmt.Errorf("%s.%s touches a type declaring (spec.owner_default) that contradicts its access, but its request shape has no validation seam at which the caller can be compared to the row's principal",
					service.Name, method.Name)
			}
			// (spec.store_namespace) / (spec.store_principal) /
			// (spec.record).private narrow the rows leaving a read down to the
			// caller's own. The Go wrapper renders that filter on every seam
			// Java and Rust render it on — the unary response, the PAGE window,
			// the WATCH frames and the query predicate (recordegress_gen.go).
			// The MCP dispatch is not covered here: it renders the filter itself
			// (goMcpRowFilterBlock), and an MCP rpc never reaches this loop.
			//
			// Two things are still refused, and neither is a Go gap:
			//
			//	a streaming shape with NO per-item hook (Tier-2/Tier-3 SNAPSHOT,
			//	    a plain server stream) over pinned rows, and a WATCH delta the
			//	    per-frame guard cannot walk. Rust refuses exactly this set
			//	    (rustStreamEgressRefusal) for exactly this reason.
			//	a (spec.record).private read with NO caller principal to pin to
			//	    at all — a surface no user token reaches, or a private row
			//	    whose owner no annotation names. There is no identity for the
			//	    pin to compare rows against, in any language.
			if err := goStreamEgressRefusal(service.Name, method, san, info.Package); err != nil {
				return err
			}
			if why := goPrivatePinUnenforceable(service, method, san, info.Package); why != "" {
				return fmt.Errorf("%s.%s must not be generated: %s", service.Name, method.Name, why)
			}
			// (spec.rpc).requires_device: the device-only approval gate. Its
			// preconditions are structural, so a build that cannot meet one of
			// them fails here rather than generating an RPC the author believes
			// is gated and is not.
			//
			// requires_device_when is the same gate on a narrower set of
			// requests, so it meets the same preconditions: the check still
			// hashes the WHOLE request when it fires, and still needs a
			// verified caller and exactly one request to hash.
			if method.HasDeviceGate() {
				if method.AuthDisabled || service.AuthDisabled || service.IsC2D {
					return fmt.Errorf("%s.%s declares (spec.rpc).%s, but its auth is disabled; the check must name the user the caller is serving (caller_namespace/caller_subject), and an rpc with no verified token has no user to name",
						service.Name, method.Name, method.DeviceGateAnnotation())
				}
				if method.ClientStreaming || method.ServerStreaming || method.Collection != nil {
					return fmt.Errorf("%s.%s declares (spec.rpc).%s, but it is not a plain unary rpc; an approval covers ONE request's hash, which a stream or a collection window does not have",
						service.Name, method.Name, method.DeviceGateAnnotation())
				}
				if f := goRequiresDeviceMapField(method.FullInputType, san, info.Package); f != "" {
					return fmt.Errorf("%s.%s declares (spec.rpc).%s, but its request reaches a map field (%s); map iteration order is not canonical across languages, so the approval hash could not be computed identically on both ends — remove the map or drop the annotation",
						service.Name, method.Name, method.DeviceGateAnnotation(), f)
				}
				hasRequiresDevice = true
			}
			grpcWrappers.WriteString(generateGRPCWrapper(service, method, info.Package, svc.ParentDir, svc.GrpcName, accountingMap, info.CrossPackageTypes, skippedTraceTypes, san))
			grpcWrappers.WriteString("\n")

			// Per-method policy is keyed by the SERVICE-QUALIFIED method
			// identifier the Authorizer derives from the incoming full gRPC
			// method (qualifiedMethodKey), never by the bare RPC name: one
			// process may host several services behind one Authorizer, and a
			// bare-name key lets a second service's identically named RPC
			// silently overwrite the first's auth_services.
			methodKey := qualifiedMethodAuthKey(info.Package, service.Name, method.Name)

			// Resolve effective auth_services: method-level overrides service-level.
			effectiveAuth := svc.AuthServices
			if len(method.AuthServices) > 0 {
				effectiveAuth = method.AuthServices
			}
			if len(effectiveAuth) > 0 {
				var quoted []string
				for _, pattern := range effectiveAuth {
					quoted = append(quoted, fmt.Sprintf("%q", pattern))
				}
				methodAuthLines = append(methodAuthLines, fmt.Sprintf(
					"auth.SetMethodAuth(%q, []string{%s})",
					methodKey, strings.Join(quoted, ", ")))
			}

			// Register the per-RPC auth_actors patterns. There is no
			// service-level default to fall back to: auth_actors is declared on
			// spec.rpc only. The non-empty guard is what makes the gate fail
			// closed — an RPC that declares nothing registers nothing, and a
			// missing map entry rejects any token carrying act.
			if len(method.AuthActors) > 0 {
				var quoted []string
				for _, pattern := range method.AuthActors {
					quoted = append(quoted, fmt.Sprintf("%q", pattern))
				}
				methodAuthLines = append(methodAuthLines, fmt.Sprintf(
					"auth.SetMethodActors(%q, []string{%s})",
					methodKey, strings.Join(quoted, ", ")))
			}

			// Register request-field target_namespace_field for level-or-below enforcement.
			// auth_any_user uses target_namespace_field as a fixed namespace literal instead.
			if method.TargetNamespaceField != "" && !method.AuthAnyUser {
				methodAuthLines = append(methodAuthLines, fmt.Sprintf(
					"auth.SetMethodTargetNamespaceField(%q, %q)",
					methodKey, method.TargetNamespaceField))
			}

			// (spec.rpc).route_field: the authorizer's routing backstop
			// (CheckRoute) reads the target tenant off this field.
			// Register its tenant door policy under the same method key.
			if method.RouteField != nil {
				methodAuthLines = append(methodAuthLines, fmt.Sprintf(
					"auth.SetMethodRouteField(%q, %q)",
					methodKey, method.RouteField.Field))
			}
			if method.AnyTenant {
				methodAuthLines = append(methodAuthLines, fmt.Sprintf(
					"auth.SetMethodAnyTenant(%q)", methodKey))
			}
			if method.TenantExplicitGrant {
				methodAuthLines = append(methodAuthLines, fmt.Sprintf(
					"auth.SetMethodTenantExplicitGrant(%q)", methodKey))
			}
		}
	}

	// The <Svc>Rotating sibling (tacplus#322): served beside the plain service,
	// admitted by rotationAdmit with each method's own open-time policy.
	var rotationAdmit string
	for _, service := range targetServices {
		if goServesRotatingSibling(service) {
			rotationAdmit = goRotationAdmit(service, svc.ParentDir)
		}
	}

	// Build RegisterMethodAuth function.
	var registerMethodAuth string
	if len(methodAuthLines) > 0 {
		funcName := "Register" + svc.ServiceName + "MethodAuth"
		registerMethodAuth = "// " + funcName + " registers per-method auth_services patterns with the Authorizer.\n// Called by ServiceManager after creating the Authorizer.\nfunc " + funcName + "(auth grpcserver.Authorizer) {\n\t" +
			strings.Join(methodAuthLines, "\n\t") + "\n}"
	}

	// Use the specific service name this wrapper is being generated for
	serviceName := svc.ServiceName

	tmpl, err := loadTemplate("servicewrapper.go.tmpl")
	if err != nil {
		return fmt.Errorf("failed to load service wrapper template: %w", err)
	}

	// Calculate types import path for the new structure
	var typesModulePath string
	dirName := svc.ImportDirName()
	if svc.ParentDir == "services" {
		typesModulePath = fmt.Sprintf("%s/types/services/%s", svc.Config.ModuleBasePath, dirName)
	} else {
		typesModulePath = fmt.Sprintf("%s/types/%s/%s", svc.Config.ModuleBasePath, svc.ParentDir, dirName)
	}
	errorsModulePath := svc.Config.ErrorsPath()
	grpcPkgName := svc.PackageName

	// For service protos, gRPC stubs are in the same flat package as types
	var grpcStubsImportPath string
	if strings.HasPrefix(svc.ParentDir, "services") {
		grpcStubsImportPath = fmt.Sprintf("%s/types/%s/%s", svc.Config.ModuleBasePath, svc.ParentDir, dirName)
	} else if filepath.Base(svc.ParentDir) == svc.PackageName {
		grpcStubsImportPath = fmt.Sprintf("%s/types/%s/services", svc.Config.ModuleBasePath, svc.ParentDir)
	} else {
		grpcStubsImportPath = fmt.Sprintf("%s/types/%s/%s/services", svc.Config.ModuleBasePath, svc.ParentDir, dirName)
	}

	// Build cross-package import lines (only for packages referenced by the target service)
	usedPkgs := make(map[string]bool)
	for _, service := range targetServices {
		for _, method := range service.Methods {
			for _, fullType := range []string{method.FullInputType, method.FullOutputType} {
				parts := strings.Split(fullType, ".")
				if len(parts) > 1 {
					pkg := strings.Join(parts[:len(parts)-1], ".")
					if pkg != info.Package {
						usedPkgs[pkg] = true
					}
				}
			}
			if method.Resolved != nil {
				for _, fullType := range []string{method.Resolved.PageItemType, method.Resolved.WatchItemType, method.Resolved.WatchChangeType} {
					parts := strings.Split(fullType, ".")
					if len(parts) > 1 {
						pkg := strings.Join(parts[:len(parts)-1], ".")
						if pkg != info.Package {
							usedPkgs[pkg] = true
						}
					}
				}
			}
		}
	}
	var crossPkgImports strings.Builder

	// Handle google.protobuf well-known types separately
	if usedPkgs["google.protobuf"] {
		emitted := make(map[string]bool)
		for _, service := range targetServices {
			for _, method := range service.Methods {
				for _, fullType := range []string{method.FullInputType, method.FullOutputType} {
					if strings.HasPrefix(fullType, "google.protobuf.") {
						typeName := fullType[len("google.protobuf."):]
						if wkt, ok := wellKnownGoType[typeName]; ok && !emitted[wkt.alias] {
							fmt.Fprintf(&crossPkgImports, "\n%s \"%s\"", wkt.alias, wkt.importPath)
							emitted[wkt.alias] = true
						}
					}
				}
			}
		}
	}

	for pkg, dir := range info.CrossPackageTypes {
		if dir == "" || !usedPkgs[pkg] || pkg == "google.protobuf" {
			continue
		}
		importAlias := pkg + "_pb"
		var importPath string
		if filepath.Base(dir) == pkg {
			importPath = fmt.Sprintf("%s/types/%s", svc.Config.ModuleBasePath, dir)
		} else {
			importPath = fmt.Sprintf("%s/types/%s/%s", svc.Config.ModuleBasePath, dir, pkg)
		}
		if strings.HasPrefix(dir, "services") {
			importPath = fmt.Sprintf("%s/types/%s/%s", svc.Config.ModuleBasePath, dir, pkg)
		}
		fmt.Fprintf(&crossPkgImports, "\n%s \"%s\"", importAlias, importPath)
	}

	// Server name matches the proto service name
	serverName := serviceName

	// Replace {{.ServerName}} placeholder in helper-generated strings.
	replaceWrapper := func(s string) string {
		return strings.ReplaceAll(s, "{{.ServerName}}", serverName)
	}

	serviceManagerImportPath := svc.Config.ModuleBasePath + "/chassis/servicemanager"
	amLibPath := svc.Config.ModuleBasePath + "/chassis/am"
	accountingMethodPath := svc.Config.ModuleBasePath + "/types/generated/accounting_method"
	servicesPath := svc.Config.ModuleBasePath + "/types/generated/services"
	traceTypesPath := svc.Config.ModuleBasePath + "/types/sys/trace"

	// HasHandler is true when the service has methods that should use the clean Handler interface.
	// State services (no methods in descriptor) use the raw gRPC impl pattern instead.
	hasHandler := handlerInterface.Len() > 0

	// WATCH (Hub/WatchSource) and PAGE (PageParams/Page/token codec) methods
	// reference the emitted collection runtime lib; import it explicitly since
	// goimports can't resolve the local package by name.
	collectionLibImportPath := svc.Config.ModuleBasePath + "/chassis/collection"
	approvalLibImportPath := svc.Config.ModuleBasePath + "/chassis/approval"
	hasWatch, hasRecordUpdate := false, false
	for _, service := range targetServices {
		for _, m := range service.Methods {
			if m.IsWatchCollection() || m.IsPageCollection() {
				hasWatch = true
			}
			if m.RecordEntry != nil && m.RecordEntry.MaskedUpdate {
				hasRecordUpdate = true
			}
		}
	}

	data := struct {
		GrpcPackageName          string
		TypesModulePath          string
		GrpcStubsImportPath      string
		ServiceManagerImportPath string
		TokenLibPath             string
		AmLibPath                string
		AccountingMethodPath     string
		ServicesPath             string
		TraceTypesPath           string
		CrossPackageImports      string
		ErrorsModulePath         string
		ServiceName              string
		ServerName               string
		ServiceLabel             string
		HasHandler               bool
		HandlerInterface         string
		GRPCWrappers             string
		RegisterMethodAuth       string
		GrpcServerImportPath     string
		HasWatch                 bool
		CollectionLibImportPath  string
		HasRecordUpdate          bool
		RecordMaskLibImportPath  string
		HasRequiresDevice        bool
		ApprovalLibImportPath    string
		// RotationAdmit is the wrapper's rotationAdmit, "" when the service
		// serves no <Svc>Rotating sibling (tacplus#322).
		RotationAdmit   string
		RotationLibPath string
	}{
		GrpcPackageName:          grpcPkgName,
		TypesModulePath:          typesModulePath,
		GrpcStubsImportPath:      grpcStubsImportPath,
		ServiceManagerImportPath: serviceManagerImportPath,
		TokenLibPath:             svc.Config.ModuleBasePath + "/chassis/token",
		AmLibPath:                amLibPath,
		AccountingMethodPath:     accountingMethodPath,
		ServicesPath:             servicesPath,
		TraceTypesPath:           traceTypesPath,
		CrossPackageImports:      crossPkgImports.String(),
		ErrorsModulePath:         errorsModulePath,
		ServiceName:              serviceName,
		ServerName:               serverName,
		ServiceLabel:             svc.Config.ServiceLabel(),
		HasHandler:               hasHandler,
		HandlerInterface:         replaceWrapper(handlerInterface.String()),
		GRPCWrappers:             replaceWrapper(grpcWrappers.String()),
		RegisterMethodAuth:       registerMethodAuth,
		GrpcServerImportPath:     svc.Config.ModuleBasePath + "/chassis/grpcserver",
		HasWatch:                 hasWatch,
		CollectionLibImportPath:  collectionLibImportPath,
		HasRecordUpdate:          hasRecordUpdate,
		RecordMaskLibImportPath:  svc.Config.ModuleBasePath + "/chassis/recordmask",
		HasRequiresDevice:        hasRequiresDevice,
		ApprovalLibImportPath:    approvalLibImportPath,
		RotationAdmit:            replaceWrapper(rotationAdmit),
		RotationLibPath:          svc.Config.ModuleBasePath + "/chassis/rotation",
	}

	t, err := template.New("servicewrapper").Funcs(header.Funcs()).Parse(tmpl)
	if err != nil {
		return fmt.Errorf("failed to parse template: %w", err)
	}

	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute template: %w", err)
	}

	// Format and remove unused imports
	formatted, err := imports.Process(outputPath, buf.Bytes(), nil)
	if err != nil {
		// If goimports fails, try plain formatting
		zap.L().Warn("failed to goimports service wrapper, trying format.Source", zap.Error(err))
		formatted, err = format.Source(buf.Bytes())
		if err != nil {
			zap.L().Warn("failed to format service wrapper", zap.Error(err))
			formatted = buf.Bytes()
		}
	}

	if err := os.WriteFile(outputPath, formatted, 0644); err != nil {
		return fmt.Errorf("failed to write service wrapper: %w", err)
	}

	if err := writeGoTenantPinFile(goTenantPinFilePath(outputPath), grpcPkgName, serverName, typesModulePath, serviceManagerImportPath, tenantPins); err != nil {
		return fmt.Errorf("failed to write tenant-pinned read helpers: %w", err)
	}

	// The MCP termination lands in its own file beside the wrapper: same
	// package, so the carrier method the wrapper emits calls straight into it,
	// but its own import block (the MCP SDK, protojson, the JSON-RPC codec) does
	// not have to be threaded through the wrapper template for the services that
	// declare no tool.
	for _, service := range targetServices {
		mcpParams := goMcpFileParams{
			PackageName:              grpcPkgName,
			TypesModulePath:          typesModulePath,
			ServiceManagerImportPath: serviceManagerImportPath,
			ModuleBasePath:           svc.Config.ModuleBasePath,
			CrossPackageTypes:        info.CrossPackageTypes,
			ServicePackage:           info.Package,
			used:                     goMcpUsedPackages(service, info.Package),
		}
		if err := writeGoMcpDispatchFile(service, wrapperOutputDir, mcpParams, san); err != nil {
			return err
		}
		if err := writeGoMcpDispatchTestFile(service, wrapperOutputDir, mcpParams, san); err != nil {
			return err
		}
	}

	return nil
}

// writeSanitizedContextHelper writes a shared context_sanitize.go file once per package.
// This avoids duplicate declarations when multiple service wrappers share a package.
func writeSanitizedContextHelper(dir, pkgName, amLibPath string) error {
	content := header.Copyright(consts.LangGo) + fmt.Sprintf(`
// Generated by service generator
//
// CODE GENERATED - DO NOT EDIT

package %s

import (
	"context"

	"%s"
)

// sanitizedContext wraps a context to strip all values while preserving
// cancellation and deadline. Handler methods receive a clean context
// without gRPC metadata or raw token access. The one value kept is the
// call's accounting metrics, which am.SetRecordsReturned and am.AddBytes
// write (tacplus#273).
type sanitizedContext struct {
	context.Context
}

func (c sanitizedContext) Value(key any) any {
	if _, ok := key.(am.MetricsKey); ok {
		return c.Context.Value(key)
	}
	return nil
}

func sanitizeContext(ctx context.Context) context.Context {
	return sanitizedContext{ctx}
}
`, pkgName, amLibPath)

	return os.WriteFile(filepath.Join(dir, "context_sanitize.go"), []byte(content), 0644)
}

// goValidateRef returns the Go-qualified validation function call for a type.
func goValidateRef(fullType, simpleType, servicePackage string) string {
	if isTraceRequestType(fullType) {
		return "" // TraceRequest has no user fields to validate
	}
	parts := strings.Split(fullType, ".")
	if len(parts) > 1 {
		pkg := strings.Join(parts[:len(parts)-1], ".")
		if pkg != servicePackage && pkg != "" {
			if pkg == "google.protobuf" {
				return ""
			}
			return pkg + "_pb.Validate" + simpleType
		}
	}
	return "types.Validate" + simpleType
}

func validationFuncOrNil(ref string) string {
	if ref == "" {
		return "nil"
	}
	return ref
}

// goTypeRef returns the Go-qualified type reference for a method's input or output type.
func goTypeRef(fullType, simpleType, servicePackage string) string {
	parts := strings.Split(fullType, ".")
	if len(parts) > 1 {
		pkg := strings.Join(parts[:len(parts)-1], ".")
		if pkg != servicePackage && pkg != "" {
			if pkg == "google.protobuf" {
				if wkt, ok := wellKnownGoType[simpleType]; ok {
					return wkt.alias + "." + simpleType
				}
			}
			return pkg + "_pb." + simpleType
		}
	}
	return "types." + simpleType
}

// isEmptyType returns true if the full proto type is google.protobuf.Empty.
func isEmptyType(fullType string) bool {
	return fullType == "google.protobuf.Empty"
}

// isTraceRequestType returns true if the full proto type is trace.TraceRequest.
// TraceRequest replaces google.protobuf.Empty on the gRPC wire so that every
// RPC can carry trace fields — but the handler interface treats it as empty.
func isTraceRequestType(fullType string) bool {
	return fullType == "trace.TraceRequest"
}

// goWatchType renders a resolved WATCH envelope FQN ("pkg.Name") as a Go type
// reference for this service package.
func goWatchType(fqn, servicePackage string) string {
	simple := fqn
	if i := strings.LastIndex(fqn, "."); i >= 0 {
		simple = fqn[i+1:]
	}
	return goTypeRef(fqn, simple, servicePackage)
}

// generateGoHandlerInterface generates the Handler interface for a service.
// The interface has clean method signatures with a *servicemanager.Caller parameter
// instead of raw gRPC types. Empty request types are omitted — the gRPC contract
// requires them, but the handler doesn't need them. Empty output types return just
// error — the wrapper constructs the Empty response.
func generateGoHandlerInterface(svc *parser.ServiceInfo, servicePackage string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "type %sHandler interface {\n", svc.Name)
	mcpCarrier := goMcpCarrierMethod(svc)
	for _, method := range svc.Methods {
		// The generated session carrier is served by the wrapper itself
		// (generateGoMcpDispatch), not by the service: nothing about carrying an
		// MCP session is the service's to write, and a Go interface has no
		// default body to give it one. Its TOOLS are on this interface; the
		// carriage is not.
		if mcpCarrier != nil && method.Name == mcpCarrier.Name {
			continue
		}
		// Update<T> is served by the wrapper itself as Get<T>, merge and
		// ReplaceIfUnchanged<T> (tacplus#1275): no handler method.
		if method.RecordEntry != nil && method.RecordEntry.MaskedUpdate {
			continue
		}
		goInput := goTypeRef(method.FullInputType, method.InputType, servicePackage)
		goOutput := goTypeRef(method.FullOutputType, method.OutputType, servicePackage)
		handlerEmpty := isEmptyType(method.FullInputType) || isTraceRequestType(method.FullInputType)
		emptyOutput := isEmptyType(method.FullOutputType)

		if method.ClientStreaming && method.ServerStreaming {
			fmt.Fprintf(&b, "\t%s(caller *servicemanager.Caller, stream grpc.BidiStreamingServer[%s, %s]) error\n",
				method.Name, goInput, goOutput)
		} else if method.IsTier2SnapshotCollection() {
			// Tier-2 SNAPSHOT collection: the handler returns a materialized
			// collection; the generated wrapper chunks it into the server-stream.
			if handlerEmpty {
				fmt.Fprintf(&b, "\t%s(caller *servicemanager.Caller) ([]*%s, error)\n",
					method.Name, goOutput)
			} else {
				fmt.Fprintf(&b, "\t%s(caller *servicemanager.Caller, req *%s) ([]*%s, error)\n",
					method.Name, goInput, goOutput)
			}
		} else if method.IsTier3SnapshotCollection() {
			// Tier-3 SNAPSHOT cursor: the handler returns a lazy pull producer
			// (iter.Seq2). The wrapper drives it and the range-func cleanup runs on
			// client cancel / early exit (deterministic teardown).
			if handlerEmpty {
				fmt.Fprintf(&b, "\t%s(caller *servicemanager.Caller) (iter.Seq2[*%s, error], error)\n",
					method.Name, goOutput)
			} else {
				fmt.Fprintf(&b, "\t%s(caller *servicemanager.Caller, req *%s) (iter.Seq2[*%s, error], error)\n",
					method.Name, goInput, goOutput)
			}
		} else if method.IsWatchCollection() {
			// WATCH: the handler returns a WatchSource (snapshot + change feed); the
			// generated wrapper owns the {Method}WatchEvent envelope, replay ring,
			// OUT_OF_RANGE relist, and teardown.
			item := goWatchType(method.Resolved.WatchItemType, servicePackage)
			change := goWatchType(method.Resolved.WatchChangeType, servicePackage)
			if handlerEmpty {
				fmt.Fprintf(&b, "\t%s(caller *servicemanager.Caller) (*collection.WatchSource[%s, %s], error)\n",
					method.Name, item, change)
			} else {
				fmt.Fprintf(&b, "\t%s(caller *servicemanager.Caller, req *%s) (*collection.WatchSource[%s, %s], error)\n",
					method.Name, goInput, item, change)
			}
		} else if method.IsPageCollection() {
			// PAGE: a unary, client-driven window. The generated wrapper owns the
			// page_token codec and the trust-tier page_size bound; the handler is a
			// keyset producer — given the decoded PageParams{Limit, After} (plus req
			// for the non-pagination filter fields) it returns one collection.Page
			// (items + the cursor to resume after + an optional Total).
			item := goWatchType(method.Resolved.PageItemType, servicePackage)
			if handlerEmpty {
				fmt.Fprintf(&b, "\t%s(ctx context.Context, caller *servicemanager.Caller, page collection.PageParams) (collection.Page[*%s], error)\n",
					method.Name, item)
			} else {
				fmt.Fprintf(&b, "\t%s(ctx context.Context, caller *servicemanager.Caller, req *%s, page collection.PageParams) (collection.Page[*%s], error)\n",
					method.Name, goInput, item)
			}
		} else if method.ServerStreaming {
			if handlerEmpty {
				fmt.Fprintf(&b, "\t%s(caller *servicemanager.Caller, stream grpc.ServerStreamingServer[%s]) error\n",
					method.Name, goOutput)
			} else {
				fmt.Fprintf(&b, "\t%s(caller *servicemanager.Caller, req *%s, stream grpc.ServerStreamingServer[%s]) error\n",
					method.Name, goInput, goOutput)
			}
		} else if method.ClientStreaming {
			fmt.Fprintf(&b, "\t%s(caller *servicemanager.Caller, stream grpc.ClientStreamingServer[%s, %s]) error\n",
				method.Name, goInput, goOutput)
		} else {
			// Unary: omit Empty/TraceRequest input param, return error-only for Empty output
			if handlerEmpty && emptyOutput {
				fmt.Fprintf(&b, "\t%s(ctx context.Context, caller *servicemanager.Caller) error\n",
					method.Name)
			} else if handlerEmpty {
				fmt.Fprintf(&b, "\t%s(ctx context.Context, caller *servicemanager.Caller) (*%s, error)\n",
					method.Name, goOutput)
			} else if emptyOutput {
				fmt.Fprintf(&b, "\t%s(ctx context.Context, caller *servicemanager.Caller, req *%s) error\n",
					method.Name, goInput)
			} else {
				fmt.Fprintf(&b, "\t%s(ctx context.Context, caller *servicemanager.Caller, req *%s) (*%s, error)\n",
					method.Name, goInput, goOutput)
			}
		}
	}
	b.WriteString("}")
	return b.String()
}

// typeHasTraceFields returns true if a proto type has the injected trace_id
// field. True for user-defined types and trace.TraceRequest. Returns false for
// google.protobuf.*, sys/* types, and google.protobuf.Empty.
func typeHasTraceFields(fullType, servicePackage, parentDir string, crossPkgTypes map[string]string, skippedTraceTypes proto.SkippedTraceTypes) bool {
	if isTraceRequestType(fullType) {
		return true
	}
	if fullType == "" || isEmptyType(fullType) {
		return false
	}
	// Types that were skipped during trace injection (they define their own
	// trace_id or noop at non-standard field numbers) don't have the injected
	// trace_id/noop pair — don't emit trace handling code for them.
	if skippedTraceTypes[fullType] {
		return false
	}
	parts := strings.Split(fullType, ".")
	if len(parts) <= 1 {
		return !strings.HasPrefix(parentDir, "sys")
	}
	pkg := strings.Join(parts[:len(parts)-1], ".")
	if pkg == servicePackage {
		return !strings.HasPrefix(parentDir, "sys")
	}
	if pkg == "google.protobuf" {
		return false
	}
	if dir, ok := crossPkgTypes[pkg]; ok {
		return !strings.HasPrefix(dir, "sys")
	}
	return !strings.HasPrefix(parentDir, "sys")
}

// goDeploymentConfigWriteRefusal renders only the gRPC entry point. Direct
// calls to the store can still install the configuration in-process.
func goDeploymentConfigWriteRefusal(m *parser.MethodInfo, input, output string, accountingPrelude func(string, bool) string) string {
	args := "ctx context.Context, req *" + input
	result := "(__resp *" + output + ", __err error)"
	ctx := "ctx"
	fail := "return nil, "
	if m.ClientStreaming || m.ServerStreaming {
		result, fail, ctx = "(__err error)", "return ", "stream.Context()"
		switch {
		case m.ClientStreaming && m.ServerStreaming:
			args = fmt.Sprintf("stream grpc.BidiStreamingServer[%s, %s]", input, output)
		case m.ClientStreaming:
			args = fmt.Sprintf("stream grpc.ClientStreamingServer[%s, %s]", input, output)
		default:
			args = fmt.Sprintf("req *%s, stream grpc.ServerStreamingServer[%s]", input, output)
		}
	}
	return fmt.Sprintf(`
func (p *{{.ServerName}}) %s(%s) %s {%s
	%sstatus.Error(codes.PermissionDenied, %q)
}
`, m.Name, args, result, accountingPrelude(ctx, !m.ClientStreaming && !m.ServerStreaming), fail, proto.DeploymentConfigWriteRefusal(m.Name))
}

// generateGRPCWrapper generates a gRPC method wrapper with validation for ServiceServer.
// The wrapper extracts the caller identity from context, sanitizes the context to strip
// gRPC metadata and raw token values, and delegates to the Handler interface.
// Auth is skipped when disabled by proto annotations or for c2d local-IPC services.
// grpcName is the service's grpc_config name (e.g. "sentinel") used to construct the AccountingMethod.
func generateGRPCWrapper(svc *parser.ServiceInfo, method *parser.MethodInfo, servicePackage, parentDir, grpcName string, accountingMap map[string]service.AccountingInfo, crossPkgTypes map[string]string, skippedTraceTypes proto.SkippedTraceTypes, san *egressSanitizer) string {
	goInput := goTypeRef(method.FullInputType, method.InputType, servicePackage)
	goOutput := goTypeRef(method.FullOutputType, method.OutputType, servicePackage)
	emptyInput := isEmptyType(method.FullInputType)
	emptyOutput := isEmptyType(method.FullOutputType)
	handlerEmpty := emptyInput || isTraceRequestType(method.FullInputType)
	inputHasTrace := typeHasTraceFields(method.FullInputType, servicePackage, parentDir, crossPkgTypes, skippedTraceTypes)
	// rowTrace: does a record type carry the injected trace_id the write
	// surface clears off a stored row (#313)?
	rowTrace := func(record string) bool {
		return typeHasTraceFields(record, servicePackage, parentDir, crossPkgTypes, skippedTraceTypes)
	}
	validateInput := goValidateRef(method.FullInputType, method.InputType, servicePackage)
	validateOutput := goValidateRef(method.FullOutputType, method.OutputType, servicePackage)

	// c2d services skip token auth: the ServiceManager hosts them on its c2d
	// unix-socket server, whose owner-only permissions are the boundary (see
	// docs/API.md "C2D server auth-skip scope"). Validation still runs.
	skipAuth := method.AuthDisabled || svc.AuthDisabled || svc.IsC2D
	authAnyUser := method.AuthAnyUser

	fullMethodConstant := fmt.Sprintf(`"/%s" + types.%s_%s_FullMethodName`, parentDir, svc.Name, method.Name)
	var inputValidation string
	if validateInput != "" {
		inputValidation = fmt.Sprintf(`
	// Validate request before invoking the handler.
	if err := %s(req); err != nil {
		return nil, status.Error(codes.InvalidArgument, fmt.Sprintf("validation failed: %%v", err))
	}
`, validateInput)
	}

	// (spec.rpc).route_field: the tenant routing backstop, after request
	// validation and before the handler. The request names its target tenant;
	// one that is not a tid, or (on a tenant-owned instance) names another
	// tenant, should never have been routed here and is refused.
	routed := method.RouteField != nil
	routeCheck := func(ret string) string {
		if !routed {
			return ""
		}
		return fmt.Sprintf(`
	// Tenant routing backstop: the route field must name this instance's tenant.
	if err := p.checkRoute(%s, req); err != nil {
		return %serr
	}
`, fullMethodConstant, ret)
	}
	inputValidation += routeCheck("nil, ")

	// Build the AccountingMethod field assignment.
	// e.g. grpcName="sentinel", svc.Name="Dashboard", method.Name="GetClusterInfo"
	// → field: "Sentinel" (PascalCase of grpcName)
	// → enum: services_pb.SentinelRPCs_SENTINEL_RPCS_GET_CLUSTER_INFO
	// Skip accounting if grpcName is empty or this method isn't in the enum
	// (e.g., synthesized state service RPCs that share a grpcName).
	hasAccounting := false
	if grpcName != "" {
		if info, ok := accountingMap[grpcName]; ok {
			hasAccounting = info.RPCs[method.Name]
		}
	}

	var accountingMethodBlock string
	if hasAccounting {
		accountingField := strutil.ToPascalCase(grpcName)
		enumTypeName := accountingField + "RPCs"
		enumValueName := strings.ToUpper(strutil.ToSnakeCase(accountingField)) + "_RPCS_" + strings.ToUpper(strutil.ToSnakeCase(method.Name))

		accountingMethodBlock = fmt.Sprintf(`
	accountingMethod := &accounting_method_pb.AccountingMethod{%s: services_pb.%s_%s}`,
			accountingField, enumTypeName, enumValueName)
	}
	// stageAccounting advances the recorded stage; nothing without accounting.
	stageAccounting := func(stage string) string {
		if !hasAccounting {
			return ""
		}
		return "\n\t__stage = am." + stage
	}

	// On an auth_any_user method target_namespace_field is not a request field
	// name but an authored FIXED namespace literal. Unset means no namespace
	// check at all — "any authenticated user can call this RPC". Defaulting it
	// to "/" would gate on IsAtOrBelow(callerNamespace, "/"), which is true only
	// for a caller whose own namespace is exactly "/" — i.e. it would deny every
	// real caller, the inverse of the annotation.
	authAnyUserTarget := strings.TrimSpace(method.TargetNamespaceField)
	authAnyUserCall := func(ctxExpr string) string {
		if authAnyUserTarget == "" {
			return fmt.Sprintf("p.authenticate(%s)", ctxExpr)
		}
		return fmt.Sprintf("p.authenticateAtOrBelow(%s, %q)", ctxExpr, authAnyUserTarget)
	}
	authAnyUserComment := "// Authenticate (auth_any_user: any authenticated caller)"
	if authAnyUserTarget != "" {
		authAnyUserComment = "// Authenticate (auth_any_user: fixed namespace target)"
	}

	// Build optional authorize block
	// Every auth check binds the token it verified to authTok; callerExtractFor
	// below builds the caller from that same token. Reading the identity back out
	// of the context instead would read a key nothing on this path ever writes.
	var authBlock string
	authenticateOnlyBlock := `
authTok, err := p.authenticate(%s)
if err != nil {
	return %s
}`
	if !skipAuth {
		if authAnyUser {
			// auth_any_user: verify token signature + audience, and — only when a
			// fixed target namespace was authored — that the caller is at-or-above it.
			authBlock = fmt.Sprintf(`
authTok, err := %s
if err != nil {
	return %%s
}`, authAnyUserCall("%s"))
		} else {
			authBlock = fmt.Sprintf(`
authTok, err := p.authorize(%%s, %s, %%s)
if err != nil {
	return %%s
}`, fullMethodConstant)
		}
	}

	// Caller extraction block — the caller is the token the auth check that just
	// ran verified (authTok). On a skipAuth method nothing was verified, so there
	// is no caller at all, which is the documented contract ("nil only when auth
	// is disabled").
	// Logs only non-sensitive token identifiers (sub, aud) at DEBUG — never the
	// full claims payload, which carries entitlements and custom claims.
	// failRet is the shape's return before an error: "return" on a stream,
	// "return nil," on a unary or page rpc.
	callerExtractFor := func(ctxExpr, failRet string) string {
		recordCaller := ""
		if hasAccounting {
			recordCaller = "\n__caller = caller" + stageAccounting("StageRequest")
		}
		recordCaller += goRecordPlaneProductRefusal(svc, method.Name, failRet)
		if skipAuth {
			return fmt.Sprintf(`
// No caller identity: auth is disabled for this method, so no token was verified.
requestID := servicemanager.RequestIDFromContext(%s)
var caller *servicemanager.Caller
zap.L().Debug("rpc (no token)",
	zap.String("method", %s),
	zap.String("request_id", requestID))`, ctxExpr, fullMethodConstant) + recordCaller
		}
		return fmt.Sprintf(`
// Caller identity is the token the auth check above verified.
requestID := servicemanager.RequestIDFromContext(%s)
var caller *servicemanager.Caller
if authTok != nil {
	caller = servicemanager.NewCaller(authTok, requestID)
	zap.L().Debug("rpc",
		zap.String("method", %s),
		zap.String("request_id", requestID),
		zap.String("sub", authTok.GetSubject()),
		zap.String("aud", authTok.GetAudience()))
} else {
	zap.L().Debug("rpc (no token)",
		zap.String("method", %s),
		zap.String("request_id", requestID))
}`, ctxExpr, fullMethodConstant, fullMethodConstant) + recordCaller
	}

	// Accounting (tacplus#273): one record per call, on every exit path. The
	// prelude defers the record; the call path advances __stage as it goes, so
	// a call stopped by authentication, a guard, the handler or the response
	// checks is recorded with its outcome and typed reason. Unary calls install
	// the RpcMetrics a handler attaches through am.SetRecordsReturned/AddBytes.
	// The accounting_internal marker is honored only on a call whose verified
	// caller is a service: storing accounting is not accounted, and a user cannot
	// switch its own accounting off.
	accountingPrelude := func(ctxExpr string, unary bool) string {
		if !hasAccounting {
			return ""
		}
		metrics, metricsArg := "", "nil"
		if unary {
			metrics = `
		__mctx, __metrics := am.WithMetrics(ctx)
		ctx = __mctx`
			metricsArg = "am.MetricsOrNil(__metrics)"
		}
		marker := fmt.Sprintf(`
			if __caller != nil && __caller.Token().GetSubType() == "service" && am.IsAccountingInternal(%s) {
				return
			}`, ctxExpr)
		return fmt.Sprintf(`
	// Accounting: one record per call, whatever its outcome.
	__start := time.Now()
	__stage := am.StageAuth
	var __caller *servicemanager.Caller
	if p.emitter != nil {%s%s
		defer func() {%s
			var identityMap map[string]string
			if __caller != nil {
				payload := __caller.Token().Proto().Payload
				identityMap = map[string]string{}
				for _, k := range []string{"sub", "aud", "iss", "azp", "act"} {
					if v, ok := payload[k]; ok && v != "" { identityMap[k] = v }
				}
			}
			p.emitter.Rpc(%s, accountingMethod, __stage, __err, time.Since(__start).Milliseconds(), %s, identityMap, servicemanager.RequestIDFromContext(%s))
		}()
	}`, accountingMethodBlock, metrics, marker, ctxExpr, metricsArg, ctxExpr)
	}
	if san != nil && san.deploymentConfigWrites[servicePackage+"."+svc.Name+"/"+method.Name] {
		return goDeploymentConfigWriteRefusal(method, goInput, goOutput, accountingPrelude)
	}
	var streamInputValidation string
	if validateInput != "" && !handlerEmpty {
		streamInputValidation = fmt.Sprintf(`
	// Validate request before invoking the handler.
	if err := %s(req); err != nil {
		return status.Error(codes.InvalidArgument, fmt.Sprintf("validation failed: %%v", err))
	}`, validateInput)
	}
	if !method.ClientStreaming {
		streamInputValidation += routeCheck("")
	}

	serverStreamArg := "stream"
	if validateOutput != "" {
		serverStreamArg = fmt.Sprintf("{{.ServerName}}ValidatingServerStreamingServer[%s]{ServerStreamingServer: stream, validate: %s}", goOutput, validateOutput)
	}
	// (spec.record).min_group_size on a streamed size (Subscribe<T>Count): the
	// same arithmetic as the unary count, delivered repeatedly. The guard wraps
	// the validating delegate, so a below-threshold frame fails the stream with
	// PermissionDenied rather than being withheld — a stream that goes quiet at
	// exactly N-1 discloses the crossing by silence.
	if g := goMinGroupSizeStreamGuard(method, san.minGroupSizeField(method.FullOutputType, servicePackage), goOutput); g != "" {
		serverStreamArg = fmt.Sprintf("{{.ServerName}}GuardedServerStreamingServer[%s]{ServerStreamingServer: %s, guard: %s}", goOutput, serverStreamArg, g)
	}

	needsStreamMessageAuth := method.ClientStreaming && method.TargetNamespaceField != "" && !skipAuth && !authAnyUser
	streamMessageAuthorize := "nil"
	if needsStreamMessageAuth {
		streamMessageAuthorize = fmt.Sprintf("func(req *%s) error { _, err := p.authorize(stream.Context(), %s, req); return err }", goInput, fullMethodConstant)
	}

	// (spec.principal)/(spec.namespace) on a request STREAM. The claim is a
	// property of the call and cannot change mid-stream, but the check runs on
	// EVERY inbound message: a request stream is not one request, and message N
	// naming a principal message N-1 did not is the same forgery the unary
	// check refuses. Recv() applies it before the handler ever sees the message.
	streamMessageScope := "nil"
	if method.ClientStreaming && !handlerEmpty {
		if b := goRequestScopeBlocks(san, method, servicePackage, "req", "\t\t", "return"); b != "" {
			streamMessageScope = fmt.Sprintf("func(req *%s) error {\n%s\t\treturn nil\n\t}", goInput, b)
		}
	}

	// A routed request stream is checked message by message: every inbound
	// message names its tenant, and each must name this instance's.
	streamMessageRoute := "nil"
	if routed && method.ClientStreaming {
		streamMessageRoute = goStreamMessageRoute(svc, method, goInput, fullMethodConstant)
	}

	clientStreamArg := "stream"
	if validateInput != "" || (validateOutput != "" && !emptyOutput) || needsStreamMessageAuth || streamMessageScope != "nil" || streamMessageRoute != "nil" {
		clientStreamArg = fmt.Sprintf("{{.ServerName}}ValidatingClientStreamingServer[%s, %s]{ClientStreamingServer: stream, authorizeReq: %s, scopeReq: %s, validateReq: %s, routeReq: %s, validateRes: %s}", goInput, goOutput, streamMessageAuthorize, streamMessageScope, validationFuncOrNil(validateInput), streamMessageRoute, validationFuncOrNil(validateOutput))
	}

	bidiStreamArg := "stream"
	if validateInput != "" || validateOutput != "" || needsStreamMessageAuth || streamMessageScope != "nil" || streamMessageRoute != "nil" {
		bidiStreamArg = fmt.Sprintf("{{.ServerName}}ValidatingBidiStreamingServer[%s, %s]{BidiStreamingServer: stream, authorizeReq: %s, scopeReq: %s, validateReq: %s, routeReq: %s, validateRes: %s}", goInput, goOutput, streamMessageAuthorize, streamMessageScope, validationFuncOrNil(validateInput), streamMessageRoute, validationFuncOrNil(validateOutput))
	}

	if method.ClientStreaming && method.ServerStreaming {
		var checks string
		if !skipAuth {
			if authAnyUser {
				checks += fmt.Sprintf(authBlock, "stream.Context()", "err")
			} else if needsStreamMessageAuth {
				checks += fmt.Sprintf(authenticateOnlyBlock, "stream.Context()", "err")
			} else {
				checks += fmt.Sprintf(authBlock, "stream.Context()", "nil", "err")
			}
		}
		callerExtract := callerExtractFor("stream.Context()", "return")

		// The generated MCP session carrier has no handler method to delegate to:
		// the whole session is generated (mcp_dispatch_gen.go). It authorizes and
		// extracts its caller exactly as any other bidi rpc — the carrier IS an
		// ordinary rpc with an ordinary auth model — and then hands the validated
		// stream to the generated session server.
		handlerCall := fmt.Sprintf("p.handler.%s(caller, %s)", method.Name, bidiStreamArg)
		if goIsMcpCarrier(svc, method) {
			handlerCall = fmt.Sprintf("serve%sMcpSession(stream.Context(), p.handler, caller, %s)", svc.Name, bidiStreamArg)
			// Fail closed: every server-computed predicate in the tool surface
			// comes from this caller, so a session with no verified identity
			// would run its tools unscoped.
			callerExtract += `
	if caller == nil {
		return status.Error(codes.Unauthenticated, "an MCP session requires an authenticated caller")
	}
`
		}

		if hasAccounting {
			return fmt.Sprintf(`// %s implements %s.%s (bidirectional streaming)
	func (p *{{.ServerName}}) %s(stream grpc.BidiStreamingServer[%s, %s]) (__err error) {%s%s%s%s
		return %s
	}`, method.Name, svc.Name, method.Name, method.Name, goInput, goOutput, accountingPrelude("stream.Context()", false), checks, callerExtract, stageAccounting("StageHandler"), handlerCall)
		}
		return fmt.Sprintf(`// %s implements %s.%s (bidirectional streaming)
	func (p *{{.ServerName}}) %s(stream grpc.BidiStreamingServer[%s, %s]) error {%s%s
		return %s
	}`, method.Name, svc.Name, method.Name, method.Name, goInput, goOutput, checks, callerExtract, handlerCall)
	} else if method.IsTier2SnapshotCollection() {
		// Tier-2 SNAPSHOT collection: the wire is still server-streaming, but the
		// handler returns a materialized []*Item; the wrapper chunks it into
		// bounded stream sends (gRPC-go's Send applies flow control). Output
		// validation is preserved by sending through serverStreamArg.
		var checks string
		if !skipAuth {
			if authAnyUser {
				checks += fmt.Sprintf(authBlock, "stream.Context()", "err")
			} else {
				checks += fmt.Sprintf(authBlock, "stream.Context()", "req", "err")
			}
		}
		callerExtract := callerExtractFor("stream.Context()", "return")
		callerExtract += goRequestScopeBlocks(san, method, servicePackage, "req", "\t", "return")
		handlerSlice := fmt.Sprintf("p.handler.%s(caller, req)", method.Name)
		if handlerEmpty {
			handlerSlice = fmt.Sprintf("p.handler.%s(caller)", method.Name)
		}
		// Egress data entitlement: sanitize each materialized item after the handler
		// returns (fresh slice — never mutate the handler's backing array).
		var tier2San string
		if t, ok := san.sanitizableType(method.FullOutputType, servicePackage); ok {
			callerExtract += egressSanitizePreamble([]sanTarget{t})
			tier2San = "\n" + egressSanitizeSliceStmt(t, "items", goOutput, "\t\t")
		}
		if hasAccounting {
			return fmt.Sprintf(`// %s implements %s.%s (Tier-2 SNAPSHOT collection over server streaming)
	func (p *{{.ServerName}}) %s(req *%s, stream grpc.ServerStreamingServer[%s]) (__err error) {%s%s%s%s%s
		return func() error {
			items, err := %s
			if err != nil {
				return err
			}%s
			sendStream := %s
			for _, item := range items {
				if err := sendStream.Send(item); err != nil {
					return err
				}
			}
			return nil
		}()
	}`, method.Name, svc.Name, method.Name, method.Name, goInput, goOutput, accountingPrelude("stream.Context()", false), checks, callerExtract, streamInputValidation, stageAccounting("StageHandler"), handlerSlice, tier2San, serverStreamArg)
		}
		return fmt.Sprintf(`// %s implements %s.%s (Tier-2 SNAPSHOT collection over server streaming)
	func (p *{{.ServerName}}) %s(req *%s, stream grpc.ServerStreamingServer[%s]) error {%s%s%s
		items, err := %s
		if err != nil {
			return err
		}%s
		sendStream := %s
		for _, item := range items {
			if err := sendStream.Send(item); err != nil {
				return err
			}
		}
		return nil
	}`, method.Name, svc.Name, method.Name, method.Name, goInput, goOutput, checks, callerExtract, streamInputValidation, handlerSlice, tier2San, serverStreamArg)
	} else if method.IsWatchCollection() {
		// WATCH: handler returns a WatchSource (snapshot + change feed). The wrapper
		// owns the {Method}WatchEvent envelope: send snapshot_item* then
		// snapshot_done=R (when from_revision==0), then deltas after R via the shared
		// per-scope replay ring (Hub). A resume point behind the ring yields
		// collection.ErrRelist (OUT_OF_RANGE). Teardown via stream-context cancel.
		var checks string
		if !skipAuth {
			if authAnyUser {
				checks += fmt.Sprintf(authBlock, "stream.Context()", "err")
			} else {
				checks += fmt.Sprintf(authBlock, "stream.Context()", "req", "err")
			}
		}
		callerExtract := callerExtractFor("stream.Context()", "return")
		callerExtract += goPredicatePins(san, method, servicePackage, "\t", "return", svc.IsC2S, goRecordPlaneS2S(svc))
		callerExtract += goRequestScopeBlocks(san, method, servicePackage, "req", "\t", "return")
		// Watch<T>Changes (#163): the tenant pin of the record write surface.
		callerExtract += goRecordEntryPre(method, "return", rowTrace)
		// (spec.store_principal)/(spec.store_namespace)/(spec.record).private on
		// the WATCH seam: resolved once here, applied to every snapshot_item and
		// every delta inside the producer loop below, before the frame is
		// sanitized and sent. A shape the guards cannot walk was already refused
		// (goStreamEgressRefusal), so the error here cannot fire.
		watchEgressPre, watchItemGuard, watchChangeGuard, _ := goWatchEgressFilter(san, svc, method, servicePackage, "\t", "return")
		callerExtract += watchEgressPre
		oneof := strutil.ToPascalCase(method.Resolved.WatchOneOf)
		change := goWatchType(method.Resolved.WatchChangeType, servicePackage)
		hubVar := "{{.ServerName}}WatchHub" + method.Name
		sendWatchEvent := fmt.Sprintf(`
	sendWatchEvent := func(event *%s) error {
		return stream.Send(event)
	}`, goOutput)
		if validateOutput != "" {
			sendWatchEvent = fmt.Sprintf(`
	sendWatchEvent := func(event *%s) error {
		if err := %s(event); err != nil {
			return status.Error(codes.Internal, fmt.Sprintf("response validation failed: %%v", err))
		}
		return stream.Send(event)
	}`, goOutput, validateOutput)
		}
		snapshotSend := fmt.Sprintf("sendWatchEvent(&%s{%s: &%s_SnapshotItem{SnapshotItem: item}})", goOutput, oneof, goOutput)
		doneSend := fmt.Sprintf("sendWatchEvent(&%s{%s: &%s_SnapshotDone{SnapshotDone: src.Revision}})", goOutput, oneof, goOutput)
		deltaSend := fmt.Sprintf("sendWatchEvent(&%s{%s: &%s_Delta{Delta: change}})", goOutput, oneof, goOutput)
		watchCall := fmt.Sprintf("%s.Watch(src.Scope, resumeRev, src.Changes, func(c *%s) int64 { return c.Get%s() })",
			hubVar, change, toGoFieldName(method.Resolved.WatchRevisionField))
		// Egress data entitlement: sanitize each snapshot item AND each delta before
		// send. A sanitizable item/change is sanitized whole (Sanitize<T> clones); an
		// injected envelope (e.g. <T>WatchChange) is cloned first — delta envelopes
		// come from the shared replay ring and must never be mutated in place — then
		// its record-bearing fields are sanitized.
		itemGoType := goWatchType(method.Resolved.WatchItemType, servicePackage)
		var watchTargets []sanTarget
		var itemSan, changeSan string
		if t, ok := san.sanitizableType(method.Resolved.WatchItemType, servicePackage); ok {
			watchTargets = append(watchTargets, t)
			itemSan = "\t\t\titem = " + t.sanitizeExpr("item") + "\n"
		} else if fs := san.envelopeSanFields(method.Resolved.WatchItemType, servicePackage); len(fs) > 0 {
			for _, f := range fs {
				watchTargets = append(watchTargets, f.Target)
			}
			itemSan = "\t\t\titem = proto.Clone(item).(*" + itemGoType + ")\n" + egressSanitizeEnvelopeStmts(fs, "item", "\t\t\t")
		}
		if t, ok := san.sanitizableType(method.Resolved.WatchChangeType, servicePackage); ok {
			watchTargets = append(watchTargets, t)
			changeSan = "\t\tchange = " + t.sanitizeExpr("change") + "\n"
		} else if fs := san.envelopeSanFields(method.Resolved.WatchChangeType, servicePackage); len(fs) > 0 {
			for _, f := range fs {
				watchTargets = append(watchTargets, f.Target)
			}
			changeSan = "\t\tchange = proto.Clone(change).(*" + change + ")\n" + egressSanitizeEnvelopeStmts(fs, "change", "\t\t")
		}
		if len(watchTargets) > 0 {
			callerExtract += egressSanitizePreamble(watchTargets)
		}
		// The guards run ahead of the sanitize on both legs: a frame the caller
		// may not see must not reach the sanitizer at all.
		// The service's per-item check (WatchSource.ItemDeliverable, #1321) sits
		// on the item leg where Deliverable sits on the change leg: on the item as
		// read, after the guards, before the sanitize, right before the send. An
		// item it rejects is never sent; the watcher gets the relist signal, and no
		// later item or snapshot_done.
		itemCheck := func(ret string) string {
			return "\t\t\tif src.ItemDeliverable != nil && !src.ItemDeliverable(item) {\n\t\t\t\treturn " + ret + "\n\t\t\t}\n"
		}
		itemSanPlain := watchItemGuard + itemCheck("collection.ErrRelist") + itemSan
		itemSan = watchItemGuard + itemCheck("recordErr(collection.ErrRelist)") + itemSan
		// The service's per-delivery check (WatchSource.Deliverable, #1303), on
		// the change as committed: after the guards, before the sanitize copies
		// it, right before the send, replays from the ring included. A change it
		// rejects is never sent; the watcher gets the relist signal instead.
		deliverCheck := func(ret string) string {
			return "\t\tif src.Deliverable != nil && !src.Deliverable(change) {\n\t\t\treturn " + ret + "\n\t\t}\n"
		}
		changeSanPlain := watchChangeGuard + deliverCheck("collection.ErrRelist") + changeSan
		changeSan = watchChangeGuard + deliverCheck("recordErr(collection.ErrRelist)") + changeSan
		// The request only supplies a resume point when it declares a
		// `from_revision` field (the standard {Method}Request). Handle-based
		// watch requests (the record plane's QueryHandle) omit it — start from 0
		// (snapshot + live), which is what Java's wrapper does with the same
		// flag. Reading it off the request unconditionally did not compile the
		// moment a Go service actually hosted the record query plane.
		fromRevExpr := "req.GetFromRevision()"
		if !method.Resolved.WatchHasFromRevision {
			fromRevExpr = "int64(0)"
		}
		if hasAccounting {
			return fmt.Sprintf(`var %s = collection.NewHub[%s](%d, %d)

// %s implements %s.%s (WATCH collection over server streaming)
func (p *{{.ServerName}}) %s(req *%s, stream grpc.ServerStreamingServer[%s]) (__err error) {%s%s%s%s%s
	// The accounting record reads the error the stream ends with (__err).
	recordErr := func(err error) error { return err }
	src, err := p.handler.%s(caller, req)
	if err != nil {
		return recordErr(err)
	}
%s
	ctx := stream.Context()
	fromRev := %s
	resumeRev := fromRev
	if fromRev == 0 {
		for item, serr := range src.Snapshot {
			if serr != nil {
				return recordErr(serr)
			}
			if ctx.Err() != nil {
				return recordErr(ctx.Err())
			}
%s			if e := %s; e != nil {
				return recordErr(e)
			}
		}
		if e := %s; e != nil {
			return recordErr(e)
		}
		resumeRev = src.Revision
	}
	for change, cerr := range %s {
		if cerr != nil {
			return recordErr(cerr)
		}
		if ctx.Err() != nil {
			return recordErr(ctx.Err())
		}
%s		if e := %s; e != nil {
			return recordErr(e)
		}
	}
	return nil
}`, hubVar, change, method.Resolved.ReplayDepth, method.Resolved.IdleSecs, method.Name, svc.Name, method.Name, method.Name, goInput, goOutput, accountingPrelude("stream.Context()", false), checks, callerExtract, streamInputValidation, stageAccounting("StageHandler"), method.Name, sendWatchEvent, fromRevExpr, itemSan, snapshotSend, doneSend, watchCall, changeSan, deltaSend)
		}
		return fmt.Sprintf(`var %s = collection.NewHub[%s](%d, %d)

// %s implements %s.%s (WATCH collection over server streaming)
func (p *{{.ServerName}}) %s(req *%s, stream grpc.ServerStreamingServer[%s]) error {%s%s%s
	src, err := p.handler.%s(caller, req)
	if err != nil {
		return err
	}
%s
	ctx := stream.Context()
	fromRev := %s
	resumeRev := fromRev
	if fromRev == 0 {
		for item, serr := range src.Snapshot {
			if serr != nil {
				return serr
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
%s			if e := %s; e != nil {
				return e
			}
		}
		if e := %s; e != nil {
			return e
		}
		resumeRev = src.Revision
	}
	for change, cerr := range %s {
		if cerr != nil {
			return cerr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
%s		if e := %s; e != nil {
			return e
		}
	}
	return nil
}`, hubVar, change, method.Resolved.ReplayDepth, method.Resolved.IdleSecs, method.Name, svc.Name, method.Name, method.Name, goInput, goOutput, checks, callerExtract, streamInputValidation, method.Name, sendWatchEvent, fromRevExpr, itemSanPlain, snapshotSend, doneSend, watchCall, changeSanPlain, deltaSend)
	} else if method.IsTier3SnapshotCollection() {
		// Tier-3 SNAPSHOT cursor: handler returns a lazy iter.Seq2 producer; drive
		// it, sending each item (gRPC-go Send applies flow control). On client
		// cancel or send error the range-func returns false → the producer's
		// cleanup runs (deterministic teardown).
		var checks string
		if !skipAuth {
			if authAnyUser {
				checks += fmt.Sprintf(authBlock, "stream.Context()", "err")
			} else {
				checks += fmt.Sprintf(authBlock, "stream.Context()", "req", "err")
			}
		}
		callerExtract := callerExtractFor("stream.Context()", "return")
		callerExtract += goRequestScopeBlocks(san, method, servicePackage, "req", "\t", "return")
		handlerSeq := fmt.Sprintf("p.handler.%s(caller, req)", method.Name)
		if handlerEmpty {
			handlerSeq = fmt.Sprintf("p.handler.%s(caller)", method.Name)
		}
		// Egress data entitlement: sanitize each lazily-pulled item before send
		// (Sanitize<T> clones — the producer's records are never mutated).
		var tier3San string
		if t, ok := san.sanitizableType(method.FullOutputType, servicePackage); ok {
			callerExtract += egressSanitizePreamble([]sanTarget{t})
			tier3San = "\n\t\t\titem = " + t.sanitizeExpr("item")
		} else if fs := san.envelopeSanFields(method.FullOutputType, servicePackage); len(fs) > 0 {
			var targets []sanTarget
			for _, f := range fs {
				targets = append(targets, f.Target)
			}
			callerExtract += egressSanitizePreamble(targets)
			tier3San = "\n\t\t\titem = proto.Clone(item).(*" + goOutput + ")\n" + egressSanitizeEnvelopeStmts(fs, "item", "\t\t\t")
		}
		drive := fmt.Sprintf(`seq(func(item *%s, err error) bool {
			if err != nil {
				sendErr = err
				return false
			}
			if ctx.Err() != nil {
				sendErr = ctx.Err()
				return false
			}%s
			if e := sendStream.Send(item); e != nil {
				sendErr = e
				return false
			}
			return true
		})`, goOutput, tier3San)
		if hasAccounting {
			return fmt.Sprintf(`// %s implements %s.%s (Tier-3 SNAPSHOT cursor over server streaming)
	func (p *{{.ServerName}}) %s(req *%s, stream grpc.ServerStreamingServer[%s]) (__err error) {%s%s%s%s%s
		return func() error {
			seq, err := %s
			if err != nil {
				return err
			}
			ctx := stream.Context()
			sendStream := %s
			var sendErr error
			%s
			return sendErr
		}()
	}`, method.Name, svc.Name, method.Name, method.Name, goInput, goOutput, accountingPrelude("stream.Context()", false), checks, callerExtract, streamInputValidation, stageAccounting("StageHandler"), handlerSeq, serverStreamArg, drive)
		}
		return fmt.Sprintf(`// %s implements %s.%s (Tier-3 SNAPSHOT cursor over server streaming)
	func (p *{{.ServerName}}) %s(req *%s, stream grpc.ServerStreamingServer[%s]) error {%s%s%s
		seq, err := %s
		if err != nil {
			return err
		}
		ctx := stream.Context()
		sendStream := %s
		var sendErr error
		%s
		return sendErr
	}`, method.Name, svc.Name, method.Name, method.Name, goInput, goOutput, checks, callerExtract, streamInputValidation, handlerSeq, serverStreamArg, drive)
	} else if method.ServerStreaming {
		var checks string
		if !skipAuth {
			if authAnyUser {
				checks += fmt.Sprintf(authBlock, "stream.Context()", "err")
			} else {
				checks += fmt.Sprintf(authBlock, "stream.Context()", "req", "err")
			}
		}
		callerExtract := callerExtractFor("stream.Context()", "return")
		callerExtract += goRequestScopeBlocks(san, method, servicePackage, "req", "\t", "return")
		// Tenant-pinned read (#130): every frame is filtered before validation.
		if pin, ok := san.tenantPin(servicePackage, svc.Name, method.Name); ok {
			callerExtract += goTenantPinPre(pin, "return")
			serverStreamArg = goTenantPinStream(pin, goOutput, serverStreamArg)
		}
		handlerCall := fmt.Sprintf("p.handler.%s(caller, req, %s)", method.Name, serverStreamArg)
		if handlerEmpty {
			handlerCall = fmt.Sprintf("p.handler.%s(caller, %s)", method.Name, serverStreamArg)
		}
		if hasAccounting {
			return fmt.Sprintf(`// %s implements %s.%s (server streaming)
	func (p *{{.ServerName}}) %s(req *%s, stream grpc.ServerStreamingServer[%s]) (__err error) {%s%s%s%s%s
		return %s
	}`, method.Name, svc.Name, method.Name, method.Name, goInput, goOutput, accountingPrelude("stream.Context()", false), checks, callerExtract, streamInputValidation, stageAccounting("StageHandler"), handlerCall)
		}
		return fmt.Sprintf(`// %s implements %s.%s (server streaming)
	func (p *{{.ServerName}}) %s(req *%s, stream grpc.ServerStreamingServer[%s]) error {%s%s%s
		return %s
	}`, method.Name, svc.Name, method.Name, method.Name, goInput, goOutput, checks, callerExtract, streamInputValidation, handlerCall)
	} else if method.ClientStreaming {
		var checks string
		if !skipAuth {
			if authAnyUser {
				checks += fmt.Sprintf(authBlock, "stream.Context()", "err")
			} else if needsStreamMessageAuth {
				checks += fmt.Sprintf(authenticateOnlyBlock, "stream.Context()", "err")
			} else {
				checks += fmt.Sprintf(authBlock, "stream.Context()", "nil", "err")
			}
		}
		callerExtract := callerExtractFor("stream.Context()", "return")
		if hasAccounting {
			return fmt.Sprintf(`// %s implements %s.%s (client streaming)
	func (p *{{.ServerName}}) %s(stream grpc.ClientStreamingServer[%s, %s]) (__err error) {%s%s%s%s
		return p.handler.%s(caller, %s)
	}`, method.Name, svc.Name, method.Name, method.Name, goInput, goOutput, accountingPrelude("stream.Context()", false), checks, callerExtract, stageAccounting("StageHandler"), method.Name, clientStreamArg)
		}
		return fmt.Sprintf(`// %s implements %s.%s (client streaming)
	func (p *{{.ServerName}}) %s(stream grpc.ClientStreamingServer[%s, %s]) error {%s%s
		return p.handler.%s(caller, %s)
	}`, method.Name, svc.Name, method.Name, method.Name, goInput, goOutput, checks, callerExtract, method.Name, clientStreamArg)
	} else if method.IsPageCollection() {
		// PAGE: a unary RPC carrying a client-driven window. The wrapper owns the
		// page_token codec and the trust-tier page_size bound (the runtime row cap
		// SNAPSHOT lacks); the handler is a keyset producer returning a
		// collection.Page. A malformed page_token is INVALID_ARGUMENT — never a
		// silent reset to page 1 (that would skip rows and read as success).
		itemsField := strutil.ToPascalCase(method.Resolved.PageItemsField)

		var pageAuth string
		if !skipAuth {
			if authAnyUser {
				pageAuth = fmt.Sprintf(`
	%s
	authTok, err := %s
	if err != nil {
		return nil, err
	}
`, authAnyUserComment, authAnyUserCall("ctx"))
			} else {
				pageAuth = fmt.Sprintf(`
	// Authorize
	authTok, err := p.authorize(ctx, %s, req)
	if err != nil {
		return nil, err
	}
`, fullMethodConstant)
			}
		}

		callerExtract := callerExtractFor("ctx", "return nil,")
		callerExtract += goPredicatePins(san, method, servicePackage, "\t", "return nil,", svc.IsC2S, goRecordPlaneS2S(svc))
		callerExtract += goRequestScopeBlocks(san, method, servicePackage, "req", "\t", "return nil,")

		var inputValidation string
		if validateInput != "" {
			inputValidation = fmt.Sprintf(`
	// Validate request before decoding the page token or invoking the handler.
	if err := %s(req); err != nil {
		return nil, status.Error(codes.InvalidArgument, fmt.Sprintf("validation failed: %%v", err))
	}
`, validateInput)
		}
		inputValidation += routeCheck("nil, ")

		handlerCall := fmt.Sprintf("p.handler.%s(sanitizeContext(ctx), caller, req, collection.PageParams{Limit: limit, After: after})", method.Name)
		if handlerEmpty {
			handlerCall = fmt.Sprintf("p.handler.%s(sanitizeContext(ctx), caller, collection.PageParams{Limit: limit, After: after})", method.Name)
		}

		// Egress data entitlement: sanitize every page item after the handler
		// returns (fresh slice — never mutate the handler's backing array).
		var pageSan string
		if t, ok := san.sanitizableType(method.Resolved.PageItemType, servicePackage); ok {
			pageItemGoType := goWatchType(method.Resolved.PageItemType, servicePackage)
			callerExtract += egressSanitizePreamble([]sanTarget{t})
			pageSan = "\n" + egressSanitizeSliceStmt(t, "page.Items", pageItemGoType, "\t")
		}
		// The egress row filters run over the page's items BEFORE it is
		// assembled — and ahead of the entitlement sanitize — so next_page_token
		// and total_count describe the rows the caller is actually shown.
		if pagePre, pageEgress := goPageEgressFilter(san, svc, method, servicePackage, "\t", "return nil,"); pageEgress != "" {
			callerExtract += pagePre
			pageSan = "\n" + pageEgress + pageSan
		}

		totalBlock := ""
		if method.Resolved.PageHasTotal {
			totalBlock = `
	// total_count is reported only when the handler computes it (Total >= 0);
	// a negative Total leaves total_count at 0 = "unknown", not "empty".
	if page.Total >= 0 {
		resp.TotalCount = page.Total
	}`
		}

		var outputValidation string
		if validateOutput != "" {
			outputValidation = fmt.Sprintf(`
	// Validate response before returning it to gRPC.
	if err := %s(resp); err != nil {
		return nil, status.Error(codes.Internal, fmt.Sprintf("response validation failed: %%v", err))
	}
`, validateOutput)
		}

		pageResults := "(*" + goOutput + ", error)"
		if hasAccounting {
			pageResults = "(__resp *" + goOutput + ", __err error)"
		}
		return fmt.Sprintf(`// %s implements %s.%s (PAGE collection — keyset pagination)
func (p *{{.ServerName}}) %s(ctx context.Context, req *%s) %s {%s%s%s%s
	// Decode the opaque page_token into a keyset cursor (bad token -> INVALID_ARGUMENT).
	after, ptErr := collection.DecodePageToken(req.GetPageToken())
	if ptErr != nil {
		return nil, ptErr
	}
	// Resolve the effective page size: default when unset, clamped to the trust ceiling.
	limit := collection.EffectivePageSize(int(req.GetPageSize()), %d, %d)%s
	page, err := %s
	if err != nil {
		return nil, err
	}%s%s
	// Encode the next cursor; an empty token signals the last page to the auto-pager.
	nextPageToken, encErr := collection.EncodePageToken(page.NextAfter)
	if encErr != nil {
		return nil, status.Error(codes.Internal, fmt.Sprintf("page token encode failed: %%v", encErr))
	}
	resp := &%s{
		%s:           page.Items,
		NextPageToken: nextPageToken,
	}%s
%s
	return resp, nil
}`, method.Name, svc.Name, method.Name,
			method.Name, goInput, pageResults, accountingPrelude("ctx", true), pageAuth, callerExtract, inputValidation,
			method.Resolved.DefaultPageSize, method.Resolved.MaxPageSize, stageAccounting("StageHandler"), handlerCall,
			stageAccounting("StageResponse"), pageSan,
			goOutput, itemsField, totalBlock, outputValidation)
	}

	// Unary method with validation

	// Trace v2: event-based tracing with Herald-issued trace_id.
	// A non-empty trace_id publishes a TraceEvent at this hop. If noop=true,
	// the handler is skipped. If noop=false (default), auth and handler run normally.
	var unaryAuth string
	noopEarlyReturn := fmt.Sprintf(`return &%s{}, nil`, goOutput)
	if emptyOutput {
		noopEarlyReturn = `return &emptypb.Empty{}, nil`
	}

	// Build typed trace rpc block using AccountingMethod if available.
	var traceRpcBlock, traceRpcResponseBlock string
	if hasAccounting {
		accountingField := strutil.ToPascalCase(grpcName)
		enumTypeName := accountingField + "RPCs"
		enumValueName := strings.ToUpper(strutil.ToSnakeCase(accountingField)) + "_RPCS_" + strings.ToUpper(strutil.ToSnakeCase(method.Name))
		traceRpcBlock = fmt.Sprintf("Rpc: &accounting_method_pb.AccountingMethod{%s: services_pb.%s_%s},\n\t\t\tKind: trace_pb.TraceEventKind_TRACE_EVENT_KIND_INTERNAL_REQUEST,", accountingField, enumTypeName, enumValueName)
		traceRpcResponseBlock = fmt.Sprintf("Rpc: &accounting_method_pb.AccountingMethod{%s: services_pb.%s_%s},\n\t\t\tKind: trace_pb.TraceEventKind_TRACE_EVENT_KIND_INTERNAL_RESPONSE,", accountingField, enumTypeName, enumValueName)
	} else {
		traceRpcBlock = "Kind: trace_pb.TraceEventKind_TRACE_EVENT_KIND_INTERNAL_REQUEST,"
		traceRpcResponseBlock = "Kind: trace_pb.TraceEventKind_TRACE_EVENT_KIND_INTERNAL_RESPONSE,"
	}

	if inputHasTrace && !skipAuth {
		traceInputValidation := inputValidation
		inputValidation = ""
		var innerAuth string
		if authAnyUser {
			innerAuth = fmt.Sprintf(`
		authTok, err := %s
		if err != nil {
			return nil, err
		}`, authAnyUserCall("ctx"))
		} else {
			innerAuth = fmt.Sprintf(`
		authTok, err := p.authorize(ctx, %s, req)
		if err != nil {
			return nil, err
		}`, fullMethodConstant)
		}
		unaryAuth = fmt.Sprintf(`
	// Trace v2: publish trace event, noop skips handler but not auth/validation
	isTracing := req.TraceId != ""
	isNoop := isTracing && req.Noop
	traceStart := time.Now()
%s%s
	// What the trace events say of the caller the auth check verified (#265).
	var traceTid, tracePeer string
	if isTracing {
		traceTid, tracePeer = authTok.TraceCaller()
	}
	_, _, _ = traceStart, traceTid, tracePeer
	if isTracing {
		round := p.traceRound()
		p.publishTrace(ctx, &trace_pb.TraceEvent{
			TraceId: req.TraceId,
			Round:   round,
			Tid:     traceTid,
			Peer:    tracePeer,
			%s
		})
		if isNoop {
			%s
		}
	}
`, innerAuth, traceInputValidation, traceRpcBlock, noopEarlyReturn)
	} else if inputHasTrace {
		traceInputValidation := inputValidation
		inputValidation = ""
		// Auth already disabled by annotation, but still handle trace
		unaryAuth = fmt.Sprintf(`
	// Trace v2: publish trace event, noop skips handler but not validation
	isTracing := req.TraceId != ""
	traceStart := time.Now()
	traceTid, tracePeer := "", ""
	_, _, _ = traceStart, traceTid, tracePeer
%s
	if isTracing {
		round := p.traceRound()
		p.publishTrace(ctx, &trace_pb.TraceEvent{
			TraceId: req.TraceId,
			Round:   round,
			%s
		})
		if req.Noop {
			%s
		}
	}
`, traceInputValidation, traceRpcBlock, noopEarlyReturn)
	} else if !skipAuth {
		if authAnyUser {
			unaryAuth = fmt.Sprintf(`
	%s
	authTok, err := %s
	if err != nil {
		return nil, err
	}
`, authAnyUserComment, authAnyUserCall("ctx"))
		} else {
			unaryAuth = fmt.Sprintf(`
	// Authorize
	authTok, err := p.authorize(ctx, %s, req)
	if err != nil {
		return nil, err
	}
`, fullMethodConstant)
		}
	}

	callerExtract := callerExtractFor("ctx", "return nil,")
	// (spec.store_epoch): stamp or refuse before the handler sees the request,
	// and ahead of the pins below — Java's relative ordering on its own unary
	// seam (storeepoch_gen.go explains why this seam and not inputValidation).
	if !handlerEmpty {
		callerExtract += goStoreEpochStamp(san.storeEpochField(method.FullInputType, servicePackage), "req", "\t", "return nil,")
	}
	callerExtract += goPredicatePins(san, method, servicePackage, "\t", "return nil,", svc.IsC2S, goRecordPlaneS2S(svc))
	callerExtract += goRequestScopeBlocks(san, method, servicePackage, "req", "\t", "return nil,")
	callerExtract += goRequiresDeviceGate(method, svc, servicePackage)

	// Tenant-pinned read (#130): resolve and gate before the handler; the
	// filter itself runs after it (unarySan below).
	tenantPin, isTenantPinned := san.tenantPin(servicePackage, svc.Name, method.Name)
	if isTenantPinned {
		callerExtract += goTenantPinPre(tenantPin, "return nil,")
	}

	// (spec.owner_default): refuse the access the row's owner does not hold.
	// The generation-time refusal for every shape that cannot host this check
	// has already fired in generateServiceWrapper, so the error is dead here.
	if g, err := goOwnerDefaultGuard(method, san, servicePackage, "caller", goOwnerDefaultGrpcDeny); err == nil {
		callerExtract += g
	}

	// (spec.store_principal)/(spec.store_namespace)/(spec.record).private: rows
	// the caller does not own, or that belong to another tenant, never leave the
	// process. The resolves bind next to the caller they read; the filter itself
	// runs AHEAD of the entitlement sanitize below, for the same reason Java
	// orders them that way — an unowned row must not reach the sanitizer at all.
	unaryEgressPre, unaryEgress := "", ""
	if !emptyOutput {
		unaryEgressPre, unaryEgress = goUnaryEgressFilter(san, svc, method, servicePackage, "\t", "return nil,")
		callerExtract += unaryEgressPre
	}

	// Egress data entitlement for unary responses (e.g. RecordMap Sample<T>): a
	// sanitizable response type is sanitized whole; an injected envelope
	// (Sample<T>Response) has each record-bearing field sanitized instead
	// (repeated fields via a fresh slice — the handler's items may alias stored
	// records). Applied after the handler returns, before response validation.
	var unarySan string
	if !emptyOutput {
		if t, ok := san.sanitizableType(method.FullOutputType, servicePackage); ok {
			callerExtract += egressSanitizePreamble([]sanTarget{t})
			unarySan = "\tresp = " + t.sanitizeExpr("resp") + "\n"
		} else if fs := san.envelopeSanFields(method.FullOutputType, servicePackage); len(fs) > 0 {
			var targets []sanTarget
			for _, f := range fs {
				targets = append(targets, f.Target)
			}
			callerExtract += egressSanitizePreamble(targets)
			unarySan = egressSanitizeEnvelopeStmts(fs, "resp", "\t")
		}
	}
	// The record write surface (#163): the durability floor and Apply's per-op
	// guards run after the request is validated and before the handler; their
	// post halves run first on the response, ahead of any egress transform.
	inputValidation += goRecordEntryPre(method, "return nil,", rowTrace) +
		goRecordApplyPre(method, svc, servicePackage, parentDir, skipAuth, rowTrace)

	// A (spec.service_store) <T>StoreService's Put stores its request as the
	// row (#313): the trace is cleared off it just before the handler, after
	// every guard above has read the request as sent. The trace events after
	// the handler carry the trace the call arrived with, saved here.
	traceIDExpr := "req.TraceId"
	if svc.SynthesizedKind == parser.SynthesizedKindStore && method.Name == "Put" && inputHasTrace && !handlerEmpty {
		traceIDExpr = "__traceID"
		inputValidation += `
	// A stored row never keeps a trace (#313); the call's trace is kept for
	// its trace events.
	__traceID := req.TraceId
	req.TraceId = ""
`
	}
	unarySan = goRecordWritePost(method) + goRecordApplyPost(method) + unarySan

	// (spec.record).min_group_size runs first: the refusal is about the number
	// itself, so it must precede any transformation of the response.
	unarySan = goMinGroupSizeGuard(method, san.minGroupSizeField(method.FullOutputType, servicePackage), "resp", "\t") +
		unaryEgress + unarySan
	if isTenantPinned {
		unarySan = goTenantPinPost(tenantPin) + unarySan
	}

	// Handler call — sanitize the context and omit Empty/TraceRequest request
	handlerCall := fmt.Sprintf("p.handler.%s(sanitizeContext(ctx), caller, req)", method.Name)
	if handlerEmpty {
		handlerCall = fmt.Sprintf("p.handler.%s(sanitizeContext(ctx), caller)", method.Name)
	}
	if method.RecordEntry != nil && method.RecordEntry.MaskedUpdate {
		handlerCall = goRecordUpdateCall(method, servicePackage, inputHasTrace)
	}

	// Publish INTERNAL_RESPONSE after the handler returns (when tracing).
	var traceResponseCopy string
	if inputHasTrace && !emptyInput {
		traceResponseCopy = fmt.Sprintf(`
	if isTracing {
		round := p.traceRound()
		p.publishTrace(ctx, &trace_pb.TraceEvent{
			TraceId: %s,
			Round:   round,
			Tid:     traceTid,
			Peer:    tracePeer,
			DurationMs: time.Since(traceStart).Milliseconds(),
			%s
		})
	}
`, traceIDExpr, traceRpcResponseBlock)
	}

	var traceErrorCopy string
	if inputHasTrace && !emptyInput {
		traceErrorCopy = fmt.Sprintf(`
		if isTracing {
			round := p.traceRound()
			p.publishTrace(ctx, &trace_pb.TraceEvent{
				TraceId: %s,
				Round:   round,
				Error:   err.Error(),
				Tid:     traceTid,
				Peer:    tracePeer,
				Status:  int32(status.Code(err)),
				DurationMs: time.Since(traceStart).Milliseconds(),
				%s
			})
		}`, traceIDExpr, traceRpcResponseBlock)
	}

	var outputValidation string
	if validateOutput != "" && !emptyOutput {
		outputValidation = fmt.Sprintf(`
	// Validate response before returning it to gRPC.
	if validationErr := %s(resp); validationErr != nil {
		err := status.Error(codes.Internal, fmt.Sprintf("response validation failed: %%v", validationErr))%s
		return nil, err
	}
`, validateOutput, traceErrorCopy)
	}

	// When output is Empty, handler returns error only — wrapper constructs the Empty response
	if emptyOutput {
		if hasAccounting {
			return fmt.Sprintf(`// %s implements %s.%s with authorization and optional validation
func (p *{{.ServerName}}) %s(ctx context.Context, req *%s) (__resp *%s, __err error) {%s%s%s%s
	// Call the handler%s
	if err := %s; err != nil {%s
		return nil, err
	}%s
%s
	return &emptypb.Empty{}, nil
}`, method.Name, svc.Name, method.Name, method.Name, goInput, goOutput, accountingPrelude("ctx", true), unaryAuth, callerExtract, inputValidation, stageAccounting("StageHandler"), handlerCall, traceErrorCopy, stageAccounting("StageResponse"), traceResponseCopy)
		}

		return fmt.Sprintf(`// %s implements %s.%s with authorization and optional validation
func (p *{{.ServerName}}) %s(ctx context.Context, req *%s) (*%s, error) {%s%s%s
	// Call the handler
	if err := %s; err != nil {%s
		return nil, err
	}
%s
	return &emptypb.Empty{}, nil
}`, method.Name, svc.Name, method.Name, method.Name, goInput, goOutput, unaryAuth, callerExtract, inputValidation, handlerCall, traceErrorCopy, traceResponseCopy)
	}

	if hasAccounting {
		return fmt.Sprintf(`// %s implements %s.%s with authorization and optional validation
func (p *{{.ServerName}}) %s(ctx context.Context, req *%s) (__resp *%s, __err error) {%s%s%s%s
	// Call the handler%s
	resp, err := %s
	if err != nil {%s
		return nil, err
	}%s
%s%s%s
	return resp, nil
}`, method.Name, svc.Name, method.Name, method.Name, goInput, goOutput, accountingPrelude("ctx", true), unaryAuth, callerExtract, inputValidation, stageAccounting("StageHandler"), handlerCall, traceErrorCopy, stageAccounting("StageResponse"), unarySan, outputValidation, traceResponseCopy)
	}

	return fmt.Sprintf(`// %s implements %s.%s with authorization and optional validation
func (p *{{.ServerName}}) %s(ctx context.Context, req *%s) (*%s, error) {%s%s%s
	// Call the handler
	resp, err := %s
	if err != nil {%s
		return nil, err
	}
%s%s%s
	return resp, nil
}`, method.Name, svc.Name, method.Name, method.Name, goInput, goOutput, unaryAuth, callerExtract, inputValidation, handlerCall, traceErrorCopy, unarySan, outputValidation, traceResponseCopy)
}

// goAppendOnlyRecordOnMethod returns the append-only record type a row-mutating
// method carries, or "" when the method is not one. Same definition of
// "row-mutating" the parser and the Java wrapper use (parser.IsRowMutatingPattern),
// so the three ends cannot drift apart.
func goAppendOnlyRecordOnMethod(method *parser.MethodInfo, san *egressSanitizer, servicePackage string) string {
	if san == nil || !parser.IsRowMutatingPattern(method.Class) {
		return ""
	}
	for _, t := range []string{method.FullInputType, method.FullOutputType} {
		if t == "" {
			continue
		}
		pkg, name := splitEgressFQN(t, servicePackage)
		msg, ok := san.msgs[pkg+"\x00"+name]
		if !ok {
			continue
		}
		if ann, ok := msg.Annotations["record"]; !ok || !ann.BoolValue {
			continue
		}
		if msg.Annotations["record_mutability"].StringValue == "MUTABILITY_APPEND_ONLY" {
			return t
		}
	}
	return ""
}

// goPrivateEgressRows names the egress type carrying a caller-owned
// ((spec.record).private) row a method returns, or "" when it returns none.
// It feeds goPrivatePinUnenforceable, the one generation refusal the owner pin
// still owes (recordegress_gen.go).
// Unlike store_namespace/store_principal, private is a MESSAGE-level
// annotation — declared on the record type itself, not a field within it —
// so this checks each reachable type's own record_private annotation
// directly rather than scanning its fields, and also checks each repeated
// record-bearing field's ITEM type the same way (mirroring mcpRowFields'
// walk, but for a message-level rather than field-level marker).
func goPrivateEgressRows(method *parser.MethodInfo, san *egressSanitizer, servicePackage string) string {
	if san == nil {
		return ""
	}
	egressTypes := []string{method.FullOutputType}
	if method.Resolved != nil {
		egressTypes = append(egressTypes, method.Resolved.PageItemType, method.Resolved.WatchItemType, method.Resolved.WatchChangeType)
	}
	for _, t := range egressTypes {
		if t == "" {
			continue
		}
		pkg, name := splitEgressFQN(t, servicePackage)
		msg, ok := san.msgs[pkg+"\x00"+name]
		if !ok {
			continue
		}
		if msg.Annotations["record_private"].BoolValue {
			return t
		}
		for i := range msg.Fields {
			f := &msg.Fields[i]
			if !f.IsRepeated || !f.IsMessage || f.IsMap {
				continue
			}
			itemPkg := f.TypePackage
			if itemPkg == "" {
				itemPkg = pkg
			}
			item, ok := san.msgs[itemPkg+"\x00"+f.Type]
			if !ok {
				continue
			}
			if item.Annotations["record_private"].BoolValue {
				return itemPkg + "." + f.Type
			}
		}
	}
	return ""
}

// goRequiresDeviceGate renders the (spec.rpc).requires_device check for a unary
// method, or "" when the method declares none. It sits between caller
// extraction and the handler call — the same seam the auth token is extracted
// at — because it reads two more metadata keys the same way and needs the caller
// the auth check just verified.
//
// The approval id and the device assertion are metadata, so they are physically
// outside the request message and therefore outside the hashed bytes, which is
// kernel's own constraint. The hash comes from the shared chassis
// canonicalization, the same function the caller-side generated helper calls —
// not a second implementation that could drift from it.
func goRequiresDeviceGate(method *parser.MethodInfo, svc *parser.ServiceInfo, servicePackage string) string {
	if !method.HasDeviceGate() {
		return ""
	}
	body := fmt.Sprintf(`
	// (spec.rpc).requires_device: the device-only approval gate. Any failure
	// refuses the rpc — the handler below is never reached.
	approvalID, deviceAssertion, approvalErr := approval.FromIncomingContext(ctx)
	if approvalErr != nil {
		return nil, approvalErr
	}
	requestHash, approvalErr := approval.RequestHash(req)
	if approvalErr != nil {
		return nil, status.Error(codes.Internal, fmt.Sprintf("device-approval request hash: %%v", approvalErr))
	}
	if approvalErr := p.brokerApproval(ctx, %q, approvalID, requestHash, caller, deviceAssertion); approvalErr != nil {
		return nil, approvalErr
	}
`, qualifiedMethodAuthKey(servicePackage, svc.Name, method.Name))
	when := method.RequiresDeviceWhen
	if when == nil {
		return body
	}
	// (spec.rpc).requires_device_when: the SAME body, reached only when the
	// named field holds the named value. Every other request is served exactly
	// as it is without the annotation.
	return fmt.Sprintf(`
	// (spec.rpc).requires_device_when: the approval gate below runs only when
	// %s == %s.
	if req.%s == %s {%s	}
`, when.Field, when.Equals, toGoFieldName(when.Field), goRequiresDeviceWhenValue(when),
		strings.ReplaceAll(body, "\n\t", "\n\t\t"))
}

// goRequiresDeviceWhenValue is the Go literal the gated field is compared
// against. An enum is compared by NUMBER: the value's name was resolved through
// the enum descriptor at parse time, and an untyped integer constant converts to
// the generated enum type, so this needs no generated constant's spelling.
func goRequiresDeviceWhenValue(when *parser.RequiresDeviceWhenDescriptor) string {
	if when.IsEnum {
		return fmt.Sprintf("%d", when.EnumNumber)
	}
	return fmt.Sprintf("%q", when.Equals)
}

// goRequiresDeviceMapField names the map field reachable from a
// requires_device RPC's request message, as "Message.field", or "" when the
// request contains none. The walk recurses because the canonicalization
// recurses: a map nested three messages down is the same cross-language
// iteration-order nondeterminism as one at the top level.
func goRequiresDeviceMapField(fullType string, san *egressSanitizer, servicePackage string) string {
	if san == nil || fullType == "" {
		return ""
	}
	seen := make(map[string]bool)
	var walk func(t string) string
	walk = func(t string) string {
		pkg, name := splitEgressFQN(t, servicePackage)
		key := pkg + "\x00" + name
		if seen[key] {
			return ""
		}
		seen[key] = true
		msg, ok := san.msgs[key]
		if !ok {
			return ""
		}
		for i := range msg.Fields {
			if msg.Fields[i].IsMap {
				return name + "." + msg.Fields[i].Name
			}
		}
		for i := range msg.Fields {
			f := &msg.Fields[i]
			if !f.IsMessage {
				continue
			}
			sub := f.TypePackage
			if sub == "" {
				sub = pkg
			}
			if hit := walk(sub + "." + f.Type); hit != "" {
				return hit
			}
		}
		return ""
	}
	return walk(fullType)
}

// qualifiedMethodAuthKey builds the SERVICE-QUALIFIED method identifier that
// keys the Authorizer's per-method policy maps: "pkg.Service/Method", the last
// two segments of the full gRPC method path the wrapper passes to Authorize.
// It must stay in lockstep with qualifiedMethodKey in the grpcserver chassis
// (pkg/templates/go/chassis/grpcserver/authorizer.go.tmpl).
func qualifiedMethodAuthKey(protoPackage, serviceName, methodName string) string {
	if protoPackage == "" {
		return serviceName + "/" + methodName
	}
	return protoPackage + "." + serviceName + "/" + methodName
}

// goStreamMessageRoute renders the per-message routing backstop of a routed
// client stream. The MCP session carrier's frames are stamped first: their
// tenant is the platform's, set from the session's token at ingress
// (<svc>McpStampFrameTenant, which refuses a frame naming another tenant),
// so the backstop then checks the token's tenant against this instance's.
func goStreamMessageRoute(svc *parser.ServiceInfo, method *parser.MethodInfo, goInput, fullMethodConstant string) string {
	if goIsMcpCarrier(svc, method) {
		return fmt.Sprintf("func(req *%s) error { if err := %sStampFrameTenant(caller, req); err != nil { return err }; return p.checkRoute(%s, req) }",
			goInput, goMcpPrefix(svc.Name), fullMethodConstant)
	}
	return fmt.Sprintf("func(req *%s) error { return p.checkRoute(%s, req) }", goInput, fullMethodConstant)
}
