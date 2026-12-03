// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	"reflect"
	"strings"
	"testing"
)

// budgetLanesDependency is a model service the owner spends through: what
// llmproxy reports of a call is its usage.cost_micro_usd.
const budgetLanesDependency = `syntax = "proto3";
package llmproxy;
import "sys/spec.proto";
option (spec.service) = {name: "llmproxy"};
message Usage { int64 input_tokens = 1; int64 cost_micro_usd = 3; }
message TurnRequest { string prompt = 1; }
message TurnResponse { string text = 1; Usage usage = 2; repeated Usage parts = 3; }
message Chunk { string text = 1; }
service LlmProxy {
  option (spec.service_s2s) = {};
  rpc GenerateSessionTurn(TurnRequest) returns (TurnResponse) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_SERVICE, auth_services: ["*"]};
  }
  rpc GenerateCompletionAsService(TurnRequest) returns (TurnResponse) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_SERVICE, auth_services: ["*"]};
  }
  rpc GenerateStream(TurnRequest) returns (stream Chunk) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_SERVICE, auth_services: ["*"]};
  }
}
`

// budgetLanesOwner is a service with three lanes, their limits on its Config
// and two metered rpcs; each test replaces a part of it.
const budgetLanesOwner = `syntax = "proto3";
package owner;
import "sys/spec.proto";
option (spec.service) = {name: "owner"};
option (spec.grpc_s2s_client) = {service: "llmproxy.LlmProxy"};
option (spec.budget_lanes) = {
  lanes: "SpendLane"
  metered: {rpc: "llmproxy.LlmProxy.GenerateSessionTurn", cost: "usage.cost_micro_usd"}
  metered: {rpc: "llmproxy.LlmProxy.GenerateCompletionAsService", cost: "usage.cost_micro_usd"}
};
enum SpendLane {
  SPEND_LANE_UNSPECIFIED = 0;
  SPEND_LANE_RESERVE = 3;
  SPEND_LANE_DAY_JOB = 1;
  SPEND_LANE_PERSONAL = 4;
}
message Config {
  option (spec.grpc_config) = {service_name: "owner"};
  string name = 1;
  int64 day_job_micro_usd_per_day = 2 [(spec.budget_lane_limit) = "SPEND_LANE_DAY_JOB"];
  int64 reserve_micro_usd_per_day = 3 [(spec.budget_lane_limit) = "SPEND_LANE_RESERVE"];
  int64 personal_micro_usd_per_day = 4 [(spec.budget_lane_limit) = "SPEND_LANE_PERSONAL"];
}
`

func budgetLanesParser(t *testing.T, owner string) (*DescriptorParser, error) {
	t.Helper()
	skipIfNoProtoc(t)
	dir := t.TempDir()
	copySpecProto(t, dir)
	writeTempProtoFile(t, dir, "llmproxy.proto", budgetLanesDependency)
	writeTempProtoFile(t, dir, "owner.proto", owner)
	return NewDescriptorParser(dir)
}

func budgetLanesPlan(t *testing.T, owner string) (*BudgetLanesPlan, error) {
	t.Helper()
	dp, err := budgetLanesParser(t, owner)
	if err != nil {
		t.Fatalf("NewDescriptorParser: %v", err)
	}
	return dp.BudgetLanes("owner")
}

func TestBudgetLanesPlanResolvesLanesLimitsAndMeteredRpcs(t *testing.T) {
	plan, err := budgetLanesPlan(t, budgetLanesOwner)
	if err != nil {
		t.Fatalf("BudgetLanes: %v", err)
	}
	want := &BudgetLanesPlan{
		File:     "owner.proto",
		Package:  "owner",
		LaneEnum: "SpendLane",
		// Every value but the zero value, in number order, each with its limit.
		Lanes: []BudgetLane{
			{Value: "SPEND_LANE_DAY_JOB", Number: 1, LimitField: "day_job_micro_usd_per_day"},
			{Value: "SPEND_LANE_RESERVE", Number: 3, LimitField: "reserve_micro_usd_per_day"},
			{Value: "SPEND_LANE_PERSONAL", Number: 4, LimitField: "personal_micro_usd_per_day"},
		},
		Config: "Config",
		Metered: []MeteredRpc{
			{File: "llmproxy.proto", Package: "llmproxy", Service: "LlmProxy", Method: "GenerateSessionTurn", Input: "TurnRequest", Output: "TurnResponse", Cost: []string{"usage", "cost_micro_usd"}},
			{File: "llmproxy.proto", Package: "llmproxy", Service: "LlmProxy", Method: "GenerateCompletionAsService", Input: "TurnRequest", Output: "TurnResponse", Cost: []string{"usage", "cost_micro_usd"}},
		},
	}
	if !reflect.DeepEqual(plan, want) {
		t.Fatalf("plan:\n got %+v\nwant %+v", plan, want)
	}
}

// Another service's declaration is not this one's: a service built against
// the owner's proto (a dependency of it) gets no lanes.
func TestBudgetLanesPlanIsTheSelfPackagesOnly(t *testing.T) {
	dp, err := budgetLanesParser(t, budgetLanesOwner)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := dp.BudgetLanes("llmproxy")
	if err != nil || plan != nil {
		t.Fatalf("BudgetLanes(llmproxy) = %+v, %v; want nil, nil", plan, err)
	}
}

func TestBudgetLanesPlanRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, from, to, want string
	}{
		{"no such enum", `lanes: "SpendLane"`, `lanes: "Lane"`, `lanes "Lane" is no top-level enum`},
		{"no lane", `  SPEND_LANE_RESERVE = 3;
  SPEND_LANE_DAY_JOB = 1;
  SPEND_LANE_PERSONAL = 4;
`, "", "has no lane"},
		{"a lane with no limit", `[(spec.budget_lane_limit) = "SPEND_LANE_PERSONAL"]`, "", "lane SPEND_LANE_PERSONAL has no limit"},
		{"a limit of no lane", `"SPEND_LANE_PERSONAL"]`, `"SPEND_LANE_HOBBY"]`, `"SPEND_LANE_HOBBY" is no lane of SpendLane`},
		{"the zero value is no lane", `"SPEND_LANE_PERSONAL"]`, `"SPEND_LANE_UNSPECIFIED"]`, `"SPEND_LANE_UNSPECIFIED" is no lane`},
		{"two limits of a lane", `"SPEND_LANE_PERSONAL"]`, `"SPEND_LANE_RESERVE"]`, "lane SPEND_LANE_RESERVE has two limits"},
		{"a limit not an int64", `int64 personal_micro_usd_per_day`, `int32 personal_micro_usd_per_day`, "a plain singular int64"},
		{"an optional limit", `int64 personal_micro_usd_per_day`, `optional int64 personal_micro_usd_per_day`, "a plain singular int64"},
		{"a limit off the Config", `  option (spec.grpc_config) = {service_name: "owner"};
`, "", "top-level (spec.grpc_config) Config"},
		{"no metered rpc", `  metered: {rpc: "llmproxy.LlmProxy.GenerateSessionTurn", cost: "usage.cost_micro_usd"}
  metered: {rpc: "llmproxy.LlmProxy.GenerateCompletionAsService", cost: "usage.cost_micro_usd"}
`, "", "meters no rpc"},
		{"no such service", `"llmproxy.LlmProxy.GenerateSessionTurn"`, `"llmproxy.Proxy.GenerateSessionTurn"`, "llmproxy.Proxy is no service"},
		{"no such rpc", `"llmproxy.LlmProxy.GenerateSessionTurn"`, `"llmproxy.LlmProxy.Generate"`, "has no rpc Generate"},
		{"a stream", `"llmproxy.LlmProxy.GenerateSessionTurn"`, `"llmproxy.LlmProxy.GenerateStream"`, "streams"},
		{"no S2S client", `option (spec.grpc_s2s_client) = {service: "llmproxy.LlmProxy"};`, "", "declares no S2S client to llmproxy.LlmProxy"},
		{"metered twice", `"llmproxy.LlmProxy.GenerateCompletionAsService"`, `"llmproxy.LlmProxy.GenerateSessionTurn"`, "meters llmproxy.LlmProxy.GenerateSessionTurn twice"},
		{"no such cost field", `rpc: "llmproxy.LlmProxy.GenerateSessionTurn", cost: "usage.cost_micro_usd"`, `rpc: "llmproxy.LlmProxy.GenerateSessionTurn", cost: "usage.cost"`, `has no field "cost"`},
		{"a cost not an int64", `rpc: "llmproxy.LlmProxy.GenerateSessionTurn", cost: "usage.cost_micro_usd"`, `rpc: "llmproxy.LlmProxy.GenerateSessionTurn", cost: "text"`, "is not an int64 of micro-USD"},
		{"a cost through a scalar", `rpc: "llmproxy.LlmProxy.GenerateSessionTurn", cost: "usage.cost_micro_usd"`, `rpc: "llmproxy.LlmProxy.GenerateSessionTurn", cost: "text.cost"`, "is not a message, and the path goes on"},
		{"a cost through a repeated", `rpc: "llmproxy.LlmProxy.GenerateSessionTurn", cost: "usage.cost_micro_usd"`, `rpc: "llmproxy.LlmProxy.GenerateSessionTurn", cost: "parts.cost_micro_usd"`, "is repeated, optional or in a oneof"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(budgetLanesOwner, tc.from) {
				t.Fatalf("fixture has no %q", tc.from)
			}
			_, err := budgetLanesPlan(t, strings.Replace(budgetLanesOwner, tc.from, tc.to, 1))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

// A limit with no declaration in its file would sit unread: refused.
func TestBudgetLanesPlanRefusesALimitWithNoDeclaration(t *testing.T) {
	owner := strings.Replace(budgetLanesOwner, `option (spec.budget_lanes) = {
  lanes: "SpendLane"
  metered: {rpc: "llmproxy.LlmProxy.GenerateSessionTurn", cost: "usage.cost_micro_usd"}
  metered: {rpc: "llmproxy.LlmProxy.GenerateCompletionAsService", cost: "usage.cost_micro_usd"}
};`, "", 1)
	_, err := budgetLanesPlan(t, owner)
	if err == nil || !strings.Contains(err.Error(), "carries (spec.budget_lane_limit) but its file declares no (spec.budget_lanes)") {
		t.Fatalf("err = %v", err)
	}
}

func TestValidateBudgetLanesRefusesAClientOnlyTarget(t *testing.T) {
	dp, err := budgetLanesParser(t, budgetLanesOwner)
	if err != nil {
		t.Fatal(err)
	}
	for _, lang := range []string{"go", "java", "rust"} {
		if err := ValidateBudgetLanes(dp, "owner", lang); err != nil {
			t.Errorf("%s: %v", lang, err)
		}
	}
	for _, lang := range []string{"typescript", "python", "swift", "csharp"} {
		if err := ValidateBudgetLanes(dp, "owner", lang); err == nil || !strings.Contains(err.Error(), "client-only target") {
			t.Errorf("%s: err = %v", lang, err)
		}
	}
}
