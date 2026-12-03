// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
)

// memberPortGateProtoDir is a flat proto dir whose package pkg declares
// (spec.member_port) on a service labelled pkg, with no auto_tls anywhere.
func memberPortGateProtoDir(t *testing.T, pkg string) string {
	t.Helper()
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sys"), 0o755); err != nil {
		t.Fatal(err)
	}
	spec, err := os.ReadFile(filepath.Join("..", "..", "..", "proto", "sys", "spec.proto"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sys", "spec.proto"), spec, 0o644); err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(`syntax = "proto3";
package PKG;
import "sys/spec.proto";
message Ping { string m = 1; }
service MemberService {
  option (spec.service_s2s) = {label: "PKG"};
  option (spec.member_port) = {};
  rpc Get(Ping) returns (Ping) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_SERVICE, auth_services: ["*"]};
  }
}
`, "PKG", pkg)
	if err := os.MkdirAll(filepath.Join(dir, "svc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "svc", pkg+".proto"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Only kernel, the certificate authority, may declare (spec.member_port)
// without auto_tls: it supplies its own serving certificate to the MemberPort
// its bootstrap constructs, so its ServiceManager owns no member port. Every
// other service without auto_tls is still refused (tacplus#1222). Go twin:
// TestGoMemberPortWithoutAutoTlsIsKernelsAlone; Rust's is in
// TestRustDetectMemberPort.
func TestJavaMemberPortWithoutAutoTlsIsKernelsAlone(t *testing.T) {
	build := func(pkg string) (javaSmTemplateData, error) {
		dir := memberPortGateProtoDir(t, pkg)
		cfg := &tactype.Config{JavaPackageBase: "com.example", SelfPackage: pkg, FlatProtoDir: dir}
		svcs := []ServiceInfo{{ProtoFile: "svc/" + pkg + ".proto", PackageName: pkg, ServiceName: "MemberService", GrpcName: pkg, ParentDir: "svc", IsGrpc: true, IsS2S: true, Config: cfg}}
		return buildJavaSmTemplateData(cfg, svcs, nil, "", nil, nil)
	}

	if _, err := build("grid"); err == nil || !strings.Contains(err.Error(), "declare auto_tls on its (spec.service_state)") {
		t.Fatalf("another service's member port without auto_tls must fail generation, got %v", err)
	}

	data, err := build("kernel")
	if err != nil {
		t.Fatalf("kernel may declare (spec.member_port) without auto_tls: %v", err)
	}
	if data.HasMemberPort {
		t.Fatal("kernel's ServiceManager has no auto_tls certificate to serve: it must own no member port")
	}
	sm := renderJavaTemplateForTest(t, "ServiceManager.java.tmpl", data)
	if strings.Contains(sm, "MemberPort") {
		t.Fatal("kernel's ServiceManager must not construct a member port")
	}
}
