// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package proto

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
)

func TestDeploymentConfigSecurityPolicies(t *testing.T) {
	owner := ownerStateImportProto + `
message FleetConfig {
  option (spec.grpc_config) = {service_name: "owner"};
}
message OwnerConfigState {
  option (spec.service_state) = {export: true};
  FleetConfig config = 1;
}
message Identity {
  option (spec.service_state) = {export: true};
  OwnerRecord runtime_keys = 1;
  string fqdn = 2 [(spec.deployment_config) = true];
}
`
	consumer := `syntax = "proto3";
package consumer;
import "sys/spec.proto";
option (spec.state_imports) = {source: "owner.OwnerConfigState"};
option (spec.state_imports) = {source: "owner.Identity"};
`
	dir := prepareStateImportFixtureWithOwner(t, owner, consumer)
	policies, err := ComputeSecurityPolicies(dir)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("computed", func(t *testing.T) {
		for _, name := range []string{"OwnerConfigState", "Identity", "OwnerState"} {
			policyByName(t, policies, name)
		}
		for _, p := range policies {
			switch p.Name {
			case "OwnerConfigState", "Identity":
				if p.RW == nil || len(p.RW) != 0 {
					t.Errorf("%s rw = %#v, want []string{}", p.Name, p.RW)
				}
				assertStrings(t, p.RO, []string{"service:owner", "service:consumer"}, p.Name+" ro")
			case "OwnerState":
				assertStrings(t, p.RW, []string{"service:owner"}, p.Name+" rw")
				assertStrings(t, p.RO, []string{"service:owner"}, p.Name+" ro")
			default:
				t.Errorf("unexpected policy for %s.%s", p.Package, p.Name)
			}
		}
	})
	t.Run("codegen-config.json", func(t *testing.T) {
		out := t.TempDir()
		if err := WriteCodegenConfig(out, "", "", nil, policies, nil, nil); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(out, "proto-annotated", "codegen-config.json"))
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			SecurityPolicies []struct {
				Name string          `json:"name"`
				RW   json.RawMessage `json:"rw"`
			} `json:"securityPolicies"`
		}
		if err := json.Unmarshal(data, &cfg); err != nil {
			t.Fatal(err)
		}
		writes := make(map[string]string)
		for _, p := range cfg.SecurityPolicies {
			writes[p.Name] = string(p.RW)
		}
		for _, root := range []string{"OwnerConfigState", "Identity"} {
			if got := writes[root]; got != "[]" {
				t.Errorf("%s JSON rw = %q, want []", root, got)
			}
		}
	})
}

func TestValidateDeploymentConfig(t *testing.T) {
	const state = `option (spec.service_state) = {};`
	const marked = `string fqdn = 1 [(spec.deployment_config) = true];`
	for _, tc := range []struct {
		name, fields, message, reason string
	}{
		{"instance keyed", state + marked + `repeated OwnerRecord members = 2 [(spec.instance_keyed) = true];`, "owner.Settings", "instance_keyed"},
		{"disable auth", state + `option (spec.disable_auth_message) = true; Config config = 1;`, "owner.Settings", "disable_auth_message"},
		{"boundary callers", state + marked + `OwnerRecord job = 2 [(spec.command) = true, (spec.boundary_callers) = "peer"];`, "owner.Settings", "boundary_callers"},
		{"non-root", marked, "owner.Settings", "service_state"},
		{"nested non-root", state + `message Inner {` + marked + `}`, "owner.Settings.Inner", "service_state"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := prepareStateImportFixtureWithOwner(t, ownerStateImportProto+`
message Config { option (spec.grpc_config) = {service_name: "owner"}; }
message Settings {`+tc.fields+`}`, consumerStateImportProto)
			err := ValidateStateConsistency(dir)
			if err == nil || !strings.Contains(err.Error(), tc.message) || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("ValidateStateConsistency = %v, want %s and %s", err, tc.message, tc.reason)
			}
		})
	}
}

func TestServiceConfigStateDeploymentConfigMark(t *testing.T) {
	dir := prepareStateImportFixture(t, consumerStateImportProto)
	dp, err := parser.NewDescriptorParser(dir)
	if err != nil {
		t.Fatal(err)
	}
	fd, err := dp.GetFileDescriptor("sys/grpcconfig.proto")
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range fd.Messages {
		if fd.Package == "grpcconfig" && msg.Name == "ServiceConfigState" {
			for _, field := range msg.Fields {
				if field.Name == "config" && field.Annotations["deployment_config"].BoolValue {
					return
				}
			}
		}
	}
	t.Fatal("grpcconfig.ServiceConfigState.config must carry (spec.deployment_config) = true")
}

func TestDeploymentConfigWriteRPCIndex(t *testing.T) {
	dir := pinConfigTree(t)
	writeProto(t, dir, "services/manual.proto", `syntax = "proto3";
package manual;
import "sys/spec.proto";
message Entry { string key = 1 [(spec.indexed) = true]; }
message Settings {
  option (spec.service_state) = {name: "Fleet"};
  string region = 1 [(spec.deployment_config) = true];
  Entry config = 2;
  repeated Entry entries = 3;
}
message Ordinary {
  option (spec.service_state) = {};
  Entry config = 1;
}
`)
	if _, err := InjectGrpcConfigState(dir, dir, dir); err != nil {
		t.Fatal(err)
	}
	if err := AppendStateServiceToProtos(dir, dir); err != nil {
		t.Fatal(err)
	}
	dp, err := parser.NewDescriptorParser(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := dp.GetAllFiles()
	// Include future shapes: an annotated collection read, an unknown verb,
	// and a known read verb with the wrong cardinality.
	for i := range files["services/manual.proto"].Services {
		svc := &files["services/manual.proto"].Services[i]
		if svc.Name == "FleetStateService" {
			svc.Methods = append(svc.Methods,
				parser.MethodDescriptor{Name: "ListEntries", Collection: &parser.CollectionDescriptor{Mode: "PAGE"}},
				parser.MethodDescriptor{Name: "SubscribeConfig", ServerStreaming: true},
				parser.MethodDescriptor{Name: "UnrecognizedConfig"},
				parser.MethodDescriptor{Name: "GetMalformed", ClientStreaming: true})
		}
	}
	index, err := DeploymentConfigWriteRPCIndex(files)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		service         string
		denied, allowed []string
	}{
		{"keeper.KeeperConfigStateService", []string{"SetConfig"}, []string{"GetConfig", "WatchConfig"}},
		{"manual.FleetStateService", []string{"SetConfig", "PutEntries", "SetEntries", "RemoveEntries", "DeleteEntries", "ClearEntries", "PutIfAbsentEntries",
			"ContainsKeyEntries", "KeySetEntries", "SizeEntries", "QueryEntries", "UnrecognizedConfig", "GetMalformed"},
			[]string{"GetConfig", "WatchConfig", "GetEntries", "GetAllEntries", "WatchEntries", "WatchQueryEntries", "ListEntries", "SubscribeConfig"}},
		{"manual.OrdinaryStateService", nil, []string{"SetConfig", "GetConfig", "WatchConfig"}},
	} {
		for _, method := range tc.denied {
			if !index[tc.service+"/"+method] {
				t.Errorf("missing write refusal for %s/%s", tc.service, method)
			}
		}
		for _, method := range tc.allowed {
			if index[tc.service+"/"+method] {
				t.Errorf("unexpected write refusal for %s/%s", tc.service, method)
			}
		}
	}
}
