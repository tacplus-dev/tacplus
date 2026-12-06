// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
)

// The injected trace_id (field 200) is checked by the generated
// _validate_trace_id helper; an author's own trace_id at another number is not
// (#265).
func TestPythonValidationChecksInjectedTraceIDFormat(t *testing.T) {
	render := func(msg model.Message) string {
		blocks, err := buildValidationBlocks(msg, nil)
		if err != nil {
			t.Fatalf("buildValidationBlocks: %v", err)
		}
		var b strings.Builder
		for _, block := range blocks {
			b.WriteString(block.Code)
		}
		return b.String()
	}

	injected := render(model.Message{Name: "Traced", Fields: []model.Field{
		{Name: "name", Type: "string", Number: 1},
		{Name: "trace_id", Type: "string", Number: 200},
	}})
	for _, want := range []string{
		"# Validate trace_id (format, #265)",
		"_validate_trace_id(msg.trace_id)",
		// The default bound is kept alongside the format check.
		"# Validate trace_id (default max size: 32768 bytes)",
	} {
		if !strings.Contains(injected, want) {
			t.Fatalf("rendered Python validation missing %q:\n%s", want, injected)
		}
	}

	// TraceRequest keeps its own assert_max_size next to the format check.
	sized := render(model.Message{Name: "TraceRequest", Fields: []model.Field{
		{Name: "trace_id", Type: "string", Number: 200, Annotations: map[string]model.AnnotationValue{
			"assert_max_size": {Type: model.AnnotationTypeInt, IntValue: 64},
		}},
	}})
	for _, want := range []string{"# Validate trace_id (assert_max_size: 64 bytes)", "_validate_trace_id(msg.trace_id)"} {
		if !strings.Contains(sized, want) {
			t.Fatalf("rendered Python validation missing %q:\n%s", want, sized)
		}
	}

	own := render(model.Message{Name: "TraceEvent", Fields: []model.Field{
		{Name: "trace_id", Type: "string", Number: 1},
	}})
	if strings.Contains(own, "_validate_trace_id") {
		t.Fatalf("a trace_id at another number must not get the format check:\n%s", own)
	}
}

func TestPythonValidationEmitsTraceIDHelper(t *testing.T) {
	var b strings.Builder
	pf := model.ProtoFile{Messages: []model.Message{{Name: "Traced", Fields: []model.Field{
		{Name: "trace_id", Type: "string", Number: 200},
	}}}}
	if err := writeValidation(&b, pf); err != nil {
		t.Fatalf("writeValidation: %v", err)
	}
	rendered := b.String()
	if n := strings.Count(rendered, "def _validate_trace_id("); n != 1 {
		t.Fatalf("want _validate_trace_id defined once, got %d:\n%s", n, rendered)
	}
	for _, want := range []string{
		`_TRACE_ID_ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"`,
		`raise invalid_argument("field trace_id: invalid character")`,
		`raise invalid_argument("field trace_id: wrong length")`,
		`raise invalid_argument("field trace_id: low entropy")`,
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered Python helper missing %q", want)
		}
	}
	// The refusal never echoes the value.
	helper := rendered[strings.Index(rendered, "def _validate_trace_id("):]
	if strings.Contains(helper, "{trace_id}") {
		t.Fatalf("_validate_trace_id must not interpolate the value:\n%s", helper)
	}
}
