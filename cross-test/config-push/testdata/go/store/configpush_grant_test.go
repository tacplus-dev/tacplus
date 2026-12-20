// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package grpcserver_test

import (
	"context"
	"testing"

	"gitlab.com/example/dummy/stratum/tacplus/model/chassis/grpcserver"
	"gitlab.com/example/dummy/stratum/tacplus/model/chassis/servicemanager"
	"gitlab.com/example/dummy/stratum/tacplus/model/chassis/token"
	"gitlab.com/example/dummy/stratum/tacplus/model/grants"
	server "gitlab.com/example/dummy/stratum/tacplus/model/s2sm/grpc/servers/services/stratum"
	"gitlab.com/example/dummy/stratum/tacplus/model/types/generated/entitlements"
	stratum "gitlab.com/example/dummy/stratum/tacplus/model/types/services/stratum"
	"gitlab.com/example/dummy/stratum/tacplus/model/types/sys/configpush"
	"gitlab.com/example/dummy/stratum/tacplus/model/types/sys/spec"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// sliceStore supplies Update and the write count shared by all three handlers.
type settingsWriter struct{ sliceStore }

func (s *settingsWriter) CreateTenantSliceRecord(_ context.Context, _ *servicemanager.Caller, req *configpush.CreateTenantSliceRecordRequest) (*configpush.CreateTenantSliceRecordResponse, error) {
	s.writes++
	return &configpush.CreateTenantSliceRecordResponse{Revision: s.writes, Durability: req.GetDurability()}, nil
}

func (s *settingsWriter) DeleteTenantSliceRecord(_ context.Context, _ *servicemanager.Caller, req *configpush.DeleteTenantSliceRecordRequest) (*configpush.DeleteTenantSliceRecordResponse, error) {
	s.writes++
	return &configpush.DeleteTenantSliceRecordResponse{Revision: s.writes, Durability: req.GetDurability()}, nil
}

func (s *settingsWriter) UpdateProbe(_ context.Context, _ *servicemanager.Caller, req *stratum.StratumPing) (*stratum.StratumPing, error) {
	return req, nil
}

func TestConfigPushSettingsWriteGrant(t *testing.T) {
	writeAny := []string{"STRATUM_WRITE_ANY"}
	anyGrant := []string{"STRATUM_ANY"}
	both := []string{writeAny[0], anyGrant[0]}
	if unknown := grants.UnknownTokens(both); len(unknown) != 0 {
		t.Fatalf("generated grant catalog is missing %v", unknown)
	}

	auth, signedCaller := grpcserver.NewSliceTestAuthorizer(t)
	server.RegisterSliceWriterMethodAuth(auth)
	store := &settingsWriter{}
	writer := server.NewSliceWriter(store)
	writer.SetAuthorizeFunc(auth.Authorize)
	writer.SetRouteCheckFunc(auth.CheckRoute)

	const (
		create = "STRATUM_SLICE_WRITER_CREATE_TENANT_SLICE_RECORD"
		update = "STRATUM_SLICE_WRITER_UPDATE_TENANT_SLICE_RECORD"
		del    = "STRATUM_SLICE_WRITER_DELETE_TENANT_SLICE_RECORD"
		alpha  = "/tenants/alpha"
		tid    = "alpha001"
	)
	for _, grant := range both {
		t.Run("UpdateProbe/"+grant, func(t *testing.T) {
			ctx := signedCaller(func(tok *token.TokenWrapper) {
				tok.SetSubject("alice").SetPrincipal("alice").SetNamespace(alpha).SetSubType("user").
					SetServiceEntitlements(&entitlements.TokenEntitlements{Grants: []string{grant}})
			})
			resp, err := writer.UpdateProbe(ctx, &stratum.StratumPing{TargetTenant: tid})
			if err != nil || resp.GetTargetTenant() != tid {
				t.Fatalf("UpdateProbe with %s: got %v, %v", grant, resp, err)
			}
		})
	}
	type acknowledgement interface {
		GetRevision() int64
		GetDurability() spec.Durability
	}
	for _, rpc := range []struct {
		name, grant, otherGrant string
		call                    func(context.Context, string) (acknowledgement, error)
	}{
		{"Create", create, update, func(ctx context.Context, route string) (acknowledgement, error) {
			return writer.CreateTenantSliceRecord(ctx, &configpush.CreateTenantSliceRecordRequest{
				TargetTenant: route, Item: &configpush.TenantSliceRecord{SliceField: 1, Value: []byte{1}},
			})
		}},
		{"Update", update, del, func(ctx context.Context, route string) (acknowledgement, error) {
			return writer.UpdateTenantSliceRecord(ctx, &configpush.UpdateTenantSliceRecordRequest{
				TargetTenant: route, Item: &configpush.TenantSliceRecord{SliceField: 1, Value: []byte{1}}, ExpectedRevision: 1,
			})
		}},
		{"Delete", del, create, func(ctx context.Context, route string) (acknowledgement, error) {
			return writer.DeleteTenantSliceRecord(ctx, &configpush.DeleteTenantSliceRecordRequest{
				TargetTenant: route, SliceField: 1, ExpectedRevision: 1,
			})
		}},
	} {
		t.Run(rpc.name, func(t *testing.T) {
			exact := []string{rpc.grant}
			for _, tc := range []struct {
				name, namespace, route, subject, kind, actor string
				grants                                       []string
				want                                         codes.Code
			}{
				{"write_any", alpha, tid, "alice", "user", "", writeAny, codes.PermissionDenied},
				{"any", alpha, tid, "alice", "user", "", anyGrant, codes.PermissionDenied},
				{"both_wildcards", alpha, tid, "alice", "user", "", both, codes.PermissionDenied},
				{"skipper_write_any", alpha, tid, "alice", "user", "skipper", writeAny, codes.PermissionDenied},
				{"skipper_any", alpha, tid, "alice", "user", "skipper", anyGrant, codes.PermissionDenied},
				{"skipper_both_wildcards", alpha, tid, "alice", "user", "skipper", both, codes.PermissionDenied},
				{"exact", alpha, tid, "alice", "user", "", exact, codes.OK},
				{"tenant_descendant", alpha + "/team", tid, "alice", "user", "", exact, codes.OK},
				{"skipper_exact", alpha, tid, "alice", "user", "skipper", exact, codes.OK},
				{"tenant_test_client", alpha, tid, "settings-test-client", "user", "", exact, codes.OK},
				{"beta_namespace", "/tenants/beta", tid, "alice", "user", "", exact, codes.PermissionDenied},
				{"beta_route", alpha, "beta0001", "alice", "user", "", exact, codes.PermissionDenied},
				{"fleet_deploy", "/", tid, "cred-pair:deploy", "", "", exact, codes.PermissionDenied},
				{"tenants_parent", "/tenants", tid, "alice", "user", "", exact, codes.PermissionDenied},
				{"platform", "/system", tid, "alice", "user", "", exact, codes.PermissionDenied},
				{"prefix_sibling", "/tenants/alphabet", tid, "alice", "user", "", exact, codes.PermissionDenied},
				{"other_rpc_grant", alpha, tid, "alice", "user", "", []string{rpc.otherGrant}, codes.PermissionDenied},
			} {
				t.Run(tc.name, func(t *testing.T) {
					ctx := signedCaller(func(tok *token.TokenWrapper) {
						tok.SetSubject(tc.subject).SetPrincipal(tc.subject).SetNamespace(tc.namespace).
							SetSubType(tc.kind).SetAct(tc.actor).
							SetServiceEntitlements(&entitlements.TokenEntitlements{Grants: tc.grants})
					})
					before := store.writes
					resp, err := rpc.call(ctx, tc.route)
					var wantCalls int64
					if tc.want == codes.OK {
						wantCalls = 1
					}
					if got, calls := status.Code(err), store.writes-before; got != tc.want || calls != wantCalls {
						t.Fatalf("status %v, handler calls %d; want %v, %d (err %v)", got, calls, tc.want, wantCalls, err)
					}
					if tc.want == codes.OK && (resp.GetRevision() <= 0 || resp.GetDurability() != spec.Durability_DURABILITY_LOCAL) {
						t.Fatalf("got %v, want positive revision and DURABILITY_LOCAL", resp)
					}
				})
			}
		})
	}
}
