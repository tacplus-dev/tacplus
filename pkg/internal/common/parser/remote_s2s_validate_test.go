// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseRemoteS2S(t *testing.T) {
	skipIfNoProtoc(t)

	p := volumeGroupParserFiles(t, map[string]string{
		"redo.proto": `
option (spec.service) = {name: "redo"};
option (spec.grpc_s2s_client) = {service: "redo.Site", remote: true};
option (spec.grpc_s2s_client) = {service: "ledger.Ledger"};
service Site {
  option (spec.service_s2s) = {auth_services: ["stratum"], remote_auth_services: ["redo"]};
  rpc Get(Ping) returns (Ping);
}
`,
	})
	fd := p.GetAllFiles()["redo.proto"]
	if fd == nil {
		t.Fatal("redo.proto not parsed")
	}
	if want := []string{"ledger.Ledger"}; !reflect.DeepEqual(fd.GrpcS2SClients, want) {
		t.Errorf("GrpcS2SClients = %v, want %v: a remote client is never a local one", fd.GrpcS2SClients, want)
	}
	if want := []string{"redo.Site"}; !reflect.DeepEqual(fd.RemoteGrpcS2SClients, want) {
		t.Errorf("RemoteGrpcS2SClients = %v, want %v", fd.RemoteGrpcS2SClients, want)
	}
	if want := []string{"redo"}; !reflect.DeepEqual(fd.Services[0].RemoteAuthServices, want) {
		t.Errorf("RemoteAuthServices = %v, want %v", fd.Services[0].RemoteAuthServices, want)
	}
	if want := []string{"stratum"}; !reflect.DeepEqual(fd.Services[0].AuthServices, want) {
		t.Errorf("AuthServices = %v, want %v: remote_auth_services never joins auth_services", fd.Services[0].AuthServices, want)
	}
}

func TestValidateRemoteS2S(t *testing.T) {
	skipIfNoProtoc(t)

	site := func(remote string) string {
		return `
option (spec.service) = {name: "site"};
service Site {
  option (spec.service_s2s) = {auth_services: ["stratum"]` + remote + `};
  rpc Get(Ping) returns (Ping);
}
`
	}
	caller := `
option (spec.service) = {name: "caller"};
option (spec.grpc_s2s_client) = {service: "site.Site", remote: true};
`
	cases := []struct {
		name    string
		files   map[string]string
		wantErr string
	}{
		{
			name:  "the declared peer is admitted",
			files: map[string]string{"site.proto": site(`, remote_auth_services: ["caller"]`), "caller.proto": caller},
		},
		{
			name: "a service may call itself at another site, and keep a local client too",
			files: map[string]string{"site.proto": `
option (spec.service) = {name: "site"};
option (spec.grpc_s2s_client) = {service: "site.Site", remote: true};
option (spec.grpc_s2s_client) = {service: "site.Site"};
service Site {
  option (spec.service_s2s) = {auth_services: ["site"], remote_auth_services: ["site"]};
  rpc Get(Ping) returns (Ping);
}
`},
		},
		{
			name:  "a target whose proto is not in the run is not this check's",
			files: map[string]string{"caller.proto": caller},
		},
		{
			name:    "a target that admits no remote caller fails generation",
			files:   map[string]string{"site.proto": site(""), "caller.proto": caller},
			wantErr: `caller declares a remote client of site.Site, whose remote_auth_services does not admit "caller"`,
		},
		{
			name:    "a target that admits another remote caller fails generation",
			files:   map[string]string{"site.proto": site(`, remote_auth_services: ["other"]`), "caller.proto": caller},
			wantErr: `whose remote_auth_services does not admit "caller"`,
		},
		{
			name:    "auth_services does not admit a remote caller",
			files:   map[string]string{"site.proto": site(`, remote_auth_services: ["x"]`), "caller.proto": strings.Replace(caller, `"caller"`, `"stratum"`, 1)},
			wantErr: `does not admit "stratum"`,
		},
		{
			name:    "any service is refused",
			files:   map[string]string{"site.proto": site(`, remote_auth_services: ["*"]`)},
			wantErr: `site.Site: remote_auth_services entry "*" is not a service name`,
		},
		{
			name:    "a workload is refused",
			files:   map[string]string{"site.proto": site(`, remote_auth_services: ["caller/workloads/pigeon-[a-z0-9]+"]`)},
			wantErr: `remote_auth_services entry "caller/workloads/pigeon-[a-z0-9]+" is not a service name`,
		},
		{
			name:    "a pattern is refused",
			files:   map[string]string{"site.proto": site(`, remote_auth_services: ["red.*"]`)},
			wantErr: `remote_auth_services entry "red.*" is not a service name`,
		},
		{
			name: "a remote client of a client-facing service is refused",
			files: map[string]string{"site.proto": `
option (spec.service) = {name: "site"};
service Site {
  option (spec.service_c2s) = {};
  rpc Get(Ping) returns (Ping);
}
`, "caller.proto": caller},
			wantErr: "caller declares a remote client of site.Site, which is no (spec.service_s2s) surface",
		},
		{
			name: "a remote client needs a service identity to send",
			files: map[string]string{"site.proto": site(`, remote_auth_services: ["caller"]`), "caller.proto": `
option (spec.grpc_s2s_client) = {service: "site.Site", remote: true};
`},
			wantErr: "caller.proto declares a remote client but no (spec.service) identity",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := volumeGroupParserFiles(t, tc.files)
			err := ValidateRemoteS2S(p)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateRemoteS2S: unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateRemoteS2S: want error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ValidateRemoteS2S: error %q does not contain %q", err, tc.wantErr)
			}
		})
	}
}

func TestRemoteAuthForMethod(t *testing.T) {
	cases := []struct {
		name       string
		remote     []string
		methodAuth []string
		want       []string
	}{
		{name: "no remote callers admits none", remote: nil, methodAuth: nil, want: nil},
		{name: "a method with no auth_services of its own takes the service's remote list", remote: []string{"redo", "flock"}, want: []string{"redo", "flock"}},
		{name: "a method's own auth_services narrows the remote list", remote: []string{"redo", "flock"}, methodAuth: []string{"stratum", "redo"}, want: []string{"redo"}},
		{name: "a method whose auth_services names none of them admits no remote caller", remote: []string{"redo"}, methodAuth: []string{"stratum"}, want: nil},
		{name: "patterns are matched whole", remote: []string{"redo", "redox"}, methodAuth: []string{"red(o|ux)"}, want: []string{"redo"}},
		{name: "any service admits each named one", remote: []string{"redo"}, methodAuth: []string{"*"}, want: []string{"redo"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RemoteAuthForMethod(tc.remote, tc.methodAuth)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("RemoteAuthForMethod(%v, %v) = %v, want %v", tc.remote, tc.methodAuth, got, tc.want)
			}
		})
	}
}
