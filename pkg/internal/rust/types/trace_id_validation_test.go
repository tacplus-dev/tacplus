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

// traceIDTestFile has the injected trace_id (field 200) on Traced, and an
// author's own trace_id at another number on Event, which is not checked.
var traceIDTestFile = model.ProtoFile{Messages: []model.Message{
	{Name: "Traced", Fields: []model.Field{
		{Name: "name", Type: "string", Number: 1},
		{Name: "trace_id", Type: "string", Number: 200},
	}},
	{Name: "Event", Fields: []model.Field{
		{Name: "trace_id", Type: "string", Number: 1},
	}},
}}

// The generated validation checks the injected trace_id's format with one
// helper per module, and only that field (#265).
func TestRustValidationChecksInjectedTraceID(t *testing.T) {
	var b strings.Builder
	writeValidation(&b, traceIDTestFile)
	code := b.String()

	if n := strings.Count(code, "fn tacplus_check_trace_id("); n != 1 {
		t.Fatalf("want the trace id helper emitted once, got %d:\n%s", n, code)
	}
	// validate and validate_at_rest of Traced; never Event.
	if n := strings.Count(code, "tacplus_check_trace_id(&self.trace_id)"); n != 2 {
		t.Fatalf("want the trace id checked by Traced's two validators, got %d:\n%s", n, code)
	}
	if !strings.Contains(code, `.map_err(|e| format!("field trace_id: {}", e))?;`) {
		t.Fatalf("trace id refusal must name the field and the reason:\n%s", code)
	}

	// A module with no injected trace_id carries no helper (dead_code).
	var none strings.Builder
	writeValidation(&none, model.ProtoFile{Messages: traceIDTestFile.Messages[1:]})
	if strings.Contains(none.String(), "tacplus_check_trace_id") {
		t.Fatalf("helper emitted for a module without the injected trace_id:\n%s", none.String())
	}
}

// The generated validation, compiled warning-free by the real rustc, reaches
// every expect of the shared fixture cross-test/fixtures/trace_id_vectors.json,
// and its refusal never contains the value (#265).
func TestGeneratedRustTraceIDMatchesFixture(t *testing.T) {
	if _, err := exec.LookPath("rustc"); err != nil {
		t.Skip("rustc not installed; skipping the executable trace id check")
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "cross-test", "fixtures", "trace_id_vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []struct{ Name, Value, Expect string }
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Cases) == 0 {
		t.Fatal("fixture has no cases")
	}

	var b strings.Builder
	writeValidation(&b, traceIDTestFile)
	var values strings.Builder
	for _, c := range fixture.Cases {
		// Go's %q of a valid UTF-8 string is a valid Rust literal for these values.
		fmt.Fprintf(&values, "        %q,\n", c.Value)
	}
	program := `#[derive(Default)]
struct Traced {
    name: String,
    trace_id: String,
}

#[derive(Default)]
struct Event {
    trace_id: String,
}

` + b.String() + `
fn main() {
    let _ = Event::default().validate();
    let _ = Event::default().validate_at_rest();
    for v in [
` + values.String() + `    ] {
        let m = Traced { name: String::new(), trace_id: v.to_string() };
        let at_rest = m.validate_at_rest();
        match m.validate() {
            Ok(()) => println!("ok"),
            Err(e) => {
                if !v.is_empty() && e.contains(v) {
                    println!("leaked");
                } else if at_rest.as_ref().err() != Some(&e) {
                    println!("at rest differs");
                } else {
                    println!("{}", e);
                }
            }
        }
    }
}
`
	dir := t.TempDir()
	src := filepath.Join(dir, "main.rs")
	if err := os.WriteFile(src, []byte(program), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "check")
	if out, err := exec.Command("rustc", "--edition", "2021", "-D", "warnings", "-o", bin, src).CombinedOutput(); err != nil {
		t.Fatalf("rustc on the generated validation failed: %v\n%s\n%s", err, out, program)
	}
	out, err := exec.Command(bin).Output()
	if err != nil {
		t.Fatalf("running the generated validation: %v", err)
	}
	got := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(got) != len(fixture.Cases) {
		t.Fatalf("got %d outcomes for %d cases:\n%s", len(got), len(fixture.Cases), out)
	}
	for i, c := range fixture.Cases {
		want := "ok"
		if c.Expect != "ok" {
			want = "field trace_id: " + c.Expect
		}
		if got[i] != want {
			t.Errorf("%s: got %q, want %q", c.Name, got[i], want)
		}
	}
}
