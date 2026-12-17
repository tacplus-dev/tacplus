// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package validate

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseCompatibility(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("protoc is required for release compatibility tests")
		}
		t.Skip("protoc not available")
	}
	dir := t.TempDir()
	descriptor := func(src string) (string, string) {
		t.Helper()
		path := filepath.Join(dir, fmt.Sprintf("%x.pb", sha256.Sum256([]byte(src))))
		if err := os.WriteFile(filepath.Join(dir, "api.proto"), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("protoc", "-I"+dir, "-I../../pkg/proto", "--include_imports", "--descriptor_set_out="+path, "api.proto")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("protoc: %v %s", err, out)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return path, fmt.Sprintf("%x", sha256.Sum256(data))
	}
	const original = `syntax="proto3"; package api; import "sys/spec.proto";
 message Input {string id=1; message Meta { int32 value=1; }}
 service Store {rpc Get(Input) returns (Input);}`
	if err := os.WriteFile(filepath.Join(dir, "other.proto"), []byte(`syntax="proto3"; package api; message Added{} enum Kind {UNKNOWN=0;}`), 0600); err != nil {
		t.Fatal(err)
	}
	old, pin := descriptor(original)
	cmd, _, err := rootCmd.Find([]string{"release"})
	if err != nil || cmd.Name() != "release" {
		t.Fatal("validate release is missing")
	}
	t.Run("empty candidate", func(t *testing.T) {
		empty := filepath.Join(dir, "empty.pb")
		if err := os.WriteFile(empty, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := cmd.RunE(cmd, []string{"v1.2.3", old, pin, "v1.3.0", empty}); err == nil || !strings.Contains(err.Error(), "empty descriptor set") {
			t.Fatalf("empty candidate: %v", err)
		}
	})
	t.Run("required proto2", func(t *testing.T) {
		const src = `syntax="proto2"; message Input {optional string id=1;}`
		before, hash := descriptor(src)
		after, _ := descriptor(strings.Replace(src, "}", "required string kind=2;}", 1))
		if err := cmd.RunE(cmd, []string{"v1.2.3", before, hash, "v1.3.0", after}); err == nil || !strings.Contains(err.Error(), "Input.kind") {
			t.Fatalf("required input: %v", err)
		}
	})
	for _, tt := range []struct{ name, src, add, want string }{
		{"custom extension collision", `syntax="proto2"; import "google/protobuf/descriptor.proto"; message Input {optional string id=1;} extend google.protobuf.FieldOptions { optional uint32 min_required=60039; }`, "optional string flag=2 [(min_required)=1];", "Input"},
		{"insert before optional", `syntax="proto3"; message Input {optional string id=1;}`, "optional bool enabled=2;", ""},
		{"collision", `syntax="proto2"; message Input {optional string id=1;}`, `optional string replacement=2 [json_name="id"];`, "Input"},
		{"nested extension", `syntax="proto2"; message Input {extensions 100 to 200;}`, "message Added {extend Input {optional string ext=100;}}", "extension"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before, hash := descriptor(tt.src)
			after, _ := descriptor(strings.Replace(tt.src, "{", "{"+tt.add, 1))
			err := cmd.RunE(cmd, []string{"v1.2.3", before, hash, "v1.3.0", after})
			if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Fatalf("want %q, got %v", tt.want, err)
			}
		})
	}
	for _, tt := range []struct{ name, version, from, to, want string }{
		{"new import", "v1.3.0", "message Input {", `import "google/protobuf/timestamp.proto"; message Input { google.protobuf.Timestamp at=2;`, ""},
		{"public import", "v1.3.0", "message Input {", `import public "google/protobuf/timestamp.proto"; message Input { google.protobuf.Timestamp at=2;`, "file contract"},
		{"new file with enum", "v1.3.0", "message Input {", `import "other.proto"; message Input { Added at=2;`, "unexpected new file"},
		{"removed file", "v1.3.0", `import "sys/spec.proto";`, "", "removed file"},
		{"new enum", "v1.3.0", "service Store", "enum Kind {UNKNOWN=0;} service Store", "file contract"},
		{"new service", "v1.3.0", "service Store", "service Added {} service Store", "file contract"},
		{"removed service", "v1.3.0", "service Store {rpc Get(Input) returns (Input);}", "", "removed service"},
		{"implicit scalar", "v1.3.0", "id=1;", "id=1; bool flag=2;", ""},
		{"wrong baseline for patch", "v1.3.1", "id=1;", "id=1; bool flag=2;", "baseline"},
		{"renumber", "v1.3.0", "id=1", "id=2", "Input"},
		{"patch unchanged", "v1.2.4", "", "", ""},
		{"patch addition", "v1.2.4", "id=1;", "id=1; optional bool enabled=2;", "PATCH"},
		{"minor optional", "v1.3.0", "id=1;", "id=1; optional bool enabled=2;", ""},
		{"bounded optional", "v1.3.0", "id=1;", "id=1; optional string note=2 [(spec.assert_max_size)=64];", ""},
		{"mandatory bounded", "v1.3.0", "id=1;", "id=1; string note=2 [(spec.assert_max_size)=64, (spec.assert_required)=true];", "Input"},
		{"conditional requirement", "v1.3.0", "id=1;", "id=1; string note=2 [(spec.required_if_true)=\"flag\"];", "Input"},
		{"remove RPC", "v1.3.0", "rpc Get(Input) returns (Input);", "", "Store"},
		{"remove nested", "v1.3.0", "message Meta { int32 value=1; }", "", "Meta"},
		{"patch RPC", "v1.2.4", "rpc Get", "rpc Set(Input) returns (Input); rpc Get", "PATCH"},
		{"new oneof", "v1.3.0", "id=1;", "id=1; oneof choice {bool flag=2;}", "Input"},
		{"shorthand", "v1.3", "", "", "expected"},
		{"prerelease", "v1.3.0-rc.1", "", "", "expected"},
		{"minor method", "v1.3.0", "rpc Get", "rpc Set(Input) returns (Input); rpc Get", ""},
		{"minor message", "v1.3.0", "service Store", "message New {} service Store", ""},
		{"type", "v1.3.0", "string id", "bytes id", "Input"},
		{"removed", "v1.3.0", "string id=1;", "", "Input"},
		{"nested", "v1.3.0", "value=1", "value=5", "Meta"},
		{"mandatory", "v1.3.0", "id=1;", "id=1; string name=2 [(spec.assert_required)=true];", "Input"},
		{"changed validation", "v1.3.0", "id=1;", "id=1 [(spec.assert_required)=true];", "Input"},
		{"streaming", "v1.3.0", "Get(Input)", "Get(stream Input)", "Store"},
		{"offline major", "v2.0.0", "", "", "major"},
		{"downgrade", "v1.2.2", "", "", "newer"},
		{"pin mismatch", "v1.3.0", "", "", "SHA-256"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			file, _ := descriptor(strings.Replace(original, tt.from, tt.to, 1))
			digest := pin
			if tt.name == "pin mismatch" {
				digest = strings.Repeat("0", 64)
			}
			err := cmd.RunE(cmd, []string{"v1.2.3", old, digest, tt.version, file})
			if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Fatalf("want %q, got %v", tt.want, err)
			}
		})
	}
}
