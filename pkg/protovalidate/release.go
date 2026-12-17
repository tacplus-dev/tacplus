// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package protovalidate

import (
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	pb "google.golang.org/protobuf/types/descriptorpb"

	spec "github.com/tacplus-dev/tacplus/target/proto/spec/sys"
)

func descriptors(data []byte) ([]*pb.FileDescriptorProto, error) {
	var set pb.FileDescriptorSet
	if err := proto.Unmarshal(data, &set); err != nil {
		return nil, err
	}
	if len(set.File) == 0 {
		return nil, fmt.Errorf("empty descriptor set")
	}
	if _, err := protodesc.NewFiles(&set); err != nil {
		return nil, err
	}
	for _, f := range set.File {
		f.SourceCodeInfo = nil
	}
	return set.File, nil
}

// CheckRelease verifies a PATCH or MINOR against complete, validated descriptor
// sets. Comments and locations are not contracts. Behavioral review is separate.
func CheckRelease(baseline, candidate []byte, minor bool) error {
	old, err := descriptors(baseline)
	if err != nil {
		return fmt.Errorf("baseline: %w", err)
	}
	next, err := descriptors(candidate)
	if err != nil {
		return fmt.Errorf("candidate: %w", err)
	}
	files := byName(next)
	// The binary decodes extensions by number. Only waive the size ceiling
	// when the candidate actually declares that same option.
	sizeOption := protodesc.ToFieldDescriptorProto(spec.E_AssertMaxSize.TypeDescriptor())
	declaresMax := false
	if specFile := files["sys/spec.proto"]; specFile.GetPackage() == "spec" {
		declaresMax = slices.ContainsFunc(specFile.Extension, func(x *pb.FieldDescriptorProto) bool { return proto.Equal(x, sizeOption) })
	}
	for _, f := range old {
		g := files[f.GetName()]
		if g == nil {
			return fmt.Errorf("removed file %s", f.GetName())
		}
		delete(files, f.GetName())
		if proto.Equal(f, g) {
			continue
		}
		if !minor {
			return fmt.Errorf("PATCH changed %s", f.GetName())
		}
		if err := messages(f.GetName(), f.MessageType, g.MessageType, declaresMax); err != nil {
			return err
		}
		g.MessageType = f.MessageType
		// Additional private imports may supply new field and RPC types.
		// Preserve existing import indices and public/weak export metadata.
		if len(g.Dependency) > len(f.Dependency) && slices.Equal(f.Dependency, g.Dependency[:len(f.Dependency)]) {
			g.Dependency = f.Dependency
		}
		services := byName(g.Service)
		for _, s := range f.Service {
			t := services[s.GetName()]
			if t == nil {
				return fmt.Errorf("removed service %s", s.GetName())
			}
			methods := byName(s.Method)
			t.Method = slices.DeleteFunc(t.Method, func(m *pb.MethodDescriptorProto) bool { return methods[m.GetName()] == nil })
			if !proto.Equal(s, t) {
				return fmt.Errorf("changed service %s", s.GetName())
			}
		}
		if !proto.Equal(f, g) {
			return fmt.Errorf("incompatible file contract %s", f.GetName())
		}
	}
	for _, g := range next {
		if files[g.GetName()] == nil {
			continue
		}
		if !minor || len(g.MessageType) == 0 || len(g.Service)+len(g.Extension)+len(g.EnumType) > 0 {
			return fmt.Errorf("unexpected new file %s", g.GetName())
		}
		if err := messages(g.GetName(), nil, g.MessageType, declaresMax); err != nil {
			return err
		}
	}
	return nil
}

func byName[T interface{ GetName() string }](items []T) map[string]T {
	out := make(map[string]T, len(items))
	for _, item := range items {
		out[item.GetName()] = item
	}
	return out
}

// Keep every existing declaration intact, including its custom options.
// Accept only new fields that cannot impose a new validation requirement.
func messages(path string, old, next []*pb.DescriptorProto, declaresMax bool) error {
	current := byName(next)
	for _, m := range old {
		name := path + "." + m.GetName()
		n := current[m.GetName()]
		if n == nil {
			return fmt.Errorf("removed message %s", name)
		}
		if err := messages(name, m.NestedType, n.NestedType, declaresMax); err != nil {
			return err
		}
		delete(current, m.GetName())
		n.NestedType = m.NestedType
		fields := byName(m.Field)
		aliases := make(map[string]bool)
		for _, field := range m.Field {
			aliases[field.GetName()] = true
			aliases[field.GetJsonName()] = true
		}
		addedOneofs := make(map[int32]bool)
		for _, field := range n.Field {
			if fields[field.GetName()] != nil {
				continue
			}
			if aliases[field.GetName()] || (field.GetJsonName() != "" && aliases[field.GetJsonName()]) {
				return fmt.Errorf("%s.%s: ambiguous JSON name", name, field.GetName())
			}
			aliases[field.GetName()] = true
			aliases[field.GetJsonName()] = true
			// A size ceiling permits omission. Fail closed on other annotations,
			// including conditional requirements and unknown extensions.
			if opts := field.GetOptions(); opts != nil && declaresMax {
				proto.ClearExtension(opts, spec.E_AssertMaxSize)
			}
			if field.GetLabel() == pb.FieldDescriptorProto_LABEL_REQUIRED ||
				proto.Size(field.GetOptions()) != 0 ||
				(field.OneofIndex != nil && !field.GetProto3Optional()) {
				return fmt.Errorf("%s.%s: additional constraint or oneof requires review", name, field.GetName())
			}
			if field.GetProto3Optional() {
				addedOneofs[field.GetOneofIndex()] = true
			}
		}
		n.Field = slices.DeleteFunc(n.Field, func(f *pb.FieldDescriptorProto) bool { return fields[f.GetName()] == nil })
		// protoc represents each explicit proto3 optional with a synthetic oneof.
		// Removing inserted optionals also shifts later synthetic indices.
		if len(addedOneofs) > 0 {
			kept := n.OneofDecl[:0]
			indices := map[int32]int32{}
			for i, decl := range n.OneofDecl {
				if !addedOneofs[int32(i)] {
					indices[int32(i)] = int32(len(kept))
					kept = append(kept, decl)
				}
			}
			n.OneofDecl = kept
			for _, f := range n.Field {
				if f.OneofIndex != nil {
					f.OneofIndex = proto.Int32(indices[f.GetOneofIndex()])
				}
			}
		}
		if !proto.Equal(m, n) {
			return fmt.Errorf("changed message %s", name)
		}
	}
	// A new message can still extend an existing type outside its scope.
	for _, m := range next {
		if current[m.GetName()] == nil {
			continue
		}
		if len(m.Extension) > 0 {
			return fmt.Errorf("unreviewed extension in %s.%s", path, m.GetName())
		}
		if err := messages(path+"."+m.GetName(), nil, m.NestedType, declaresMax); err != nil {
			return err
		}
	}
	return nil
}
