// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
)

// The injected trace_id (field 200) is checked by the generated
// checkTraceIdFormat helper; an author's own trace_id at another number is not
// (#265).
func TestTypeScriptValidationChecksInjectedTraceIDFormat(t *testing.T) {
	render := func(msg model.Message) string {
		var b strings.Builder
		if err := generateTypeScriptValidationFunction(&b, msg, nil); err != nil {
			t.Fatalf("generateTypeScriptValidationFunction: %v", err)
		}
		return b.String()
	}

	injected := render(model.Message{Name: "Traced", Fields: []model.Field{
		{Name: "name", Type: "string", Number: 1},
		{Name: "trace_id", Type: "string", Number: 200},
	}})
	for _, want := range []string{
		"// Validate traceId (format, #265)",
		"checkTraceIdFormat(m.traceId);",
		// The default bound is kept alongside the format check.
		"// Validate traceId (default max size: 32768 bytes)",
	} {
		if !strings.Contains(injected, want) {
			t.Fatalf("rendered TypeScript validation missing %q:\n%s", want, injected)
		}
	}

	// TraceRequest keeps its own assert_max_size next to the format check.
	sized := render(model.Message{Name: "TraceRequest", Fields: []model.Field{
		{Name: "trace_id", Type: "string", Number: 200, Annotations: map[string]model.AnnotationValue{
			"assert_max_size": {Type: model.AnnotationTypeInt, IntValue: 64},
		}},
	}})
	for _, want := range []string{"// Validate traceId (assert_max_size: 64 bytes)", "checkTraceIdFormat(m.traceId);"} {
		if !strings.Contains(sized, want) {
			t.Fatalf("rendered TypeScript validation missing %q:\n%s", want, sized)
		}
	}

	own := render(model.Message{Name: "TraceEvent", Fields: []model.Field{
		{Name: "trace_id", Type: "string", Number: 1},
	}})
	if strings.Contains(own, "checkTraceIdFormat") {
		t.Fatalf("a trace_id at another number must not get the format check:\n%s", own)
	}
}

// The helper is emitted once per file, and only in a file with a message that
// carries the injected trace_id.
func TestTypeScriptValidationEmitsTraceIDHelperOnce(t *testing.T) {
	traced := model.Message{Name: "A", Fields: []model.Field{{Name: "trace_id", Type: "string", Number: 200}}}
	other := model.Message{Name: "B", Fields: []model.Field{{Name: "trace_id", Type: "string", Number: 200}}}
	var b strings.Builder
	if err := writeSerializationAndValidation(&b, model.ProtoFile{Messages: []model.Message{traced, other}}); err != nil {
		t.Fatalf("writeSerializationAndValidation: %v", err)
	}
	if n := strings.Count(b.String(), "function checkTraceIdFormat("); n != 1 {
		t.Fatalf("want checkTraceIdFormat defined once, got %d", n)
	}

	var none strings.Builder
	untraced := model.Message{Name: "TraceEvent", Fields: []model.Field{{Name: "trace_id", Type: "string", Number: 1}}}
	if err := writeSerializationAndValidation(&none, model.ProtoFile{Messages: []model.Message{untraced}}); err != nil {
		t.Fatalf("writeSerializationAndValidation: %v", err)
	}
	if strings.Contains(none.String(), "checkTraceIdFormat") {
		t.Fatalf("a file without the injected trace_id must not carry the helper")
	}
}

// Executes the helper with the real node (which strips the TypeScript types)
// over the shared fixture: ok values pass, the others are refused naming
// trace_id and the reason, never echoing the value.
func TestGeneratedTypeScriptTraceIDHelperMatchesVectors(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed; skipping the executable trace_id check")
	}
	if out, _ := exec.Command("node", "-p", "Boolean(process.features.typescript)").Output(); strings.TrimSpace(string(out)) != "true" {
		t.Skip("this node does not strip TypeScript types; skipping the executable trace_id check")
	}
	fixture, err := filepath.Abs("../../../../cross-test/fixtures/trace_id_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var helper strings.Builder
	writeTsTraceIDHelper(&helper)
	program := `import { readFileSync } from 'node:fs';
function newErrMissingInvalidData(_cause: Error | undefined, message: string): Error { return new Error(message); }
` + helper.String() + `
const { cases } = JSON.parse(readFileSync(process.argv[2], 'utf8'));
const bad: string[] = [];
for (const c of cases) {
	let msg = '';
	try { checkTraceIdFormat(c.value); } catch (e) { msg = (e as Error).message; }
	if (c.expect === 'ok' ? msg !== '' : !(msg.includes('trace_id') && msg.includes(c.expect) && (c.value === '' || !msg.includes(c.value)))) {
		bad.push(c.name + ': ' + JSON.stringify(msg));
	}
}
if (bad.length > 0) { console.log(bad.join('\n')); process.exit(1); }
console.log(cases.length + ' cases');
`
	src := filepath.Join(t.TempDir(), "check.ts")
	if err := os.WriteFile(src, []byte(program), 0o644); err != nil {
		t.Fatalf("write check.ts: %v", err)
	}
	out, err := exec.Command("node", src, fixture).CombinedOutput()
	if err != nil {
		t.Fatalf("trace_id vectors failed: %v\n%s\n%s", err, out, program)
	}
}
