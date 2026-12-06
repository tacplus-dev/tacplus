// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

// The go leg of the trace-id gate (issue #265): the GENERATED validation of
// TraceIdRequest/TraceIdResponse against cross-test/fixtures/trace_id_vectors.json.
// run.sh copies this file into the generated traceidclient types package.
package traceidclient_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	model "gitlab.com/example/tacplus/traceid/traceidclient/model/types/traceid/traceidclient"
)

func TestTraceIdVectors(t *testing.T) {
	path := os.Getenv("TRACE_ID_VECTOR_FIXTURE")
	if path == "" {
		t.Fatal("TRACE_ID_VECTOR_FIXTURE is not set")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var v struct {
		Cases []struct {
			Name   string `json:"name"`
			Value  string `json:"value"`
			Expect string `json:"expect"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	if len(v.Cases) == 0 {
		t.Fatal("fixture has no cases")
	}
	accepted := 0
	for _, c := range v.Cases {
		// The request and the response each run their own generated validation.
		for kind, err := range map[string]error{
			"TraceIdRequest":  model.ValidateTraceIdRequest(&model.TraceIdRequest{Name: "n", TraceId: c.Value}),
			"TraceIdResponse": model.ValidateTraceIdResponse(&model.TraceIdResponse{Name: "n", TraceId: c.Value}),
		} {
			switch {
			case c.Expect == "ok" && err != nil:
				t.Errorf("%s (%s): expected ok, got %v", c.Name, kind, err)
			case c.Expect == "ok":
			case err == nil:
				t.Errorf("%s (%s): expected %q, but validation passed", c.Name, kind, c.Expect)
			case !strings.Contains(err.Error(), "trace_id") || !strings.Contains(err.Error(), c.Expect):
				t.Errorf("%s (%s): expected a trace_id %q refusal, got %v", c.Name, kind, c.Expect, err)
			case strings.Contains(err.Error(), c.Value):
				t.Errorf("%s (%s): the refusal carries the value: %v", c.Name, kind, err)
			}
		}
		if c.Expect == "ok" {
			accepted++
		}
	}
	fmt.Printf("trace-id go: %d cases, %d accepted\n", len(v.Cases), accepted)
}
