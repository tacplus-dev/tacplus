// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"fmt"
	"strings"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
)

// writeRustTraceIDCheck emits the validate body lines that check the injected
// trace_id's format (#265), when msg carries it. The refusal names the field
// and the reason, never the value.
func writeRustTraceIDCheck(b *strings.Builder, msg model.Message) {
	for _, f := range msg.Fields {
		if !parser.IsTraceIDField(f.Name, int32(f.Number)) {
			continue
		}
		rfn := escapeRustKeyword(f.Name)
		fmt.Fprintf(b, "// Validate %s (trace id format)\n", rfn)
		fmt.Fprintf(b, "tacplus_check_trace_id(&self.%s).map_err(|e| format!(\"field %s: {}\", e))?;\n", rfn, rfn)
	}
}

// rustMessageHasTraceID reports whether msg carries the injected trace_id, so
// its module needs tacplus_check_trace_id.
func rustMessageHasTraceID(msg model.Message) bool {
	for _, f := range msg.Fields {
		if parser.IsTraceIDField(f.Name, int32(f.Number)) {
			return true
		}
	}
	return false
}

// writeRustTraceIDHelper emits tacplus_check_trace_id, once per module that
// validates an injected trace_id (#265).
func writeRustTraceIDHelper(b *strings.Builder) {
	b.WriteString(`/// tacplus_check_trace_id checks the injected trace_id (#265): empty is untraced;
/// otherwise every character is base64url (A-Z a-z 0-9 - _, else "invalid
/// character"), there are exactly 22 (else "wrong length"), and the value is not
/// of low entropy: fewer than 10 distinct characters, a period of 1 to 11, or 11
/// or more of the 21 adjacent pairs at most one alphabet index apart (else "low
/// entropy"). The reason never contains the value.
fn tacplus_check_trace_id(s: &str) -> Result<(), &'static str> {
    if s.is_empty() {
        return Ok(());
    }
    let mut idx: Vec<i32> = Vec::with_capacity(s.len());
    for c in s.bytes() {
        idx.push(match c {
            b'A'..=b'Z' => (c - b'A') as i32,
            b'a'..=b'z' => (c - b'a') as i32 + 26,
            b'0'..=b'9' => (c - b'0') as i32 + 52,
            b'-' => 62,
            b'_' => 63,
            _ => return Err("invalid character"),
        });
    }
    if idx.len() != 22 {
        return Err("wrong length");
    }
    let mut seen = [false; 64];
    for &i in &idx {
        seen[i as usize] = true;
    }
    if seen.iter().filter(|&&s| s).count() < 10 {
        return Err("low entropy");
    }
    if (1..=11).any(|p| (0..22 - p).all(|i| idx[i] == idx[i + p])) {
        return Err("low entropy");
    }
    if idx.windows(2).filter(|w| (w[1] - w[0]).abs() <= 1).count() >= 11 {
        return Err("low entropy");
    }
    Ok(())
}
`)
}
