// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package verification

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const helpersSource = `package com.example.ks.model.types.services.kitchensink;
import java.util.*;
import com.example.ks.model.types.sys.errors.ProtoException;

public class Helpers {
    //@ requires msg != null;
    //@ ensures msg.getPort() >= 0 && msg.getPort() <= 65535;
    //@ ensures (msg.getLeThousand() >= 0 && msg.getLeThousand() <= 1000L);
    public static void validateBounds(Kitchensink.Bounds msg) throws ProtoException {
        validateBoundsDepth(msg, 0);
    }
    //@ requires msg != null;
    //@ ensures msg.getPort() >= 0 && msg.getPort() <= 65535;
    //@ ensures (msg.getLeThousand() >= 0 && msg.getLeThousand() <= 1000L);
    public static void validateBoundsDepth(Kitchensink.Bounds msg, int depth) throws ProtoException {
    }
    public static void validateBoundsAtRest(Kitchensink.Bounds msg) throws ProtoException {
    }
}
`

func TestParseJmlSourceReadsTheSpecifiedValidators(t *testing.T) {
	src, ok := parseJmlSource("Helpers.java", helpersSource)
	if !ok {
		t.Fatal("no validator with JML specs found")
	}
	if src.Package != "com.example.ks.model.types.services.kitchensink" {
		t.Errorf("package = %q", src.Package)
	}
	if src.ProtoException != "com.example.ks.model.types.sys.errors.ProtoException" {
		t.Errorf("ProtoException = %q", src.ProtoException)
	}
	var names []string
	for _, m := range src.Methods {
		names = append(names, m.Name+"("+m.Param+")")
	}
	if got, want := strings.Join(names, " "), "validateBounds(Kitchensink.Bounds) validateBoundsDepth(Kitchensink.Bounds)"; got != want {
		t.Errorf("methods = %q, want %q (the at-rest validator has no specs)", got, want)
	}
	if got := src.Methods[1].Clauses; len(got) != 3 || got[0] != "requires msg != null" || got[2] != "ensures (msg.getLeThousand() >= 0 && msg.getLeThousand() <= 1000L)" {
		t.Errorf("clauses = %q", got)
	}
}

func TestParseJavapReadsDeclarationAndMembers(t *testing.T) {
	out := `Compiled from "Kitchensink.java"
public final class com.example.Kitchensink$Sizes extends com.google.protobuf.GeneratedMessage implements com.example.Kitchensink$SizesOrBuilder {
  public static final int NAME_FIELD_NUMBER;
  public java.lang.String getName();
  public int getTagsCount();
  public java.lang.String getTags(int);
  public java.util.Map<java.lang.String, java.lang.String> getLabelsMap();
  public static com.example.Kitchensink$Sizes getDefaultInstance();
}
`
	header, members, err := parseJavap(out, "com.example.Kitchensink$Sizes")
	if err != nil {
		t.Fatal(err)
	}
	if want := "public final class Sizes extends com.google.protobuf.GeneratedMessage implements com.example.Kitchensink.SizesOrBuilder"; header != want {
		t.Errorf("header = %q, want %q", header, want)
	}
	got := map[string]javapMember{}
	for _, m := range members {
		got[m.Name] = m
	}
	if m := got["getLabelsMap"]; m.Return != "java.util.Map<java.lang.String, java.lang.String>" || m.Params != "" {
		t.Errorf("getLabelsMap = %+v", m)
	}
	if m := got["getTags"]; m.Params != "int" {
		t.Errorf("getTags = %+v", m)
	}
	if m := got["getDefaultInstance"]; !m.Static || m.Return != "com.example.Kitchensink.Sizes" {
		t.Errorf("getDefaultInstance = %+v", m)
	}

	_, ctors, err := parseJavap(`public class com.example.errors.ProtoException extends java.lang.RuntimeException {
  public static final int INVALID_ARGUMENT;
  public com.example.errors.ProtoException(java.lang.String);
  public com.example.errors.ProtoException(int, java.lang.String);
}
`, "com.example.errors.ProtoException")
	if err != nil {
		t.Fatal(err)
	}
	var decls []string
	for _, m := range ctors {
		if m.Constructor {
			decls = append(decls, m.declare("/*@ pure @*/", m.Params))
		}
	}
	if want := "public /*@ pure @*/ ProtoException(int, java.lang.String);\n"; len(decls) != 2 || decls[1] != want {
		t.Errorf("constructors = %q, want the second %q", decls, want)
	}
}

func TestParseOpenJmlOutputGivesEachValidatorItsVerdict(t *testing.T) {
	src, _ := parseJmlSource("/m/Helpers.java", helpersSource)
	output := `Proving methods in com.example.ks.model.types.services.kitchensink.Helpers
Starting proof of com.example.ks.model.types.services.kitchensink.Helpers.validateBounds(com.example.ks.model.types.services.kitchensink.Kitchensink.Bounds) with prover z3_4_7
Completed proof of com.example.ks.model.types.services.kitchensink.Helpers.validateBounds(com.example.ks.model.types.services.kitchensink.Kitchensink.Bounds) with prover z3_4_7 - no warnings [3.10 secs]
Starting proof of com.example.ks.model.types.services.kitchensink.Helpers.validateBoundsDepth(com.example.ks.model.types.services.kitchensink.Kitchensink.Bounds,int) with prover z3_4_7
/m/Helpers.java:15: verify: The prover cannot establish an assertion (Postcondition: /m/Helpers.java:14:) in method validateBoundsDepth
/m/Helpers.java:14: verify: Associated declaration: /m/Helpers.java:15:
Completed proof of com.example.ks.model.types.services.kitchensink.Helpers.validateBoundsDepth(com.example.ks.model.types.services.kitchensink.Kitchensink.Bounds,int) with prover z3_4_7 - with warnings [9.80 secs]
`
	hs := parseOpenJmlOutput(output, src)
	if len(hs) != 2 {
		t.Fatalf("harnesses = %d, want 2", len(hs))
	}
	if hs[0].HarnessName != "com.example.ks.model.types.services.kitchensink.Helpers.validateBounds" || hs[0].Status != "verified" {
		t.Errorf("validateBounds = %s %s %q", hs[0].HarnessName, hs[0].Status, hs[0].Detail)
	}
	if hs[1].Status != "failed" || !strings.Contains(hs[1].Detail, "Postcondition") {
		t.Errorf("validateBoundsDepth = %s %q", hs[1].Status, hs[1].Detail)
	}

	// A proof that ended in ERROR carries the error OpenJML wrote during it
	// (OpenJML 21.0.29, a prover its bundle lacks, #1169); the error is the
	// method's, not the source's.
	output = `Starting proof of com.example.ks.model.types.services.kitchensink.Helpers.validateBounds(com.example.ks.model.types.services.kitchensink.Kitchensink.Bounds) with prover z3_4_7
error: Specified executable does not exist: "/opt/openjml/Solvers-linux-arm64/z3_4_7"
error: No executable is known for prover z3_4_7 - use --exec, or put the solver in the SMT_SOLVER_DIR folder
Completed proof of com.example.ks.model.types.services.kitchensink.Helpers.validateBounds(com.example.ks.model.types.services.kitchensink.Kitchensink.Bounds) with prover z3_4_7 - ERROR [0.05 secs]
Starting proof of com.example.ks.model.types.services.kitchensink.Helpers.validateBoundsDepth(com.example.ks.model.types.services.kitchensink.Kitchensink.Bounds,int) with prover z3-4.16.0
Completed proof of com.example.ks.model.types.services.kitchensink.Helpers.validateBoundsDepth(com.example.ks.model.types.services.kitchensink.Kitchensink.Bounds,int) with prover z3-4.16.0 - no warnings [0.77 secs]
`
	hs = parseOpenJmlOutput(output, src)
	if hs[0].Status != "failed" || !strings.Contains(hs[0].Detail, "ESC: ERROR") || !strings.Contains(hs[0].Detail, "No executable is known for prover z3_4_7") {
		t.Errorf("validateBounds = %s %q, want failed with the prover error", hs[0].Status, hs[0].Detail)
	}
	if hs[1].Status != "verified" {
		t.Errorf("validateBoundsDepth = %s %q, want verified: the error was another method's", hs[1].Status, hs[1].Detail)
	}

	// A source OpenJML could not typecheck proves nothing.
	hs = parseOpenJmlOutput("/m/Helpers.java:9: error: cannot find symbol\n1 error\n", src)
	for _, h := range hs {
		if h.Status != "failed" || !strings.Contains(h.Detail, "cannot find symbol") {
			t.Errorf("%s = %s %q, want failed on the type error", h.HarnessName, h.Status, h.Detail)
		}
	}
}

// The stubs are rendered from the compiled classes; they must model each
// message getter as a pure method returning a ghost field.
func TestWriteJmlStubsModelsGettersAsGhostFields(t *testing.T) {
	for _, tool := range []string{"javac", "javap"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	dir := t.TempDir()
	write := func(rel, text string) {
		path := filepath.Join(dir, "src", rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("p/Outer.java", `package p;
public final class Outer {
  public static final class Msg {
    public int getPort() { return 0; }
    public String getName() { return ""; }
    public String getTags(int i) { return ""; }
    public boolean hasName() { return false; }
    public static Msg getDefaultInstance() { return null; }
  }
}
`)
	write("p/errors/ProtoException.java", `package p.errors;
public class ProtoException extends RuntimeException {
  public ProtoException(int code, String message) { super(message); }
}
`)
	write("com/google/protobuf/ByteString.java", `package com.google.protobuf;
public abstract class ByteString implements java.io.Serializable {
  public abstract int size();
  public boolean isEmpty() { return size() == 0; }
}
`)
	classes := filepath.Join(dir, "classes")
	args := []string{"-d", classes}
	for _, f := range []string{"p/Outer.java", "p/errors/ProtoException.java", "com/google/protobuf/ByteString.java"} {
		args = append(args, filepath.Join(dir, "src", f))
	}
	if out, err := exec.Command("javac", args...).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, out)
	}

	src := jmlSource{Package: "p", ProtoException: "p.errors.ProtoException", Methods: []jmlMethod{{Name: "validateMsg", Param: "Outer.Msg"}}}
	specs := filepath.Join(dir, "specs")
	if err := writeJmlStubs(specs, classes, src, nil); err != nil {
		t.Fatal(err)
	}
	read := func(rel string) string {
		data, err := os.ReadFile(filepath.Join(specs, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	outer := read("p/Outer.jml")
	for _, want := range []string{
		"package p;",
		"public final class Outer {",
		"public static final class Msg {",
		"//@ public final ghost int _getPort;\n//@ public normal_behavior\n//@   ensures \\result == _getPort;\npublic /*@ pure @*/ int getPort();",
		"public /*@ pure @*/ String getName();",
		"public /*@ pure @*/ boolean hasName();",
		"public /*@ pure @*/ String getTags(int index);",
	} {
		if !strings.Contains(outer, want) {
			t.Errorf("Outer.jml lacks %q:\n%s", want, outer)
		}
	}
	for _, bad := range []string{"_getTags", "getDefaultInstance"} {
		if strings.Contains(outer, bad) {
			t.Errorf("Outer.jml models %s, a ghost of an indexed getter or a static one:\n%s", bad, outer)
		}
	}
	if pe := read("p/errors/ProtoException.jml"); !strings.Contains(pe, "//@ public normal_behavior\n//@   ensures true;\npublic /*@ pure @*/ ProtoException(int code, java.lang.String message);") {
		t.Errorf("ProtoException.jml:\n%s", pe)
	}
	if bs := read("com/google/protobuf/ByteString.jml"); !strings.Contains(bs, "public abstract /*@ pure @*/ int size();") ||
		!strings.Contains(bs, "//@ public normal_behavior\n//@   ensures \\result == (_size == 0);\npublic /*@ pure @*/ boolean isEmpty();") {
		t.Errorf("ByteString.jml:\n%s", bs)
	}
}

// `model` is a JML keyword, and tacplus's default output directory: a type
// qualified through a package named model cannot be written in a JML comment.
// The stubs import each type's top-level class and name it short.
func TestJmlTypeNamesAvoidQualifiedNames(t *testing.T) {
	n := newTypeNamer("com.example.ks.model.types.services.ks")
	for _, c := range []struct{ in, want string }{
		{"int", "int"},
		{"com.example.ks.model.types.services.ks.Kitchensink.Mode", "Kitchensink.Mode"},
		{"java.lang.String", "String"},
		{"java.util.Map<java.lang.String, com.example.ks.model.types.sys.trace.Trace.Span>", "Map<String, Trace.Span>"},
		{"com.google.protobuf.Parser<com.example.ks.model.types.services.ks.Kitchensink.Bounds>", "Parser<Kitchensink.Bounds>"},
		// A second Kitchensink: its simple name is taken, it stays qualified.
		{"com.example.ks.model.types.other.Kitchensink.Mode", "com.example.ks.model.types.other.Kitchensink.Mode"},
	} {
		if got := n.short(c.in); got != c.want {
			t.Errorf("short(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got, want := n.importLines(), "import com.example.ks.model.types.sys.trace.Trace;\nimport com.google.protobuf.Parser;\nimport java.util.Map;\n\n"; got != want {
		t.Errorf("imports =\n%s\nwant\n%s", got, want)
	}
}

// A missing openjml is an error of verify's own, never a failed proof of each
// validator (#1020): nothing was checked.
func TestRunOpenJmlRefusesAMissingOpenJml(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pom.xml"), []byte("<project/>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Helpers.java"), []byte(helpersSource), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	report, err := runOpenJml(dir)
	if err == nil || !strings.Contains(err.Error(), "openjml") || !strings.Contains(err.Error(), "not run") {
		t.Fatalf("err = %v, want openjml reported missing and nothing run", err)
	}
	if report != nil {
		t.Errorf("report = %v, want none: no validator was checked", report)
	}
}

// An openjml that does not start (another architecture's program), or exits
// having checked nothing, is an error too; one that checked the source and
// exits non-zero reports its verdicts.
func TestRunOpenJmlEscTellsANonStartFromAVerdict(t *testing.T) {
	bin := t.TempDir()
	tool := filepath.Join(bin, "openjml")
	t.Setenv("PATH", bin)

	if err := os.WriteFile(tool, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0}, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := runOpenJmlEsc("Helpers.java", "", "", nil); err == nil {
		t.Error("an openjml that cannot start ran, want an error")
	}

	// The launcher starts, but the JDK it bundles does not.
	if err := os.WriteFile(tool, []byte("#!/bin/sh\necho 'openjml: line 9: jdk/bin/java: cannot execute binary file: Exec format error' >&2\nexit 126\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := runOpenJmlEsc("Helpers.java", "", "", nil); err == nil || !strings.Contains(err.Error(), "Exec format error") {
		t.Errorf("err = %v, want an openjml that checked nothing reported with its output", err)
	}

	if err := os.WriteFile(tool, []byte("#!/bin/sh\necho '/m/Helpers.java:9: error: cannot find symbol'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := runOpenJmlEsc("Helpers.java", "", "", nil)
	if err != nil || !strings.Contains(out, "cannot find symbol") {
		t.Errorf("out, err = %q, %v, want the output of a run that exited non-zero", out, err)
	}
}

// The shared Validation helpers carry JML too (#1169): verify proves it on
// Validation.java, and each validator's proof reads it from a stub, since ESC
// reads a classpath class's specs only from the specs path. The stub is not
// written for Validation.java's own proof, which would read it in place of the
// source's specs.
func TestSharedJmlSourcesReachTheValidatorsThroughStubs(t *testing.T) {
	for _, tool := range []string{"javac", "javap"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	validation := `package p.utils;

public final class Validation {
    private Validation() {}
    //@ assignable \nothing;
    public static void validateTraceId(String value, String fieldName) {
        //@ loop_assigns \nothing;
        for (int i = 0; i < 1; i++) {
        }
    }
    public static void validateUrl(String value, String scheme, String fieldName) {
    }
}
`
	shared, ok := parseJmlSource("/src/p/utils/Validation.java", validation)
	if !ok || len(shared.Methods) != 1 {
		t.Fatalf("Validation.java: %+v", shared)
	}
	if m := shared.Methods[0]; m.Name != "validateTraceId" || m.Params != "String value, String fieldName" || strings.Join(m.Clauses, "|") != `assignable \nothing` {
		t.Errorf("validateTraceId parsed as %+v", m)
	}
	helpers, _ := parseJmlSource("/src/p/Helpers.java", helpersSource)
	if isSharedJmlSource(helpers) || !isSharedJmlSource(shared) {
		t.Errorf("shared: Helpers.java %v, Validation.java %v; want Validation.java alone", isSharedJmlSource(helpers), isSharedJmlSource(shared))
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "src", "p", "utils", "Validation.java")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(validation), 0o644); err != nil {
		t.Fatal(err)
	}
	byteString := filepath.Join(dir, "src", "com", "google", "protobuf", "ByteString.java")
	if err := os.MkdirAll(filepath.Dir(byteString), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(byteString, []byte("package com.google.protobuf;\npublic abstract class ByteString {\n  public abstract int size();\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	classes := filepath.Join(dir, "classes")
	if out, err := exec.Command("javac", "-d", classes, path, byteString).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, out)
	}
	write := func(src jmlSource) {
		t.Helper()
		if err := writeJmlStubs(filepath.Join(dir, "specs"), classes, src, []jmlSource{shared}); err != nil {
			t.Fatal(err)
		}
	}
	stub := filepath.Join(dir, "specs", "p", "utils", "Validation.jml")

	caller := filepath.Join(dir, "src", "p", "Helpers.java")
	if err := os.WriteFile(caller, []byte("package p;\npublic class Helpers {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	write(jmlSource{Path: caller, Package: "p"})
	data, err := os.ReadFile(stub)
	if err != nil {
		t.Fatal(err)
	}
	if want := "//@ assignable \\nothing;\npublic static void validateTraceId(String value, String fieldName);\n"; !strings.Contains(string(data), want) {
		t.Errorf("Validation.jml lacks %q:\n%s", want, data)
	}
	if strings.Contains(string(data), "validateUrl") {
		t.Errorf("Validation.jml specifies validateUrl, which the source does not:\n%s", data)
	}

	shared.Path = path
	write(shared)
	if _, err := os.Stat(stub); !os.IsNotExist(err) {
		t.Errorf("Validation.jml is left for Validation.java's own proof: %v", err)
	}
}

// Another package's validators reach a caller's proof through a stub too
// (#1169), written only for a caller that names the class: their requires and
// assignable clauses, which the caller relies on; not their ensures, which name
// getters of messages that have no stub in the caller's proof. A skipesc
// method of a shared source is no harness, and its spec, assumed, reaches the
// callers like the others'. Validation's private helpers are harnesses.
func TestOtherJmlSourcesReachTheirCallersThroughStubs(t *testing.T) {
	for _, tool := range []string{"javac", "javap"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	dir := t.TempDir()
	write := func(rel, text string) string {
		t.Helper()
		path := filepath.Join(dir, "src", filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	farPath := write("p/far/Helpers.java", `package p.far;

public final class Helpers {
    //@ requires msg != null;
    //@ ensures msg.getN() > 0;
    //@ assignable \nothing;
    public static void validateFarDepth(Outer.Far msg, int depth) {
    }
}
`)
	outer := write("p/far/Outer.java", "package p.far;\npublic final class Outer {\n  public static final class Far {\n    public int getN() { return 1; }\n  }\n  public static final class Near {\n    public int getM() { return 1; }\n  }\n}\n")
	validation := `package p.utils;

public final class Validation {
    //@ assignable \nothing;
    //@ skipesc
    public static long nowEpochSeconds() {
        return System.currentTimeMillis() / 1000;
    }

    //@ assignable \nothing;
    private static String padBase64(String input) {
        return input;
    }
}
`
	validationPath := write("p/utils/Validation.java", validation)
	near := write("p/near/Helpers.java", "package p.near;\npublic class Helpers {\n  static void v(p.far.Outer.Far f) { p.far.Helpers.validateFarDepth(f, 1); }\n}\n")
	lone := write("p/lone/Helpers.java", "package p.lone;\npublic class Helpers {}\n")
	part := write("p/far/HelpersPart1.java", `package p.far;

public class HelpersPart1 {
    //@ requires msg != null;
    //@ ensures msg.getN() > 0;
    //@ assignable \nothing;
    public static void validateFar(Outer.Far msg) {
    }
    //@ requires msg != null;
    //@ ensures msg.getM() > 0;
    //@ assignable \nothing;
    public static void validateNear(Outer.Near msg) {
    }
}
`)
	byteString := write("com/google/protobuf/ByteString.java", "package com.google.protobuf;\npublic abstract class ByteString {\n  public abstract int size();\n}\n")
	classes := filepath.Join(dir, "classes")
	if out, err := exec.Command("javac", "-d", classes, farPath, outer, validationPath, near, lone, part, byteString).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, out)
	}

	far, ok := parseJmlSource(farPath, mustRead(t, farPath))
	if !ok || isSharedJmlSource(far) {
		t.Fatalf("p/far/Helpers.java: %+v", far)
	}
	shared, ok := parseJmlSource(validationPath, validation)
	if !ok || !isSharedJmlSource(shared) {
		t.Fatalf("Validation.java: %+v", shared)
	}
	if len(shared.Methods) != 1 || shared.Methods[0].Name != "padBase64" {
		t.Errorf("Validation.java's harnesses = %+v, want padBase64 alone", shared.Methods)
	}
	if len(shared.Assumed) != 1 || shared.Assumed[0].Name != "nowEpochSeconds" || shared.Assumed[0].Params != "" {
		t.Errorf("Validation.java's assumptions = %+v, want nowEpochSeconds", shared.Assumed)
	}
	// A validator marked skipesc is no assumption: it stays a harness, and
	// fails, since ESC reports no proof of it.
	skipped, ok := parseJmlSource(farPath, strings.Replace(mustRead(t, farPath), "    //@ assignable \\nothing;\n", "    //@ assignable \\nothing;\n    //@ skipesc\n", 1))
	if !ok || len(skipped.Assumed) != 0 || len(skipped.Methods) != 1 || skipped.Methods[0].Name != "validateFarDepth" {
		t.Errorf("a skipesc validator: harnesses %+v, assumptions %+v; want it a harness", skipped.Methods, skipped.Assumed)
	}
	if hs := parseOpenJmlOutput("", skipped); len(hs) != 1 || hs[0].Status != "failed" {
		t.Errorf("a skipesc validator ESC did not prove: %+v, want failed", hs)
	}

	sources := []jmlSource{far, shared}
	specs := filepath.Join(dir, "specs")
	if err := writeJmlStubs(specs, classes, jmlSource{Path: near, Package: "p.near"}, sources); err != nil {
		t.Fatal(err)
	}
	stub := mustRead(t, filepath.Join(specs, "p", "far", "Helpers.jml"))
	if want := "//@ requires msg != null;\n//@ assignable \\nothing;\npublic static void validateFarDepth(Outer.Far msg, int depth);\n"; !strings.Contains(stub, want) {
		t.Errorf("p/far/Helpers.jml lacks %q:\n%s", want, stub)
	}
	if strings.Contains(stub, "ensures") {
		t.Errorf("p/far/Helpers.jml carries an ensures clause:\n%s", stub)
	}
	if want := "//@ assignable \\nothing;\npublic static long nowEpochSeconds();\n"; !strings.Contains(mustRead(t, filepath.Join(specs, "p", "utils", "Validation.jml")), want) {
		t.Errorf("Validation.jml lacks the assumption %q", want)
	}

	// Another class of the caller's package (a part of a split Helpers, called
	// unqualified) is stubbed too, with the ensures of the validators of the
	// caller's own message types, whose stubs the caller's proof has.
	parts, _ := parseJmlSource(part, mustRead(t, part))
	specs = filepath.Join(dir, "specs-part")
	if err := writeJmlStubs(specs, classes, far, []jmlSource{far, parts, shared}); err != nil {
		t.Fatal(err)
	}
	stub = mustRead(t, filepath.Join(specs, "p", "far", "HelpersPart1.jml"))
	if want := "//@ requires msg != null;\n//@ ensures msg.getN() > 0;\n//@ assignable \\nothing;\npublic static void validateFar(Outer.Far msg);\n"; !strings.Contains(stub, want) {
		t.Errorf("p/far/HelpersPart1.jml lacks %q:\n%s", want, stub)
	}
	if strings.Contains(stub, "getM") {
		t.Errorf("p/far/HelpersPart1.jml carries the ensures of a message the caller does not stub:\n%s", stub)
	}

	// A caller that does not name p.far.Helpers gets no stub of it.
	specs = filepath.Join(dir, "specs-lone")
	if err := writeJmlStubs(specs, classes, jmlSource{Path: lone, Package: "p.lone"}, sources); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(specs, "p", "far", "Helpers.jml")); !os.IsNotExist(err) {
		t.Errorf("p/far/Helpers.jml written for a caller that does not call it: %v", err)
	}
	if _, err := os.Stat(filepath.Join(specs, "p", "utils", "Validation.jml")); err != nil {
		t.Errorf("Validation.jml, shared, not written: %v", err)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
