// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
package types

import (
	"go/format"
	"strings"
	"testing"
	"text/template"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/header"
)

func TestFleetStartupOnly(t *testing.T) {
	sm := goSMTemplate(t)
	if strings.Contains(sm, ".Config().OnChange(") {
		t.Fatal("fleet update registered after startup")
	}
	for _, want := range []string{"serviceConfigState.Config().Fetch(sm.ctx)", "{{.ConfigHolderVar}}.Config().Fetch(sm.ctx)", "if err := h.{{.HandleConfigName}}(", "tenantDeletionState.OnDeletedChange(", "ServiceHealth().OnInstancesChange("} {
		if !strings.Contains(sm, want) {
			t.Fatalf("missing startup or unrelated state path %s", want)
		}
	}
}

func TestGoServiceManagerSharesFleetSnapshot(t *testing.T) {
	entry := GrpcServiceEntry{HasConfigState: true, IsFirstConfigUse: true, ConfigStateGroupAccessor: "Services", ConfigStateAccessor: "OperatorConfigState", ConfigTypeAlias: "operator_pb", TypedConfigVar: "operatorCfg", ConfigHolderVar: "operatorConfigHolder", HandleConfigName: "First"}
	second := entry
	second.IsFirstConfigUse = false
	second.HandleConfigName = "Second"
	data := serviceManagerTemplateData{HasStates: true, GrpcServices: []GrpcServiceEntry{entry, second}}
	tmpl, err := template.New("manager").Funcs(header.Funcs()).Parse(goSMTemplate(t))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := tmpl.Execute(&out, data); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if strings.Count(s, "operatorConfigHolder.Config().Fetch(sm.ctx)") != 1 || strings.Contains(s, ".Config().OnChange(") || strings.Count(s, "proto.Clone(operatorCfg)") != 2 {
		t.Fatal("incorrect shared configuration")
	}
	if _, err := format.Source([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s, `"google.golang.org/protobuf/proto"`) {
		t.Fatal("shared config requires the clone import")
	}
}

func TestGoServiceManagerNoUnusedFleetProto(t *testing.T) {
	tmpl, err := template.New("manager").Funcs(header.Funcs()).Parse(goSMTemplate(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range []serviceManagerTemplateData{
		{},
		{HasStates: true, GrpcServices: []GrpcServiceEntry{{}}},
		{GrpcServices: []GrpcServiceEntry{{HasConfigState: true}}},
	} {
		var out strings.Builder
		if err := tmpl.Execute(&out, data); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), `"google.golang.org/protobuf/proto"`) || strings.Contains(out.String(), "proto.Clone(") {
			t.Fatal("unexpected clone or proto import without fleet delivery")
		}
	}
}
