// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"bytes"
	"fmt"
	"go/format"
	"os"
	"path"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/header"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
	"github.com/tacplus-dev/tacplus/templates"
)

// Budget lanes (tacplus#1228), in Go. A service declaring (spec.budget_lanes)
// gets <output>/budgetlanes: the Meter over its lanes, their limits on its
// Config and one method per metered rpc, which takes the generated S2S
// client's method as the call. The plan is parser.BudgetLanes, shared with
// Java and Rust.

// goBudgetLanesDir is the meter package's directory in the generated tree.
const goBudgetLanesDir = "budgetlanes"

// goBudgetLanesReserved are the Meter's own methods, which a metered rpc may
// not be named.
var goBudgetLanesReserved = map[string]bool{"Check": true, "Charge": true, "Balances": true, "Today": true, "ResetsAtMillis": true, "WithClock": true}

type goBudgetLane struct {
	Const  string // e.g. "SpendLane_SPEND_LANE_DAY_JOB"
	Getter string // e.g. "GetDayJobMicroUsdPerDay"
}

type goMeteredRpc struct {
	Rpc         string // e.g. "llmproxy.LlmProxy/GenerateSessionTurn"
	Method      string
	Input       string // e.g. "llmproxy_types.SessionTurnRequest"
	Output      string
	CostPath    string // e.g. "usage.cost_micro_usd"
	CostGetters string // e.g. ".GetUsage().GetCostMicroUsd()"
}

type goImport struct{ Alias, Path string }

type goBudgetLanesData struct {
	ServiceLabel string
	LaneEnum     string
	Config       string
	SelfImport   string
	Imports      []goImport
	Lanes        []goBudgetLane
	Metered      []goMeteredRpc
}

// generateGoBudgetLanes writes the meter package when the service declares
// budget lanes.
func generateGoBudgetLanes(config *tactype.Config) error {
	dp, err := parser.NewDescriptorParser(config.AnnotatedProtoDir)
	if err != nil {
		return fmt.Errorf("budget lanes: %w", err)
	}
	plan, err := dp.BudgetLanes(config.SelfPackage)
	if err != nil || plan == nil {
		return err
	}
	data, err := buildGoBudgetLanesData(config, plan)
	if err != nil {
		return err
	}
	text, err := templates.FS.ReadFile("go/budgetlanes/budgetlanes.go.tmpl")
	if err != nil {
		return fmt.Errorf("budget lanes: %w", err)
	}
	tmpl, err := template.New("budgetlanes").Funcs(header.Funcs()).Parse(string(text))
	if err != nil {
		return fmt.Errorf("budget lanes: %w", err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Errorf("budget lanes: %w", err)
	}
	out, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("budget lanes: the meter does not format: %w", err)
	}
	dir := filepath.Join(config.OutputDir, goBudgetLanesDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("budget lanes: %w", err)
	}
	return os.WriteFile(filepath.Join(dir, "budgetlanes.go"), out, 0o644)
}

// goTypesImport is the Go types package of a service proto: types/<its
// directory>/<its package>, as the generator lays it out.
func goTypesImport(config *tactype.Config, protoFile, pkg string) string {
	return path.Join(config.ModuleBasePath, "types", path.Dir(filepath.ToSlash(protoFile)), pkg)
}

func buildGoBudgetLanesData(config *tactype.Config, plan *parser.BudgetLanesPlan) (goBudgetLanesData, error) {
	if config.GetSmPrefix() != "s2sm" {
		return goBudgetLanesData{}, fmt.Errorf("budget lanes: %s meters S2S calls, and this build generates no S2S service manager", plan.File)
	}
	data := goBudgetLanesData{
		ServiceLabel: config.ServiceLabel(),
		LaneEnum:     goCamelCase(plan.LaneEnum),
		Config:       goCamelCase(plan.Config),
		SelfImport:   goTypesImport(config, plan.File, plan.Package),
	}
	for _, l := range plan.Lanes {
		data.Lanes = append(data.Lanes, goBudgetLane{Const: data.LaneEnum + "_" + l.Value, Getter: "Get" + goCamelCase(l.LimitField)})
	}
	aliases := map[string]string{} // by proto package
	methods := map[string]string{}
	for _, m := range plan.Metered {
		alias, ok := aliases[m.Package]
		if !ok {
			alias = strings.ReplaceAll(m.Package, ".", "_") + "_types"
			aliases[m.Package] = alias
			data.Imports = append(data.Imports, goImport{Alias: alias, Path: goTypesImport(config, m.File, m.Package)})
		}
		rpc := m.Package + "." + m.Service + "/" + m.Method
		if goBudgetLanesReserved[m.Method] {
			return goBudgetLanesData{}, fmt.Errorf("budget lanes: metered rpc %s is named as the Meter's own %s: it cannot be metered under that name", rpc, m.Method)
		}
		if prev, dup := methods[m.Method]; dup {
			return goBudgetLanesData{}, fmt.Errorf("budget lanes: metered rpcs %s and %s share the method name %s", prev, rpc, m.Method)
		}
		methods[m.Method] = rpc
		var getters strings.Builder
		for _, f := range m.Cost {
			getters.WriteString(".Get" + goCamelCase(f) + "()")
		}
		data.Metered = append(data.Metered, goMeteredRpc{
			Rpc:         rpc,
			Method:      m.Method,
			Input:       alias + "." + goCamelCase(m.Input),
			Output:      alias + "." + goCamelCase(m.Output),
			CostPath:    strings.Join(m.Cost, "."),
			CostGetters: getters.String(),
		})
	}
	return data, nil
}
