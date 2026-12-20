// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package proto

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

func wirePinDescriptors(t *testing.T, dp *parser.DescriptorParser) *protoregistry.Files {
	t.Helper()
	files, err := protodesc.NewFiles(&descriptorpb.FileDescriptorSet{File: slices.Collect(maps.Values(dp.RawFileDescriptors()))})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestConfigPushWirePinsMatchMain(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	dir := t.TempDir()
	if err := CopySysProtos(dir); err != nil {
		t.Fatal(err)
	}
	if err := writeMinimalGeneratedStubs([]string{dir}); err != nil {
		t.Fatal(err)
	}
	dp, err := parser.NewDescriptorParserForFiles(dir, []string{
		"sys/configpush.proto", "sys/accounting.proto", "sys/query.proto", "sys/spec.proto",
	})
	if err != nil {
		t.Fatal(err)
	}
	files := wirePinDescriptors(t, dp)
	data, err := os.ReadFile("testdata/wire_pins_main.txt")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		if got := currentWirePin(files, line); got != line {
			t.Errorf("wire pin %q: got %q", line, got)
		}
	}
}

func currentWirePin(files *protoregistry.Files, line string) string {
	kind, rest, _ := strings.Cut(line, " ")
	name, value, _ := strings.Cut(rest, "=")
	if kind == "rpc" {
		name, _, _ = strings.Cut(rest, "(")
	}
	full := protoreflect.FullName(name)
	if kind == "enum" {
		// Enum value descriptors are scoped as siblings of the enum in protobuf.
		full = full.Parent()
	}
	desc, err := files.FindDescriptorByName(full)
	if err != nil {
		return "missing " + string(full)
	}
	switch d := desc.(type) {
	case protoreflect.FieldDescriptor:
		typ := d.Kind().String()
		if d.Message() != nil {
			typ += " " + string(d.Message().FullName())
		} else if d.Enum() != nil {
			typ += " " + string(d.Enum().FullName())
		}
		if d.IsMap() {
			typ = "map " + typ
		} else if d.IsList() {
			typ = "repeated " + typ
		}
		if oneof := d.ContainingOneof(); oneof != nil {
			typ += " oneof " + string(oneof.Name())
		}
		return fmt.Sprintf("msg %s=%d # %s", d.FullName(), d.Number(), typ)
	case protoreflect.MethodDescriptor:
		in, out := string(d.Input().FullName()), string(d.Output().FullName())
		if d.IsStreamingClient() {
			in = "stream " + in
		}
		if d.IsStreamingServer() {
			out = "stream " + out
		}
		return fmt.Sprintf("rpc %s(%s)->%s", d.FullName(), in, out)
	case protoreflect.EnumDescriptor:
		if kind == "enum" {
			if v := d.Values().ByName(protoreflect.FullName(name).Name()); v != nil {
				return fmt.Sprintf("enum %s.%s=%d", d.FullName(), v.Name(), v.Number())
			}
		}
		if kind == "reserved" && holdsReservation(value, d.ReservedNames(), d.ReservedRanges().Has) {
			return line
		}
	case protoreflect.MessageDescriptor:
		if kind == "reserved" && holdsReservation(value, d.ReservedNames(), d.ReservedRanges().Has) {
			return line
		}
	}
	return "missing or changed"
}

// Range pins use inclusive bounds. Enlarging or coalescing reservations still
// protects every old number, regardless of how protoc groups the ranges.
func holdsReservation[N ~int32](value string, names protoreflect.Names, has func(N) bool) bool {
	if name, err := strconv.Unquote(value); err == nil {
		return names.Has(protoreflect.Name(name))
	}
	lo, hi, _ := strings.Cut(value, "..")
	first, err1 := strconv.ParseInt(lo, 10, 32)
	last, err2 := strconv.ParseInt(hi, 10, 32)
	if err1 != nil || err2 != nil || first > last {
		return false
	}
	for n := first; n <= last; n++ {
		if !has(N(n)) {
			return false
		}
	}
	return true
}

func configPushRecordOp(t *testing.T, options string, methods ...protoreflect.Name) protoreflect.MessageDescriptor {
	t.Helper()
	dir := recordConfigPushFixture(t, ", tenant_owned: true", options)
	if _, err := AppendClientRPCsToProtos(dir, dir); err != nil {
		t.Fatal(err)
	}
	if err := AppendRecordMapServiceToProtos(dir, dir, "ident"); err != nil {
		t.Fatal(err)
	}
	dp, err := parser.NewDescriptorParser(dir)
	if err != nil {
		t.Fatal(err)
	}
	query, err := wirePinDescriptors(t, dp).FindFileByPath("query.proto")
	if err != nil {
		t.Fatal(err)
	}
	svc := query.Services().ByName("RecordMap")
	if svc == nil || svc.FullName() != "query.RecordMap" {
		t.Fatal("missing query.RecordMap")
	}
	for _, name := range methods {
		if svc.Methods().ByName(name) == nil {
			t.Errorf("missing %s.%s", svc.FullName(), name)
		}
	}
	op := query.Messages().ByName("RecordOp")
	if op == nil || op.Oneofs().ByName("op") == nil {
		t.Fatal("missing query.RecordOp.op")
	}
	return op
}

func recordOpCases(op protoreflect.MessageDescriptor) map[protoreflect.Name]protoreflect.FieldNumber {
	fields := op.Oneofs().ByName("op").Fields()
	cases := make(map[protoreflect.Name]protoreflect.FieldNumber)
	for i := 0; i < fields.Len(); i++ {
		field := fields.Get(i)
		cases[field.Name()] = field.Number()
	}
	return cases
}

func TestConfigPushRecordPlaneWirePins(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	plain := configPushRecordOp(t, "config_push: true",
		"PutTenantSliceRecord", "InsertIfAbsentTenantSliceRecord",
		"ReplaceIfUnchangedTenantSliceRecord", "DeleteTenantSliceRecord", "GetTenantSliceRecord",
		"WatchTenantSliceRecordChanges", "Apply")
	// No masked Update over the opaque slice, writer or not (tacplus#1275 Q1).
	if plain.ParentFile().Services().ByName("RecordMap").Methods().ByName("UpdateTenantSliceRecord") != nil {
		t.Error("config_push: true emitted RecordMap.UpdateTenantSliceRecord; the slice is opaque bytes and gets no masked Update")
	}
	// Literal tags of the eight-wide block (tacplus#1275; four wide at origin/main
	// c43758ca, where these were 20385480-20385483).
	slice := map[protoreflect.Name]protoreflect.FieldNumber{
		"put_tenant_slice_record":                  40770944,
		"insert_if_absent_tenant_slice_record":     40770945,
		"replace_if_unchanged_tenant_slice_record": 40770946,
		"delete_tenant_slice_record":               40770947,
	}
	other := recordOpCases(plain)
	for name, number := range slice {
		if got := other[name]; got != number {
			t.Errorf("RecordOp.%s = %d, want %d", name, got, number)
		}
		delete(other, name)
	}
	if len(other) == 0 {
		t.Fatal("fixture has no other RecordOp cases to compare")
	}

	writer := configPushRecordOp(t, `config_push: true, config_push_writers: {c2s_service: "store.SliceWriter"}`,
		"GetTenantSliceRecord", "WatchTenantSliceRecordChanges", "Apply")
	for _, number := range slice {
		if !writer.ReservedRanges().Has(number) {
			t.Errorf("writer RecordOp does not reserve %d", number)
		}
		if field := writer.Fields().ByNumber(number); field != nil {
			t.Errorf("writer %s reuses retired tag %d", field.FullName(), number)
		}
	}
	if cases := recordOpCases(writer); !maps.Equal(cases, other) {
		t.Errorf("writer RecordOp cases = %v, want %v", cases, other)
	}
}
