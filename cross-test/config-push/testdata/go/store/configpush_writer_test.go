// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package grpcserver_test

import (
	"context"
	"testing"

	"gitlab.com/example/dummy/stratum/tacplus/model/chassis/grpcserver"
	"gitlab.com/example/dummy/stratum/tacplus/model/chassis/servicemanager"
	"gitlab.com/example/dummy/stratum/tacplus/model/chassis/token"
	server "gitlab.com/example/dummy/stratum/tacplus/model/s2sm/grpc/servers/vservices/query"
	"gitlab.com/example/dummy/stratum/tacplus/model/types/generated/entitlements"
	"gitlab.com/example/dummy/stratum/tacplus/model/types/sys/configpush"
	"gitlab.com/example/dummy/stratum/tacplus/model/types/vservices/query"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type sliceStore struct {
	server.RecordMapHandler
	writes int64
}

func (s *sliceStore) PutTenantSliceRecord(_ context.Context, _ *servicemanager.Caller, req *query.PutTenantSliceRecordRequest) (*query.RecordWriteResult, error) {
	s.writes++
	return &query.RecordWriteResult{Revision: s.writes, Durability: req.GetDurability()}, nil
}

func TestConfigPushNamedWriter(t *testing.T) {
	auth, signedCaller := grpcserver.NewSliceTestAuthorizer(t)
	server.RegisterRecordMapMethodAuth(auth)
	store := &sliceStore{}
	plane := server.NewRecordMap(store)
	plane.SetAuthorizeFunc(auth.Authorize)
	plane.SetRouteCheckFunc(auth.CheckRoute)

	for _, tc := range []struct {
		name, namespace, subject, route string
		want                            codes.Code
	}{
		{"writer in own tenant", "/tenants/alpha", "settings-writer", "alpha001", codes.OK},
		{"trait reader", "/tenants/alpha", "stratum", "alpha001", codes.PermissionDenied},
		{"writer in other tenant", "/tenants/beta", "settings-writer", "alpha001", codes.PermissionDenied},
		{"request for another instance", "/tenants/alpha", "settings-writer", "beta0001", codes.PermissionDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := signedCaller(func(tok *token.TokenWrapper) {
				tok.SetSubType("service").SetSubject(tc.subject).SetNamespace(tc.namespace)
			})
			res, err := plane.PutTenantSliceRecord(ctx, &query.PutTenantSliceRecordRequest{
				Item:         &configpush.TenantSliceRecord{SliceField: 1, Value: []byte{1}},
				TargetTenant: tc.route,
			})
			if status.Code(err) != tc.want {
				t.Fatalf("PutTenantSliceRecord returned %v, want %v", err, tc.want)
			}
			if tc.want == codes.OK && res.GetRevision() != 1 {
				t.Errorf("got revision %d, want 1", res.GetRevision())
			}
		})
	}
	// A root cred-pair with the fleet CLI's default grants reaches the tenant
	// door but has no service identity in the slice's S2S writer list.
	root := signedCaller(func(tok *token.TokenWrapper) {
		tok.SetNamespace("/").SetSubject("cred-pair:deploy").SetPrincipal("cred-pair:deploy").
			SetServiceEntitlements(&entitlements.TokenEntitlements{Grants: []string{"KERNEL_ANY"}})
	})
	_, err := plane.PutTenantSliceRecord(root, &query.PutTenantSliceRecordRequest{
		Item:         &configpush.TenantSliceRecord{SliceField: 1, Value: []byte{1}},
		TargetTenant: "alpha001",
	})
	if status.Code(err) != codes.PermissionDenied {
		t.Errorf("root credential on the S2S surface returned %v, want PermissionDenied", err)
	}
	if store.writes != 1 {
		t.Errorf("handler received %d writes, want 1", store.writes)
	}
}
