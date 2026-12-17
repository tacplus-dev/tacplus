// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
package types

import (
	"strings"
	"testing"
)

func TestFleetStartupOnly(t *testing.T) {
	data := javaSmTemplateData{HasStates: true, ConfigFetches: []javaConfigFetchEntry{{
		ConfigType: "Demo.Config", ConfigPackageName: "demo", ConfigStateGroupAccessor: "services", ConfigStateAccessor: "demoConfig", HandleConfigNames: []string{"configureOne", "configureTwo"},
	}}}
	sm := renderJavaTemplateForTest(t, "ServiceManager.java.tmpl", data)
	if strings.Count(sm, "configAccessor.fetch()") != 1 || strings.Contains(sm, "configAccessor.onChange") || strings.Contains(sm, "demo.Helpers.configFromEnvVar") {
		t.Fatal("expected a single authoritative fleet snapshot")
	}
	i := strings.Index(sm, "demo.Helpers.validateConfig(typedConfig)")
	j := strings.Index(sm, "handler.configureOne(typedConfig);")
	k := strings.Index(sm, "handler.configureTwo(typedConfig);")
	if !(i >= 0 && i < j && j < k) {
		t.Fatal("startup validation must precede both handlers")
	}
}
