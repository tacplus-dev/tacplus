// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

// Command genvectors writes cross-test/fixtures/trace_token_vectors.json, the
// one fixture every generated language's trace token verification reads
// (issue #265).
//
// Every token is signed here, once, so no language test signs anything: each
// builds the fixture's JWKS, verifies the case's token at the fixture's `now`
// and must reach the case's expect. The keys are throwaway and generated fresh
// on every run; only their public halves are written, so re-running replaces
// the whole fixture.
//
//	go run ./cross-test/trace-token/genvectors
package main

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"math/big"
	"os"
	"strings"
)

// now is 2027-01-01T00:00:00Z, the instant every case is verified at.
const now = 1798761600

type fixtureCase struct {
	Name   string          `json:"name"`
	Token  string          `json:"token"`
	Expect string          `json:"expect"`
	Claims *expectedClaims `json:"claims,omitempty"`
}

type expectedClaims struct {
	TraceID   string `json:"trace_id"`
	Scope     string `json:"scope"`
	Requester string `json:"requester"`
	Iat       int64  `json:"iat"`
	Exp       int64  `json:"exp"`
}

// callerCase is a verified caller's token and what a trace event says of it
// (#265): its tid and its compact subject.
type callerCase struct {
	Name  string `json:"name"`
	Token string `json:"token"`
	Tid   string `json:"tid"`
	Peer  string `json:"peer"`
}

type fixture struct {
	Comment string              `json:"_comment"`
	Now     int64               `json:"now"`
	Jwks    []map[string]string `json:"jwks"`
	Cases   []fixtureCase       `json:"cases"`
	Callers []callerCase        `json:"callers"`
}

var b64 = base64.RawURLEncoding

func part(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b64.EncodeToString(raw)
}

// rawPart encodes literal JSON text, for claims json.Marshal cannot express
// (a float exp, a key order).
func rawPart(s string) string { return b64.EncodeToString([]byte(s)) }

type signer struct {
	okp   ed25519.PrivateKey
	other ed25519.PrivateKey
	p256  *ecdsa.PrivateKey
}

func (s signer) eddsa(key ed25519.PrivateKey, header, payload string) string {
	in := header + "." + payload
	return in + "." + b64.EncodeToString(ed25519.Sign(key, []byte(in)))
}

func (s signer) es256(header, payload string) string {
	in := header + "." + payload
	sum := sha256.Sum256([]byte(in))
	r, sv, err := ecdsa.Sign(rand.Reader, s.p256, sum[:])
	if err != nil {
		panic(err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	sv.FillBytes(sig[32:])
	return in + "." + b64.EncodeToString(sig)
}

func claims(traceID, scope, requester string, iat, exp int64) map[string]any {
	return map[string]any{"aud": "trace", "trace_id": traceID, "scope": scope, "requester": requester, "iat": iat, "exp": exp}
}

func with(m map[string]any, k string, v any) map[string]any {
	out := map[string]any{}
	for kk, vv := range m {
		out[kk] = vv
	}
	if v == nil {
		delete(out, k)
	} else {
		out[k] = v
	}
	return out
}

func main() {
	out := flag.String("out", "cross-test/fixtures/trace_token_vectors.json", "fixture path")
	flag.Parse()

	_, okp, err := ed25519.GenerateKey(rand.Reader)
	check(err)
	_, other, err := ed25519.GenerateKey(rand.Reader)
	check(err)
	p256, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	check(err)
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	check(err)
	s := signer{okp: okp, other: other, p256: p256}

	okpHeader := part(map[string]string{"alg": "EdDSA", "kid": "kernel-okp"})
	ecHeader := part(map[string]string{"alg": "ES256", "kid": "kernel-ec"})
	const (
		id   = "okSty4Lx0b2iMa8ciGOpGQ"
		id2  = "FS1sXv1cuNdcH8pXKv8mdw"
		tid  = "acme0001"
		user = "/users/d4f2k8m1q9z7x3c5v0b6"
		svc  = "/tenants/acme0001/services/skipper"
		// A tenant's cred_pair, as kernel names its requester (kernel d436808).
		pair = "/tenants/acme0001/credentials/cred-pair/cp-e2e-alpha"
	)
	iat := int64(now - 600)
	exp := iat + 3600
	good := claims(id, tid, user, iat, exp)
	ok := func(name, token string, c map[string]any) fixtureCase {
		return fixtureCase{Name: name, Token: token, Expect: "accept", Claims: &expectedClaims{
			TraceID: c["trace_id"].(string), Scope: c["scope"].(string), Requester: c["requester"].(string),
			Iat: c["iat"].(int64), Exp: c["exp"].(int64),
		}}
	}
	refuse := func(name, token, reason string) fixtureCase {
		return fixtureCase{Name: name, Token: token, Expect: reason}
	}

	tamperedSrc := s.eddsa(okp, okpHeader, part(good))
	tampered := okpHeader + "." + part(with(good, "trace_id", id2)) + "." + strings.Split(tamperedSrc, ".")[2]
	long := s.eddsa(okp, okpHeader, part(good)) + strings.Repeat("A", 200) + "." + strings.Repeat("A", 200)

	cases := []fixtureCase{
		ok("EdDSA, a person, a tenant scope", s.eddsa(okp, okpHeader, part(good)), good),
		ok("ES256, platform scope", s.es256(ecHeader, part(with(good, "scope", "platform"))), with(good, "scope", "platform")),
		ok("a service requester", s.eddsa(okp, okpHeader, part(with(good, "requester", svc))), with(good, "requester", svc)),
		ok("a cred-pair requester", s.eddsa(okp, okpHeader, part(with(good, "requester", pair))), with(good, "requester", pair)),
		ok("lifetime exactly an hour", s.eddsa(okp, okpHeader, part(with(with(good, "iat", int64(now-3599)), "exp", int64(now+1)))), with(with(good, "iat", int64(now-3599)), "exp", int64(now+1))),
		ok("expired 30s ago, within the skew", s.eddsa(okp, okpHeader, part(with(with(good, "iat", int64(now-630)), "exp", int64(now-30)))), with(with(good, "iat", int64(now-630)), "exp", int64(now-30))),
		ok("issued 30s ahead, within the skew", s.eddsa(okp, okpHeader, part(with(with(good, "iat", int64(now+30)), "exp", int64(now+630)))), with(with(good, "iat", int64(now+30)), "exp", int64(now+630))),

		refuse("empty", "", "missing"),
		refuse("over 512 bytes", long, "too long"),
		refuse("two parts", okpHeader+"."+part(good), "not a compact JWS"),
		refuse("empty signature", okpHeader+"."+part(good)+".", "not a compact JWS"),
		refuse("header not base64url", "e30+."+part(good)+".AAAA", "header does not decode"),
		refuse("header not an object", s.eddsa(okp, rawPart(`["EdDSA"]`), part(good)), "header does not decode"),
		refuse("header with typ", s.eddsa(okp, part(map[string]string{"alg": "EdDSA", "kid": "kernel-okp", "typ": "JWT"}), part(good)), "header is not exactly alg and kid"),
		refuse("header without kid", s.eddsa(okp, part(map[string]string{"alg": "EdDSA"}), part(good)), "header is not exactly alg and kid"),
		refuse("header kid not a string", s.eddsa(okp, rawPart(`{"alg":"EdDSA","kid":7}`), part(good)), "header is not exactly alg and kid"),
		refuse("alg none", okpHeaderWith("none")+"."+part(good)+".AAAA", "alg is not EdDSA or ES256"),
		refuse("alg HS256", okpHeaderWith("HS256")+"."+part(good)+".AAAA", "alg is not EdDSA or ES256"),
		// A real RS256 signature is 342 characters, over the size cap: the alg is
		// refused before the signature is read, so a short one shows it.
		refuse("alg RS256 under the kernel's RSA key", part(map[string]string{"alg": "RS256", "kid": "kernel-rsa"})+"."+part(good)+".AAAA", "alg is not EdDSA or ES256"),
		refuse("a real RS256 token is over the cap", rs256(rsaKey, part(map[string]string{"alg": "RS256", "kid": "kernel-rsa"}), part(good)), "too long"),
		refuse("unknown kid", s.eddsa(okp, part(map[string]string{"alg": "EdDSA", "kid": "nobody"}), part(good)), "unknown kid"),
		refuse("ES256 under the Ed25519 key's kid", s.es256(part(map[string]string{"alg": "ES256", "kid": "kernel-okp"}), part(good)), "alg is not the key's"),
		refuse("signature not base64url", okpHeader+"."+part(good)+".AA+A", "signature does not decode"),
		refuse("signed by another key", s.eddsa(other, okpHeader, part(good)), "signature does not verify"),
		refuse("payload changed after signing", tampered, "signature does not verify"),
		refuse("payload not an object", s.eddsa(okp, okpHeader, rawPart(`"trace"`)), "payload does not decode"),
		refuse("an iss claim", s.eddsa(okp, okpHeader, part(with(good, "iss", "kernel"))), "claims are not exactly aud, trace_id, scope, requester, iat and exp"),
		refuse("no requester", s.eddsa(okp, okpHeader, part(with(good, "requester", nil))), "claims are not exactly aud, trace_id, scope, requester, iat and exp"),
		refuse("aud of another service", s.eddsa(okp, okpHeader, part(with(good, "aud", "kernel"))), "aud is not trace"),
		refuse("aud as a list", s.eddsa(okp, okpHeader, part(with(good, "aud", []string{"trace"}))), "aud is not trace"),
		refuse("trace_id of 21 characters", s.eddsa(okp, okpHeader, part(with(good, "trace_id", id[:21]))), "trace_id is not 22 base64url characters"),
		refuse("trace_id with a plus", s.eddsa(okp, okpHeader, part(with(good, "trace_id", "okSty4Lx0b2iMa8ciGOp+Q"))), "trace_id is not 22 base64url characters"),
		refuse("scope in capitals", s.eddsa(okp, okpHeader, part(with(good, "scope", "ACME0001"))), "scope is not a tid or platform"),
		refuse("scope of 7 characters", s.eddsa(okp, okpHeader, part(with(good, "scope", "acme000"))), "scope is not a tid or platform"),
		refuse("requester not a path", s.eddsa(okp, okpHeader, part(with(good, "requester", "users/x"))), "requester is not a compact subject"),
		refuse("iat as a string", s.eddsa(okp, okpHeader, part(with(good, "iat", fmt.Sprint(iat)))), "iat or exp is not an integer"),
		refuse("exp as a fraction", s.eddsa(okp, okpHeader, rawPart(fmt.Sprintf(`{"aud":"trace","trace_id":%q,"scope":%q,"requester":%q,"iat":%d,"exp":%d.5}`, id, tid, user, iat, exp))), "iat or exp is not an integer"),
		refuse("lifetime an hour and a second", s.eddsa(okp, okpHeader, part(with(with(good, "iat", int64(now-3600)), "exp", int64(now+1)))), "lifetime is not within an hour"),
		refuse("exp equal to iat", s.eddsa(okp, okpHeader, part(with(with(good, "iat", int64(now)), "exp", int64(now)))), "lifetime is not within an hour"),
		refuse("issued two minutes ahead", s.eddsa(okp, okpHeader, part(with(with(good, "iat", int64(now+120)), "exp", int64(now+720)))), "issued in the future"),
		refuse("expired 61s ago", s.eddsa(okp, okpHeader, part(with(with(good, "iat", int64(now-661)), "exp", int64(now-61)))), "expired"),
	}

	identity := func(c map[string]any) string {
		return s.eddsa(okp, okpHeader, part(with(with(with(c, "iss", "kernel"), "aud", "trace-test"), "exp", int64(now+600))))
	}
	callers := []callerCase{
		{Name: "a person in a tenant", Token: identity(map[string]any{"sub_type": "user", "sub": "d4f2k8m1q9z7x3c5v0b6", "namespace": "/tenants/acme0001", "tid": tid}),
			Tid: tid, Peer: "/tenants/acme0001/users/d4f2k8m1q9z7x3c5v0b6"},
		{Name: "a tenant's service", Token: identity(map[string]any{"sub_type": "service", "sub": "skipper", "service_name": "skipper", "namespace": "/tenants/acme0001", "tid": tid}),
			Tid: tid, Peer: "/system/services/skipper"},
		{Name: "a system service", Token: identity(map[string]any{"sub_type": "service", "sub": "eventbus", "service_name": "eventbus", "namespace": "/system"}),
			Tid: "", Peer: "/system/services/eventbus"},
		{Name: "a workload", Token: identity(map[string]any{"sub_type": "workload", "sub": "mcp/workloads/agent-42", "namespace": "/tenants/acme0001", "tid": tid}),
			Tid: tid, Peer: "/system/services/mcp/workloads/agent-42"},
		{Name: "an unknown kind of subject", Token: identity(map[string]any{"sub_type": "robot", "sub": "r2", "namespace": "/tenants/acme0001", "tid": tid}),
			Tid: tid, Peer: ""},
	}

	x := func(b []byte) string { return b64.EncodeToString(b) }
	pubOKP := okp.Public().(ed25519.PublicKey)
	f := fixture{
		Comment: "Trace token vectors (issue #265), written by `go run ./cross-test/trace-token/genvectors`; do not edit by hand. " +
			"Each language builds `jwks`, verifies each case's token with its generated VerifyTraceToken at `now` (unix seconds), and must reach `expect`: " +
			"accept (and exactly `claims`), or a refusal whose text contains that reason and never the token. " +
			"`callers` are verified identity tokens: each language's trace caller helper (what a TraceEvent says of the caller) must give exactly `tid` and `peer`. " +
			"See sys/trace.proto TraceTokenClaims and docs/USER.md. Throwaway keys.",
		Now: now,
		Jwks: []map[string]string{
			{"kid": "kernel-okp", "kty": "OKP", "crv": "Ed25519", "x": x(pubOKP)},
			{"kid": "kernel-ec", "kty": "EC", "crv": "P-256", "x": x(pad32(p256.X)), "y": x(pad32(p256.Y))},
			{"kid": "kernel-rsa", "kty": "RSA", "n": x(rsaKey.N.Bytes()), "e": x(big.NewInt(int64(rsaKey.E)).Bytes())},
		},
		Cases:   cases,
		Callers: callers,
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	check(err)
	check(os.WriteFile(*out, append(raw, '\n'), 0o644))
	fmt.Printf("wrote %s: %d cases\n", *out, len(cases))
}

func okpHeaderWith(alg string) string {
	return part(map[string]string{"alg": alg, "kid": "kernel-okp"})
}

func rs256(key *rsa.PrivateKey, header, payload string) string {
	in := header + "." + payload
	sum := sha256.Sum256([]byte(in))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	check(err)
	return in + "." + b64.EncodeToString(sig)
}

func pad32(n *big.Int) []byte {
	out := make([]byte, 32)
	n.FillBytes(out)
	return out
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}
