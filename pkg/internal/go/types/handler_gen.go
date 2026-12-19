// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"bytes"
	"fmt"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/header"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"text/template"

	"go.uber.org/zap"

	"github.com/tacplus-dev/tacplus/pkg/buildinfo"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/boundaries"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/eventbus"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/extraction"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/service"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/strutil"
	stateproto "github.com/tacplus-dev/tacplus/pkg/internal/proto"
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
)

// filterExplicitGrpcServices returns only services whose ServiceName matches
// an entry in config.GrpcServers. This excludes state services that happen
// to live in the same proto file.
func filterExplicitGrpcServices(config *tactype.Config, servicesInfo []ServiceInfo) []ServiceInfo {
	nameSet := make(map[string]bool)
	for _, fe := range config.GrpcServers {
		nameSet[fe.ServiceName] = true
	}
	var result []ServiceInfo
	for _, svc := range servicesInfo {
		if nameSet[svc.ServiceName] {
			result = append(result, svc)
		}
	}
	return result
}

// generateHandlerInterfaces generates handler.go in the sm/ package.
// svcs is the list of gRPC services; may be empty for services with only states.
func generateHandlerInterfaces(config *tactype.Config, svcs []ServiceInfo, allFiles []model.ProtoFile) error {
	tmplContent, err := loadTemplate("handler.go.tmpl")
	if err != nil {
		return fmt.Errorf("failed to load handler template: %w", err)
	}

	tmpl, err := template.New("handler").Funcs(header.Funcs()).Parse(tmplContent)
	if err != nil {
		return fmt.Errorf("failed to parse handler template: %w", err)
	}

	data, err := buildServiceManagerData(config, svcs, allFiles)
	if err != nil {
		return fmt.Errorf("failed to build handler template data: %w", err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute handler template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format handler.go: %w", err)
	}

	outputDir := filepath.Join(config.OutputDir, config.GetSmPrefix())
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("failed to create handler output dir: %w", err)
	}
	outputPath := filepath.Join(outputDir, "handler.go")
	if err := os.WriteFile(outputPath, formatted, 0644); err != nil {
		return fmt.Errorf("failed to write handler.go: %w", err)
	}

	zap.L().Info("Generated handler interface", zap.String("path", outputPath))
	if len(data.ConfigPushSlices) > 0 {
		if err := generateConfigPushFile(outputDir, data, "configpush"); err != nil {
			return err
		}
	}
	if len(data.ConfigPushOwners) > 0 {
		return generateConfigPushFile(outputDir, data, "configpush_publisher")
	}
	return nil
}

// generateConfigPushFile writes sm/<name>.go from <name>.go.tmpl
// (tacplus#927): configpush, the receiver of the pushed tenant slices this
// service owns and their typed accessors, or configpush_publisher, a tenant's
// record store's publisher of its slices.
func generateConfigPushFile(outputDir string, data serviceManagerTemplateData, name string) error {
	tmplContent, err := loadTemplate(name + ".go.tmpl")
	if err != nil {
		return fmt.Errorf("failed to load configpush template: %w", err)
	}
	tmpl, err := template.New("configpush").Funcs(header.Funcs()).Parse(tmplContent)
	if err != nil {
		return fmt.Errorf("failed to parse configpush template: %w", err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute configpush template: %w", err)
	}
	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format %s.go: %w", name, err)
	}
	outputPath := filepath.Join(outputDir, name+".go")
	if err := os.WriteFile(outputPath, formatted, 0644); err != nil {
		return fmt.Errorf("failed to write %s.go: %w", name, err)
	}
	return nil
}

// GrpcServiceEntry holds per-service data for handler.go.tmpl and service_manager.go.tmpl.
type GrpcServiceEntry struct {
	// Handler interface methods
	GetterName       string // "GetIdentityGrpcImpl"
	HandleConfigName string // "HandleIdentityConfig"
	// gRPC server type
	ServerType  string // "IdentityServiceServer"
	HandlerType string // "IdentityServiceHandler" — clean handler interface
	// Type import (for gRPC server interface types)
	TypeAlias      string // "identity_pb"
	TypeImportPath string // ".../types/services/identity"
	// Config type import — same as TypeAlias when the gRPC service lives in the
	// physical service's own proto package. Differs for virtual services: e.g.,
	// OpaEval lives in "opa_eval" but config is in "opa".
	ConfigTypeAlias      string // "opa_pb" (or same as TypeAlias)
	ConfigTypeImportPath string // ".../types/services/opa" (or same as TypeImportPath)
	// Frontend server wrapper import
	WrapperAlias      string // "identity_fe"
	WrapperImportPath string // ".../sm/internal/grpc_servers/services/identity"
	ConstructorName   string // "NewIdentityService"
	// Local variable names in Run()
	WrapperVarName  string // "wrapperIdentity"
	ConfigHolderVar string // "identityConfigHolder"
	TypedConfigVar  string // "identityCfg"
	// State accessor for config state
	ConfigStateGroupAccessor string // "Services"
	ConfigStateAccessor      string // "IdentityConfigState"
	HasConfigState           bool
	// AuthDisabled skips SetAuthorizeFunc on this service's server wrapper.
	AuthDisabled bool
	// IsC2D marks a service_c2d service: hosted on the c2d unix-socket server,
	// never on the TLS gRPC listener, and with no token auth wired (the socket
	// permissions are the boundary).
	IsC2D bool
	// IsGeneratedRecordC2S marks the synthesized <Svc>Records surface, whose
	// handler is GENERATED (s2sm/record_c2s.go) rather than written: the
	// Handler interface carries no getter for it and the ServiceManager binds
	// GeneratedImplStruct itself.
	IsGeneratedRecordC2S bool
	GeneratedImplStruct  string // "EgressvaultRecordsGeneratedHandler"
	// AuthAnyUser wires the fixed-namespace authenticate-at-or-below path.
	AuthAnyUser bool
	// HasMethodAuth is true when the wrapper has a RegisterMethodAuth function.
	HasMethodAuth      bool
	MethodAuthFuncName string
	// HasRequiresDevice is true when this service's wrapper carries the
	// (spec.rpc).requires_device gate, so the device-approval check must be
	// wired into it.
	HasRequiresDevice bool
	// HasTenantRoute is true when this service's wrapper carries the tenant
	// routing backstop ((spec.rpc).route_field), which the ServiceManager
	// wires to the authorizer's CheckRoute.
	HasTenantRoute bool
	// IsFirstConfigUse is true for the first service using this config package.
	// When false, config fetch uses = instead of := to avoid redeclaration.
	IsFirstConfigUse bool
}

// WrapperImport is a deduplicated import entry for gRPC server wrappers.
type WrapperImport struct {
	Alias      string // "identity_fe"
	ImportPath string // ".../sm/internal/grpc_servers/services/identity"
}

func disambiguateWrapperImportAliases(svcs []GrpcServiceEntry) {
	pathsByAlias := make(map[string]map[string]bool)
	for _, svc := range svcs {
		if pathsByAlias[svc.WrapperAlias] == nil {
			pathsByAlias[svc.WrapperAlias] = make(map[string]bool)
		}
		pathsByAlias[svc.WrapperAlias][svc.WrapperImportPath] = true
	}
	for i := range svcs {
		if len(pathsByAlias[svcs[i].WrapperAlias]) <= 1 {
			continue
		}
		svcs[i].WrapperAlias = goImportAliasFromPath(svcs[i].WrapperImportPath, "fe")
	}
}

func goImportAliasFromPath(importPath string, suffix string) string {
	parts := strings.Split(filepath.ToSlash(importPath), "/")
	if len(parts) >= 2 {
		return sanitizeGoImportAlias(parts[len(parts)-2] + "_" + parts[len(parts)-1] + "_" + suffix)
	}
	return sanitizeGoImportAlias(importPath + "_" + suffix)
}

func sanitizeGoImportAlias(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	alias := b.String()
	if alias == "" {
		return "_"
	}
	if alias[0] >= '0' && alias[0] <= '9' {
		return "_" + alias
	}
	return alias
}

// SubscriptionTemplateEntry holds the data for a single subscription in the template.
// markSubscriptionTypeImports flags every subscription whose types package
// the service manager already imports — as one of the service's own type
// imports, or through an earlier subscription — so the template imports each
// package once. A service subscribing to a topic in its own package (the coop
// reading its own PigeonMessage thread) otherwise redeclared its alias.
func markSubscriptionTypeImports(subs []SubscriptionTemplateEntry, typeImports []WrapperImport) {
	seen := make(map[string]bool, len(typeImports))
	for _, ti := range typeImports {
		seen[ti.ImportPath] = true
	}
	for i := range subs {
		if seen[subs[i].TypePkgImport] {
			subs[i].TypePkgImported = true
			continue
		}
		seen[subs[i].TypePkgImport] = true
	}
}

type SubscriptionTemplateEntry struct {
	FieldPascal           string // e.g. "EventStream"
	HandlerMethodName     string // e.g. "OnEventStream" or "OnEventStreamAegis" (disambiguated)
	SourcePackage         string // e.g. "aegis"
	SourceField           string // e.g. "event_stream"
	TypeName              string // e.g. "TopologyEvent"
	HandlerFuncFieldName  string // e.g. "onEventStreamFunc"
	HandlerFuncSetterName string // e.g. "SetOnEventStreamFunc"
	SubPkgAlias           string // e.g. "event_stream_sub"
	SubPkgImport          string // e.g. "module/tacplus/subscribe/aegis/event_stream"
	TypePkgAlias          string // e.g. "aegis_pb"
	TypePkgImport         string // e.g. "module/tacplus/types/services/aegis"
	// TypePkgImported is true when the types package is already imported by
	// the service manager under the same alias (a subscription to a topic in
	// the service's own package, or two subscriptions into one package), so
	// the template must not import it a second time.
	TypePkgImported bool
	EventBusImport  string // e.g. "module/tacplus/types/sys/eventbus"
	// HasProjections is true when ANY message extracts from the source event
	// (every projection is a timeseries table). It gates the Handle<Type> dispatch call: that
	// function is only generated for a source that HAS a projection
	// (generateEventHandlers), so calling it unconditionally did not compile in
	// a build whose subscription is over a record with none. The record store's
	// auto-subscription to every record's raw topic is exactly that case, which
	// is why this surfaced only once a Go service hosted the record plane.
	HasProjections bool
	// Inserts are the insert callbacks Handle<Type> takes, in its parameter
	// order: one per timeseries projection of the source.
	Inserts       []TimeseriesInsertEntry
	TargetService string // e.g. "eventbus" — service_id to resolve via ServiceHealthState
	// RoutingOnly / EnvelopeTypeName mirror tactype.SubscriptionEntry: this
	// service is named in the source type's s2s_subscribe.routing_only_services,
	// so the chassis hands the callback the narrow envelope. The trace-publish
	// and projection legs are skipped with it — neither has anything to read out
	// of an envelope that carries no trace id and no body.
	RoutingOnly      bool
	EnvelopeTypeName string // e.g. "TopologyEventRoutingEnvelope"
	// ClearStoredTrace is true for a store-derived subscription (the store's
	// write path) over a source carrying the injected trace_id: the dispatch
	// clears event.TraceId after publishing the trace event and before the
	// handler, so a stored value never keeps a trace (#313). A declared
	// subscription keeps the trace for its handler to propagate.
	ClearStoredTrace bool
}

// TimeseriesInsertEntry is one typed timeseries insert callback the service
// manager holds and hands to Handle<Source>: one per projection, shared by
// every subscription to its source.
type TimeseriesInsertEntry struct {
	TypeName     string // projection message, e.g. "SensorTimeseries"
	TypePkgAlias string // its package alias (the source's), e.g. "sensor_pb"
	FieldName    string // e.g. "insertSensorTimeseriesFunc"
	SetterName   string // e.g. "SetSensorTimeseriesInsertFunc"
}

// DiskStoreRuntimeEntry holds per-store data for ServiceManager-owned redo logs.
type DiskStoreRuntimeEntry struct {
	StoreName     string // snake_case message name; file basename
	TypeName      string // PascalCase message name; generated helper suffix
	LogField      string // field on DiskStoreLogs, e.g. credPairLog
	HandlerGetter string // top-level Handler getter for the synthetic store service
}

// serviceManagerTemplateData holds the data passed to service_manager.go.tmpl and handler.go.tmpl.
type serviceManagerTemplateData struct {
	ServiceLabel             string
	ModuleBasePath           string
	SmPrefix                 string
	ServiceManagerImportPath string
	HasServiceHealthState    bool   // true when the service has RW access to ServiceHealthState
	HealthStateProtoDir      string // proto dir containing ServiceHealthState (e.g. "services/identity")
	HealthStateGroupAccessor string // root state-client group accessor containing ServiceHealth
	HasGrpc                  bool   // true when gRPC services are configured
	HasGrpcServers           bool   // true when gRPC server wrappers are configured
	HasTlsGrpc               bool   // true when non-c2d gRPC services exist (need the TLS server)
	HasC2DGrpc               bool   // true when service_c2d services are hosted on the c2d socket server
	C2DSocketPath            string // service_c2d socket_path the daemon binds (required, no default)
	HostsC2DStandalone       bool   // emit ServeC2DStandalone: c2d is the whole surface and nothing needs the cluster (service.HostsC2DStandalone)
	IsService                bool   // a service target (servicetarget.IsService), not a c2d daemon: the ServiceManager installs the fleet's public roots (tacplus#1300)
	HasStates                bool   // true when states are configured
	HasSysState              bool   // true when any state is from the sys/ proto dir
	HasGrpcS2SClients        bool   // true when gRPC clients are configured
	HasSubscriptions         bool   // true when event-bus subscriptions are declared
	HasPublishers            bool   // true when event-bus publishers are declared and resolvable
	// AccountingPublisher is the generator-resolved publisher for the durable
	// accounting record topic. HasAccountingPublisher is false when the proto
	// set declares no accounting record (client repos), in which case no
	// emitter is wired at all.
	HasAccountingPublisher bool
	AccountingPublisher    PublisherTemplateEntry
	HasAutoTls             bool                    // true when any state has auto_tls enabled
	AutoTlsKeyType         string                  // key algorithm: "ed25519" or "ecdsa"
	HasSmb                 bool                    // true when this service is a spec.smb Service Mesh Blackbox service (SPIFFE plan D7)
	HasMemberPort          bool                    // true when this service declares (spec.member_port) with auto_tls: the ServiceManager owns its member port (tacplus#212, #322; kernel's own, #1222)
	SmbAuthorityServiceID  string                  // service_id of the declared (spec.smb_authority) service
	TimeseriesInserts      []TimeseriesInsertEntry // every subscription's insert callbacks, once each
	HasTypedHealth         bool                    // true when the service's package declares a service_health message
	TypedHealthType        string                  // e.g. "TimeseriesStoreHealth"
	TypedHealthPkgAlias    string                  // e.g. "graphstore_pb"
	TypedHealthPkgImport   string                  // e.g. "module/types/services/graphstore"
	TacplusVersion         string                  // e.g. "v1.2.71"
	TacplusGitSha          string                  // git SHA of tacplus binary source
	ProtoSourceVersion     string                  // git tag of proto source dir, e.g. "v1.2.80-main.80"
	ProtoSourceGitSha      string                  // git SHA of proto source dir
	HasTracePublisher      bool                    // true when actor declares trace.TraceEvent event_publish
	TracePublisherTopicRef string                  // canonical topic_ref for trace publisher
	TracePublisherTarget   string                  // broker service_id for trace publisher
	TracePublishStreamName string                  // canonical EventBus publish stream name
	TracePublishGrpcPath   string                  // canonical gRPC path for trace publish stream
	S2STargetServices      []string                // unique service IDs for S2S client ServiceConnections (platform targets)
	S2STenantTargets       []string                // unique service IDs of tenant-routed S2S targets: one pool per tenant (TenantConnection)
	S2STargetsRequired     bool                    // s2s targets listed explicitly (grpc_s2s_clients) gate readiness; s2s_client_all targets do not
	RecordReaders          []goRecordReaderEntry   // model-driven (spec.record_read) typed readers over stored record rows
	HasRecordReaders       bool
	RecordC2S              *goRecordC2SFile // generated handler for the client-facing record read plane, nil when none
	GrpcServices           []GrpcServiceEntry
	WrapperImports         []WrapperImport // deduplicated wrapper imports
	TypeImports            []WrapperImport // deduplicated type imports (for config)
	Subscriptions          []SubscriptionTemplateEntry
	PublisherTypeImports   []WrapperImport
	Publishers             []PublisherTemplateEntry
	DiskStores             []DiskStoreRuntimeEntry
	HasDiskStores          bool
	// HasApprovalBroker is true when some hosted service carries the
	// (spec.rpc).requires_device gate, so the ServiceManager builds the check
	// and wires it into those wrappers.
	HasApprovalBroker bool
	ApprovalBroker    ApprovalBrokerTemplateEntry
	// ConfigPushSlices are the pushed tenant slices this service owns
	// (tacplus#927): the ServiceManager serves configpush.ConfigPush, holds
	// them, and its Handler is their TenantRegistry.
	ConfigPushSlices []goConfigPushSlice
	// ConfigPushOwners are the owners a tenant's record store pushes slices
	// to (tacplus#927): the ServiceManager holds a configpush.Publisher of
	// them.
	ConfigPushOwners []stateproto.ConfigPushOwner
	// ConfigPushFeed is the record plane a (spec.record_store).config_push
	// store feeds its publisher from (tacplus#927), nil for any other build.
	ConfigPushFeed *goConfigPushFeed
	// HasTenantDeletion is a product custodian's (#475): its Handler has
	// OnTenantDeleted, and the ServiceManager runs it for each tid of the
	// fleet's TenantDeletions root (sys/tenantdeletion.proto), read-only.
	HasTenantDeletion           bool
	TenantDeletionProtoDir      string // generated types dir of sys/tenantdeletion.proto
	TenantDeletionGroupAccessor string // root state-client group accessor containing TenantDeletions
}

// goConfigPushFeed names the Watch<T>Changes of configpush.TenantSliceRecord
// on the record plane's S2S service the store hosts, and its packages.
type goConfigPushFeed struct {
	Method            string // "WatchTenantSliceRecordChanges"
	HandlerType       string // "TenantRecordMapHandler"
	GetterName        string // "GetTenantRecordMapGrpcImpl"
	WrapperAlias      string
	WrapperImportPath string
	TypeAlias         string
	TypeImportPath    string
}

// goConfigPushFeedFor finds the plane's S2S service among the services the
// build hosts; a config_push store whose plane it does not host has nothing
// to watch, which is a generator error.
func goConfigPushFeedFor(plane *stateproto.ConfigPushFeedPlane, svcs []ServiceInfo, entries []GrpcServiceEntry) (*goConfigPushFeed, error) {
	if plane == nil {
		return nil, nil
	}
	for i, svc := range svcs {
		if svc.ServiceName != plane.S2SService ||
			(svc.PackageName != plane.Package && svc.PackageName != strings.SplitN(plane.Package, ".", 2)[0]) {
			continue
		}
		e := entries[i]
		return &goConfigPushFeed{
			Method:            "Watch" + stateproto.TenantSliceRecordName + "Changes",
			HandlerType:       e.HandlerType,
			GetterName:        e.GetterName,
			WrapperAlias:      e.WrapperAlias,
			WrapperImportPath: e.WrapperImportPath,
			TypeAlias:         e.TypeAlias,
			TypeImportPath:    e.TypeImportPath,
		}, nil
	}
	return nil, fmt.Errorf("config push feed: the build hosts no %s.%s, the record plane configpush.TenantSliceRecord is watched on", plane.Package, plane.S2SService)
}

// ApprovalBrokerTemplateEntry names the approval-broker RPC the generated
// (spec.rpc).requires_device check calls, and the generated S2S client seam it
// goes out over. Everything here is derived from the (spec.approval_broker)
// declaration — no service, method or package is hardcoded.
type ApprovalBrokerTemplateEntry struct {
	Package        string // "kernelpolicy"
	ServiceName    string // "Policy"
	MethodName     string // "BrokerPendingApproval"
	GroupAccessor  string // client group accessor on GrpcClients, e.g. "Services"
	ClientAccessor string // typed client accessor, e.g. "PolicyClient"
	TypePkgAlias   string // import alias for the broker's types package
	TypePkgImport  string // import path for the broker's types package
}

// accountingPublisherOrZero returns the zero PublisherTemplateEntry for a nil
// pointer so the template data can carry a plain value (guarded by
// HasAccountingPublisher) instead of a pointer.
func accountingPublisherOrZero(p *PublisherTemplateEntry) PublisherTemplateEntry {
	if p == nil {
		return PublisherTemplateEntry{}
	}
	return *p
}

// buildServiceManagerData constructs the template data for service_manager.go and handler.go generation.
// svcs is the list of gRPC services; may be empty for services with only states.
// allFiles is used to compute projection flags for subscriptions (may be nil if no subscriptions).
func buildServiceManagerData(config *tactype.Config, svcs []ServiceInfo, allFiles []model.ProtoFile) (serviceManagerTemplateData, error) {
	var grpcSvcs []GrpcServiceEntry
	seenConfigDirs := make(map[string]bool)
	configStates, err := stateproto.ConfigStateAccessors(config, config.FlatProtoDir)
	if err != nil {
		return serviceManagerTemplateData{}, err
	}

	// Pre-count prefix occurrences. When two services share the same ServiceName
	// (e.g. two OpaEval services from different vservice packages), their getter
	// names must be disambiguated by prepending the import directory (package name).
	prefixCounts := make(map[string]int)
	for _, svc := range svcs {
		prefixCounts[strings.TrimSuffix(svc.ServiceName, "Service")]++
	}

	for _, svc := range svcs {
		importDir := svc.ImportDirName()
		// Use ServiceName minus "Service" suffix as PascalCase prefix for method names.
		// prefix: service-name-based PascalCase for public method names (e.g. "McpAssist", "PolicySim")
		prefix := strings.TrimSuffix(svc.ServiceName, "Service")

		// When multiple services share the same ServiceName (e.g. two OpaEval services
		// from different vservice proto packages), prepend the capitalised import
		// directory so each getter is unique (e.g. "BackendtokenOpaEval", "UserentitlementsOpaEval").
		if prefixCounts[prefix] > 1 {
			capImport := strings.ToUpper(importDir[:1]) + importDir[1:]
			prefix = capImport + prefix
		}

		// Config types live in the physical service's package, not the gRPC service's.
		// For virtual services (e.g., OpaEval in package "opa_eval"), the config is in
		// the physical service's package (e.g., "opa").
		configDir := importDir
		configParentDir := svc.ParentDir
		if config.SelfPackage != "" && importDir != config.SelfPackage {
			configDir = config.SelfPackage
			// Config types always live under services/, not the virtual service's parent dir
			configParentDir = "services"
		}
		capConfigDir := strings.ToUpper(configDir[:1]) + configDir[1:]
		configStateGroupAccessor := strings.ToUpper(configParentDir[:1]) + configParentDir[1:]
		configStateAccessor := capConfigDir + "ConfigState"
		hasConfigState := false
		if stateInfo, ok := configStates[configDir]; ok {
			configStateAccessor = stateInfo.StateName
			stateDir := filepath.ToSlash(filepath.Dir(stateInfo.ProtoFile))
			if stateDir != "" && stateDir != "." {
				group := strings.Split(stateDir, "/")[0]
				configStateGroupAccessor = strings.ToUpper(group[:1]) + group[1:]
			}
			hasConfigState = true
		}
		isFirst := !seenConfigDirs[configDir]
		seenConfigDirs[configDir] = true
		grpcSvcs = append(grpcSvcs, GrpcServiceEntry{
			GetterName:               prefix + "GrpcImpl",
			HandleConfigName:         prefix + "Config",
			ServerType:               svc.ServiceName + "Server",
			HandlerType:              svc.ServiceName + "Handler",
			TypeAlias:                importDir + "_pb",
			TypeImportPath:           config.TypesImportPath(svc.ParentDir, importDir),
			ConfigTypeAlias:          configDir + "_pb",
			ConfigTypeImportPath:     config.TypesImportPath(configParentDir, configDir),
			WrapperAlias:             importDir + "_fe",
			WrapperImportPath:        config.ModuleBasePath + "/" + config.GetSmPrefix() + "/grpc/servers/" + svc.ParentDir + "/" + importDir,
			ConstructorName:          "New" + svc.ServiceName,
			WrapperVarName:           "wrapper" + prefix,
			ConfigHolderVar:          configDir + "ConfigHolder",
			TypedConfigVar:           configDir + "Cfg",
			ConfigStateGroupAccessor: configStateGroupAccessor,
			ConfigStateAccessor:      configStateAccessor,
			HasConfigState:           hasConfigState,
			AuthDisabled:             svc.AuthDisabled, // computed from service+method level
			IsC2D:                    svc.IsC2D,
			AuthAnyUser:              svc.AuthAnyUser, // computed: true if ANY method has auth_any_user
			HasMethodAuth:            svc.HasMethodAuth,
			MethodAuthFuncName:       "Register" + svc.ServiceName + "MethodAuth",
			HasRequiresDevice:        svc.HasRequiresDevice,
			HasTenantRoute:           svc.HasTenantRoute,
			IsFirstConfigUse:         isFirst,
			IsGeneratedRecordC2S:     svc.SynthesizedKind == parser.SynthesizedKindRecordC2S,
			GeneratedImplStruct:      svc.ServiceName + "GeneratedHandler",
		})
	}
	disambiguateWrapperImportAliases(grpcSvcs)

	hasTlsGrpc := false
	var c2dSockets []service.C2DSocket
	for _, svc := range svcs {
		if svc.IsC2D {
			c2dSockets = append(c2dSockets, service.C2DSocket{ServiceName: svc.ServiceName, SocketPath: svc.C2DSocketPath})
		} else {
			hasTlsGrpc = true
		}
	}
	c2dSocketPath, err := service.HostedC2DSocketPath(c2dSockets)
	if err != nil {
		return serviceManagerTemplateData{}, err
	}

	diskStores, err := collectDiskStoreRuntimeEntries(config, grpcSvcs)
	if err != nil {
		return serviceManagerTemplateData{}, err
	}

	var configPushSlices []goConfigPushSlice
	if hasTlsGrpc {
		// The receiver is served beside the service's TLS gRPC services: a
		// service that hosts none serves no pushed slice.
		configPushSlices, err = goConfigPushSlices(config)
		if err != nil {
			return serviceManagerTemplateData{}, err
		}
	}
	configPushOwners, err := stateproto.RecordStorePushOwners(config.InputDir, config.FlatProtoDir, config.SelfPackage, config.ServiceLabel())
	if err != nil {
		return serviceManagerTemplateData{}, err
	}
	var configPushFeed *goConfigPushFeed
	if len(configPushOwners) > 0 && hasTlsGrpc {
		plane, err := stateproto.RecordStoreConfigPushFeed(config.FlatProtoDir, config.SelfPackage, config.ServiceLabel())
		if err != nil {
			return serviceManagerTemplateData{}, err
		}
		if configPushFeed, err = goConfigPushFeedFor(plane, svcs, grpcSvcs); err != nil {
			return serviceManagerTemplateData{}, err
		}
	}

	hasServiceHealthState := false
	healthStateProtoDir := ""
	healthStateGroupAccessor := ""
	hasSysState := false
	hasTenantDeletion := false
	tenantDeletionProtoDir := ""
	tenantDeletionGroupAccessor := ""
	for _, b := range config.States {
		if b.IsHealthState && b.AccessMode != tactype.AccessRO {
			hasServiceHealthState = true
			stateInfo, err := stateproto.DiscoverStateRoot(config.FlatProtoDir, b.MessageName)
			if err != nil {
				return serviceManagerTemplateData{}, err
			}
			healthStateProtoDir = generatedTypesRelDir(stateInfo.ProtoFile, stateInfo.Package)
			healthStateGroupAccessor = goAccessorName(filepath.Dir(stateInfo.ProtoFile))
		}
		if b.IsTenantDeletionState {
			stateInfo, err := stateproto.DiscoverStateRoot(config.FlatProtoDir, b.MessageName)
			if err != nil {
				return serviceManagerTemplateData{}, err
			}
			hasTenantDeletion = true
			tenantDeletionProtoDir = generatedTypesRelDir(stateInfo.ProtoFile, stateInfo.Package)
			tenantDeletionGroupAccessor = goAccessorName(filepath.Dir(stateInfo.ProtoFile))
		}
		// The tacplus-injected health and tenant deletion states live in sys/;
		// they do not make a service a sys-state consumer (runtime config etc.).
		if strings.HasPrefix(b.ProtoFile, "sys/") && !b.IsHealthState && !b.IsTenantDeletionState {
			hasSysState = true
		}
	}
	// Store-service state access includes sys.
	if config.AllStates {
		hasSysState = true
	}

	// Deduplicate imports — multiple services in the same proto package
	// share a single wrapper/types package (e.g., a service has TokenExchanger + X509CertExchanger).
	seen := make(map[string]bool)
	var wrapperImports []WrapperImport
	var typeImports []WrapperImport
	for _, svc := range grpcSvcs {
		if !seen[svc.WrapperAlias] {
			seen[svc.WrapperAlias] = true
			wrapperImports = append(wrapperImports, WrapperImport{
				Alias:      svc.WrapperAlias,
				ImportPath: svc.WrapperImportPath,
			})
		}
		if !svc.HasConfigState {
			continue
		}
		if svc.ConfigTypeAlias != svc.TypeAlias {
			// Virtual service: TypeAlias is only used in comments, not code.
			// Import only the config package (the physical service's types).
			if !seen[svc.ConfigTypeAlias] {
				seen[svc.ConfigTypeAlias] = true
				typeImports = append(typeImports, WrapperImport{
					Alias:      svc.ConfigTypeAlias,
					ImportPath: svc.ConfigTypeImportPath,
				})
			}
		} else if !seen[svc.TypeAlias] {
			seen[svc.TypeAlias] = true
			typeImports = append(typeImports, WrapperImport{
				Alias:      svc.TypeAlias,
				ImportPath: svc.TypeImportPath,
			})
		}
	}

	// Build subscription template entries.
	// Handler method names are ALWAYS qualified with the topic stem.
	//
	// This used to append the stem only when more than one subscription shared a
	// field name, which made a method's name depend on its SIBLINGS: retiring
	// three unrelated streams renamed the surviving one from
	// on_event_stream_agentsensor_agent_event_bus_event_stream to on_event_stream
	// and broke timedb's hand-written build.rs with "method ... is not a member of
	// trait `Handler`". A name that changes when an unrelated stream is added or
	// removed is a hazard for every hand-written impl of the trait, so the shorter
	// unique-case name is not worth it.

	// Build a package→protoDir map for resolving type locations,
	// and detect typed health messages in the service's own package.
	pkgToDirMap := make(map[string]string)
	hasSmb := false
	hasMemberPort := false
	smbAuthorityServiceID := ""
	hasTypedHealth := false
	typedHealthType := ""
	typedHealthPkgAlias := ""
	typedHealthPkgImport := ""
	// Tenant routing (#170): which proto packages serve tenant-routed rpcs and
	// which serve platform rpcs, so each s2s target gets the right pool.
	routedPkgs := make(map[string]bool)
	platformPkgs := make(map[string]bool)
	fileToPkg := make(map[string]string)
	if config.FlatProtoDir != "" {
		// A swallowed parse error here silently left hasSmb=false (and dropped
		// typed-health detection), making the whole SMB cert-stream seam vanish
		// without a diagnostic (OF-18). Fail loudly instead.
		dp, err := parser.NewDescriptorParser(config.FlatProtoDir)
		if err != nil {
			return serviceManagerTemplateData{}, fmt.Errorf("service manager data: parse proto descriptors in %q: %w", config.FlatProtoDir, err)
		}
		{
			if id, err := parser.SmbAuthorityServiceID(dp); err != nil {
				return serviceManagerTemplateData{}, fmt.Errorf("service manager data: resolve SMB authority: %w", err)
			} else {
				smbAuthorityServiceID = id
			}
			tenantOwned := parser.TenantOwnedServices(dp)
			// The record plane is injected into its trait's package after
			// this tree was read, so its services are not here to ask; the
			// trait says where it lives and whether it is routed (#207).
			for pkg := range parser.TenantRoutedRecordPlanePackages(dp) {
				routedPkgs[pkg] = true
			}
			for relPath, fd := range dp.GetAllFiles() {
				if fd.Package != "" {
					pkgToDirMap[fd.Package] = filepath.Dir(relPath)
					fileToPkg[filepath.ToSlash(relPath)] = fd.Package
				}
				for si := range fd.Services {
					svc := &fd.Services[si]
					// The record plane is the one synthesized surface a
					// client reaches by label, and on a tenant-owned record
					// store it is routed by tenant like any other (#207).
					if (svc.Synthesized && svc.SynthesizedKind != parser.SynthesizedKindRecordMap) || svc.IsC2D || !(svc.IsS2S || svc.IsC2S) {
						continue
					}
					if parser.IsTenantRouted(fd, svc, tenantOwned) {
						routedPkgs[fd.Package] = true
					} else {
						platformPkgs[fd.Package] = true
					}
				}
				// Detect a spec.smb Service Mesh Blackbox service in the own package
				// (SPIFFE plan D7) — drives the SMB cert-stream seam.
				if config.SelfPackage != "" && fd.Package == config.SelfPackage {
					for si := range fd.Services {
						if fd.Services[si].IsSMB {
							hasSmb = true
							break
						}
					}
				}
				// Detect a (spec.member_port) service in the own package — drives the
				// ServiceManager-owned member port (tacplus#212, #322).
				if config.SelfPackage != "" && fd.Package == config.SelfPackage {
					for si := range fd.Services {
						if fd.Services[si].IsMemberPort {
							hasMemberPort = true
						}
					}
				}
				// Detect service_health message in the service's own package.
				if config.SelfPackage != "" && fd.Package == config.SelfPackage {
					for _, msg := range fd.Messages {
						if _, ok := msg.Annotations["service_health"]; ok {
							hasTypedHealth = true
							typedHealthType = msg.Name
							parentDir := filepath.Dir(relPath)
							typedHealthPkgAlias = fd.Package + "_pb"
							typedHealthPkgImport = config.TypesImportPath(parentDir, fd.Package)
							break
						}
					}
				}
			}
		}
		if hasSmb {
			if smbAuthorityServiceID == "" {
				return serviceManagerTemplateData{}, fmt.Errorf("service manager data: SMB service %q has no declared (spec.smb_authority)", config.SelfPackage)
			}
			if !hasServiceHealthState {
				return serviceManagerTemplateData{}, fmt.Errorf("service manager data: SMB service %q requires ServiceHealthState access to resolve SMB authority %q", config.SelfPackage, smbAuthorityServiceID)
			}
		}
	}
	// The member port serves TLS with the member's kernel-issued serving
	// certificate, which only auto_tls delivers: without it there is nothing
	// to serve, and a member port must never fall back to plaintext. Kernel
	// alone, the certificate authority, supplies its own to the MemberPort it
	// constructs, so its ServiceManager owns none (tacplus#1222).
	if hasMemberPort {
		if err := parser.ValidateMemberPortServingCert(config.ServiceLabel(), config.HasAutoTls()); err != nil {
			return serviceManagerTemplateData{}, fmt.Errorf("service manager data: %w", err)
		}
		hasMemberPort = config.HasAutoTls()
	}

	// Ensure typed health type package is importable (may already be present from gRPC services).
	if hasTypedHealth && typedHealthPkgAlias != "" && !seen[typedHealthPkgAlias] {
		seen[typedHealthPkgAlias] = true
		typeImports = append(typeImports, WrapperImport{
			Alias:      typedHealthPkgAlias,
			ImportPath: typedHealthPkgImport,
		})
	}

	projectionGroups, err := extraction.Plan(allFiles)
	if err != nil {
		return serviceManagerTemplateData{}, err
	}
	var subEntries []SubscriptionTemplateEntry
	for _, sub := range config.Subscriptions {
		parts := strings.Split(sub.SourceField, "_")
		fieldPascal := ""
		for _, part := range parts {
			if len(part) > 0 {
				fieldPascal += strings.ToUpper(part[:1]) + part[1:]
			}
		}

		// Extract type name and package from FQN (e.g. "sensor.SensorEvent" → pkg="sensor", name="SensorEvent").
		typeName := sub.SourceTypeFqn
		typePkg := sub.SourcePackage
		if idx := strings.LastIndex(typeName, "."); idx >= 0 {
			typePkg = typeName[:idx]
			typeName = typeName[idx+1:]
		}
		if typeName == "" {
			typeName = "Event" // fallback
		}

		// Resolve the type's proto directory (may differ from state root's directory).
		typeProtoDir := sub.SourceProtoDir
		if typeProtoDir == "" {
			typeProtoDir = "services"
		}
		if dir, ok := pkgToDirMap[typePkg]; ok && dir != "." {
			typeProtoDir = dir
		}

		topicPascal := eventbus.RPCStemForTopicParts(sub.SourcePackage, sub.SourceStateRoot, sub.SourceField)
		handlerMethod := "On" + fieldPascal + topicPascal
		targetService := sub.TargetService
		if targetService == "" {
			targetService = eventbus.EventBusLabel
		}

		group, hasProjections, err := extraction.Dispatched(projectionGroups, sub.SourceTypeFqn)
		if err != nil {
			return serviceManagerTemplateData{}, err
		}
		var inserts []TimeseriesInsertEntry
		if hasProjections {
			for _, p := range group.Projections {
				inserts = append(inserts, TimeseriesInsertEntry{
					TypeName:     p.Message.Name,
					TypePkgAlias: typePkg + "_pb",
					FieldName:    "insert" + p.Message.Name + "Func",
					SetterName:   "Set" + p.Message.Name + "InsertFunc",
				})
			}
		}

		subEntries = append(subEntries, SubscriptionTemplateEntry{
			FieldPascal:           fieldPascal,
			HandlerMethodName:     handlerMethod,
			SourcePackage:         sub.SourcePackage,
			SourceField:           sub.SourceField,
			TypeName:              typeName,
			HandlerFuncFieldName:  strutil.ToLowerFirst(handlerMethod) + "Func",
			HandlerFuncSetterName: "Set" + handlerMethod + "Func",
			SubPkgAlias:           strings.ToLower(topicPascal) + "_sub",
			SubPkgImport:          config.ModuleBasePath + "/subscribe/" + sub.SourcePackage + "/" + sub.SourceStateRoot + "/" + sub.SourceField,
			TypePkgAlias:          typePkg + "_pb",
			TypePkgImport:         config.ModuleBasePath + "/types/" + typeProtoDir + "/" + typePkg,
			EventBusImport:        config.ModuleBasePath + "/types/generated/eventbus_support",
			HasProjections:        hasProjections,
			Inserts:               inserts,
			TargetService:         targetService,
			RoutingOnly:           sub.RoutingOnly,
			EnvelopeTypeName:      typeName + boundaries.RoutingEnvelopeSuffix,
			ClearStoredTrace:      sub.StoreIngest && sub.SourceCarriesTrace && !sub.RoutingOnly,
		})
	}

	// Two subscriptions to one source share its insert callbacks.
	var timeseriesInserts []TimeseriesInsertEntry
	seenInsert := make(map[string]bool)
	for _, se := range subEntries {
		for _, ins := range se.Inserts {
			if !seenInsert[ins.FieldName] {
				seenInsert[ins.FieldName] = true
				timeseriesInserts = append(timeseriesInserts, ins)
			}
		}
	}

	markSubscriptionTypeImports(subEntries, typeImports)

	publishers, err := collectGoEventPublishers(config, config.AnnotatedProtoDir, pkgToDirMap)
	if err != nil {
		return serviceManagerTemplateData{}, err
	}
	hasPublishers := len(publishers) > 0 && hasServiceHealthState
	// The service manager always imports these protobuf packages.
	importedTypes := []WrapperImport{
		{Alias: "grpcconfig_pb", ImportPath: config.ModuleBasePath + "/types/sys/grpcconfig"},
		{Alias: "trace_pb", ImportPath: config.ModuleBasePath + "/types/sys/trace"},
		{Alias: "x509_pb", ImportPath: config.ModuleBasePath + "/types/sys/x509"},
	}
	if len(svcs) > 0 && (len(config.States) > 0 || config.AllStates) {
		importedTypes = append(importedTypes, typeImports...)
	}
	publisherTypeImports := goPublisherTypeImports(publishers, subEntries, importedTypes)

	accountingPublisher, err := collectGoAccountingPublisher(config, config.AnnotatedProtoDir, pkgToDirMap)
	if err != nil {
		return serviceManagerTemplateData{}, fmt.Errorf("failed to resolve accounting publisher: %w", err)
	}
	hasAccountingPublisher := accountingPublisher != nil && hasServiceHealthState && len(svcs) > 0

	// Compute proto source git metadata if available.
	protoGitSha := ""
	protoSourceVersion := ""
	if config.InputDir != "" {
		if out, err := exec.Command("git", "-C", config.InputDir, "rev-parse", "HEAD").Output(); err == nil {
			protoGitSha = strings.TrimSpace(string(out))
		}
		if out, err := exec.Command("git", "-C", config.InputDir, "describe", "--tags", "--abbrev=0").Output(); err == nil {
			protoSourceVersion = strings.TrimSpace(string(out))
		}
	}

	// Compute unique S2S target service IDs for ServiceConnection creation.
	// Uses the same resolution logic as grpcclient_gen: TargetService if set,
	// ProtoPackage if set, otherwise derive from the proto filename.
	var s2sTargetServices []string
	s2sSeen := make(map[string]bool)
	for _, entry := range config.GrpcS2SClients {
		var targetID string
		if entry.TargetService != "" {
			targetID = entry.TargetService
		} else if entry.ProtoPackage != "" {
			targetID = entry.ProtoPackage
		} else {
			// Derive from proto filename: "services/baseball.proto" -> "baseball"
			base := filepath.Base(entry.ProtoFile)
			targetID = strings.TrimSuffix(base, filepath.Ext(base))
		}
		if !s2sSeen[targetID] {
			s2sSeen[targetID] = true
			s2sTargetServices = append(s2sTargetServices, targetID)
		}
	}

	tenantTargets, err := goS2STenantRoutedTargets(config, routedPkgs, platformPkgs, fileToPkg)
	if err != nil {
		return serviceManagerTemplateData{}, err
	}
	var s2sPlatformTargets, s2sTenantTargets []string
	for _, target := range s2sTargetServices {
		if tenantTargets[target] {
			s2sTenantTargets = append(s2sTenantTargets, target)
		} else {
			s2sPlatformTargets = append(s2sPlatformTargets, target)
		}
	}

	tracePublisher, err := detectTracePublisherTemplateData(config)
	if err != nil {
		return serviceManagerTemplateData{}, err
	}

	recordReaders, err := collectGoRecordReaders(config, config.AnnotatedProtoDir)
	if err != nil {
		return serviceManagerTemplateData{}, err
	}
	recordC2S, err := collectGoRecordC2SPlane(config, config.AnnotatedProtoDir)
	if err != nil {
		return serviceManagerTemplateData{}, err
	}
	hasTracePublisher := tracePublisher != nil && hasServiceHealthState
	tracePublisherTopicRef := ""
	tracePublisherTarget := ""
	tracePublishStreamName := ""
	tracePublishGrpcPath := ""
	if tracePublisher != nil {
		tracePublisherTopicRef = tracePublisher.topicRef
		tracePublisherTarget = tracePublisher.target
		tracePublishStreamName = tracePublisher.streamName
		tracePublishGrpcPath = tracePublisher.grpcPath
	}

	// (spec.rpc).requires_device: resolve the broker seam only when some hosted
	// wrapper actually carries the gate. Resolving it unconditionally would make
	// every build without a requires_device rpc depend on a broker it never
	// calls.
	hasApprovalBroker := false
	for _, svc := range grpcSvcs {
		if svc.HasRequiresDevice {
			hasApprovalBroker = true
			break
		}
	}
	var approvalBroker ApprovalBrokerTemplateEntry
	if hasApprovalBroker {
		broker, err := parser.DiscoverApprovalBroker(config.FlatProtoDir)
		if err != nil {
			return serviceManagerTemplateData{}, err
		}
		if broker == nil {
			return serviceManagerTemplateData{}, fmt.Errorf("service manager data: a hosted rpc declares (spec.rpc).requires_device, but no (spec.approval_broker) service is in this proto set (the token authority declares it on its policy service; add that service to depends); the generated device-approval check has nothing to call")
		}
		// The broker cannot be the guarded service. The check goes out over the
		// generated S2S client to the broker, and no package gets a generated
		// client to ITSELF — DeriveApprovalBrokerClient returns nil for the
		// broker's own package for exactly that reason. Wiring it anyway emits
		// a call to a client accessor that does not exist, so the build fails in
		// `go build` with "undefined: MintClient" and no explanation. Refuse
		// here, with the reason. Same refusal the Java and Rust backends make.
		if broker.Package == config.SelfPackage {
			return serviceManagerTemplateData{}, fmt.Errorf("%s hosts the approval broker (%s.%s/%s) AND declares a (spec.rpc).requires_device rpc; the generated check calls the broker over a generated S2S client, and a package gets no generated client to itself, so this cannot be wired — move the guarded rpc to another service",
				config.SelfPackage, broker.Package, broker.ServiceName, broker.MethodName)
		}
		brokerGroup := filepath.ToSlash(filepath.Dir(broker.Dir))
		approvalBroker = ApprovalBrokerTemplateEntry{
			Package:        broker.Package,
			ServiceName:    broker.ServiceName,
			MethodName:     broker.MethodName,
			GroupAccessor:  goAccessorName(brokerGroup),
			ClientAccessor: broker.ServiceName + "Client",
			// A distinct alias: the SM may already import the broker's types
			// package for its own config state under <pkg>_pb.
			TypePkgAlias:  "approvalbroker_pb",
			TypePkgImport: config.TypesImportPath(brokerGroup, broker.Package),
		}
	}

	return serviceManagerTemplateData{
		ServiceLabel:                config.ServiceLabel(),
		ModuleBasePath:              config.ModuleBasePath,
		SmPrefix:                    config.GetSmPrefix(),
		ServiceManagerImportPath:    config.ModuleBasePath + "/sm",
		HasServiceHealthState:       hasServiceHealthState,
		HealthStateProtoDir:         healthStateProtoDir,
		HealthStateGroupAccessor:    healthStateGroupAccessor,
		HasGrpc:                     len(svcs) > 0,
		HasGrpcServers:              len(svcs) > 0,
		HasTlsGrpc:                  hasTlsGrpc,
		HasC2DGrpc:                  len(c2dSockets) > 0,
		C2DSocketPath:               c2dSocketPath,
		HasStates:                   len(config.States) > 0 || config.AllStates,
		HasSysState:                 hasSysState,
		HasGrpcS2SClients:           len(config.GrpcS2SClients) > 0 || config.GrpcS2SClientAll,
		HasSubscriptions:            len(subEntries) > 0,
		HasPublishers:               hasPublishers,
		HasAutoTls:                  config.HasAutoTls(),
		AutoTlsKeyType:              config.AutoTlsKeyType(),
		HasSmb:                      hasSmb,
		HasMemberPort:               hasMemberPort,
		SmbAuthorityServiceID:       smbAuthorityServiceID,
		TimeseriesInserts:           timeseriesInserts,
		HasTypedHealth:              hasTypedHealth,
		TypedHealthType:             typedHealthType,
		TypedHealthPkgAlias:         typedHealthPkgAlias,
		TypedHealthPkgImport:        typedHealthPkgImport,
		TacplusVersion:              buildinfo.Version,
		TacplusGitSha:               buildinfo.GitSha,
		ProtoSourceVersion:          protoSourceVersion,
		ProtoSourceGitSha:           protoGitSha,
		HasTracePublisher:           hasTracePublisher,
		TracePublisherTopicRef:      tracePublisherTopicRef,
		TracePublisherTarget:        tracePublisherTarget,
		TracePublishStreamName:      tracePublishStreamName,
		TracePublishGrpcPath:        tracePublishGrpcPath,
		S2STargetServices:           s2sPlatformTargets,
		S2STenantTargets:            s2sTenantTargets,
		S2STargetsRequired:          len(config.GrpcS2SClients) > 0 && !config.GrpcS2SClientAll,
		RecordReaders:               recordReaders,
		HasRecordReaders:            len(recordReaders) > 0,
		RecordC2S:                   recordC2S,
		GrpcServices:                grpcSvcs,
		WrapperImports:              wrapperImports,
		TypeImports:                 typeImports,
		Subscriptions:               subEntries,
		PublisherTypeImports:        publisherTypeImports,
		Publishers:                  publishers,
		HasAccountingPublisher:      hasAccountingPublisher,
		AccountingPublisher:         accountingPublisherOrZero(accountingPublisher),
		DiskStores:                  diskStores,
		HasDiskStores:               len(diskStores) > 0,
		HasApprovalBroker:           hasApprovalBroker,
		ApprovalBroker:              approvalBroker,
		ConfigPushSlices:            configPushSlices,
		HasTenantDeletion:           hasTenantDeletion,
		TenantDeletionProtoDir:      tenantDeletionProtoDir,
		TenantDeletionGroupAccessor: tenantDeletionGroupAccessor,
		ConfigPushOwners:            configPushOwners,
		ConfigPushFeed:              configPushFeed,
		HostsC2DStandalone: service.HostsC2DStandalone(service.C2DHostShape{
			HostsC2D:       len(c2dSockets) > 0,
			HostsNonC2D:    hasTlsGrpc,
			States:         len(config.States) > 0 || config.AllStates,
			S2SClients:     len(config.GrpcS2SClients) > 0 || config.GrpcS2SClientAll,
			Subscriptions:  len(subEntries) > 0,
			RecordReaders:  len(recordReaders) > 0,
			DiskStores:     len(diskStores) > 0,
			ApprovalBroker: hasApprovalBroker,
		}),
	}, nil
}

func collectDiskStoreRuntimeEntries(config *tactype.Config, grpcSvcs []GrpcServiceEntry) ([]DiskStoreRuntimeEntry, error) {
	if config.FlatProtoDir == "" {
		return nil, nil
	}
	gettersByService := make(map[string]string, len(grpcSvcs))
	for _, svc := range grpcSvcs {
		serviceName := strings.TrimSuffix(svc.ServerType, "Server")
		gettersByService[serviceName] = svc.GetterName
	}
	dp, err := parser.NewDescriptorParser(config.FlatProtoDir)
	if err != nil {
		return nil, fmt.Errorf("service manager data: collect diskstore runtimes: %w", err)
	}
	var entries []DiskStoreRuntimeEntry
	for relPath, fd := range dp.GetAllFiles() {
		if stateproto.IsInfraProtoFile(relPath, fd) {
			continue
		}
		for _, msg := range fd.Messages {
			if _, ok := msg.Annotations["service_store"]; !ok {
				continue
			}
			hasKey := false
			for _, field := range msg.Fields {
				if ann, ok := field.Annotations["store_key"]; ok && ann.BoolValue {
					hasKey = true
					break
				}
			}
			if !hasKey {
				continue
			}
			getter, ok := gettersByService[msg.Name+"StoreService"]
			if !ok {
				continue
			}
			entries = append(entries, DiskStoreRuntimeEntry{
				StoreName:     strutil.ToSnakeCase(msg.Name),
				TypeName:      msg.Name,
				LogField:      strutil.ToLowerFirst(msg.Name) + "Log",
				HandlerGetter: getter,
			})
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].StoreName < entries[j].StoreName })
	return entries, nil
}

type tracePublisherTemplateData struct {
	topicRef   string
	target     string
	streamName string
	grpcPath   string
}

func detectTracePublisherTemplateData(config *tactype.Config) (*tracePublisherTemplateData, error) {
	protoDir := config.AnnotatedProtoDir
	if protoDir == "" {
		return nil, nil
	}
	p, err := parser.NewDescriptorParser(protoDir)
	if err != nil {
		return nil, fmt.Errorf("create descriptor parser for trace publisher detection: %w", err)
	}
	pub, err := boundaries.FindTraceEventPublisherData(p, protoDir, eventPublishProtoFiles(config), config.SelfPackage)
	if err != nil {
		return nil, err
	}
	if pub == nil {
		return nil, nil
	}
	return &tracePublisherTemplateData{
		topicRef:   pub.TopicRef,
		target:     pub.BrokerLabel,
		streamName: pub.PublishStreamName,
		grpcPath:   pub.PublishPath,
	}, nil
}

func eventPublishProtoFiles(config *tactype.Config) []string {
	seen := make(map[string]bool)
	var protoFiles []string
	add := func(protoFile string) {
		if protoFile == "" || seen[protoFile] {
			return
		}
		seen[protoFile] = true
		protoFiles = append(protoFiles, protoFile)
	}
	for _, state := range config.States {
		add(state.ProtoFile)
	}
	for _, grpc := range config.GrpcServers {
		add(grpc.ProtoFile)
	}
	return protoFiles
}

// generateServiceManager generates the sm/ package.
// svcs is the list of gRPC services; may be empty for services with only states.
// isService is the build's generation target (servicetarget.IsService), the
// value the chassis is rendered with: the ServiceManager installs the fleet's
// public roots exactly on a service target, never in a c2d daemon.
func generateServiceManager(config *tactype.Config, svcs []ServiceInfo, allFiles []model.ProtoFile, isService bool) error {
	tmplContent, err := loadTemplate("service_manager.go.tmpl")
	if err != nil {
		return fmt.Errorf("failed to load service_manager.go template: %w", err)
	}

	tmpl, err := template.New("servicemanager").Funcs(header.Funcs()).Parse(tmplContent)
	if err != nil {
		return fmt.Errorf("failed to parse service_manager.go template: %w", err)
	}

	data, err := buildServiceManagerData(config, svcs, allFiles)
	if err != nil {
		return fmt.Errorf("failed to build service manager template data: %w", err)
	}
	data.IsService = isService

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute service_manager.go template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format service_manager.go: %w\nraw output:\n%s", err, buf.String())
	}

	outputDir := filepath.Join(config.OutputDir, config.GetSmPrefix())
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("failed to create service_manager dir: %w", err)
	}
	outputPath := filepath.Join(outputDir, "s2sm.go")
	if err := os.WriteFile(outputPath, formatted, 0644); err != nil {
		return fmt.Errorf("failed to write service_manager.go: %w", err)
	}

	zap.L().Info("Generated service-manager package", zap.String("path", outputPath))

	if err := generateServiceManagerIdentityErrorTest(data, outputDir); err != nil {
		return err
	}
	// The SM exposes an accessor per (spec.record_read); write the readers
	// beside it, or the accessor names a type that does not exist.
	if err := generateGoRecordReaders(config, config.AnnotatedProtoDir, data.RecordReaders); err != nil {
		return err
	}
	// Same contract for the client-facing plane's generated handler: the SM
	// binds it only when it exists, so write it here.
	if err := generateGoRecordC2SPlane(config, data.RecordC2S); err != nil {
		return err
	}
	return nil
}

// generateServiceManagerIdentityErrorTest emits the self-test for the startup
// error classifier alongside s2sm.go. isPermanentIdentityInitError is a
// package-private function of the generated sm package, so the only place that
// can execute it is a test in that same package; the consumer-contract gate runs
// `go test -race ./...` over the generated output (run.sh:7962), which is what
// makes a revert of the typed classification fail a gate instead of passing
// silently (NEW-21). The current-generation fixture has no (spec.service), so it
// emits no s2sm package at all and cannot carry this coverage.
func generateServiceManagerIdentityErrorTest(data any, outputDir string) error {
	tmplContent, err := loadTemplate("service_manager_identity_error_test.go.tmpl")
	if err != nil {
		return fmt.Errorf("failed to load service_manager_identity_error_test.go template: %w", err)
	}

	tmpl, err := template.New("servicemanageridentityerrortest").Funcs(header.Funcs()).Parse(tmplContent)
	if err != nil {
		return fmt.Errorf("failed to parse service_manager_identity_error_test.go template: %w", err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute service_manager_identity_error_test.go template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format s2sm_identity_error_test.go: %w\nraw output:\n%s", err, buf.String())
	}

	outputPath := filepath.Join(outputDir, "s2sm_identity_error_test.go")
	if err := os.WriteFile(outputPath, formatted, 0644); err != nil {
		return fmt.Errorf("failed to write s2sm_identity_error_test.go: %w", err)
	}

	zap.L().Info("Generated service-manager identity error self-test", zap.String("path", outputPath))
	return nil
}

// generateC2SServiceManager generates the c2sm/ entry point — a lightweight
// client-only ServiceManager with no health, state, or server lifecycle.
func generateC2SServiceManager(config *tactype.Config, clients []generatedGrpcClient) error {
	tmplContent, err := loadTemplate("c2sm.go.tmpl")
	if err != nil {
		return fmt.Errorf("failed to load c2sm.go template: %w", err)
	}

	tmpl, err := template.New("c2sm").Funcs(header.Funcs()).Parse(tmplContent)
	if err != nil {
		return fmt.Errorf("failed to parse c2sm.go template: %w", err)
	}

	data := struct {
		ModuleBasePath string
		Targets        []string
	}{
		ModuleBasePath: config.ModuleBasePath,
		Targets:        uniqueGrpcClientTargets(clients),
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute c2sm.go template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format c2sm.go: %w\nraw output:\n%s", err, buf.String())
	}

	outputDir := filepath.Join(config.OutputDir, "c2sm")
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("failed to create c2sm dir: %w", err)
	}
	outputPath := filepath.Join(outputDir, "c2sm.go")
	if err := os.WriteFile(outputPath, formatted, 0644); err != nil {
		return fmt.Errorf("failed to write c2sm.go: %w", err)
	}

	zap.L().Info("Generated c2sm entry point", zap.String("path", outputPath))
	return nil
}

// generateC2DServiceManager generates the c2dm/ entry point — a lightweight
// client-only ServiceManager for local daemon RPCs over a Unix socket.
func generateC2DServiceManager(config *tactype.Config, clients []generatedGrpcClient) error {
	tmplContent, err := loadTemplate("c2dm.go.tmpl")
	if err != nil {
		return fmt.Errorf("failed to load c2dm.go template: %w", err)
	}

	tmpl, err := template.New("c2dm").Funcs(header.Funcs()).Parse(tmplContent)
	if err != nil {
		return fmt.Errorf("failed to parse c2dm.go template: %w", err)
	}

	data := struct {
		ModuleBasePath string
		Targets        []string
	}{
		ModuleBasePath: config.ModuleBasePath,
		Targets:        uniqueGrpcClientTargets(clients),
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute c2dm.go template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format c2dm.go: %w\nraw output:\n%s", err, buf.String())
	}

	outputDir := filepath.Join(config.OutputDir, "c2dm")
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("failed to create c2dm dir: %w", err)
	}
	outputPath := filepath.Join(outputDir, "c2dm.go")
	if err := os.WriteFile(outputPath, formatted, 0644); err != nil {
		return fmt.Errorf("failed to write c2dm.go: %w", err)
	}

	zap.L().Info("Generated c2dm entry point", zap.String("path", outputPath))
	return nil
}

// generateGrpcAggregator generates sm/internal/grpc/grpc.go — the top-level gRPC aggregator
// that exposes Clients() and (future) Servers() accessors.
func generateGrpcAggregator(config *tactype.Config, hasClients bool) error {
	tmplContent, err := loadTemplate("grpc_aggregator.go.tmpl")
	if err != nil {
		return fmt.Errorf("failed to load grpc_aggregator template: %w", err)
	}

	tmpl, err := template.New("grpcaggregator").Funcs(header.Funcs()).Parse(tmplContent)
	if err != nil {
		return fmt.Errorf("failed to parse grpc_aggregator template: %w", err)
	}

	data := struct {
		ModuleBasePath string
		SmPrefix       string
		HasClients     bool
	}{
		ModuleBasePath: config.ModuleBasePath,
		SmPrefix:       config.GetSmPrefix(),
		HasClients:     hasClients,
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute grpc_aggregator template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format grpc.go: %w\nraw output:\n%s", err, buf.String())
	}

	outputDir := filepath.Join(config.OutputDir, config.GetSmPrefix(), "grpc")
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("failed to create grpc aggregator dir: %w", err)
	}
	outputPath := filepath.Join(outputDir, "grpc.go")
	if err := os.WriteFile(outputPath, formatted, 0644); err != nil {
		return fmt.Errorf("failed to write grpc.go: %w", err)
	}

	zap.L().Info("Generated gRPC aggregator", zap.String("path", outputPath))
	return nil
}

func generatedTypesRelDir(protoFile, packageName string) string {
	parentDir := filepath.Dir(protoFile)
	if parentDir == "." {
		parentDir = ""
	}
	if parentDir == "" {
		return packageName
	}
	if filepath.Base(parentDir) == packageName {
		return parentDir
	}
	return filepath.Join(parentDir, packageName)
}

func goAccessorName(name string) string {
	if name == "." {
		name = ""
	}
	if name == "" {
		return ""
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

// goS2STargetID is the service id an s2s client entry dials: the same
// resolution generateGrpcClients and the S2S target list use.
func goS2STargetID(entry tactype.GrpcEntry) string {
	switch {
	case entry.TargetService != "":
		return entry.TargetService
	case entry.ProtoPackage != "":
		return entry.ProtoPackage
	default:
		base := filepath.Base(entry.ProtoFile)
		return strings.TrimSuffix(base, filepath.Ext(base))
	}
}

// goS2STenantRoutedTargets returns the s2s target ids whose rpcs are routed by
// tenant ((spec.rpc).route_field): the ServiceManager keeps one pool per
// tenant for those, fed from the instances' spiffe_id tenants, instead of one
// shared pool. routedPkgs and platformPkgs are the proto packages serving
// tenant-routed and platform s2s/c2s services; fileToPkg maps a proto file to
// its package. A target serving both cannot be pooled either way, so it fails
// generation rather than letting one kind of call reach the wrong instance.
func goS2STenantRoutedTargets(config *tactype.Config, routedPkgs, platformPkgs map[string]bool, fileToPkg map[string]string) (map[string]bool, error) {
	routed := make(map[string]bool)
	platform := make(map[string]bool)
	for _, entry := range config.GrpcS2SClients {
		pkg := entry.ProtoPackage
		if pkg == "" {
			pkg = fileToPkg[filepath.ToSlash(entry.ProtoFile)]
		}
		if pkg == "" {
			base := filepath.Base(entry.ProtoFile)
			pkg = strings.TrimSuffix(base, filepath.Ext(base))
		}
		target := goS2STargetID(entry)
		if routedPkgs[pkg] {
			routed[target] = true
		}
		if platformPkgs[pkg] || !routedPkgs[pkg] {
			platform[target] = true
		}
	}
	for target := range routed {
		if platform[target] {
			return nil, fmt.Errorf("s2s target %q serves both tenant-routed rpcs ((spec.rpc).route_field) and platform rpcs; a tenant-routed target is pooled per tenant and a platform one is not, so they cannot share a target", target)
		}
	}
	return routed, nil
}
