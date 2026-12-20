// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// Runtime coverage for the strict REST request decode (tacplus#1275) in the
// generated Go REST dispatch plane: a JSON key the request message does not
// declare, at any depth, is a 400 that names it, and the backend is never
// reached. A form_body route keeps the lenient decode
// (rest_browser_form_test.go), and so do config files.

package restdispatch_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	restdispatch "example.com/w2svalidate/model/s2sm/rest_dispatch"
	catalog "example.com/w2svalidate/model/types/services/catalog"
)

func TestGoRestStrictDecodeRefusesAnUnknownKey(t *testing.T) {
	dispatcher, backend := startBackend(t)
	for _, tc := range []struct{ name, body, key string }{
		{"top level", `{"owner":"owner@example.com","ownr":"x"}`, `unknown field \"ownr\"`},
		{"nested message", `{"owner":"owner@example.com","filter":{"tag":"a","tags":"b"}}`, `unknown field \"tags\"`},
		{"repeated message element", `{"owner":"owner@example.com","any_of":[{"tag":"a"},{"tga":"b"}]}`, `unknown field \"tga\"`},
		{"message field not an object", `{"owner":"owner@example.com","filter":"x"}`, `filter`},
		// protojson names the token, not the field, as serde does in Rust.
		{"repeated message field not an array", `{"owner":"owner@example.com","any_of":{"tga":"b"}}`, `unexpected token {`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := backend.unaryHits.Load()
			_, herr := restdispatch.Dispatch(context.Background(), dispatcher, unaryPath, []byte(tc.body), "req")
			if herr == nil || herr.Status != http.StatusBadRequest || !strings.Contains(herr.Body, tc.key) {
				t.Fatalf("want a 400 naming %s, got %+v", tc.key, herr)
			}
			if backend.unaryHits.Load() != before {
				t.Fatal("a request with an unknown key reached the backend")
			}
		})
	}
}

func TestGoRestStrictDecodeAcceptsDeclaredKeys(t *testing.T) {
	dispatcher, backend := startBackend(t)
	body := `{"owner":"owner@example.com","filter":{"tag":"a"},"any_of":[{"tag":"b"}]}`
	if _, herr := restdispatch.Dispatch(context.Background(), dispatcher, unaryPath, []byte(body), "req"); herr != nil {
		t.Fatalf("a body naming only declared keys must pass: %+v", herr)
	}
	if backend.unaryHits.Load() != 1 {
		t.Fatal("the valid request did not reach the backend")
	}
}

// The vectors the Java and Rust twins run too (rest_strict_decode_vectors.json,
// which run.sh copies beside this file): key spellings, and scalar containers
// and scalars given the wrong JSON shape. A language the case's refused does
// not name accepts the body.
func TestGoRestStrictDecodeVectors(t *testing.T) {
	data, err := os.ReadFile("rest_strict_decode_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []struct {
			Name    string            `json:"name"`
			Body    string            `json:"body"`
			Refused map[string]string `json:"refused"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Cases) == 0 {
		t.Fatal("no vectors")
	}
	dispatcher, backend := startBackend(t)
	for _, c := range file.Cases {
		t.Run(c.Name, func(t *testing.T) {
			before := backend.unaryHits.Load()
			_, herr := restdispatch.Dispatch(context.Background(), dispatcher, unaryPath, []byte(c.Body), "req")
			want, refused := c.Refused["go"]
			if !refused {
				if herr != nil {
					t.Fatalf("want the body accepted, got %+v", herr)
				}
				if backend.unaryHits.Load() != before+1 {
					t.Fatal("the accepted body did not reach the backend")
				}
				return
			}
			if herr == nil || herr.Status != http.StatusBadRequest || !strings.Contains(herr.Body, want) {
				t.Fatalf("want a 400 containing %q, got %+v", want, herr)
			}
			if backend.unaryHits.Load() != before {
				t.Fatal("a refused body reached the backend")
			}
		})
	}
}

// The lenient decode config files use is unchanged: it still drops the key.
func TestGoRestStrictDecodeLeavesTheLenientDecode(t *testing.T) {
	got, err := catalog.GetItemRequestFromJSON([]byte(`{"owner":"owner@example.com","ownr":"x"}`))
	if err != nil || got.GetOwner() != "owner@example.com" {
		t.Fatalf("the lenient decode must still drop an unknown key: %v %v", got, err)
	}
	if _, err := catalog.GetItemRequestFromJSONStrict([]byte(`{"owner":"owner@example.com","ownr":"x"}`)); err == nil {
		t.Fatal("the strict decode must refuse it")
	}
}
