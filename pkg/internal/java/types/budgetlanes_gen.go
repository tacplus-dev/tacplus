// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/header"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
	"github.com/tacplus-dev/tacplus/templates"
)

// Budget lanes (tacplus#1228), in Java. A service declaring
// (spec.budget_lanes) gets <base>.budgetlanes.Meter: the meter over its lanes,
// their limits on its Config and one method per metered rpc, which takes the
// generated S2S client's method as the call. The plan is parser.BudgetLanes,
// shared with Go and Rust.

// javaBudgetLanesReserved are the Meter's own methods, which a metered rpc may
// not be named.
var javaBudgetLanesReserved = map[string]bool{"lanes": true, "withClock": true, "today": true, "resetsAtMillis": true, "check": true, "checkOn": true, "limitOf": true, "spentOn": true, "noLane": true, "charge": true, "chargeOn": true, "balances": true, "limit": true}

type javaBudgetLane struct {
	Value  string // e.g. "SPEND_LANE_DAY_JOB"
	Getter string // e.g. "getDayJobMicroUsdPerDay"
}

type javaMeteredRpc struct {
	Rpc         string // e.g. "llmproxy.LlmProxy/GenerateSessionTurn"
	Name        string // e.g. "generateSessionTurn", as the client names it
	Input       string // fully qualified
	Output      string
	CostPath    string
	CostGetters string // e.g. ".getUsage().getCostMicroUsd()"
}

type javaBudgetLanesData struct {
	ServiceLabel   string
	Package        string
	ProtoException string
	LaneEnum       string
	Lane           string // the lanes enum, fully qualified
	Config         string
	ConfigType     string // fully qualified
	Lanes          []javaBudgetLane
	Metered        []javaMeteredRpc
}

// generateJavaBudgetLanes writes <base>.budgetlanes.Meter when the service
// declares budget lanes. protoDir is the annotated proto set.
func generateJavaBudgetLanes(config *tactype.Config, protoDir string) error {
	dp, err := parser.NewDescriptorParser(protoDir)
	if err != nil {
		return fmt.Errorf("budget lanes: %w", err)
	}
	plan, err := dp.BudgetLanes(config.SelfPackage)
	if err != nil || plan == nil {
		return err
	}
	data, err := buildJavaBudgetLanesData(config, protoDir, plan)
	if err != nil {
		return err
	}
	text, err := templates.FS.ReadFile("java/budgetlanes/Meter.java.tmpl")
	if err != nil {
		return fmt.Errorf("budget lanes: %w", err)
	}
	tmpl, err := template.New("Meter.java").Funcs(header.Funcs()).Parse(string(text))
	if err != nil {
		return fmt.Errorf("budget lanes: %w", err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Errorf("budget lanes: %w", err)
	}
	dir := filepath.Join(config.OutputDir, "src", "main", "java", strings.ReplaceAll(data.Package, ".", string(filepath.Separator)))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("budget lanes: %w", err)
	}
	return os.WriteFile(filepath.Join(dir, "Meter.java"), buf.Bytes(), 0o644)
}

func buildJavaBudgetLanesData(config *tactype.Config, protoDir string, plan *parser.BudgetLanesPlan) (javaBudgetLanesData, error) {
	if config.GetSmPrefix() != "s2sm" {
		return javaBudgetLanesData{}, fmt.Errorf("budget lanes: %s meters S2S calls, and this build generates no S2S service manager", plan.File)
	}
	self := javaTypesOuterForProto(config, protoDir, plan.File, plan.Package)
	data := javaBudgetLanesData{
		ServiceLabel:   config.ServiceLabel(),
		Package:        config.JavaPackageBase + ".budgetlanes",
		ProtoException: config.JavaPackageBase + ".types.sys.errors.ProtoException",
		LaneEnum:       plan.LaneEnum,
		Lane:           self + "." + plan.LaneEnum,
		Config:         plan.Config,
		ConfigType:     self + "." + plan.Config,
	}
	for _, l := range plan.Lanes {
		data.Lanes = append(data.Lanes, javaBudgetLane{Value: l.Value, Getter: "get" + javaPascalField(l.LimitField)})
	}
	outers := map[string]string{}
	methods := map[string]string{}
	for _, m := range plan.Metered {
		outer, ok := outers[m.File]
		if !ok {
			outer = javaTypesOuterForProto(config, protoDir, m.File, m.Package)
			outers[m.File] = outer
		}
		rpc := m.Package + "." + m.Service + "/" + m.Method
		name := strings.ToLower(m.Method[:1]) + m.Method[1:]
		if javaBudgetLanesReserved[name] {
			return javaBudgetLanesData{}, fmt.Errorf("budget lanes: metered rpc %s is named as the Meter's own %s: it cannot be metered under that name", rpc, name)
		}
		if prev, dup := methods[name]; dup {
			return javaBudgetLanesData{}, fmt.Errorf("budget lanes: metered rpcs %s and %s share the method name %s", prev, rpc, name)
		}
		methods[name] = rpc
		var getters strings.Builder
		for _, f := range m.Cost {
			getters.WriteString(".get" + javaPascalField(f) + "()")
		}
		data.Metered = append(data.Metered, javaMeteredRpc{
			Rpc:         rpc,
			Name:        name,
			Input:       outer + "." + m.Input,
			Output:      outer + "." + m.Output,
			CostPath:    strings.Join(m.Cost, "."),
			CostGetters: getters.String(),
		})
	}
	return data, nil
}
