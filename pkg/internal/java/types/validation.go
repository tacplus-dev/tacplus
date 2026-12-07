// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/collection"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
)

// writeValidation writes static validation methods into the Helpers class.
// Validation helper methods and patterns live in the shared Validation class.
// frames is the build's jmlFrameIndex; nil frames the file's validators by
// the file alone, a call to another package's counting as unframed.
func writeValidation(b *strings.Builder, pf model.ProtoFile, outerClassName string, config *tactype.Config, frames jmlFrameIndex) error {
	crossHelpers := buildCrossPackageHelpersMap(pf, config)
	assignsNothing := frames.forFile(pf.Package, crossHelpers)
	if frames == nil {
		var err error
		if assignsNothing, err = jmlAssignsNothing(pf.Messages, outerClassName, crossHelpers); err != nil {
			return err
		}
	}
	// Generate validation methods for each message
	for _, msg := range pf.Messages {
		if err := writeFramedMessageValidation(b, msg, msgOuterClass(msg, outerClassName), crossHelpers, assignsNothing); err != nil {
			return err
		}
	}
	return nil
}

// writeMessageValidation writes the validate methods for a single message: the
// strict validator, and the at-rest variant (validate<Type>AtRest) that runs over
// stored state on disk load.
func writeMessageValidation(b *strings.Builder, msg model.Message, outerClassName string, crossHelpers map[string]string) error {
	assignsNothing, err := jmlAssignsNothing([]model.Message{msg}, outerClassName, crossHelpers)
	if err != nil {
		return err
	}
	return writeFramedMessageValidation(b, msg, outerClassName, crossHelpers, assignsNothing)
}

// writeFramedMessageValidation is writeMessageValidation knowing which strict
// validators of the file are specified `assignable \nothing` (jmlAssignsNothing).
func writeFramedMessageValidation(b *strings.Builder, msg model.Message, outerClassName string, crossHelpers map[string]string, assignsNothing map[string]bool) error {
	// The strict validator carries the message's JML specs, which `tacplus
	// verify` proves with OpenJML ESC (#257).
	specs := jmlSpecs(msg)
	if assignsNothing["validate"+msg.Name+"Depth"] {
		// Framed with or without bounds to prove: a validator without
		// them gets the frame-only spec, so that ESC proves it assigns
		// nothing and its callers may rely on that (#1169).
		if specs == "" {
			specs = "//@ requires msg != null;\n"
		}
		specs += "//@ assignable \\nothing;\n"
	}
	var strict strings.Builder
	if err := writeValidateMethods(&strict, msg, outerClassName, crossHelpers, "", specs); err != nil {
		return err
	}
	switch {
	case specs == "":
		b.WriteString(strings.Replace(strict.String(), jmlChecksMark, "", 1))
	case assignsNothing["validate"+msg.Name+"Depth"]:
		b.WriteString(withJmlLoopFrames(withJmlCheckParts(strict.String(), "validate"+msg.Name+"Depth", outerClassName+"."+msg.Name), assignsNothing))
	default:
		b.WriteString(withJmlLoopFrames(strings.Replace(strict.String(), jmlChecksMark, "", 1), assignsNothing))
	}
	var atRest strings.Builder
	if err := writeValidateMethods(&atRest, msg, outerClassName, crossHelpers, "AtRest", ""); err != nil {
		return err
	}
	b.WriteString(strings.Replace(atRest.String(), jmlChecksMark, "", 1))
	return nil
}

// jmlChecksMark is the line writeValidateMethods writes where a validator's
// field annotations end; no generated source keeps it.
const jmlChecksMark = "//tacplus:default-checks\n"

// jmlCheckPartBlocks bounds the check blocks of one part (withJmlCheckParts).
const jmlCheckPartBlocks = 8

// withJmlCheckParts moves the checks of a framed strict validator that follow
// its field annotations (the default sizes, elements, enums, nested messages,
// trace id and sensitive fields), when there are more than
// jmlCheckPartBlocks of them, into methods of at most that many, called in
// their order where they were: `<depthName>Part<N>`, each specified
// `requires msg != null; assignable \nothing;`, a harness ESC proves on its
// own. ESC's effort grows faster than a validator's checks: sys/tacplus's
// PackageNode, framed and with no bound, timed out at 300 s with 38 checks in
// one body (#1169). The same checks run in the same order; the ensures
// clauses, which only the field annotations establish, stay on the validator,
// and hold across the parts, which assign nothing. code is the wrapper and the
// Depth validator, msgType the message's Java type.
func withJmlCheckParts(code, depthName, msgType string) string {
	mark := strings.Index(code, jmlChecksMark)
	end := strings.LastIndex(code, "}\n") // the Depth validator's
	if mark < 0 || end < mark {
		return strings.Replace(code, jmlChecksMark, "", 1)
	}
	rest := code[mark+len(jmlChecksMark) : end]
	// The rest's blocks, each from its "// Validate" comment at the
	// validator's top level.
	var blocks []string
	depth, start := 0, 0
	for i := 0; i < len(rest); {
		j := strings.IndexByte(rest[i:], '\n')
		if j < 0 {
			j = len(rest) - i - 1
		}
		line := rest[i : i+j+1]
		if depth == 0 && strings.HasPrefix(line, "// Validate") && i > start {
			blocks = append(blocks, rest[start:i])
			start = i
		}
		bare := jmlStringLiteralRe.ReplaceAllString(line, `""`)
		if !strings.HasPrefix(strings.TrimSpace(bare), "//") {
			depth += strings.Count(bare, "{") - strings.Count(bare, "}")
		}
		i += j + 1
	}
	if start < len(rest) {
		blocks = append(blocks, rest[start:])
	}
	if len(blocks) <= jmlCheckPartBlocks || depth != 0 {
		return strings.Replace(code, jmlChecksMark, "", 1)
	}
	var calls, parts strings.Builder
	for n := 1; len(blocks) > 0; n++ {
		k := min(jmlCheckPartBlocks, len(blocks))
		name := fmt.Sprintf("%sPart%d", depthName, n)
		fmt.Fprintf(&calls, "%s(msg, depth);\n", name)
		parts.WriteString("//@ requires msg != null;\n//@ assignable \\nothing;\n")
		fmt.Fprintf(&parts, "public static void %s(%s msg, int depth) throws ProtoException {\n", name, msgType)
		parts.WriteString(strings.Join(blocks[:k], ""))
		parts.WriteString("}\n")
		blocks = blocks[k:]
	}
	return code[:mark] + "// Validate the rest, in order\n" + calls.String() + code[end:] + parts.String()
}

// jmlAssignsNothing names the strict Depth validators of msgs (one file's
// messages) that are specified `assignable \nothing`: those whose code calls
// nothing of an unknown frame (jmlUnframedCalls), counting a call to another
// validator of the set as framed, and a call to another package's as unframed
// (jmlFrameIndex knows those). ESC proves each frame (it checks an assignable
// clause, it does not assume it).
func jmlAssignsNothing(msgs []model.Message, outerClassName string, crossHelpers map[string]string) (map[string]bool, error) {
	calls := make(map[string][]string)
	for _, msg := range msgs {
		code, err := jmlStrictValidator(msg, msgOuterClass(msg, outerClassName), crossHelpers)
		if err != nil {
			return nil, err
		}
		calls["validate"+msg.Name+"Depth"] = jmlUnframedCalls(code, nil)
	}
	return jmlFramed(calls), nil
}

// jmlStrictValidator is the code of msg's strict validator, specs aside.
func jmlStrictValidator(msg model.Message, outerClassName string, crossHelpers map[string]string) (string, error) {
	var strict strings.Builder
	if err := writeValidateMethods(&strict, msg, outerClassName, crossHelpers, "", ""); err != nil {
		return "", err
	}
	return strings.Replace(strict.String(), jmlChecksMark, "", 1), nil
}

// jmlFramed is the greatest set of the validators calls names whose calls
// are all in the set: a validator calls each name in calls[validator], which
// is unframed unless it is a key of calls in the set. Validators that call
// each other recursively stay in it. The set is unique, so the output is
// deterministic.
func jmlFramed(calls map[string][]string) map[string]bool {
	set := make(map[string]bool, len(calls))
	for name := range calls {
		set[name] = true
	}
	for changed := true; changed; {
		changed = false
		for name := range set {
			for _, call := range calls[name] {
				if !set[call] {
					delete(set, name)
					changed = true
					break
				}
			}
		}
	}
	return set
}

// jmlFrameIndex names the strict Depth validators of a whole build specified
// `assignable \nothing`, by proto package and method name
// ("common2.product.validateProductDepth"): jmlAssignsNothing over every
// file at once, so that a call to another package's validator is framed when
// that validator is (#1169). tacplus verify stubs each package's specs for
// the others' proofs; ESC proves every frame on the validator's own source.
type jmlFrameIndex map[string]bool

// newJmlFrameIndex computes the jmlFrameIndex of allFiles, the build's
// parsed proto files (those of one package merge into one Helpers class).
func newJmlFrameIndex(allFiles []model.ProtoFile, config *tactype.Config) (jmlFrameIndex, error) {
	merged := make(map[string]*model.ProtoFile)
	var pkgs []string
	for _, pf := range allFiles {
		m, ok := merged[pf.Package]
		if !ok {
			m = &model.ProtoFile{Package: pf.Package}
			merged[pf.Package] = m
			pkgs = append(pkgs, pf.Package)
		}
		m.Messages = append(m.Messages, pf.Messages...)
		m.Imports = append(m.Imports, pf.Imports...)
	}
	calls := make(map[string][]string)
	for _, pkg := range pkgs {
		pf := merged[pkg]
		crossHelpers := buildCrossPackageHelpersMap(*pf, config)
		helpersPkg := make(map[string]string, len(crossHelpers)) // Helpers class -> its proto package
		for p, fq := range crossHelpers {
			helpersPkg[fq] = p
		}
		for _, msg := range pf.Messages {
			code, err := jmlStrictValidator(msg, "Outer", crossHelpers)
			if err != nil {
				return nil, err
			}
			var unframed []string
			for _, call := range jmlUnframedCalls(code, nil) {
				i := strings.LastIndex(call, ".")
				switch {
				case i < 0 && strings.HasPrefix(call, "validate"):
					unframed = append(unframed, pkg+"."+call)
				case i >= 0 && helpersPkg[call[:i]] != "":
					unframed = append(unframed, helpersPkg[call[:i]]+call[i:])
				default:
					unframed = append(unframed, "?"+call) // never a validator
				}
			}
			calls[pkg+".validate"+msg.Name+"Depth"] = unframed
		}
	}
	return jmlFrameIndex(jmlFramed(calls)), nil
}

// forFile is the index's validators as the Helpers class of the proto package
// pkg calls them: its own by name, another package's qualified as
// crossHelpers says (the names jmlUnframedCalls reads).
func (x jmlFrameIndex) forFile(pkg string, crossHelpers map[string]string) map[string]bool {
	names := make(map[string]bool)
	for key := range x {
		i := strings.LastIndex(key, ".")
		if key[:i] == pkg {
			names[key[i+1:]] = true
		} else if fq, ok := crossHelpers[key[:i]]; ok {
			names[fq+"."+key[i+1:]] = true
		}
	}
	return names
}

// jmlCallRe matches a method call in generated Java: its (qualified) name.
var jmlCallRe = regexp.MustCompile(`([A-Za-z_][\w.]*)\s*\(`)

// jmlKeywords are the Java statements jmlCallRe reads as calls.
var jmlKeywords = map[string]bool{"if": true, "for": true, "while": true, "switch": true, "catch": true, "return": true, "throw": true, "synchronized": true}

// jmlStringLiteralRe matches a Java string literal, which may read like a call.
var jmlStringLiteralRe = regexp.MustCompile(`"(?:\\.|[^"\\])*"`)

// javaValidationAssignsNothing are the shared Validation methods specified
// `assignable \nothing` (generateValidators): ESC proves the spec on
// Validation.java, and tacplus verify carries it to the validators' proofs.
// The JDK calls whose frame OpenJML does not know sit in methods whose spec
// ESC assumes (javaJdkAssumptions; nowEpochSeconds is one). The one left out,
// validateRegistrableDomain, loads the public suffix table on first use: it
// assigns.
var javaValidationAssignsNothing = map[string]bool{
	"Validation.validateTraceId":    true,
	"Validation.validateSql":        true,
	"Validation.validateNotAddress": true,
	"Validation.validateEmail":      true,
	"Validation.validateFQDN":       true,
	"Validation.validateHost":       true,
	"Validation.validateBase64":     true,
	"Validation.validateListenAddr": true,
	"Validation.validateIPAddress":  true,
	"Validation.validateCIDR":       true,
	"Validation.validateSemver":     true,
	"Validation.validateUrl":        true,
	"Validation.validateFilePath":   true,
	"Validation.validateEncType":    true,
	"Validation.nowEpochSeconds":    true,
}

// jmlUnframedCalls lists the calls in validator code whose frame ESC does not
// know to be \nothing, apart from those to validators in assignsNothing: the
// shared Validation helpers but those of javaValidationAssignsNothing, System
// (unspecified, or specified to assign), the other validators, a package's
// own (by bare name) or another's (qualified), and any other method of the
// Helpers class. Everything else a validator calls is a protobuf getter (pure
// in the spec stubs pkg/verification writes) or a JDK method OpenJML
// specifies.
func jmlUnframedCalls(code string, assignsNothing map[string]bool) []string {
	var calls []string
	for _, line := range strings.Split(code, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "//") || strings.HasPrefix(line, "public static ") {
			continue // a comment, or a validator's declaration
		}
		line = jmlStringLiteralRe.ReplaceAllString(line, `""`)
		for _, m := range jmlCallRe.FindAllStringSubmatchIndex(line, -1) {
			if m[2] > 0 && line[m[2]-1] == '.' {
				continue // a method of a value (msg.getX().isEmpty()): a getter's or the JDK's
			}
			name := line[m[2]:m[3]]
			simple := name[strings.LastIndex(name, ".")+1:]
			switch {
			case javaValidationAssignsNothing[name]:
				continue
			case strings.HasPrefix(name, "Validation."), strings.HasPrefix(name, "System."):
			case strings.HasPrefix(simple, "validate") && !assignsNothing[name]:
			case strings.HasPrefix(simple, "validate"), jmlKeywords[name], name[0] < 'a' || name[0] > 'z':
				continue // a framed validator, a statement, a constructor or a static of a JDK class
			case !strings.Contains(name, "."):
				// Another method of the Helpers class (the sensitive
				// fields' verdict): unspecified.
			default:
				continue
			}
			calls = append(calls, name)
		}
	}
	return calls
}

// withJmlLoopFrames puts a loop_assigns clause before each loop of a validator
// ESC proves, the frame of what the loop's body assigns. ESC otherwise infers
// the frame from the assignments in the body and refuses the calls a validator
// loop makes. A loop that reads elements and calls only framed code assigns
// nothing of the heap: its frame is the locals declared before it that it
// assigns (jmlLoopLocals), or `\nothing`; ESC frames the loop index itself. One
// that calls code of an unknown frame (jmlUnframedCalls) may assign anything
// (`\everything`), and ESC then forgets what it knew of the heap, the message's
// collections included: a size bound checked before such a loop does not prove
// after it.
func withJmlLoopFrames(code string, assignsNothing map[string]bool) string {
	lines := strings.SplitAfter(code, "\n")
	var out strings.Builder
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "for (") {
			block := jmlBlock(lines[i:])
			frame := "\\nothing"
			if len(jmlUnframedCalls(block, assignsNothing)) > 0 {
				frame = "\\everything"
			} else if locals := jmlLoopLocals(block); len(locals) > 0 {
				frame = strings.Join(locals, ", ")
			}
			fmt.Fprintf(&out, "//@ loop_assigns %s;\n", frame)
		}
		out.WriteString(line)
	}
	return out.String()
}

// jmlAssignRe matches a statement assigning a local by name, and
// jmlDeclRe a declaration (a loop's header declares its variable too).
var (
	jmlAssignRe = regexp.MustCompile(`(?m)^\s*(\w+)\s*(?:[-+*/%]?=[^=]|\+\+|--)|(?:\+\+|--)(\w+)\s*;`)
	jmlDeclRe   = regexp.MustCompile(`(?m)(?:^\s*|\bfor \()(?:final\s+)?[\w.]+(?:<[\w.<>, ]*>)?(?:\[\])*\s+(\w+)\s*[=:;]`)
)

// jmlLoopLocals are the locals a loop (its whole statement) assigns that it
// does not declare, in order of first assignment: ESC wants them in the frame.
func jmlLoopLocals(block string) []string {
	block = jmlStringLiteralRe.ReplaceAllString(block, `""`)
	declared := make(map[string]bool)
	for _, m := range jmlDeclRe.FindAllStringSubmatch(block, -1) {
		declared[m[1]] = true
	}
	var locals []string
	seen := make(map[string]bool)
	for _, m := range jmlAssignRe.FindAllStringSubmatch(block, -1) {
		name := m[1] + m[2]
		if !declared[name] && !seen[name] {
			seen[name] = true
			locals = append(locals, name)
		}
	}
	return locals
}

// jmlBlock is the statement starting at lines[0] through the line that closes
// its braces, those in string literals aside.
func jmlBlock(lines []string) string {
	var b strings.Builder
	depth := 0
	for _, line := range lines {
		b.WriteString(line)
		code := jmlStringLiteralRe.ReplaceAllString(line, `""`)
		depth += strings.Count(code, "{") - strings.Count(code, "}")
		if depth <= 0 {
			break
		}
	}
	return b.String()
}

// writeValidateMethods writes one validator family. suffix is "" for the strict
// validator and "AtRest" for the at-rest one, which is the same validator without
// the time-relative assertions: a stored value ages. specs (JML, see jmlSpecs)
// sits on both methods: ESC proves the Depth method, which does the checking,
// from its body, and the public one from the Depth method's spec.
func writeValidateMethods(b *strings.Builder, msg model.Message, outerClassName string, crossHelpers map[string]string, suffix, specs string) error {
	fullTypeName := outerClassName + "." + msg.Name

	b.WriteString(specs)
	fmt.Fprintf(b, "public static void validate%s%s(%s msg) throws ProtoException {\n", msg.Name, suffix, fullTypeName)
	fmt.Fprintf(b, "validate%s%sDepth(msg, 0);\n", msg.Name, suffix)
	b.WriteString("}\n")
	b.WriteString(specs)
	fmt.Fprintf(b, "public static void validate%s%sDepth(%s msg, int depth) throws ProtoException {\n", msg.Name, suffix, fullTypeName)
	b.WriteString("if (msg == null) {\n")
	b.WriteString("return;\n")
	b.WriteString("}\n")
	b.WriteString("if (depth > 24) {\n")
	b.WriteString("throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"message nesting exceeds max depth of 24\");\n")
	b.WriteString("}\n")

	hasValidations := false
	for _, field := range msg.Fields {
		if !field.IsOneOf && len(field.Annotations) > 0 {
			hasValidations = true
			break
		}
	}

	formatIntLiteral := func(value int64, fieldType string) string {
		if fieldType == "int64" || value > 2147483647 || value < -2147483648 {
			return fmt.Sprintf("%dL", value)
		}
		return fmt.Sprintf("%d", value)
	}

	for _, field := range msg.Fields {
		// Oneof members are inherently optional (only one case is active), but a
		// set string/bytes case must still honor its declared scalar byte bound —
		// matching the Go/Rust emitters. An unset case reads as empty through the
		// getter and trivially passes the max check.
		if field.IsOneOf {
			if len(field.Annotations) == 0 {
				continue
			}
			javaFieldName := toJavaFieldName(field.Name)
			getterName := "get" + javaFieldNameUpper(field.Name)
			for _, annotationName := range model.SortedAnnotationNames(field.Annotations) {
				annotationValue := field.Annotations[annotationName]
				if annotationValue.Type == model.AnnotationTypeBool && !annotationValue.BoolValue {
					continue
				}
				if annotationName != "assert_max_size" || annotationValue.Type != model.AnnotationTypeInt {
					continue
				}
				if field.Type != "string" && field.Type != "bytes" {
					continue
				}
				hasValidations = true
				fmt.Fprintf(b, "// Validate %s (assert_max_size: %d bytes)\n", javaFieldName, annotationValue.IntValue)
				if field.Type == "bytes" {
					fmt.Fprintf(b, "if (msg.%s().size() > %d) {\n", getterName, annotationValue.IntValue)
					fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s exceeds max size of %d bytes, got: %%d\", msg.%s().size()));\n", javaFieldName, annotationValue.IntValue, getterName)
				} else {
					fmt.Fprintf(b, "if (msg.%s().getBytes(java.nio.charset.StandardCharsets.UTF_8).length > %d) {\n", getterName, annotationValue.IntValue)
					fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s exceeds max size of %d bytes, got: %%d\", msg.%s().getBytes(java.nio.charset.StandardCharsets.UTF_8).length));\n", javaFieldName, annotationValue.IntValue, getterName)
				}
				b.WriteString("}\n")
			}
			continue
		}
		if len(field.Annotations) == 0 {
			continue
		}

		javaFieldName := toJavaFieldName(field.Name)
		getterName := "get" + javaFieldNameUpper(field.Name)

		for _, annotationName := range model.SortedAnnotationNames(field.Annotations) {
			annotationValue := field.Annotations[annotationName]
			if annotationValue.Type == model.AnnotationTypeBool && !annotationValue.BoolValue {
				continue
			}

			switch annotationName {
			case "assert_required":
				// Shares javaRequiredZeroCheck with the conditional-requirement family so
				// that (spec.assert_required) and (spec.required_if_true) test the same
				// field the same way.
				fmt.Fprintf(b, "// Validate %s (assert_required)\n", javaFieldName)
				fmt.Fprintf(b, "if (%s) {\n", javaRequiredZeroCheck(field, javaFieldName, getterName))
				fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,\"field %s is required\");\n", javaFieldName)
				b.WriteString("}\n")

			case "assert_email":
				if field.Type != "string" {
					return fmt.Errorf("assert_email annotation on field %s.%s requires string type", msg.Name, javaFieldName)
				}
				fmt.Fprintf(b, "// Validate %s (assert_email)\n", javaFieldName)
				if field.IsRepeated {
					listGetter := getterName + "List"
					fmt.Fprintf(b, "for (String val : msg.%s()) {\n", listGetter)
					b.WriteString("if (!val.isEmpty()) {\n")
					fmt.Fprintf(b, "Validation.validateEmail(val, \"%s\");\n", javaFieldName)
					b.WriteString("}\n")
					b.WriteString("}\n")
				} else {
					fmt.Fprintf(b, "if (!msg.%s().isEmpty()) {\n", getterName)
					fmt.Fprintf(b, "Validation.validateEmail(msg.%s(), \"%s\");\n", getterName, javaFieldName)
					b.WriteString("}\n")
				}

			case "assert_fqdn":
				if field.Type != "string" {
					return fmt.Errorf("assert_fqdn annotation on field %s.%s requires string type", msg.Name, javaFieldName)
				}
				fmt.Fprintf(b, "// Validate %s (assert_fqdn)\n", javaFieldName)
				if field.IsRepeated {
					listGetter := getterName + "List"
					fmt.Fprintf(b, "for (String val : msg.%s()) {\n", listGetter)
					b.WriteString("if (!val.isEmpty()) {\n")
					fmt.Fprintf(b, "Validation.validateFQDN(val, \"%s\");\n", javaFieldName)
					b.WriteString("}\n")
					b.WriteString("}\n")
				} else {
					fmt.Fprintf(b, "if (!msg.%s().isEmpty()) {\n", getterName)
					fmt.Fprintf(b, "Validation.validateFQDN(msg.%s(), \"%s\");\n", getterName, javaFieldName)
					b.WriteString("}\n")
				}

			case "assert_host":
				if field.Type != "string" {
					return fmt.Errorf("assert_host annotation on field %s.%s requires string type", msg.Name, javaFieldName)
				}
				fmt.Fprintf(b, "// Validate %s (assert_host: IP address or FQDN)\n", javaFieldName)
				if field.IsRepeated {
					listGetter := getterName + "List"
					fmt.Fprintf(b, "for (String val : msg.%s()) {\n", listGetter)
					b.WriteString("if (!val.isEmpty()) {\n")
					fmt.Fprintf(b, "Validation.validateHost(val, \"%s\");\n", javaFieldName)
					b.WriteString("}\n")
					b.WriteString("}\n")
				} else {
					fmt.Fprintf(b, "if (!msg.%s().isEmpty()) {\n", getterName)
					fmt.Fprintf(b, "Validation.validateHost(msg.%s(), \"%s\");\n", getterName, javaFieldName)
					b.WriteString("}\n")
				}

			case "assert_base64":
				if field.Type != "string" {
					return fmt.Errorf("assert_base64 annotation on field %s.%s requires string type", msg.Name, javaFieldName)
				}
				fmt.Fprintf(b, "// Validate %s (assert_base64)\n", javaFieldName)
				if field.IsRepeated {
					listGetter := getterName + "List"
					fmt.Fprintf(b, "for (String val : msg.%s()) {\n", listGetter)
					b.WriteString("if (!val.isEmpty()) {\n")
					fmt.Fprintf(b, "Validation.validateBase64(val, \"%s\");\n", javaFieldName)
					b.WriteString("}\n")
					b.WriteString("}\n")
				} else {
					fmt.Fprintf(b, "if (!msg.%s().isEmpty()) {\n", getterName)
					fmt.Fprintf(b, "Validation.validateBase64(msg.%s(), \"%s\");\n", getterName, javaFieldName)
					b.WriteString("}\n")
				}

			case "assert_listen_addr":
				if field.Type != "string" {
					return fmt.Errorf("assert_listen_addr annotation on field %s.%s requires string type", msg.Name, javaFieldName)
				}
				fmt.Fprintf(b, "// Validate %s (assert_listen_addr)\n", javaFieldName)
				if field.IsRepeated {
					listGetter := getterName + "List"
					fmt.Fprintf(b, "for (String val : msg.%s()) {\n", listGetter)
					b.WriteString("if (!val.isEmpty()) {\n")
					fmt.Fprintf(b, "Validation.validateListenAddr(val, \"%s\");\n", javaFieldName)
					b.WriteString("}\n")
					b.WriteString("}\n")
				} else {
					fmt.Fprintf(b, "if (!msg.%s().isEmpty()) {\n", getterName)
					fmt.Fprintf(b, "Validation.validateListenAddr(msg.%s(), \"%s\");\n", getterName, javaFieldName)
					b.WriteString("}\n")
				}

			case "assert_max_size":
				if annotationValue.Type == model.AnnotationTypeInt {
					presenceGuarded := false
					if field.IsMap {
						fmt.Fprintf(b, "// Validate %s (assert_max_size: %d)\n", javaFieldName, annotationValue.IntValue)
						fmt.Fprintf(b, "if (msg.%s().size() > %d) {\n", getterName+"Map", annotationValue.IntValue)
						fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s exceeds max size of %d, got: %%d\", msg.%s().size()));\n", javaFieldName, annotationValue.IntValue, getterName+"Map")
					} else if field.IsRepeated {
						fmt.Fprintf(b, "// Validate %s (assert_max_size: %d)\n", javaFieldName, annotationValue.IntValue)
						fmt.Fprintf(b, "if (msg.%s() > %d) {\n", getterName+"Count", annotationValue.IntValue)
						fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s exceeds max size of %d, got: %%d\", msg.%s()));\n", javaFieldName, annotationValue.IntValue, getterName+"Count")
					} else {
						fmt.Fprintf(b, "// Validate %s (assert_max_size: %d bytes)\n", javaFieldName, annotationValue.IntValue)
						presenceGuarded = javaOpenOptionalPresenceGuard(b, field, javaFieldName)
						if field.Type == "bytes" {
							fmt.Fprintf(b, "if (msg.%s().size() > %d) {\n", getterName, annotationValue.IntValue)
							fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s exceeds max size of %d bytes, got: %%d\", msg.%s().size()));\n", javaFieldName, annotationValue.IntValue, getterName)
						} else {
							fmt.Fprintf(b, "if (msg.%s().getBytes(java.nio.charset.StandardCharsets.UTF_8).length > %d) {\n", getterName, annotationValue.IntValue)
							fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s exceeds max size of %d bytes, got: %%d\", msg.%s().getBytes(java.nio.charset.StandardCharsets.UTF_8).length));\n", javaFieldName, annotationValue.IntValue, getterName)
						}
					}
					b.WriteString("}\n")
					if presenceGuarded {
						b.WriteString("}\n")
					}
				}

			case "assert_element_max_size":
				// Per-element byte bound. The emission lives in the per-element
				// loop below, which applies this bound in place of the default
				// one it already enforces on every repeated/map string/bytes
				// element; here we only reject a misapplied annotation.
				if err := field.ValidateElementMaxSize(msg.Name); err != nil {
					return err
				}

			case "assert_min_size":
				if annotationValue.Type == model.AnnotationTypeInt {
					presenceGuarded := false
					if field.IsMap {
						fmt.Fprintf(b, "// Validate %s (assert_min_size: %d)\n", javaFieldName, annotationValue.IntValue)
						fmt.Fprintf(b, "if (msg.%s().size() < %d) {\n", getterName+"Map", annotationValue.IntValue)
						fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s below min size of %d, got: %%d\", msg.%s().size()));\n", javaFieldName, annotationValue.IntValue, getterName+"Map")
					} else if field.IsRepeated {
						fmt.Fprintf(b, "// Validate %s (assert_min_size: %d)\n", javaFieldName, annotationValue.IntValue)
						fmt.Fprintf(b, "if (msg.%s() < %d) {\n", getterName+"Count", annotationValue.IntValue)
						fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s below min size of %d, got: %%d\", msg.%s()));\n", javaFieldName, annotationValue.IntValue, getterName+"Count")
					} else {
						fmt.Fprintf(b, "// Validate %s (assert_min_size: %d bytes)\n", javaFieldName, annotationValue.IntValue)
						presenceGuarded = javaOpenOptionalPresenceGuard(b, field, javaFieldName)
						if field.Type == "bytes" {
							fmt.Fprintf(b, "if (msg.%s().size() < %d) {\n", getterName, annotationValue.IntValue)
							fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s below min size of %d bytes, got: %%d\", msg.%s().size()));\n", javaFieldName, annotationValue.IntValue, getterName)
						} else {
							fmt.Fprintf(b, "if (msg.%s().getBytes(java.nio.charset.StandardCharsets.UTF_8).length < %d) {\n", getterName, annotationValue.IntValue)
							fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s below min size of %d bytes, got: %%d\", msg.%s().getBytes(java.nio.charset.StandardCharsets.UTF_8).length));\n", javaFieldName, annotationValue.IntValue, getterName)
						}
					}
					b.WriteString("}\n")
					if presenceGuarded {
						b.WriteString("}\n")
					}
				}

			case "assert_net_port":
				if field.IsMap || field.IsRepeated || !(isIntegerType(field.Type) || isFloatType(field.Type)) {
					return fmt.Errorf("assert_net_port annotation on field %s.%s requires a scalar numeric field", msg.Name, javaFieldName)
				}
				fmt.Fprintf(b, "// Validate %s (assert_net_port)\n", javaFieldName)
				presenceGuarded := javaOpenOptionalPresenceGuard(b, field, javaFieldName)
				fmt.Fprintf(b, "if (msg.%s() < 0 || msg.%s() > 65535) {\n", getterName, getterName)
				fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s must be a valid port number (0-65535), got: %%d\", msg.%s()));\n", javaFieldName, getterName)
				b.WriteString("}\n")
				if presenceGuarded {
					b.WriteString("}\n")
				}

			case "assert_ipaddr_type":
				if field.Type != "string" {
					return fmt.Errorf("assert_ipaddr_type annotation on field %s.%s requires string type", msg.Name, javaFieldName)
				}
				if annotationValue.Type == model.AnnotationTypeEnum {
					writeIPAddrValidation(b, javaFieldName, getterName, annotationValue.EnumValue, field.IsRepeated)
				}

			case "assert_duration":
				if annotationValue.Type == model.AnnotationTypeEnum {
					if field.IsMap || field.IsRepeated || !(isIntegerType(field.Type) || isFloatType(field.Type)) {
						return fmt.Errorf("assert_duration annotation on field %s.%s requires a scalar numeric field", msg.Name, javaFieldName)
					}
					switch annotationValue.EnumValue {
					case "DURATION_TYPE_POSITIVE":
						fmt.Fprintf(b, "// Validate %s (assert_duration: POSITIVE)\n", javaFieldName)
						presenceGuarded := javaOpenOptionalPresenceGuard(b, field, javaFieldName)
						fmt.Fprintf(b, "if (msg.%s() <= 0) {\n", getterName)
						fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s must be positive (> 0), got: %%d\", msg.%s()));\n", javaFieldName, getterName)
						b.WriteString("}\n")
						if presenceGuarded {
							b.WriteString("}\n")
						}
					case "DURATION_TYPE_NON_NEGATIVE":
						fmt.Fprintf(b, "// Validate %s (assert_duration: NON_NEGATIVE)\n", javaFieldName)
						presenceGuarded := javaOpenOptionalPresenceGuard(b, field, javaFieldName)
						fmt.Fprintf(b, "if (msg.%s() < 0) {\n", getterName)
						fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s must be non-negative (>= 0), got: %%d\", msg.%s()));\n", javaFieldName, getterName)
						b.WriteString("}\n")
						if presenceGuarded {
							b.WriteString("}\n")
						}
					}
				}

			case "assert_duration_min":
				if annotationValue.Type == model.AnnotationTypeInt {
					if field.IsMap || field.IsRepeated || !(isIntegerType(field.Type) || isFloatType(field.Type)) {
						return fmt.Errorf("assert_duration_min annotation on field %s.%s requires a scalar numeric field", msg.Name, javaFieldName)
					}
					fmt.Fprintf(b, "// Validate %s (assert_duration_min: %d)\n", javaFieldName, annotationValue.IntValue)
					presenceGuarded := javaOpenOptionalPresenceGuard(b, field, javaFieldName)
					fmt.Fprintf(b, "if (msg.%s() < %s) {\n", getterName, formatIntLiteral(annotationValue.IntValue, field.Type))
					fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s must be >= %d, got: %%d\", msg.%s()));\n", javaFieldName, annotationValue.IntValue, getterName)
					b.WriteString("}\n")
					if presenceGuarded {
						b.WriteString("}\n")
					}
				}

			case "assert_duration_max":
				if annotationValue.Type == model.AnnotationTypeInt {
					if field.IsMap || field.IsRepeated || !(isIntegerType(field.Type) || isFloatType(field.Type)) {
						return fmt.Errorf("assert_duration_max annotation on field %s.%s requires a scalar numeric field", msg.Name, javaFieldName)
					}
					fmt.Fprintf(b, "// Validate %s (assert_duration_max: %d)\n", javaFieldName, annotationValue.IntValue)
					presenceGuarded := javaOpenOptionalPresenceGuard(b, field, javaFieldName)
					fmt.Fprintf(b, "if (msg.%s() > %s) {\n", getterName, formatIntLiteral(annotationValue.IntValue, field.Type))
					fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s must be <= %d, got: %%d\", msg.%s()));\n", javaFieldName, annotationValue.IntValue, getterName)
					b.WriteString("}\n")
					if presenceGuarded {
						b.WriteString("}\n")
					}
				}

			case "assert_gt":
				if annotationValue.Type == model.AnnotationTypeInt {
					if field.IsMap || field.IsRepeated || !(isIntegerType(field.Type) || isFloatType(field.Type) || field.IsEnum) {
						return fmt.Errorf("assert_gt annotation on field %s.%s requires a scalar numeric field", msg.Name, javaFieldName)
					}
					valueExpr := fmt.Sprintf("msg.%s()", getterName)
					if field.IsEnum {
						valueExpr = fmt.Sprintf("msg.%s().getNumber()", getterName)
					}
					fmt.Fprintf(b, "// Validate %s (assert_gt: %d)\n", javaFieldName, annotationValue.IntValue)
					presenceGuarded := javaOpenOptionalPresenceGuard(b, field, javaFieldName)
					fmt.Fprintf(b, "if (%s) {\n", javaBoundViolated(valueExpr, field.Type, ">", annotationValue.IntValue, fmt.Sprintf("%s <= %s", valueExpr, formatIntLiteral(annotationValue.IntValue, field.Type))))
					fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s must be > %d, got: %%s\", msg.%s()));\n", javaFieldName, annotationValue.IntValue, getterName)
					b.WriteString("}\n")
					if presenceGuarded {
						b.WriteString("}\n")
					}
				}

			case "assert_ge":
				if annotationValue.Type == model.AnnotationTypeInt {
					if field.IsMap || field.IsRepeated || !(isIntegerType(field.Type) || isFloatType(field.Type) || field.IsEnum) {
						return fmt.Errorf("assert_ge annotation on field %s.%s requires a scalar numeric field", msg.Name, javaFieldName)
					}
					valueExpr := fmt.Sprintf("msg.%s()", getterName)
					if field.IsEnum {
						valueExpr = fmt.Sprintf("msg.%s().getNumber()", getterName)
					}
					fmt.Fprintf(b, "// Validate %s (assert_ge: %d)\n", javaFieldName, annotationValue.IntValue)
					presenceGuarded := javaOpenOptionalPresenceGuard(b, field, javaFieldName)
					fmt.Fprintf(b, "if (%s) {\n", javaBoundViolated(valueExpr, field.Type, ">=", annotationValue.IntValue, fmt.Sprintf("%s < %s", valueExpr, formatIntLiteral(annotationValue.IntValue, field.Type))))
					fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s must be >= %d, got: %%s\", msg.%s()));\n", javaFieldName, annotationValue.IntValue, getterName)
					b.WriteString("}\n")
					if presenceGuarded {
						b.WriteString("}\n")
					}
				}

			case "assert_lt":
				if annotationValue.Type == model.AnnotationTypeInt {
					if field.IsMap || field.IsRepeated || !(isIntegerType(field.Type) || isFloatType(field.Type) || field.IsEnum) {
						return fmt.Errorf("assert_lt annotation on field %s.%s requires a scalar numeric field", msg.Name, javaFieldName)
					}
					valueExpr := fmt.Sprintf("msg.%s()", getterName)
					if field.IsEnum {
						valueExpr = fmt.Sprintf("msg.%s().getNumber()", getterName)
					}
					fmt.Fprintf(b, "// Validate %s (assert_lt: %d)\n", javaFieldName, annotationValue.IntValue)
					presenceGuarded := javaOpenOptionalPresenceGuard(b, field, javaFieldName)
					fmt.Fprintf(b, "if (%s) {\n", javaBoundViolated(valueExpr, field.Type, "<", annotationValue.IntValue, fmt.Sprintf("%s >= %s", valueExpr, formatIntLiteral(annotationValue.IntValue, field.Type))))
					fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s must be < %d, got: %%s\", msg.%s()));\n", javaFieldName, annotationValue.IntValue, getterName)
					b.WriteString("}\n")
					if presenceGuarded {
						b.WriteString("}\n")
					}
				}

			case "assert_le":
				if annotationValue.Type == model.AnnotationTypeInt {
					if field.IsMap || field.IsRepeated || !(isIntegerType(field.Type) || isFloatType(field.Type) || field.IsEnum) {
						return fmt.Errorf("assert_le annotation on field %s.%s requires a scalar numeric field", msg.Name, javaFieldName)
					}
					valueExpr := fmt.Sprintf("msg.%s()", getterName)
					if field.IsEnum {
						valueExpr = fmt.Sprintf("msg.%s().getNumber()", getterName)
					}
					fmt.Fprintf(b, "// Validate %s (assert_le: %d)\n", javaFieldName, annotationValue.IntValue)
					presenceGuarded := javaOpenOptionalPresenceGuard(b, field, javaFieldName)
					fmt.Fprintf(b, "if (%s) {\n", javaBoundViolated(valueExpr, field.Type, "<=", annotationValue.IntValue, fmt.Sprintf("%s > %s", valueExpr, formatIntLiteral(annotationValue.IntValue, field.Type))))
					fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s must be <= %d, got: %%s\", msg.%s()));\n", javaFieldName, annotationValue.IntValue, getterName)
					b.WriteString("}\n")
					if presenceGuarded {
						b.WriteString("}\n")
					}
				}

			case "assert_semver":
				if field.Type != "string" {
					return fmt.Errorf("assert_semver annotation on field %s.%s requires string type", msg.Name, javaFieldName)
				}
				fmt.Fprintf(b, "// Validate %s (assert_semver)\n", javaFieldName)
				if field.IsRepeated {
					listGetter := getterName + "List"
					fmt.Fprintf(b, "for (String val : msg.%s()) {\n", listGetter)
					b.WriteString("if (!val.isEmpty()) {\n")
					fmt.Fprintf(b, "Validation.validateSemver(val, \"%s\");\n", javaFieldName)
					b.WriteString("}\n")
					b.WriteString("}\n")
				} else {
					fmt.Fprintf(b, "if (!msg.%s().isEmpty()) {\n", getterName)
					fmt.Fprintf(b, "Validation.validateSemver(msg.%s(), \"%s\");\n", getterName, javaFieldName)
					b.WriteString("}\n")
				}

			case "assert_sql":
				if field.Type != "string" {
					return fmt.Errorf("assert_sql annotation on field %s.%s requires string type", msg.Name, javaFieldName)
				}
				if annotationValue.Type == model.AnnotationTypeEnum {
					fmt.Fprintf(b, "// Validate %s (assert_sql: %s)\n", javaFieldName, annotationValue.EnumValue)
					if field.IsRepeated {
						listGetter := getterName + "List"
						fmt.Fprintf(b, "for (String val : msg.%s()) {\n", listGetter)
						b.WriteString("if (!val.isEmpty()) {\n")
						fmt.Fprintf(b, "Validation.validateSql(val, \"%s\", \"%s\");\n", annotationValue.EnumValue, javaFieldName)
						b.WriteString("}\n")
						b.WriteString("}\n")
					} else {
						fmt.Fprintf(b, "if (!msg.%s().isEmpty()) {\n", getterName)
						fmt.Fprintf(b, "Validation.validateSql(msg.%s(), \"%s\", \"%s\");\n", getterName, annotationValue.EnumValue, javaFieldName)
						b.WriteString("}\n")
					}
				}

			case "assert_url":
				if field.Type != "string" {
					return fmt.Errorf("assert_url annotation on field %s.%s requires string type", msg.Name, javaFieldName)
				}
				if annotationValue.Type != model.AnnotationTypeEnum {
					return fmt.Errorf("assert_url annotation on field %s.%s must be an enum value", msg.Name, javaFieldName)
				}
				writeURLValidation(b, javaFieldName, getterName, annotationValue.EnumValue, field.IsRepeated)

			case "assert_file_path":
				if field.Type != "string" {
					return fmt.Errorf("assert_file_path annotation on field %s.%s requires string type", msg.Name, javaFieldName)
				}
				if annotationValue.Type != model.AnnotationTypeEnum {
					return fmt.Errorf("assert_file_path annotation on field %s.%s must be an enum value", msg.Name, javaFieldName)
				}
				writeFilePathValidation(b, javaFieldName, getterName, annotationValue.EnumValue, field.IsRepeated)

			case "assert_enc_type":
				if field.Type != "string" {
					return fmt.Errorf("assert_enc_type annotation on field %s.%s requires string type", msg.Name, javaFieldName)
				}
				if annotationValue.Type != model.AnnotationTypeEnum {
					return fmt.Errorf("assert_enc_type annotation on field %s.%s must be an enum value", msg.Name, javaFieldName)
				}
				writeEncTypeValidation(b, javaFieldName, getterName, annotationValue.EnumValue, field.IsRepeated)

			case "assert_registrable_domain", "assert_not_address":
				if err := parser.CheckSignInAssert(msg.Name, field, annotationName, annotationValue); err != nil {
					return err
				}
				fn := "validateRegistrableDomain"
				if annotationName == "assert_not_address" {
					fn = "validateNotAddress"
				}
				fmt.Fprintf(b, "// Validate %s (%s)\n", javaFieldName, annotationName)
				if field.IsRepeated {
					fmt.Fprintf(b, "for (int i = 0; i < msg.%sList().size(); i++) {\n", getterName)
					fmt.Fprintf(b, "String val = msg.%sList().get(i);\n", getterName)
					b.WriteString("if (!val.isEmpty()) {\n")
					fmt.Fprintf(b, "Validation.%s(val, \"%s[\" + i + \"]\");\n", fn, javaFieldName)
					b.WriteString("}\n")
					b.WriteString("}\n")
				} else {
					fmt.Fprintf(b, "if (!msg.%s().isEmpty()) {\n", getterName)
					fmt.Fprintf(b, "Validation.%s(msg.%s(), \"%s\");\n", fn, getterName, javaFieldName)
					b.WriteString("}\n")
				}

			case "assert_enum_not_in":
				if err := parser.CheckSignInAssert(msg.Name, field, annotationName, annotationValue); err != nil {
					return err
				}
				writeJavaEnumNotIn(b, field, javaFieldName, getterName, annotationValue.IntSliceValue)

			case "assert_enum_defined":
				if err := writeJavaEnumDefinedValidation(b, msg, field, javaFieldName, getterName); err != nil {
					return err
				}

			case "assert_numeric":
				if err := writeJavaNumericConstraintValidation(b, msg, field, javaFieldName, getterName, annotationValue.NumericConstraint); err != nil {
					return err
				}

			case "assert_float":
				if err := writeJavaFloatConstraintValidation(b, msg, field, javaFieldName, getterName, annotationValue.FloatConstraint); err != nil {
					return err
				}

			case "required_if_true":
				writeJavaRequiredIfBool(b, msg, field, javaFieldName, getterName, annotationValue.StringValue, true)

			case "required_if_false":
				writeJavaRequiredIfBool(b, msg, field, javaFieldName, getterName, annotationValue.StringValue, false)

			case "required_if_eq":
				writeJavaRequiredIfEq(b, msg, field, javaFieldName, getterName, annotationValue.StringValue)

			case "assert_invariant":
				// Emitted as a comment by jmlSpecs; no runtime constraint,
				// matching the Go emitter.

			case "epoch_expiration":
				if suffix != "" {
					break
				}
				fmt.Fprintf(b, "// Validate %s (epoch_expiration)\n", javaFieldName)
				fmt.Fprintf(b, "if (msg.%s() != 0) {\n", getterName)
				// Through Validation's clock (a JDK assumption, #1169): ESC
				// knows it assigns nothing, so the validator stays framed.
				b.WriteString("long now = Validation.nowEpochSeconds();\n")
				fmt.Fprintf(b, "if (msg.%s() <= now) {\n", getterName)
				fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s must be a future epoch timestamp, got: %%d (now: %%d)\", msg.%s(), now));\n", javaFieldName, getterName)
				b.WriteString("}\n")
				fmt.Fprintf(b, "if (msg.%s() > now + 31536000L) {\n", getterName)
				fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s must be within 1 year from now, got: %%d (max: %%d)\", msg.%s(), now + 31536000L));\n", javaFieldName, getterName)
				b.WriteString("}\n")
				b.WriteString("}\n")

			default:
				// An unknown VALIDATION annotation is a hard error: the generator has
				// no template for it, so the declared constraint would be silently
				// dropped (OF-26d). The conditional-requirement family
				// (required_if_*) counts as validation even though it carries no
				// assert_ prefix — it went unimplemented in Java precisely because
				// this guard only looked for that prefix. Non-validation annotations
				// fall through harmlessly.
				if strings.HasPrefix(annotationName, "assert_") || strings.HasPrefix(annotationName, "required_if_") {
					return fmt.Errorf("unsupported validation annotation %q on field %s.%s (no Java validation template)", annotationName, msg.Name, javaFieldName)
				}
			}
		}
	}

	// The field annotations end here, and with them every check a JML
	// ensures clause states: the rest may move to parts (withJmlCheckParts).
	b.WriteString(jmlChecksMark)

	// Default max size enforcement for repeated/map fields without explicit assert_max_size.
	for _, field := range msg.Fields {
		if field.IsOneOf {
			continue
		}
		if !field.IsRepeated && !field.IsMap {
			continue
		}
		if _, hasMaxSize := field.Annotations["assert_max_size"]; hasMaxSize {
			continue
		}

		javaFieldName := toJavaFieldName(field.Name)
		getterName := "get" + javaFieldNameUpper(field.Name)
		defaultCount := collection.DefaultCollCount

		hasValidations = true
		fmt.Fprintf(b, "// Validate %s (default max size: %d elements)\n", javaFieldName, defaultCount)
		if field.IsMap {
			fmt.Fprintf(b, "if (msg.%s().size() > %d) {\n", getterName+"Map", defaultCount)
			fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s exceeds max size of %d elements, got: %%d\", msg.%s().size()));\n", javaFieldName, defaultCount, getterName+"Map")
		} else {
			fmt.Fprintf(b, "if (msg.%s() > %d) {\n", getterName+"Count", defaultCount)
			fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s exceeds max size of %d elements, got: %%d\", msg.%s()));\n", javaFieldName, defaultCount, getterName+"Count")
		}
		b.WriteString("}\n")
	}

	// Default per-element max size enforcement for repeated/map string/bytes values.
	for _, field := range msg.Fields {
		if field.IsOneOf {
			continue
		}

		javaFieldName := toJavaFieldName(field.Name)
		getterName := "get" + javaFieldNameUpper(field.Name)
		defaultSize := collection.DefaultScalarBytes

		// An explicit (spec.assert_element_max_size) replaces the default bound
		// for repeated elements and map values; map keys keep the default.
		elemSize, elemLabel := defaultSize, "default max size"
		if bound := field.ElementMaxSizeBytes(); bound > 0 {
			elemSize, elemLabel = bound, "assert_element_max_size"
		}

		if field.IsRepeated && field.Type == "string" {
			hasValidations = true
			fmt.Fprintf(b, "// Validate %s elements (%s: %d bytes)\n", javaFieldName, elemLabel, elemSize)
			fmt.Fprintf(b, "for (String val : msg.%s()) {\n", getterName+"List")
			fmt.Fprintf(b, "if (val.getBytes(java.nio.charset.StandardCharsets.UTF_8).length > %d) {\n", elemSize)
			fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s element exceeds max size of %d bytes, got: %%d\", val.getBytes(java.nio.charset.StandardCharsets.UTF_8).length));\n", javaFieldName, elemSize)
			b.WriteString("}\n")
			b.WriteString("}\n")
		} else if field.IsRepeated && field.Type == "bytes" {
			hasValidations = true
			fmt.Fprintf(b, "// Validate %s elements (%s: %d bytes)\n", javaFieldName, elemLabel, elemSize)
			fmt.Fprintf(b, "for (com.google.protobuf.ByteString val : msg.%s()) {\n", getterName+"List")
			fmt.Fprintf(b, "if (val.size() > %d) {\n", elemSize)
			fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s element exceeds max size of %d bytes, got: %%d\", val.size()));\n", javaFieldName, elemSize)
			b.WriteString("}\n")
			b.WriteString("}\n")
		}

		if field.IsMap {
			if field.MapKeyType == "string" {
				hasValidations = true
				fmt.Fprintf(b, "// Validate %s keys (default max size: %d bytes)\n", javaFieldName, defaultSize)
				fmt.Fprintf(b, "for (String key : msg.%s().keySet()) {\n", getterName+"Map")
				fmt.Fprintf(b, "if (key.getBytes(java.nio.charset.StandardCharsets.UTF_8).length > %d) {\n", defaultSize)
				fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s key exceeds max size of %d bytes, got: %%d\", key.getBytes(java.nio.charset.StandardCharsets.UTF_8).length));\n", javaFieldName, defaultSize)
				b.WriteString("}\n")
				b.WriteString("}\n")
			}
			if field.MapValueType == "string" {
				hasValidations = true
				fmt.Fprintf(b, "// Validate %s values (%s: %d bytes)\n", javaFieldName, elemLabel, elemSize)
				fmt.Fprintf(b, "for (String val : msg.%s().values()) {\n", getterName+"Map")
				fmt.Fprintf(b, "if (val.getBytes(java.nio.charset.StandardCharsets.UTF_8).length > %d) {\n", elemSize)
				fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s value exceeds max size of %d bytes, got: %%d\", val.getBytes(java.nio.charset.StandardCharsets.UTF_8).length));\n", javaFieldName, elemSize)
				b.WriteString("}\n")
				b.WriteString("}\n")
			} else if field.MapValueType == "bytes" {
				hasValidations = true
				fmt.Fprintf(b, "// Validate %s values (%s: %d bytes)\n", javaFieldName, elemLabel, elemSize)
				fmt.Fprintf(b, "for (com.google.protobuf.ByteString val : msg.%s().values()) {\n", getterName+"Map")
				fmt.Fprintf(b, "if (val.size() > %d) {\n", elemSize)
				fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s value exceeds max size of %d bytes, got: %%d\", val.size()));\n", javaFieldName, elemSize)
				b.WriteString("}\n")
				b.WriteString("}\n")
			}
		}
	}

	// Default max size enforcement for singular string/bytes fields without
	// explicit assert_max_size. Oneof members are deliberately included: the
	// getter reads as empty when the case is not active, which trivially passes,
	// and enforces the bound when it is active — matching the Go/Rust emitters.
	for _, field := range msg.Fields {
		if field.Type != "string" && field.Type != "bytes" {
			continue
		}
		if field.IsRepeated || field.IsMap {
			continue
		}
		if _, hasMaxSize := field.Annotations["assert_max_size"]; hasMaxSize {
			continue
		}

		javaFieldName := toJavaFieldName(field.Name)
		getterName := "get" + javaFieldNameUpper(field.Name)
		defaultSize := collection.DefaultScalarBytes

		hasValidations = true
		fmt.Fprintf(b, "// Validate %s (default max size: %d bytes)\n", javaFieldName, defaultSize)
		if field.Type == "bytes" {
			fmt.Fprintf(b, "if (msg.%s().size() > %d) {\n", getterName, defaultSize)
			fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s exceeds max size of %d bytes, got: %%d\", msg.%s().size()));\n", javaFieldName, defaultSize, getterName)
		} else {
			fmt.Fprintf(b, "if (msg.%s().getBytes(java.nio.charset.StandardCharsets.UTF_8).length > %d) {\n", getterName, defaultSize)
			fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s exceeds max size of %d bytes, got: %%d\", msg.%s().getBytes(java.nio.charset.StandardCharsets.UTF_8).length));\n", javaFieldName, defaultSize, getterName)
		}
		b.WriteString("}\n")
	}

	for _, field := range msg.Fields {
		javaFieldName := toJavaFieldName(field.Name)
		getterName := "get" + javaFieldNameUpper(field.Name)

		if field.MapValueIsEnum {
			hasValidations = true
			fmt.Fprintf(b, "// Validate %s enum values are known\n", javaFieldName)
			fmt.Fprintf(b, "for (Object key : msg.%sMap().keySet()) {\n", getterName)
			fmt.Fprintf(b, "if (msg.%sMap().get(key).name().equals(\"UNRECOGNIZED\")) {\n", getterName)
			fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s[%%s] has unknown enum value\", key));\n", javaFieldName)
			b.WriteString("}\n")
			b.WriteString("}\n")
			continue
		}

		if !field.IsEnum {
			continue
		}

		hasValidations = true
		fmt.Fprintf(b, "// Validate %s enum value is known\n", javaFieldName)
		if field.IsRepeated {
			countGetter := getterName + "Count"
			fmt.Fprintf(b, "for (int i = 0; i < msg.%s(); i++) {\n", countGetter)
			fmt.Fprintf(b, "if (msg.%s(i).name().equals(\"UNRECOGNIZED\")) {\n", getterName)
			fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s[%%d] has unknown enum value\", i));\n", javaFieldName)
			b.WriteString("}\n")
			b.WriteString("}\n")
		} else if field.IsOptional {
			hasGetter := "has" + javaFieldNameUpper(field.Name)
			fmt.Fprintf(b, "if (msg.%s() && msg.%s().name().equals(\"UNRECOGNIZED\")) {\n", hasGetter, getterName)
			fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,\"field %s has unknown enum value\");\n", javaFieldName)
			b.WriteString("}\n")
		} else {
			fmt.Fprintf(b, "if (msg.%s().name().equals(\"UNRECOGNIZED\")) {\n", getterName)
			fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT,\"field %s has unknown enum value\");\n", javaFieldName)
			b.WriteString("}\n")
		}
	}

	for _, field := range msg.Fields {
		javaFieldName := toJavaFieldName(field.Name)
		getterName := "get" + javaFieldNameUpper(field.Name)

		if field.MapValueIsMessage {
			validateRef := msgValidationFunc(field.MapValueType, field.MapValueTypePackage, crossHelpers, suffix)
			if validateRef == "" {
				continue
			}
			hasValidations = true
			fmt.Fprintf(b, "// Validate %s message values\n", javaFieldName)
			// Over the values, not get(key): a protobuf map holds no null, but
			// OpenJML's Map.get may return one, which the nested validator's
			// `requires msg != null` refuses (#1169).
			fmt.Fprintf(b, "for (var val : msg.%sMap().values()) {\n", getterName)
			fmt.Fprintf(b, "%s(val, depth + 1);\n", validateRef)
			b.WriteString("}\n")
			continue
		}

		if !field.IsMessage {
			continue
		}

		validateRef := msgValidationFunc(field.Type, field.TypePackage, crossHelpers, suffix)
		if validateRef == "" {
			continue
		}

		hasValidations = true
		fmt.Fprintf(b, "// Validate %s nested message", javaFieldName)
		if field.IsRepeated {
			b.WriteString("s\n")
			countGetter := getterName + "Count"
			fmt.Fprintf(b, "for (int i = 0; i < msg.%s(); i++) {\n", countGetter)
			fmt.Fprintf(b, "%s(msg.%s(i), depth + 1);\n", validateRef, getterName)
			b.WriteString("}\n")
		} else {
			b.WriteString("\n")
			hasGetter := "has" + javaFieldNameUpper(field.Name)
			fmt.Fprintf(b, "if (msg.%s()) {\n", hasGetter)
			fmt.Fprintf(b, "%s(msg.%s(), depth + 1);\n", validateRef, getterName)
			b.WriteString("}\n")
		}
	}

	// The injected trace_id's format (#265): an author's own trace_id at
	// another number is not a trace id.
	for _, field := range msg.Fields {
		if parser.IsTraceIDField(field.Name, int32(field.Number)) && field.Type == "string" && !field.IsRepeated && !field.IsMap {
			hasValidations = true
			fmt.Fprintf(b, "// Validate %s (trace id format)\n", field.Name)
			fmt.Fprintf(b, "Validation.validateTraceId(msg.get%s(), %q);\n", javaFieldNameUpper(field.Name), field.Name)
		}
	}

	// Sensitive fields (tacplus#274): required, placeholders, entropy floor.
	if writeJavaSensitiveChecks(b, msg) {
		hasValidations = true
	}

	if !hasValidations {
		b.WriteString("// No validations defined\n")
	}

	b.WriteString("}\n")
	return nil
}

// writeIPAddrValidation writes IP address validation code (helper for writeMessageValidation)
func writeIPAddrValidation(b *strings.Builder, fieldName, getterName, ipType string, isRepeated bool) {
	fmt.Fprintf(b, "// Validate %s (assert_ipaddr_type: %s)\n", fieldName, ipType)

	var valExpr string
	if isRepeated {
		listGetter := getterName + "List"
		fmt.Fprintf(b, "for (String val : msg.%s()) {\n", listGetter)
		b.WriteString("if (!val.isEmpty()) {\n")
		valExpr = "val"
	} else {
		fmt.Fprintf(b, "if (!msg.%s().isEmpty()) {\n", getterName)
		valExpr = fmt.Sprintf("msg.%s()", getterName)
	}

	indent := ""
	if isRepeated {
		indent = ""
	}

	switch ipType {
	case "IP_ADDR_TYPE_IP_V4", "IP_ADDR_TYPE_IP_V6", "IP_ADDR_TYPE_IP_ANY":
		fmt.Fprintf(b, "%sValidation.validateIPAddress(%s, \"%s\", \"%s\");\n", indent, valExpr, ipType, fieldName)

	case "IP_ADDR_TYPE_NET_V4", "IP_ADDR_TYPE_NET_V6", "IP_ADDR_TYPE_NET_ANY":
		fmt.Fprintf(b, "%sValidation.validateCIDR(%s, \"%s\", \"%s\");\n", indent, valExpr, ipType, fieldName)

	case "IP_ADDR_TYPE_MASK_V4":
		fmt.Fprintf(b, "%stry {\n", indent)
		fmt.Fprintf(b, "%s int mask = Integer.parseInt(%s);\n", indent, valExpr)
		fmt.Fprintf(b, "%s if (mask < 0 || mask > 32) {\n", indent)
		fmt.Fprintf(b, "%s throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s must be a valid IPv4 mask (0-32), got: %%s\", %s));\n", indent, fieldName, valExpr)
		fmt.Fprintf(b, "%s }\n", indent)
		fmt.Fprintf(b, "%s} catch (NumberFormatException e) {\n", indent)
		fmt.Fprintf(b, "%s throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s must be a valid IPv4 mask (0-32), got: %%s\", %s));\n", indent, fieldName, valExpr)
		fmt.Fprintf(b, "%s}\n", indent)

	case "IP_ADDR_TYPE_MASK_V6":
		fmt.Fprintf(b, "%stry {\n", indent)
		fmt.Fprintf(b, "%s int mask = Integer.parseInt(%s);\n", indent, valExpr)
		fmt.Fprintf(b, "%s if (mask < 0 || mask > 128) {\n", indent)
		fmt.Fprintf(b, "%s throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s must be a valid IPv6 mask (0-128), got: %%s\", %s));\n", indent, fieldName, valExpr)
		fmt.Fprintf(b, "%s }\n", indent)
		fmt.Fprintf(b, "%s} catch (NumberFormatException e) {\n", indent)
		fmt.Fprintf(b, "%s throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s must be a valid IPv6 mask (0-128), got: %%s\", %s));\n", indent, fieldName, valExpr)
		fmt.Fprintf(b, "%s}\n", indent)

	case "IP_ADDR_TYPE_MASK_ANY":
		fmt.Fprintf(b, "%stry {\n", indent)
		fmt.Fprintf(b, "%s int mask = Integer.parseInt(%s);\n", indent, valExpr)
		fmt.Fprintf(b, "%s if (mask < 0 || mask > 128) {\n", indent)
		fmt.Fprintf(b, "%s throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s must be a valid IP mask (0-128), got: %%s\", %s));\n", indent, fieldName, valExpr)
		fmt.Fprintf(b, "%s }\n", indent)
		fmt.Fprintf(b, "%s} catch (NumberFormatException e) {\n", indent)
		fmt.Fprintf(b, "%s throw new ProtoException(ProtoException.INVALID_ARGUMENT,String.format(\"field %s must be a valid IP mask (0-128), got: %%s\", %s));\n", indent, fieldName, valExpr)
		fmt.Fprintf(b, "%s}\n", indent)
	}

	b.WriteString("}\n") // close if
	if isRepeated {
		b.WriteString("}\n") // close for
	}
}

// writeURLValidation writes URL validation code (helper for writeMessageValidation).
// Empty values are skipped — presence is assert_required's concern (matches Go/Rust).
func writeURLValidation(b *strings.Builder, fieldName, getterName, scheme string, isRepeated bool) {
	fmt.Fprintf(b, "// Validate %s (assert_url: %s)\n", fieldName, scheme)
	if isRepeated {
		listGetter := getterName + "List"
		fmt.Fprintf(b, "for (String val : msg.%s()) {\n", listGetter)
		b.WriteString("if (!val.isEmpty()) {\n")
		fmt.Fprintf(b, "Validation.validateUrl(val, \"%s\", \"%s\");\n", scheme, fieldName)
		b.WriteString("}\n")
		b.WriteString("}\n")
		return
	}

	fmt.Fprintf(b, "if (!msg.%s().isEmpty()) {\n", getterName)
	fmt.Fprintf(b, "Validation.validateUrl(msg.%s(), \"%s\", \"%s\");\n", getterName, scheme, fieldName)
	b.WriteString("}\n")
}

// writeFilePathValidation writes file path validation code (helper for writeMessageValidation).
// Empty values are skipped — presence is assert_required's concern (matches Go/Rust).
func writeFilePathValidation(b *strings.Builder, fieldName, getterName, pathType string, isRepeated bool) {
	fmt.Fprintf(b, "// Validate %s (assert_file_path: %s)\n", fieldName, pathType)
	if isRepeated {
		listGetter := getterName + "List"
		fmt.Fprintf(b, "for (String val : msg.%s()) {\n", listGetter)
		b.WriteString("if (!val.isEmpty()) {\n")
		fmt.Fprintf(b, "Validation.validateFilePath(val, \"%s\", \"%s\");\n", pathType, fieldName)
		b.WriteString("}\n")
		b.WriteString("}\n")
		return
	}

	fmt.Fprintf(b, "if (!msg.%s().isEmpty()) {\n", getterName)
	fmt.Fprintf(b, "Validation.validateFilePath(msg.%s(), \"%s\", \"%s\");\n", getterName, pathType, fieldName)
	b.WriteString("}\n")
}

// writeEncTypeValidation writes PEM key/certificate validation code (helper for
// writeMessageValidation). PEM normalization (raw or base64-wrapped input) happens
// inside Validation.validateEncType. Empty values are skipped (matches Go/Rust).
func writeEncTypeValidation(b *strings.Builder, fieldName, getterName, encType string, isRepeated bool) {
	fmt.Fprintf(b, "// Validate %s (assert_enc_type: %s)\n", fieldName, encType)
	if isRepeated {
		listGetter := getterName + "List"
		fmt.Fprintf(b, "for (String val : msg.%s()) {\n", listGetter)
		b.WriteString("if (!val.isEmpty()) {\n")
		fmt.Fprintf(b, "Validation.validateEncType(val, \"%s\", \"%s\");\n", encType, fieldName)
		b.WriteString("}\n")
		b.WriteString("}\n")
		return
	}

	fmt.Fprintf(b, "if (!msg.%s().isEmpty()) {\n", getterName)
	fmt.Fprintf(b, "Validation.validateEncType(msg.%s(), \"%s\", \"%s\");\n", getterName, encType, fieldName)
	b.WriteString("}\n")
}

// toJavaFieldName converts a proto field name to the lowerCamelCase name
// protobuf-java derives its accessors from. It mirrors protobuf's
// UnderscoresToCamelCase exactly — including the rule that a letter immediately
// following a digit is capitalized (so "requests_per_second_5m" becomes
// "requestsPerSecond5M", whose getter is getRequestsPerSecond5M). A naive
// split-on-underscore misses the digit boundary and emits getRequestsPerSecond5m,
// which protobuf never generates — that mismatch is a compile error in the
// generated Helpers (cannot find symbol).
func toJavaFieldName(s string) string {
	var b strings.Builder
	capNext := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z':
			if capNext {
				c -= 'a' - 'A'
			}
			b.WriteByte(c)
			capNext = false
		case c >= 'A' && c <= 'Z':
			b.WriteByte(c)
			capNext = false
		case c >= '0' && c <= '9':
			b.WriteByte(c)
			capNext = true // protobuf: a letter after a digit is capitalized
		default: // '_' or any separator
			capNext = true
		}
	}
	return b.String()
}

// protobufJavaReservedNames are the PascalCase field names protobuf-java
// suffixes with "_" because their accessors would collide with methods inherited
// from Object, MessageLite or MessageOrBuilder: a field `class` gets getClass_(),
// setClass_(), hasClass_(). Mirrors kForbiddenWordList in protoc's
// java/names.cc (checked against protoc 36.2).
var protobufJavaReservedNames = map[string]bool{
	"Class":                     true,
	"DefaultInstanceForType":    true,
	"ParserForType":             true,
	"SerializedSize":            true,
	"AllFields":                 true,
	"DescriptorForType":         true,
	"InitializationErrorString": true,
	"UnknownFields":             true,
	"CachedSize":                true,
}

// javaFieldNameUpper is toJavaFieldName with a capitalized first letter — the
// PascalCase stem protobuf-java uses to form get/set/has/add/put accessors
// (getFoo, setFoo, hasFoo), including its "_" suffix on reserved names. Use this
// (not strutil.ToCamelCase) for any generated reference to a protobuf accessor,
// so the digit-boundary and reserved-name rules are honored.
func javaFieldNameUpper(s string) string {
	n := toJavaFieldName(s)
	if n == "" {
		return n
	}
	n = strings.ToUpper(n[:1]) + n[1:]
	if protobufJavaReservedNames[n] {
		n += "_"
	}
	return n
}

// jmlSpecs returns the JML specs of a message's strict validator, one comment
// line each, or "" when it has none beyond msg != null. Each `ensures` states a
// bound the validator enforces, in the terms its code uses, so that OpenJML ESC
// (`tacplus verify`, #257) proves it from the method body: a validator that
// returns normally accepted only values within the declared bounds. ESC treats
// the protobuf getters as pure functions of the message (the spec stubs
// pkg/verification writes), so the proof holds for every value they can return.
// A bound is left out when no pure expression states it: a string's UTF-8 byte
// length (the validator measures String.getBytes, which allocates).
func jmlSpecs(msg model.Message) string {
	var specs []string
	for _, field := range msg.Fields {
		if field.IsOneOf {
			continue
		}
		getter := "msg.get" + javaFieldNameUpper(field.Name)
		guard := func(spec string) string {
			if field.IsOptional {
				return fmt.Sprintf("!msg.has%s() || (%s)", javaFieldNameUpper(field.Name), spec)
			}
			return spec
		}
		scalar := !field.IsRepeated && !field.IsMap
		for _, annotationName := range model.SortedAnnotationNames(field.Annotations) {
			annotationValue := field.Annotations[annotationName]
			switch annotationName {
			case "assert_required":
				if annotationValue.Type == model.AnnotationTypeBool && annotationValue.BoolValue && scalar && field.Type == "string" {
					specs = append(specs, "//@ ensures "+guard(fmt.Sprintf("!%s().isEmpty()", getter))+";")
				}

			case "assert_max_size":
				if annotationValue.Type != model.AnnotationTypeInt {
					break
				}
				switch {
				case field.IsMap:
					specs = append(specs, fmt.Sprintf("//@ ensures %sMap().size() <= %d;", getter, annotationValue.IntValue))
				case field.IsRepeated:
					specs = append(specs, fmt.Sprintf("//@ ensures %sCount() <= %d;", getter, annotationValue.IntValue))
				case field.Type == "bytes":
					specs = append(specs, "//@ ensures "+guard(fmt.Sprintf("%s().size() <= %d", getter, annotationValue.IntValue))+";")
				}

			case "assert_gt", "assert_ge", "assert_lt", "assert_le":
				if annotationValue.Type == model.AnnotationTypeInt && scalar {
					op := map[string]string{"assert_gt": ">", "assert_ge": ">=", "assert_lt": "<", "assert_le": "<="}[annotationName]
					if spec := jmlIntegerBound(getter+"()", field.Type, op, annotationValue.IntValue); spec != "" {
						specs = append(specs, "//@ ensures "+guard(spec)+";")
					}
				}

			case "assert_enum_defined":
				if field.IsEnum && scalar {
					specs = append(specs, "//@ ensures "+guard(fmt.Sprintf("%sValue() != 0", getter))+";")
				}

			case "assert_numeric":
				if c := annotationValue.NumericConstraint; c != nil && scalar {
					if spec := jmlNumericConstraint(getter+"()", field.Type, c); spec != "" {
						specs = append(specs, "//@ ensures "+guard(spec)+";")
					}
				}

			case "assert_net_port":
				if annotationValue.Type == model.AnnotationTypeBool && annotationValue.BoolValue && scalar {
					lo := jmlIntegerBound(getter+"()", field.Type, ">=", 0)
					hi := jmlIntegerBound(getter+"()", field.Type, "<=", 65535)
					if lo != "" && hi != "" {
						specs = append(specs, "//@ ensures "+guard(lo+" && "+hi)+";")
					}
				}

			case "assert_invariant":
				// The proto's expression, not Java: kept as a comment, not a
				// JML clause OpenJML would have to resolve.
				if annotationValue.Type == model.AnnotationTypeString && annotationValue.StringValue != "" {
					specs = append(specs, fmt.Sprintf("// invariant (%s): %s", field.Name, annotationValue.StringValue))
				}
			}
		}
	}
	if len(specs) == 0 {
		return ""
	}
	return "//@ requires msg != null;\n" + strings.Join(specs, "\n") + "\n"
}

// jmlNumericConstraint states an assert_numeric constraint on value, a getter
// call of a protobuf integer type, in the comparisons the validator makes; ""
// for a type that is not an integer.
func jmlNumericConstraint(value, protoType string, c *model.NumericConstraint) string {
	if jmlIntegerBound(value, protoType, "==", 0) == "" {
		return ""
	}
	// v is the value as the validator's long holds it; lit renders a bound.
	v, lit := value, func(n int64) string { return fmt.Sprintf("%dL", n) }
	switch protoType {
	case "int32", "sint32", "sfixed32":
		lit = func(n int64) string { return fmt.Sprintf("%d", n) }
	case "uint32", "fixed32":
		v = "Integer.toUnsignedLong(" + value + ")"
	}
	var parts []string
	for _, bound := range []struct {
		op string
		n  *int64
	}{{">", c.Gt}, {">=", c.Ge}, {"<", c.Lt}, {"<=", c.Le}} {
		if bound.n != nil {
			parts = append(parts, jmlIntegerBound(value, protoType, bound.op, *bound.n))
		}
	}
	if c.Eq != nil {
		parts = append(parts, v+" == "+lit(*c.Eq))
	}
	if c.Ne != nil {
		parts = append(parts, v+" != "+lit(*c.Ne))
	}
	if len(c.In) > 0 {
		terms := make([]string, len(c.In))
		for i, n := range c.In {
			terms[i] = v + " == " + lit(n)
		}
		in := strings.Join(terms, " || ")
		if len(c.In) > 1 && (len(parts) > 0 || len(c.NotIn) > 0 || c.MultipleOf != nil) {
			in = "(" + in + ")"
		}
		parts = append(parts, in)
	}
	for _, n := range c.NotIn {
		parts = append(parts, v+" != "+lit(n))
	}
	if c.MultipleOf != nil {
		if protoType == "uint64" || protoType == "fixed64" {
			// Long.remainderUnsigned has no ESC spec: left out.
		} else {
			parts = append(parts, fmt.Sprintf("%s %% %dL == 0L", v, *c.MultipleOf))
		}
	}
	return strings.Join(parts, " && ")
}

// javaBoundViolated is the condition under which value, a getter call of the
// protobuf type protoType, breaks `value op bound`: signed, the plain Java
// comparison that does. Java holds a uint32 or uint64 in a signed int or long,
// where a plain comparison reads one from 2^31 (2^63) up as negative and lets
// it pass an upper bound; for those types it is the negation of the bound as
// jmlIntegerBound states it, ordered as unsigned like Go and Rust do (ESC
// found it on uint32 fields bounded by assert_le alone, #1169).
func javaBoundViolated(value, protoType, op string, bound int64, signed string) string {
	switch protoType {
	case "uint32", "fixed32", "uint64", "fixed64":
		if spec := jmlIntegerBound(value, protoType, op, bound); spec != "" {
			return "!(" + spec + ")"
		}
	}
	return signed
}

// jmlIntegerBound states `value op bound` for a protobuf integer type, in the
// comparison the validator makes: a uint32 or uint64 is held in a signed int or
// long and ordered as unsigned. "" for a type that is not an integer.
func jmlIntegerBound(value, protoType, op string, bound int64) string {
	switch protoType {
	case "int32", "sint32", "sfixed32":
		return fmt.Sprintf("%s %s %d", value, op, bound)
	case "int64", "sint64", "sfixed64":
		return fmt.Sprintf("%s %s %dL", value, op, bound)
	case "uint32", "fixed32":
		return fmt.Sprintf("Integer.toUnsignedLong(%s) %s %dL", value, op, bound)
	case "uint64", "fixed64":
		// A long holding a uint64 is negative from 2^63 up, above every
		// non-negative bound. Split on the sign, which ESC reads; it has no
		// spec of Long.compareUnsigned. A negative bound (2^63 and up) is left out.
		if bound < 0 {
			return ""
		}
		switch op {
		case ">", ">=":
			return fmt.Sprintf("(%s < 0 || %s %s %dL)", value, value, op, bound)
		case "<", "<=":
			return fmt.Sprintf("(%s >= 0 && %s %s %dL)", value, value, op, bound)
		}
		return fmt.Sprintf("%s %s %dL", value, op, bound)
	}
	return ""
}
