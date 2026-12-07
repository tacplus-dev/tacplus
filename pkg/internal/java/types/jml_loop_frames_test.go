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

// jmlFrameBefore returns the loop_assigns frame written before the loop whose
// header contains header, or "" when there is none.
func jmlFrameBefore(t *testing.T, code, header string) string {
	t.Helper()
	m := regexp.MustCompile(`//@ loop_assigns ([^;]*);\n[^\n]*` + regexp.QuoteMeta(header)).FindStringSubmatch(code)
	if m == nil {
		t.Fatalf("no framed loop %q in:\n%s", header, code)
	}
	return m[1]
}

// renderFramed renders one file's messages as writeValidation does: the frames
// of the file's validators first, then each message's validators.
func renderFramed(t *testing.T, msgs []model.Message, crossHelpers map[string]string) string {
	t.Helper()
	assignsNothing, err := jmlAssignsNothing(msgs, "Outer", crossHelpers)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, msg := range msgs {
		if err := writeFramedMessageValidation(&b, msg, "Outer", crossHelpers, assignsNothing); err != nil {
			t.Fatal(err)
		}
	}
	return b.String()
}

func maxSize(n int64) map[string]model.AnnotationValue {
	return map[string]model.AnnotationValue{"assert_max_size": {Type: model.AnnotationTypeInt, IntValue: n}}
}

// registrableDomain is (spec.assert_registrable_domain), whose helper is the
// one Validation leaves unframed: it loads the public suffix table on first use.
var registrableDomain = map[string]model.AnnotationValue{"assert_registrable_domain": {Type: model.AnnotationTypeBool, BoolValue: true}}

// Each loop of a specified validator is framed by what its body assigns
// (#1169): \nothing where it reads elements or calls a validator or helper
// specified `assignable \nothing`, \everything where it calls code of an
// unknown frame (a Validation helper that is not specified, another package's
// validator the file does not know framed). With \everything, ESC forgets the
// message's collections, and a size bound checked before the loop no longer
// proves.
func TestJavaJmlLoopFramesFollowTheBody(t *testing.T) {
	child := model.Message{Name: "Child", Fields: []model.Field{
		{Name: "labels", Type: "map", IsMap: true, IsRepeated: true, MapKeyType: "string", MapValueType: "string", Annotations: maxSize(4)},
		{Name: "trace_id", Type: "string", Number: 200},
	}}
	bare := model.Message{Name: "Bare", Fields: []model.Field{{Name: "note", Type: "string"}}}
	parent := model.Message{Name: "Parent", Fields: []model.Field{
		{Name: "tags", Type: "string", IsRepeated: true, Annotations: maxSize(3)},
		{Name: "kids", Type: "Child", IsMessage: true, IsRepeated: true},
		{Name: "bare", Type: "Bare", IsMessage: true, IsRepeated: true},
		{Name: "far", Type: "Far", TypePackage: "other", IsMessage: true, IsRepeated: true},
		{Name: "links", Type: "string", IsRepeated: true, Annotations: map[string]model.AnnotationValue{
			"assert_url": {Type: model.AnnotationTypeEnum, EnumValue: "URL_SCHEME_HTTPS"},
		}},
		{Name: "domains", Type: "string", IsRepeated: true, Annotations: registrableDomain},
	}}
	got := renderFramed(t, []model.Message{child, bare, parent}, map[string]string{"other": "p.other.Helpers"})

	// Child reads its map and calls Validation.validateTraceId, which is
	// specified `assignable \nothing`: it assigns nothing, and says so.
	if !strings.Contains(got, "//@ ensures msg.getLabelsMap().size() <= 4;\n//@ assignable \\nothing;\npublic static void validateChildDepth(") {
		t.Errorf("Child's validator is not specified assignable \\nothing:\n%s", got)
	}
	if strings.Count(got, "//@ assignable \\nothing;\npublic static void validateChild") != 2 {
		t.Errorf("want the frame on Child's validator and its public wrapper:\n%s", got)
	}
	for header, want := range map[string]string{
		"for (String key : msg.getLabelsMap().keySet())": `\nothing`,
		"for (String val : msg.getLabelsMap().values())": `\nothing`,
		"for (String val : msg.getTagsList())":           `\nothing`,
		"validateChildDepth":                             `\nothing`,
		"validateBareDepth":                              `\nothing`,
		"p.other.Helpers.validateFarDepth":               `\everything`,
		"Validation.validateUrl":                         `\nothing`,
		"Validation.validateRegistrableDomain":           `\everything`,
	} {
		code := got
		if !strings.HasPrefix(header, "for (") {
			// The loop of Parent's validator whose body makes the call: its
			// header precedes the call.
			start := strings.Index(got, "public static void validateParentDepth(")
			i := strings.Index(got[start:], header+"(")
			if i < 0 {
				t.Fatalf("no call %s in:\n%s", header, got)
			}
			code = got[:start+i]
			header = code[strings.LastIndex(code, "\nfor (")+1:]
			header = header[:strings.Index(header, "\n")]
		}
		if frame := jmlFrameBefore(t, code, header); frame != want {
			t.Errorf("loop %q: loop_assigns %s, want %s", header, frame, want)
		}
	}
	// Parent calls code of unknown frames: no assignable clause, which ESC
	// would refuse. Bare has no bounds: it gets the frame-only spec.
	if i := strings.Index(got, "public static void validateParentDepth("); i < 0 || strings.HasSuffix(got[:i], "//@ assignable \\nothing;\n") {
		t.Errorf("validateParentDepth: want no assignable clause:\n%s", got)
	}
	if !strings.Contains(got, "//@ requires msg != null;\n//@ assignable \\nothing;\npublic static void validateBareDepth(Outer") {
		t.Errorf("validateBareDepth: want the frame-only spec:\n%s", got)
	}
	if strings.Contains(got[strings.Index(got, "validateParentAtRest("):], "//@") {
		t.Errorf("the at-rest validators carry no JML:\n%s", got)
	}
}

// Validators that call each other stay framed: the set is the greatest one, and
// ESC proves each frame assuming the others'.
func TestJavaJmlAssignsNothingHoldsAcrossRecursion(t *testing.T) {
	node := model.Message{Name: "Node", Fields: []model.Field{
		{Name: "children", Type: "Node", IsMessage: true, IsRepeated: true, Annotations: maxSize(8)},
	}}
	got := renderFramed(t, []model.Message{node}, nil)
	if !strings.Contains(got, "//@ assignable \\nothing;\npublic static void validateNodeDepth(") {
		t.Errorf("a recursive validator lost its frame:\n%s", got)
	}
	if frame := jmlFrameBefore(t, got, "for (int i = 0; i < msg.getChildrenCount(); i++)"); frame != `\nothing` {
		t.Errorf("loop over the recursive validator: loop_assigns %s, want \\nothing", frame)
	}

	// The same message calling an unframed helper takes the cycle down with it.
	node.Fields = append(node.Fields, model.Field{Name: "home", Type: "string", Annotations: registrableDomain})
	got = renderFramed(t, []model.Message{node}, nil)
	if strings.Contains(got, "assignable") {
		t.Errorf("a validator calling Validation.validateRegistrableDomain is specified assignable:\n%s", got)
	}
	if frame := jmlFrameBefore(t, got, "for (int i = 0; i < msg.getChildrenCount(); i++)"); frame != `\everything` {
		t.Errorf("loop over an unframed validator: loop_assigns %s, want \\everything", frame)
	}
}

// A loop that assigns locals declared before it names them: ESC refuses a
// frame without them. Locals it declares itself, and its own index, are not
// named.
func TestJavaJmlLoopFrameNamesTheLocalsItAssigns(t *testing.T) {
	code := "int n = 0;\nlong total = 0L;\nfor (int i = 0; i < msg.getXCount(); i++) {\nString v = msg.getX(i);\nn++;\ntotal += v.length();\nv = \"n = 1;\";\n}\nfor (String v : msg.getXList()) {\nif (v.isEmpty()) {\nthrow new ProtoException(1, \"x\");\n}\n}\n"
	got := withJmlLoopFrames(code, nil)
	if frame := jmlFrameBefore(t, got, "for (int i = 0;"); frame != "n, total" {
		t.Errorf("loop_assigns %s, want n, total:\n%s", frame, got)
	}
	if frame := jmlFrameBefore(t, got, "for (String v :"); frame != `\nothing` {
		t.Errorf("loop_assigns %s, want \\nothing:\n%s", frame, got)
	}
}

// The shared helpers the generator counts as framed are specified so in
// Validation.java, where ESC proves the spec, with a frame on each loop of
// validateTraceId.
func TestJavaValidationAssignsNothingIsSpecified(t *testing.T) {
	dir := t.TempDir()
	if err := generateValidators(dir, &tactype.Config{JavaPackageBase: "com.example"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "src", "main", "java", "com", "example", "utils", "Validation.java"))
	if err != nil {
		t.Fatal(err)
	}
	code := string(data)
	specified := map[string]bool{} // Validation's methods specified assignable \nothing
	for _, m := range regexp.MustCompile(`    //@ assignable \\nothing;\n(?:    //@ skipesc\n)?    (?:public|private) static [\w\[\]]+ (\w+)\(`).FindAllStringSubmatch(code, -1) {
		specified[m[1]] = true
	}
	for name := range javaValidationAssignsNothing {
		if !specified[strings.TrimPrefix(name, "Validation.")] {
			t.Errorf("%s is counted as assigning nothing, but not specified so", name)
		}
	}
	// The others specified so are the helpers' private helpers, which ESC
	// proves too, and the JDK assumptions.
	for _, name := range []string{"normalizePemData", "padBase64"} {
		if !specified[name] {
			t.Errorf("%s, which validateEncType calls, is not specified assignable \\nothing", name)
		}
	}
	if n, want := strings.Count(code, "//@ assignable"), len(specified); n != want {
		t.Errorf("%d assignable clauses, %d of them on methods", n, want)
	}
	var b strings.Builder
	writeJavaTraceIDValidator(&b)
	lines := strings.Split(b.String(), "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "for (") && !strings.Contains(lines[i-1], "//@ loop_assigns ") {
			t.Errorf("loop %q has no frame", strings.TrimSpace(line))
		}
	}
}

// A map of messages is validated over its values (#1169): OpenJML's Map.get
// may return null, which the nested validator's `requires msg != null`
// refuses, while the values of a protobuf map are never null.
func TestJavaMapMessageValuesAreValidatedOverValues(t *testing.T) {
	tier := model.Message{Name: "Tier", Fields: []model.Field{{Name: "names", Type: "string", IsRepeated: true, Annotations: maxSize(2)}}}
	shop := model.Message{Name: "Shop", Fields: []model.Field{
		{Name: "tiers", Type: "map", IsMap: true, IsRepeated: true, MapKeyType: "string", MapValueType: "Tier", MapValueIsMessage: true, Annotations: maxSize(5)},
	}}
	got := renderFramed(t, []model.Message{tier, shop}, nil)
	if !strings.Contains(got, "//@ loop_assigns \\nothing;\nfor (var val : msg.getTiersMap().values()) {\nvalidateTierDepth(val, depth + 1);\n}") {
		t.Errorf("want the map's values validated in a framed loop:\n%s", got)
	}
	if !strings.Contains(got, "for (var val : msg.getTiersMap().values()) {\nvalidateTierAtRestDepth(val, depth + 1);\n}") {
		t.Errorf("want the at-rest validator over the values too:\n%s", got)
	}
	if strings.Contains(got, ".get(key)") {
		t.Errorf("a map value is still read with get(key):\n%s", got)
	}
}
