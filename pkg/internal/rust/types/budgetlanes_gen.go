// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/tmplutil"
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
	"github.com/tacplus-dev/tacplus/templates"
)

// Budget lanes (tacplus#1228), in Rust. A service declaring
// (spec.budget_lanes) gets budget_lanes.rs in its model crate: the Meter over
// its lanes, their limits on its Config and one async method per metered rpc,
// which takes the call to the generated S2S client as a closure. The plan is
// parser.BudgetLanes, shared with Go and Java.

// rustBudgetLanesReserved are the Meter's own methods, which a metered rpc may
// not be named.
var rustBudgetLanesReserved = map[string]bool{"new": true, "with_clock": true, "today": true, "resets_at_millis": true, "check": true, "check_on": true, "limit": true, "charge": true, "charge_on": true, "balances": true}

type rustBudgetLane struct {
	Variant string // e.g. "DayJob"
	Field   string // e.g. "day_job_micro_usd_per_day"
}

type rustMeteredRpc struct {
	Rpc      string // e.g. "llmproxy.LlmProxy/GenerateSessionTurn"
	Snake    string // e.g. "generate_session_turn"
	Input    string // e.g. "llmproxy_types::SessionTurnRequest"
	Output   string
	CostPath string // e.g. "usage.cost_micro_usd"
	CostExpr string // the cost, read off `response`
}

type rustImport struct{ Alias, Path string }

type rustBudgetLanesData struct {
	ServiceLabel string
	LaneEnum     string
	Config       string
	SelfPath     string // the service's module under crate::types, e.g. "svc::laned"
	Imports      []rustImport
	Lanes        []rustBudgetLane
	Metered      []rustMeteredRpc
}

// generateRustBudgetLanes writes budget_lanes.rs into the model crate when
// the service declares budget lanes, and declares the module in lib.rs.
func generateRustBudgetLanes(config *tactype.Config) error {
	dp, err := parser.NewDescriptorParser(config.AnnotatedProtoDir)
	if err != nil {
		return fmt.Errorf("budget lanes: %w", err)
	}
	plan, err := dp.BudgetLanes(config.SelfPackage)
	if err != nil || plan == nil {
		return err
	}
	data, err := buildRustBudgetLanesData(config, plan)
	if err != nil {
		return err
	}
	typeFS, err := fs.Sub(templates.FS, "rust/budgetlanes")
	if err != nil {
		return fmt.Errorf("budget lanes templates: %w", err)
	}
	out, err := tmplutil.ExecuteTemplate(typeFS, "budget_lanes.rs.tmpl", tmplutil.BaseFuncMap(), data)
	if err != nil {
		return fmt.Errorf("budget lanes: %w", err)
	}
	if err := os.WriteFile(filepath.Join(config.OutputDir, "budget_lanes.rs"), out, 0o644); err != nil {
		return fmt.Errorf("budget lanes: %w", err)
	}
	return declareLibModule(config.OutputDir, "budget_lanes")
}

// rustTypesPath is a service proto's module under the types crate: its
// directory, then its package.
func rustTypesPath(protoFile, pkg string) string {
	dir := path.Dir(filepath.ToSlash(protoFile))
	return strings.ReplaceAll(strings.ReplaceAll(dir, "-", "_"), "/", "::") + "::" + pkg
}

func buildRustBudgetLanesData(config *tactype.Config, plan *parser.BudgetLanesPlan) (rustBudgetLanesData, error) {
	if config.GetSmPrefix() != "s2sm" {
		return rustBudgetLanesData{}, fmt.Errorf("budget lanes: %s meters S2S calls, and this build generates no S2S service manager", plan.File)
	}
	data := rustBudgetLanesData{
		ServiceLabel: config.ServiceLabel(),
		LaneEnum:     toProstTypeName(plan.LaneEnum),
		Config:       toProstTypeName(plan.Config),
		SelfPath:     rustTypesPath(plan.File, plan.Package),
	}
	for _, l := range plan.Lanes {
		data.Lanes = append(data.Lanes, rustBudgetLane{Variant: toProstEnumVariant(l.Value, plan.LaneEnum), Field: rustFlockField(l.LimitField)})
	}
	aliases := map[string]string{}
	methods := map[string]string{}
	for _, m := range plan.Metered {
		alias, ok := aliases[m.Package]
		if !ok {
			alias = strings.ReplaceAll(m.Package, ".", "_") + "_types"
			aliases[m.Package] = alias
			data.Imports = append(data.Imports, rustImport{Alias: alias, Path: rustTypesPath(m.File, m.Package)})
		}
		rpc := m.Package + "." + m.Service + "/" + m.Method
		snake := prostSnakeName(m.Method)
		if rustBudgetLanesReserved[snake] {
			return rustBudgetLanesData{}, fmt.Errorf("budget lanes: metered rpc %s is named as the Meter's own %s: it cannot be metered under that name", rpc, snake)
		}
		if prev, dup := methods[snake]; dup {
			return rustBudgetLanesData{}, fmt.Errorf("budget lanes: metered rpcs %s and %s share the method name %s", prev, rpc, snake)
		}
		methods[snake] = rpc
		data.Metered = append(data.Metered, rustMeteredRpc{
			Rpc:      rpc,
			Snake:    snake,
			Input:    alias + "::" + toProstTypeName(m.Input),
			Output:   alias + "::" + toProstTypeName(m.Output),
			CostPath: strings.Join(m.Cost, "."),
			CostExpr: rustCostExpr(m.Cost),
		})
	}
	return data, nil
}

// rustCostExpr reads the cost off `response`: each message field on the path
// is an Option, absent as 0.
func rustCostExpr(cost []string) string {
	last := rustFlockField(cost[len(cost)-1])
	if len(cost) == 1 {
		return "response." + last
	}
	var b strings.Builder
	b.WriteString("response." + rustFlockField(cost[0]) + ".as_ref()")
	for _, f := range cost[1 : len(cost)-1] {
		b.WriteString(".and_then(|m| m." + rustFlockField(f) + ".as_ref())")
	}
	b.WriteString(".map(|m| m." + last + ").unwrap_or(0)")
	return b.String()
}
