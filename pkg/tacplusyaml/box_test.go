// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package tacplusyaml

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBoxRead(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, Filename), []byte(`language: go
output-dir: model
kind: service
box:
  copy: [{from: /usr/local/bin/oauth, to: /opt/oauth/oauth}]
  binary: /opt/oauth/oauth
  args: ["--config", "{config}", "--secrets", "{secrets}"]
  env: {RUST_LOG: info}
  ports: [9001]
  readiness: {http: {port: 9001, path: /healthz}, timeout_seconds: 60}
  config: {secrets: oauth}
  stop_timeout_seconds: 30
`), 0o644)
	cfg, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	b := cfg.Box
	if b == nil || b.Binary != "/opt/oauth/oauth" || len(b.Copy) != 1 || b.Copy[0].To != "/opt/oauth/oauth" ||
		len(b.Ports) != 1 || b.Ports[0] != 9001 || b.Readiness.HTTP.Path != "/healthz" || b.Readiness.TimeoutSeconds != 60 ||
		b.Config.Secrets != "oauth" || b.Env["RUST_LOG"] != "info" || b.StopTimeoutSeconds != 30 {
		t.Fatalf("box = %+v", b)
	}
}

func TestCheckBox(t *testing.T) {
	ok := func() *Box {
		return &Box{
			Copy:      []BoxCopy{{From: "/usr/local/bin/echo", To: "/opt/echo/echo"}},
			Binary:    "/opt/echo/echo",
			Args:      []string{"--config", "{config}"},
			Ports:     []int{9001},
			Readiness: &BoxReadiness{TCP: &BoxTCPCheck{Port: 9001}},
			Config:    &BoxConfig{},
		}
	}
	if err := CheckBox(KindService, ok()); err != nil {
		t.Fatal(err)
	}
	if err := CheckBox(KindClient, nil); err != nil {
		t.Fatalf("no box is fine for any kind: %v", err)
	}
	// A Java service runs on the fleetbox image's runtime, its jar copied in.
	java := ok()
	java.Binary, java.Args = BoxJava, []string{"-jar", "/opt/echo/echo"}
	if err := CheckBox(KindService, java); err != nil {
		t.Fatalf("java: %v", err)
	}
	for _, tc := range []struct {
		name string
		kind string
		edit func(*Box)
		want string
	}{
		{"client", KindClient, func(*Box) {}, "only a kind: service"},
		{"nokind", "", func(*Box) {}, "states no kind"},
		{"nocopy", KindService, func(b *Box) { b.Copy = nil }, "copy: names nothing"},
		{"relative", KindService, func(b *Box) { b.Copy[0].From = "bin/echo" }, `"bin/echo" is not an absolute path`},
		{"dotdot", KindService, func(b *Box) { b.Copy[0].To = "/opt/../etc" }, "is not an absolute path"},
		{"space", KindService, func(b *Box) { b.Copy[0].To = "/opt/my echo" }, "is not an absolute path"},
		{"reserved", KindService, func(b *Box) { b.Copy[0].To = "/etc/fleetbox/x" }, "the fleetbox image's own /etc/fleetbox"},
		{"overlap", KindService, func(b *Box) { b.Copy = append(b.Copy, BoxCopy{From: "/x", To: "/opt/echo"}) }, "over /opt/echo/echo"},
		{"nobinary", KindService, func(b *Box) { b.Binary = "" }, "binary is required"},
		{"notcopied", KindService, func(b *Box) { b.Binary = "/usr/local/bin/echo" }, "neither the Java runtime"},
		{"port0", KindService, func(b *Box) { b.Ports = []int{0} }, "port 0"},
		{"porttwice", KindService, func(b *Box) { b.Ports = []int{9001, 9001} }, "port 9001 twice"},
		{"twochecks", KindService, func(b *Box) { b.Readiness.HTTP = &BoxHTTPCheck{Port: 9001} }, "exactly one of tcp, http, exec"},
		{"nocheck", KindService, func(b *Box) { b.Readiness.TCP = nil }, "exactly one of tcp, http, exec"},
		{"emptyexec", KindService, func(b *Box) { b.Readiness = &BoxReadiness{Exec: &BoxExecCheck{}} }, "exec has no command"},
		{"noconfig", KindService, func(b *Box) { b.Config = nil }, "{config} and has no config"},
		{"nosecrets", KindService, func(b *Box) { b.Env = map[string]string{"S": "{secrets}"} }, "{secrets} and has no config.secrets"},
		{"badenv", KindService, func(b *Box) { b.Env = map[string]string{"1X": "y"} }, `env "1X"`},
		{"negstop", KindService, func(b *Box) { b.StopTimeoutSeconds = -1 }, "stop_timeout_seconds"},
	} {
		b := ok()
		tc.edit(b)
		if err := CheckBox(tc.kind, b); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
}

// An overlay's box replaces the base's, as contribute does.
func TestMergeConfigsBox(t *testing.T) {
	base := &Config{Box: &Box{Binary: "/a"}}
	if got := MergeConfigs(base, &Config{}); got.Box == nil || got.Box.Binary != "/a" {
		t.Fatalf("base box lost: %+v", got.Box)
	}
	if got := MergeConfigs(base, &Config{Box: &Box{Binary: "/b"}}); got.Box.Binary != "/b" {
		t.Fatalf("overlay box not taken: %+v", got.Box)
	}
}
