// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

// genvectors writes cross-test/fixtures/redact_vectors.json, the one fixture
// every leg of the redact gate (issue #274) checks its generated Redact<T> and
// sensitive-field validators against.
//
// The expected bytes are built by hand from the wire format, never by running a
// Redact<T>, so the fixture is an oracle independent of every leg. Fields are
// written in field-number order (Go marshals real oneofs last), and
// maps hold one entry each, so the serialized bytes are canonical.
//
//	go run ./cross-test/redact/genvectors > cross-test/fixtures/redact_vectors.json
package main

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
)

// Field numbers of cross-test/redact/proto/redact/redactcheck.proto, with the
// injected <field>_redacted indicators (50000 + the field's number) and trace_id.
const (
	traceID = 200
	ind     = 50000
)

const redacted = "REDACTED"

type wire []byte

func (w wire) str(num protowire.Number, s string) wire {
	w = protowire.AppendTag(w, num, protowire.BytesType)
	return protowire.AppendString(w, s)
}

func (w wire) byt(num protowire.Number, b []byte) wire {
	w = protowire.AppendTag(w, num, protowire.BytesType)
	return protowire.AppendBytes(w, b)
}

func (w wire) msg(num protowire.Number, m wire) wire { return w.byt(num, m) }

func (w wire) varint(num protowire.Number, v uint64) wire {
	w = protowire.AppendTag(w, num, protowire.VarintType)
	return protowire.AppendVarint(w, v)
}

func (w wire) flag(num protowire.Number) wire { return w.varint(num, 1) }

// entry is a map entry: key 1, value 2.
func entry(key string, value wire) wire { return wire(nil).str(1, key).byt(2, value) }

type redactCase struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	InputHex  string `json:"input_hex"`
	ExpectHex string `json:"expect_hex"`
}

type verdictCase struct {
	Name     string `json:"name"`
	Field    string `json:"field"`
	ValueHex string `json:"value_hex"`
	Expect   string `json:"expect"`
}

type fixture struct {
	Comment  []string      `json:"_comment"`
	Redact   []redactCase  `json:"redact"`
	Verdicts []verdictCase `json:"verdicts"`
}

func rc(name, typ string, in, want wire) redactCase {
	return redactCase{Name: name, Type: typ, InputHex: hex.EncodeToString(in), ExpectHex: hex.EncodeToString(want)}
}

// Each covered string or bytes value carries this prefix so the three legs can
// detect a leak directly in the output, independently of the expected bytes.
const planted = "planted/"

func coveredConfigCases() []redactCase {
	const created = 1767225600
	at := wire(nil).varint(1, created).varint(2, 123)
	duration := wire(nil).varint(1, 30).varint(2, 456)
	rotation := wire(nil).varint(1, created+60).varint(2, 789)
	question := func(text, first, second string) wire {
		return wire(nil).str(1, text).str(2, first).str(2, second)
	}
	questionOut := question(redacted, redacted, redacted)
	chainIn := wire(nil).
		msg(1, wire(nil).str(1, planted+"cert-id").str(2, planted+"cert-base64")).
		msg(2, wire(nil).str(1, planted+"key-id").str(2, planted+"key-base64").varint(3, created)).
		str(3, planted+"chain-id")
	chainOut := wire(nil).
		msg(1, wire(nil).str(1, redacted).str(2, redacted)).
		msg(2, wire(nil).str(1, redacted).str(2, redacted).varint(3, created).flag(ind+2)).
		str(3, redacted)

	// Only configs has an injected indicator along this path, apart from
	// key.Key.base64, which has its own sensitive annotation.
	holder := func(configs wire) wire { return wire(nil).str(1, "public-name").msg(2, configs) }
	config := func(name string, in, out wire) redactCase {
		return rc("config-"+name, "ConfigHolder", holder(in), holder(out).flag(ind+2))
	}
	pigeon := func(member wire) wire { return wire(nil).msg(1, member.varint(6, 17)) }
	var cases []redactCase
	for _, c := range []struct {
		name    string
		in, out wire
	}{
		{"progress", wire(nil).msg(1, wire(nil).str(1, planted+"detail").msg(2, at)),
			wire(nil).msg(1, wire(nil).str(1, redacted).msg(2, at))},
		{"question", wire(nil).msg(2, question(planted+"pigeon-text", planted+"pigeon-first", planted+"pigeon-second")),
			wire(nil).msg(2, questionOut)},
		{"note", wire(nil).str(3, planted+"note"), wire(nil).str(3, redacted)},
		{"blob", wire(nil).byt(4, []byte(planted+"pigeon-blob")), wire(nil).byt(4, []byte(redacted))},
		{"chain", wire(nil).msg(5, chainIn), wire(nil).msg(5, chainOut)},
	} {
		cases = append(cases, config(c.name, pigeon(c.in), pigeon(c.out)))
	}

	in := wire(nil).
		msg(2, question(planted+"list-text", planted+"list-first", planted+"list-second")).
		msg(3, entry("primary", wire(nil).str(1, planted+"host").str(2, planted+"user").str(3, planted+"dsn"))).
		msg(4, wire(nil).str(1, planted+"signer-id").str(2, planted+"signer-base64").varint(3, created)).
		msg(5, at).msg(6, entry("cache", duration)).msg(7, rotation).varint(8, 3)
	out := wire(nil).
		msg(2, questionOut).
		msg(3, entry("primary", wire(nil).str(1, redacted).str(2, redacted).str(3, redacted))).
		msg(4, wire(nil).str(1, redacted).str(2, redacted).varint(3, created)).
		msg(5, at).msg(6, entry("cache", duration)).msg(7, rotation).varint(8, 3)
	return append(cases, config("collections-and-wkts", in, out))
}

func sealedEnvelopeCases() []redactCase {
	envelope := func() wire { return wire(nil).str(1, "public-label") }
	return []redactCase{
		rc("sealed-pin", "SealedEnvelope", envelope().str(2, planted+"pin"), envelope().str(2, redacted).flag(ind+2)),
		rc("sealed-blob", "SealedEnvelope", envelope().byt(3, []byte(planted+"sealed-blob")), envelope().byt(3, []byte(redacted)).flag(ind+3)),
		rc("sealed-question", "SealedEnvelope",
			envelope().msg(4, wire(nil).str(1, planted+"sealed-text").str(2, planted+"sealed-choice")),
			envelope().msg(4, wire(nil).str(1, redacted).str(2, redacted)).flag(ind+4)),
		rc("sealed-empty-pin", "SealedEnvelope", envelope().str(2, ""), envelope().str(2, "")),
		rc("sealed-empty-blob", "SealedEnvelope", envelope().byt(3, nil), envelope().byt(3, nil)),
		rc("sealed-unset", "SealedEnvelope", envelope(), envelope()),
	}
}

func main() {
	f := fixture{Comment: []string{
		"Generated by go run ./cross-test/redact/genvectors; do not edit by hand.",
		"redact: input_hex through Redact<type>, serialized, must equal expect_hex byte for byte.",
		"verdicts: SecretCheck{token: \"Xk9#mP2$vL7@qR4!wT8&\", key: 0x00..0x1f, optional_token: \"\"} with field set to value_hex, through the generated validator.",
	}}

	// --- A uni-config with planted secrets everywhere a secret can hide. ---
	pkiIn := wire(nil).
		str(1, "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC\n-----END PRIVATE KEY-----\n").
		byt(2, []byte{0x30, 0x82, 0x04, 0xbd, 0x02, 0x01}).
		str(3, "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n")
	pkiOut := wire(nil).str(1, redacted).byt(2, []byte(redacted)).str(3, redacted)

	secretsIn := wire(nil).
		str(1, "tok_live_9f8e7d6c5b4a39281706f5e4d3c2b1a0").
		byt(2, []byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02, 0x03, 0x04}).
		str(3, "projects/acme/secrets/api-token/versions/7").
		varint(4, 1762214400).
		msg(5, pkiIn).
		str(6, "oauth-client-secret-1").
		str(6, "").
		str(7, "recovery-1234-5678")
	secretsOut := wire(nil).
		str(1, redacted).
		byt(2, []byte(redacted)).
		str(3, "projects/acme/secrets/api-token/versions/7"). // the version reference stays visible
		varint(4, 1762214400).
		msg(5, pkiOut).
		str(6, redacted).
		str(6, ""). // an empty element stays empty
		str(7, redacted).
		flag(ind + 1).flag(ind + 2).flag(ind + 5).flag(ind + 6).flag(ind + 7)

	endpointIn := func(url, pw string) wire {
		w := wire(nil).str(1, url)
		if pw != "" {
			w = w.str(2, pw)
		}
		return w
	}
	endpointOut := func(url string, hadPw bool) wire {
		w := wire(nil).str(1, url)
		if hadPw {
			w = w.str(2, redacted).flag(ind + 2)
		}
		return w
	}
	dbIn := wire(nil).str(1, "db.internal").str(2, "app").str(3, "db://app:hunter2@db.internal/app")
	dbOut := wire(nil).str(1, redacted).str(2, redacted).str(3, redacted)
	replicaIn := wire(nil).str(1, "replica.internal").str(2, "reader").str(3, "db://reader@replica.internal/app")

	uniIn := wire(nil).
		str(1, "acme-prod").
		msg(2, secretsIn).
		msg(3, endpointIn("https://api.example.com", "endpoint-password-1")).
		msg(3, endpointIn("https://status.example.com", "")).
		msg(4, entry("team", wire(nil).append("platform"))).
		msg(5, entry("east", endpointIn("https://east.example.com", "peer-password-east"))).
		varint(6, 3).
		msg(7, dbIn).
		msg(8, replicaIn).
		str(9, "api-token-one").
		str(9, "").
		msg(10, entry("jwt", wire([]byte{0x01, 0x02, 0x03, 0x04, 0x05}))).
		str(11, "page-2").
		str(traceID, "trace-4bf92f3577b34da6")
	uniOut := wire(nil).
		str(1, "acme-prod").
		msg(2, secretsOut).
		msg(3, endpointOut("https://api.example.com", true)).
		msg(3, endpointOut("https://status.example.com", false)).
		msg(4, entry("team", wire(nil).append("platform"))). // a plain map is untouched
		msg(5, entry("east", endpointOut("https://east.example.com", true))).
		varint(6, 3).
		msg(7, dbOut).
		msg(8, replicaIn). // the same type on a plain path keeps its values
		str(9, redacted).
		str(9, "").
		msg(10, entry("jwt", wire(redacted))). // map keys are identifiers: kept
		str(11, "page-2").
		str(traceID, "trace-4bf92f3577b34da6"). // the trace survives redaction
		flag(ind + 7).flag(ind + 9).flag(ind + 10)
	f.Redact = append(f.Redact, rc("uniconfig-planted-secrets", "UniConfig", uniIn, uniOut))

	// --- Empty and unset values stay empty, and set no indicator. ---
	emptySecretsIn := wire(nil).str(3, "v1").str(7, "") // recovery_code present but empty
	emptyIn := wire(nil).
		str(1, "acme-dev").
		msg(2, emptySecretsIn).
		msg(3, endpointIn("https://dev.example.com", "")).
		str(9, "").
		str(9, "")
	emptyOut := wire(nil).
		str(1, "acme-dev").
		msg(2, emptySecretsIn).
		msg(3, endpointOut("https://dev.example.com", false)).
		str(9, "").
		str(9, "")
	f.Redact = append(f.Redact, rc("uniconfig-empty-stays-empty", "UniConfig", emptyIn, emptyOut))
	f.Redact = append(f.Redact, rc("uniconfig-unset", "UniConfig", nil, nil))

	// --- Each type's own Redact<T>. ---
	f.Redact = append(f.Redact, rc("secrets-direct", "Secrets", secretsIn, secretsOut))
	f.Redact = append(f.Redact, rc("endpoint-password", "Endpoint",
		endpointIn("https://x.example.com", "pw"), endpointOut("https://x.example.com", true)))
	f.Redact = append(f.Redact, rc("endpoint-no-password", "Endpoint",
		endpointIn("https://x.example.com", ""), endpointOut("https://x.example.com", false)))
	// Non-ASCII and binary values become exactly the marker, whatever their length.
	f.Redact = append(f.Redact, rc("secretcheck-all-set", "SecretCheck",
		wire(nil).str(1, "ключ-секрет-✓").byt(2, []byte{0x00, 0xff, 0x00, 0xff}).str(3, "x"),
		wire(nil).str(1, redacted).byt(2, []byte(redacted)).str(3, redacted).flag(ind+1).flag(ind+2).flag(ind+3)))

	// --- Across packages (tacplus#929): sys key.Key.base64 is the private key. ---
	const created = 1767225600
	keyIn := func(id, pem string) wire {
		w := wire(nil).str(1, id)
		if pem != "" {
			w = w.str(2, pem)
		}
		return w.varint(3, created)
	}
	keyOut := func(id string, hadPem bool) wire {
		w := wire(nil).str(1, id)
		if hadPem {
			w = w.str(2, redacted)
		}
		w = w.varint(3, created)
		if hadPem {
			w = w.flag(ind + 2)
		}
		return w
	}
	leafCert := wire(nil).str(1, "leaf").str(2, "MIIBszCCAVmgAwIBAgIUQ2VydA")
	chainIn := wire(nil).msg(1, leafCert).msg(2, keyIn("tls-1", "LS0tLS1CRUdJTiBQUklWQVRFIEtFWS0tLS0t")).str(3, "edge-chain")
	chainOut := wire(nil).msg(1, leafCert).msg(2, keyOut("tls-1", true)).str(3, "edge-chain") // the certificate is public: kept
	signerIn := wire(nil).str(1, "signer-1").str(2, "MCowBQYDK2VwAyEAc2lnbmVy").varint(3, created)
	signerOut := wire(nil).str(1, redacted).str(2, redacted).varint(3, created) // covered: every leaf, in another package
	holderIn := wire(nil).
		str(1, "edge").
		msg(2, chainIn).
		msg(3, keyIn("k-1", "LS0tLS1CRUdJTiBFQyBQUklWQVRFIEtFWS0t")).
		msg(3, keyIn("k-2", "")).
		msg(4, entry("k-3", keyIn("k-3", "LS0tLS1CRUdJTiBSU0EgUFJJVkFURSBLRVkt"))).
		msg(5, signerIn)
	holderOut := wire(nil).
		str(1, "edge").
		msg(2, chainOut).
		msg(3, keyOut("k-1", true)).
		msg(3, keyOut("k-2", false)).
		msg(4, entry("k-3", keyOut("k-3", true))).
		msg(5, signerOut).
		flag(ind + 5)
	f.Redact = append(f.Redact, rc("keyholder-across-packages", "KeyHolder", holderIn, holderOut))
	f.Redact = append(f.Redact, rc("delivery-oneof-chain", "Delivery", wire(nil).msg(1, chainIn), wire(nil).msg(1, chainOut)))
	f.Redact = append(f.Redact, rc("delivery-oneof-other-member", "Delivery", wire(nil).str(2, "renewed"), wire(nil).str(2, "renewed")))

	f.Redact = append(f.Redact, coveredConfigCases()...)
	f.Redact = append(f.Redact, sealedEnvelopeCases()...)

	// --- Verdicts. ---
	v := func(name, field, value, expect string) {
		f.Verdicts = append(f.Verdicts, verdictCase{Name: name, Field: field, ValueHex: hex.EncodeToString([]byte(value)), Expect: expect})
	}
	vb := func(name string, value []byte, expect string) {
		f.Verdicts = append(f.Verdicts, verdictCase{Name: name, Field: "key", ValueHex: hex.EncodeToString(value), Expect: expect})
	}
	seq := func(n int) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(i)
		}
		return b
	}
	v("token-default-passes", "token", "Xk9#mP2$vL7@qR4!wT8&", "ok") // 20 x log2(95) = 131.4 bits
	v("token-required-empty", "token", "", "required")
	v("token-redacted-marker", "token", "REDACTED", "placeholder")
	v("token-redacted-lowercase", "token", "redacted", "placeholder")
	v("token-changeme", "token", "changeme", "placeholder")
	v("token-changeme-upper", "token", "CHANGEME", "placeholder")
	v("token-one-char-repeated", "token", strings.Repeat("a", 40), "placeholder")
	v("token-one-symbol-repeated", "token", strings.Repeat("#", 64), "placeholder")
	v("token-one-nonascii-repeated", "token", strings.Repeat("é", 30), "placeholder")
	v("token-10-lowercase", "token", "kqzvbnwmtx", "entropy")                        // 47 bits
	v("token-27-lowercase-below", "token", "qwertyuiopasdfghjklzxcvbnmq", "entropy") // 126.9 bits
	v("token-28-lowercase-passes", "token", "qwertyuiopasdfghjklzxcvbnmqw", "ok")    // 131.6 bits
	v("token-19-all-classes-below", "token", "Xk9#mP2$vL7@qR4!wT8", "entropy")       // 124.8 bits
	v("token-nonascii-counts-as-symbol", "token", "Xk9#mP2$vL7@qR4!wT8é", "ok")      // 20 code points, all classes
	v("token-22-digits-below", "token", "4815162342108314159265", "entropy")         // 73 bits
	vb("key-32-bytes-passes", seq(32), "ok")
	vb("key-16-bytes-at-floor", seq(16), "ok")
	vb("key-15-bytes-below", seq(15), "entropy")
	vb("key-required-empty", nil, "required")
	vb("key-redacted-bytes", []byte("REDACTED"), "placeholder")
	vb("key-zero-bytes", make([]byte, 32), "placeholder")
	v("optional-token-empty-passes", "optional_token", "", "ok") // not required
	v("optional-token-short", "optional_token", "short", "entropy")
	v("optional-token-changeme", "optional_token", "changeme", "placeholder")
	v("optional-token-at-64", "optional_token", "Ab1!Ab1!Ab", "ok") // 10 x log2(95) = 65.7 bits

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(f); err != nil {
		panic(err)
	}
}

func (w wire) append(s string) wire { return append(w, s...) }
