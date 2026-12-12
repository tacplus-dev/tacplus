// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
)

func redactSensAnn(required bool, bits int64) map[string]model.AnnotationValue {
	return map[string]model.AnnotationValue{"sensitive": {Type: model.AnnotationTypeBool, BoolValue: required, IntValue: bits}}
}

// Redact<T> clones, replaces each set sensitive value with the marker, sets the
// indicator, recurses into nested / repeated / map messages, and leaves keys,
// plain fields and the injected trace_id alone.
func TestGenerateRedact_Shape(t *testing.T) {
	files := []model.ProtoFile{{Package: "uni", Messages: []model.Message{
		{Name: "UniConfig", Fields: []model.Field{
			{Name: "name", Type: "string", Number: 1},
			{Name: "secrets", Type: "Secrets", Number: 2, IsMessage: true},
			{Name: "peers", Number: 3, IsMap: true, MapKeyType: "string", MapValueType: "Endpoint", MapValueIsMessage: true},
			{Name: "tokens", Type: "string", Number: 4, IsRepeated: true, Annotations: redactSensAnn(false, -1)},
			{Name: "trace_id", Type: "string", Number: 200},
		}},
		{Name: "Secrets", Annotations: map[string]model.AnnotationValue{"sensitive_message": {IntValue: -1}}, Fields: []model.Field{
			{Name: "key", Type: "bytes", Number: 1},
			{Name: "code", Type: "string", Number: 2, IsOptional: true},
			{Name: "trace_id", Type: "string", Number: 200},
		}},
		{Name: "Endpoint", Fields: []model.Field{
			{Name: "password", Type: "string", Number: 1, Annotations: redactSensAnn(false, -1)},
		}},
	}}}
	ix := parser.NewSensitiveIndex(files, parser.NewMessageResolver(files))
	var b strings.Builder
	generateRedactHelpers(&b, files[0], ix)
	got := b.String()
	for _, want := range []string{
		"func RedactUniConfig(m *UniConfig) *UniConfig {",
		"out := proto.Clone(m).(*UniConfig)",
		"\tif m.Secrets != nil {\n\t\tRedactSecretsInPlace(m.Secrets)\n\t}\n",
		"\tfor _, v := range m.Peers {\n\t\tRedactEndpointInPlace(v)\n\t}\n",
		"\t\t\tm.Tokens[i] = \"REDACTED\"\n\t\t\tm.TokensRedacted = true\n",
		"\t\tm.Key = []byte(\"REDACTED\")\n\t\tm.KeyRedacted = true\n",
		"\tif m.Code != nil && *m.Code != \"\" {\n\t\tv := \"REDACTED\"\n\t\tm.Code = &v\n\t\tm.CodeRedacted = true\n",
		"\t\tm.Password = \"REDACTED\"\n\t\tm.PasswordRedacted = true\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, absent := range []string{"m.Name =", "TraceId", "NameRedacted"} {
		if strings.Contains(got, absent) {
			t.Errorf("unexpected %q in:\n%s", absent, got)
		}
	}
}

// A parent calls the child package's exported in-place redaction, qualified
// with the import alias the serial code uses (tacplus#929), and reads a oneof
// member through its getter.
func TestGenerateRedact_CrossPackageAndOneof(t *testing.T) {
	files := []model.ProtoFile{
		{Package: "x509", Messages: []model.Message{
			{Name: "Chain", Fields: []model.Field{
				{Name: "key", Type: "Key", TypePackage: "key", Number: 2, IsMessage: true},
				{Name: "keys", Type: "Key", TypePackage: "key", Number: 3, IsMessage: true, IsRepeated: true},
				{Name: "vault", Type: "Vault", TypePackage: "key", Number: 4, IsMessage: true, Annotations: redactSensAnn(false, -1)},
			}},
			{Name: "ServerMsg", Fields: []model.Field{
				{Name: "chain", Type: "Chain", Number: 1, IsMessage: true, IsOneOf: true, OneOfName: "msg"},
			}},
		}},
		{Package: "key", Messages: []model.Message{
			{Name: "Key", Fields: []model.Field{{Name: "base64", Type: "string", Number: 2, Annotations: redactSensAnn(false, -1)}}},
			{Name: "Vault", Fields: []model.Field{{Name: "dsn", Type: "string", Number: 1}}},
		}},
	}
	ix := parser.NewSensitiveIndex(files, parser.NewMessageResolver(files))
	var b strings.Builder
	generateRedactHelpers(&b, files[0], ix)
	got := b.String()
	for _, want := range []string{
		"\tif m.Key != nil {\n\t\tkey.RedactKeyInPlace(m.Key)\n\t}\n",
		"\tfor _, v := range m.Keys {\n\t\tkey.RedactKeyInPlace(v)\n\t}\n",
		"\tif m.Vault != nil {\n\t\tkey.RedactAllVaultInPlace(m.Vault)\n\t\tm.VaultRedacted = true\n\t}\n",
		"func RedactServerMsg(m *ServerMsg) *ServerMsg {",
		"\tif v := m.GetChain(); v != nil {\n\t\tRedactChainInPlace(v)\n\t}\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	var k strings.Builder
	generateRedactHelpers(&k, files[1], ix)
	for _, want := range []string{"func RedactKeyInPlace(m *Key) {", "func RedactAllVaultInPlace(m *Vault) {"} {
		if !strings.Contains(k.String(), want) {
			t.Errorf("the child package must export %q:\n%s", want, k.String())
		}
	}
}

// The validator names the field and the rule, never the value, and the
// verdict helper carries the parser's integer entropy table.
func TestGenerateSensitiveChecks(t *testing.T) {
	msg := model.Message{Name: "Secrets", Fields: []model.Field{
		{Name: "api_token", Type: "string", Number: 1, Annotations: redactSensAnn(true, -1)},
		{Name: "key", Type: "bytes", Number: 2, Annotations: redactSensAnn(false, 256)},
		{Name: "note", Type: "string", Number: 3, Annotations: redactSensAnn(false, -1)},
	}}
	var b strings.Builder
	if !writeGoSensitiveChecks(&b, msg) {
		t.Fatal("expected checks")
	}
	got := b.String()
	for _, want := range []string{
		`if len(m.GetApiToken()) == 0 {`,
		`"field Secrets.api_token (sensitive): required and empty"`,
		`switch tacplusSensitiveVerdict(m.GetApiToken(), false, 128) {`,
		`"field Secrets.api_token (sensitive): estimated entropy below 128 bits"`,
		`switch tacplusSensitiveVerdict(string(m.GetKey()), true, 256) {`,
		`"field Secrets.key (sensitive): a known placeholder value"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "GetNote") {
		t.Errorf("a redact-only sensitive field has no validation:\n%s", got)
	}
	var h strings.Builder
	generateSensitiveVerdictHelper(&h)
	if !strings.Contains(h.String(), "case 26:\n\t\t\tperChar = 4700439\n") || !strings.Contains(h.String(), `case "redacted", "changeme":`) {
		t.Errorf("verdict helper:\n%s", h.String())
	}
}

func TestGenerateRedact_CoveredOneofAndTimestamp(t *testing.T) {
	files := []model.ProtoFile{{Package: "demo", Messages: []model.Message{
		{Name: "Envelope", Annotations: map[string]model.AnnotationValue{"sensitive_message": {IntValue: -1}}, Fields: []model.Field{
			{Name: "pin", Type: "string", IsOneOf: true, OneOfName: "body", Number: 1},
			{Name: "question", Type: "Question", IsMessage: true, IsOneOf: true, OneOfName: "body", Number: 2},
			{Name: "created_at", Type: "Timestamp", TypePackage: "timestamppb", IsMessage: true, Number: 3},
		}},
		{Name: "Question", Fields: []model.Field{{Name: "text", Type: "string", Number: 1}}},
	}}}
	ix := parser.NewSensitiveIndex(files, parser.NewMessageResolver(files))
	plan := ix.Plan(&files[0].Messages[0], "demo", false)
	var b strings.Builder
	writeGoRedactInPlace(&b, plan, "RedactEnvelopeInPlace", "redacts Envelope")
	got := b.String()
	for _, want := range []string{
		`Envelope_Pin`,
		`"REDACTED"`,
		`m.PinRedacted = true`,
		`m.GetQuestion()`,
		`RedactAllQuestionInPlace(`,
		`m.QuestionRedacted = true`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in Envelope redaction", want)
		}
	}
	for _, absent := range []string{"m.Pin =", "CreatedAt", "Timestamp"} {
		if strings.Contains(got, absent) {
			t.Errorf("unexpected %q in Envelope redaction", absent)
		}
	}
}
