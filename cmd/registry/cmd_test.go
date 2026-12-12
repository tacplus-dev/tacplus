// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/registry"
)

func TestRegisterFleetBuilt(t *testing.T) {
	for _, tc := range []struct {
		name          string
		flags         []string
		want, wantErr string
	}{
		{"existing", []string{"--fleet-built", " uses merged types "}, "existing fleet_built = uses merged types\n", ""},
		{"new", []string{"--contract=repo", "--fleet-built", "uses merged types"}, "service new = 102\nnew fleet_built = uses merged types\n", ""},
		{"virtual", []string{"--kind=vservice", "--contract=repo", "--fleet-built", "uses merged types"}, "", "--fleet-built applies only to a service"},
		{"unknown", []string{"--fleet-built", "uses merged types"}, "", "name and contract"},
		{"blank", []string{"--contract=repo", "--fleet-built", ""}, "", "one-line reason"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "registry.yaml")
			const seed = "scope: global\nservices:\n    - {name: existing, id: 101}\n"
			if err := os.WriteFile(path, []byte(seed), 0644); err != nil {
				t.Fatal(err)
			}
			cmd := GetCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			t.Cleanup(func() {
				cmd.SetArgs(nil)
				cmd.SetOut(nil)
				cmd.SetErr(nil)
				for _, name := range []string{"proto-dir", "kind", "contract", "fleet-built"} {
					f := registerCmd.Flag(name)
					if err := f.Value.Set(f.DefValue); err != nil {
						t.Fatal(err)
					}
					f.Changed = false
				}
			})
			cmd.SetArgs(append([]string{"register", tc.name, "--proto-dir", dir}, tc.flags...))
			err := cmd.Execute()
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got %v, want %q", err, tc.wantErr)
				}
				data, err := os.ReadFile(path)
				if err != nil || string(data) != seed {
					t.Fatalf("refused registration changed the authority: %s, %v", data, err)
				}
				return
			}
			if err != nil || out.String() != tc.want {
				t.Fatalf("register = %q, %v, want %q", out.String(), err, tc.want)
			}
			reg, err := registry.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			if e, ok := reg.ServiceEntry(tc.name); !ok || e.FleetBuilt != "uses merged types" {
				t.Fatalf("registered entry = %+v", e)
			}
		})
	}
}
