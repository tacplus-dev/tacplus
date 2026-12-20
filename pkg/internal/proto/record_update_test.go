// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package proto

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	spec "github.com/tacplus-dev/tacplus/target/proto/spec/sys"
)

// Update<T> (tacplus#1275): a masked update of one entry, on every CRUD,
// non-private, write-capable record. The generated store wrapper serves it as
// Get, merge, ReplaceIfUnchanged; the handler never sees it, so the stamp must
// tell every wrapper generator which RPC it is.
func TestRecordUpdateSurfaceEmitted(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	dir := recordWriteFixture(t)
	if err := AppendRecordMapServiceToProtos(dir, dir, "ident"); err != nil {
		t.Fatalf("AppendRecordMapServiceToProtos: %v", err)
	}
	out, err := os.ReadFile(filepath.Join(dir, "query.proto"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	s2s := rpcBlock(t, text, "RecordMap")
	c2s := rpcBlock(t, text, "RecordQuery")

	want := regexp.MustCompile(`rpc UpdateXidRow\(UpdateXidRowRequest\) returns \(RecordWriteResult\) \{\n    option \(spec.rpc\) = \{principal: RPC_PRINCIPAL_SERVICE, auth_services: \["identity"\]\};\n    option \(spec.record_entry\) = \{record: "ident.XidRow", durability: DURABILITY_MEMORY, key_path: "item.xid", namespace_path: "item.tenant", masked_update: true\};`)
	if !want.MatchString(s2s) {
		t.Errorf("S2S half does not match %s", want)
	}
	if strings.Contains(s2s, "UpdateLinkRow(") {
		t.Error("an append-only record must get no Update<T>")
	}
	if strings.Contains(c2s, "UpdateXidRow(") {
		t.Error("the C2S half carries no write surface")
	}
	for _, w := range []string{
		`import "google/protobuf/field_mask.proto";`,
		"message UpdateXidRowRequest {\n  ident.XidRow item = 1;\n  google.protobuf.FieldMask update_mask = 2;\n  optional int64 expected_revision = 3;\n  RecordDurability durability = 4;\n}",
	} {
		if !strings.Contains(text, w) {
			t.Errorf("trait proto missing %q", w)
		}
	}
	if strings.Contains(text, "UpdateLinkRowRequest") {
		t.Error("an append-only record must get no Update<T>Request")
	}
	// No masked Apply op.
	if regexp.MustCompile(`update_xid_row = \d+`).MatchString(text) {
		t.Error("Apply must carry no masked update op")
	}

	dp, err := parser.NewDescriptorParser(dir)
	if err != nil {
		t.Fatalf("the injected plane must compile: %v", err)
	}
	info, err := dp.ConvertToProtoInfo("query.proto")
	if err != nil {
		t.Fatalf("ConvertToProtoInfo: %v", err)
	}
	var update, put *parser.MethodInfo
	for _, svc := range info.Services {
		for _, m := range svc.Methods {
			switch {
			case svc.Name == "RecordMap" && m.Name == "UpdateXidRow":
				update = m
			case svc.Name == "RecordMap" && m.Name == "PutXidRow":
				put = m
			}
		}
	}
	if update == nil || update.RecordEntry == nil {
		t.Fatal("UpdateXidRow carries no (spec.record_entry) stamp")
	}
	e := update.RecordEntry
	if !e.MaskedUpdate || e.Durability != spec.Durability_DURABILITY_MEMORY || strings.Join(e.KeyPath, ".") != "item.xid" ||
		strings.Join(e.NamespacePath, ".") != "item.tenant" || strings.Join(e.RowFields, ",") != "item" {
		t.Errorf("UpdateXidRow stamp = %+v", e)
	}
	if put == nil || put.RecordEntry == nil || put.RecordEntry.MaskedUpdate {
		t.Error("only Update<T> is stamped masked_update")
	}
}

// The per-type RecordOp block is eight numbers wide: the four row writes and
// four reserved spares, so a later op lands inside the type's own block.
func TestRecordOpBlockIsEightWide(t *testing.T) {
	row := recordType{pkg: "fleet", typeName: "Row", key: "id", keyType: "string", durability: "DURABILITY_LOCAL"}
	out, err := recordWriteMessages(traitPlane{}, []recordType{row})
	if err != nil {
		t.Fatal(err)
	}
	block := recordOpBlock("fleet.Row")
	if (block-recordOpBase)%8 != 0 {
		t.Fatalf("block %d is not on an eight-number boundary", block)
	}
	for _, w := range []string{
		"put_row = " + strconv.Itoa(block) + " ",
		"delete_row = " + strconv.Itoa(block+3) + " ",
		"reserved " + strconv.Itoa(block+4) + " to " + strconv.Itoa(block+7) + ";",
	} {
		if !strings.Contains(out, w) {
			t.Errorf("RecordOp missing %q", w)
		}
	}
}
