// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	"math"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
)

func sensAnn(required bool, bits int64) map[string]model.AnnotationValue {
	return map[string]model.AnnotationValue{"sensitive": {Type: model.AnnotationTypeBool, BoolValue: required, IntValue: bits}}
}

func notSensAnn() map[string]model.AnnotationValue {
	return map[string]model.AnnotationValue{"not_sensitive": {Type: model.AnnotationTypeBool, BoolValue: true}}
}

func sensMsgAnn() map[string]model.AnnotationValue {
	return map[string]model.AnnotationValue{"sensitive_message": {Type: model.AnnotationTypeBool, IntValue: -1}}
}

// uniConfigFiles is the shape of a uni-config: a Secrets message secret by
// construction (its version reference kept visible), nested and repeated
// messages, maps, and plain fields.
func uniConfigFiles() []model.ProtoFile {
	return []model.ProtoFile{{Package: "uni", Messages: []model.Message{
		{Name: "UniConfig", Fields: []model.Field{
			{Name: "name", Type: "string", Number: 1},
			{Name: "secrets", Type: "Secrets", Number: 2, IsMessage: true},
			{Name: "endpoints", Type: "Endpoint", Number: 3, IsMessage: true, IsRepeated: true},
			{Name: "labels", Number: 4, IsMap: true, MapKeyType: "string", MapValueType: "string"},
			{Name: "port", Type: "int32", Number: 5},
		}},
		{Name: "Secrets", Annotations: sensMsgAnn(), Fields: []model.Field{
			{Name: "api_token", Type: "string", Number: 1},
			{Name: "signing_key", Type: "bytes", Number: 2},
			{Name: "version", Type: "string", Number: 3, Annotations: notSensAnn()},
			{Name: "pki", Type: "Pki", Number: 4, IsMessage: true},
			// The injected trace_id is never sensitive: a redacted copy keeps its trace.
			{Name: "trace_id", Type: "string", Number: 200},
		}},
		{Name: "Pki", Fields: []model.Field{
			{Name: "private_key_pem", Type: "string", Number: 1},
		}},
		{Name: "Endpoint", Fields: []model.Field{
			{Name: "url", Type: "string", Number: 1},
			{Name: "password", Type: "string", Number: 2, Annotations: sensAnn(true, -1)},
		}},
	}}}
}

func TestSensitive_UniConfigValidatesAndPlans(t *testing.T) {
	files := uniConfigFiles()
	if err := ValidateSensitiveAnnotations(files); err != nil {
		t.Fatalf("validate: %v", err)
	}
	// Pki.private_key_pem is reached only through the sensitive Secrets, so the
	// gate counts it as covered.
	if _, err := ValidateSensitiveNames(files); err != nil {
		t.Fatalf("gate: %v", err)
	}
	ix := NewSensitiveIndex(files, NewMessageResolver(files))
	for _, want := range []struct {
		name      string
		redact    bool
		redactAll bool
	}{{"UniConfig", true, false}, {"Secrets", true, false}, {"Pki", false, true}, {"Endpoint", true, false}} {
		if got := ix.NeedsRedact("uni", want.name); got != want.redact {
			t.Errorf("NeedsRedact(%s) = %v, want %v", want.name, got, want.redact)
		}
		if got := ix.NeedsRedactAll("uni", want.name); got != want.redactAll {
			t.Errorf("NeedsRedactAll(%s) = %v, want %v", want.name, got, want.redactAll)
		}
	}
	uc := ix.Plan(&files[0].Messages[0], "uni", false)
	got := map[string]RedactAction{}
	for _, f := range uc.Fields {
		got[f.Field.Name] = f.Action
		if f.Indicator {
			t.Errorf("UniConfig.%s: no indicator expected on an unannotated field", f.Field.Name)
		}
	}
	if len(got) != 2 || got["secrets"] != RedactInto || got["endpoints"] != RedactInto {
		t.Errorf("UniConfig plan = %v, want secrets and endpoints RedactInto", got)
	}
	sec := ix.Plan(&files[0].Messages[1], "uni", false)
	if !sec.All {
		t.Error("a sensitive_message's Redact<T> is its all-leaves plan")
	}
	acts := map[string]RedactField{}
	for _, f := range sec.Fields {
		acts[f.Field.Name] = f
	}
	if _, ok := acts["trace_id"]; ok {
		t.Error("the injected trace_id must not be redacted")
	}
	if _, ok := acts["version"]; ok {
		t.Error("Secrets.version is not_sensitive and must stay visible")
	}
	if a := acts["api_token"]; a.Action != RedactLeafValue || !a.Indicator || a.Kind != LeafString {
		t.Errorf("Secrets.api_token = %+v", a)
	}
	if a := acts["signing_key"]; a.Action != RedactLeafValue || !a.Indicator || a.Kind != LeafBytes {
		t.Errorf("Secrets.signing_key = %+v", a)
	}
	if a := acts["pki"]; a.Action != RedactAllLeaves || !a.Indicator {
		t.Errorf("Secrets.pki = %+v", a)
	}
}

// The acceptance case: a planted, unannotated api_token on a type with a
// generated Redact<T> fails generation and is named.
func TestSensitiveNames_GateCatchesPlantedApiToken(t *testing.T) {
	files := uniConfigFiles()
	files[0].Messages[0].Fields = append(files[0].Messages[0].Fields, model.Field{Name: "api_token", Type: "string", Number: 6})
	_, err := ValidateSensitiveNames(files)
	if err == nil || !strings.Contains(err.Error(), "uni.UniConfig.api_token") {
		t.Fatalf("want the gate to name uni.UniConfig.api_token, got %v", err)
	}
	// (spec.not_sensitive) is the explicit answer.
	files[0].Messages[0].Fields[5].Annotations = notSensAnn()
	if _, err := ValidateSensitiveNames(files); err != nil {
		t.Fatalf("not_sensitive must satisfy the gate: %v", err)
	}
}

// Pki reached through an unannotated path is checked in its own right.
func TestSensitiveNames_SharedTypeOnPlainPathIsGated(t *testing.T) {
	files := uniConfigFiles()
	files[0].Messages[0].Fields = append(files[0].Messages[0].Fields, model.Field{Name: "spare_pki", Type: "Pki", Number: 7, IsMessage: true})
	if _, err := ValidateSensitiveNames(files); err == nil || !strings.Contains(err.Error(), "uni.Pki.private_key_pem") {
		t.Fatalf("want uni.Pki.private_key_pem named, got %v", err)
	}
}

// A proto with no sensitive annotation anywhere is not gated, so no existing
// consumer build breaks in a minor.
func TestSensitiveNames_UnannotatedProtoNotGated(t *testing.T) {
	files := []model.ProtoFile{{Package: "p", Messages: []model.Message{{Name: "Login", Fields: []model.Field{
		{Name: "password", Type: "string", Number: 1},
	}}}}}
	if _, err := ValidateSensitiveNames(files); err != nil {
		t.Fatalf("unexpected gate failure: %v", err)
	}
}

func TestSensitiveNames_PrivateKeyEncTypeLooksSensitive(t *testing.T) {
	files := []model.ProtoFile{{Package: "p", Messages: []model.Message{{Name: "Cfg", Fields: []model.Field{
		{Name: "pem", Type: "bytes", Number: 1, Annotations: map[string]model.AnnotationValue{"assert_enc_type": {Type: model.AnnotationTypeEnum, EnumValue: "ENC_TYPE_KEY_PRIVATE_EC"}}},
		{Name: "other", Type: "string", Number: 2, Annotations: sensAnn(false, -1)},
	}}}}}
	if _, err := ValidateSensitiveNames(files); err == nil || !strings.Contains(err.Error(), "p.Cfg.pem") {
		t.Fatalf("want p.Cfg.pem named, got %v", err)
	}
}

func TestLooksSensitiveName(t *testing.T) {
	for _, n := range []string{"api_token", "password", "client_secret", "secrets", "private_key", "apikey", "credentials", "tls_key", "passwd"} {
		if !LooksSensitiveName(n) {
			t.Errorf("%s should look sensitive", n)
		}
	}
	for _, n := range []string{"name", "url", "port", "monitor", "version"} {
		if LooksSensitiveName(n) {
			t.Errorf("%s should not look sensitive", n)
		}
	}
}

func TestValidateSensitiveAnnotations_Refusals(t *testing.T) {
	cases := []struct {
		name  string
		field model.Field
		want  string
	}{
		{"int", model.Field{Name: "n", Type: "int32", Number: 1, Annotations: sensAnn(false, -1)}, "allowed only on string, bytes and message"},
		{"bool", model.Field{Name: "b", Type: "bool", Number: 1, Annotations: sensAnn(false, -1)}, "allowed only on string, bytes and message"},
		{"enum", model.Field{Name: "e", Type: "Kind", IsEnum: true, Number: 1, Annotations: sensAnn(false, -1)}, "allowed only on string, bytes and message"},
		{"map int", model.Field{Name: "m", IsMap: true, MapKeyType: "string", MapValueType: "int64", Number: 1, Annotations: sensAnn(false, -1)}, "allowed only on string, bytes and message"},
		{"oneof", model.Field{Name: "o", Type: "string", IsOneOf: true, OneOfName: "x", Number: 1, Annotations: sensAnn(false, -1)}, "oneof member"},
		{"required repeated", model.Field{Name: "r", Type: "string", IsRepeated: true, Number: 1, Annotations: sensAnn(true, -1)}, "singular string or bytes"},
		{"entropy map", model.Field{Name: "m", IsMap: true, MapKeyType: "string", MapValueType: "string", Number: 1, Annotations: sensAnn(false, 64)}, "singular string or bytes"},
		{"both", model.Field{Name: "s", Type: "string", Number: 1, Annotations: map[string]model.AnnotationValue{"sensitive": {IntValue: -1}, "not_sensitive": {BoolValue: true}}}, "both (spec.sensitive) and (spec.not_sensitive)"},
		{"legacy", model.Field{Name: "s", Type: "string", Number: 1, Annotations: map[string]model.AnnotationValue{"sensitive": {IntValue: -1}, "redact": {StringValue: "drop"}}}, "legacy (spec.redact)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := []model.ProtoFile{{Package: "p", Messages: []model.Message{{Name: "M", Fields: []model.Field{c.field}}}}}
			err := ValidateSensitiveAnnotations(files)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want %q, got %v", c.want, err)
			}
		})
	}
}

func TestValidateSensitiveAnnotations_TreeRefusals(t *testing.T) {
	// Struct and other WKTs with string/bytes leaves still fail closed.
	for _, name := range []string{"Struct", "Value", "ListValue", "StringValue", "BytesValue", "FieldMask", "Any"} {
		t.Run(name, func(t *testing.T) {
			files := []model.ProtoFile{{Package: "a", Messages: []model.Message{
				{Name: "Envelope", Annotations: sensMsgAnn(), Fields: []model.Field{
					{Name: "extra", Type: name, TypePackage: wellKnownTypePackage(name), IsMessage: true, Number: 1},
				}},
			}}}
			if err := ValidateSensitiveAnnotations(files); err == nil || !strings.Contains(err.Error(), "cannot redact type "+name) {
				t.Fatalf("want refusal for %s, got %v", name, err)
			}
		})
	}

	// Covered oneof members are redacted now, and Timestamp has no leaves to
	// redact. cross-test/redact checks both paths against their wire bytes.
	for _, path := range []string{"sensitive_field", "sensitive_message"} {
		t.Run(path, func(t *testing.T) {
			envelope := model.Message{Name: "Envelope", Fields: []model.Field{
				{Name: "note", Type: "string", IsOneOf: true, OneOfName: "body", Number: 1},
				{Name: "blob", Type: "bytes", IsOneOf: true, OneOfName: "body", Number: 2},
				{Name: "question", Type: "Question", IsMessage: true, IsOneOf: true, OneOfName: "body", Number: 3},
				{Name: "at", Type: "Timestamp", TypePackage: "timestamppb", IsMessage: true, Number: 4},
			}}
			inherited := path == "sensitive_field"
			root := model.Message{Name: "Config", Fields: []model.Field{
				{Name: "value", Type: "Envelope", IsMessage: true, Number: 1},
			}}
			if inherited {
				root.Fields[0].Annotations = sensAnn(false, -1)
			} else {
				envelope.Annotations = sensMsgAnn()
			}
			files := []model.ProtoFile{{Package: "a", Messages: []model.Message{
				root, envelope, {Name: "Question", Fields: []model.Field{{Name: "text", Type: "string", Number: 1}}},
			}}}
			if err := ValidateSensitiveAnnotations(files); err != nil {
				t.Errorf("validate: %v", err)
			}
			ix := NewSensitiveIndex(files, NewMessageResolver(files))
			if inherited && !ix.NeedsRedactAll("a", "Envelope") {
				t.Error("covered Envelope needs RedactAll")
			}
			if !inherited && !ix.NeedsRedact("a", "Envelope") {
				t.Error("sensitive_message Envelope needs Redact")
			}
			if !ix.NeedsRedactAll("a", "Question") {
				t.Error("covered Question needs RedactAll")
			}
			fields := map[string]RedactField{}
			for _, f := range ix.Plan(&envelope, "a", inherited).Fields {
				fields[f.Field.Name] = f
			}
			if _, ok := fields["at"]; ok {
				t.Error("Timestamp should be absent from the redaction plan")
			}
			for _, want := range []struct {
				name   string
				kind   SensitiveLeafKind
				action RedactAction
			}{
				{"note", LeafString, RedactLeafValue}, {"blob", LeafBytes, RedactLeafValue},
				{"question", LeafMessage, RedactAllLeaves},
			} {
				wantIndicator := path == "sensitive_message"
				got, ok := fields[want.name]
				if !ok || got.Kind != want.kind || got.Action != want.action || got.Indicator != wantIndicator || !got.Field.IsOneOf || got.Field.OneOfName != "body" {
					t.Errorf("plan for Envelope.%s = %+v, want kind %v, action %v, indicator %v, oneof body", want.name, got, want.kind, want.action, wantIndicator)
				}
			}
		})
	}
}

func TestSensitive_LeaflessWellKnownTypes(t *testing.T) {
	msg := model.Message{Name: "Times", Annotations: sensMsgAnn()}
	for i, name := range []string{"Timestamp", "Duration", "Empty", "Int32Value", "Int64Value", "UInt32Value", "UInt64Value", "FloatValue", "DoubleValue", "BoolValue"} {
		msg.Fields = append(msg.Fields, model.Field{Name: strings.ToLower(name), Type: name, TypePackage: wellKnownTypePackage(name), IsMessage: true, Number: i + 1})
	}
	files := []model.ProtoFile{{Package: "p", Messages: []model.Message{msg}}}
	if err := ValidateSensitiveAnnotations(files); err != nil {
		t.Errorf("validate: %v", err)
	}
	ix := NewSensitiveIndex(files, NewMessageResolver(files))
	for _, f := range ix.Plan(&msg, "p", false).Fields {
		t.Errorf("unexpected redaction of %s", f.Field.Type)
	}
}

func TestSensitive_OneofAnnotationRefusals(t *testing.T) {
	for _, option := range []struct {
		name     string
		required bool
		bits     int64
	}{
		{"required", true, -1}, {"min_entropy_bits", false, 64},
	} {
		t.Run(option.name, func(t *testing.T) {
			files := []model.ProtoFile{{Package: "p", Messages: []model.Message{
				{Name: "Envelope", Annotations: map[string]model.AnnotationValue{
					"sensitive_message": {Type: model.AnnotationTypeBool, BoolValue: option.required, IntValue: option.bits},
				}, Fields: []model.Field{{Name: "pin", Type: "string", IsOneOf: true, OneOfName: "body", Number: 1}}},
			}}}
			err := ValidateSensitiveAnnotations(files)
			if err == nil || !strings.Contains(err.Error(), "Envelope.pin") || !strings.Contains(err.Error(), "oneof") || !strings.Contains(err.Error(), option.name) {
				t.Fatalf("want oneof validation error naming Envelope.pin and %s, got %v", option.name, err)
			}
		})
	}
	t.Run("direct_sensitive_message_member", func(t *testing.T) {
		files := []model.ProtoFile{{Package: "p", Messages: []model.Message{
			{Name: "Envelope", Fields: []model.Field{{Name: "question", Type: "Question", IsMessage: true, IsOneOf: true, OneOfName: "body", Number: 1, Annotations: sensAnn(false, -1)}}},
			{Name: "Question", Fields: []model.Field{{Name: "text", Type: "string", Number: 1}}},
		}}}
		err := ValidateSensitiveAnnotations(files)
		if err == nil || !strings.Contains(err.Error(), "Envelope.question") || !strings.Contains(err.Error(), "oneof member") {
			t.Fatalf("want direct sensitive oneof member refusal, got %v", err)
		}
	})
}

// crossPackageFiles is a parent in package a whose sensitive child lives in
// package b (tacplus#929): reached through a singular, a repeated and a map
// field, and through a covered field so RedactAll<T> crosses too.
func crossPackageFiles() []model.ProtoFile {
	return []model.ProtoFile{
		{Package: "a", Messages: []model.Message{{Name: "Root", Fields: []model.Field{
			{Name: "name", Type: "string", Number: 1},
			{Name: "key", Type: "Key", TypePackage: "b", Number: 2, IsMessage: true},
			{Name: "keys", Type: "Key", TypePackage: "b", Number: 3, IsMessage: true, IsRepeated: true},
			{Name: "by_id", Number: 4, IsMap: true, MapKeyType: "string", MapValueType: "Key", MapValueTypePackage: "b", MapValueIsMessage: true},
			{Name: "creds", Type: "Creds", TypePackage: "b", Number: 5, IsMessage: true, Annotations: sensAnn(false, -1)},
		}}}},
		{Package: "b", Messages: []model.Message{
			{Name: "Key", Fields: []model.Field{
				{Name: "id", Type: "string", Number: 1},
				{Name: "pem", Type: "string", Number: 2, Annotations: sensAnn(false, -1)},
			}},
			{Name: "Creds", Fields: []model.Field{{Name: "user", Type: "string", Number: 1}}},
		}},
	}
}

// A parent's Redact<T> calls the child package's redaction (tacplus#929).
func TestSensitive_CrossPackageTreePlans(t *testing.T) {
	files := crossPackageFiles()
	if err := ValidateSensitiveAnnotations(files); err != nil {
		t.Fatalf("a cross-package tree must validate: %v", err)
	}
	ix := NewSensitiveIndex(files, NewMessageResolver(files))
	if !ix.NeedsRedact("a", "Root") || !ix.NeedsRedact("b", "Key") {
		t.Fatal("Root and b.Key need Redact<T>")
	}
	if !ix.NeedsRedactAll("b", "Creds") {
		t.Fatal("b.Creds is reached through a covered field: RedactAll<T> crosses too")
	}
	got := map[string]RedactField{}
	for _, rf := range ix.Plan(&files[0].Messages[0], "a", false).Fields {
		got[rf.Field.Name] = rf
	}
	for name, action := range map[string]RedactAction{"key": RedactInto, "keys": RedactInto, "by_id": RedactInto, "creds": RedactAllLeaves} {
		rf, ok := got[name]
		if !ok || rf.Action != action || rf.TypePackage != "b" {
			t.Errorf("%s: got %+v, want action %v into package b", name, rf, action)
		}
	}
	if _, ok := got["name"]; ok {
		t.Error("an unannotated leaf is not redacted")
	}
	if rf := ix.Plan(&files[1].Messages[0], "b", false).Fields; len(rf) != 1 || rf[0].TypePackage != "" {
		t.Errorf("b.Key's own plan: got %+v", rf)
	}
}

// A message oneof member Redact<T> recurses into (its type has annotated leaves)
// is redacted, not refused (sys tlscert's TlsCertServerMsg.cert).
func TestSensitive_OneofMessageMemberRecursion(t *testing.T) {
	files := []model.ProtoFile{{Package: "a", Messages: []model.Message{
		{Name: "Msg", Fields: []model.Field{
			{Name: "init", Type: "Plain", Number: 1, IsMessage: true, IsOneOf: true, OneOfName: "msg"},
			{Name: "cert", Type: "Delivery", Number: 2, IsMessage: true, IsOneOf: true, OneOfName: "msg"},
		}},
		{Name: "Plain", Fields: []model.Field{{Name: "s", Type: "string", Number: 1}}},
		{Name: "Delivery", Fields: []model.Field{{Name: "pem", Type: "string", Number: 1, Annotations: sensAnn(false, -1)}}},
	}}}
	if err := ValidateSensitiveAnnotations(files); err != nil {
		t.Fatalf("a oneof member with its own annotated leaves must validate: %v", err)
	}
	ix := NewSensitiveIndex(files, NewMessageResolver(files))
	p := ix.Plan(&files[0].Messages[0], "a", false)
	if len(p.Fields) != 1 || p.Fields[0].Field.Name != "cert" || p.Fields[0].Action != RedactInto {
		t.Fatalf("want only cert, redacted into: got %+v", p.Fields)
	}
}

// The gate walks across packages. A finding reached only from a root that needs
// Redact<T> because of another package's annotation warns (no consumer build
// breaks in a minor); one reached from a root its own package annotates fails.
func TestSensitiveNames_CrossPackageGate(t *testing.T) {
	files := crossPackageFiles()
	// a.Root needs Redact<T> through its own (spec.sensitive) creds: gated.
	files[1].Messages[0].Fields = append(files[1].Messages[0].Fields, model.Field{Name: "token", Type: "string", Number: 3})
	if _, err := ValidateSensitiveNames(files); err == nil || !strings.Contains(err.Error(), "b.Key.token") {
		t.Fatalf("want b.Key.token named as an error, got %v", err)
	}
	// Without its own annotation, a.Root needs Redact<T> only through b: a
	// finding in a's own fields warns. b.Key's own tree still fails on its own.
	files[0].Messages[0].Fields[4].Annotations = nil
	files[1].Messages[0].Fields = files[1].Messages[0].Fields[:2]
	files[0].Messages[0].Fields = append(files[0].Messages[0].Fields, model.Field{Name: "refresh_token", Type: "string", Number: 6})
	w, err := ValidateSensitiveNames(files)
	if err != nil {
		t.Fatalf("a finding only another package brings in must not fail: %v", err)
	}
	if !strings.Contains(w, "a.Root.refresh_token") || !strings.HasPrefix(w, "warning:") {
		t.Fatalf("want a warning naming a.Root.refresh_token, got %q", w)
	}
}

func TestFieldSensitiveCheck(t *testing.T) {
	msg := sensMsgAnn()
	for _, c := range []struct {
		name string
		msg  map[string]model.AnnotationValue
		f    model.Field
		ok   bool
		want SensitiveCheck
	}{
		{"required default floor", nil, model.Field{Type: "string", Annotations: sensAnn(true, -1)}, true, SensitiveCheck{Required: true, CheckValue: true, MinEntropyBits: 128}},
		{"explicit floor", nil, model.Field{Type: "bytes", Annotations: sensAnn(false, 64)}, true, SensitiveCheck{CheckValue: true, MinEntropyBits: 64}},
		{"redact only", nil, model.Field{Type: "string", Annotations: sensAnn(false, -1)}, false, SensitiveCheck{}},
		{"inherits message", map[string]model.AnnotationValue{"sensitive_message": {BoolValue: true, IntValue: -1}}, model.Field{Type: "string"}, true, SensitiveCheck{Required: true, CheckValue: true, MinEntropyBits: 128}},
		{"message without checks", msg, model.Field{Type: "string"}, false, SensitiveCheck{}},
	} {
		got, ok := FieldSensitiveCheck(c.msg, c.f)
		if ok != c.ok || got != c.want {
			t.Errorf("%s: got %+v %v, want %+v %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestEntropyMicroBitsTable(t *testing.T) {
	tab := EntropyMicroBits()
	if len(tab) != len(EntropyPools()) {
		t.Fatal("pools and table disagree")
	}
	// lower only: log2(26) = 4.700439...; all four classes: log2(95).
	if tab[26] != 4700439 || tab[95] != int64(math.Floor(math.Log2(95)*1e6)) {
		t.Fatalf("table = %v", tab)
	}
	// A 10-character lowercase value is ~47 bits: below the default 128.
	if 10*tab[26] >= DefaultMinEntropyBits*1_000_000 {
		t.Fatal("10 lowercase characters must be below the default floor")
	}
}

func TestLegacyRedactWarning(t *testing.T) {
	files := []model.ProtoFile{{Package: "p", Messages: []model.Message{{Name: "R", Fields: []model.Field{
		{Name: "ssn", Type: "string", Number: 1, Annotations: map[string]model.AnnotationValue{"redact": {StringValue: "drop"}}},
	}}}}}
	w := LegacyRedactWarning(files)
	if !strings.HasPrefix(w, "warning: deprecated: p.R.ssn (spec.redact)") || !strings.Contains(w, "removed in 3.0") {
		t.Fatalf("warning = %q", w)
	}
	if LegacyRedactWarning(uniConfigFiles()) != "" {
		t.Fatal("no legacy annotation, no warning")
	}
}
