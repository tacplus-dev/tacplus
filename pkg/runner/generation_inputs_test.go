// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/fleet"
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
	"github.com/tacplus-dev/tacplus/pkg/tacplusyaml"
)

func TestBuildReleaseGenerationInputs(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	src, err := filepath.Abs(filepath.Join("..", "..", "cross-test", "proto-c2sonly"))
	if err != nil {
		t.Fatal(err)
	}
	// Keep the tracked fixture read-only and let the builder stage its dependencies.
	fixture := t.TempDir()
	if err := os.CopyFS(fixture, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	src = fixture
	project := t.TempDir()
	t.Chdir(project)
	cfg := &tacplusyaml.Config{Language: "go", Pkg: "com.example.fixture", OutputDir: "model", Src: src}
	params := Params{ProtoTag: "latest", Config: cfg}
	path := filepath.Join(project, "model", "generation-inputs.json")
	if err := Build(params); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unexpected metadata by default: %v", err)
	}
	params.GenerationInputs = true
	// A release build can reuse the preceding generation's cache.
	if err := Build(params); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got fleet.GenerationInputs
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	files, err := fleet.ProtoFiles(src)
	if err != nil {
		t.Fatal(err)
	}
	want, err := fleet.InputsDigest(src, &fleet.Scope{Files: files})
	if err != nil {
		t.Fatal(err)
	}
	if got.InputsDigest != want || len(got.Contracts["svc/c2sonly.proto"]) != 64 {
		t.Fatalf("unexpected contract inputs digest %q, want %q", got.InputsDigest, want)
	}
	params.GenerationInputs = false
	if err := Build(params); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("build without metadata left previous release inputs: %v", err)
	}
	if err := os.WriteFile(filepath.Join(src, "svc", "c2sonly.proto"), []byte("broken contract"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, requested := range []bool{true, false} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		params.GenerationInputs = requested
		if err := Build(params); err == nil {
			t.Fatal("broken proto accepted")
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("failed generation (requested=%t) left metadata: %v", requested, err)
		}
	}
}

func TestMissingGenerationInputsOutput(t *testing.T) {
	rc := resolvedConfig{config: &tactype.Config{OutputDir: filepath.Join(t.TempDir(), "absent")}}
	if err := rc.clearGenerationInputs(); err != nil {
		t.Fatal(err)
	}
}
