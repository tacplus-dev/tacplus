// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
)

func javaBudgetLanesConfig(t *testing.T, metered string) (*tactype.Config, string) {
	t.Helper()
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	protoDir := filepath.Join(t.TempDir(), "proto")
	specProto, err := os.ReadFile("../../../proto/sys/spec.proto")
	if err != nil {
		t.Fatal(err)
	}
	for rel, text := range map[string]string{
		"sys/spec.proto": string(specProto),
		"services/llmproxy.proto": `syntax = "proto3";
package llmproxy;
import "sys/spec.proto";
option (spec.service) = {name: "llmproxy"};
message Usage { int64 cost_micro_usd = 3; }
message Cost { Usage usage = 1; }
message TurnRequest { string prompt = 1; }
message TurnResponse { string text = 1; Cost cost = 2; int64 flat = 3; }
service LlmProxy {
  option (spec.service_s2s) = {};
  rpc GenerateSessionTurn(TurnRequest) returns (TurnResponse) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_SERVICE, auth_services: ["*"]};
  }
  rpc Balances(TurnRequest) returns (TurnResponse) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_SERVICE, auth_services: ["*"]};
  }
}
`,
		"services/owner.proto": `syntax = "proto3";
package owner;
import "sys/spec.proto";
option (spec.service) = {name: "owner"};
option (spec.grpc_s2s_client) = {service: "llmproxy.LlmProxy"};
option (spec.budget_lanes) = {lanes: "SpendLane" ` + metered + `};
enum SpendLane {
  SPEND_LANE_UNSPECIFIED = 0;
  SPEND_LANE_DAY_JOB = 1;
  SPEND_LANE_PERSONAL = 2;
}
message Config {
  option (spec.grpc_config) = {service_name: "owner"};
  int64 day_job_micro_usd_per_day = 1 [(spec.budget_lane_limit) = "SPEND_LANE_DAY_JOB"];
  int64 personal_micro_usd_per_day = 2 [(spec.budget_lane_limit) = "SPEND_LANE_PERSONAL"];
}
`,
	} {
		path := filepath.Join(protoDir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return &tactype.Config{
		OutputDir:       filepath.Join(t.TempDir(), "model"),
		JavaPackageBase: "example.owner.model",
		SmPrefix:        "s2sm",
		SelfPackage:     "owner",
		Language:        "java",
	}, protoDir
}

// The meter names the lanes and their limit getters, and meters each rpc with
// the client's method, charging the cost along the declared path; it throws
// the generated ProtoException.
func TestJavaBudgetLanesMeterIsGeneratedFromThePlan(t *testing.T) {
	config, protoDir := javaBudgetLanesConfig(t, `metered: {rpc: "llmproxy.LlmProxy.GenerateSessionTurn", cost: "cost.usage.cost_micro_usd"}`)
	if err := generateJavaBudgetLanes(config, protoDir); err != nil {
		t.Fatalf("generateJavaBudgetLanes: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(config.OutputDir, "src", "main", "java", "example", "owner", "model", "budgetlanes", "Meter.java"))
	if err != nil {
		t.Fatal(err)
	}
	meter := string(data)
	for _, want := range []string{
		"package example.owner.model.budgetlanes;",
		"import example.owner.model.types.sys.errors.ProtoException;",
		"case SPEND_LANE_DAY_JOB:\n                return cfg.getDayJobMicroUsdPerDay();",
		"case SPEND_LANE_PERSONAL:\n                return cfg.getPersonalMicroUsdPerDay();",
		"public example.owner.model.types.services.llmproxy.Llmproxy.TurnResponse generateSessionTurn(example.owner.model.types.services.owner.Owner.SpendLane lane, example.owner.model.types.services.llmproxy.Llmproxy.TurnRequest request, Call<",
		"chargeOn(day, lane, response.getCost().getUsage().getCostMicroUsd());",
		"ProtoException.RESOURCE_EXHAUSTED",
	} {
		if !strings.Contains(meter, want) {
			t.Errorf("the meter lacks %q", want)
		}
	}
}

// An rpc named as the Meter's own method cannot be metered under its name.
func TestJavaBudgetLanesRefusesAnRpcNamedAsTheMetersOwn(t *testing.T) {
	config, protoDir := javaBudgetLanesConfig(t, `metered: {rpc: "llmproxy.LlmProxy.Balances", cost: "flat"}`)
	err := generateJavaBudgetLanes(config, protoDir)
	if err == nil || !strings.Contains(err.Error(), "named as the Meter's own balances") {
		t.Fatalf("err = %v", err)
	}
}
