// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	"strings"
	"testing"
)

// The trace_id query parameter and body key of an HTTP route are the
// platform's (#265): the gateway reads ?trace_id= into field 200. An rpc with a
// REST or W2S route whose request names another field trace_id fails
// generation.
func TestValidateReservedTraceParam(t *testing.T) {
	skipIfNoProtoc(t)

	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{
			name: "the injected field is the platform's",
			body: `
message Req { string q = 1; string trace_id = 200; }
service Api {
  option (spec.service_c2s) = {};
  rpc Get(Req) returns (Ping);
}
`,
		},
		{
			name: "an author's trace_id at another number",
			body: `
message Req { string trace_id = 3; }
service Api {
  option (spec.service_c2s) = {};
  rpc Get(Req) returns (Ping);
}
`,
			wantErr: "smbtest.Api.Get: request smbtest.Req field trace_id (3)",
		},
		{
			name: "a field whose JSON name is traceId",
			body: `
message Req { string traceId = 4; }
service Api {
  option (spec.service_c2s) = {};
  rpc Get(Req) returns (Ping);
}
`,
			wantErr: "smbtest.Api.Get: request smbtest.Req field traceId (4)",
		},
		{
			name: "a json_key of trace_id",
			body: `
message Req { string tid = 5 [(spec.json_key) = "trace_id"]; }
service Api {
  option (spec.service_c2s) = {};
  rpc Get(Req) returns (Ping);
}
`,
			wantErr: "smbtest.Api.Get: request smbtest.Req field tid (5)",
		},
		{
			name: "a json alias of traceId",
			body: `
message Req { string tid = 5 [(spec.json_aliases) = "traceId"]; }
service Api {
  option (spec.service_c2s) = {};
  rpc Get(Req) returns (Ping);
}
`,
			wantErr: "smbtest.Api.Get: request smbtest.Req field tid (5)",
		},
		{
			name: "an s2s-only rpc has no HTTP route",
			body: `
message Req { string trace_id = 3; }
service Api {
  option (spec.service_s2s) = {};
  rpc Get(Req) returns (Ping);
}
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateReservedTraceParam(smbParser(t, tc.body))
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("want no error, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("want an error naming %q, got none", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), "reserved") {
				t.Fatalf("error %q does not name %q as reserved", err, tc.wantErr)
			}
		})
	}
}
