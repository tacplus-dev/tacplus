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

const rustBudgetLanesDependency = `syntax = "proto3";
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
  rpc Charge(TurnRequest) returns (TurnResponse) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_SERVICE, auth_services: ["*"]};
  }
}
`

func rustBudgetLanesOwner(metered string) string {
	return `syntax = "proto3";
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
`
}

func rustBudgetLanesConfig(t *testing.T, metered string) *tactype.Config {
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
		"sys/spec.proto":          string(specProto),
		"services/llmproxy.proto": rustBudgetLanesDependency,
		"services/owner.proto":    rustBudgetLanesOwner(metered),
	} {
		path := filepath.Join(protoDir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	outDir := filepath.Join(t.TempDir(), "model")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "lib.rs"), []byte("pub mod s2sm;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &tactype.Config{
		OutputDir:         outDir,
		AnnotatedProtoDir: protoDir,
		CrateBasePath:     "owner-model",
		SelfPackage:       "owner",
		Language:          "rust",
	}
}

// The meter names the lanes by prost's variants and their limit fields, and
// meters each rpc through a closure, charging the cost along the declared
// path (each message an Option); lib.rs declares the module.
func TestRustBudgetLanesMeterIsGeneratedFromThePlan(t *testing.T) {
	config := rustBudgetLanesConfig(t, `metered: {rpc: "llmproxy.LlmProxy.GenerateSessionTurn", cost: "cost.usage.cost_micro_usd"}`)
	if err := generateRustBudgetLanes(config); err != nil {
		t.Fatalf("generateRustBudgetLanes: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(config.OutputDir, "budget_lanes.rs"))
	if err != nil {
		t.Fatal(err)
	}
	meter := string(data)
	for _, want := range []string{
		"use crate::types::services::owner as owner;",
		"use crate::types::services::llmproxy as llmproxy_types;",
		"pub type Lane = owner::SpendLane;",
		"Lane::DayJob => Some(cfg.day_job_micro_usd_per_day),",
		"Lane::Personal => Some(cfg.personal_micro_usd_per_day),",
		"pub async fn generate_session_turn<F, Fut>(&self, lane: Lane, request: llmproxy_types::TurnRequest, call: F) -> Result<llmproxy_types::TurnResponse, tonic::Status>",
		"self.charge_on(day, lane, response.cost.as_ref().and_then(|m| m.usage.as_ref()).map(|m| m.cost_micro_usd).unwrap_or(0))?;",
		"tonic::Status::resource_exhausted(",
	} {
		if !strings.Contains(meter, want) {
			t.Errorf("the meter lacks %q", want)
		}
	}
	lib, err := os.ReadFile(filepath.Join(config.OutputDir, "lib.rs"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(lib), "pub mod budget_lanes;\n") {
		t.Errorf("lib.rs does not declare budget_lanes:\n%s", lib)
	}
}

func TestRustBudgetLanesCostOfATopLevelField(t *testing.T) {
	if got, want := rustCostExpr([]string{"flat"}), "response.flat"; got != want {
		t.Fatalf("rustCostExpr = %q, want %q", got, want)
	}
	if got, want := rustCostExpr([]string{"usage", "type"}), "response.usage.as_ref().map(|m| m.r#type).unwrap_or(0)"; got != want {
		t.Fatalf("rustCostExpr = %q, want %q", got, want)
	}
}

// An rpc named as the Meter's own method cannot be metered under its name.
func TestRustBudgetLanesRefusesAnRpcNamedAsTheMetersOwn(t *testing.T) {
	config := rustBudgetLanesConfig(t, `metered: {rpc: "llmproxy.LlmProxy.Charge", cost: "flat"}`)
	err := generateRustBudgetLanes(config)
	if err == nil || !strings.Contains(err.Error(), "named as the Meter's own charge") {
		t.Fatalf("err = %v", err)
	}
}
