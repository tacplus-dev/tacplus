// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/header"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	"github.com/tacplus-dev/tacplus/pkg/internal/consts"
)

// THE UPDATE MASK OF Update<T> (tacplus#1275), Rust. Twins: the Go chassis
// recordmask package and the Java RecordMask class, which walk the record's
// descriptor at run time. prost carries no descriptors, so here every record
// type served an Update<T>, and every message a mask path may descend into
// from it, gets the walk rendered as code: types/record_mask.rs holds the
// shared rules, and an inherent impl per message holds its fields. The rules,
// messages and order of checks are the twins'; the shared conformance vectors
// (cross-test/current-generation/testdata/record_update_vectors.json) hold all
// three to them.

// rustMaskRecord is one record type served an Update<T>: its full name and the
// top-level fields Update may not change (the key and the tenant field).
type rustMaskRecord struct {
	fqn     string
	refused []string
}

// collectRustMaskRecords reads every Update<T> the proto set declares off its
// (spec.record_entry) stamp.
func collectRustMaskRecords(dp *parser.DescriptorParser) []rustMaskRecord {
	seen := map[string]bool{}
	var out []rustMaskRecord
	for _, fd := range dp.GetAllFiles() {
		for _, svc := range fd.Services {
			for _, m := range svc.Methods {
				e := m.RecordEntry
				if e == nil || !e.MaskedUpdate || seen[e.Record] {
					continue
				}
				seen[e.Record] = true
				r := rustMaskRecord{fqn: e.Record, refused: []string{e.KeyPath[len(e.KeyPath)-1]}}
				if len(e.NamespacePath) > 0 {
					r.refused = append(r.refused, e.NamespacePath[len(e.NamespacePath)-1])
				}
				out = append(out, r)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].fqn < out[j].fqn })
	return out
}

// rustMaskDescends reports whether a mask path may descend into field f: a
// singular message field outside any oneof, of a type that is not a
// google.protobuf one.
func rustMaskDescends(f protoreflect.FieldDescriptor) bool {
	return f.Kind() == protoreflect.MessageKind && !f.IsList() && !f.IsMap() && !rustMaskOneofMember(f) &&
		!strings.HasPrefix(string(f.Message().FullName()), "google.protobuf.")
}

// rustMaskOneofMember reports whether f is a member of a real oneof (not a
// proto3 optional field's synthetic one).
func rustMaskOneofMember(f protoreflect.FieldDescriptor) bool {
	o := f.ContainingOneof()
	return o != nil && !o.IsSynthetic()
}

// rustMaskTypePath is the types crate path of a message: its file's module,
// then the module of each message it is declared in, then its prost name.
func rustMaskTypePath(md protoreflect.MessageDescriptor) string {
	var nest []string
	parent := md.Parent()
	for {
		pm, ok := parent.(protoreflect.MessageDescriptor)
		if !ok {
			break
		}
		nest = append([]string{prostSnakeName(string(pm.Name()))}, nest...)
		parent = pm.Parent()
	}
	file := md.ParentFile()
	mod := strings.Replace(rustModulePath(file.Path(), string(file.Package())), "crate::types", "crate", 1)
	parts := append([]string{mod}, nest...)
	return strings.Join(append(parts, toProstTypeName(string(md.Name()))), "::")
}

// generateRustRecordMask writes types/record_mask.rs when the proto set in
// protoDir declares any Update<T>.
func generateRustRecordMask(outputDir, protoDir string) error {
	dp, err := parser.NewDescriptorParser(protoDir)
	if err != nil {
		return fmt.Errorf("record mask: %w", err)
	}
	records := collectRustMaskRecords(dp)
	if len(records) == 0 {
		return nil
	}
	set := &descriptorpb.FileDescriptorSet{}
	for _, f := range dp.RawFileDescriptors() {
		set.File = append(set.File, f)
	}
	files, err := protodesc.NewFiles(set)
	if err != nil {
		return fmt.Errorf("record mask: %w", err)
	}

	// Every message a path may reach from a record, each rendered once.
	msgs := map[protoreflect.FullName]protoreflect.MessageDescriptor{}
	var visit func(md protoreflect.MessageDescriptor)
	visit = func(md protoreflect.MessageDescriptor) {
		if _, ok := msgs[md.FullName()]; ok {
			return
		}
		msgs[md.FullName()] = md
		for i := 0; i < md.Fields().Len(); i++ {
			if f := md.Fields().Get(i); rustMaskDescends(f) {
				visit(f.Message())
			}
		}
	}
	var b strings.Builder
	b.WriteString(header.SimpleHeader(consts.LangRust))
	b.WriteString(rustRecordMaskShared)
	for _, r := range records {
		d, err := files.FindDescriptorByName(protoreflect.FullName(r.fqn))
		md, ok := d.(protoreflect.MessageDescriptor)
		if err != nil || !ok {
			return fmt.Errorf("record mask: record type %s not found", r.fqn)
		}
		visit(md)
		quoted := make([]string, len(r.refused))
		for i, f := range r.refused {
			quoted[i] = fmt.Sprintf("%q", f)
		}
		fmt.Fprintf(&b, `
impl %[1]s {
    /// Checks an Update<%[2]s> update_mask (tacplus#1275); see the module
    /// documentation for the rules.
    pub fn update_mask_check(paths: &[String]) -> Result<(), String> {
        crate::record_mask::check(paths, &[%[3]s], %[4]q, Self::__update_mask_walk)
    }

    /// A copy of this row with every path of a checked update_mask taken from
    /// item: set when item has it, cleared when it does not.
    pub fn update_mask_merge(&self, item: &Self, paths: &[String]) -> Self {
        let mut out = self.clone();
        for p in paths {
            let segs: Vec<&str> = p.split('.').collect();
            out.__update_mask_set(item, &segs);
        }
        out
    }
}
`, rustMaskTypePath(md), md.Name(), strings.Join(quoted, ", "), r.fqn)
	}
	names := make([]string, 0, len(msgs))
	for n := range msgs {
		names = append(names, string(n))
	}
	sort.Strings(names)
	for _, n := range names {
		b.WriteString(rustMaskImpl(msgs[protoreflect.FullName(n)]))
	}
	dir := filepath.Join(outputDir, "types")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "record_mask.rs"), []byte(b.String()), 0644)
}

// rustMaskImpl renders one message's walk (the check of a path's segments
// from it) and set (the merge of one path from it).
func rustMaskImpl(md protoreflect.MessageDescriptor) string {
	var leaves, oneofs []string
	var walkArms, setArms strings.Builder
	for i := 0; i < md.Fields().Len(); i++ {
		f := md.Fields().Get(i)
		name := string(f.Name())
		field := rustRecordField(name)
		switch {
		case rustMaskOneofMember(f):
			oneofs = append(oneofs, fmt.Sprintf("%q", name))
		case rustMaskDescends(f):
			sub := rustMaskTypePath(f.Message())
			fmt.Fprintf(&walkArms, "            %q => if segs.len() == 1 { Ok(()) } else { %s::__update_mask_walk(&segs[1..], path, root) },\n", name, sub)
			fmt.Fprintf(&setArms, `            %[1]q => {
                if segs.len() == 1 {
                    self.%[2]s = src.%[2]s.clone();
                    return;
                }
                if self.%[2]s.is_none() && src.%[2]s.is_none() {
                    return;
                }
                let __src = src.%[2]s.clone().unwrap_or_default();
                self.%[2]s.get_or_insert_with(Default::default).__update_mask_set(&__src, &segs[1..]);
            }
`, name, field)
		default:
			leaves = append(leaves, fmt.Sprintf("%q", name))
			fmt.Fprintf(&setArms, "            %q => self.%s = src.%s.clone(),\n", name, field, field)
		}
	}
	if len(leaves) > 0 {
		fmt.Fprintf(&walkArms, "            %s => crate::record_mask::leaf(segs, path),\n", strings.Join(leaves, " | "))
	}
	if len(oneofs) > 0 {
		fmt.Fprintf(&walkArms, "            %s => Err(crate::record_mask::oneof_member(path)),\n", strings.Join(oneofs, " | "))
	}
	walk := "        Err(crate::record_mask::no_field(path, root))\n"
	if walkArms.Len() > 0 {
		walk = "        match segs[0] {\n" + walkArms.String() + "            _ => Err(crate::record_mask::no_field(path, root)),\n        }\n"
	}
	set := "        let _ = (src, segs);\n"
	if setArms.Len() > 0 {
		set = "        match segs[0] {\n" + setArms.String() + "            _ => {}\n        }\n"
	}
	return fmt.Sprintf(`
impl %s {
    #[doc(hidden)]
    pub fn __update_mask_walk(segs: &[&str], path: &str, root: &str) -> Result<(), String> {
%s    }

    #[doc(hidden)]
    pub fn __update_mask_set(&mut self, src: &Self, segs: &[&str]) {
%s    }
}
`, rustMaskTypePath(md), walk, set)
}

// rustRecordMaskShared is the head of types/record_mask.rs: the rules every
// record type's walk shares.
const rustRecordMaskShared = `//! The update mask of the record write surface's Update<T> (tacplus#1275).
//! Twins: the Go chassis recordmask package and the Java RecordMask class,
//! held to the same rules by one shared set of conformance vectors:
//!
//!   - an empty mask, "*", a path naming no field, and a path naming the
//!     record's key or tenant field are refused;
//!   - a path may descend only into a singular message field that is not a
//!     google.protobuf type; a repeated or map field is replaced whole;
//!   - a path may not name a oneof member;
//!   - no path may repeat or lie inside another;
//!   - a masked field unset in the item is cleared; a field outside the mask
//!     keeps its stored value.

/// Checks paths against one record type, whose walk resolves a path's
/// segments; refused names the fields Update may not change.
pub fn check(
    paths: &[String],
    refused: &[&str],
    root: &str,
    walk: fn(&[&str], &str, &str) -> Result<(), String>,
) -> Result<(), String> {
    if paths.is_empty() {
        return Err("update_mask is empty; name the fields to change".to_string());
    }
    for p in paths {
        if p == "*" {
            return Err("update_mask \"*\" is not supported; name the fields to change".to_string());
        }
        let segs: Vec<&str> = p.split('.').collect();
        if refused.contains(&segs[0]) {
            return Err(format!(
                "update_mask path {:?} names the record's key or tenant field, which Update cannot change",
                p
            ));
        }
        walk(&segs, p, root)?;
    }
    // Every path resolved to field names, which sort after '.', so a path and
    // the paths inside it are adjacent once sorted.
    let mut sorted: Vec<&String> = paths.iter().collect();
    sorted.sort();
    for w in sorted.windows(2) {
        if w[1] == w[0] || w[1].starts_with(&format!("{}.", w[0])) {
            return Err(format!("update_mask paths {:?} and {:?} overlap", w[0], w[1]));
        }
    }
    Ok(())
}

/// The walk of a field a path may not descend into.
pub fn leaf(segs: &[&str], path: &str) -> Result<(), String> {
    if segs.len() > 1 {
        return Err(format!(
            "update_mask path {:?} descends into {:?}, which is not a singular message field; name the whole field",
            path, segs[0]
        ));
    }
    Ok(())
}

/// The refusal of a path naming no field.
pub fn no_field(path: &str, root: &str) -> String {
    format!("update_mask path {:?} names no field of {}", path, root)
}

/// The refusal of a path naming a oneof member.
pub fn oneof_member(path: &str) -> String {
    format!("update_mask path {:?} names a oneof member, which Update does not change", path)
}
`
