// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// Gate self-test for the record-egress HOST fixture (#163). NOT generated:
// run.sh copies this file into the generated servers/vservices/egressquery
// package before `go test ./...`, so it drives the REAL generated
// EgressRecordMap wrapper in-process: a fake handler behind it, a fake
// authorizer in front of it, and the record write surface's guards between.
//
// What it pins, through the wrapper's own methods:
//   - durability: a write below VaultRow's LOCAL floor is refused, a write
//     naming none reaches the handler at LOCAL, a write asking for more than
//     LOCAL (an undefined number) is refused by request validation, and a
//     write the store acks
//     below that is not answered;
//   - tenant: a /tenants caller is pinned to its own tenant (stamped when
//     unset, refused when foreign), a /system peer is not, and a token that
//     still carries the retired `linked` claim (#171) is not widened by it;
//   - Apply: ops out of canonical lock order or naming one entry twice are
//     refused, each op is authorized as its single-type rpc, the handler sees
//     the highest floor, and a short answer is not returned.

package egressquery

import (
	"context"
	"strings"
	"testing"

	wrapperToken "gitlab.com/example/dummy/egressstratum/tacplus/model/chassis/token"
	"gitlab.com/example/dummy/egressstratum/tacplus/model/chassis/servicemanager"
	types "gitlab.com/example/dummy/egressstratum/tacplus/model/types/vservices/egressquery"
	egressvault_pb "gitlab.com/example/dummy/egressstratum/tacplus/model/types/services/egressvault"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// writeGuardHandler implements only the write rpcs the test drives; the
// embedded interface panics on anything else.
type writeGuardHandler struct {
	EgressRecordMapHandler
	putSeen   *types.PutVaultRowRequest
	delSeen   *types.DeleteVaultRowRequest
	applySeen *types.RecordApplyRequest
	ack       types.RecordDurability
	results   int
}

func (h *writeGuardHandler) PutVaultRow(_ context.Context, _ *servicemanager.Caller, req *types.PutVaultRowRequest) (*types.RecordWriteResult, error) {
	h.putSeen = req
	return &types.RecordWriteResult{Revision: 1, Durability: h.ack}, nil
}

func (h *writeGuardHandler) DeleteVaultRow(_ context.Context, _ *servicemanager.Caller, req *types.DeleteVaultRowRequest) (*types.RecordWriteResult, error) {
	h.delSeen = req
	return &types.RecordWriteResult{Revision: 2, Durability: h.ack}, nil
}

func (h *writeGuardHandler) Apply(_ context.Context, _ *servicemanager.Caller, req *types.RecordApplyRequest) (*types.RecordApplyResponse, error) {
	h.applySeen = req
	n := h.results
	if n < 0 {
		n = len(req.GetOps())
	}
	resp := &types.RecordApplyResponse{}
	for i := 0; i < n; i++ {
		resp.Results = append(resp.Results, &types.RecordWriteResult{Revision: int64(i + 1), Durability: h.ack})
	}
	return resp, nil
}

// writeGuardServer builds the wrapper with an authorizer that verifies a
// caller in namespace ns and refuses every full method in deny.
func writeGuardServer(h EgressRecordMapHandler, ns string, deny ...string) *EgressRecordMap {
	return writeGuardServerLinked(h, ns, nil, deny...)
}

// writeGuardServerLinked is writeGuardServer with a verified token that also
// carries the retired `linked` claim naming linked, as a token minted before
// #171 may.
func writeGuardServerLinked(h EgressRecordMapHandler, ns string, linked []string, deny ...string) *EgressRecordMap {
	p := NewEgressRecordMap(h)
	p.SetAuthorizeFunc(func(_ context.Context, fullMethod string, _ any) (*wrapperToken.TokenWrapper, error) {
		for _, d := range deny {
			if strings.HasSuffix(fullMethod, "/"+d) {
				return nil, status.Error(codes.PermissionDenied, "denied: "+d)
			}
		}
		tok := wrapperToken.NewImmutableToken(nil).SetSubject("spiffe://example.com" + ns + "/services/egressvault").SetNamespace(ns)
		if len(linked) > 0 {
			tok.SetListField("linked", linked)
		}
		return tok, nil
	})
	return p
}

func vaultRow(id, ns string) *egressvault_pb.VaultRow {
	return &egressvault_pb.VaultRow{RowId: id, Namespace: ns, Owner: "o"}
}

func wantCode(t *testing.T, err error, code codes.Code, substr string) {
	t.Helper()
	if status.Code(err) != code || !strings.Contains(status.Convert(err).Message(), substr) {
		t.Fatalf("want %v containing %q, got %v", code, substr, err)
	}
}

func TestRecordWriteGuardDurabilityFloor(t *testing.T) {
	ctx := context.Background()
	h := &writeGuardHandler{ack: types.RecordDurability_RECORD_DURABILITY_LOCAL}
	p := writeGuardServer(h, "/system")

	_, err := p.PutVaultRow(ctx, &types.PutVaultRowRequest{Item: vaultRow("r1", "/tenants/acme"), Durability: types.RecordDurability_RECORD_DURABILITY_MEMORY})
	wantCode(t, err, codes.InvalidArgument, "below the record type's declared floor RECORD_DURABILITY_LOCAL")
	if h.putSeen != nil {
		t.Fatal("a write below the floor must not reach the handler")
	}

	if _, err := p.PutVaultRow(ctx, &types.PutVaultRowRequest{Item: vaultRow("r1", "/tenants/acme")}); err != nil {
		t.Fatalf("a write naming no durability must be accepted: %v", err)
	}
	if got := h.putSeen.GetDurability(); got != types.RecordDurability_RECORD_DURABILITY_LOCAL {
		t.Fatalf("the handler must receive the floor, got %v", got)
	}

	h.ack = types.RecordDurability_RECORD_DURABILITY_MEMORY
	_, err = p.PutVaultRow(ctx, &types.PutVaultRowRequest{Item: vaultRow("r1", "/tenants/acme")})
	wantCode(t, err, codes.Internal, "acked the write below the durability the request required")
}

// The RecordDurability enum is open on the wire: a number above LOCAL (3, the
// retired REMOTE, or any other) still decodes. No store delivers more than
// LOCAL (tacplus#1275). The generated request validation refuses an enum number
// the enum does not declare, so such a write is INVALID_ARGUMENT before the
// guards and the handler, on every write: unary (Put, Delete, InsertIfAbsent,
// ReplaceIfUnchanged), Apply (request and per op) and Update<T>
// (record_update_test.go).
func TestRecordWriteGuardDurabilityAboveLocalRefused(t *testing.T) {
	ctx := context.Background()
	h := &writeGuardHandler{ack: types.RecordDurability(3), results: -1}
	p := writeGuardServer(h, "/system")
	const undefined = "Durability has unknown enum value"

	for _, d := range []types.RecordDurability{3, 4} {
		_, err := p.PutVaultRow(ctx, &types.PutVaultRowRequest{Item: vaultRow("r1", "/tenants/acme"), Durability: d})
		wantCode(t, err, codes.InvalidArgument, undefined)
		_, err = p.DeleteVaultRow(ctx, &types.DeleteVaultRowRequest{RowId: "r1", Namespace: "/tenants/acme", Durability: d})
		wantCode(t, err, codes.InvalidArgument, undefined)
		// The handler does not implement these two: reaching it panics.
		_, err = p.InsertIfAbsentVaultRow(ctx, &types.InsertIfAbsentVaultRowRequest{Item: vaultRow("r1", "/tenants/acme"), Durability: d})
		wantCode(t, err, codes.InvalidArgument, undefined)
		_, err = p.ReplaceIfUnchangedVaultRow(ctx, &types.ReplaceIfUnchangedVaultRowRequest{
			Item: vaultRow("r1", "/tenants/acme"), Expected: &types.ReplaceIfUnchangedVaultRowRequest_ExpectedRevision{ExpectedRevision: 1}, Durability: d,
		})
		wantCode(t, err, codes.InvalidArgument, undefined)
		_, err = p.Apply(ctx, &types.RecordApplyRequest{Ops: []*types.RecordOp{putOp("a")}, Durability: d})
		wantCode(t, err, codes.InvalidArgument, undefined)
		op := putOp("a")
		op.GetPutVaultRow().Durability = d
		_, err = p.Apply(ctx, &types.RecordApplyRequest{Ops: []*types.RecordOp{auditOp(1), op}})
		wantCode(t, err, codes.InvalidArgument, undefined)
	}
	if h.putSeen != nil || h.delSeen != nil || h.applySeen != nil {
		t.Fatal("a write asking for more than LOCAL must not reach the handler")
	}
}

func TestRecordWriteGuardTenantPin(t *testing.T) {
	ctx := context.Background()
	h := &writeGuardHandler{ack: types.RecordDurability_RECORD_DURABILITY_LOCAL}
	tenant := writeGuardServer(h, "/tenants/acme")

	// A key-addressed write names its tenant beside the key; unset is stamped.
	// (A row's own tenant field is required by VaultRow, so validation refuses
	// an unset one before any pin runs.)
	if _, err := tenant.DeleteVaultRow(ctx, &types.DeleteVaultRowRequest{RowId: "r1"}); err != nil {
		t.Fatalf("a tenant caller's unset tenant must be stamped, not refused: %v", err)
	}
	if got := h.delSeen.GetNamespace(); got != "/tenants/acme" {
		t.Fatalf("stamped tenant = %q, want /tenants/acme", got)
	}
	_, err := tenant.DeleteVaultRow(ctx, &types.DeleteVaultRowRequest{RowId: "r1", Namespace: "/tenants/beta"})
	wantCode(t, err, codes.InvalidArgument, "DeleteVaultRow: namespace names a tenant other than the caller's")
	if _, err := tenant.PutVaultRow(ctx, &types.PutVaultRowRequest{Item: vaultRow("r1", "/tenants/acme")}); err != nil {
		t.Fatalf("a tenant caller writing its own tenant's row must pass: %v", err)
	}
	_, err = tenant.PutVaultRow(ctx, &types.PutVaultRowRequest{Item: vaultRow("r1", "/tenants/beta")})
	wantCode(t, err, codes.InvalidArgument, "names a tenant other than the caller's")

	system := writeGuardServer(h, "/system")
	if _, err := system.PutVaultRow(ctx, &types.PutVaultRowRequest{Item: vaultRow("r1", "/tenants/beta")}); err != nil {
		t.Fatalf("a /system peer keeps the fleet-wide reach: %v", err)
	}
	if got := h.putSeen.GetItem().GetNamespace(); got != "/tenants/beta" {
		t.Fatalf("a /system peer's tenant must pass untouched, got %q", got)
	}
}

// The `linked` claim is retired (#171): a tenant caller whose token still
// names /tenants/beta in one is held to its own tenant exactly as one without.
func TestRecordWriteGuardLinkedClaimWidensNothing(t *testing.T) {
	ctx := context.Background()
	h := &writeGuardHandler{ack: types.RecordDurability_RECORD_DURABILITY_LOCAL}
	tenant := writeGuardServerLinked(h, "/tenants/acme", []string{"/tenants/beta"})

	if _, err := tenant.PutVaultRow(ctx, &types.PutVaultRowRequest{Item: vaultRow("r1", "/tenants/acme")}); err != nil {
		t.Fatalf("a tenant caller writing its own tenant's row must pass: %v", err)
	}
	h.putSeen = nil
	_, err := tenant.PutVaultRow(ctx, &types.PutVaultRowRequest{Item: vaultRow("r1", "/tenants/beta")})
	wantCode(t, err, codes.InvalidArgument, "names a tenant other than the caller's")
	if h.putSeen != nil {
		t.Fatal("a write to a tenant only the linked claim names must not reach the handler")
	}
	_, err = tenant.DeleteVaultRow(ctx, &types.DeleteVaultRowRequest{RowId: "r1", Namespace: "/tenants/beta"})
	wantCode(t, err, codes.InvalidArgument, "DeleteVaultRow: namespace names a tenant other than the caller's")
	if _, err := tenant.DeleteVaultRow(ctx, &types.DeleteVaultRowRequest{RowId: "r1"}); err != nil {
		t.Fatalf("an unset tenant must be stamped: %v", err)
	}
	if got := h.delSeen.GetNamespace(); got != "/tenants/acme" {
		t.Fatalf("stamped tenant = %q, want the caller's own /tenants/acme", got)
	}
	foreign := &types.RecordOp{Op: &types.RecordOp_PutVaultRow{PutVaultRow: &types.PutVaultRowRequest{Item: vaultRow("a", "/tenants/beta")}}}
	_, err = tenant.Apply(ctx, &types.RecordApplyRequest{Ops: []*types.RecordOp{foreign}})
	wantCode(t, err, codes.InvalidArgument, "Apply (put_vault_row): item.namespace names a tenant other than the caller's")
}

func putOp(id string) *types.RecordOp {
	return &types.RecordOp{Op: &types.RecordOp_PutVaultRow{PutVaultRow: &types.PutVaultRowRequest{Item: vaultRow(id, "/tenants/acme")}}}
}

func auditOp(seq int64) *types.RecordOp {
	return &types.RecordOp{Op: &types.RecordOp_InsertIfAbsentVaultAuditRow{InsertIfAbsentVaultAuditRow: &types.InsertIfAbsentVaultAuditRowRequest{
		Item: &egressvault_pb.VaultAuditRow{Seq: seq, Namespace: "/tenants/acme", Owner: "o"}}}}
}

func TestRecordApplyGuard(t *testing.T) {
	ctx := context.Background()
	h := &writeGuardHandler{ack: types.RecordDurability_RECORD_DURABILITY_LOCAL, results: -1}
	p := writeGuardServer(h, "/system")

	// egressvault.VaultAuditRow sorts before egressvault.VaultRow.
	_, err := p.Apply(ctx, &types.RecordApplyRequest{Ops: []*types.RecordOp{putOp("a"), auditOp(1)}})
	wantCode(t, err, codes.InvalidArgument, "out of canonical lock order")
	_, err = p.Apply(ctx, &types.RecordApplyRequest{Ops: []*types.RecordOp{putOp("a"), putOp("a")}})
	wantCode(t, err, codes.InvalidArgument, "ops[1] is out of canonical lock order")
	// Integer keys order numerically: 9 before 10.
	if _, err := p.Apply(ctx, &types.RecordApplyRequest{Ops: []*types.RecordOp{auditOp(9), auditOp(10)}}); err != nil {
		t.Fatalf("integer keys order numerically: %v", err)
	}
	_, err = p.Apply(ctx, &types.RecordApplyRequest{Ops: []*types.RecordOp{{}}})
	wantCode(t, err, codes.InvalidArgument, "ops[0] names no operation")

	if _, err := p.Apply(ctx, &types.RecordApplyRequest{Ops: []*types.RecordOp{auditOp(1), putOp("a"), putOp("b")}}); err != nil {
		t.Fatalf("ops in canonical order must be accepted: %v", err)
	}
	if got := h.applySeen.GetDurability(); got != types.RecordDurability_RECORD_DURABILITY_LOCAL {
		t.Fatalf("an Apply is acked at the highest floor its ops involve (LOCAL), handler saw %v", got)
	}
	_, err = p.Apply(ctx, &types.RecordApplyRequest{Ops: []*types.RecordOp{putOp("a")}, Durability: types.RecordDurability_RECORD_DURABILITY_MEMORY})
	wantCode(t, err, codes.InvalidArgument, "the request asks for a durability below egressvault.VaultRow's declared floor")

	h.results = 1
	_, err = p.Apply(ctx, &types.RecordApplyRequest{Ops: []*types.RecordOp{putOp("a"), putOp("b")}})
	wantCode(t, err, codes.Internal, "answered 1 results for 2 ops")
	h.results = -1
	h.ack = types.RecordDurability_RECORD_DURABILITY_MEMORY
	_, err = p.Apply(ctx, &types.RecordApplyRequest{Ops: []*types.RecordOp{putOp("a")}})
	wantCode(t, err, codes.Internal, "acked ops[0] below the durability the request required")

	// Each op is authorized as its single-type rpc: Apply itself is allowed,
	// PutVaultRow is not, so an Apply carrying a Put is refused with the
	// authorizer's own answer and never reaches the handler.
	h.ack = types.RecordDurability_RECORD_DURABILITY_LOCAL
	h.applySeen = nil
	denied := writeGuardServer(h, "/system", "PutVaultRow")
	_, err = denied.Apply(ctx, &types.RecordApplyRequest{Ops: []*types.RecordOp{putOp("a")}})
	wantCode(t, err, codes.PermissionDenied, "denied: PutVaultRow")
	if h.applySeen != nil {
		t.Fatal("an Apply carrying an op its caller may not make must not reach the handler")
	}
	if _, err := denied.Apply(ctx, &types.RecordApplyRequest{Ops: []*types.RecordOp{auditOp(1)}}); err != nil {
		t.Fatalf("an Apply whose ops the caller may all make must pass: %v", err)
	}

	// The tenant pin runs per op.
	tenant := writeGuardServer(h, "/tenants/acme")
	foreign := &types.RecordOp{Op: &types.RecordOp_PutVaultRow{PutVaultRow: &types.PutVaultRowRequest{Item: vaultRow("a", "/tenants/beta")}}}
	_, err = tenant.Apply(ctx, &types.RecordApplyRequest{Ops: []*types.RecordOp{foreign}})
	wantCode(t, err, codes.InvalidArgument, "Apply (put_vault_row): item.namespace names a tenant other than the caller's")
}
