// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"bytes"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/header"
	"strings"
	"testing"
	"text/template"
)

// pyConfigDefaultsSmData is the minimal service_manager.py.tmpl input that
// reaches the state-singleton config delivery block: HasGrpc + HasStates, with
// one gRPC service that has a config state.
func pyConfigDefaultsSmData(hasConfigState bool) pySmTemplateData {
	entry := pyGrpcServiceEntry{
		GetterName:        "demo_grpc_impl",
		HandleConfigName:  "demo_config",
		ServiceName:       "DemoService",
		PackageName:       "demo",
		WrapperImportPath: "svc.types.demo.service",
		WrapperClassName:  "GrpcServer",
		WrapperVarName:    "wrapper_demo",
		AuthDisabled:      true,
	}
	data := pySmTemplateData{
		PythonPackageBase: "svc",
		ServiceLabel:      "demo",
		HasGrpc:           true,
		HasStates:         true,
	}
	if hasConfigState {
		entry.ConfigStateGroupAccessor = "services"
		entry.ConfigStateAccessor = "demo_config_state"
		entry.HasConfigState = true
		entry.ConfigDefaultsFn = "demo_config_defaults"
		data.ConfigDefaultsImports = []pyConfigDefaultsImport{{
			ConfigStateGroupAccessor: entry.ConfigStateGroupAccessor,
			ConfigStateAccessor:      entry.ConfigStateAccessor,
			Alias:                    "demo_config_defaults",
			ImportFrom:               "svc.types.services.demo.helpers",
		}}
	}
	data.GrpcServices = []pyGrpcServiceEntry{entry}
	return data
}

func renderPySm(t *testing.T, data pySmTemplateData) string {
	t.Helper()
	tmplStr, err := loadTemplate("service_manager.py.tmpl")
	if err != nil {
		t.Fatalf("loadTemplate service_manager.py.tmpl: %v", err)
	}
	tmpl, err := template.New("service_manager").Funcs(header.Funcs()).Parse(tmplStr)
	if err != nil {
		t.Fatalf("parse service_manager template: %v", err)
	}
	var out bytes.Buffer
	if err := tmpl.Execute(&out, data); err != nil {
		t.Fatalf("execute service_manager template: %v", err)
	}
	return out.String()
}

func TestPythonServiceManagerAppliesConfigDefaultsAtStartupOnly(t *testing.T) {
	rendered := renderPySm(t, pyConfigDefaultsSmData(true))

	if !strings.Contains(rendered, "from svc.types.services.demo.helpers import config_defaults as demo_config_defaults") {
		t.Fatalf("rendered python service manager missing config_defaults import:\n%s", rendered)
	}

	fetchIdx := strings.Index(rendered, "demo_config_defaults_snapshot = await config_accessor.fetch()")
	initialDefaultsIdx := strings.Index(rendered, "demo_config_defaults(demo_config_defaults_snapshot)")
	deliverIdx := strings.Index(rendered, "await handler.demo_config(copy.deepcopy(demo_config_defaults_snapshot))")
	if strings.Contains(rendered, "config_accessor.on_change") || strings.Contains(rendered, "_apply_config_update") {
		t.Fatal("fleet config must not be applied again after startup")
	}
	if fetchIdx < 0 || initialDefaultsIdx < 0 || deliverIdx < 0 {
		t.Fatal("missing startup delivery")
	}
	if !(fetchIdx < initialDefaultsIdx && initialDefaultsIdx < deliverIdx) {
		t.Fatalf("initial fetch must apply defaults after fetch() and before the handler call:\n%s", rendered)
	}

	pyCompileCheck(t, rendered, "service_manager.py")
}

// TestPythonServiceManagerOmitsConfigDefaultsWithoutConfigState asserts no
// defaults seam is emitted for a service with no config state, so the import
// and the call stay tied to the state-singleton delivery path.
func TestPythonServiceManagerOmitsConfigDefaultsWithoutConfigState(t *testing.T) {
	rendered := renderPySm(t, pyConfigDefaultsSmData(false))

	for _, notWant := range []string{"config_defaults", "config_accessor"} {
		if strings.Contains(rendered, notWant) {
			t.Fatalf("rendered python service manager must omit %q without a config state:\n%s", notWant, rendered)
		}
	}

	pyCompileCheck(t, rendered, "service_manager_no_config_state.py")
}

func TestPythonSharedConfigStartup(t *testing.T) {
	data := pyConfigDefaultsSmData(true)
	second := data.GrpcServices[0]
	second.HandleConfigName = "other_config"
	second.GetterName = "otherGetter"
	second.ServiceName = "OtherService"
	second.WrapperVarName = "otherWrapper"
	second.WrapperClassName = "OtherWrapper"
	data.GrpcServices = append(data.GrpcServices, second)
	sm := renderPySm(t, data)

	if strings.Count(sm, "config_accessor.fetch()") != 1 || strings.Count(sm, "copy.deepcopy(demo_config_defaults_snapshot)") != 2 {
		t.Fatalf("expected one read and two independent copies:\n%s", sm)
	}
}
