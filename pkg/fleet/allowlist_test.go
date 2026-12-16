// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestProvisioningAllowlist(t *testing.T) {
	root := t.TempDir()
	reg := filepath.Join(root, "registry")
	var services, entries string
	for i, name := range []string{"kernel", "invoice", "reader", "wildcard"} {
		id := 101 + i
		var deps []string
		if name == "invoice" || name == "reader" {
			deps = []string{"kernel"}
		}
		dir := serviceRepoID(t, root, name, id, reg, deps)
		path := filepath.Join(dir, "proto", "services", name+".proto")
		src := goldenRead(t, path)
		switch name {
		case "kernel":
			src = strings.Replace(src, "returns (PingRequest);", "returns (PingRequest) { option (spec.rpc) = {principal: RPC_PRINCIPAL_SERVICE}; }", 1)
			src = strings.Replace(src, "service Kernel {", "service TenantProvisioning {", 1)
			src = strings.Replace(src, `auth_services: ["*"]`, "auth_services_from_fleet_allowlist: true", 1)
		case "wildcard":
			src += "option (spec.all_grpc_s2s_clients) = true;\n"
		default:
			src += `option (spec.grpc_s2s_client) = {service: "kernel.TenantProvisioning"};` + "\n"
		}
		write(t, path, src)
		url := release(t, dir, "v1.0.0")
		entries += "    - {name: " + name + ", id: " + itoaInt(id) + ", contract: " + url + "}\n"
		services += "  - {name: " + name + ", version: \"1.0\", repo: " + url + "}\n"
	}
	write(t, filepath.Join(reg, "registry.yaml"), "scope: global\nservices:\n"+entries)
	fl := fleetRepo(t, root, reg, services)
	manifest := filepath.Join(fl, ManifestFile)
	original := "images: source\n" + goldenRead(t, manifest)
	write(t, manifest, original+"s2s-allowlist:\n  kernel.TenantProvisioning: [invoice]\n")
	r, err := Build(fl, filepath.Join(root, "out"))
	if err != nil {
		t.Fatal(err)
	}
	text := goldenRead(t, filepath.Join(r.ProtoDir, "services", "kernel.proto"))
	if !strings.Contains(text, `auth_services: ["invoice"]`) {
		t.Fatalf("expected only invoice: %s", text)
	}
	for _, tc := range []struct{ name, grant, refused string }{
		{"unconfigured", "", ""},
		{"no grants", "kernel.TenantProvisioning: []", ""},
		{"broad client only", "kernel.TenantProvisioning: [wildcard]", "must declare an explicit grpc_s2s_client"},
		{"unknown service", "kernel.TenantProvisioning: [unknown]", "not a fleet service"},
		{"star", "kernel.TenantProvisioning: ['*']", "not a fleet service"},
		{"wrong target", "invoice.Invoice: [reader]", "targets without auth_services_from_fleet_allowlist"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := original
			if tc.grant != "" {
				body += "s2s-allowlist:\n  " + tc.grant + "\n"
			}
			write(t, manifest, body)
			got, err := Build(fl, t.TempDir())
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("want %q, got %v", tc.refused, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Lock.Services[0].Name != "kernel" || got.Lock.Services[0].InputsDigest == r.Lock.Services[0].InputsDigest {
				t.Fatal("removing the grant must change the kernel image inputs")
			}
			raw := goldenRead(t, filepath.Join(got.ProtoDir, "services", "kernel.proto"))
			if strings.Contains(raw, "auth_services:") || !strings.Contains(raw, "auth_services_from_fleet_allowlist: true") {
				t.Fatalf("unexpected caller stamp: %s", raw)
			}
		})
	}
}

func TestProvisioningAllowlistExclusive(t *testing.T) {
	const service = "principal: RPC_PRINCIPAL_SERVICE"
	for _, tc := range []struct{ name, svc, rpc, want string }{
		{"service", "", service, ""},
		{"literal", `auth_services: ["*"]`, service, "another caller list"},
		{"ambient", "auth_services_from_fleet: true", service, "another caller list"},
		{"rpc list", "", service + ` auth_services: ["*"]`, "cannot override"},
		{"rpc user", "", service + " flags: [RPC_FLAG_AUTH_ANY_USER]", "cannot override"},
		{"rpc entitled", "", service + " flags: [RPC_FLAG_AUTH_ENTITLED_USERS]", "cannot override"},
		{"rpc public", "", service + " flags: [RPC_FLAG_PUBLIC_NO_AUTH]", "cannot override"},
		{"rpc self", "", service + " flags: [RPC_FLAG_SELF_AUTHENTICATES]", "cannot override"},
		{"rpc external", "", service + " exposure: RPC_EXPOSURE_EXTERNAL", "cannot override"},
		{"user principal", "", "principal: RPC_PRINCIPAL_USER", "cannot override"},
		{"tool principal", "", "principal: RPC_PRINCIPAL_MCP", "cannot override"},
		{"no declaration", "", "", "cannot override"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			annotation := ""
			if tc.rpc != "" {
				annotation = "option (spec.rpc) = {" + tc.rpc + "};"
			}
			write(t, filepath.Join(dir, "services", "kernel.proto"), `syntax = "proto3";
package kernel;
import "sys/spec.proto";
option (spec.service) = {name: "kernel"};
message Request {}
service TenantProvisioning {
  option (spec.service_s2s) = {auth_services_from_fleet_allowlist: true `+tc.svc+`};
  rpc CreateTenant(Request) returns (Request) { `+annotation+` }
}
`)
			err := stampFleetAuth(dir, nil, nil, nil)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "auth_services_from_fleet_allowlist") {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
}

func TestProvisioningAllowlistMixedSurface(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "services", "kernel.proto")
	write(t, path, `syntax = "proto3";
package kernel;
import "sys/spec.proto";
option (spec.service) = {name: "kernel"};
message Request {}
service Ordinary {
  option (spec.service_s2s) = {auth_services_from_fleet: true};
}
service TenantProvisioning {
  option (spec.service_s2s) = {auth_services_from_fleet_allowlist: true};
  rpc CreateTenant(Request) returns (Request) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_SERVICE};
  }
}
`)
	write(t, filepath.Join(dir, "services", "reader.proto"), `syntax = "proto3";
package reader;
import "sys/spec.proto";
option (spec.service) = {name: "reader"};
option (spec.all_grpc_s2s_clients) = true;
`)
	if err := stampFleetAuth(dir, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	raw := goldenRead(t, path)
	if !strings.Contains(raw, `auth_services: ["reader"]`) || !strings.Contains(raw, "auth_services_from_fleet_allowlist: true") {
		t.Fatal(raw)
	}
	for _, grants := range []map[string][]string{nil, {"kernel.TenantProvisioning": {"reader"}}} {
		err := stampFleetAuth(dir, map[string]bool{"kernel": true}, nil, grants)
		if err == nil || !strings.Contains(err.Error(), "needs auth_services_from_fleet_allowlist") {
			t.Fatalf("expected fleet-built host requirement, got %v", err)
		}
	}
}
