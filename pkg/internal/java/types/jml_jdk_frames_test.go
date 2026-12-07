// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
)

// generatedValidation is Validation.java as generateValidators writes it.
func generatedValidation(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := generateValidators(dir, &tactype.Config{JavaPackageBase: "com.example"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "src", "main", "java", "com", "example", "utils", "Validation.java"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The JDK calls whose frame OpenJML does not know sit each alone in a method
// ESC assumes (skipesc), and those are exactly javaJdkAssumptions, each listed
// in Validation.java's header with why it holds (#1169). No other Validation
// method makes such a call itself: it calls the assumption.
func TestJavaJdkAssumptionsAreListedAndAlone(t *testing.T) {
	code := generatedValidation(t)
	var skipped []string
	for _, m := range regexp.MustCompile(`    //@ assignable \\nothing;\n    //@ skipesc\n    (?:public|private) static [\w\[\]]+ (\w+)\(`).FindAllStringSubmatch(code, -1) {
		skipped = append(skipped, m[1])
	}
	body := code[strings.Index(code, "public final class Validation"):]
	if n := strings.Count(body, "skipesc"); n != len(skipped) {
		t.Errorf("%d skipesc in Validation.java, %d of them on an assumption specified assignable \\nothing", n, len(skipped))
	}
	var want []string
	header := code[:strings.Index(code, "public final class Validation")]
	for _, a := range javaJdkAssumptions {
		want = append(want, a.Name)
		if !strings.Contains(header, " *   "+a.Name+": "+a.JDK+". Holds because "+a.Why+".\n") {
			t.Errorf("Validation.java's header does not list %s", a.Name)
		}
		// One statement: the JDK call it stands for.
		if body := strings.TrimSpace(a.Code[strings.Index(a.Code, "{")+1 : strings.LastIndex(a.Code, "}")]); strings.Count(body, ";") != 1 || !strings.HasPrefix(body, "return ") {
			t.Errorf("%s does more than the JDK call: %q", a.Name, body)
		}
	}
	if strings.Join(skipped, ",") != strings.Join(want, ",") {
		t.Errorf("skipesc methods %v, want javaJdkAssumptions %v", skipped, want)
	}

	// Outside the assumptions, Validation makes none of their JDK calls.
	rest := body
	for _, a := range javaJdkAssumptions {
		rest = strings.Replace(rest, a.Code, "", 1)
	}
	rest = regexp.MustCompile(`(?m)^\s*//.*\n`).ReplaceAllString(rest, "") // the comments name them
	for _, call := range []string{".matcher(", "InetAddress.getByName(", "Base64.get", "Paths.get(", "System.currentTimeMillis("} {
		if strings.Contains(rest, call) {
			t.Errorf("Validation.java calls %s outside its JDK assumptions", call)
		}
	}
}

// A message's validators frame by the whole build (#1169): a call to another
// package's validator is framed when that validator is, and not when it calls
// code of an unknown frame, here Validation.validateRegistrableDomain.
func TestJavaJmlFrameIndexFramesAcrossPackages(t *testing.T) {
	config := &tactype.Config{JavaPackageBase: "p"}
	far := model.ProtoFile{Package: "other", RelPath: "sys/other.proto", Messages: []model.Message{
		{Name: "Far", Fields: []model.Field{{Name: "note", Type: "string"}}},
		{Name: "Domain", Fields: []model.Field{{Name: "name", Type: "string", Annotations: registrableDomain}}},
	}}
	near := model.ProtoFile{Package: "near", RelPath: "sys/near.proto",
		Imports: []model.Import{{Path: "sys/other.proto", Package: "other"}},
		Messages: []model.Message{
			{Name: "Holder", Fields: []model.Field{
				{Name: "fars", Type: "Far", TypePackage: "other", IsMessage: true, IsRepeated: true, Annotations: maxSize(3)},
			}},
			{Name: "Site", Fields: []model.Field{
				{Name: "domain", Type: "Domain", TypePackage: "other", IsMessage: true},
			}},
		}}
	frames, err := newJmlFrameIndex([]model.ProtoFile{far, near}, config)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]bool{
		"other.validateFarDepth":    true,
		"other.validateDomainDepth": false,
		"near.validateHolderDepth":  true,
		"near.validateSiteDepth":    false,
	} {
		if frames[key] != want {
			t.Errorf("%s framed: %v, want %v", key, frames[key], want)
		}
	}

	var b strings.Builder
	if err := writeValidation(&b, near, "Near", config, frames); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	if !strings.Contains(got, "//@ ensures msg.getFarsCount() <= 3;\n//@ assignable \\nothing;\npublic static void validateHolderDepth(") {
		t.Errorf("Holder, calling a framed validator of another package, is not framed:\n%s", got)
	}
	if frame := jmlFrameBefore(t, got, "for (int i = 0; i < msg.getFarsCount(); i++)"); frame != `\nothing` {
		t.Errorf("loop over p.sys.other.Helpers.validateFarDepth: loop_assigns %s, want \\nothing", frame)
	}
	if i := strings.Index(got, "public static void validateSiteDepth("); i < 0 || strings.Contains(got[:i][strings.LastIndex(got[:i], "}\n"):], "//@") {
		t.Errorf("Site calls an unframed validator and has no bounds: want no spec:\n%s", got)
	}

	// Without the index, a file frames another package's validator as unknown.
	b.Reset()
	if err := writeValidation(&b, near, "Near", config, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "assignable \\nothing;\npublic static void validateHolderDepth(") {
		t.Errorf("Holder framed without the build's index:\n%s", b.String())
	}
}

// A call to another method of the Helpers class (the sensitive fields'
// verdict) has no spec: it is unframed, while a method of a value (a getter's
// result, a JDK string) and a statement are not calls of unknown frame.
func TestJavaJmlUnframedCallsReadsBareCalls(t *testing.T) {
	code := "if (msg.getName().getBytes(java.nio.charset.StandardCharsets.UTF_8).length > 3) {\n" +
		"throw new ProtoException(1, String.format(\"x %d\", msg.getName().length()));\n}\n" +
		"switch (tacplusSensitiveVerdict(msg.getSecret(), false, 64L)) {\ndefault:\nbreak;\n}\n" +
		"long now = Validation.nowEpochSeconds();\nValidation.validateEmail(msg.getMail(), \"mail\");\n"
	if got := strings.Join(jmlUnframedCalls(code, nil), ","); got != "tacplusSensitiveVerdict" {
		t.Errorf("unframed calls %q, want tacplusSensitiveVerdict alone", got)
	}
}

// A uint32 or uint64 bound is ordered unsigned, as the JML spec states it and
// Go and Rust check it (#1169): Java holds the value in a signed int or long,
// where 4294967295 reads as -1 and passed `assert_le: 65535`.
func TestJavaUnsignedBoundsAreOrderedUnsigned(t *testing.T) {
	le := func(n int64) map[string]model.AnnotationValue {
		return map[string]model.AnnotationValue{"assert_le": {Type: model.AnnotationTypeInt, IntValue: n}}
	}
	ge := int64(1)
	leN := int64(100)
	msg := model.Message{Name: "Port", Fields: []model.Field{
		{Name: "port", Type: "uint32", Annotations: le(65535)},
		{Name: "big", Type: "uint64", Annotations: le(1000)},
		{Name: "signed", Type: "int32", Annotations: le(9)},
		{Name: "count", Type: "uint32", Annotations: map[string]model.AnnotationValue{"assert_numeric": {Type: model.AnnotationTypeNumericConstraint, NumericConstraint: &model.NumericConstraint{Ge: &ge, Le: &leN}}}},
		{Name: "total", Type: "fixed64", Annotations: map[string]model.AnnotationValue{"assert_numeric": {Type: model.AnnotationTypeNumericConstraint, NumericConstraint: &model.NumericConstraint{Le: &leN}}}},
	}}
	var b strings.Builder
	if err := writeMessageValidation(&b, msg, "Outer", nil); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	for _, want := range []string{
		"if (!(Integer.toUnsignedLong(msg.getPort()) <= 65535L)) {\n",
		"if (!((msg.getBig() >= 0 && msg.getBig() <= 1000L))) {\n",
		"if (msg.getSigned() > 9) {\n",
		"long val = Integer.toUnsignedLong(msg.getCount());\nif (val < 1L) {\n",
		"if (!((val >= 0 && val <= 100L))) {\n",
		"//@ ensures Integer.toUnsignedLong(msg.getPort()) <= 65535L;\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("validator lacks %q:\n%s", want, got)
		}
	}
}

// A validator with no bound to prove still states its frame when its code
// calls only framed code, so that ESC proves it and its callers rely on it
// (#1169); the epoch_expiration clock is read through Validation's assumption.
func TestJavaJmlFrameOnlySpec(t *testing.T) {
	msg := model.Message{Name: "Lease", Fields: []model.Field{
		{Name: "expires", Type: "int64", Annotations: map[string]model.AnnotationValue{"epoch_expiration": {Type: model.AnnotationTypeBool, BoolValue: true}}},
	}}
	var b strings.Builder
	if err := writeMessageValidation(&b, msg, "Outer", nil); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	if !strings.Contains(got, "//@ requires msg != null;\n//@ assignable \\nothing;\npublic static void validateLeaseDepth(") {
		t.Errorf("want the frame-only spec:\n%s", got)
	}
	if !strings.Contains(got, "long now = Validation.nowEpochSeconds();\n") || strings.Contains(got, "System.currentTimeMillis") {
		t.Errorf("want the clock read through Validation.nowEpochSeconds:\n%s", got)
	}
}

// A framed validator with more checks after its field annotations than
// jmlCheckPartBlocks runs them in parts of its own, each a harness ESC proves
// (#1169): the same checks in the same order as the at-rest validator, which
// is not split, and the ensures clauses on the validator itself.
func TestJavaJmlCheckPartsKeepTheOrder(t *testing.T) {
	msg := model.Message{Name: "Wide", Fields: []model.Field{
		{Name: "port", Type: "int32", Annotations: map[string]model.AnnotationValue{"assert_le": {Type: model.AnnotationTypeInt, IntValue: 9}}},
	}}
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		msg.Fields = append(msg.Fields, model.Field{Name: name, Type: "string", IsRepeated: true})
	}
	var b strings.Builder
	if err := writeMessageValidation(&b, msg, "Outer", nil); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	if strings.Contains(got, strings.TrimSpace(jmlChecksMark)) {
		t.Errorf("the checks mark is left in the source:\n%s", got)
	}
	if !strings.Contains(got, "//@ ensures msg.getPort() <= 9;\n//@ assignable \\nothing;\npublic static void validateWideDepth(") {
		t.Errorf("the validator lost its ensures:\n%s", got)
	}
	parts := regexp.MustCompile(`//@ requires msg != null;\n//@ assignable \\nothing;\npublic static void (validateWideDepthPart\d+)\(Outer\.Wide msg, int depth\)`).FindAllStringSubmatch(got, -1)
	if len(parts) < 2 {
		t.Fatalf("want the checks in specified parts:\n%s", got)
	}

	// The checks in the order they run: the validator's, each part's where
	// it is called.
	body := func(name string) string {
		i := strings.Index(got, "public static void "+name+"(")
		return got[i : i+strings.Index(got[i:], "\n}\n")]
	}
	var run []string
	for _, line := range strings.Split(body("validateWideDepth"), "\n") {
		if m := regexp.MustCompile(`^(validateWideDepthPart\d+)\(msg, depth\);$`).FindStringSubmatch(line); m != nil {
			run = append(run, regexp.MustCompile(`// Validate .*`).FindAllString(body(m[1]), -1)...)
		} else if strings.HasPrefix(line, "// Validate ") && line != "// Validate the rest, in order" {
			run = append(run, line)
		}
	}
	want := regexp.MustCompile(`// Validate .*`).FindAllString(body("validateWideAtRestDepth"), -1)
	if strings.Join(run, "\n") != strings.Join(want, "\n") {
		t.Errorf("checks run in parts:\n%s\nwant the at-rest validator's order:\n%s", strings.Join(run, "\n"), strings.Join(want, "\n"))
	}
	for _, p := range parts {
		if blocks := strings.Count(body(p[1]), "\n// Validate "); blocks > jmlCheckPartBlocks {
			t.Errorf("%s has %d checks, want at most %d", p[1], blocks, jmlCheckPartBlocks)
		}
	}
}

// A HelpersPart calling a validator a later part declares names that part
// (#1169): ESC does not read the spec of a method reached through `import
// static Helpers.*`. Calls into its superclass parts, and declarations, stay.
func TestQualifyForwardValidatorCalls(t *testing.T) {
	parts := []string{
		"    public static void validateA(X msg) throws E {\n        validateADepth(msg, 0);\n        validateCDepth(msg, 0);\n        // validateADepth(msg, 0);\n    }\n",
		"    public static void validateADepth(X msg, int depth) throws E {\n        validateCDepth(msg, depth);\n        other.validateADepth(msg, depth);\n    }\n",
		"    public static void validateCDepth(X msg, int depth) throws E {\n        validateADepth(msg, depth);\n    }\n",
	}
	got := qualifyForwardValidatorCalls(parts)
	for i, want := range []string{
		"    public static void validateA(X msg) throws E {\n        HelpersPart2.validateADepth(msg, 0);\n        HelpersPart3.validateCDepth(msg, 0);\n        // validateADepth(msg, 0);\n    }\n",
		"    public static void validateADepth(X msg, int depth) throws E {\n        HelpersPart3.validateCDepth(msg, depth);\n        other.validateADepth(msg, depth);\n    }\n",
		parts[2],
	} {
		if got[i] != want {
			t.Errorf("part %d:\n%s\nwant:\n%s", i+1, got[i], want)
		}
	}
}
