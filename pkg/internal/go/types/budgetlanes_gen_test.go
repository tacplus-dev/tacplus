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

// goBudgetLanesProtos is a service, owner, that spends through llmproxy and
// declares two lanes; metered names its metered rpcs.
func goBudgetLanesProtos(metered string) map[string]string {
	return map[string]string{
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
  rpc Check(TurnRequest) returns (TurnResponse) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_SERVICE, auth_services: ["*"]};
  }
}
`,
		"svc/owner.proto": `syntax = "proto3";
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
	}
}

func goBudgetLanesConfig(t *testing.T, protos map[string]string) *tactype.Config {
	t.Helper()
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	protoDir := filepath.Join(t.TempDir(), "proto")
	specProto, err := os.ReadFile("../../../proto/sys/spec.proto")
	if err != nil {
		t.Fatal(err)
	}
	protos["sys/spec.proto"] = string(specProto)
	for rel, text := range protos {
		path := filepath.Join(protoDir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return &tactype.Config{
		OutputDir:         filepath.Join(t.TempDir(), "model"),
		AnnotatedProtoDir: protoDir,
		ModuleBasePath:    "example.com/owner/model",
		SelfPackage:       "owner",
		Language:          "go",
	}
}

// The meter names the lanes and their limit getters, and meters each rpc with
// the client's method, charging the cost its response reports along the
// declared path.
func TestGoBudgetLanesMeterIsGeneratedFromThePlan(t *testing.T) {
	config := goBudgetLanesConfig(t, goBudgetLanesProtos(`metered: {rpc: "llmproxy.LlmProxy.GenerateSessionTurn", cost: "cost.usage.cost_micro_usd"}`))
	if err := generateGoBudgetLanes(config); err != nil {
		t.Fatalf("generateGoBudgetLanes: %v", err)
	}
	meter := readGoGenerated(t, filepath.Join(config.OutputDir, "budgetlanes", "budgetlanes.go"))
	for _, want := range []string{
		"package budgetlanes\n",
		`self "example.com/owner/model/types/svc/owner"`,
		`llmproxy_types "example.com/owner/model/types/services/llmproxy"`,
		"type Lane = self.SpendLane",
		"case self.SpendLane_SPEND_LANE_DAY_JOB:\n\t\treturn cfg.GetDayJobMicroUsdPerDay(), true",
		"case self.SpendLane_SPEND_LANE_PERSONAL:\n\t\treturn cfg.GetPersonalMicroUsdPerDay(), true",
		"func (m *Meter) GenerateSessionTurn(ctx context.Context, lane Lane, req *llmproxy_types.TurnRequest, call func(context.Context, *llmproxy_types.TurnRequest, ...grpc.CallOption) (*llmproxy_types.TurnResponse, error), opts ...grpc.CallOption) (*llmproxy_types.TurnResponse, error) {",
		"m.charge(day, lane, resp.GetCost().GetUsage().GetCostMicroUsd())",
		"codes.ResourceExhausted",
	} {
		if !strings.Contains(meter, want) {
			t.Errorf("the meter lacks %q", want)
		}
	}
	if strings.Contains(meter, "SPEND_LANE_UNSPECIFIED") {
		t.Error("the zero value is metered as a lane")
	}
}

// A service with no lanes gets no meter.
func TestGoBudgetLanesNoDeclarationNoMeter(t *testing.T) {
	protos := goBudgetLanesProtos("")
	protos["svc/owner.proto"] = strings.NewReplacer(`option (spec.budget_lanes) = {lanes: "SpendLane" };`, "", `[(spec.budget_lane_limit) = "SPEND_LANE_DAY_JOB"]`, "", `[(spec.budget_lane_limit) = "SPEND_LANE_PERSONAL"]`, "").Replace(protos["svc/owner.proto"])
	config := goBudgetLanesConfig(t, protos)
	if err := generateGoBudgetLanes(config); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(config.OutputDir, "budgetlanes")); !os.IsNotExist(err) {
		t.Fatalf("a meter was generated for a service with no lanes: %v", err)
	}
}

// An rpc named as the Meter's own method cannot be metered under its name.
func TestGoBudgetLanesRefusesAnRpcNamedAsTheMetersOwn(t *testing.T) {
	config := goBudgetLanesConfig(t, goBudgetLanesProtos(`metered: {rpc: "llmproxy.LlmProxy.Check", cost: "flat"}`))
	err := generateGoBudgetLanes(config)
	if err == nil || !strings.Contains(err.Error(), "named as the Meter's own Check") {
		t.Fatalf("err = %v", err)
	}
}
