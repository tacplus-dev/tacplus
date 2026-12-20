// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// Gate self-test for Update<T> (tacplus#1275) on the record-egress HOST
// fixture. NOT generated: run.sh copies this file, and the shared
// record_update_vectors.json beside it, into the generated
// servers/vservices/egressquery package before `go test ./...`.
//
// What it pins:
//   - the generated recordmask package against the conformance vectors the
//     Rust and Java twins run too;
//   - the generated EgressRecordMap's UpdateVaultRow, served by the wrapper
//     as GetVaultRow, merge, ReplaceIfUnchangedVaultRow at the revision read:
//     the mask is refused before any read, a missing entry is NOT_FOUND and
//     never an upsert, a stale expected_revision is ABORTED before any write,
//     a conflict on the write is ABORTED and not retried, a read at a
//     revision of 0 or less or of another entry is INTERNAL and writes
//     nothing, and the tenant pin
//     and durability floor hold as on every other write.

package egressquery

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"gitlab.com/example/dummy/egressstratum/tacplus/model/chassis/recordmask"
	"gitlab.com/example/dummy/egressstratum/tacplus/model/chassis/servicemanager"
	egressvault_pb "gitlab.com/example/dummy/egressstratum/tacplus/model/types/services/egressvault"
	types "gitlab.com/example/dummy/egressstratum/tacplus/model/types/vservices/egressquery"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

type updateVector struct {
	Name   string          `json:"name"`
	Stored json.RawMessage `json:"stored"`
	Item   json.RawMessage `json:"item"`
	Paths  []string        `json:"paths"`
	Error  string          `json:"error"`
	Want   json.RawMessage `json:"want"`
}

func vaultRowJSON(t *testing.T, raw json.RawMessage) *egressvault_pb.VaultRow {
	t.Helper()
	row := &egressvault_pb.VaultRow{}
	if len(raw) > 0 {
		if err := protojson.Unmarshal(raw, row); err != nil {
			t.Fatalf("vector row %s: %v", raw, err)
		}
	}
	return row
}

func TestRecordUpdateMaskVectors(t *testing.T) {
	data, err := os.ReadFile("record_update_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []updateVector `json:"cases"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Cases) == 0 {
		t.Fatal("no vectors")
	}
	md := (&egressvault_pb.VaultRow{}).ProtoReflect().Descriptor()
	for _, c := range file.Cases {
		t.Run(c.Name, func(t *testing.T) {
			err := recordmask.Check(md, c.Paths, "row_id", "namespace")
			if c.Error != "" {
				if err == nil || !strings.Contains(err.Error(), c.Error) {
					t.Fatalf("want an error containing %q, got %v", c.Error, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("check: %v", err)
			}
			stored, item := vaultRowJSON(t, c.Stored), vaultRowJSON(t, c.Item)
			storedBefore, itemBefore := proto.Clone(stored), proto.Clone(item)
			got := recordmask.Merge(stored, item, c.Paths)
			if want := vaultRowJSON(t, c.Want); !proto.Equal(got, want) {
				t.Fatalf("merged %v, want %v", got, want)
			}
			if !proto.Equal(stored, storedBefore) || !proto.Equal(item, itemBefore) {
				t.Fatal("merge must not change its arguments")
			}
		})
	}
}

// updateHandler is the store behind UpdateVaultRow: one entry at a revision.
type updateHandler struct {
	EgressRecordMapHandler
	row         *egressvault_pb.VaultRow
	rev         int64
	gets        int
	replaceSeen *types.ReplaceIfUnchangedVaultRowRequest
	replaces    int
	conflict    bool
	// serve, when set, is what GetVaultRow answers whatever was asked: a store
	// answering another entry than the one named.
	serve *egressvault_pb.VaultRow
}

func (h *updateHandler) GetVaultRow(_ context.Context, _ *servicemanager.Caller, req *types.GetVaultRowRequest) (*types.GetVaultRowResponse, error) {
	h.gets++
	if h.serve != nil {
		return &types.GetVaultRowResponse{Item: h.serve, Revision: h.rev}, nil
	}
	if h.row == nil || req.GetRowId() != h.row.GetRowId() || req.GetNamespace() != h.row.GetNamespace() {
		return nil, status.Error(codes.NotFound, "no such entry")
	}
	return &types.GetVaultRowResponse{Item: h.row, Revision: h.rev}, nil
}

func (h *updateHandler) ReplaceIfUnchangedVaultRow(_ context.Context, _ *servicemanager.Caller, req *types.ReplaceIfUnchangedVaultRowRequest) (*types.RecordWriteResult, error) {
	h.replaces++
	h.replaceSeen = req
	if h.conflict || req.GetExpectedRevision() != h.rev {
		return nil, status.Error(codes.Aborted, "changed underneath")
	}
	h.row, h.rev = req.GetItem(), h.rev+1
	return &types.RecordWriteResult{Revision: h.rev, Durability: req.GetDurability()}, nil
}

func updateReq(item *egressvault_pb.VaultRow, paths ...string) *types.UpdateVaultRowRequest {
	return &types.UpdateVaultRowRequest{Item: item, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}}
}

func TestRecordUpdateWrapper(t *testing.T) {
	ctx := context.Background()
	stored := func() *egressvault_pb.VaultRow {
		return &egressvault_pb.VaultRow{RowId: "r1", Namespace: "/tenants/acme", Owner: "o", Title: "a", UpdatedAtMs: 5}
	}
	edit := &egressvault_pb.VaultRow{RowId: "r1", Namespace: "/tenants/acme", Owner: "o", Title: "b", UpdatedAtMs: 9}

	t.Run("merges and writes at the revision read", func(t *testing.T) {
		h := &updateHandler{row: stored(), rev: 7}
		resp, err := writeGuardServer(h, "/system").UpdateVaultRow(ctx, updateReq(edit, "title"))
		if err != nil {
			t.Fatal(err)
		}
		r := h.replaceSeen
		if r.GetExpectedRevision() != 7 || r.GetItem().GetTitle() != "b" || r.GetItem().GetUpdatedAtMs() != 5 {
			t.Fatalf("ReplaceIfUnchanged got %v", r)
		}
		if r.GetDurability() != types.RecordDurability_RECORD_DURABILITY_LOCAL || resp.GetRevision() != 8 {
			t.Fatalf("durability %v, revision %d", r.GetDurability(), resp.GetRevision())
		}
	})

	t.Run("expected_revision matching the read is accepted", func(t *testing.T) {
		h := &updateHandler{row: stored(), rev: 7}
		req := updateReq(edit, "title")
		req.ExpectedRevision = proto.Int64(7)
		if _, err := writeGuardServer(h, "/system").UpdateVaultRow(ctx, req); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("stale expected_revision is ABORTED before any write", func(t *testing.T) {
		h := &updateHandler{row: stored(), rev: 7}
		req := updateReq(edit, "title")
		req.ExpectedRevision = proto.Int64(6)
		_, err := writeGuardServer(h, "/system").UpdateVaultRow(ctx, req)
		wantCode(t, err, codes.Aborted, "not at expected_revision")
		if h.replaces != 0 {
			t.Fatal("a stale expected_revision must not reach ReplaceIfUnchanged")
		}
	})

	t.Run("a write in between is ABORTED and not retried", func(t *testing.T) {
		h := &updateHandler{row: stored(), rev: 7, conflict: true}
		_, err := writeGuardServer(h, "/system").UpdateVaultRow(ctx, updateReq(edit, "title"))
		wantCode(t, err, codes.Aborted, "changed underneath")
		if h.gets != 1 || h.replaces != 1 {
			t.Fatalf("Update must not retry: %d reads, %d writes", h.gets, h.replaces)
		}
	})

	t.Run("a missing entry is NOT_FOUND, never an upsert", func(t *testing.T) {
		h := &updateHandler{}
		_, err := writeGuardServer(h, "/system").UpdateVaultRow(ctx, updateReq(edit, "title"))
		wantCode(t, err, codes.NotFound, "no such entry")
		if h.replaces != 0 {
			t.Fatal("Update on a missing entry must write nothing")
		}
	})

	// The read is the store's: a revision that is not positive, or another
	// entry than the one named, is the store's fault, and nothing is written.
	t.Run("a read revision of 0 or less is INTERNAL, before any write", func(t *testing.T) {
		for _, rev := range []int64{0, -1} {
			h := &updateHandler{row: stored(), rev: rev}
			_, err := writeGuardServer(h, "/system").UpdateVaultRow(ctx, updateReq(edit, "title"))
			wantCode(t, err, codes.Internal, "UpdateVaultRow: GetVaultRow answered revision")
			if h.gets != 1 || h.replaces != 0 {
				t.Fatalf("revision %d: %d reads, %d writes; want one read and no write", rev, h.gets, h.replaces)
			}
		}
	})

	t.Run("a read of another entry is INTERNAL, before any write", func(t *testing.T) {
		for _, other := range []*egressvault_pb.VaultRow{
			{RowId: "r2", Namespace: "/tenants/acme", Owner: "o", Title: "a"},
			{RowId: "r1", Namespace: "/tenants/other", Owner: "o", Title: "a"},
		} {
			h := &updateHandler{row: stored(), rev: 7, serve: other}
			_, err := writeGuardServer(h, "/system").UpdateVaultRow(ctx, updateReq(edit, "title"))
			wantCode(t, err, codes.Internal, "UpdateVaultRow: GetVaultRow answered another entry")
			if h.gets != 1 || h.replaces != 0 {
				t.Fatalf("%v: %d reads, %d writes; want one read and no write", other, h.gets, h.replaces)
			}
		}
	})

	t.Run("a merged row that breaks an assert is refused before any write", func(t *testing.T) {
		row := stored()
		row.Label = &egressvault_pb.VaultLabel{Text: "a", Rank: 1}
		h := &updateHandler{row: row, rev: 7}
		_, err := writeGuardServer(h, "/system").UpdateVaultRow(ctx, updateReq(edit, "label.text"))
		wantCode(t, err, codes.InvalidArgument, "UpdateVaultRow: the merged entry is invalid")
		if h.gets != 1 || h.replaces != 0 {
			t.Fatalf("an invalid merged row must not be written: %d reads, %d writes", h.gets, h.replaces)
		}
	})

	t.Run("a bad mask is refused before any read", func(t *testing.T) {
		for _, paths := range [][]string{nil, {"*"}, {"nope"}, {"row_id"}, {"namespace"}, {"tags.x"}, {"label", "label.text"}} {
			h := &updateHandler{row: stored(), rev: 7}
			_, err := writeGuardServer(h, "/system").UpdateVaultRow(ctx, updateReq(edit, paths...))
			wantCode(t, err, codes.InvalidArgument, "UpdateVaultRow: update_mask")
			if h.gets != 0 {
				t.Fatalf("mask %v reached the store", paths)
			}
		}
	})

	t.Run("the tenant pin holds", func(t *testing.T) {
		h := &updateHandler{row: stored(), rev: 7}
		foreign := &egressvault_pb.VaultRow{RowId: "r1", Namespace: "/tenants/other", Owner: "o"}
		_, err := writeGuardServer(h, "/tenants/acme").UpdateVaultRow(ctx, updateReq(foreign, "title"))
		wantCode(t, err, codes.InvalidArgument, "names a tenant other than the caller's")
		if h.gets != 0 {
			t.Fatal("a foreign tenant's Update reached the store")
		}
	})

	t.Run("the durability floor holds", func(t *testing.T) {
		h := &updateHandler{row: stored(), rev: 7}
		req := updateReq(edit, "title")
		req.Durability = types.RecordDurability_RECORD_DURABILITY_MEMORY
		_, err := writeGuardServer(h, "/system").UpdateVaultRow(ctx, req)
		wantCode(t, err, codes.InvalidArgument, "below the record type's declared floor")
		if h.gets != 0 {
			t.Fatal("a write below the floor reached the store")
		}
	})

	t.Run("a durability above LOCAL is refused before any read", func(t *testing.T) {
		for _, d := range []types.RecordDurability{3, 4} {
			h := &updateHandler{row: stored(), rev: 7}
			req := updateReq(edit, "title")
			req.Durability = d
			_, err := writeGuardServer(h, "/system").UpdateVaultRow(ctx, req)
			wantCode(t, err, codes.InvalidArgument, "Durability has unknown enum value")
			if h.gets != 0 || h.replaces != 0 {
				t.Fatalf("a write asking for durability %d reached the store", d)
			}
		}
	})
}
