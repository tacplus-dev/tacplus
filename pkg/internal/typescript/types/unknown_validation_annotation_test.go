// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
)

// go, java, python and rust all treat an unknown VALIDATION annotation as a hard
// error (OF-26d): the generator has no template for it, so the declared
// constraint would be dropped and the target would accept requests every other
// language rejects. TypeScript alone printed a stderr warning and carried on —
// nothing fails on a warning, and TS client-side request validation is a live
// surface.
func TestTypeScriptUnknownValidationAnnotationIsFatal(t *testing.T) {
	for _, annotation := range []string{"assert_not_a_real_constraint", "required_if_not_a_real_constraint"} {
		msg := model.Message{
			Name: "Widget",
			Fields: []model.Field{{
				Name: "name",
				Type: "string",
				Annotations: map[string]model.AnnotationValue{
					annotation: {Type: model.AnnotationTypeString, StringValue: "x"},
				},
			}},
		}
		var b strings.Builder
		err := generateTypeScriptValidationFunction(&b, msg, nil)
		if err == nil {
			t.Errorf("%s: expected a hard error, got nil (constraint silently dropped)", annotation)
			continue
		}
		if !strings.Contains(err.Error(), "unsupported validation annotation") {
			t.Errorf("%s: unexpected error text %q", annotation, err)
		}
	}
}

// A non-validation annotation must still fall through without failing the build:
// those are consumed by other generators, not by the validation emitter.
func TestTypeScriptNonValidationAnnotationIsNotFatal(t *testing.T) {
	msg := model.Message{
		Name: "Widget",
		Fields: []model.Field{{
			Name: "name",
			Type: "string",
			Annotations: map[string]model.AnnotationValue{
				"record_key": {Type: model.AnnotationTypeBool, BoolValue: true},
			},
		}},
	}
	var b strings.Builder
	if err := generateTypeScriptValidationFunction(&b, msg, nil); err != nil {
		t.Fatalf("non-validation annotation must not fail generation: %v", err)
	}
}

// accounting_safe (read by parser.ValidateAccountingSafe) produces no validation
// code; it must be skipped without the unknown-annotation warning.
func TestTypeScriptAccountingSafeIsSkippedSilently(t *testing.T) {
	msg := model.Message{
		Name: "TokenExchanged",
		Fields: []model.Field{{
			Name: "subject",
			Type: "string",
			Annotations: map[string]model.AnnotationValue{
				"accounting_safe": {Type: model.AnnotationTypeBool, BoolValue: true},
			},
		}},
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = w
	var b strings.Builder
	genErr := generateTypeScriptValidationFunction(&b, msg, nil)
	os.Stderr = stderr
	w.Close()
	out, _ := io.ReadAll(r)
	if genErr != nil {
		t.Fatalf("generateTypeScriptValidationFunction: %v", genErr)
	}
	if strings.Contains(string(out), "accounting_safe") {
		t.Fatalf("expected no warning for accounting_safe, got %q", out)
	}
}

// (spec.sensitive) / (spec.not_sensitive) drive Redact<T> in the full-service
// languages and produce no TypeScript validation; the sys protos carry both
// (tacplus#929), so every TypeScript build would warn on them.
func TestTypeScriptSensitiveAnnotationsAreSkippedSilently(t *testing.T) {
	msg := model.Message{
		Name: "Config",
		Fields: []model.Field{
			{Name: "anonymize_hmac_key", Type: "bytes", Annotations: map[string]model.AnnotationValue{
				"sensitive": {Type: model.AnnotationTypeBool, IntValue: -1},
			}},
			{Name: "k8s_token_file", Type: "string", Annotations: map[string]model.AnnotationValue{
				"not_sensitive": {Type: model.AnnotationTypeBool, BoolValue: true},
			}},
		},
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = w
	var b strings.Builder
	genErr := generateTypeScriptValidationFunction(&b, msg, nil)
	os.Stderr = stderr
	w.Close()
	out, _ := io.ReadAll(r)
	if genErr != nil {
		t.Fatalf("generateTypeScriptValidationFunction: %v", genErr)
	}
	if strings.Contains(string(out), "sensitive") {
		t.Fatalf("expected no warning for sensitive / not_sensitive, got %q", out)
	}
}
