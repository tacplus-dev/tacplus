// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"fmt"
	"strings"
)

// javaJdkAssumption is one JDK call the shared Validation helpers make whose
// frame OpenJML 21.0.29 does not know (it leaves the method unspecified, or
// specifies it to assign its own model state). The call sits alone in a small
// Validation method specified `assignable \nothing` and marked `skipesc`: ESC
// does not prove that method, it assumes its spec, and proves the helpers
// around it (#1169). These are the only such assumptions of the generated
// Java, as the protobuf stubs pkg/verification writes are of protobuf-java;
// each is listed, with why it holds, in Validation.java's header.
type javaJdkAssumption struct {
	Name string // the Validation method
	JDK  string // the JDK call it stands for
	Why  string // why the call assigns nothing a validator or its spec reads
	Code string // the method, indented as Validation's members
}

// javaJdkAssumptions are every javaJdkAssumption, in the order Validation.java
// lists and declares them.
var javaJdkAssumptions = []javaJdkAssumption{
	{
		Name: "patternMatches",
		JDK:  "java.util.regex.Pattern.matcher(CharSequence).matches()",
		Why:  "a Pattern is immutable; matcher() returns a new Matcher, and matches() assigns only that Matcher's state",
		Code: `    private static boolean patternMatches(Pattern pattern, String s) {
        return pattern.matcher(s).matches();
    }
`,
	},
	{
		Name: "resolveAddress",
		JDK:  "java.net.InetAddress.getByName(String)",
		Why:  "it returns a new InetAddress; what it assigns besides (its lookup cache) is private to java.net, which no validator or spec reads",
		Code: `    private static InetAddress resolveAddress(String host) throws UnknownHostException {
        return InetAddress.getByName(host);
    }
`,
	},
	{
		Name: "decodeBase64",
		JDK:  "java.util.Base64.getDecoder().decode(String), java.util.Base64.getUrlDecoder().decode(String)",
		Why:  "the decoders are immutable singletons; decode returns a new array or throws IllegalArgumentException",
		Code: `    private static byte[] decodeBase64(String s, boolean urlSafe) {
        return (urlSafe ? Base64.getUrlDecoder() : Base64.getDecoder()).decode(s);
    }
`,
	},
	{
		Name: "isAbsolutePath",
		JDK:  "java.nio.file.Paths.get(String).isAbsolute()",
		Why:  "Paths.get parses the string into a new Path of the default file system, touching no file; isAbsolute reads it",
		Code: `    private static boolean isAbsolutePath(String path) {
        return java.nio.file.Paths.get(path).isAbsolute();
    }
`,
	},
	{
		Name: "nowEpochSeconds",
		JDK:  "System.currentTimeMillis()",
		Why:  "it reads the clock and assigns no field; OpenJML models the clock as model fields of System it advances, which no validator's spec reads",
		Code: `    public static long nowEpochSeconds() {
        return System.currentTimeMillis() / 1000;
    }
`,
	},
}

// writeJavaJdkAssumptionsDoc writes the part of Validation.java's header
// comment that lists javaJdkAssumptions.
func writeJavaJdkAssumptionsDoc(b *strings.Builder) {
	b.WriteString(" * JDK assumptions (tacplus verify, #1169). OpenJML ESC proves that each\n")
	b.WriteString(" * helper specified `assignable \\nothing` assigns nothing, so that a\n")
	b.WriteString(" * validator's bounds on its message hold across the call. It cannot for\n")
	b.WriteString(" * the JDK calls below, whose frames OpenJML does not know: each sits alone in\n")
	b.WriteString(" * a method marked skipesc, whose spec ESC assumes. These are all of them:\n")
	for _, a := range javaJdkAssumptions {
		fmt.Fprintf(b, " *   %s: %s. Holds because %s.\n", a.Name, a.JDK, a.Why)
	}
}

// writeJavaJdkAssumptions declares javaJdkAssumptions in Validation.java.
func writeJavaJdkAssumptions(b *strings.Builder) {
	b.WriteString("\n    // ============ JDK assumptions (see the class comment) ============\n")
	for _, a := range javaJdkAssumptions {
		fmt.Fprintf(b, "\n    // Assumed, not proved: %s assigns nothing.\n", a.JDK)
		b.WriteString("    //@ assignable \\nothing;\n")
		b.WriteString("    //@ skipesc\n")
		b.WriteString(a.Code)
	}
}
