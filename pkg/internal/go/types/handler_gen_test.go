// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/boundaries"
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
)

func TestGoServiceManagerTracePublisherImports(t *testing.T) {
	if _, err := tactype.ResolveProtocBinary(); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	spec, err := os.ReadFile("../../../proto/sys/spec.proto")
	if err != nil {
		t.Fatal(err)
	}
	const actor = "services/echo.proto"
	for name, src := range map[string]string{
		"sys/spec.proto": string(spec),
		"sys/trace.proto": `syntax = "proto3";
package trace;
message TraceEvent { string trace_id = 1; }`,
		"sys/servicehealth.proto": `syntax = "proto3";
package servicehealth;
import "sys/spec.proto";
message ServiceHealth { option (spec.service_state) = {label: ["kernel"]}; }`,
		"services/eventbus.proto": `syntax = "proto3";
package eventbus;
import "sys/spec.proto";
import "sys/trace.proto";
service EventBusTypedService { option (spec.service_s2s) = {label: "eventbus"}; }
message TraceEventBus {
  option (spec.service_event) = {label: "eventbus"};
  trace.TraceEvent trace_events = 1 [(spec.topic) = true];
}`,
		actor: `syntax = "proto3";
package echo;
import "sys/spec.proto";
message Config {
  option (spec.event_publish) = {topic_ref: "eventbus.TraceEventBus.trace_events" method_s2s: {auth_services: ["echo"]}};
}
service EchoService { option (spec.service_s2s) = {label: "echo"}; }`,
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &tactype.Config{
		ModuleBasePath: "example.com/echo/tacplus", SelfPackage: "echo",
		FlatProtoDir: dir, AnnotatedProtoDir: dir, OutputDir: t.TempDir(),
		GrpcServers: []tactype.GrpcEntry{{ProtoFile: actor, ServiceName: "EchoService"}},
		States:      []tactype.StateEntry{{ProtoFile: "sys/servicehealth.proto", MessageName: "ServiceHealth", IsHealthState: true}},
	}
	svcs := []ServiceInfo{{ProtoFile: actor, PackageName: "echo", ServiceName: "EchoService", ParentDir: "services", IsS2S: true, Config: cfg}}
	if err := generateServiceManager(cfg, svcs, nil, true); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cfg.OutputDir, "s2sm", "s2sm.go")
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	file, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range []string{"trace", "grpcconfig"} {
		want := cfg.ModuleBasePath + "/types/sys/" + pkg
		count := 0
		for _, imp := range file.Imports {
			if imp.Path.Value == strconv.Quote(want) {
				count++
			}
		}
		if count != 1 {
			t.Errorf("s2sm.go imports %q %d times, want 1", want, count)
		}
	}
	for _, want := range []string{"tracePublishLoop(taskCtx,", "case traceCh <- event:", "wrapperEcho.SetTracePublisher(tracePublish)", "CreateEventbusTraceEventBusTraceEventsPublisher()"} {
		if !bytes.Contains(src, []byte(want)) {
			t.Errorf("s2sm.go missing %q", want)
		}
	}
}

func TestBuildServiceManagerDataDisambiguatesWrapperAliases(t *testing.T) {
	cfg := &tactype.Config{
		ModuleBasePath: "example.com/project/tacplus",
	}
	services := []ServiceInfo{
		{
			ProtoFile:   "contract/contract.proto",
			PackageName: "contractclient",
			ServiceName: "ContractApi",
			ParentDir:   "contract",
			Config:      cfg,
		},
		{
			ProtoFile:   "services/contractaudit.proto",
			PackageName: "contractclient",
			ServiceName: "ContractAuditApi",
			ParentDir:   "services",
			Config:      cfg,
		},
	}

	data, err := buildServiceManagerData(cfg, services, nil)
	if err != nil {
		t.Fatalf("buildServiceManagerData: %v", err)
	}
	if len(data.WrapperImports) != 2 {
		t.Fatalf("wrapper imports = %d, want 2: %#v", len(data.WrapperImports), data.WrapperImports)
	}

	aliases := map[string]string{}
	for _, imp := range data.WrapperImports {
		aliases[imp.ImportPath] = imp.Alias
	}
	if aliases["example.com/project/tacplus/s2sm/grpc/servers/contract/contractclient"] != "contract_contractclient_fe" {
		t.Fatalf("contract wrapper alias = %q", aliases["example.com/project/tacplus/s2sm/grpc/servers/contract/contractclient"])
	}
	if aliases["example.com/project/tacplus/s2sm/grpc/servers/services/contractclient"] != "services_contractclient_fe" {
		t.Fatalf("services wrapper alias = %q", aliases["example.com/project/tacplus/s2sm/grpc/servers/services/contractclient"])
	}
}

func TestGoPublisherTypeImportsDisambiguatesDifferentPath(t *testing.T) {
	const path = "example.com/project/types/services/trace"
	publishers := []PublisherTemplateEntry{{TypePkgAlias: "trace_pb", TypePkgImport: path}}
	existing := []WrapperImport{{Alias: "trace_pb", ImportPath: "example.com/project/types/sys/trace"}}
	imports := goPublisherTypeImports(publishers, nil, existing)
	if len(imports) != 1 || imports[0].ImportPath != path || imports[0].Alias == "trace_pb" || imports[0].Alias == "" {
		t.Fatalf("expected a distinct alias for %s, got %+v", path, imports)
	}
	if publishers[0].TypePkgAlias != imports[0].Alias {
		t.Errorf("publisher uses %q, import uses %q", publishers[0].TypePkgAlias, imports[0].Alias)
	}
}

func TestGoPublisherEntryUsesDeclaredBrokerPath(t *testing.T) {
	cfg := &tactype.Config{
		ModuleBasePath: "example.com/project/tacplus",
		SelfPackage:    "contractfixtures",
	}
	entry := goPublisherEntryFromData(cfg, boundaries.EventPublisherData{
		TopicRef:          "contractfixtures.FixtureState.events",
		BrokerLabel:       "contractfixtures",
		EventTypeFQN:      "contractfixtures.FixtureEvent",
		EventTypeName:     "FixtureEvent",
		RPCStem:           "ContractfixturesFixtureStateEvents",
		PublishStreamName: "PublishContractfixturesFixtureStateEvents",
		PublishPath:       "/contractfixtures.EventBusTypedService/PublishContractfixturesFixtureStateEvents",
	}, map[string]string{"contractfixtures": "services"})

	if entry.MethodName != "CreateContractfixturesFixtureStateEventsPublisher" {
		t.Fatalf("MethodName = %q", entry.MethodName)
	}
	if entry.TargetService != "contractfixtures" {
		t.Fatalf("TargetService = %q", entry.TargetService)
	}
	if entry.PublishPath != "/contractfixtures.EventBusTypedService/PublishContractfixturesFixtureStateEvents" {
		t.Fatalf("PublishPath = %q", entry.PublishPath)
	}
	if entry.TypePkgAlias != "contractfixtures_pb" {
		t.Fatalf("TypePkgAlias = %q", entry.TypePkgAlias)
	}
	if entry.TypePkgImport != "example.com/project/tacplus/types/services/contractfixtures" {
		t.Fatalf("TypePkgImport = %q", entry.TypePkgImport)
	}
}
