// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package tacplusyaml

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScopeKeysReadAndChecked(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, Filename), []byte("language: rust\noutput-dir: model\ngrpc-servers: all\n"), 0o644)
	cfg, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.WholeFleet() || cfg.GrpcClients != "" {
		t.Fatalf("cfg = %+v", cfg)
	}
	os.WriteFile(filepath.Join(dir, Filename), []byte("language: go\noutput-dir: model\ngrpc-clients: some\n"), 0o644)
	if _, err := Read(dir); err == nil {
		t.Fatal("grpc-clients: some must be refused")
	}
	if !(&Config{Records: ScopeAll}).WholeFleet() {
		t.Fatal("records: all is the whole fleet")
	}
	if (&Config{}).WholeFleet() || (*Config)(nil).WholeFleet() {
		t.Fatal("unset scope is not the whole fleet")
	}
}

func TestWholeFleetKeysAndFleetBuiltRead(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, Filename), []byte("language: go\noutput-dir: model\nrecords: all\nstates: all\nfleet-built: true\n"), 0o644)
	cfg, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.WholeFleetKeys(); len(got) != 2 || got[0] != "states: all" || got[1] != "records: all" {
		t.Fatalf("WholeFleetKeys = %q", got)
	}
	if !cfg.FleetBuilt {
		t.Fatal("fleet-built: true must be read")
	}
	if (&Config{}).WholeFleetKeys() != nil || (*Config)(nil).WholeFleetKeys() != nil {
		t.Fatal("unset scope names no key")
	}
}
