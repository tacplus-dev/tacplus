// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	"strings"
	"testing"
)

func TestParseServiceOptions_MemberPort(t *testing.T) {
	skipIfNoProtoc(t)

	p := volumeGroupParser(t, `
service Grid { option (spec.member_port) = {}; rpc Get(Ping) returns (Ping); }
service Plain { rpc Get(Ping) returns (Ping); }
`)
	got := map[string]bool{}
	for _, fd := range p.GetAllFiles() {
		for _, svc := range fd.Services {
			got[svc.Name] = svc.IsMemberPort
		}
	}
	if !got["Grid"] {
		t.Fatalf("Grid declares (spec.member_port) but IsMemberPort is false")
	}
	if got["Plain"] {
		t.Fatalf("Plain declares no (spec.member_port) but IsMemberPort is true")
	}
}

func TestValidateMemberPort(t *testing.T) {
	skipIfNoProtoc(t)

	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{
			name: "member port alone is fine",
			body: `service Grid { option (spec.member_port) = {}; rpc Get(Ping) returns (Ping); }`,
		},
		{
			name: "smb alone is still accepted (deprecated)",
			body: `service Grid { option (spec.smb) = {}; rpc Get(Ping) returns (Ping); }`,
		},
		{
			name:    "member port and smb on one service are refused",
			body:    `service Grid { option (spec.member_port) = {}; option (spec.smb) = {}; rpc Get(Ping) returns (Ping); }`,
			wantErr: "mptest.Grid declares both (spec.member_port) and the deprecated (spec.smb)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := volumeGroupParserFiles(t, map[string]string{"mptest.proto": tc.body})
			err := ValidateMemberPort(p)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateMemberPort: unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ValidateMemberPort error = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

func TestValidateMemberPortServingCert(t *testing.T) {
	cases := []struct {
		name       string
		label      string
		hasAutoTls bool
		wantErr    bool
	}{
		{name: "a service with auto_tls", label: "grid", hasAutoTls: true},
		{name: "a service without auto_tls is refused", label: "grid", wantErr: true},
		{name: "kernel without auto_tls supplies its own certificate", label: "kernel"},
		{name: "kernel with auto_tls", label: "kernel", hasAutoTls: true},
		{name: "a name that only contains kernel is refused", label: "kernelx", wantErr: true},
		{name: "a service in a kernel namespace is refused", label: "kernel.grid", wantErr: true},
		{name: "no label is refused", label: "", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateMemberPortServingCert(tc.label, tc.hasAutoTls)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("ValidateMemberPortServingCert(%q, %v): unexpected error: %v", tc.label, tc.hasAutoTls, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "declare auto_tls on its (spec.service_state)") {
				t.Fatalf("ValidateMemberPortServingCert(%q, %v) = %v, want the auto_tls refusal", tc.label, tc.hasAutoTls, err)
			}
		})
	}
}
