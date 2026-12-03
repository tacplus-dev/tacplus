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
)

// #265: the generated validation of a message carrying the injected trace_id
// (field 200) checks its format, and only that field's: an author's own
// trace_id at another number, and TraceEvent's trace_id = 1, are not checked.
func TestGoValidationChecksOnlyInjectedTraceID(t *testing.T) {
	str := func(name string, number int) model.Field {
		return model.Field{Name: name, Type: "string", Number: number}
	}
	traced := model.Message{Name: "Traced", Fields: []model.Field{str("name", 1), str("trace_id", 200)}}
	ownField := model.Message{Name: "Own", Fields: []model.Field{str("trace_id", 7)}}
	traceEvent := model.Message{Name: "TraceEvent", Fields: []model.Field{str("trace_id", 1)}}
	for _, tc := range []struct {
		msg  model.Message
		want int // strict + at-rest
	}{{traced, 2}, {ownField, 0}, {traceEvent, 0}} {
		var b strings.Builder
		if err := generateValidationHelpers(&b, tc.msg); err != nil {
			t.Fatalf("%s: %v", tc.msg.Name, err)
		}
		if got := strings.Count(b.String(), "tacplusTraceIDProblem(m.GetTraceId())"); got != tc.want {
			t.Errorf("%s: %d trace id checks, want %d\n%s", tc.msg.Name, got, tc.want, b.String())
		}
	}
}

// The generated trace id check, executed with the real Go toolchain over the
// shared fixture: each case reaches its expect, and a refusal names trace_id
// and the reason and never carries the value.
func TestGeneratedGoTraceIDCheckMatchesVectors(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed; skipping the executable trace id check")
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "cross-test", "fixtures", "trace_id_vectors.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fixture struct {
		Cases []struct{ Name, Value, Expect string } `json:"cases"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	if len(fixture.Cases) == 0 {
		t.Fatal("fixture has no cases")
	}

	msg := model.Message{Name: "Traced", Fields: []model.Field{{Name: "trace_id", Type: "string", Number: 200}}}
	var checks strings.Builder
	if !writeGoTraceIDCheck(&checks, msg) {
		t.Fatal("writeGoTraceIDCheck emitted nothing for a message with field 200")
	}
	var helper strings.Builder
	generateTraceIDValidationHelper(&helper)

	var values strings.Builder
	for _, c := range fixture.Cases {
		fmt.Fprintf(&values, "\t%q,\n", c.Value)
	}
	program := `package main

import (
	"errors"
	"fmt"
)

func newErr(_ error, format string, args ...any) error { return errors.New(fmt.Sprintf(format, args...)) }

type msg struct{ traceID string }

func (m *msg) GetTraceId() string { return m.traceID }

func check(m *msg) error {
` + strings.ReplaceAll(checks.String(), "protoerrors.NewErrMissingInvalidData", "newErr") + `	return nil
}

` + helper.String() + `
func main() {
	for _, v := range []string{
` + values.String() + `	} {
		if err := check(&msg{traceID: v}); err != nil {
			fmt.Println(err.Error())
		} else {
			fmt.Println("ok")
		}
	}
}
`
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte(program), 0o644); err != nil {
		t.Fatalf("write main.go: %v", err)
	}
	out, err := exec.Command("go", "run", src).CombinedOutput()
	if err != nil {
		t.Fatalf("go run on the generated check failed: %v\n%s\n--- program ---\n%s", err, out, program)
	}
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(lines) != len(fixture.Cases) {
		t.Fatalf("got %d results for %d cases:\n%s", len(lines), len(fixture.Cases), out)
	}
	for i, c := range fixture.Cases {
		got := lines[i]
		switch {
		case c.Expect == "ok":
			if got != "ok" {
				t.Errorf("%s: want ok, got %q", c.Name, got)
			}
		case got == "ok":
			t.Errorf("%s: want %q, got ok", c.Name, c.Expect)
		case !strings.Contains(got, "trace_id") || !strings.HasSuffix(got, ": "+c.Expect):
			t.Errorf("%s: want a trace_id refusal for %q, got %q", c.Name, c.Expect, got)
		case strings.Contains(got, c.Value):
			t.Errorf("%s: the refusal %q carries the value", c.Name, got)
		}
	}
}
