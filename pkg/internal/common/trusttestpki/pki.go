// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

// Package trusttestpki is the test PKI the Python and TypeScript typed HTTP
// client trust tests share (tacplus#1300). Every key is generated when the test
// runs: nothing secret is checked in.
package trusttestpki

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"
)

// Generate returns the test PKI as PEM files, by file name:
//   - ca_a.pem, ca_b.pem, ca_c.pem: self-signed CAs. CA A is the configured
//     root, CA B stands in for a public CA in the default stores, CA C is any
//     other CA;
//   - server_a.pem/.key and server_b.pem/.key: servers for 127.0.0.1 and
//     localhost, from CA A and CA B;
//   - client_1.pem/.key and client_2.pem/.key: client certificates from CA A,
//     named trust-test-client-1 and -2;
//   - chain_root.pem, a self-signed root R, and chain_int.pem, an intermediate
//     CA I it signs; server_i.pem holds server I's leaf, from I, followed by I
//     (the chain the server sends), server_i.key its key, and server_i_leaf.pem
//     the leaf alone. They pin what a client does with an intermediate or a
//     leaf as its only root.
func Generate(t testing.TB) map[string]string {
	t.Helper()
	serial := int64(0)
	newKey := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("generate key: %v", err)
		}
		return k
	}
	issue := func(tmpl, parent *x509.Certificate, key, parentKey *ecdsa.PrivateKey) *x509.Certificate {
		serial++
		tmpl.SerialNumber = big.NewInt(time.Now().UnixNano() + serial)
		tmpl.NotBefore, tmpl.NotAfter = time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
		if parent == nil {
			parent, parentKey = tmpl, key
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, parentKey)
		if err != nil {
			t.Fatalf("create certificate: %v", err)
		}
		c, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatalf("parse certificate: %v", err)
		}
		return c
	}
	certPEM := func(c *x509.Certificate) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw}))
	}
	keyPEM := func(k *ecdsa.PrivateKey) string {
		der, err := x509.MarshalPKCS8PrivateKey(k)
		if err != nil {
			t.Fatalf("marshal key: %v", err)
		}
		return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	}
	ca := func(cn string, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
		k := newKey()
		return issue(&x509.Certificate{Subject: pkix.Name{CommonName: cn}, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
			BasicConstraintsValid: true, IsCA: true}, parent, k, parentKey), k
	}
	server := func(parent *x509.Certificate, parentKey *ecdsa.PrivateKey) (*x509.Certificate, string) {
		k := newKey()
		c := issue(&x509.Certificate{Subject: pkix.Name{CommonName: "localhost"}, DNSNames: []string{"localhost"},
			IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, KeyUsage: x509.KeyUsageDigitalSignature,
			ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}, parent, k, parentKey)
		return c, keyPEM(k)
	}
	client := func(cn string, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) (string, string) {
		k := newKey()
		c := issue(&x509.Certificate{Subject: pkix.Name{CommonName: cn}, KeyUsage: x509.KeyUsageDigitalSignature,
			ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}, parent, k, parentKey)
		return certPEM(c), keyPEM(k)
	}

	caA, keyA := ca("trust-test-ca-a", nil, nil)
	caB, keyB := ca("trust-test-ca-b", nil, nil)
	caC, _ := ca("trust-test-ca-c", nil, nil)
	files := map[string]string{"ca_a.pem": certPEM(caA), "ca_b.pem": certPEM(caB), "ca_c.pem": certPEM(caC)}
	var leaf *x509.Certificate
	leaf, files["server_a.key"] = server(caA, keyA)
	files["server_a.pem"] = certPEM(leaf)
	leaf, files["server_b.key"] = server(caB, keyB)
	files["server_b.pem"] = certPEM(leaf)
	files["client_1.pem"], files["client_1.key"] = client("trust-test-client-1", caA, keyA)
	files["client_2.pem"], files["client_2.key"] = client("trust-test-client-2", caA, keyA)

	root, rootKey := ca("trust-test-chain-root", nil, nil)
	inter, interKey := ca("trust-test-chain-intermediate", root, rootKey)
	files["chain_root.pem"], files["chain_int.pem"] = certPEM(root), certPEM(inter)
	leaf, files["server_i.key"] = server(inter, interKey)
	files["server_i_leaf.pem"] = certPEM(leaf)
	files["server_i.pem"] = certPEM(leaf) + certPEM(inter)
	return files
}

// RequireTool is how a trust test treats a missing tool it needs (python3 and
// its requests module, node, openssl): in the gate image (TACPLUS_CONTAINER,
// which images/build.Dockerfile sets) or in CI the test fails, as the tool is
// part of the image and a skip would pass vacuously; elsewhere, on a
// developer's machine, it skips.
func RequireTool(t testing.TB, ok bool, what string) {
	t.Helper()
	if ok {
		return
	}
	if os.Getenv("TACPLUS_CONTAINER") != "" || os.Getenv("CI") != "" {
		t.Fatalf("%s is required in the gate image: the typed HTTP client trust check cannot run", what)
	}
	t.Skipf("no %s; skipping the typed HTTP client trust check", what)
}

// SubjectHash returns OpenSSL's subject hash of the PEM certificate at path
// (openssl x509 -subject_hash), the name OpenSSL looks a CA up by in a
// certificate directory (SSL_CERT_DIR): <hash>.0.
func SubjectHash(t testing.TB, path string) string {
	t.Helper()
	openssl, err := exec.LookPath("openssl")
	RequireTool(t, err == nil, "openssl")
	out, err := exec.Command(openssl, "x509", "-subject_hash", "-noout", "-in", path).Output()
	if err != nil || len(out) < 8 {
		t.Fatalf("openssl x509 -subject_hash %s: %v %q", path, err, out)
	}
	return string(out[:8])
}
