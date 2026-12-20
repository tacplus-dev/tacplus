// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"fmt"
	"strings"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	spec "github.com/tacplus-dev/tacplus/target/proto/spec/sys"
)

// THE RECORD WRITE SURFACE GUARDS (#163), Java. Twins: Go recordwrite_gen.go,
// Rust recordwrite_gen.go. All three render the same checks, in the same
// order, with the same codes and messages; the Go file's header states the
// contract, the route pin of a plane routed by tenant (#207) included.
//
// Java's protobuf messages are immutable, so where Go stamps a field in place
// the wrapper here rebuilds the message and reassigns it: `request` for the
// single-type RPCs, the op's case message (then the op, then the ops list) on
// Apply. The handler receives the rebuilt request.

// javaRecordDurabilityName is the injected RecordDurability enum value name of
// a floor, as the refusal messages spell it in every language.
func javaRecordDurabilityName(d spec.Durability) string {
	return "RECORD_" + d.String()
}

// javaRecordGetter renders a field path off base as Java getters.
func javaRecordGetter(base string, path []string) string {
	for _, seg := range path {
		base += ".get" + javaPascalField(seg) + "()"
	}
	return base
}

// javaRecordSetter renders base rebuilt with the field at path set to value.
// Inner levels pass a Builder, which every generated setX accepts.
func javaRecordSetter(base string, path []string, value string) string {
	var set func(get string, path []string) string
	set = func(get string, path []string) string {
		p := javaPascalField(path[0])
		inner := value
		if len(path) > 1 {
			inner = set(get+".get"+p+"()", path[1:])
		}
		return get + ".toBuilder().set" + p + "(" + inner + ")"
	}
	return set(base, path) + ".build()"
}

// javaRecordCallerNs renders the caller's verified tenant, read once for every
// tenant pin of the method.
func javaRecordCallerNs(indent string) string {
	return fmt.Sprintf(`
%[1]s// The record write surface's tenant pins: the caller's VERIFIED namespace,
%[1]s// never a request field.
%[1]svar __recordTok = Auth.verifiedTokenFromContext();
%[1]sfinal String __recordCallerNs = __recordTok == null || __recordTok.getNamespace() == null ? "" : __recordTok.getNamespace();
`, indent)
}

// javaRecordTenantPin renders the tenant half of the guard over one entry's
// tenant field: a caller held to a tenant is pinned to its own tenant — unset
// is stamped, anything else refused — and a /system peer keeps
// the fleet-wide reach the plane's S2S half gives it. base is the (reassignable)
// message variable the path starts from; label names it in the refusal.
func javaRecordTenantPin(base string, path []string, label, indent string) string {
	if len(path) == 0 {
		return ""
	}
	get := javaRecordGetter(base, path)
	presence := ""
	if len(path) > 1 {
		parent := javaRecordGetter(base, path[:len(path)-2])
		presence = fmt.Sprintf(`%[1]s    if (!%[2]s.has%[3]s()) {
%[1]s        throw new ProtoException(ProtoException.INVALID_ARGUMENT, "%[4]s carries no %[5]s to hold to a tenant");
%[1]s    }
`, indent, parent, javaPascalField(path[len(path)-2]), label, strings.Join(path[:len(path)-1], "."))
	}
	return fmt.Sprintf(`%[1]sif (!__recordCallerNs.startsWith("/system")) {
%[1]s    if (__recordCallerNs.isEmpty()) {
%[1]s        throw new ProtoException(ProtoException.PERMISSION_DENIED, "%[2]s addresses entries held to a tenant and the caller presented no verified namespace claim");
%[1]s    }
%[3]s%[1]s    if (%[4]s.isEmpty()) {
%[1]s        %[5]s = %[6]s;
%[1]s    } else if (!__recordCallerNs.equals(%[4]s)) {
%[1]s        throw new ProtoException(ProtoException.INVALID_ARGUMENT, "%[2]s: %[7]s names a tenant other than the caller's; the tenant boundary is not the caller's to choose");
%[1]s    }
%[1]s}
`, indent, label, presence, get, base, javaRecordSetter(base, path, "__recordCallerNs"), strings.Join(path, "."))
}

// javaRecordRoutePin renders the routed half of the tenant guard (#207): on a
// plane routed by tenant, the entry's tenant field must be in the tenant the
// call is routed to (its namespace or below it), whoever the caller is, a
// /system peer included. route is the routed request's route field getter
// expression; the route check has already refused one that is not a tid, or
// not this instance's. The route field names the tenant by tid and the entry by
// namespace, which names it by name (/tenants/<name>, kernel#23), so the
// instance's authorizer says which namespace that tid's entries live in
// (routeNamespace). An unset tenant field is refused too: an entry on a
// tenant's instance belongs to that tenant, and the caller says so.
func javaRecordRoutePin(base string, path []string, route, label, indent string) string {
	if len(path) == 0 || route == "" {
		return ""
	}
	return fmt.Sprintf(`%[1]s{
%[1]s    final String __rt = %[2]s;
%[1]s    final String __v = %[3]s;
%[1]s    final String __rn = routeNamespace(__rt);
%[1]s    if (!__v.equals(__rn) && !__v.startsWith(__rn + "/")) {
%[1]s        throw new ProtoException(ProtoException.PERMISSION_DENIED, "%[4]s: %[5]s is not in tenant " + __rt + " (" + __rn + "), the tenant this call is routed to; a tenant's instance holds that tenant's entries only");
%[1]s    }
%[1]s}
`, indent, route, javaRecordGetter(base, path), label, strings.Join(path, "."))
}

// javaRecordRoute returns the getter expression of a routed method's route
// field on request, "" for a method not routed by tenant.
func javaRecordRoute(method *parser.MethodInfo) string {
	if method.RouteField == nil {
		return ""
	}
	return "request.get" + javaPascalField(method.RouteField.Field) + "()"
}

// javaRecordRowTraceClear renders the clear of the injected trace_id off every
// row a write surface request carries (#313): item, and ReplaceIfUnchanged's
// expected_item, so a row is stored without the trace of the call that wrote
// it, and a compare value carrying one still matches the stored row. base is
// the (reassignable) message variable, rebuilt with each row's trace cleared.
// Empty for a record type without the injected trace_id (rowTrace false) and
// for a key-addressed request. The request's own trace_id is the call's and
// stays.
func javaRecordRowTraceClear(base string, e *parser.RecordEntry, rowTrace func(string) bool, indent string) string {
	if len(e.RowFields) == 0 || rowTrace == nil || !rowTrace(e.Record) {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s// A stored row never keeps a trace (#313).\n", indent)
	for _, f := range e.RowFields {
		p := javaPascalField(f)
		fmt.Fprintf(&b, `%[1]sif (%[2]s.has%[3]s()) {
%[1]s    %[2]s = %[2]s.toBuilder().set%[3]s(%[2]s.get%[3]s().toBuilder().clearTraceId()).build();
%[1]s}
`, indent, base, p)
	}
	return b.String()
}

// javaRecordEntryPre renders the pre-handler half of the guard for a write
// surface RPC addressing one record type: its tenant pin, then — on a write —
// refuse below the floor and stamp the floor when unset, then clear the trace
// off the rows it carries. rowTrace reports whether a record type carries the
// injected trace_id.
func javaRecordEntryPre(method *parser.MethodInfo, indent string, rowTrace func(string) bool) string {
	e := method.RecordEntry
	if e == nil {
		return ""
	}
	var b strings.Builder
	if len(e.NamespacePath) > 0 {
		b.WriteString(javaRecordCallerNs(indent))
		b.WriteString(javaRecordTenantPin("request", e.NamespacePath, method.Name, indent))
		b.WriteString(javaRecordRoutePin("request", e.NamespacePath, javaRecordRoute(method), method.Name, indent))
	}
	if e.Durability != spec.Durability_DURABILITY_UNSPECIFIED {
		fmt.Fprintf(&b, `
%[1]s// (spec.record_entry): the record type's durability floor. A write may
%[1]s// raise it, never lower it; a write naming none is acked at the floor.
%[1]sif (request.getDurabilityValue() != 0 && request.getDurabilityValue() < %[2]d) {
%[1]s    throw new ProtoException(ProtoException.INVALID_ARGUMENT, "%[3]s asks for a durability below the record type's declared floor %[4]s; a write may raise its type's durability, never lower it");
%[1]s} else if (request.getDurabilityValue() == 0) {
%[1]s    request = request.toBuilder().setDurabilityValue(%[2]d).build();
%[1]s}
`, indent, int32(e.Durability), method.Name, javaRecordDurabilityName(e.Durability))
	}
	if c := javaRecordRowTraceClear("request", e, rowTrace, indent); c != "" {
		b.WriteString("\n" + c)
	}
	return b.String()
}

// javaRecordWritePost renders the post-handler half: never answer a write
// acked below the level the request required.
func javaRecordWritePost(method *parser.MethodInfo, indent string) string {
	if method.RecordEntry == nil || method.RecordEntry.Durability == spec.Durability_DURABILITY_UNSPECIFIED {
		return ""
	}
	return fmt.Sprintf(`%[1]sif (response.getDurabilityValue() < request.getDurabilityValue()) {
%[1]s    throw new ProtoException(ProtoException.INTERNAL, "%[2]s: the record store acked the write below the durability the request required; a write reported durable must be");
%[1]s}
`, indent, method.Name)
}

// javaRecordApplyPre renders Apply's pre-handler guard: per op, the case, its
// authorization, its tenant pin, its floor, and its place in the canonical lock
// order; then the Apply's effective durability. Each op is authorized through
// the wrapper's own checkAuth under its single-type RPC's key, so the
// authorizer's refusal propagates unchanged. Each op's rows have their trace
// cleared, as on its single-type RPC.
func javaRecordApplyPre(method *parser.MethodInfo, serviceName, servicePackage, parentDir string, skipAuth bool, indent string, rowTrace func(string) bool) string {
	ops := method.RecordApplyOps
	if len(ops) == 0 {
		return ""
	}
	first := ops[0]
	in := indent + "            " // inside for { switch { case: {
	var cases strings.Builder
	hasTenant := false
	for _, op := range ops {
		p := javaPascalField(op.CaseField)
		keyExpr := javaRecordGetter("__c", op.KeyPath)
		var keySet string
		switch op.KeyKind {
		case "string":
			keySet = "__kS = " + keyExpr
		case "uint32", "fixed32":
			keySet = "__kU = Integer.toUnsignedLong(" + keyExpr + ")"
		case "uint64", "fixed64":
			keySet = "__kU = " + keyExpr
		default:
			keySet = "__kN = (long) " + keyExpr
		}
		auth := ""
		if !skipAuth {
			auth = fmt.Sprintf("%scheckAuth(%q, request);\n", in, javaMethodAuthKey(servicePackage, serviceName, op.RPC, parentDir))
		}
		pin := ""
		if len(op.NamespacePath) > 0 {
			hasTenant = true
			pin = javaRecordTenantPin("__c", op.NamespacePath, "Apply ("+op.CaseField+")", in) +
				javaRecordRoutePin("__c", op.NamespacePath, javaRecordRoute(method), "Apply ("+op.CaseField+")", in)
		}
		pin += javaRecordRowTraceClear("__c", &op, rowTrace, in)
		if pin != "" {
			pin += fmt.Sprintf("%s__op = __op.toBuilder().set%s(__c).build();\n", in, p)
		}
		fmt.Fprintf(&cases, `%[1]s        case %[2]s: {
%[3]s%[4]svar __c = __op.get%[5]s();
%[6]s%[4]s__kRec = %[7]q;
%[4]s__floor = %[8]d;
%[4]s__d = __c.getDurabilityValue();
%[4]s%[9]s;
%[4]sbreak;
%[1]s        }
`, indent, strings.ToUpper(op.CaseField), auth, in, p, pin, op.Record, int32(op.Durability), keySet)
	}
	callerNs := ""
	if hasTenant {
		callerNs = javaRecordCallerNs(indent)
	}
	opsP := javaPascalField(first.OpsField)
	return callerNs + fmt.Sprintf(`
%[1]s// Apply (#163): authorize, tenant-pin, floor and lock-order every op before the store is
%[1]s// asked. The canonical lock order is (record type full name, then key),
%[1]s// strictly ascending: every store takes the same entry locks in the same
%[1]s// order, and no entry is named twice. Strings compare by their UTF-8 bytes,
%[1]s// as every language orders them.
%[1]sfinal java.util.Comparator<com.google.protobuf.ByteString> __recordBytes = com.google.protobuf.ByteString.unsignedLexicographicalComparator();
%[1]sfinal int __top = request.getDurabilityValue();
%[1]sint __eff = __top;
%[1]sString __prevRec = null;
%[1]sString __prevS = "";
%[1]slong __prevN = 0L;
%[1]slong __prevU = 0L;
%[1]svar __applyB = request.toBuilder();
%[1]sfor (int __i = 0; __i < __applyB.get%[2]sCount(); __i++) {
%[1]s    var __op = __applyB.get%[2]s(__i);
%[1]s    String __kRec;
%[1]s    String __kS = "";
%[1]s    long __kN = 0L;
%[1]s    long __kU = 0L;
%[1]s    int __floor;
%[1]s    int __d;
%[1]s    switch (__op.get%[3]sCase()) {
%[4]s%[1]s        default:
%[1]s            throw new ProtoException(ProtoException.INVALID_ARGUMENT, "Apply: ops[" + __i + "] names no operation");
%[1]s    }
%[1]s    if (__d != 0 && __d < __floor) {
%[1]s        throw new ProtoException(ProtoException.INVALID_ARGUMENT, "Apply: ops[" + __i + "] asks for a durability below " + __kRec + "'s declared floor; a write may raise its type's durability, never lower it");
%[1]s    }
%[1]s    if (__top != 0 && __top < __floor) {
%[1]s        throw new ProtoException(ProtoException.INVALID_ARGUMENT, "Apply: the request asks for a durability below " + __kRec + "'s declared floor; an Apply is acked at the highest level its ops involve, never lower");
%[1]s    }
%[1]s    if (__prevRec != null) {
%[1]s        int __cmp = __recordBytes.compare(com.google.protobuf.ByteString.copyFromUtf8(__prevRec), com.google.protobuf.ByteString.copyFromUtf8(__kRec));
%[1]s        if (__cmp == 0) {
%[1]s            __cmp = __recordBytes.compare(com.google.protobuf.ByteString.copyFromUtf8(__prevS), com.google.protobuf.ByteString.copyFromUtf8(__kS));
%[1]s        }
%[1]s        if (__cmp == 0) {
%[1]s            __cmp = Long.compare(__prevN, __kN);
%[1]s        }
%[1]s        if (__cmp == 0) {
%[1]s            __cmp = Long.compareUnsigned(__prevU, __kU);
%[1]s        }
%[1]s        if (__cmp >= 0) {
%[1]s            throw new ProtoException(ProtoException.INVALID_ARGUMENT, "Apply: ops[" + __i + "] is out of canonical lock order (record type full name, then key, each entry once)");
%[1]s        }
%[1]s    }
%[1]s    __prevRec = __kRec;
%[1]s    __prevS = __kS;
%[1]s    __prevN = __kN;
%[1]s    __prevU = __kU;
%[1]s    __applyB.set%[2]s(__i, __op);
%[1]s    if (__floor > __eff) {
%[1]s        __eff = __floor;
%[1]s    }
%[1]s    if (__d > __eff) {
%[1]s        __eff = __d;
%[1]s    }
%[1]s}
%[1]srequest = __applyB.setDurabilityValue(__eff).build();
`, indent, opsP, javaPascalField(first.OneofName), cases.String())
}

// javaRecordApplyPost renders Apply's post-handler guard: one result per op,
// none acked below the Apply's effective durability.
func javaRecordApplyPost(method *parser.MethodInfo, indent string) string {
	if len(method.RecordApplyOps) == 0 {
		return ""
	}
	return fmt.Sprintf(`%[1]sif (response.getResultsCount() != request.get%[2]sCount()) {
%[1]s    throw new ProtoException(ProtoException.INTERNAL, "Apply: the record store answered " + response.getResultsCount() + " results for " + request.get%[2]sCount() + " ops");
%[1]s}
%[1]sfor (int __i = 0; __i < response.getResultsCount(); __i++) {
%[1]s    if (response.getResults(__i).getDurabilityValue() < request.getDurabilityValue()) {
%[1]s        throw new ProtoException(ProtoException.INTERNAL, "Apply: the record store acked ops[" + __i + "] below the durability the request required; a write reported durable must be");
%[1]s    }
%[1]s}
`, indent, javaPascalField(method.RecordApplyOps[0].OpsField))
}

// javaRecordUpdateHelper renders Update<T> (tacplus#1275) in place of a
// handler call: the handler has no update method. call is what the gRPC
// override calls in its place; helper is the private method it calls, served
// after the override's guards (the tenant pins on item and the durability
// floor). The mask is checked before any read; the entry is read with Get<T>
// (NOT_FOUND stays NOT_FOUND: never an upsert); a caller's expected_revision
// is compared with the read before the merge; and the merged row is written
// with ReplaceIfUnchanged<T> at the read revision, so a write in between
// answers ABORTED. Nothing is retried. A read at a revision of 0 or less, or
// of another entry than the one named, is the store's fault: INTERNAL, and
// nothing is written. Twin of goRecordUpdateCall.
func javaRecordUpdateHelper(method *parser.MethodInfo, inputType, outputType, inputHelpers string, crossPkgOuterClasses map[string]string, inputHasTrace bool) (call, helper string) {
	e := method.RecordEntry
	t := simpleTypeName(e.Record)
	outer := strings.TrimSuffix(inputType, "."+simpleTypeName(inputType))
	recordType := outer + "." + t
	if o, ok := crossPkgOuterClasses[strings.TrimSuffix(e.Record, "."+t)]; ok {
		recordType = o + "." + t
	}
	key := e.KeyPath[len(e.KeyPath)-1]
	refused := []string{fmt.Sprintf("%q", key)}
	getSet := fmt.Sprintf(".set%[1]s(request.getItem().get%[1]s())", javaPascalField(key))
	// The merged row keeps the read row's key and namespace (the mask cannot
	// name them): they must be the ones the Update named.
	other := fmt.Sprintf("!java.util.Objects.equals(__replace.getItem().get%[1]s(), request.getItem().get%[1]s())", javaPascalField(key))
	if len(e.NamespacePath) > 0 {
		ns := e.NamespacePath[len(e.NamespacePath)-1]
		refused = append(refused, fmt.Sprintf("%q", ns))
		getSet += fmt.Sprintf(".set%[1]s(request.getItem().get%[1]s())", javaPascalField(ns))
		other += fmt.Sprintf("\n                || !java.util.Objects.equals(__replace.getItem().get%[1]s(), request.getItem().get%[1]s())", javaPascalField(ns))
	}
	var shared string
	if method.RouteField != nil {
		shared += fmt.Sprintf(".set%[1]s(request.get%[1]s())", javaPascalField(method.RouteField.Field))
	}
	if inputHasTrace {
		shared += ".setTraceId(request.getTraceId())"
	}
	name := "__" + methodNameLowerCamel(method.Name)
	helper = fmt.Sprintf(`
    // %[1]s (tacplus#1275): served here as Get, merge, ReplaceIfUnchanged.
    private %[2]s %[3]s(Caller caller, %[4]s request) throws Exception {
        java.util.List<String> __paths = request.getUpdateMask().getPathsList();
        String __maskErr = RecordMask.check(%[5]s.getDescriptor(), __paths, %[6]s);
        if (__maskErr != null) {
            throw new ProtoException(ProtoException.INVALID_ARGUMENT, "%[1]s: " + __maskErr);
        }
        %[7]s.Get%[8]sResponse __cur = handler.get%[8]s(caller, %[7]s.Get%[8]sRequest.newBuilder()%[9]s%[10]s.build());
        if (!__cur.hasItem()) {
            throw new ProtoException(ProtoException.INTERNAL, "%[1]s: Get%[8]s answered with no entry");
        }
        if (__cur.getRevision() <= 0) {
            throw new ProtoException(ProtoException.INTERNAL, "%[1]s: Get%[8]s answered revision " + __cur.getRevision() + "; a stored entry's revision is positive");
        }
        if (request.hasExpectedRevision() && request.getExpectedRevision() != __cur.getRevision()) {
            throw new ProtoException(ProtoException.ABORTED, "%[1]s: the entry is not at expected_revision; it changed since the caller read it");
        }
        %[7]s.ReplaceIfUnchanged%[8]sRequest __replace = %[7]s.ReplaceIfUnchanged%[8]sRequest.newBuilder()
                .setItem(RecordMask.merge(__cur.getItem(), request.getItem(), __paths))
                .setExpectedRevision(__cur.getRevision())
                .setDurabilityValue(request.getDurabilityValue())%[10]s
                .build();
        if (%[12]s) {
            throw new ProtoException(ProtoException.INTERNAL, "%[1]s: Get%[8]s answered another entry than the one named");
        }
        // The merged row is held to T's asserts, as a Put's item is: a masked
        // clear can break an assert the stored row met.
        try {
            %[11]s.validateReplaceIfUnchanged%[8]sRequest(__replace);
        } catch (ProtoException __e) {
            throw new ProtoException(ProtoException.INVALID_ARGUMENT, "%[1]s: the merged entry is invalid: " + __e.getMessage(), __e);
        }
        return handler.replaceIfUnchanged%[8]s(caller, __replace);
    }
`, method.Name, outputType, name, inputType, recordType, strings.Join(refused, ", "), outer, t, getSet, shared, inputHelpers, other)
	return name + "(caller, request)", helper
}
