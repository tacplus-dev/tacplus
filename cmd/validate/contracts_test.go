// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package validate

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"
	pb "google.golang.org/protobuf/types/descriptorpb"
)

// The release workflow publishes this set and checks the next release on its
// major against it, so it must be complete, stable across runs, and accepted
// by `validate release` as an unchanged PATCH of itself.
func TestSystemContracts(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("protoc is required for system contract tests")
		}
		t.Skip("protoc not available")
	}
	cmd, _, err := rootCmd.Find([]string{"contracts"})
	if err != nil || cmd.Name() != "contracts" {
		t.Fatal("validate contracts is missing")
	}
	dir := t.TempDir()
	first, second := filepath.Join(dir, "first.pb"), filepath.Join(dir, "second.pb")
	for _, out := range []string{first, second} {
		if err := cmd.RunE(cmd, []string{out}); err != nil {
			t.Fatal(err)
		}
	}
	a, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(second)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Fatal("system contracts differ between runs")
	}
	var set pb.FileDescriptorSet
	if err := proto.Unmarshal(a, &set); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, f := range set.File {
		names[f.GetName()] = true
	}
	for _, want := range []string{"sys/spec.proto", "sys/tacplus.proto", "generated/accounting_method.proto", "google/protobuf/descriptor.proto"} {
		if !names[want] {
			t.Errorf("system contracts lack %s", want)
		}
	}
	release, _, err := rootCmd.Find([]string{"release"})
	if err != nil || release.Name() != "release" {
		t.Fatal("validate release is missing")
	}
	pin := fmt.Sprintf("%x", sha256.Sum256(a))
	if err := release.RunE(release, []string{"v3.0.0", first, pin, "v3.0.1", second}); err != nil {
		t.Fatalf("unchanged contracts rejected as a PATCH: %v", err)
	}
}
