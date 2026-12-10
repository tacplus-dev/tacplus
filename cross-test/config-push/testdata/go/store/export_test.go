// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package grpcserver

import (
	"context"
	"testing"

	"gitlab.com/example/dummy/stratum/tacplus/model/chassis/token"
)

// NewSliceTestAuthorizer gives the external record-wrapper test the same signed
// callers and verifier used by the generated authorizer's own behavioral tests.
func NewSliceTestAuthorizer(t *testing.T) (Authorizer, func(func(*token.TokenWrapper)) context.Context) {
	t.Helper()
	auth, sign := NewSliceTestSigner(t)
	return auth, func(claims func(*token.TokenWrapper)) context.Context { return bearerCtx(sign(claims)) }
}

func NewSliceTestSigner(t *testing.T) (Authorizer, func(func(*token.TokenWrapper)) string) {
	t.Helper()
	key := newTestKey(t)
	auth := authorizerWithKeys(t, jwkForKey(t, key))
	auth.SetHostIdentity("/tenants/alpha", "spiffe://example.com/tenants/alpha001/services/stratum")
	return auth, func(claims func(*token.TokenWrapper)) string {
		return signedToken(t, key, claims)
	}
}
