// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/templates"
)

// #1248: a workload's bootstrap token is exchanged once for a refresh token;
// every later renewal presents that refresh token and the authority answers with
// an access token alone (a service-typed refresh does not rotate). The minter
// must keep the refresh token it holds, as go's does, while the first exchange
// still requires one. cross-test/external-token runs the behavior.
func TestRustBootstrapMinterKeepsItsRefreshTokenAcrossRenewals(t *testing.T) {
	src, err := templates.FS.ReadFile("rust/chassis/service_im/src/token_minter.rs.tmpl")
	if err != nil {
		t.Fatalf("read rust/chassis/service_im/src/token_minter.rs.tmpl: %v", err)
	}
	for _, want := range []string{"bootstrapped: RwLock<bool>,", "*bootstrapped = true;", "None if !*bootstrapped =>"} {
		if !strings.Contains(string(src), want) {
			t.Fatalf("token_minter template lacks %q: a renewal without a refresh token in the response must keep the held one", want)
		}
	}
}
