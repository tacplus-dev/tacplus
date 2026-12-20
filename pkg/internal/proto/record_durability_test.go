// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package proto

import (
	"strings"
	"testing"

	spec "github.com/tacplus-dev/tacplus/target/proto/spec/sys"
)

// DURABILITY_REMOTE is retired in 3.0 (tacplus#1275 item 9): no remote redo
// delivers it. Both enums drop the value and reserve its number and name, so
// neither can be reintroduced with another meaning, and no write can ask for a
// guarantee nothing gives. The number still decodes (the enum is open): the
// generated request validation refuses it as an undefined enum number before
// any guard or handler, pinned per language by the record write guard
// self-tests in cross-test/current-generation/testdata.
func TestRecordDurabilityRemoteRetired(t *testing.T) {
	ed := spec.Durability(0).Descriptor()
	if v := ed.Values().ByNumber(3); v != nil {
		t.Errorf("spec.Durability still declares %s = 3", v.Name())
	}
	if !ed.ReservedNames().Has("DURABILITY_REMOTE") {
		t.Error("spec.Durability must reserve the name DURABILITY_REMOTE")
	}
	if !ed.ReservedRanges().Has(3) {
		t.Error("spec.Durability must reserve the number 3")
	}
	if _, ok := recordDurabilityLevels["DURABILITY_REMOTE"]; ok {
		t.Error("recordDurabilityLevels still maps DURABILITY_REMOTE")
	}
	if strings.Contains(recordWriteSharedMessages, "RECORD_DURABILITY_REMOTE = 3") {
		t.Error("the injected RecordDurability still declares RECORD_DURABILITY_REMOTE")
	}
	for _, want := range []string{"reserved 3;", `reserved "RECORD_DURABILITY_REMOTE";`} {
		if !strings.Contains(recordWriteSharedMessages, want) {
			t.Errorf("the injected RecordDurability must carry %q", want)
		}
	}
}
