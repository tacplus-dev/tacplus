// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

// The go leg of the trace-token gate (issue #265): the generated
// VerifyTraceToken against cross-test/fixtures/trace_token_vectors.json.
// run.sh copies this file into the generated chassis/token package.
package token_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	wrapperJwk "gitlab.com/example/tacplus/tracetoken/tracetokenclient/model/chassis/jwk"
	wrapperToken "gitlab.com/example/tacplus/tracetoken/tracetokenclient/model/chassis/token"
	protoerrors "gitlab.com/example/tacplus/tracetoken/tracetokenclient/model/types/sys/errors"
	jwkpb "gitlab.com/example/tacplus/tracetoken/tracetokenclient/model/types/sys/jwk"
	keypb "gitlab.com/example/tacplus/tracetoken/tracetokenclient/model/types/sys/key"
)

type vectors struct {
	Now   int64               `json:"now"`
	Jwks  []map[string]string `json:"jwks"`
	Cases []struct {
		Name   string `json:"name"`
		Token  string `json:"token"`
		Expect string `json:"expect"`
		Claims *struct {
			TraceID   string `json:"trace_id"`
			Scope     string `json:"scope"`
			Requester string `json:"requester"`
			Iat       int64  `json:"iat"`
			Exp       int64  `json:"exp"`
		} `json:"claims"`
	} `json:"cases"`
	Callers []struct {
		Name  string `json:"name"`
		Token string `json:"token"`
		Tid   string `json:"tid"`
		Peer  string `json:"peer"`
	} `json:"callers"`
}

func TestTraceTokenVectors(t *testing.T) {
	path := os.Getenv("TRACE_TOKEN_VECTOR_FIXTURE")
	if path == "" {
		t.Fatal("TRACE_TOKEN_VECTOR_FIXTURE is not set")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var v vectors
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	keys := map[string]*wrapperJwk.ImmutableJwk{}
	for _, m := range v.Jwks {
		kty := map[string]keypb.KeyType{"RSA": keypb.KeyType_KEY_TYPE_RSA, "EC": keypb.KeyType_KEY_TYPE_EC, "OKP": keypb.KeyType_KEY_TYPE_OKP}[m["kty"]]
		jwk, err := wrapperJwk.NewImmutableJwk(&jwkpb.Jwk{Kty: kty, Kid: m["kid"], N: m["n"], E: m["e"], Crv: m["crv"], X: m["x"], Y: m["y"]})
		if err != nil {
			t.Fatalf("jwk %s: %v", m["kid"], err)
		}
		keys[m["kid"]] = jwk
	}
	keyFor := func(kid string) (*wrapperJwk.ImmutableJwk, error) {
		if k, ok := keys[kid]; ok {
			return k, nil
		}
		return nil, protoerrors.NewErrNotFound("no key")
	}
	now := time.Unix(v.Now, 0)
	accepted := 0
	for _, c := range v.Cases {
		got, err := wrapperToken.VerifyTraceToken(c.Token, keyFor, now)
		if c.Expect == "accept" {
			if err != nil {
				t.Errorf("%s: expected accept, got %v", c.Name, err)
				continue
			}
			w := c.Claims
			if got.GetId() != w.TraceID || got.GetScope() != w.Scope || got.GetRequester() != w.Requester || got.GetIat() != w.Iat || got.GetExp() != w.Exp {
				t.Errorf("%s: claims %v, want %+v", c.Name, got, *w)
			}
			accepted++
			continue
		}
		if err == nil {
			t.Errorf("%s: expected %q, but the token verified", c.Name, c.Expect)
			continue
		}
		if !strings.Contains(err.Error(), "trace token: "+c.Expect) {
			t.Errorf("%s: error %q does not name %q", c.Name, err, c.Expect)
		}
		if c.Token != "" && strings.Contains(err.Error(), c.Token) {
			t.Errorf("%s: error echoes the token", c.Name)
		}
	}
	for _, c := range v.Callers {
		tw, err := wrapperToken.ParseToken(c.Token)
		if err != nil {
			t.Errorf("caller %s: parse: %v", c.Name, err)
			continue
		}
		if tid, peer := tw.TraceCaller(); tid != c.Tid || peer != c.Peer {
			t.Errorf("caller %s: TraceCaller() = (%q, %q), want (%q, %q)", c.Name, tid, peer, c.Tid, c.Peer)
		}
	}
	if tid, peer := (*wrapperToken.TokenWrapper)(nil).TraceCaller(); tid != "" || peer != "" {
		t.Errorf("nil token: TraceCaller() = (%q, %q), want empty", tid, peer)
	}
	t.Logf("trace-token go: %d cases, %d accepted, %d callers", len(v.Cases), accepted, len(v.Callers))
}
