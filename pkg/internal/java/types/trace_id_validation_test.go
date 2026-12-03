// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
)

const javaTraceIDCall = `Validation.validateTraceId(msg.getTraceId(), "trace_id");`

// The validators of a message carrying the injected trace_id (field 200) check
// its format through the shared Validation.validateTraceId, strict and at rest,
// and keep the field's other checks; an author's own trace_id at another number
// (TraceEvent.trace_id = 1, or any other) is not checked (#265).
func TestJavaValidationChecksInjectedTraceID(t *testing.T) {
	render := func(msg model.Message) string {
		t.Helper()
		var b strings.Builder
		if err := writeMessageValidation(&b, msg, "Outer", nil); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}

	injected := render(model.Message{Name: "TraceRequest", Fields: []model.Field{
		{Name: "name", Type: "string", Number: 1},
		{Name: "trace_id", Type: "string", Number: 200, Annotations: map[string]model.AnnotationValue{
			"assert_max_size": {Type: model.AnnotationTypeInt, IntValue: 64},
		}},
	}})
	if n := strings.Count(injected, javaTraceIDCall); n != 2 {
		t.Errorf("injected trace_id: %d calls of %s, want 2 (strict and at rest):\n%s", n, javaTraceIDCall, injected)
	}
	if !strings.Contains(injected, "field traceId exceeds max size of 64 bytes") {
		t.Errorf("injected trace_id lost its assert_max_size check:\n%s", injected)
	}
	if strings.Contains(injected, "// No validations defined") {
		t.Errorf("a validator checking trace_id says it has no validations:\n%s", injected)
	}

	for _, number := range []int{1, 7} {
		own := render(model.Message{Name: "TraceEvent", Fields: []model.Field{
			{Name: "trace_id", Type: "string", Number: number},
		}})
		if strings.Contains(own, "validateTraceId") {
			t.Errorf("trace_id = %d is the author's own, yet checked:\n%s", number, own)
		}
	}
	other := render(model.Message{Name: "Other", Fields: []model.Field{
		{Name: "span_id", Type: "string", Number: 200},
	}})
	if strings.Contains(other, "validateTraceId") {
		t.Errorf("field 200 not named trace_id is checked:\n%s", other)
	}
}

// The generated Validation.validateTraceId, compiled and run with the real JDK
// over the shared vectors (cross-test/fixtures/trace_id_vectors.json): each
// value reaches its expect, and a refusal names the field and the reason and
// never echoes the value.
func TestGeneratedJavaTraceIdVectors(t *testing.T) {
	for _, tool := range []string{"javac", "java"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed; skipping the executable trace id check", tool)
		}
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "cross-test", "fixtures", "trace_id_vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []struct {
			Name   string `json:"name"`
			Value  string `json:"value"`
			Expect string `json:"expect"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Cases) == 0 {
		t.Fatal("fixture has no cases")
	}

	dir := t.TempDir()
	if err := generateValidators(dir, &tactype.Config{JavaPackageBase: "com.example"}); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "src", "main", "java")
	errDir := filepath.Join(src, "com", "example", "types", "sys", "errors")
	if err := os.MkdirAll(errDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stub := `package com.example.types.sys.errors;
public class ProtoException extends RuntimeException {
    public static final int INVALID_ARGUMENT = 3;
    public ProtoException(int code, String message) { super(message); }
    public ProtoException(int code, String message, Throwable cause) { super(message, cause); }
}
`
	if err := os.WriteFile(filepath.Join(errDir, "ProtoException.java"), []byte(stub), 0o644); err != nil {
		t.Fatal(err)
	}
	var values strings.Builder
	for _, c := range fixture.Cases {
		fmt.Fprintf(&values, "            %s,\n", javaStringLiteral(c.Value))
	}
	main := `package com.example.utils;
import com.example.types.sys.errors.ProtoException;
public class Main {
    public static void main(String[] args) throws Exception {
        java.io.PrintStream out = new java.io.PrintStream(System.out, true, "UTF-8");
        for (String v : new String[] {
` + values.String() + `        }) {
            String verdict = "ok";
            try {
                Validation.validateTraceId(v, "trace_id");
            } catch (ProtoException e) {
                String m = e.getMessage();
                String prefix = "field trace_id: ";
                verdict = m.startsWith(prefix) && !m.contains(v) ? m.substring(prefix.length()) : "bad message: " + m;
            }
            out.println(verdict);
        }
    }
}
`
	utilsDir := filepath.Join(src, "com", "example", "utils")
	if err := os.WriteFile(filepath.Join(utilsDir, "Main.java"), []byte(main), 0o644); err != nil {
		t.Fatal(err)
	}
	classes := filepath.Join(dir, "classes")
	files := []string{
		filepath.Join(errDir, "ProtoException.java"),
		filepath.Join(utilsDir, "Validation.java"),
		filepath.Join(utilsDir, "PublicSuffixList.java"),
		filepath.Join(utilsDir, "Main.java"),
	}
	if out, err := exec.Command("javac", append([]string{"-encoding", "UTF-8", "-d", classes}, files...)...).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, out)
	}
	out, err := exec.Command("java", "-Dstdout.encoding=UTF-8", "-cp", classes, "com.example.utils.Main").CombinedOutput()
	if err != nil {
		t.Fatalf("java: %v\n%s", err, out)
	}
	got := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(got) != len(fixture.Cases) {
		t.Fatalf("%d outcomes for %d cases:\n%s", len(got), len(fixture.Cases), out)
	}
	for i, c := range fixture.Cases {
		if got[i] != c.Expect {
			t.Errorf("%s (%q): got %q, want %q", c.Name, c.Value, got[i], c.Expect)
		}
	}
}
