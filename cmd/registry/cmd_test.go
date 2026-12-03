// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"strings"
	"testing"
)

// The fleet-built table is rewritten between its marker lines only.
func TestReplaceTable(t *testing.T) {
	doc := "intro\n" + tableBegin + "\n| old |\n" + tableEnd + "\noutro\n"
	got, err := replaceTable(doc, "| new |\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := "intro\n" + tableBegin + "\n| new |\n" + tableEnd + "\noutro\n"; got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	if again, _ := replaceTable(got, "| new |\n"); again != got {
		t.Fatal("rewriting the same table must change nothing")
	}
	if _, err := replaceTable("no markers\n", "| new |\n"); err == nil || !strings.Contains(err.Error(), "no ") {
		t.Fatalf("err = %v, want the missing markers named", err)
	}
}
