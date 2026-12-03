// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"fmt"
	"strings"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
)

// isGoInjectedTraceID reports whether f is the trace_id tacplus injects
// (name trace_id AND number 200): an author's own trace_id at another number,
// and TraceEvent's trace_id = 1, are not it.
func isGoInjectedTraceID(f model.Field) bool {
	return parser.IsTraceIDField(f.Name, int32(f.Number)) &&
		f.Type == "string" && !f.IsRepeated && !f.IsMap && !f.IsOneOf
}

// writeGoTraceIDCheck emits the Validate body lines checking the injected
// trace_id's format (#265), and reports whether msg carries that field. The
// refusal names the field and the reason, never the value.
func writeGoTraceIDCheck(b *strings.Builder, msg model.Message) bool {
	for _, f := range msg.Fields {
		if !isGoInjectedTraceID(f) {
			continue
		}
		gf := toGoFieldName(f.Name)
		fmt.Fprintf(b, `	// Validate %[1]s (trace id format, #265)
	if reason := tacplusTraceIDProblem(m.Get%[1]s()); reason != "" {
		return protoerrors.NewErrMissingInvalidData(nil, "field %[2]s: %%s", reason)
	}

`, gf, f.Name)
		return true
	}
	return false
}

// fileNeedsTraceIDCheck reports whether any message of pf carries the injected
// trace_id, so the format helper is emitted once for the file.
func fileNeedsTraceIDCheck(pf model.ProtoFile) bool {
	for _, msg := range pf.Messages {
		for _, f := range msg.Fields {
			if isGoInjectedTraceID(f) {
				return true
			}
		}
	}
	return false
}

// generateTraceIDValidationHelper emits tacplusTraceIDProblem, the trace id
// format check every message's Validate runs on its field 200 (#265).
func generateTraceIDValidationHelper(b *strings.Builder) {
	b.WriteString(`// tacplusTraceIDProblem checks a trace_id (#265). Empty is valid (untraced).
// Otherwise the first failing check names the reason, never the value: every
// character in the base64url alphabet A-Z a-z 0-9 - _ ("invalid character"),
// exactly 22 characters ("wrong length"), and not of "low entropy": fewer than
// 10 distinct characters, a period p in 1..11 (s[i] == s[i+p] throughout), or
// 11 or more of the 21 adjacent pairs whose alphabet indices differ by -1, 0
// or +1. It returns "" for a valid value.
func tacplusTraceIDProblem(v string) string {
	if v == "" {
		return ""
	}
	idx := make([]int, len(v))
	for i := 0; i < len(v); i++ {
		switch c := v[i]; {
		case c >= 'A' && c <= 'Z':
			idx[i] = int(c - 'A')
		case c >= 'a' && c <= 'z':
			idx[i] = 26 + int(c-'a')
		case c >= '0' && c <= '9':
			idx[i] = 52 + int(c-'0')
		case c == '-':
			idx[i] = 62
		case c == '_':
			idx[i] = 63
		default:
			return "invalid character"
		}
	}
	if len(v) != 22 {
		return "wrong length"
	}
	var seen [64]bool
	distinct := 0
	for _, k := range idx {
		if !seen[k] {
			seen[k] = true
			distinct++
		}
	}
	if distinct < 10 {
		return "low entropy"
	}
	for p := 1; p <= 11; p++ {
		periodic := true
		for i := 0; i+p < len(v); i++ {
			if v[i] != v[i+p] {
				periodic = false
				break
			}
		}
		if periodic {
			return "low entropy"
		}
	}
	steps := 0
	for i := 0; i+1 < len(idx); i++ {
		if d := idx[i+1] - idx[i]; d >= -1 && d <= 1 {
			steps++
		}
	}
	if steps >= 11 {
		return "low entropy"
	}
	return ""
}

`)
}
