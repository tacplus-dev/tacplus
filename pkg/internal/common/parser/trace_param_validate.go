// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	"fmt"
	"sort"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// reservedTraceKeys are the HTTP parameter and JSON body keys the gateway reads
// as the trace (#265): ?trace_id= on a REST or W2S request is set into field
// 200, and the body's trace_id / traceId is field 200 itself.
var reservedTraceKeys = map[string]bool{TraceIDFieldName: true, "traceId": true}

// ValidateReservedTraceParam fails generation when an rpc with an HTTP route
// (REST or W2S) takes a request with a field of its own that would be read as
// trace_id: a field named trace_id or traceId at a number other than 200, or one
// whose JSON name, json_key or json_aliases is one of them. The name belongs to
// the platform: the gateway reads ?trace_id= into field 200, so such a field
// could never be set from a query parameter, and its JSON key would collide
// with field 200's.
func ValidateReservedTraceParam(dp *DescriptorParser) error {
	if dp == nil || dp.files == nil {
		return nil
	}
	seen := map[string]bool{}
	var errs []string
	for _, fd := range dp.GetAllFiles() {
		for si := range fd.Services {
			svc := &fd.Services[si]
			for mi := range svc.Methods {
				m := &svc.Methods[mi]
				// Only a c2s service's routes, and a gateway event service's
				// Publish routes, are served over HTTP; the gateway skips s2s ones.
				if m.HttpPath == "" || !(svc.IsC2S || svc.Gateway) {
					continue
				}
				desc, err := dp.files.FindDescriptorByName(protoreflect.FullName(m.InputType))
				if err != nil {
					continue
				}
				msg, ok := desc.(protoreflect.MessageDescriptor)
				if !ok {
					continue
				}
				fields := msg.Fields()
				for i := 0; i < fields.Len(); i++ {
					f := fields.Get(i)
					if isInjectedTraceID(string(f.Name()), int(f.Number())) || !dp.claimsTraceKey(f) {
						continue
					}
					e := fmt.Sprintf("%s.%s.%s: request %s field %s (%d)", fd.Package, svc.Name, m.Name, msg.FullName(), f.Name(), f.Number())
					if !seen[e] {
						seen[e] = true
						errs = append(errs, e)
					}
				}
			}
		}
	}
	if len(errs) == 0 {
		return nil
	}
	sort.Strings(errs)
	return fmt.Errorf("trace_id is reserved on HTTP routes: the gateway reads the trace_id query parameter and body key into field 200 (string trace_id = 200), so a request field of an rpc with a REST or W2S route may not be named or keyed trace_id or traceId; rename it:\n  %s",
		strings.Join(errs, "\n  "))
}

// claimsTraceKey reports whether a field is named, or read from JSON as, one of
// the reserved trace keys.
func (p *DescriptorParser) claimsTraceKey(f protoreflect.FieldDescriptor) bool {
	if reservedTraceKeys[string(f.Name())] || reservedTraceKeys[f.JSONName()] {
		return true
	}
	parsed := p.parseFieldDescriptorWithComment(f, "")
	if reservedTraceKeys[parsed.JsonKey] {
		return true
	}
	for _, alias := range parsed.JsonAliases {
		if reservedTraceKeys[alias] {
			return true
		}
	}
	return false
}
