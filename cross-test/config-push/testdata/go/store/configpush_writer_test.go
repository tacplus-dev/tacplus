// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package grpcserver_test

import (
	"context"
	"testing"

	"gitlab.com/example/dummy/stratum/tacplus/model/chassis/grpcserver"
	"gitlab.com/example/dummy/stratum/tacplus/model/chassis/servicemanager"
	"gitlab.com/example/dummy/stratum/tacplus/model/chassis/token"
	server "gitlab.com/example/dummy/stratum/tacplus/model/s2sm/grpc/servers/services/stratum"
	"gitlab.com/example/dummy/stratum/tacplus/model/types/generated/entitlements"
	"gitlab.com/example/dummy/stratum/tacplus/model/types/sys/configpush"
	"gitlab.com/example/dummy/stratum/tacplus/model/types/sys/spec"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type sliceStore struct {
	server.SliceWriterHandler
	writes int64
}

func (s *sliceStore) UpdateTenantSliceRecord(_ context.Context, _ *servicemanager.Caller, req *configpush.UpdateTenantSliceRecordRequest) (*configpush.UpdateTenantSliceRecordResponse, error) {
	s.writes++
	return &configpush.UpdateTenantSliceRecordResponse{Revision: s.writes, Durability: req.GetDurability()}, nil
}

func TestConfigPushNamedWriter(t *testing.T) {
	auth, signedCaller := grpcserver.NewSliceTestAuthorizer(t)
	server.RegisterSliceWriterMethodAuth(auth)
	store := &sliceStore{}
	plane := server.NewSliceWriter(store)
	plane.SetAuthorizeFunc(auth.Authorize)
	plane.SetRouteCheckFunc(auth.CheckRoute)

	const grant = "STRATUM_SLICE_WRITER_UPDATE_TENANT_SLICE_RECORD"
	for _, tc := range []struct {
		name, namespace, subject, kind, actor, grant, route string
		want                                                codes.Code
	}{
		{"deploy credential", "/", "cred-pair:deploy", "", "", grant, "alpha001", codes.OK},
		{"kernel grant alone", "/", "cred-pair:deploy", "", "", "KERNEL_ANY", "alpha001", codes.PermissionDenied},
		{"trait reader", "/tenants/alpha", "stratum", "service", "", grant, "alpha001", codes.PermissionDenied},
		{"skipper service token", "/tenants/alpha", "skipper", "service", "", grant, "alpha001", codes.PermissionDenied},
		{"delegated user", "/tenants/alpha", "alice", "user", "skipper", grant, "alpha001", codes.OK},
		{"unlisted delegate", "/tenants/alpha", "alice", "user", "other", grant, "alpha001", codes.PermissionDenied},
		{"delegate without grant", "/tenants/alpha", "alice", "user", "skipper", "", "alpha001", codes.PermissionDenied},
		{"writer in other tenant", "/tenants/beta", "alice", "user", "skipper", grant, "alpha001", codes.PermissionDenied},
		{"request for another instance", "/", "cred-pair:deploy", "", "", grant, "beta0001", codes.PermissionDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := signedCaller(func(tok *token.TokenWrapper) {
				tok.SetSubject(tc.subject).SetPrincipal(tc.subject).SetNamespace(tc.namespace).
					SetSubType(tc.kind).SetAct(tc.actor).
					SetServiceEntitlements(&entitlements.TokenEntitlements{Grants: []string{tc.grant}})
			})
			before := store.writes
			res, err := plane.UpdateTenantSliceRecord(ctx, &configpush.UpdateTenantSliceRecordRequest{
				Item:         &configpush.TenantSliceRecord{SliceField: 1, Value: []byte{1}},
				TargetTenant: tc.route,
			})
			if status.Code(err) != tc.want {
				t.Fatalf("UpdateTenantSliceRecord returned %v, want %v", err, tc.want)
			}
			if tc.want == codes.OK {
				if store.writes != before+1 || res.GetRevision() != store.writes || res.GetDurability() != spec.Durability_DURABILITY_LOCAL {
					t.Fatalf("handler writes %d, response %v", store.writes, res)
				}
			} else if store.writes != before {
				t.Fatalf("denied write reached the handler")
			}
		})
	}
}
