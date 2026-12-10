// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package grpcserver_test

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"gitlab.com/example/dummy/stratum/tacplus/model/chassis/grpcserver"
	"gitlab.com/example/dummy/stratum/tacplus/model/chassis/servicemanager"
	"gitlab.com/example/dummy/stratum/tacplus/model/chassis/token"
	server "gitlab.com/example/dummy/stratum/tacplus/model/s2sm/grpc/servers/services/stratum"
	"gitlab.com/example/dummy/stratum/tacplus/model/types/generated/entitlements"
	"gitlab.com/example/dummy/stratum/tacplus/model/types/sys/configpush"
	"gitlab.com/example/dummy/stratum/tacplus/model/types/sys/spec"
	query "gitlab.com/example/dummy/stratum/tacplus/model/types/vservices/query"
	tenancy "gitlab.com/example/dummy/tenancy/tacplus/model/types/services/tenancy"
	tenantclient "gitlab.com/example/dummy/tenantclient/tacplus/model/c2sm/grpc/clients/services/stratum"
	tenantclientpb "gitlab.com/example/dummy/tenantclient/tacplus/model/types/sys/configpush"
	tenantclientspec "gitlab.com/example/dummy/tenantclient/tacplus/model/types/sys/spec"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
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
		{"fleet credential", "/", "cred-pair:deploy", "", "", grant, "alpha001", codes.PermissionDenied},
		{"tenant admin", "/tenants/alpha", "admin", "user", "", grant, "alpha001", codes.OK},
		{"kernel grant alone", "/", "cred-pair:deploy", "", "", "KERNEL_ANY", "alpha001", codes.PermissionDenied},
		{"trait reader", "/tenants/alpha", "stratum", "service", "", grant, "alpha001", codes.PermissionDenied},
		{"skipper service token", "/tenants/alpha", "skipper", "service", "", grant, "alpha001", codes.PermissionDenied},
		{"delegated user", "/tenants/alpha", "alice", "user", "skipper", grant, "alpha001", codes.OK},
		{"unlisted delegate", "/tenants/alpha", "alice", "user", "other", grant, "alpha001", codes.PermissionDenied},
		{"delegate without grant", "/tenants/alpha", "alice", "user", "skipper", "", "alpha001", codes.PermissionDenied},
		{"writer in other tenant", "/tenants/beta", "alice", "user", "skipper", grant, "alpha001", codes.PermissionDenied},
		{"request for another instance", "/tenants/alpha", "admin", "user", "", grant, "beta0001", codes.PermissionDenied},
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
	for _, revision := range []int64{0, -1} {
		t.Run(fmt.Sprintf("invalid acknowledged revision %d", revision), func(t *testing.T) {
			store.writes = revision - 1
			ctx := signedCaller(func(tok *token.TokenWrapper) {
				tok.SetSubject("admin").SetPrincipal("admin").SetNamespace("/tenants/alpha").SetSubType("user").
					SetServiceEntitlements(&entitlements.TokenEntitlements{Grants: []string{grant}})
			})
			_, err := plane.UpdateTenantSliceRecord(ctx, &configpush.UpdateTenantSliceRecordRequest{
				Item: &configpush.TenantSliceRecord{SliceField: 1}, TargetTenant: "alpha001",
			})
			if status.Code(err) != codes.Internal {
				t.Fatalf("revision %d returned %v, want INTERNAL", revision, err)
			}
		})
	}
}

// The tenant's store implements the generated handler against the same table
// its generated publisher watches. Create must never replace an existing row.
type wireWriter struct {
	server.SliceWriterHandler
	plane *wirePlane
}

func (w wireWriter) CreateTenantSliceRecord(_ context.Context, _ *servicemanager.Caller, req *configpush.CreateTenantSliceRecordRequest) (*configpush.CreateTenantSliceRecordResponse, error) {
	p := w.plane
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, exists := p.entries[req.GetItem().GetSliceField()]; exists {
		return nil, status.Error(codes.AlreadyExists, "slice exists")
	}
	rev := p.writeLocked(&wireChange{Type: query.RecordChangeType_RECORD_CHANGE_TYPE_ADD, Item: req.GetItem()})
	return &configpush.CreateTenantSliceRecordResponse{Revision: rev, Durability: req.GetDurability()}, nil
}

func (w wireWriter) DeleteTenantSliceRecord(_ context.Context, _ *servicemanager.Caller, req *configpush.DeleteTenantSliceRecordRequest) (*configpush.DeleteTenantSliceRecordResponse, error) {
	rev := w.plane.remove(req.GetSliceField())
	return &configpush.DeleteTenantSliceRecordResponse{Revision: rev, Durability: req.GetDurability()}, nil
}

// A tenant client writes and clears its settings through the generated store API.
func TestConfigPushWireTenantClientWritesAndClears(t *testing.T) {
	const tenant = "alpha001"
	owner := startOwner(t, "", tenant, "beta0001")
	plane := newWirePlane(t)
	startStore(t, plane, func() string { return owner.addr }, wireSubject(tenant, "stratum"))
	owner.holdsNone(t, tenant)

	auth, sign := grpcserver.NewSliceTestSigner(t)
	server.RegisterSliceWriterMethodAuth(auth)
	writer := server.NewSliceWriter(wireWriter{plane: plane})
	writer.SetAuthorizeFunc(auth.Authorize)
	writer.SetRouteCheckFunc(auth.CheckRoute)
	srv := grpc.NewServer()
	if err := writer.RegisterServices(srv); err != nil {
		t.Fatal(err)
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(lis)
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	clientWithGrant := func(grant string) *tenantclient.SliceWriterClient {
		jwt := sign(func(tok *token.TokenWrapper) {
			tok.SetSubject("settings-test-client").SetPrincipal("settings-test-client").SetNamespace("/tenants/alpha").SetSubType("user").
				SetServiceEntitlements(&entitlements.TokenEntitlements{Grants: []string{grant}})
		})
		return tenantclient.NewSliceWriterClient(conn, func() (string, error) { return jwt, nil })
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	value, err := proto.Marshal(&tenancy.TenancyTenantSettings{JoinMode: "invite"})
	if err != nil {
		t.Fatal(err)
	}
	create := clientWithGrant("STRATUM_SLICE_WRITER_CREATE_TENANT_SLICE_RECORD")
	req := &tenantclientpb.CreateTenantSliceRecordRequest{TargetTenant: tenant, Item: &tenantclientpb.TenantSliceRecord{SliceField: wireField, Value: value}}
	first, err := create.CreateTenantSliceRecord(ctx, req)
	if err != nil || first.GetRevision() <= 0 || first.GetDurability() != tenantclientspec.Durability_DURABILITY_LOCAL {
		t.Fatalf("first write: %v, %v", first, err)
	}
	owner.waitHolds(t, tenant, "invite", first.GetRevision())
	owner.holdsNone(t, "beta0001")
	if _, err := create.CreateTenantSliceRecord(ctx, req); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("duplicate create: %v", err)
	}
	clear := &tenantclientpb.DeleteTenantSliceRecordRequest{TargetTenant: tenant, SliceField: wireField}
	if _, err := create.DeleteTenantSliceRecord(ctx, clear); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("clear with create grant: %v", err)
	}
	del, err := clientWithGrant("STRATUM_SLICE_WRITER_DELETE_TENANT_SLICE_RECORD").DeleteTenantSliceRecord(ctx, clear)
	if err != nil || del.GetRevision() <= first.GetRevision() || del.GetDurability() != tenantclientspec.Durability_DURABILITY_LOCAL {
		t.Fatalf("clear: %v, %v", del, err)
	}
	owner.waitFor(t, tenant, "cleared settings", func(_ *tenancy.TenancyTenantSettings, _ int64, ok bool) bool { return !ok })
}
