// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/template"

	"go.uber.org/zap"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/header"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/strutil"
	"github.com/tacplus-dev/tacplus/pkg/internal/consts"
	"github.com/tacplus-dev/tacplus/pkg/internal/proto"
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
)

type javaResolvedGrpcMethod struct {
	method     *parser.MethodInfo
	inputType  string
	outputType string
}

// generatedGrpcClientJava tracks info about a generated gRPC client wrapper for aggregators.
type generatedGrpcClientJava struct {
	PackageName string // e.g. "baseball"
	ServiceName string // proto service name: "BaseballService"
	ClassName   string // e.g. "BaseballServiceGrpcClient"
	ParentDir   string // e.g. "services"
	FullPackage string // e.g. "com.example.wrappers.grpcclients.services.baseball"
	ProtoFile   string
	HostLabel   string
	// TypesPackage is the Java package of the service's messages, and Methods
	// its rpcs with their resolved Java types (the advisor's model port,
	// tacplus#909, is typed on them).
	TypesPackage string
	Methods      []javaResolvedGrpcMethod
	// GroupAccessor and ClientAccessor reach the client from the root
	// GrpcClients: clients.<GroupAccessor>().<ClientAccessor>().
	GroupAccessor  string
	ClientAccessor string
}

// generateGrpcClients generates typed gRPC client wrappers for each gRPC
// service, and returns them as the aggregators name them.
func generateGrpcClients(config *tactype.Config, servicesInfo []ServiceInfo, inputDir string) ([]generatedGrpcClientJava, error) {
	generated, err := generateGrpcClientFiles(config, servicesInfo, inputDir)
	if err != nil {
		return nil, err
	}
	for i := range generated {
		generated[i].GroupAccessor = javaGrpcClientGroupMethodName(generated[i].ParentDir)
	}
	for _, group := range javaGrpcClientGroups(generated) {
		for i, names := range javaGrpcClientGroupNames(group) {
			for j := range generated {
				if generated[j].FullPackage == group[i].FullPackage && generated[j].ClassName == group[i].ClassName {
					generated[j].ClientAccessor = names.MethodName
				}
			}
		}
	}

	// Generate group aggregators
	if err := generateGrpcClientGroupAggregators(config, generated); err != nil {
		return nil, fmt.Errorf("failed to generate gRPC client group aggregators: %w", err)
	}

	// Generate root aggregator
	if err := generateGrpcClientRootAggregator(config, generated); err != nil {
		return nil, fmt.Errorf("failed to generate root gRPC client aggregator: %w", err)
	}

	return generated, nil
}

// generateGrpcClientFiles generates the typed gRPC client wrapper of each
// service, without the local client group (a remote-only target's client is
// handed out by the remote group alone, tacplus#204).
func generateGrpcClientFiles(config *tactype.Config, servicesInfo []ServiceInfo, inputDir string) ([]generatedGrpcClientJava, error) {
	descriptorParser, err := parser.NewDescriptorParser(inputDir)
	if err != nil {
		return nil, fmt.Errorf("failed to create descriptor parser: %w", err)
	}

	var generated []generatedGrpcClientJava

	for _, svc := range servicesInfo {
		protoInfo, err := descriptorParser.ConvertToProtoInfo(svc.ProtoFile)
		if err != nil {
			return nil, fmt.Errorf("failed to parse %s: %w", svc.ProtoFile, err)
		}

		targetLayer := javaGrpcClientTargetLayer(config.GetSmPrefix(), descriptorParser, protoInfo.Package+"."+svc.ServiceName)
		methods, err := generateGrpcClient(svc, protoInfo, targetLayer)
		if err != nil {
			return nil, fmt.Errorf("failed to generate gRPC client for %s: %w", svc.ServiceName, err)
		}

		// Determine full package for aggregator — must match the actual client file path
		normalizedRelPath := strings.TrimPrefix(svc.ProtoFile, "tacplus"+string(filepath.Separator))
		typeDir := strings.Split(normalizedRelPath, string(filepath.Separator))[0]
		fullPackage := fmt.Sprintf("%s."+config.GetSmPrefix()+".internal.grpc.clients.%s.%s", config.JavaPackageBase, typeDir, svc.PackageName)

		className := svc.ServiceName + "GrpcClient"
		generated = append(generated, generatedGrpcClientJava{
			PackageName: svc.PackageName,
			ServiceName: svc.ServiceName,
			ClassName:   className,
			ParentDir:   strings.Split(normalizedRelPath, string(filepath.Separator))[0],
			FullPackage: fullPackage,
			ProtoFile:   svc.ProtoFile,
			HostLabel:   svc.HostLabel,

			TypesPackage: fmt.Sprintf("%s.types.%s.%s", config.JavaPackageBase, typeDir, svc.PackageName),
			Methods:      methods,
		})
	}
	return generated, nil
}

// javaGrpcClientTargetLayer is the target's layer a generated client checks
// its caller against before every call (TargetLayer.check,
// products-layer-2026-11-08): parser.ClientTargetLayer for an S2S client, and
// "" for a C2S, W2S or C2D one, which carries a user's token, no S2S edge.
func javaGrpcClientTargetLayer(smPrefix string, dp *parser.DescriptorParser, ref string) string {
	if smPrefix != "s2sm" {
		return ""
	}
	return parser.ClientTargetLayer(dp, ref)
}

// generateGrpcClient creates the typed gRPC client wrapper Java file for a
// service, and returns its rpcs with their resolved Java types. targetLayer is
// the target's layer the client checks its caller against
// (javaGrpcClientTargetLayer), "" for none.
func generateGrpcClient(svc ServiceInfo, info *parser.ProtoInfo, targetLayer string) ([]javaResolvedGrpcMethod, error) {
	// Find the target service
	var targetService *parser.ServiceInfo
	for i := range info.Services {
		if info.Services[i].Name == svc.ServiceName {
			targetService = info.Services[i]
			break
		}
	}
	if targetService == nil {
		return nil, fmt.Errorf("service %s not found in proto info for %s", svc.ServiceName, svc.ProtoFile)
	}

	// Compute output directory and Java package
	normalizedRelPath := strings.TrimPrefix(svc.ProtoFile, "tacplus"+string(filepath.Separator))
	protoDir := filepath.Join(svc.Config.OutputDir, "proto")
	typesProtoFileName := svc.PackageName

	typeDir := strings.Split(normalizedRelPath, string(filepath.Separator))[0]
	var fullPackage, typesPackage, grpcStubsPackage string
	fullPackage = fmt.Sprintf("%s."+svc.Config.GetSmPrefix()+".internal.grpc.clients.%s.%s", svc.Config.JavaPackageBase, typeDir, svc.PackageName)
	typesPackage = fmt.Sprintf("%s.types.%s.%s", svc.Config.JavaPackageBase, typeDir, svc.PackageName)
	grpcStubsPackage = typesPackage

	svcName, svcFileName := proto.ServiceProtoParts(svc.ProtoFile)
	isFlatServiceProto := svcName == svcFileName

	srcDir := filepath.Join(svc.Config.OutputDir, "src", "main", "java")
	packagePath := strings.ReplaceAll(fullPackage, ".", string(filepath.Separator))
	outputDir := filepath.Join(srcDir, packagePath)
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create output directory: %w", err)
	}

	// Detect outer class name
	var outerClassName string
	if isFlatServiceProto {
		typesProtoPath := filepath.Join(protoDir, svc.ProtoFile)
		if name := extractJavaOuterClassName(typesProtoPath); name != "" {
			outerClassName = name
		} else {
			outerClassName = getOuterClassNameForWrapper(svc.TypesOutputDir, svc.ProtoFile)
		}
	} else if typesProtoFileName != "" {
		typesProtoPath := filepath.Join(protoDir, typeDir, svc.PackageName, typesProtoFileName+".proto")
		if name := extractJavaOuterClassName(typesProtoPath); name != "" {
			outerClassName = name
		} else {
			outerClassName = getOuterClassNameForWrapper(svc.TypesOutputDir, svc.ProtoFile)
		}
	} else {
		outerClassName = getOuterClassNameForWrapper(svc.TypesOutputDir, svc.ProtoFile)
	}

	// Build cross-package outer class name and Java package maps.
	crossPkgOuterClasses := make(map[string]string)
	crossPkgJavaPackages := make(map[string]string)
	for pkg, dir := range info.CrossPackageTypes {
		if dir == "" {
			continue
		}
		dirParts := strings.Split(dir, string(filepath.Separator))
		crossJavaPackage := javaPackageForProtoPackage(svc.Config.JavaPackageBase, pkg, dir)
		crossPkgJavaPackages[pkg] = crossJavaPackage
		var typeSubPkg string
		if len(dirParts) >= 2 {
			typeSubPkg = pkg
		}
		crossTypesSrcDir := filepath.Join(svc.Config.OutputDir, "src", "main", "java")
		var crossTypesPath string
		if typeSubPkg != "" {
			crossTypesPath = filepath.Join(crossTypesSrcDir, strings.ReplaceAll(crossJavaPackage+"."+typeSubPkg, ".", string(filepath.Separator)))
		} else {
			crossTypesPath = filepath.Join(crossTypesSrcDir, strings.ReplaceAll(crossJavaPackage, ".", string(filepath.Separator)))
		}
		crossProtoFile := filepath.Join(dir, pkg+".proto")
		crossOuterClass := getOuterClassNameForWrapper(crossTypesPath, crossProtoFile)
		crossPkgOuterClasses[pkg] = crossOuterClass
	}

	// Build methods and collect the exact outer classes referenced by signatures.
	var resolvedMethods []javaResolvedGrpcMethod
	neededImports := map[string]struct{}{}
	hasUnary := false
	hasAuth := false
	hasRequiresDevice := false
	hasCursor := false
	hasPage := false
	hasRoute := false
	crossPkgHelpers := make(map[string]string)
	for pkg, dir := range info.CrossPackageTypes {
		if dir == "" {
			continue
		}
		crossDirParts := strings.Split(dir, string(filepath.Separator))
		crossJavaPackage := javaPackageForProtoPackage(svc.Config.JavaPackageBase, pkg, dir)
		if len(crossDirParts) >= 2 {
			crossPkgHelpers[pkg] = crossJavaPackage + "." + pkg + ".Helpers"
		} else {
			crossPkgHelpers[pkg] = crossJavaPackage + ".Helpers"
		}
	}
	var methods strings.Builder
	for _, method := range targetService.Methods {
		inputType := resolveJavaMethodType(method.FullInputType, method.InputType, info.Package, outerClassName, crossPkgOuterClasses)
		outputType := resolveJavaMethodType(method.FullOutputType, method.OutputType, info.Package, outerClassName, crossPkgOuterClasses)
		resolvedMethods = append(resolvedMethods, javaResolvedGrpcMethod{
			method:     method,
			inputType:  inputType,
			outputType: outputType,
		})
		collectGrpcClientTypeImport(neededImports, method.FullInputType, info.Package, typesPackage, inputType, crossPkgJavaPackages)
		collectGrpcClientTypeImport(neededImports, method.FullOutputType, info.Package, typesPackage, outputType, crossPkgJavaPackages)
		// A collection method also names its ITEM type directly — the PAGE
		// auto-pager's Iterator element and the WATCH cursor's — and that type
		// lives in the RECORD's package, not the method's, whenever the
		// collection is a record query plane over records declared elsewhere.
		// Collecting only input/output emitted `<Outer>.<Item>` with no import
		// for <Outer>.
		if method.Resolved != nil {
			for _, itemType := range []string{method.Resolved.PageItemType, method.Resolved.WatchItemType, method.Resolved.WatchChangeType} {
				if itemType == "" {
					continue
				}
				simple := itemType
				if i := strings.LastIndex(itemType, "."); i >= 0 {
					simple = itemType[i+1:]
				}
				resolved := resolveJavaMethodType(itemType, simple, info.Package, outerClassName, crossPkgOuterClasses)
				collectGrpcClientTypeImport(neededImports, itemType, info.Package, typesPackage, resolved, crossPkgJavaPackages)
			}
		}
		if !method.ClientStreaming && !method.ServerStreaming {
			hasUnary = true
		}
		// Collection clients (Tier-2 materialize, Tier-3 cursor, WATCH cursor) use the blocking stub.
		if method.IsTier2SnapshotCollection() || method.IsTier3SnapshotCollection() || method.IsWatchCollection() {
			hasUnary = true
		}
		// The WATCH client returns a CloseableIterator too (see
		// TestJavaWatch_Client_ReturnsCloseableIterator), so it needs the
		// interface declared. Only Tier-3 set the flag, so a service with a
		// WATCH collection client and no Tier-3 one emitted uses of a type it
		// never declared.
		if method.IsTier3SnapshotCollection() || method.IsWatchCollection() {
			hasCursor = true
		}
		if method.IsPageCollection() {
			// PAGE explicit-page seam returns CollectionRuntime.PageResult; the
			// auto-pager is unary on the wire (blocking stub).
			hasPage = true
			hasUnary = true
		}
		if javaGrpcClientAuthRequired(targetService, method) {
			hasAuth = true
		}
		if method.HasDeviceGate() {
			hasRequiresDevice = true
		}
		if javaGrpcClientRoute(method).routed {
			hasRoute = true
		}
		inputValidator := javaW2SValidationRef(method.FullInputType, method.InputType, info.Package, crossPkgHelpers)
		outputValidator := javaW2SValidationRef(method.FullOutputType, method.OutputType, info.Package, crossPkgHelpers)
		if strings.HasPrefix(inputValidator, "Helpers.") || strings.HasPrefix(outputValidator, "Helpers.") {
			neededImports[fmt.Sprintf("import %s.Helpers;", typesPackage)] = struct{}{}
		}
	}
	for _, resolvedMethod := range resolvedMethods {
		method := resolvedMethod.method
		inputType := resolvedMethod.inputType
		outputType := resolvedMethod.outputType
		inputValidator := javaW2SValidationRef(method.FullInputType, method.InputType, info.Package, crossPkgHelpers)
		outputValidator := javaW2SValidationRef(method.FullOutputType, method.OutputType, info.Package, crossPkgHelpers)
		methods.WriteString(generateJavaGrpcClientMethod(targetService, method, inputType, outputType, inputValidator, outputValidator, crossPkgOuterClasses))
		methods.WriteString("\n")
		methods.WriteString(javaRequiresDeviceClientHelpers(targetService, method, inputType, outputType))
	}

	// Build exact imports for the types referenced by method signatures.
	importLines := make(map[string]struct{})
	if grpcStubsPackage != "" {
		importLines[fmt.Sprintf("import %s.%sGrpc;", grpcStubsPackage, svc.ServiceName)] = struct{}{}
	}
	for importLine := range neededImports {
		importLines[importLine] = struct{}{}
	}
	importLines[fmt.Sprintf("import %s.types.sys.errors.ProtoException;", svc.Config.JavaPackageBase)] = struct{}{}
	if hasRequiresDevice {
		importLines[fmt.Sprintf("import %s.chassis.approval.Approval;", svc.Config.JavaPackageBase)] = struct{}{}
	}
	if hasPage {
		importLines[fmt.Sprintf("import %s.chassis.collection.CollectionRuntime;", svc.Config.JavaPackageBase)] = struct{}{}
	}
	if hasRoute {
		importLines[fmt.Sprintf("import %s.chassis.serviceconnection.RouteTenant;", svc.Config.JavaPackageBase)] = struct{}{}
	}
	if targetLayer != "" {
		importLines[fmt.Sprintf("import %s.chassis.serviceconnection.TargetLayer;", svc.Config.JavaPackageBase)] = struct{}{}
	}

	var sortedImportLines []string
	for importLine := range importLines {
		sortedImportLines = append(sortedImportLines, importLine)
	}
	sort.Strings(sortedImportLines)
	typesImport := strings.Join(sortedImportLines, "\n")

	className := svc.ServiceName + "GrpcClient"
	outputPath := filepath.Join(outputDir, className+".java")

	zap.L().Info("Generating Java gRPC client", zap.String("path", outputPath))

	// Determine if any methods use streaming
	hasStreaming := false
	for _, method := range targetService.Methods {
		if method.ClientStreaming || method.ServerStreaming {
			hasStreaming = true
			break
		}
	}

	data := struct {
		Header       string
		FullPackage  string
		TypesImport  string
		ServiceName  string
		ClientName   string
		Methods      string
		HasStreaming bool
		HasUnary     bool
		HasAuth      bool
		HasCursor    bool
		// HasRequiresDevice makes the blocking stub approval-aware: a guarded
		// call made through Approval.callWithApproval carries the two metadata
		// keys, and every other call through this client carries nothing new.
		HasRequiresDevice bool
		// HasRoute declares __ownToken, the caller's own token a routed
		// (spec.rpc).route_field call is routed by (RouteTenant.forCaller).
		HasRoute bool
		// Rotates: the client's streams rotate across token lifetimes
		// (tacplus#322) through RotationFQN's channel.
		Rotates     bool
		RotationFQN string
		// TargetLayer: the target is a tenant's or a product's ("tenant",
		// "product:<name>"), so the client's channel refuses a caller whose
		// layer may not call it (TargetLayer.guard).
		TargetLayer string
	}{
		Header:       header.GeneratedHeader(consts.LangJava, svc.ProtoFile),
		FullPackage:  fullPackage,
		TypesImport:  typesImport,
		ServiceName:  svc.ServiceName,
		ClientName:   className,
		Methods:      methods.String(),
		HasStreaming: hasStreaming,
		HasUnary:     hasUnary,
		HasAuth:      hasAuth,
		HasCursor:    hasCursor,

		HasRequiresDevice: hasRequiresDevice,
		HasRoute:          hasRoute,

		// An S2S client's streams go to the <Svc>Rotating sibling, falling
		// back to the plain method on a server without it.
		Rotates:     hasStreaming && svc.Config.GetSmPrefix() == "s2sm" && javaServesRotatingSibling(targetService),
		RotationFQN: svc.Config.JavaPackageBase + ".chassis.rotation.StreamRotation",
		TargetLayer: targetLayer,
	}

	tmplStr, err := loadTemplate("grpcclient.java.tmpl")
	if err != nil {
		return nil, fmt.Errorf("failed to load grpcclient template: %w", err)
	}

	tmpl, err := template.New("grpcclient").Parse(tmplStr)
	if err != nil {
		return nil, fmt.Errorf("failed to parse template: %w", err)
	}

	file, err := os.Create(outputPath)
	if err != nil {
		return nil, fmt.Errorf("failed to create file: %w", err)
	}
	defer file.Close()

	if err := tmpl.Execute(file, data); err != nil {
		return nil, fmt.Errorf("failed to execute template: %w", err)
	}

	return resolvedMethods, nil
}

func collectGrpcClientTypeImport(imports map[string]struct{}, fullType, servicePackage, localTypesPackage, resolvedType string, crossPkgJavaPackages map[string]string) {
	if strings.HasPrefix(resolvedType, "com.") {
		return
	}
	outerClass, _, found := strings.Cut(resolvedType, ".")
	if !found || outerClass == "" {
		return
	}
	javaPackage := localTypesPackage
	parts := strings.Split(fullType, ".")
	if len(parts) > 1 {
		pkg := strings.Join(parts[:len(parts)-1], ".")
		if pkg != "" && pkg != servicePackage {
			if crossJavaPackage, ok := crossPkgJavaPackages[pkg]; ok {
				javaPackage = crossJavaPackage
			}
		}
	}
	imports[fmt.Sprintf("import %s.%s;", javaPackage, outerClass)] = struct{}{}
}

func javaGrpcClientAuthRequired(svc *parser.ServiceInfo, method *parser.MethodInfo) bool {
	return !(svc.AuthDisabled || svc.IsC2D || method.AuthDisabled)
}

func javaGrpcAuthBlock(authRequired bool, indent string) string {
	if !authRequired {
		return ""
	}
	return fmt.Sprintf(`%[1]sif (tokenProvider != null) {
%[1]s    Metadata headers = new Metadata();
%[1]s    String token;
%[1]s    try {
%[1]s        token = tokenProvider.get();
%[1]s    } catch (RuntimeException e) {
%[1]s        throw ProtoException.newErrUnauthorized(e, "auth token: %%s", e.getMessage());
%[1]s    }
%[1]s    if (token == null || token.isBlank()) {
%[1]s        throw ProtoException.newErrUnauthorized(null, "auth token is empty");
%[1]s    }
%[1]s    headers.put(AUTH_KEY, "Bearer " + token);
%[1]s    stub = stub.withInterceptors(MetadataUtils.newAttachHeadersInterceptor(headers));
%[1]s} else {
%[1]s    throw ProtoException.newErrUnauthorized(null, "auth token provider is required");
%[1]s}`, indent)
}

func javaGrpcResponseObserverWrapper(outputType, outputValidator string) (string, string) {
	if outputValidator == "" {
		return "", "responseObserver"
	}
	outputValidation := javaW2SValidationStatement("response", outputValidator, "                ")
	return fmt.Sprintf(`        StreamObserver<%[1]s> validatingResponseObserver = new StreamObserver<%[1]s>() {
            @Override public void onNext(%[1]s response) {
%[2]s                responseObserver.onNext(response);
            }
            @Override public void onError(Throwable t) {
                responseObserver.onError(t);
            }
            @Override public void onCompleted() {
                responseObserver.onCompleted();
            }
        };
`, outputType, outputValidation), "validatingResponseObserver"
}

// javaGrpcClientRouteInfo renders the (spec.rpc).route_field seams of one
// typed S2S client method. The zero value (a platform rpc) renders nothing, so
// a platform client is exactly what it was before tenant routing.
type javaGrpcClientRouteInfo struct {
	routed bool
	field  string // proto name, for messages
	getter string // generated Java getter on the request
	setter string // generated Java builder setter on the request
}

func javaGrpcClientRoute(method *parser.MethodInfo) javaGrpcClientRouteInfo {
	if method.RouteField == nil || method.FullInputType == "google.protobuf.Empty" {
		return javaGrpcClientRouteInfo{}
	}
	return javaGrpcClientRouteInfo{
		routed: true,
		field:  method.RouteField.Field,
		getter: "get" + javaPascalField(method.RouteField.Field),
		setter: "set" + javaPascalField(method.RouteField.Field),
	}
}

// fromRequest routes a validated request by the caller's own token: S2S never
// crosses tenants (tacplus#258), so a tenant's service gets its own tid,
// stamped on the request when the field is empty, and is refused another
// before anything is dialled; anyone else names the tenant. The call sends
// __routedRequest, the request as routed.
func (r javaGrpcClientRouteInfo) fromRequest(indent, inputType string) string {
	if !r.routed {
		return ""
	}
	return fmt.Sprintf(`
%[1]s// (spec.rpc).route_field: this call goes to the tenant its request names; a
%[1]s// tenant's own service names only its own tenant, stamped when empty.
%[1]sfinal String __routeTenant = RouteTenant.forCaller(%[2]q, request.%[3]s(), __ownToken());
%[1]sfinal %[5]s __routedRequest = __routeTenant.equals(request.%[3]s()) ? request : request.toBuilder().%[4]s(__routeTenant).build();`,
		indent, r.field, r.getter, r.setter, inputType)
}

// streamParam is the explicit tenant a routed stream is opened for.
func (r javaGrpcClientRouteInfo) streamParam() string {
	if !r.routed {
		return ""
	}
	return "String tenant, "
}

// streamOpen checks a routed stream's tenant before the stream is opened.
func (r javaGrpcClientRouteInfo) streamOpen(indent string) string {
	if !r.routed {
		return ""
	}
	return fmt.Sprintf("%[1]s// (spec.rpc).route_field: the stream's tenant is fixed at open; a tenant's own\n%[1]s// service opens it only in its own tenant, which an empty tenant names.\n%[1]sfinal String __routeTenant = RouteTenant.forCaller(%[2]q, tenant, __ownToken());\n",
		indent, r.field)
}

// streamMessage refuses a message routed to another tenant than its stream's.
func (r javaGrpcClientRouteInfo) streamMessage(indent string) string {
	if !r.routed {
		return ""
	}
	return fmt.Sprintf(`%[1]sif (!__routeTenant.equals(request.%[3]s())) {
%[1]s    throw new ProtoException(ProtoException.INVALID_ARGUMENT,
%[1]s            "route field %[2]s of a message differs from the stream's tenant " + __routeTenant);
%[1]s}
`, indent, r.field, r.getter)
}

// onStub routes every stub the method calls through to the checked tenant,
// and a call that takes its request whole sends the routed one. The stub
// statements and calls are this generator's own fixed spellings above.
func (r javaGrpcClientRouteInfo) onStub(body, methodName string) string {
	if !r.routed {
		return body
	}
	for _, stub := range []string{"var stub = blockingStubWithDeadline();", "var stub = blockingStub;", "var stub = asyncStub;"} {
		body = strings.ReplaceAll(body, stub, strings.TrimSuffix(stub, ";")+".withOption(RouteTenant.CALL_OPTION, __routeTenant);")
	}
	return strings.ReplaceAll(body, "stub."+methodName+"(request", "stub."+methodName+"(__routedRequest")
}

// generateJavaGrpcClientMethod generates a Java method for the gRPC client wrapper.
func generateJavaGrpcClientMethod(svc *parser.ServiceInfo, method *parser.MethodInfo, inputType, outputType, inputValidator, outputValidator string, crossPkgOuterClasses map[string]string) string {
	return javaGrpcClientRoute(method).onStub(generateJavaGrpcClientMethodBody(svc, method, inputType, outputType, inputValidator, outputValidator, crossPkgOuterClasses), javaGrpcClientMethodName(method))
}

// javaGrpcClientMethodName is protoc's Java method name for an rpc: the first
// letter lowered only ("ExecuteDQL" -> "executeDQL"); a snake_case round-trip
// would mangle all-caps acronyms.
func javaGrpcClientMethodName(method *parser.MethodInfo) string {
	if method.Name == "" {
		return ""
	}
	return strings.ToLower(method.Name[:1]) + method.Name[1:]
}

func generateJavaGrpcClientMethodBody(svc *parser.ServiceInfo, method *parser.MethodInfo, inputType, outputType, inputValidator, outputValidator string, crossPkgOuterClasses map[string]string) string {
	methodName := javaGrpcClientMethodName(method)
	authRequired := javaGrpcClientAuthRequired(svc, method)
	emptyInput := method.FullInputType == "google.protobuf.Empty"
	emptyOutput := method.FullOutputType == "google.protobuf.Empty"
	inputValidation := ""
	if !emptyInput {
		inputValidation = javaW2SValidationStatement("request", inputValidator, "        ")
	}
	outputValidation := ""
	if !emptyOutput {
		outputValidation = javaW2SValidationStatement("response", outputValidator, "            ")
	}
	streamInputValidation := ""
	if !emptyInput {
		streamInputValidation = javaW2SValidationStatement("request", inputValidator, "            ")
	}
	streamOutputValidation := ""
	if !emptyOutput {
		streamOutputValidation = javaW2SValidationStatement("response", outputValidator, "                ")
	}
	// (spec.rpc).route_field: a tenant-routed rpc's call goes to the tenant its
	// request names. A unary or server-streaming call reads the field after
	// validation and refuses an empty/malformed one before any network call;
	// a client-streaming or bidi stream's tenant is fixed at open by an
	// explicit argument, and each message must name the same tenant.
	route := javaGrpcClientRoute(method)
	if route.routed && !method.ClientStreaming {
		inputValidation += route.fromRequest("        ", inputType)
	}

	if method.ClientStreaming && method.ServerStreaming {
		// Bidirectional streaming authenticates once on stream open. Message sends
		// can only validate payloads because no new auth metadata reaches the server
		// mid-stream.
		responseObserverSetup, responseObserverArg := javaGrpcResponseObserverWrapper(outputType, outputValidator)
		return fmt.Sprintf(`    /**
     * %s calls bidirectional streaming RPC.
     */
    public StreamObserver<%s> %s(%sStreamObserver<%s> responseObserver) {
%s	        var stub = asyncStub;
%s
%s
        StreamObserver<%s> delegate = stub.%s(%s);
        return new StreamObserver<%s>() {
            @Override public void onNext(%s request) {
%s%s                delegate.onNext(request);
            }
            @Override public void onError(Throwable t) {
                delegate.onError(t);
            }
            @Override public void onCompleted() {
                delegate.onCompleted();
            }
        };
    }
`, method.Name, inputType, methodName, route.streamParam(), outputType, route.streamOpen("        "), javaGrpcAuthBlock(authRequired, "        "), responseObserverSetup, inputType, methodName, responseObserverArg, inputType, inputType, streamInputValidation, route.streamMessage("                "))
	}

	if method.ServerStreaming && method.IsTier2SnapshotCollection() {
		// Tier-2 SNAPSHOT collection: server-streaming on the wire, but the client
		// seam returns a materialized List — drain the blocking-stub iterator.
		return fmt.Sprintf(`    /**
     * %s calls Tier-2 SNAPSHOT collection RPC (server streaming), returning a materialized list.
     */
    public java.util.List<%s> %s(%s request) {
        try {
%s
	            var stub = blockingStubWithDeadline();
%s
            java.util.Iterator<%s> it = stub.%s(request);
            java.util.List<%s> items = new java.util.ArrayList<>();
            while (it.hasNext()) {
                var response = it.next();
%s                items.add(response);
            }
            return items;
        } catch (StatusRuntimeException e) {
            throw ProtoException.fromGrpcError(e);
        }
    }
`, method.Name, outputType, methodName, inputType, inputValidation, javaGrpcAuthBlock(authRequired, "            "), outputType, methodName, outputType, streamOutputValidation)
	}

	if method.ServerStreaming && method.IsWatchCollection() {
		// WATCH collection: server-streaming envelope on the wire, surfaced as a
		// lazy AutoCloseable iterator. close() cancels the stream.
		return fmt.Sprintf(`    /**
     * %s calls WATCH collection RPC (server streaming), returning a lazy closeable iterator.
     */
    public CloseableIterator<%s> %s(%s request) {
%s
	        var stub = blockingStub;
%s
        final io.grpc.Context.CancellableContext __ctx = io.grpc.Context.current().withCancellation();
        final io.grpc.Context __prev = __ctx.attach();
        final java.util.Iterator<%s> __it;
        try {
            __it = stub.%s(request);
        } finally {
            __ctx.detach(__prev);
        }
        return new CloseableIterator<%s>() {
            @Override public boolean hasNext() {
                try {
                    return __it.hasNext();
                } catch (StatusRuntimeException e) {
                    throw ProtoException.fromGrpcError(e);
                }
            }
            @Override public %s next() {
                try {
                    var response = __it.next();
%s                    return response;
                } catch (StatusRuntimeException e) {
                    throw ProtoException.fromGrpcError(e);
                }
            }
            @Override public void close() {
                __ctx.cancel(null);
            }
        };
    }
`, method.Name, outputType, methodName, inputType, inputValidation, javaGrpcAuthBlock(authRequired, "        "), outputType, methodName, outputType, outputType, strings.ReplaceAll(streamOutputValidation, "                ", "                    "))
	}

	if method.ServerStreaming && method.IsTier3SnapshotCollection() {
		// Tier-3 SNAPSHOT cursor: server-streaming on the wire, surfaced as a lazy
		// AutoCloseable iterator. The call is bound to a CancellableContext; close()
		// cancels it (teardown on early exit / try-with-resources).
		return fmt.Sprintf(`    /**
     * %s calls Tier-3 SNAPSHOT cursor RPC (server streaming), returning a lazy closeable iterator.
     */
    public CloseableIterator<%s> %s(%s request) {
%s
	        var stub = blockingStub;
%s
        final io.grpc.Context.CancellableContext __ctx = io.grpc.Context.current().withCancellation();
        final io.grpc.Context __prev = __ctx.attach();
        final java.util.Iterator<%s> __it;
        try {
            __it = stub.%s(request);
        } finally {
            __ctx.detach(__prev);
        }
        return new CloseableIterator<%s>() {
            @Override public boolean hasNext() {
                try {
                    return __it.hasNext();
                } catch (StatusRuntimeException e) {
                    throw ProtoException.fromGrpcError(e);
                }
            }
            @Override public %s next() {
                try {
                    var response = __it.next();
%s                    return response;
                } catch (StatusRuntimeException e) {
                    throw ProtoException.fromGrpcError(e);
                }
            }
            @Override public void close() {
                __ctx.cancel(null);
            }
        };
    }
`, method.Name, outputType, methodName, inputType, inputValidation, javaGrpcAuthBlock(authRequired, "        "), outputType, methodName, outputType, outputType, strings.ReplaceAll(streamOutputValidation, "                ", "                    "))
	}

	if method.ServerStreaming {
		// Server streaming — inject auth on the async stub
		responseObserverSetup, responseObserverArg := javaGrpcResponseObserverWrapper(outputType, outputValidator)
		return fmt.Sprintf(`    /**
     * %s calls server streaming RPC.
     */
    public void %s(%s request, StreamObserver<%s> responseObserver) {
%s
	        var stub = asyncStub;
%s
%s
        stub.%s(request, %s);
    }
`, method.Name, methodName, inputType, outputType, inputValidation, javaGrpcAuthBlock(authRequired, "        "), responseObserverSetup, methodName, responseObserverArg)
	}

	if method.ClientStreaming {
		// Client streaming — inject auth on the async stub. Auth is STREAM-OPEN
		// scoped (one token in the headers interceptor, same as bidi — the pinned
		// contract): gRPC metadata cannot change mid-stream, so a per-send token
		// preflight would mint a token the server never sees while being able to
		// fail a legitimate send (PC-W-2).
		responseObserverSetup, responseObserverArg := javaGrpcResponseObserverWrapper(outputType, outputValidator)
		return fmt.Sprintf(`    /**
     * %s calls client streaming RPC.
     */
    public StreamObserver<%s> %s(%sStreamObserver<%s> responseObserver) {
%s	        var stub = asyncStub;
%s
%s
        StreamObserver<%s> delegate = stub.%s(%s);
        return new StreamObserver<%s>() {
            @Override public void onNext(%s request) {
%s%s                delegate.onNext(request);
            }
            @Override public void onError(Throwable t) {
                delegate.onError(t);
            }
            @Override public void onCompleted() {
                delegate.onCompleted();
            }
        };
    }
`, method.Name, inputType, methodName, route.streamParam(), outputType, route.streamOpen("        "), javaGrpcAuthBlock(authRequired, "        "), responseObserverSetup, inputType, methodName, responseObserverArg, inputType, inputType, streamInputValidation, route.streamMessage("                "))
	}

	if method.IsPageCollection() {
		// PAGE: unary on the wire. Two client seams — an explicit single-page call
		// ({method}Page -> PageResult{items, nextPageToken, total}) and an
		// auto-pager (the natural method name) returning a lazy Iterator that
		// follows next_page_token until exhausted. The auto-pager advances the
		// token on a request clone, so the caller's request is not mutated.
		itemType := javaWatchTypeRef(method.Resolved.PageItemType, outputType, crossPkgOuterClasses)
		itemsListGetter := "get" + strutil.ToPascalCase(method.Resolved.PageItemsField) + "List"
		totalExpr := "-1L"
		if method.Resolved.PageHasTotal {
			totalExpr = "response.getTotalCount()"
		}
		return fmt.Sprintf(`    /**
     * %sPage calls %s.%s and returns a single page: items, next_page_token
     * (empty on the last page), and total (-1 when the response carries no count).
     */
    public CollectionRuntime.PageResult<%s> %sPage(%s request) {
        try {
%s
            var response = unaryWithRetry(true, () -> {
                var stub = blockingStubWithDeadline();
%s
                return stub.%s(request);
            });
%s
            return new CollectionRuntime.PageResult<>(response.%s(), response.getNextPageToken(), %s);
        } catch (StatusRuntimeException e) {
            throw ProtoException.fromGrpcError(e);
        }
    }

    /**
     * %s calls %s.%s as an auto-pager: a lazy Iterator that follows
     * next_page_token until exhausted, yielding each item across pages. The
     * caller's request is not mutated (the token is advanced on a clone).
     */
    public java.util.Iterator<%s> %s(%s request) {
        return new java.util.Iterator<%s>() {
            private java.util.Iterator<%s> __buf = java.util.Collections.emptyIterator();
            private String __token = "";
            private boolean __done = false;
            private void __fill() {
                while (!__buf.hasNext() && !__done) {
                    %s __req = request.toBuilder().setPageToken(__token).build();
                    CollectionRuntime.PageResult<%s> __p = %sPage(__req);
                    __buf = __p.items.iterator();
                    if (__p.nextPageToken.isEmpty()) { __done = true; } else { __token = __p.nextPageToken; }
                }
            }
            @Override public boolean hasNext() { __fill(); return __buf.hasNext(); }
            @Override public %s next() { __fill(); return __buf.next(); }
        };
    }
`, method.Name, svc.Name, method.Name,
			itemType, methodName, inputType,
			inputValidation,
			javaGrpcAuthBlock(authRequired, "                "),
			methodName,
			outputValidation,
			itemsListGetter, totalExpr,
			method.Name, svc.Name, method.Name,
			itemType, methodName, inputType,
			itemType, itemType,
			inputType, itemType, methodName,
			itemType)
	}

	// Unary method — validate input/output, inject auth on the blocking stub.
	retrySafe := method.IsRetrySafeUnary()

	// When output is Empty, return void. When input is Empty, omit req param.
	if emptyOutput && emptyInput {
		return fmt.Sprintf(`    /**
     * %s calls unary RPC with error mapping.
     */
    public void %s() {
        try {
	            unaryWithRetryVoid(%t, () -> {
	                var stub = blockingStubWithDeadline();
	%s
	                stub.%s(com.google.protobuf.Empty.getDefaultInstance());
	            });
	        } catch (StatusRuntimeException e) {
            throw ProtoException.fromGrpcError(e);
        }
    }
`, method.Name, methodName, retrySafe, javaGrpcAuthBlock(authRequired, "            "), methodName)
	}
	if emptyOutput {
		return fmt.Sprintf(`    /**
     * %s calls unary RPC with error mapping.
     */
    public void %s(%s request) {
        try {
%s
	            unaryWithRetryVoid(%t, () -> {
	                var stub = blockingStubWithDeadline();
	%s
	                stub.%s(request);
	            });
	        } catch (StatusRuntimeException e) {
            throw ProtoException.fromGrpcError(e);
        }
    }
`, method.Name, methodName, inputType, inputValidation, retrySafe, javaGrpcAuthBlock(authRequired, "            "), methodName)
	}
	if emptyInput {
		return fmt.Sprintf(`    /**
     * %s calls unary RPC with error mapping.
     */
    public %s %s() {
        try {
	            var response = unaryWithRetry(%t, () -> {
	                var stub = blockingStubWithDeadline();
	%s
	                return stub.%s(com.google.protobuf.Empty.getDefaultInstance());
	            });
%s
	            return response;
	        } catch (StatusRuntimeException e) {
            throw ProtoException.fromGrpcError(e);
        }
    }
`, method.Name, outputType, methodName, retrySafe, javaGrpcAuthBlock(authRequired, "            "), methodName, outputValidation)
	}
	return fmt.Sprintf(`    /**
     * %s calls unary RPC with error mapping.
     */
    public %s %s(%s request) {
        try {
%s
	            var response = unaryWithRetry(%t, () -> {
	                var stub = blockingStubWithDeadline();
	%s
	                return stub.%s(request);
	            });
%s
	            return response;
	        } catch (StatusRuntimeException e) {
            throw ProtoException.fromGrpcError(e);
        }
    }
`, method.Name, outputType, methodName, inputType, inputValidation, retrySafe, javaGrpcAuthBlock(authRequired, "            "), methodName, outputValidation)
}

// grpcClientGroupEntryJava tracks a service for the group aggregator.
type grpcClientGroupEntryJava struct {
	FieldName       string
	MethodName      string
	ClassName       string
	TypeRef         string // simple name or FQN when there's a class-name collision
	ImportLine      string // "pkg.ClassName" to import, or "" when using FQN
	FullPackage     string
	TargetServiceID string // service_id for ServiceConnection routing (e.g. "opa")
	TargetParamName string // camelCase param name for the ChannelProvider (e.g. "opaChannel")
}

// grpcClientTargetJava tracks a unique target service for constructor params.
type grpcClientTargetJava struct {
	ServiceID string // e.g. "opa"
	ParamName string // camelCase constructor param name (e.g. "opaChannel")
	ConstName string // UPPER_SNAKE constant name (e.g. "OPA")
}

// targetConstName converts a service ID to an UPPER_SNAKE constant name.
func targetConstName(serviceID string) string {
	return strings.ToUpper(strings.ReplaceAll(serviceID, "-", "_"))
}

// targetParamName converts a service ID to a camelCase constructor param name.
func targetParamName(serviceID string) string {
	safe := strings.ReplaceAll(serviceID, "-", "_")
	parts := strings.Split(safe, "_")
	result := parts[0]
	for _, p := range parts[1:] {
		if len(p) > 0 {
			result += strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return result + "Channel"
}

func javaGrpcTargetEntries(config *tactype.Config) []tactype.GrpcEntry {
	switch config.GetSmPrefix() {
	case "c2sm":
		return config.GrpcC2SClients
	case "c2dm":
		return config.GrpcC2DClients
	case "w2sm":
		return config.GrpcW2SClients
	default:
		return config.GrpcS2SClients
	}
}

func javaGrpcEntryMatches(entry tactype.GrpcEntry, protoFile, packageName string) bool {
	if entry.ProtoPackage != "" {
		return entry.ProtoPackage == packageName
	}
	if entry.ProtoFile == protoFile {
		return true
	}
	return strings.TrimSuffix(filepath.Base(entry.ProtoFile), ".proto") == packageName
}

func javaResolveGrpcTarget(config *tactype.Config, protoFile, packageName, hostTag string) string {
	target := packageName
	if hostTag != "" {
		target = hostTag
	}
	for _, entry := range javaGrpcTargetEntries(config) {
		if javaGrpcEntryMatches(entry, protoFile, packageName) && entry.TargetService != "" {
			target = entry.TargetService
			break
		}
	}
	return target
}

func javaClientTargets(config *tactype.Config, servicesInfo []ServiceInfo) []grpcClientTargetJava {
	targetSeen := make(map[string]bool)
	var targets []grpcClientTargetJava
	for _, svc := range servicesInfo {
		targetServiceID := javaResolveGrpcTarget(config, svc.ProtoFile, svc.PackageName, svc.HostLabel)
		if targetSeen[targetServiceID] {
			continue
		}
		targetSeen[targetServiceID] = true
		targets = append(targets, grpcClientTargetJava{
			ServiceID: targetServiceID,
			ParamName: targetParamName(targetServiceID),
			ConstName: targetConstName(targetServiceID),
		})
	}
	return targets
}

// generateGrpcClientGroupAggregators creates GrpcClients.java at each group level.
func generateGrpcClientGroupAggregators(config *tactype.Config, wrappers []generatedGrpcClientJava) error {
	if len(wrappers) == 0 {
		return nil
	}

	groups := make(map[string][]generatedGrpcClientJava)
	for _, w := range wrappers {
		groups[w.ParentDir] = append(groups[w.ParentDir], w)
	}

	for group, groupWrappers := range groups {
		groupPackage := fmt.Sprintf("%s."+config.GetSmPrefix()+".internal.grpc.clients.%s", config.JavaPackageBase, group)

		// Count occurrences of each ClassName so we can detect collisions.
		classNameCount := make(map[string]int)
		for _, w := range groupWrappers {
			classNameCount[w.ClassName]++
		}

		var entries []grpcClientGroupEntryJava
		names := javaGrpcClientGroupNames(groupWrappers)
		for i, w := range groupWrappers {
			fieldName, methodName := names[i].FieldName, names[i].MethodName
			// Mesh routing target: use TargetService from the active client surface
			// when set. Virtual services route to their physical host.
			targetServiceID := javaResolveGrpcTarget(config, w.ProtoFile, w.PackageName, w.HostLabel)
			// When two services share the same simple class name we must use the fully-qualified
			// name in the generated Java to avoid import conflicts and ambiguity.
			typeRef := w.ClassName
			importLine := w.FullPackage + "." + w.ClassName
			if classNameCount[w.ClassName] > 1 {
				typeRef = w.FullPackage + "." + w.ClassName
				importLine = ""
			}
			entries = append(entries, grpcClientGroupEntryJava{
				FieldName:       fieldName,
				MethodName:      methodName,
				ClassName:       w.ClassName,
				TypeRef:         typeRef,
				ImportLine:      importLine,
				FullPackage:     w.FullPackage,
				TargetServiceID: targetServiceID,
				TargetParamName: targetParamName(targetServiceID),
			})
		}

		// Collect unique target services for this group's constructor params.
		targetSeen := make(map[string]bool)
		var uniqueTargets []grpcClientTargetJava
		for _, e := range entries {
			if !targetSeen[e.TargetServiceID] {
				targetSeen[e.TargetServiceID] = true
				uniqueTargets = append(uniqueTargets, grpcClientTargetJava{
					ServiceID: e.TargetServiceID,
					ParamName: e.TargetParamName,
					ConstName: targetConstName(e.TargetServiceID),
				})
			}
		}

		data := struct {
			Header                  string
			Package                 string
			ServiceConnectionImport string
			Entries                 []grpcClientGroupEntryJava
			UniqueTargets           []grpcClientTargetJava
		}{
			Header:                  header.GeneratedHeader(consts.LangJava, "grpcclients/"+group),
			Package:                 groupPackage,
			ServiceConnectionImport: config.JavaPackageBase + ".chassis",
			Entries:                 entries,
			UniqueTargets:           uniqueTargets,
		}

		tmplStr, err := loadTemplate("grpcclient_group.java.tmpl")
		if err != nil {
			return fmt.Errorf("failed to load grpcclient group template: %w", err)
		}
		tmpl, err := template.New("gcgroup").Parse(tmplStr)
		if err != nil {
			return fmt.Errorf("failed to parse grpcclient group template: %w", err)
		}

		packagePath := strings.ReplaceAll(groupPackage, ".", string(filepath.Separator))
		outputDir := filepath.Join(config.OutputDir, "src", "main", "java", packagePath)
		if err := os.MkdirAll(outputDir, 0755); err != nil {
			return fmt.Errorf("failed to create group directory: %w", err)
		}

		outputPath := filepath.Join(outputDir, "GrpcClients.java")
		file, err := os.Create(outputPath)
		if err != nil {
			return fmt.Errorf("failed to create GrpcClients.java: %w", err)
		}
		defer file.Close()

		if err := tmpl.Execute(file, data); err != nil {
			return fmt.Errorf("failed to execute grpcclient group template: %w", err)
		}

		zap.L().Info("Generated group GrpcClients.java", zap.String("group", group), zap.String("path", outputPath))
	}

	return nil
}

// javaGrpcClientGroups groups the clients by their group (ParentDir), in the
// order the aggregators see them.
func javaGrpcClientGroups(wrappers []generatedGrpcClientJava) [][]generatedGrpcClientJava {
	index := map[string]int{}
	var groups [][]generatedGrpcClientJava
	for _, w := range wrappers {
		i, ok := index[w.ParentDir]
		if !ok {
			i = len(groups)
			index[w.ParentDir] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], w)
	}
	return groups
}

// grpcClientNamesJava is a client's field and accessor in its group's GrpcClients.
type grpcClientNamesJava struct {
	FieldName  string
	MethodName string
}

// javaGrpcClientGroupNames names each client of one group in its
// GrpcClients.java, in order: the group aggregator declares them, and the
// advisor's adapter (tacplus#909) calls the accessor.
func javaGrpcClientGroupNames(groupWrappers []generatedGrpcClientJava) []grpcClientNamesJava {
	// Count occurrences of each ClassName so we can detect collisions.
	classNameCount := make(map[string]int)
	for _, w := range groupWrappers {
		classNameCount[w.ClassName]++
	}
	names := make([]grpcClientNamesJava, 0, len(groupWrappers))
	seen := make(map[string]bool)
	seenFields := make(map[string]bool)
	for _, w := range groupWrappers {
		fieldName := strings.ToLower(w.ClassName[:1]) + w.ClassName[1:]
		// When multiple services share the same ClassName (e.g., both hotdb and colddb
		// expose a "Query" service → both generate "QueryGrpcClient"), prefix the field
		// name with the package name to avoid duplicate field declarations.
		if classNameCount[w.ClassName] > 1 || seenFields[fieldName] {
			fieldName = w.PackageName + strings.ToUpper(fieldName[:1]) + fieldName[1:]
		}
		seenFields[fieldName] = true
		// Derive method name from service name (strip "Service" suffix, lowercase first letter)
		// to avoid duplicates when multiple services share the same package name
		// (e.g., BaseballService → baseball(), BaseballStateService → baseballState())
		methodName := javaGrpcClientAccessorName(w.ServiceName)
		// When there's a class-name collision, prefix method name with package too.
		if classNameCount[w.ClassName] > 1 {
			methodName = w.PackageName + strings.ToUpper(methodName[:1]) + methodName[1:]
		}
		// Fall back to field name if there's still a collision
		if seen[methodName] {
			methodName = fieldName
		}
		seen[methodName] = true
		names = append(names, grpcClientNamesJava{FieldName: fieldName, MethodName: methodName})
	}
	return names
}

// javaGrpcClientGroupMethodName is a group's accessor in the root GrpcClients.
func javaGrpcClientGroupMethodName(group string) string {
	return strutil.ToLowerCamelCase(strings.ReplaceAll(group, "-", "_"))
}

// grpcClientRootGroupJava tracks a group for the root aggregator.
type grpcClientRootGroupJava struct {
	Name          string
	MethodName    string
	GroupPackage  string
	UniqueTargets []grpcClientTargetJava // targets this group needs forwarded
}

// generateGrpcClientRootAggregator creates the root GrpcClients.java aggregator.
func generateGrpcClientRootAggregator(config *tactype.Config, wrappers []generatedGrpcClientJava) error {
	if len(wrappers) == 0 {
		return nil
	}

	rootPackage := config.JavaPackageBase + "." + config.GetSmPrefix() + ".internal.grpc.clients"

	// Collect all unique targets across all groups, and per-group targets.
	allTargetSeen := make(map[string]bool)
	var allUniqueTargets []grpcClientTargetJava

	// Group wrappers by ParentDir to collect per-group targets.
	groupWrapperMap := make(map[string][]generatedGrpcClientJava)
	for _, w := range wrappers {
		groupWrapperMap[w.ParentDir] = append(groupWrapperMap[w.ParentDir], w)
	}

	seen := make(map[string]bool)
	var groups []grpcClientRootGroupJava
	for _, w := range wrappers {
		if seen[w.ParentDir] {
			continue
		}
		seen[w.ParentDir] = true

		// Compute unique targets for this group.
		targetSeen := make(map[string]bool)
		var groupTargets []grpcClientTargetJava
		for _, gw := range groupWrapperMap[w.ParentDir] {
			targetServiceID := javaResolveGrpcTarget(config, gw.ProtoFile, gw.PackageName, gw.HostLabel)
			if !targetSeen[targetServiceID] {
				targetSeen[targetServiceID] = true
				t := grpcClientTargetJava{
					ServiceID: targetServiceID,
					ParamName: targetParamName(targetServiceID),
					ConstName: targetConstName(targetServiceID),
				}
				groupTargets = append(groupTargets, t)
				if !allTargetSeen[targetServiceID] {
					allTargetSeen[targetServiceID] = true
					allUniqueTargets = append(allUniqueTargets, t)
				}
			}
		}

		groups = append(groups, grpcClientRootGroupJava{
			Name:          w.ParentDir,
			MethodName:    javaGrpcClientGroupMethodName(w.ParentDir),
			GroupPackage:  fmt.Sprintf("%s."+config.GetSmPrefix()+".internal.grpc.clients.%s", config.JavaPackageBase, w.ParentDir),
			UniqueTargets: groupTargets,
		})
	}

	data := struct {
		Header                  string
		Package                 string
		ServiceConnectionImport string
		Groups                  []grpcClientRootGroupJava
		UniqueTargets           []grpcClientTargetJava
	}{
		Header:                  header.GeneratedHeader(consts.LangJava, "grpcclients"),
		Package:                 rootPackage,
		ServiceConnectionImport: config.JavaPackageBase + ".chassis",
		Groups:                  groups,
		UniqueTargets:           allUniqueTargets,
	}

	tmplStr, err := loadTemplate("grpcclient_root.java.tmpl")
	if err != nil {
		return fmt.Errorf("failed to load grpcclient root template: %w", err)
	}
	tmpl, err := template.New("gcroot").Parse(tmplStr)
	if err != nil {
		return fmt.Errorf("failed to parse grpcclient root template: %w", err)
	}

	packagePath := strings.ReplaceAll(rootPackage, ".", string(filepath.Separator))
	outputDir := filepath.Join(config.OutputDir, "src", "main", "java", packagePath)
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("failed to create grpcclients directory: %w", err)
	}

	outputPath := filepath.Join(outputDir, "GrpcClients.java")
	file, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("failed to create root GrpcClients.java: %w", err)
	}
	defer file.Close()

	if err := tmpl.Execute(file, data); err != nil {
		return fmt.Errorf("failed to execute grpcclient root template: %w", err)
	}

	zap.L().Info("Generated root GrpcClients.java", zap.String("path", outputPath))
	return nil
}
