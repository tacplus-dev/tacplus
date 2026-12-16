// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/tacplusyaml"
)

func TestEffectiveSources(t *testing.T) {
	tests := []struct {
		name string
		p    Params
		cfg  *tacplusyaml.Config
		want []tacplusyaml.Source
	}{
		{
			name: "explicit --src overrides yaml entirely",
			p:    Params{ProtoSrcs: []string{"/flag/a", "/flag/b"}, SrcExplicit: true},
			cfg:  &tacplusyaml.Config{Src: "/yaml/primary", Sources: []tacplusyaml.Source{{Src: "/yaml/extra"}}},
			want: []tacplusyaml.Source{{Src: "/flag/a"}, {Src: "/flag/b"}},
		},
		{
			name: "yaml src + sources union when not explicit",
			p:    Params{},
			cfg:  &tacplusyaml.Config{Src: "/yaml/primary", Sources: []tacplusyaml.Source{{Src: "/yaml/kernel"}, {Src: "/yaml/base"}}},
			want: []tacplusyaml.Source{{Src: "/yaml/primary"}, {Src: "/yaml/kernel"}, {Src: "/yaml/base"}},
		},
		{
			name: "yaml layers ride with their sources",
			p:    Params{},
			cfg:  &tacplusyaml.Config{Src: "/yaml/app", Layer: "app", Sources: []tacplusyaml.Source{{Src: "/yaml/platform", Layer: "platform"}, {Src: "/yaml/base"}}},
			want: []tacplusyaml.Source{{Src: "/yaml/app", Layer: "app"}, {Src: "/yaml/platform", Layer: "platform"}, {Src: "/yaml/base"}},
		},
		{
			name: "yaml src only (back-compat single source)",
			p:    Params{},
			cfg:  &tacplusyaml.Config{Src: "/yaml/primary"},
			want: []tacplusyaml.Source{{Src: "/yaml/primary"}},
		},
		{
			name: "empty everything -> nil (sys-only)",
			p:    Params{},
			cfg:  &tacplusyaml.Config{},
			want: nil,
		},
		{
			name: "empty flag entries filtered out",
			p:    Params{ProtoSrcs: []string{"", "/flag/a", ""}, SrcExplicit: true},
			cfg:  nil,
			want: []tacplusyaml.Source{{Src: "/flag/a"}},
		},
		{
			name: "explicit but no flag values -> nil (sys-only), yaml ignored",
			p:    Params{SrcExplicit: true},
			cfg:  &tacplusyaml.Config{Src: "/yaml/primary"},
			want: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := effectiveSources(tt.p, tt.cfg)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("effectiveSources() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestResolveConfigCarriesSourceLayers pins that the layer named on src and on a
// sources entry reaches the generator config as a per-file map, for both the
// merged (several sources) and single-source paths.
func TestResolveConfigCarriesSourceLayers(t *testing.T) {
	root := t.TempDir()
	mk := func(dir, rel string) string {
		p := filepath.Join(root, dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("syntax = \"proto3\";\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(root, dir)
	}
	plat := mk("plat", "kernel/kernel.proto")
	app := mk("app", "fleet/fleet.proto")
	for _, d := range []string{plat, app} {
		if err := os.WriteFile(filepath.Join(d, "dependencies.yaml"), []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	project := t.TempDir()
	t.Chdir(project)

	cfg := &tacplusyaml.Config{
		Language: "go", Pkg: "com.example.fleet", OutputDir: ".",
		Src: app, Layer: "app",
		Sources: []tacplusyaml.Source{{Src: plat, Layer: "platform"}},
	}
	rc, err := resolveConfig(Params{Config: cfg})
	if err != nil {
		t.Fatalf("resolveConfig: %v", err)
	}
	defer rc.cleanup()
	want := map[string]string{"fleet/fleet.proto": "app", "kernel/kernel.proto": "platform"}
	if !reflect.DeepEqual(rc.config.SourceLayers, want) {
		t.Errorf("SourceLayers = %v, want %v", rc.config.SourceLayers, want)
	}

	one, err := resolveConfig(Params{Config: &tacplusyaml.Config{
		Language: "go", Pkg: "com.example.fleet", OutputDir: ".", Src: app, Layer: "app",
	}})
	if err != nil {
		t.Fatalf("resolveConfig single: %v", err)
	}
	defer one.cleanup()
	if got := one.config.SourceLayers["fleet/fleet.proto"]; got != "app" {
		t.Errorf("single-source layer = %q, want app", got)
	}
}

// TestBuildCarriesSourceLayersToRegistry runs a whole Go build over two layered
// sources and reads the layer back out of registry.json. The unit tests above
// stop at the config; this one fails if any hop between the runner and the
// registry generator drops the layer.
func TestBuildCarriesSourceLayersToRegistry(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	fixture := filepath.Join("..", "..", "cross-test", "proto-c2sonly")
	deps, err := os.ReadFile(filepath.Join(fixture, "dependencies.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	copyTree := func(sub, dst string) string {
		d := filepath.Join(root, dst)
		if err := os.MkdirAll(filepath.Join(d, sub), 0o755); err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(filepath.Join(fixture, sub))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			b, err := os.ReadFile(filepath.Join(fixture, sub, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(d, sub, e.Name()), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(d, "dependencies.yaml"), deps, 0o644); err != nil {
			t.Fatal(err)
		}
		return d
	}
	app := copyTree("svc", "app")
	// The platform layer: a second surface of the service's own package,
	// declared in the other source. The fixture's instance health comes from
	// the sys contract now, so this layer is written here.
	plat := filepath.Join(root, "plat")
	if err := os.MkdirAll(filepath.Join(plat, "platform"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plat, "platform", "platform.proto"), []byte(`syntax = "proto3";

package c2sonly;

import "sys/spec.proto";

message PlatformPingRequest {
  string item_id = 1 [(spec.assert_required) = true];
}

message PlatformPingResponse {
  string result_id = 1 [(spec.assert_required) = true];
}

service PlatformApi {
  option (spec.service_c2s) = {auth_entitled_users: true};

  rpc PingPlatform(PlatformPingRequest) returns (PlatformPingResponse) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_USER, exposure: RPC_EXPOSURE_EXTERNAL, flags: [RPC_FLAG_PUBLIC_NO_AUTH]};
  }
}
`), 0o644); err != nil {
		t.Fatal(err)
	}

	project := t.TempDir()
	t.Chdir(project)
	err = Build(Params{ProtoTag: "latest", Config: &tacplusyaml.Config{
		Language: "go", Pkg: "com.example.fleet", OutputDir: "model",
		Src: app, Layer: "app",
		Sources: []tacplusyaml.Source{{Src: plat, Layer: "platform"}},
	}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(project, "model", "registry.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if g, ok := x["grpc_service"].(string); ok {
				s, _ := x["source"].(string)
				got[g] = s
			}
			for _, c := range x {
				walk(c)
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	walk(doc)
	if got["c2sonly.C2SOnlyApi"] != "app" || got["c2sonly.PlatformApi"] != "platform" {
		t.Errorf("service sources = %v, want app for C2SOnlyApi and platform for PlatformApi", got)
	}
}

// A contributed page declares client directives in its own proto and
// names its host's contract as a local source. Use the locked host contract.
func TestResolveFleetWebClient(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	put := func(rel, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(rel), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rel, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	put("fleet/dependencies.yaml", "{}\n")
	put("fleet/fleet.lock", "services: []\n")
	put("fleet/registry.yaml", "services:\n    - {name: echo, id: 1}\n    - {name: gateway, id: 2}\n    - {name: other, id: 3}\n")
	for _, svc := range []string{"echo", "gateway", "other"} {
		put("fleet/services/"+svc+".proto", "syntax = \"proto3\";\npackage "+svc+";\nimport \"sys/spec.proto\";\noption (spec.service) = {name: \""+svc+"\"};\n")
	}
	put("host/services/echo.proto", "package echo;\nimport \"sys/spec.proto\";\noption (spec.service) = {name: \"echo\"};\n// checkout only\n")
	put("web/clients/page.proto", "package page;\noption (spec.grpc_w2s_client) = {service: \"echo.Echo\"};\n")
	put("web/dependencies.yaml", "not: [the, fleet]\n")
	cfg := &tacplusyaml.Config{Kind: tacplusyaml.KindClient, Language: "typescript", Pkg: "com.example.page", Src: "web", OutputDir: "model", Sources: []tacplusyaml.Source{{Src: "host"}}, Depends: []string{"gateway"}}
	rc, err := resolveConfig(Params{Config: cfg, ProtoTag: "latest", SrcExplicit: true, ProtoSrcs: []string{filepath.Join(root, "fleet")}})
	if err != nil {
		t.Fatal(err)
	}
	defer rc.cleanup()
	for _, rel := range []string{"services/echo.proto", "services/gateway.proto", "clients/page.proto", "dependencies.yaml"} {
		source := "fleet"
		if rel == "clients/page.proto" {
			source = "web"
		}
		expected, err := os.ReadFile(filepath.Join(source, rel))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(rc.config.ProtoDir, rel))
		if err != nil || string(got) != string(expected) {
			t.Errorf("%s differs from %s: %v", rel, source, err)
		}
	}
	if _, err := os.Stat(filepath.Join(rc.config.ProtoDir, "services/other.proto")); !os.IsNotExist(err) {
		t.Error("unrelated service included")
	}

	// Without a fleet lock the explicit source still overrides the YAML.
	if err := os.Remove("fleet/fleet.lock"); err != nil {
		t.Fatal(err)
	}
	plain, err := resolveConfig(Params{Config: cfg, ProtoTag: "latest", SrcExplicit: true, ProtoSrcs: []string{filepath.Join(root, "fleet")}})
	if err != nil {
		t.Fatal(err)
	}
	defer plain.cleanup()
	for _, rel := range []string{"services/echo.proto", "clients/page.proto"} {
		if _, err := os.Stat(filepath.Join(plain.config.ProtoDir, rel)); !os.IsNotExist(err) {
			t.Errorf("explicit source unexpectedly included %s: %v", rel, err)
		}
	}
}
