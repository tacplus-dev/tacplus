// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package proto

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
)

// The sys protos are in every build, so they must pass the sensitive annotation
// contract and the sensitive-name gate on their own, with no warning
// (tacplus#929): key.Key's private key is (spec.sensitive), and every sys type
// that reaches it gets a Redact<T> whose tree is fully annotated, through the
// tlscert and smbcert oneofs too.
func TestSysProtos_SensitiveTreesPassTheGate(t *testing.T) {
	dir := t.TempDir()
	if err := CopySysProtos(dir); err != nil {
		t.Fatal(err)
	}
	// generated/accounting_method.proto and friends, which sys protos import.
	if _, _, _, err := ScanAndGenerateConfigHolder(dir, dir); err != nil {
		t.Fatalf("ScanAndGenerateConfigHolder: %v", err)
	}
	dp, err := parser.NewDescriptorParser(dir)
	if err != nil {
		t.Fatalf("NewDescriptorParser: %v", err)
	}
	paths, err := filepath.Glob(filepath.Join(dir, "sys", "*.proto"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(paths)
	var files []model.ProtoFile
	for _, p := range paths {
		pf, err := dp.ConvertToProtoFile(p)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		files = append(files, pf)
	}
	if err := parser.ValidateSensitiveAnnotations(files); err != nil {
		t.Fatal(err)
	}
	w, err := parser.ValidateSensitiveNames(files)
	if err != nil {
		t.Fatal(err)
	}
	if w != "" {
		t.Fatalf("the sys protos must not warn: %s", w)
	}
	ix := parser.NewSensitiveIndex(files, parser.NewMessageResolver(files))
	for _, want := range [][2]string{{"key", "Key"}, {"x509", "X509CertChain"}, {"grpcconfig", "Config"}, {"tlscert", "TlsCertServerMsg"}, {"smbcert", "SmbCertServerMsg"}} {
		if !ix.NeedsRedact(want[0], want[1]) {
			t.Errorf("%s.%s must have a generated Redact<T>", want[0], want[1])
		}
	}
}

// Redact<T> sets the indicator of a sensitive sys field, so the injector must
// add it to the sys protos too: key.Key.base64_redacted and
// grpcconfig.Config.anonymize_hmac_key_redacted, and nothing else in sys.
func TestSysProtos_SensitiveIndicatorsInjected(t *testing.T) {
	dir := t.TempDir()
	if err := CopySysProtos(dir); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ScanAndGenerateConfigHolder(dir, dir); err != nil {
		t.Fatalf("ScanAndGenerateConfigHolder: %v", err)
	}
	if err := InjectRedactIndicatorFields(dir, dir); err != nil {
		t.Fatalf("inject: %v", err)
	}
	for file, want := range map[string]string{
		"key.proto":        "bool base64_redacted = 50002;",
		"grpcconfig.proto": "bool anonymize_hmac_key_redacted = 50019;",
	} {
		got, err := os.ReadFile(filepath.Join(dir, "sys", file))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(got), want) != 1 {
			t.Errorf("sys/%s: want %q once", file, want)
		}
	}
	paths, err := filepath.Glob(filepath.Join(dir, "sys", "*.proto"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		if b := filepath.Base(p); b == "key.proto" || b == "grpcconfig.proto" || b == "spec.proto" {
			continue
		}
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(got), "_redacted = 5") {
			t.Errorf("%s: unexpected injected indicator", p)
		}
	}
}
