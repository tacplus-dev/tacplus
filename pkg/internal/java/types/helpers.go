// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/template"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/header"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/strutil"
	"github.com/tacplus-dev/tacplus/pkg/internal/consts"
	"github.com/tacplus-dev/tacplus/pkg/internal/proto"
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
	"github.com/tacplus-dev/tacplus/templates"
)

// helpersTemplateData holds all pre-computed data for the helpers template.
type helpersTemplateData struct {
	Header      string
	PackagePath string
	Imports     string
	Body        string
	Part        int    // HelpersPart<Part>; zero for Helpers itself
	Extends     string // superclass in the HelpersPart chain, if any
}

// helpersClassBudget bounds the generated source bytes of one Helpers class.
// Every method a class declares or calls costs entries in its constant pool,
// which the JVM caps at 65,535; a package with hundreds of messages (the query
// vservice) overflows one class. Over budget, the body is split into a chain
// HelpersPart1 <- ... <- HelpersPartN <- Helpers, so Helpers.x() still resolves
// (static methods are inherited) and no call site changes. The budget keeps
// each class at a small fraction of the limit.
const helpersClassBudget = 512 << 10

// generateHelpers generates a single consolidated Helpers.java file containing all
// static helper methods: enum helpers, constants, serialization, validation, map helpers,
// and type defaults. Over helpersClassBudget the methods move to HelpersPart<N>
// classes that Helpers extends.
//
// sensitive is the redaction index (tacplus#274) over every parsed file; nil
// builds it over pf alone.
func generateHelpers(pf model.ProtoFile, baseDir, subdir, outerClassName string, config *tactype.Config, hasDefaults map[string]bool, svcRPCs []proto.ServiceRPCEntry, vsEntries []proto.VServiceEntry, sensitive *parser.SensitiveIndex, frames jmlFrameIndex) error {
	outputDir := filepath.Join(baseDir, subdir)
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return err
	}

	packagePath := strings.ReplaceAll(subdir, string(filepath.Separator), ".")

	// Build imports
	var imports strings.Builder
	imports.WriteString("import java.util.*;\n")
	if proto.EmitsEntitlementHelpers(pf.RelPath, pf.Package) && len(svcRPCs) > 0 {
		fmt.Fprintf(&imports, "import %s.grants.Grants;\n", config.JavaPackageBase)
	}

	if len(pf.Enums) > 0 || len(pf.Messages) > 0 {
		errorsPackage := config.JavaPackageBase + ".types.sys.errors"
		fmt.Fprintf(&imports, "import %s.ProtoException;\n", errorsPackage)
	}

	if len(pf.Messages) > 0 {
		imports.WriteString("import java.util.stream.Collectors;\n")
		imports.WriteString("import java.time.Duration;\n")
		imports.WriteString("import java.util.Base64;\n")
		imports.WriteString("import com.google.protobuf.*;\n")
		imports.WriteString("import com.google.protobuf.util.JsonFormat;\n")
		imports.WriteString("import com.google.gson.Gson;\n")
		imports.WriteString("import com.google.gson.GsonBuilder;\n")
		imports.WriteString("import com.google.gson.JsonObject;\n")
		imports.WriteString("import com.google.gson.JsonArray;\n")
		imports.WriteString("import com.google.gson.JsonElement;\n")
		imports.WriteString("import com.moandjiezana.toml.Toml;\n")
		imports.WriteString("import org.yaml.snakeyaml.Yaml;\n")

		validatorsPackage := strings.TrimSuffix(config.JavaPackageBase, ".types") + ".utils"
		if packagePath != validatorsPackage {
			fmt.Fprintf(&imports, "import %s.Validation;\n", validatorsPackage)
		}
	}

	// Import host outer class if any field has a default_host annotation
	if hasDefaultHostAnnotation(pf) {
		hostPackage := config.JavaPackageBase + ".types.sys.host"
		fmt.Fprintf(&imports, "import %s.HostOuterClass;\n", hostPackage)
	}

	// Build the body with all helper sections
	var body strings.Builder

	if len(pf.Enums) > 0 {
		body.WriteString("// ============ Enum Helpers ============\n")
		writeEnumHelpers(&body, pf, outerClassName)
	}

	if len(pf.Constants) > 0 || hasFieldDefaults(pf, hasDefaults) {
		body.WriteString("// ============ Constants ============\n")
		writeConstants(&body, pf)
	}

	if len(pf.Messages) > 0 {
		body.WriteString("// ============ Serialization ============\n")
		writeSerialization(&body, pf, outerClassName, config)
	}

	if len(pf.Messages) > 0 {
		body.WriteString("// ============ Validation ============\n")
		if err := writeValidation(&body, pf, outerClassName, config, frames); err != nil {
			return err
		}
	}

	if len(pf.Messages) > 0 {
		body.WriteString("// ============ Egress Release (spec.redact) ============\n")
		if err := writeRelease(&body, pf, outerClassName); err != nil {
			return err
		}
	}

	// Redact for any type (tacplus#274): the deterministic redact<T>, and the
	// verdict helper the sensitive-field validators call.
	if len(pf.Messages) > 0 {
		writeRedact(&body, pf, outerClassName, sensitive, buildCrossPackageHelpersMap(pf, config))
	}

	writePublicView(&body, pf, outerClassName)

	if len(pf.Messages) > 0 {
		hasParamMap := false
		for _, msg := range pf.Messages {
			if msg.ParamMapConfig != nil {
				hasParamMap = true
				break
			}
		}
		if hasParamMap {
			body.WriteString("// ============ Map Helpers ============\n")
			writeFromMap(&body, pf, outerClassName)
		}
	}

	if hasFieldDefaults(pf, hasDefaults) {
		body.WriteString("// ============ TypeDefaults ============\n")
		writeTypeDefaults(&body, pf, outerClassName, config, hasDefaults)
		body.WriteString("// ============ TypeUndefaults ============\n")
		writeTypeUndefaults(&body, pf, outerClassName, hasDefaults)
	}

	if len(pf.Messages) > 0 {
		body.WriteString("// ============ Merge ============\n")
		writeMerge(&body, pf, outerClassName)
	}

	if len(pf.Messages) > 0 {
		body.WriteString("// ============ EnvVar ============\n")
		writeEnvVar(&body, pf, outerClassName, config)
	}

	// The filesystem and scope sections share private members across their
	// methods, so each must stay whole in one class if the body is split.
	var shared strings.Builder

	// Generate filesystem helpers (directoryFromFileSystem / directoryToFileSystem)
	if proto.EmitsFilesystemHelpers(pf.RelPath, pf.Package) {
		writeFilesystemHelpers(&shared, outerClassName)
	}

	// Generate scopeToEntitlements for the entitlements package.
	if proto.EmitsEntitlementHelpers(pf.RelPath, pf.Package) && len(svcRPCs) > 0 {
		shared.WriteString("// ============ Scope ============\n")
		writeScopeToEntitlements(&shared, svcRPCs, vsEntries)
	}

	data := helpersTemplateData{
		Header:      strings.TrimSuffix(header.GeneratedHeader(consts.LangJava, pf.RelPath), "\n"),
		PackagePath: packagePath,
		Imports:     imports.String(),
		Body:        body.String() + shared.String(),
	}

	if len(data.Body) > helpersClassBudget {
		units := javaClassMembers(body.String())
		if shared.Len() > 0 {
			units = append(units, shared.String())
		}
		for i, partBody := range qualifyForwardValidatorCalls(packHelpersParts(units, helpersClassBudget)) {
			part := data
			part.Part = i + 1
			part.Body = partBody
			if err := writeHelpersFile(part, "helpers_part.java.tmpl", filepath.Join(outputDir, fmt.Sprintf("HelpersPart%d.java", part.Part))); err != nil {
				return err
			}
			data.Extends = fmt.Sprintf("HelpersPart%d", part.Part)
		}
		data.Imports = ""
		data.Body = ""
	}

	return writeHelpersFile(data, "helpers.java.tmpl", filepath.Join(outputDir, "Helpers.java"))
}

// writeHelpersFile renders one Helpers class template to outputPath.
func writeHelpersFile(data helpersTemplateData, templateName, outputPath string) error {
	typeFS, err := fs.Sub(templates.FS, "java/types")
	if err != nil {
		return fmt.Errorf("failed to create sub filesystem: %w", err)
	}
	content, err := fs.ReadFile(typeFS, templateName)
	if err != nil {
		return fmt.Errorf("failed to read helpers template: %w", err)
	}
	tmpl, err := template.New("helpers").Parse(string(content))
	if err != nil {
		return fmt.Errorf("failed to parse helpers template: %w", err)
	}

	var result strings.Builder
	if err := tmpl.Execute(&result, data); err != nil {
		return fmt.Errorf("failed to execute helpers template: %w", err)
	}

	return os.WriteFile(outputPath, []byte(result.String()), 0644)
}

// javaClassMembers splits generated class-body source into its top-level
// members (each method or field with its leading comments), in order. It tracks
// brace depth outside comments and string/char literals; a member ends on the
// first line that finishes at depth 0 with '}' or ';'.
func javaClassMembers(src string) []string {
	var members []string
	depth, start, inComment := 0, 0, false
	for lineStart := 0; lineStart < len(src); {
		lineEnd := len(src)
		if nl := strings.IndexByte(src[lineStart:], '\n'); nl >= 0 {
			lineEnd = lineStart + nl + 1
		}
		var last byte
		for i := lineStart; i < lineEnd; i++ {
			c := src[i]
			switch {
			case inComment:
				if c == '*' && i+1 < lineEnd && src[i+1] == '/' {
					inComment = false
					i++
				}
				continue
			case c == '/' && i+1 < lineEnd && src[i+1] == '/':
				i = lineEnd
				continue
			case c == '/' && i+1 < lineEnd && src[i+1] == '*':
				inComment = true
				i++
				continue
			case c == '"' || c == '\'':
				for i++; i < lineEnd && src[i] != c; i++ {
					if src[i] == '\\' {
						i++
					}
				}
			case c == '{':
				depth++
			case c == '}':
				depth--
			}
			if c != ' ' && c != '\t' && c != '\r' && c != '\n' {
				last = c
			}
		}
		lineStart = lineEnd
		if depth == 0 && !inComment && (last == '}' || last == ';') {
			members = append(members, src[start:lineEnd])
			start = lineEnd
		}
	}
	if start < len(src) {
		members = append(members, src[start:])
	}
	return members
}

// packHelpersParts concatenates members in order into class bodies of at most
// budget bytes each; a single member larger than budget gets a body of its own.
func packHelpersParts(members []string, budget int) []string {
	var parts []string
	var cur strings.Builder
	for _, m := range members {
		if cur.Len() > 0 && cur.Len()+len(m) > budget {
			parts = append(parts, cur.String())
			cur.Reset()
		}
		cur.WriteString(m)
	}
	if cur.Len() > 0 {
		parts = append(parts, cur.String())
	}
	return parts
}

// javaStaticValidatorDeclRe matches a static validate* method's declaration.
var javaStaticValidatorDeclRe = regexp.MustCompile(`(?m)^\s*public static [\w.<>\[\]]+ (validate\w*)\(`)

// javaBareCallRe matches a call by bare name: what precedes it is the group.
var javaBareCallRe = regexp.MustCompile(`(^|[^\w.])(validate\w*)\(`)

// qualifyForwardValidatorCalls names the class of a validator a part calls
// that a later part declares: HelpersPart<k> reaches it only by `import static
// Helpers.*` (Helpers inherits it), and OpenJML ESC does not read the spec of a
// method reached that way, so it took the call to assign anything (#1169).
// HelpersPart<j>.validateX( is the same static method; calls into the
// superclass parts, and declarations, are left as they are.
func qualifyForwardValidatorCalls(parts []string) []string {
	declaredIn := make(map[string]int) // validator -> its part, 0-based
	for i, part := range parts {
		for _, m := range javaStaticValidatorDeclRe.FindAllStringSubmatch(part, -1) {
			declaredIn[m[1]] = i
		}
	}
	out := make([]string, len(parts))
	for i, part := range parts {
		lines := strings.SplitAfter(part, "\n")
		for k, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//") || javaStaticValidatorDeclRe.MatchString(line) {
				continue
			}
			lines[k] = javaBareCallRe.ReplaceAllStringFunc(line, func(call string) string {
				m := javaBareCallRe.FindStringSubmatch(call)
				if j, ok := declaredIn[m[2]]; ok && j > i {
					return fmt.Sprintf("%sHelpersPart%d.%s(", m[1], j+1, m[2])
				}
				return call
			})
		}
		out[i] = strings.Join(lines, "")
	}
	return out
}

// writeEnumHelpers writes enum helper static methods into the Helpers class
// enumOuterClass returns the element-specific outer class if set, falling back to the default.
func enumOuterClass(e model.Enum, defaultOuter string) string {
	if e.OuterClass != "" {
		return e.OuterClass
	}
	return defaultOuter
}

// msgOuterClass returns the element-specific outer class if set, falling back to the default.
func msgOuterClass(m model.Message, defaultOuter string) string {
	if m.OuterClass != "" {
		return m.OuterClass
	}
	return defaultOuter
}

func writeEnumHelpers(b *strings.Builder, pf model.ProtoFile, outerClassName string) {
	for _, enum := range pf.Enums {
		writeEnumHelperMethods(b, enum, enumOuterClass(enum, outerClassName))
	}
}

// writeEnumHelperMethods writes parse/toString/validValues/parseMultiple for a single enum
func writeEnumHelperMethods(b *strings.Builder, enum model.Enum, outerClassName string) {
	// Filter out sentinel values (UNDEFINED/NO_ERROR/UNSPECIFIED)
	var validValues []model.EnumValue
	for _, v := range enum.Values {
		if !model.IsEnumSentinel(v.Name) {
			validValues = append(validValues, v)
		}
	}

	if len(validValues) == 0 {
		return
	}

	// Fully qualified enum name
	fullEnumName := outerClassName + "." + enum.Name

	// parse() method - switch expression
	fmt.Fprintf(b, "public static %s parse%s(String s) throws ProtoException {\n", fullEnumName, enum.Name)
	b.WriteString("if (s == null || s.isEmpty()) {\n")
	b.WriteString("throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"Empty string cannot be parsed as \" + ")
	fmt.Fprintf(b, "%s.class.getSimpleName());\n", fullEnumName)
	b.WriteString("}\n")
	b.WriteString("String trimmed = s.trim();\n")
	b.WriteString("if (trimmed.isEmpty()) {\n")
	b.WriteString("throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"Empty string cannot be parsed as \" + ")
	fmt.Fprintf(b, "%s.class.getSimpleName());\n", fullEnumName)
	b.WriteString("}\n")
	b.WriteString("try {\n")
	b.WriteString("int numeric = Integer.parseInt(trimmed);\n")
	fmt.Fprintf(b, "%s parsed = %s.forNumber(numeric);\n", fullEnumName, fullEnumName)
	b.WriteString("if (parsed != null && parsed.getNumber() != 0) {\n")
	b.WriteString("return parsed;\n")
	b.WriteString("}\n")
	b.WriteString("} catch (NumberFormatException ignored) {}\n")
	b.WriteString("String normalized = trimmed.toLowerCase().replace('_', '-');\n")
	b.WriteString("return switch (normalized) {\n")

	for _, v := range validValues {
		aliases := javaEnumParseAliases(enum, v)
		for i, alias := range aliases {
			if i == 0 {
				fmt.Fprintf(b, "case %q", alias)
			} else {
				fmt.Fprintf(b, ", %q", alias)
			}
		}

		fmt.Fprintf(b, " -> %s.%s;\n", fullEnumName, v.Name)
	}

	b.WriteString("default -> throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"Invalid \" + ")
	fmt.Fprintf(b, "%s.class.getSimpleName() + \": \" + s + \", valid values are: \" + ", fullEnumName)
	fmt.Fprintf(b, "String.join(\", \", %sValidValues()));\n", strutil.ToLowerCamelCase(enum.Name))
	b.WriteString("};\n")
	b.WriteString("}\n")

	// toString() method - switch expression
	fmt.Fprintf(b, "public static String %sToString(%s value) {\n", strutil.ToLowerCamelCase(enum.Name), fullEnumName)
	b.WriteString("return switch (value) {\n")

	for _, v := range validValues {
		shortName := extractEnumShortName(enum.Name, v.Name)
		if v.JsonValue != "" {
			fmt.Fprintf(b, "case %s -> %q;\n", v.Name, v.JsonValue)
		} else {
			fmt.Fprintf(b, "case %s -> %q;\n", v.Name, shortName)
		}
	}

	fmt.Fprintf(b, "default -> %q;\n", javaEnumNoName)
	b.WriteString("};\n")
	b.WriteString("}\n")

	writeEnumJsonValueMethods(b, enum, fullEnumName, validValues)

	// validValues() method
	fmt.Fprintf(b, "public static List<String> %sValidValues() {\n", strutil.ToLowerCamelCase(enum.Name))
	b.WriteString("return Arrays.asList(\n")
	for i, v := range validValues {
		shortName := extractEnumShortName(enum.Name, v.Name)
		if i < len(validValues)-1 {
			fmt.Fprintf(b, "%q,\n", shortName)
		} else {
			fmt.Fprintf(b, "%q\n", shortName)
		}
	}
	b.WriteString(");\n")
	b.WriteString("}\n")

	// parseMultiple() method - uses for loop (checked exceptions don't work with stream method references)
	fmt.Fprintf(b, "public static List<%s> parseMultiple%s(String s) throws ProtoException {\n", fullEnumName, enum.Name)
	fmt.Fprintf(b, "List<%s> result = new ArrayList<>();\n", fullEnumName)
	b.WriteString("for (String part : s.split(\",\")) {\n")
	b.WriteString("part = part.trim();\n")
	b.WriteString("if (!part.isEmpty()) {\n")
	fmt.Fprintf(b, "result.add(parse%s(part));\n", enum.Name)
	b.WriteString("}\n")
	b.WriteString("}\n")
	b.WriteString("return result;\n")
	b.WriteString("}\n")
}

// writeConstants writes public static final fields into the Helpers class
func writeConstants(b *strings.Builder, pf model.ProtoFile) {
	// Generate constants from proto-level constants
	for _, c := range pf.Constants {
		javaName := c.Name
		javaType := mapTypeToJava(c.Type)

		if c.Type == "" || javaType == "long" {
			javaType = inferJavaTypeFromValue(c.Value)
		}

		javaValue := convertValueToJava(c.Value, javaType)
		fmt.Fprintf(b, "public static final %s %s = %s;\n", javaType, javaName, javaValue)
	}

	// Generate constants from field-level default annotations
	dupFields := findDuplicateDefaultFields(pf.Messages)
	for _, msg := range pf.Messages {
		for _, field := range msg.Fields {
			for _, annKey := range defaultAnnotationKeys {
				annVal, ok := field.Annotations[annKey]
				if !ok {
					continue
				}
				javaName := strutil.DefaultConstName(msg.Name, field.Name, dupFields)
				if annKey == "default_host" {
					javaName += "_PORT"
				}
				javaType, javaValue := defaultAnnotationToJava(annKey, annVal)
				fmt.Fprintf(b, "public static final %s %s = %s;\n", javaType, javaName, javaValue)
			}
		}
	}
	b.WriteString("\n")
}

// writeSerialization writes static serialization methods into the Helpers class.
// Uses field-by-field JSON walking (parity with Go's serial.go) — no JsonFormat.parser().
// Enums use parseXxx/xxxToString helpers, messages recurse via xxxFromJson/xxxToJson.
func writeSerialization(b *strings.Builder, pf model.ProtoFile, outerClassName string, config *tactype.Config) {
	b.WriteString(javaJSONDecode)
	crossHelpers := buildCrossPackageHelpersMap(pf, config)
	// The shared Utils class (generateUtilsClass), named in full.
	utilsClass := strings.TrimSuffix(config.JavaPackageBase, ".types") + ".utils.Utils"
	for _, msg := range pf.Messages {
		writeMessageSerialization(b, msg, msgOuterClass(msg, outerClassName), crossHelpers, utilsClass)
	}
}

// javaJSONDecode is written once per Helpers file, ahead of the messages'
// fromJson (a later part of a split Helpers class inherits it): the shared JSON
// reading contract (AP-21, tacplus#1295) that Gson does not keep by itself, as
// Go's and Rust's generated readers keep it.
const javaJSONDecode = `// jsonReadObject reads json as one JSON object, strictly: RFC 8259 syntax, no
// duplicate key in any object and no lone surrogate in any string, as Go's and
// Rust's readers have it. Gson's fromJson also read comments, single quotes,
// unquoted keys and NaN, and kept a duplicate key's last value. A leading
// byte order mark fails, as in Go and Rust: Gson's reader skips it.
static JsonObject jsonReadObject(String json) throws ProtoException {
if (json.startsWith("\uFEFF")) {
throw new ProtoException(ProtoException.INVALID_ARGUMENT, "a byte order mark before the JSON value");
}
com.google.gson.stream.JsonReader reader = new com.google.gson.stream.JsonReader(new java.io.StringReader(json));
reader.setStrictness(com.google.gson.Strictness.STRICT);
try {
JsonElement el = jsonReadValue(reader, 0);
if (reader.peek() != com.google.gson.stream.JsonToken.END_DOCUMENT) {
throw new ProtoException(ProtoException.INVALID_ARGUMENT, "text after the JSON value");
}
if (!el.isJsonObject()) {
throw new ProtoException(ProtoException.INVALID_ARGUMENT, "not a JSON object");
}
return el.getAsJsonObject();
} catch (java.io.IOException | IllegalStateException e) {
throw new ProtoException(ProtoException.INVALID_ARGUMENT, "invalid JSON: " + e.getMessage(), e);
}
}
// jsonReadValue reads one JSON value, depth arrays and objects deep, for
// jsonReadObject. A number keeps its text once it is in a double's range, as
// Go and Rust read every number. Nesting deeper than 100 fails, as in Go and
// Rust: JsonFormat's recursion limit is 100, serde_json's 128.
static JsonElement jsonReadValue(com.google.gson.stream.JsonReader reader, int depth) throws java.io.IOException, ProtoException {
com.google.gson.stream.JsonToken token = reader.peek();
if ((token == com.google.gson.stream.JsonToken.BEGIN_OBJECT || token == com.google.gson.stream.JsonToken.BEGIN_ARRAY) && depth == 100) {
throw new ProtoException(ProtoException.INVALID_ARGUMENT, "JSON nested more than 100 levels");
}
switch (token) {
case BEGIN_OBJECT: {
JsonObject obj = new JsonObject();
reader.beginObject();
while (reader.hasNext()) {
String key = jsonText(reader.nextName());
if (obj.has(key)) {
throw new ProtoException(ProtoException.INVALID_ARGUMENT, "duplicate JSON key");
}
obj.add(key, jsonReadValue(reader, depth + 1));
}
reader.endObject();
return obj;
}
case BEGIN_ARRAY: {
JsonArray arr = new JsonArray();
reader.beginArray();
while (reader.hasNext()) {
arr.add(jsonReadValue(reader, depth + 1));
}
reader.endArray();
return arr;
}
case STRING:
return new com.google.gson.JsonPrimitive(jsonText(reader.nextString()));
case NUMBER: {
String text = reader.nextString();
if (Double.isInfinite(Double.parseDouble(text))) {
throw new ProtoException(ProtoException.INVALID_ARGUMENT, "a JSON number out of range");
}
return com.google.gson.JsonParser.parseString(text);
}
case BOOLEAN:
return new com.google.gson.JsonPrimitive(reader.nextBoolean());
case NULL:
reader.nextNull();
return com.google.gson.JsonNull.INSTANCE;
default:
throw new ProtoException(ProtoException.INVALID_ARGUMENT, "invalid JSON");
}
}
// jsonText returns s, a JSON string or key, unless it holds a lone UTF-16
// surrogate.
static String jsonText(String s) throws ProtoException {
for (int i = 0; i < s.length(); i++) {
if (Character.isHighSurrogate(s.charAt(i)) && i + 1 < s.length() && Character.isLowSurrogate(s.charAt(i + 1))) {
i++;
} else if (Character.isSurrogate(s.charAt(i))) {
throw new ProtoException(ProtoException.INVALID_ARGUMENT, "a lone surrogate in a JSON string");
}
}
return s;
}
// jsonField returns the element obj holds under one of a field's keys (its
// lowerCamelCase and proto names, and its json_key), or null. A field set
// under two keys fails, as in Go and Rust; a JSON null under one is absent.
static JsonElement jsonField(JsonObject obj, String... keys) throws ProtoException {
JsonElement found = null;
for (String key : keys) {
JsonElement el = obj.get(key);
if (el == null) {
continue;
}
if (found != null && !found.isJsonNull() && !el.isJsonNull()) {
throw new ProtoException(ProtoException.INVALID_ARGUMENT, key + ": set under two keys");
}
if (found == null || found.isJsonNull()) {
found = el;
}
}
return found;
}
// jsonFloat and jsonDouble read a float or double whose text javaJsonFloat
// matched. A number out of range fails, as in Go and Rust: parseFloat and
// parseDouble return an infinity for it. NaN and the infinities are read from
// the strings proto3 JSON writes for them.
static float jsonFloat(JsonElement el) throws ProtoException {
String s = el.getAsString();
float f = Float.parseFloat(s);
if (Float.isInfinite(f) && !s.endsWith("Infinity")) {
throw new ProtoException(ProtoException.INVALID_ARGUMENT, "float out of range");
}
return f;
}
static double jsonDouble(JsonElement el) throws ProtoException {
String s = el.getAsString();
double d = Double.parseDouble(s);
if (Double.isInfinite(d) && !s.endsWith("Infinity")) {
throw new ProtoException(ProtoException.INVALID_ARGUMENT, "double out of range");
}
return d;
}
// jsonBytes reads bytes held as standard or URL-safe base64, padded or not,
// as proto3 JSON has it: the basic decoder reads standard base64 only.
static com.google.protobuf.ByteString jsonBytes(JsonElement el) {
String s = el.getAsString();
Base64.Decoder decoder = s.indexOf('-') >= 0 || s.indexOf('_') >= 0 ? Base64.getUrlDecoder() : Base64.getDecoder();
return com.google.protobuf.ByteString.copyFrom(decoder.decode(s));
}
// jsonIntWrapper returns an integer wrapper's JSON text for JsonFormat once its
// number, or its string, is in JSON's integer grammar, as an integer field's
// is: JsonFormat also read "1e2", 100.0, "+5" and "007". At most 20 digits, as
// javaJsonNumber: JsonFormat parses a longer one with BigDecimal, whose cost
// is the square of its length.
static String jsonIntWrapper(JsonElement el) throws ProtoException {
if (!el.isJsonPrimitive() || el.getAsJsonPrimitive().isBoolean() || !el.getAsString().matches("0|-?[1-9][0-9]{0,19}")) {
throw new ProtoException(ProtoException.INVALID_ARGUMENT, "not an integer");
}
return el.toString();
}
// jsonDuration returns a Duration's JSON text for JsonFormat once it has at
// most nine fraction digits, as Go and Rust read it: JsonFormat also read ten
// or more, dropping the rest.
static String jsonDuration(JsonElement el) throws ProtoException {
if (!el.isJsonPrimitive() || !el.getAsJsonPrimitive().isString() || !el.getAsString().matches("[-+]?[0-9]+(\\.[0-9]{1,9})?s")) {
throw new ProtoException(ProtoException.INVALID_ARGUMENT, "not a duration in seconds");
}
return el.toString();
}
// jsonTimestamp returns a Timestamp's JSON text for JsonFormat once it is in
// RFC 3339's grammar with at most nine fraction digits, a real date, an hour
// up to 23 and a minute and second up to 59, in the time and the offset, as Go
// and Rust read it: JsonFormat also read ten or more digits, dropping the
// rest, and rolled February 30, hour 24 or second 60 over.
static String jsonTimestamp(JsonElement el) throws ProtoException {
if (!el.isJsonPrimitive() || !el.getAsJsonPrimitive().isString()
|| !el.getAsString().matches("[0-9]{4}-[0-9]{2}-[0-9]{2}T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](\\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])")) {
throw new ProtoException(ProtoException.INVALID_ARGUMENT, "not an RFC 3339 timestamp");
}
try {
java.time.LocalDate.parse(el.getAsString().substring(0, 10));
} catch (java.time.format.DateTimeParseException e) {
throw new ProtoException(ProtoException.INVALID_ARGUMENT, "not an RFC 3339 timestamp", e);
}
return el.toString();
}
`

// msgFromJsonFunc returns the fromJson function call for a message field,
// fully qualifying cross-package references.
func msgFromJsonFunc(field model.Field, crossHelpers map[string]string) string {
	f := strutil.ToLowerFirst(field.Type) + "FromJson"
	if fq, ok := crossHelpers[field.TypePackage]; ok && field.TypePackage != "" {
		f = fq + "." + f
	}
	return f
}

// msgToJsonFunc returns the toJson function call for a message field,
// fully qualifying cross-package references.
func msgToJsonFunc(field model.Field, crossHelpers map[string]string) string {
	f := strutil.ToLowerFirst(field.Type) + "ToJson"
	if fq, ok := crossHelpers[field.TypePackage]; ok && field.TypePackage != "" {
		f = fq + "." + f
	}
	return f
}

// msgValidationFunc returns the validate method for a message field,
// fully qualifying cross-package generated Helpers when available.
func msgValidationFunc(typeName, typePackage string, crossHelpers map[string]string, suffix string) string {
	if typeName == "" || isWellKnownTypePackage(typePackage) {
		return ""
	}
	f := "validate" + typeName + suffix + "Depth"
	if typePackage == "" {
		return f
	}
	if fq, ok := crossHelpers[typePackage]; ok {
		return fq + "." + f
	}
	return ""
}

// mapKeyParseExpr returns the Java expression to convert a JSON string key to the
// appropriate map key type. JSON object keys are always strings, so for non-string
// map key types we need to parse them. A bool key is true or false, as in Go and
// Rust: Boolean.parseBoolean read any other key as false (AP-21, tacplus#1295).
func mapKeyParseExpr(field model.Field) string {
	switch field.MapKeyType {
	case "string":
		return "entry.getKey()"
	case "int32", "sint32", "sfixed32":
		return "Integer.parseInt(entry.getKey())"
	case "uint32", "fixed32":
		return "Integer.parseUnsignedInt(entry.getKey())"
	case "int64", "sint64", "sfixed64":
		return "Long.parseLong(entry.getKey())"
	case "uint64", "fixed64":
		return "Long.parseUnsignedLong(entry.getKey())"
	case "bool":
		return fmt.Sprintf(`switch (entry.getKey()) { case "true" -> true; case "false" -> false; default -> throw new ProtoException(ProtoException.INVALID_ARGUMENT, %q); }`, field.Name+": invalid map key")
	default:
		return "entry.getKey()"
	}
}

// jsonFieldNames returns both the camelCase and snake_case names for a proto field.
// JSON from JsonFormat uses camelCase; JSON from YAML→Gson uses snake_case.
func jsonFieldNames(protoName string) []string {
	camel := strutil.ToLowerCamelCase(protoName)
	if camel == protoName {
		return []string{camel}
	}
	return []string{camel, protoName}
}

// writeJsonStrict renders <msg>FromJsonStrict and <msg>CheckJsonStrict, the
// strict decode of a REST request body (tacplus#1275). <msg>FromJson looks up
// each declared field by its keys (writeGetJsonElement) and never looks at any
// other key. The check refuses one, at any depth, naming it: a key is accepted
// exactly when it is one FromJson looks up (javaJsonKeys). It also refuses a
// field given under two of its keys, or two members of one oneof, present even
// as null. Everything else FromJson refuses itself (AP-21, tacplus#1295): a
// value of the wrong JSON shape or kind, an enum value it does not read, a
// nested message that does not decode. The check reads json as FromJson does
// (jsonReadObject). Config files keep the lenient <msg>FromJson.
func writeJsonStrict(b *strings.Builder, msg model.Message, fullTypeName, lowerName string, crossHelpers map[string]string, utilsClass string) {
	fmt.Fprintf(b, "/** As %[1]sFromJson, but a key %[2]s does not declare, at any depth, or a member named twice in one object, is refused (tacplus#1275). */\n", lowerName, msg.Name)
	fmt.Fprintf(b, "public static %s %sFromJsonStrict(String json) throws ProtoException {\n", fullTypeName, lowerName)
	fmt.Fprintf(b, "%s.checkJsonDuplicateKeys(json);\n", utilsClass)
	fmt.Fprintf(b, "%sCheckJsonStrict(json);\n", lowerName)
	fmt.Fprintf(b, "return %sFromJson(json);\n", lowerName)
	b.WriteString("}\n")

	fmt.Fprintf(b, "/** Refuses what %[1]sFromJson would drop from json: an undeclared key, at any depth, or a field or oneof given twice. A key check, not a decode: %[1]sFromJsonStrict is the strict decode. */\n", lowerName)
	fmt.Fprintf(b, "public static void %sCheckJsonStrict(String json) throws ProtoException {\n", lowerName)
	b.WriteString("JsonObject obj = jsonReadObject(json);\n")
	var accepted []string
	seen := map[string]bool{}
	for _, field := range msg.Fields {
		for _, k := range javaJsonKeys(field) {
			if !seen[k] {
				seen[k] = true
				accepted = append(accepted, k)
			}
		}
	}
	b.WriteString("for (String key : obj.keySet()) {\n")
	if len(accepted) > 0 {
		b.WriteString("switch (key) {\n")
		for _, k := range accepted {
			fmt.Fprintf(b, "case %q:\n", k)
		}
		b.WriteString("break;\n")
		b.WriteString("default:\n")
		b.WriteString("throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"unknown field \\\"\" + key + \"\\\"\");\n")
		b.WriteString("}\n")
	} else {
		b.WriteString("throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"unknown field \\\"\" + key + \"\\\"\");\n")
	}
	b.WriteString("}\n")
	// FromJson reads a field from the first of its keys holding a value, and
	// a oneof refuses a second member only when both hold one, so a second
	// key, or a second member, given as null would go unread: refuse it, as
	// Go and Rust do (tacplus#1275).
	var oneofs []string
	oneofKeys := map[string][]string{}
	for _, field := range msg.Fields {
		keys := javaJsonKeys(field)
		if len(keys) > 1 {
			writeJsonStrictOneKey(b, fmt.Sprintf("duplicate field %q", field.Name), keys)
		}
		if field.IsOneOf {
			if _, ok := oneofKeys[field.OneOfName]; !ok {
				oneofs = append(oneofs, field.OneOfName)
			}
			oneofKeys[field.OneOfName] = append(oneofKeys[field.OneOfName], keys...)
		}
	}
	for _, name := range oneofs {
		if len(oneofKeys[name]) > 1 {
			writeJsonStrictOneKey(b, fmt.Sprintf("more than one member of oneof %q", name), oneofKeys[name])
		}
	}
	for _, field := range msg.Fields {
		writeJsonStrictNested(b, field, crossHelpers)
	}
	b.WriteString("}\n")
}

// javaJsonKeys lists the keys FromJson looks field up by (writeGetJsonElement):
// its own keys (javaOwnJsonKeys), then its json_aliases.
func javaJsonKeys(field model.Field) []string {
	var keys []string
	for _, k := range append(javaOwnJsonKeys(field.Name, field.JsonKey), field.JsonAliases...) {
		if k != "" && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	return keys
}

// writeJsonStrictOneKey renders the refusal of a body carrying more than one
// of keys, present even as null: what names the field or the oneof.
func writeJsonStrictOneKey(b *strings.Builder, what string, keys []string) {
	quoted := make([]string, len(keys))
	for i, k := range keys {
		quoted[i] = fmt.Sprintf("%q", k)
	}
	b.WriteString("{\n")
	b.WriteString("java.util.List<String> given = new java.util.ArrayList<>();\n")
	fmt.Fprintf(b, "for (String k : new String[] {%s}) {\n", strings.Join(quoted, ", "))
	b.WriteString("if (obj.has(k)) {\n")
	b.WriteString("given.add(\"\\\"\" + k + \"\\\"\");\n")
	b.WriteString("}\n}\n")
	b.WriteString("if (given.size() > 1) {\n")
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT, %q + \": given as \" + given);\n", what)
	b.WriteString("}\n}\n")
}

// writeJsonStrictNested renders the strict check inside one field: each user
// message it holds (singular, an element or a map value) is checked with its
// own CheckJsonStrict, so an undeclared key is refused at any depth, and a map
// whose key is not a string has its keys checked (javaStrictMapKeyCheck). A
// value of another shape, a null and a well-known type are left to FromJson,
// which refuses what it cannot read. Every key present is checked, not only
// the one FromJson reads, so an undeclared key cannot ride in under a second
// key; a refusal names the key it found.
func writeJsonStrictNested(b *strings.Builder, field model.Field, crossHelpers map[string]string) {
	typ, pkg := field.Type, field.TypePackage
	if field.IsMap {
		typ, pkg = field.MapValueType, field.MapValueTypePackage
	}
	isMessage := field.IsMap && field.MapValueIsMessage || !field.IsMap && field.IsMessage
	checksMessage := isMessage && !isWellKnownTypePackage(pkg)
	keyCheck := ""
	if field.IsMap {
		keyCheck = javaStrictMapKeyCheck(field)
	}
	if !checksMessage && keyCheck == "" {
		return
	}
	// check renders the statement that checks the message el, labeled label.
	check := func(label string) string {
		prefix := strutil.ToLowerFirst(typ)
		if fq, ok := crossHelpers[pkg]; ok && pkg != "" {
			prefix = fq + "." + prefix
		}
		return fmt.Sprintf(`if (el.isJsonObject()) {
try {
%[1]sCheckJsonStrict(el.toString());
} catch (ProtoException e) {
throw new ProtoException(ProtoException.INVALID_ARGUMENT, %[2]s + ": " + e.getMessage(), e);
}
}
`, prefix, label)
	}
	elVar := toJavaFieldName(field.Name) + "StrictEl"
	quoted := []string{}
	for _, k := range javaJsonKeys(field) {
		quoted = append(quoted, fmt.Sprintf("%q", k))
	}
	fmt.Fprintf(b, "for (String strictKey : new String[] {%s}) {\n", strings.Join(quoted, ", "))
	fmt.Fprintf(b, "JsonElement %s = obj.get(strictKey);\n", elVar)
	switch {
	case field.IsMap:
		fmt.Fprintf(b, "if (%s != null && %s.isJsonObject()) {\n", elVar, elVar)
		if keyCheck != "" {
			b.WriteString("java.util.Map<Object, String> seenKeys = new java.util.HashMap<>();\n")
		}
		fmt.Fprintf(b, "for (java.util.Map.Entry<String, JsonElement> entry : %s.getAsJsonObject().entrySet()) {\n", elVar)
		b.WriteString(keyCheck)
		if checksMessage {
			b.WriteString("JsonElement el = entry.getValue();\n")
			b.WriteString(check(`strictKey + "[" + entry.getKey() + "]"`))
		}
		b.WriteString("}\n")
	case field.IsRepeated:
		fmt.Fprintf(b, "if (%s != null && %s.isJsonArray()) {\n", elVar, elVar)
		b.WriteString("int i = 0;\n")
		fmt.Fprintf(b, "for (JsonElement el : %s.getAsJsonArray()) {\n", elVar)
		b.WriteString(check(`strictKey + "[" + i + "]"`))
		b.WriteString("i++;\n")
		b.WriteString("}\n")
	default:
		fmt.Fprintf(b, "if (%s != null) {\n", elVar)
		fmt.Fprintf(b, "JsonElement el = %s;\n", elVar)
		b.WriteString(check("strictKey"))
	}
	b.WriteString("}\n}\n")
}

// javaStrictMapKeyCheck renders the check of one map entry's key, entry, for
// a map whose key is not a string (tacplus#1275): a key that does not parse,
// and two keys that parse to one entry ("1" and "01"), named as a pair.
// FromJson refuses both itself (AP-21, tacplus#1295); seenKeys maps each
// parsed key to the key the body gave.
func javaStrictMapKeyCheck(field model.Field) string {
	parse := mapKeyParseExpr(field)
	if parse == "entry.getKey()" {
		return ""
	}
	keyType := field.MapKeyType
	notKey := fmt.Sprintf(`throw new ProtoException(ProtoException.INVALID_ARGUMENT, strictKey + ": key \"" + entry.getKey() + "\" is not a valid %s");
`, keyType)
	var b strings.Builder
	b.WriteString("Object mapKey;\n")
	if keyType == "bool" {
		b.WriteString("if (!entry.getKey().equals(\"true\") && !entry.getKey().equals(\"false\")) {\n")
		b.WriteString(notKey)
		b.WriteString("}\n")
		b.WriteString("mapKey = entry.getKey().equals(\"true\");\n")
	} else {
		b.WriteString("try {\n")
		fmt.Fprintf(&b, "mapKey = %s;\n", parse)
		b.WriteString("} catch (NumberFormatException e) {\n")
		b.WriteString(notKey)
		b.WriteString("}\n")
	}
	b.WriteString("String prevKey = seenKeys.put(mapKey, entry.getKey());\n")
	b.WriteString("if (prevKey != null) {\n")
	b.WriteString("throw new ProtoException(ProtoException.INVALID_ARGUMENT, strictKey + \": keys \\\"\" + prevKey + \"\\\" and \\\"\" + entry.getKey() + \"\\\" name one entry\");\n")
	b.WriteString("}\n")
	return b.String()
}

// javaOwnJsonKeys lists a field's own keys: its JSON name, which is its
// json_key or camelCase, and its snake_case proto name, as protobuf has them.
func javaOwnJsonKeys(protoName, jsonKey string) []string {
	if jsonKey == protoName {
		return []string{protoName}
	} else if jsonKey != "" {
		return []string{jsonKey, protoName}
	}
	return jsonFieldNames(protoName)
}

// writeGetJsonElement generates code to find a JSON element under the field's
// own keys (its JSON name, which is its json_key or camelCase, and its
// snake_case proto name, as protobuf has them) with jsonField,
// which fails when two of them hold a value, as Go and Rust do; then under its
// json_aliases, read only when it has none (an alias never overrides it).
func writeGetJsonElement(b *strings.Builder, protoName, varName, jsonKey string, aliases []string) {
	own := javaOwnJsonKeys(protoName, jsonKey)
	seen := make(map[string]bool, len(own)+len(aliases))
	for _, n := range own {
		seen[n] = true
	}
	if len(own) == 1 {
		fmt.Fprintf(b, "JsonElement %s = obj.get(%q);\n", varName, own[0])
	} else {
		quoted := make([]string, len(own))
		for i, key := range own {
			quoted[i] = fmt.Sprintf("%q", key)
		}
		fmt.Fprintf(b, "JsonElement %s = jsonField(obj, %s);\n", varName, strings.Join(quoted, ", "))
	}
	for _, key := range aliases {
		if key != "" && !seen[key] {
			seen[key] = true
			fmt.Fprintf(b, "if (%s == null) %s = obj.get(%q);\n", varName, varName, key)
		}
	}
}

// protoTypeToJavaType converts proto scalar types to Java types for Gson extraction.
func protoTypeToJavaType(protoType string) string {
	switch protoType {
	case "string":
		return "String"
	case "int32", "sint32", "sfixed32":
		return "int"
	case "int64", "sint64", "sfixed64":
		return "long"
	case "uint32", "fixed32":
		return "int"
	case "uint64", "fixed64":
		return "long"
	case "float":
		return "float"
	case "double":
		return "double"
	case "bool":
		return "boolean"
	case "bytes":
		return "String" // base64-encoded in JSON
	default:
		return protoType
	}
}

// writeFromJsonFieldAssignment generates the Java code to read a field from
// a Gson JsonObject and set it on a protobuf builder. This is the Java parity
// equivalent of Go's computeFromJSONAssignment.
// writeEnumJsonValueMethods writes <enum>ToJsonValue, which writes a value as its
// name; a declared value with none (the zero value) as its proto name, as Rust's
// writer has it; and a value this schema does not declare as its number. It also
// writes <enum>FromJsonValue, which reads one JSON value back: a declared value's
// proto name, a declared number as a JSON number or a string, a name
// parse<Enum> accepts, or the earlier writers' no-name placeholders, "" and
// "undefined", as the zero value. Anything else fails (AP-21, tacplus#1295), as
// in Go's <Enum>FromJSONValue and Rust's serde reader.
func writeEnumJsonValueMethods(b *strings.Builder, enum model.Enum, fullEnumName string, validValues []model.EnumValue) {
	lower := strutil.ToLowerCamelCase(enum.Name)
	fmt.Fprintf(b, "public static com.google.gson.JsonElement %sToJsonValue(int value) {\n", lower)
	b.WriteString("switch (value) {\n")
	undefinedIsAName := false
	for _, v := range validValues {
		fmt.Fprintf(b, "case %d: return new com.google.gson.JsonPrimitive(%sToString(%s.%s));\n", v.Number, lower, fullEnumName, v.Name)
		for _, alias := range javaEnumParseAliases(enum, v) {
			undefinedIsAName = undefinedIsAName || alias == javaEnumNoName
		}
	}
	b.WriteString("default: break;\n")
	b.WriteString("}\n")
	fmt.Fprintf(b, "%s declared = %s.forNumber(value);\n", fullEnumName, fullEnumName)
	b.WriteString("return declared != null ? new com.google.gson.JsonPrimitive(declared.name()) : new com.google.gson.JsonPrimitive(value);\n")
	b.WriteString("}\n")

	fmt.Fprintf(b, "public static int %sFromJsonValue(com.google.gson.JsonElement el) throws ProtoException {\n", lower)
	b.WriteString("if (el.isJsonPrimitive() && !el.getAsJsonPrimitive().isBoolean()) {\n")
	b.WriteString("String s = el.getAsString();\n")
	b.WriteString("boolean isString = el.getAsJsonPrimitive().isString();\n")
	b.WriteString("if (isString) {\n")
	b.WriteString("switch (s) {\n")
	b.WriteString("case \"\": return 0;\n")
	if !undefinedIsAName {
		fmt.Fprintf(b, "case %q: return 0;\n", javaEnumNoName)
	}
	for _, v := range enum.Values {
		fmt.Fprintf(b, "case %q: return %d;\n", v.Name, v.Number)
	}
	b.WriteString("default: break;\n")
	b.WriteString("}\n")
	b.WriteString("}\n")
	// A number is in JSON's integer grammar, as in Go and Rust; a string
	// Integer.parseInt reads (a leading + or zeros, -0, spaces, non-ASCII
	// digits) is not a name, so it never reaches parse, which reads it.
	b.WriteString("if (s.matches(\"0|-?[1-9][0-9]{0,9}\")) {\n")
	b.WriteString("long n = Long.parseLong(s);\n")
	fmt.Fprintf(b, "if (n >= Integer.MIN_VALUE && n <= Integer.MAX_VALUE && %s.forNumber((int) n) != null) {\n", fullEnumName)
	b.WriteString("return (int) n;\n")
	b.WriteString("}\n")
	b.WriteString("} else if (isString) {\n")
	b.WriteString("boolean numeric = true;\n")
	b.WriteString("try {\n")
	b.WriteString("Integer.parseInt(s.trim());\n")
	b.WriteString("} catch (NumberFormatException e) {\n")
	b.WriteString("numeric = false;\n")
	b.WriteString("}\n")
	b.WriteString("if (!numeric) {\n")
	fmt.Fprintf(b, "return parse%s(s).getNumber();\n", enum.Name)
	b.WriteString("}\n")
	b.WriteString("}\n")
	b.WriteString("}\n")
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"not a %s name or declared number\");\n", enum.Name)
	b.WriteString("}\n")
}

// enumJsonValueFunc returns <enum>ToJsonValue or <enum>FromJsonValue (by
// suffix) for the enum typeName of typePackage (a field's type, or a map's
// value type), fully qualifying cross-package references.
func enumJsonValueFunc(typeName, typePackage string, crossHelpers map[string]string, suffix string) string {
	f := strutil.ToLowerCamelCase(typeName) + suffix
	if fq, ok := crossHelpers[typePackage]; ok && typePackage != "" {
		f = fq + "." + f
	}
	return f
}

func writeFromJsonFieldAssignment(b *strings.Builder, field model.Field, _fullTypeName string, crossHelpers map[string]string) {
	javaName := javaFieldNameUpper(field.Name)
	elVar := toJavaFieldName(field.Name) + "El"

	writeGetJsonElement(b, field.Name, elVar, field.JsonKey, field.JsonAliases)
	fmt.Fprintf(b, "if (%s != null && !%s.isJsonNull()) {\n", elVar, elVar)

	if field.IsMap {
		writeFromJsonMapField(b, field, javaName, elVar, crossHelpers)
	} else if field.IsOneOf {
		writeFromJsonOneOfField(b, field, javaName, elVar, crossHelpers)
	} else if field.IsEnum {
		writeFromJsonEnumField(b, field, javaName, elVar, crossHelpers)
	} else if field.IsMessage {
		writeFromJsonMessageField(b, field, javaName, elVar, crossHelpers)
	} else {
		writeFromJsonScalarField(b, field, javaName, elVar)
	}

	b.WriteString("}\n")
}

// javaEnumNoName is what <enum>ToString returns for an enum value that has no
// name (the zero value, or a value this schema does not know), and what ToJson
// wrote for one before it wrote the number; the generated Go ToJSON wrote "".
// FromJson still reads either as the zero value, so data they wrote keeps its
// length (AP-21, tacplus#1295).
const javaEnumNoName = "undefined"

// writeFromJsonEnumValue decodes the enum element elemExpr into
// builder.<method>Value with <enum>FromJsonValue, which fails on a value it
// cannot read, a JSON null element included.
func writeFromJsonEnumValue(b *strings.Builder, method, fromJsonValueFunc, elemExpr string) {
	fmt.Fprintf(b, "builder.%sValue(%s(%s));\n", method, fromJsonValueFunc, elemExpr)
}

// writeFromJsonShapeError closes an if on the element's JSON shape: any other
// shape fails, a JSON null element of an array included, as proto3 JSON has it.
// The message names the field, not the element, which may be large or private.
func writeFromJsonShapeError(b *strings.Builder, field model.Field, want string) {
	b.WriteString("} else {\n")
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"%s: not %s\");\n", field.Name, want)
	b.WriteString("}\n")
}

func writeFromJsonEnumField(b *strings.Builder, field model.Field, javaName, elVar string, crossHelpers map[string]string) {
	fromFunc := enumJsonValueFunc(field.Type, field.TypePackage, crossHelpers, "FromJsonValue")
	if field.IsRepeated {
		fmt.Fprintf(b, "if (%s.isJsonArray()) {\n", elVar)
		fmt.Fprintf(b, "for (JsonElement item : %s.getAsJsonArray()) {\n", elVar)
		writeFromJsonEnumValue(b, "add"+javaName, fromFunc, "item")
		b.WriteString("}\n")
		writeFromJsonShapeError(b, field, "a JSON array")
	} else {
		writeFromJsonEnumValue(b, "set"+javaName, fromFunc, elVar)
	}
}

// javaWktJson is the expression for the JSON text JsonFormat reads for the
// well-known type typ held in el: a Timestamp's, a Duration's and an integer
// wrapper's go through jsonTimestamp, jsonDuration and jsonIntWrapper.
func javaWktJson(typ, el string) string {
	switch typ {
	case "Timestamp":
		return "jsonTimestamp(" + el + ")"
	case "Duration":
		return "jsonDuration(" + el + ")"
	case "Int32Value", "Int64Value", "UInt32Value", "UInt64Value":
		return "jsonIntWrapper(" + el + ")"
	}
	return el + ".toString()"
}

// javaWrapperRead returns, for the google.protobuf wrapper typ held in el
// (BoolValue, StringValue, FloatValue or DoubleValue), the
// condition that el has the JSON type protojson reads it from, the expression
// of the wrapper read from it, and that type's description, as javaJsonScalarRead
// gives them for the scalar it wraps; ok is false for any other type. JsonFormat
// also read a BoolValue from "true", a StringValue from 5 or true, a double
// from "+1.5" or "01.5", a float out of range as an infinity, and a float
// through a double, rounding twice (AP-21, tacplus#1295).
func javaWrapperRead(typ, el string) (cond, read, want string, ok bool) {
	scalar, ok := map[string]string{"BoolValue": "bool", "StringValue": "string", "FloatValue": "float", "DoubleValue": "double"}[typ]
	if !ok {
		return "", "", "", false
	}
	cond, read, want = javaJsonScalarRead(scalar, el)
	return cond, "com.google.protobuf." + typ + ".of(" + read + ")", want, true
}

func writeFromJsonMessageField(b *strings.Builder, field model.Field, javaName, elVar string, crossHelpers map[string]string) {
	if cond, read, want, ok := javaWrapperRead(field.Type, "item"); ok && field.IsRepeated && isWellKnownTypePackage(field.TypePackage) {
		fmt.Fprintf(b, "if (%s.isJsonArray()) {\n", elVar)
		fmt.Fprintf(b, "for (JsonElement item : %s.getAsJsonArray()) {\n", elVar)
		fmt.Fprintf(b, "if (%s) {\n", cond)
		fmt.Fprintf(b, "builder.add%s(%s);\n", javaName, read)
		writeFromJsonShapeError(b, field, want)
		b.WriteString("}\n")
		writeFromJsonShapeError(b, field, "a JSON array")
		return
	}
	if cond, read, want, ok := javaWrapperRead(field.Type, elVar); ok && isWellKnownTypePackage(field.TypePackage) {
		fmt.Fprintf(b, "if (%s) {\n", cond)
		fmt.Fprintf(b, "builder.set%s(%s);\n", javaName, read)
		writeFromJsonShapeError(b, field, want)
		return
	}
	if isWellKnownTypePackage(field.TypePackage) {
		// Well-known types: use JsonFormat for these since they have special JSON
		// representations. Most are not a JSON object (a Timestamp or Duration is a
		// string, a wrapper a scalar, a ListValue an array), so JsonFormat gets the
		// element whatever its form (tacplus#1060: an object-only guard dropped them).
		if field.IsRepeated {
			fmt.Fprintf(b, "if (%s.isJsonArray()) {\n", elVar)
			fmt.Fprintf(b, "for (JsonElement item : %s.getAsJsonArray()) {\n", elVar)
			// Use JsonFormat only for well-known types
			fmt.Fprintf(b, "com.google.protobuf.%s.Builder wkb = com.google.protobuf.%s.newBuilder();\n", field.Type, field.Type)
			fmt.Fprintf(b, "JsonFormat.parser().merge(%s, wkb);\n", javaWktJson(field.Type, "item"))
			fmt.Fprintf(b, "builder.add%s(wkb.build());\n", javaName)
			b.WriteString("}\n")
			writeFromJsonShapeError(b, field, "a JSON array")
		} else {
			fmt.Fprintf(b, "com.google.protobuf.%s.Builder wkb = com.google.protobuf.%s.newBuilder();\n", field.Type, field.Type)
			fmt.Fprintf(b, "JsonFormat.parser().merge(%s, wkb);\n", javaWktJson(field.Type, elVar))
			fmt.Fprintf(b, "builder.set%s(wkb.build());\n", javaName)
		}
		return
	}
	fromFunc := msgFromJsonFunc(field, crossHelpers)
	if field.IsRepeated {
		fmt.Fprintf(b, "if (%s.isJsonArray()) {\n", elVar)
		fmt.Fprintf(b, "for (JsonElement item : %s.getAsJsonArray()) {\n", elVar)
		b.WriteString("if (item.isJsonObject()) {\n")
		fmt.Fprintf(b, "builder.add%s(%s(item.toString()));\n", javaName, fromFunc)
		writeFromJsonShapeError(b, field, "a JSON object")
		b.WriteString("}\n")
		writeFromJsonShapeError(b, field, "a JSON array")
	} else {
		fmt.Fprintf(b, "if (%s.isJsonObject()) {\n", elVar)
		fmt.Fprintf(b, "builder.set%s(%s(%s.toString()));\n", javaName, fromFunc, elVar)
		writeFromJsonShapeError(b, field, "a JSON object")
	}
}

func writeFromJsonMapField(b *strings.Builder, field model.Field, javaName, elVar string, crossHelpers map[string]string) {
	fmt.Fprintf(b, "if (%s.isJsonObject()) {\n", elVar)
	fmt.Fprintf(b, "for (java.util.Map.Entry<String, JsonElement> entry : %s.getAsJsonObject().entrySet()) {\n", elVar)
	b.WriteString("JsonElement val = entry.getValue();\n")
	if !field.MapValueIsMessage || !isWellKnownTypePackage(field.MapValueTypePackage) {
		// A null value fails, as a null element does; a well-known type's null
		// goes to JsonFormat, which decides it, as protojson does in Go: a
		// Timestamp, Duration or wrapper null fails, a Value null is NULL_VALUE.
		b.WriteString("if (val.isJsonNull()) {\n")
		fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"%s: null element\");\n", field.Name)
		b.WriteString("}\n")
	}

	// JSON object keys are always strings; parse to the correct map key type.
	// An integer key's text is an integer in JSON's number grammar
	// (javaJsonNumber), as Go and Rust read it: Integer.parseInt and
	// Long.parseLong also read a leading +, zeros and non-ASCII digits.
	keyExpr := mapKeyParseExpr(field)
	if field.MapKeyType != "string" && field.MapKeyType != "bool" {
		fmt.Fprintf(b, "if (!entry.getKey().matches(%s)) {\n", javaJsonNumber)
		fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT, %q);\n", field.Name+": invalid map key")
		b.WriteString("}\n")
	}

	if cond, read, want, ok := javaWrapperRead(field.MapValueType, "val"); ok && field.MapValueIsMessage && isWellKnownTypePackage(field.MapValueTypePackage) {
		fmt.Fprintf(b, "if (%s) {\n", cond)
		fmt.Fprintf(b, "builder.put%s(%s, %s);\n", javaName, keyExpr, read)
		writeFromJsonShapeError(b, field, want)
	} else if field.MapValueIsMessage {
		if isWellKnownTypePackage(field.MapValueTypePackage) {
			fmt.Fprintf(b, "com.google.protobuf.%s.Builder wkb = com.google.protobuf.%s.newBuilder();\n", field.MapValueType, field.MapValueType)
			fmt.Fprintf(b, "JsonFormat.parser().merge(%s, wkb);\n", javaWktJson(field.MapValueType, "val"))
			fmt.Fprintf(b, "builder.put%s(%s, wkb.build());\n", javaName, keyExpr)
		} else {
			fromFunc := strutil.ToLowerFirst(field.MapValueType) + "FromJson"
			if fq, ok := crossHelpers[field.MapValueTypePackage]; ok && field.MapValueTypePackage != "" {
				fromFunc = fq + "." + fromFunc
			}
			fmt.Fprintf(b, "builder.put%s(%s, %s(val.toString()));\n", javaName, keyExpr, fromFunc)
		}
	} else if field.MapValueIsEnum {
		// The shared enum contract, as a singular enum field (AP-21).
		fromFunc := enumJsonValueFunc(field.MapValueType, field.MapValueTypePackage, crossHelpers, "FromJsonValue")
		fmt.Fprintf(b, "builder.put%sValue(%s, %s(val));\n", javaName, keyExpr, fromFunc)
	} else {
		cond, read, want := javaJsonScalarRead(field.MapValueType, "val")
		fmt.Fprintf(b, "if (%s) {\n", cond)
		fmt.Fprintf(b, "builder.put%s(%s, %s);\n", javaName, keyExpr, read)
		writeFromJsonShapeError(b, field, want)
	}

	b.WriteString("}\n")
	writeFromJsonShapeError(b, field, "a JSON object")
}

// javaOneofNames lists msg's oneofs in field order, each once.
func javaOneofNames(msg model.Message) []string {
	var names []string
	seen := map[string]bool{}
	for _, field := range msg.Fields {
		if field.IsOneOf && !seen[field.OneOfName] {
			seen[field.OneOfName] = true
			names = append(names, field.OneOfName)
		}
	}
	return names
}

// javaOneofCounter is the fromJson local that counts the oneof's members read.
func javaOneofCounter(oneof string) string {
	return toJavaFieldName(oneof) + "OneofMembers"
}

func writeFromJsonOneOfField(b *strings.Builder, field model.Field, javaName, elVar string, crossHelpers map[string]string) {
	fmt.Fprintf(b, "if (++%s > 1) {\n", javaOneofCounter(field.OneOfName))
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT, %q);\n", field.OneOfName+": more than one member set")
	b.WriteString("}\n")
	if field.IsEnum {
		writeFromJsonEnumValue(b, "set"+javaName, enumJsonValueFunc(field.Type, field.TypePackage, crossHelpers, "FromJsonValue"), elVar)
	} else if field.IsMessage {
		if cond, read, want, ok := javaWrapperRead(field.Type, elVar); ok && isWellKnownTypePackage(field.TypePackage) {
			fmt.Fprintf(b, "if (%s) {\n", cond)
			fmt.Fprintf(b, "builder.set%s(%s);\n", javaName, read)
			writeFromJsonShapeError(b, field, want)
		} else if isWellKnownTypePackage(field.TypePackage) {
			// Any JSON form, as writeFromJsonMessageField (tacplus#1060).
			fmt.Fprintf(b, "com.google.protobuf.%s.Builder wkb = com.google.protobuf.%s.newBuilder();\n", field.Type, field.Type)
			fmt.Fprintf(b, "JsonFormat.parser().merge(%s, wkb);\n", javaWktJson(field.Type, elVar))
			fmt.Fprintf(b, "builder.set%s(wkb.build());\n", javaName)
		} else {
			fromFunc := msgFromJsonFunc(field, crossHelpers)
			fmt.Fprintf(b, "if (%s.isJsonObject()) {\n", elVar)
			fmt.Fprintf(b, "builder.set%s(%s(%s.toString()));\n", javaName, fromFunc, elVar)
			writeFromJsonShapeError(b, field, "a JSON object")
		}
	} else {
		// Scalar oneof
		writeFromJsonScalarField(b, field, javaName, elVar)
	}
}

// javaJsonScalarRead returns, for a scalar of protoType held in the JSON
// element el, the condition that el has the JSON type proto3 JSON gives that
// scalar, the expression that reads it, and that JSON type's description. A
// string or bytes is a JSON string and a bool a JSON boolean; an integer is a
// JSON number or a string holding one, with no fraction and in its type's
// range, an unsigned one not negative. Anything else fails, as in Go and Rust
// (AP-21, tacplus#1295); Java once read with Gson's getAsString, getAsInt and
// getAsLong, which read a number as a string, truncated a fraction and wrapped
// an out-of-range number. A parse failure reaches the method's handler and
// comes out as a ProtoException.
//
// Every read is bounded: javaJsonNumber admits at most 20 digits, as many as
// 2^64-1 has, before BigDecimal parses the text, which costs the square of its
// length (a quoted string of a million digits took about 20 s). An integer
// with more digits and no leading zero is out of every integer type's range.
//
// A number's text, a string's included, must be in javaJsonNumber's ASCII
// grammar, as in Go and Rust: BigDecimal, parseUnsignedLong and parseFloat also
// read a leading + and non-ASCII digits, and parseFloat a trailing f or d.
func javaJsonScalarRead(protoType, el string) (cond, read, want string) {
	prim := el + ".isJsonPrimitive()"
	str := prim + " && " + el + ".getAsJsonPrimitive().isString()"
	num := prim + " && !" + el + ".getAsJsonPrimitive().isBoolean() && " + el + ".getAsString().matches(" + javaJsonNumber + ")"
	exact := "new java.math.BigDecimal(" + el + ".getAsString())"
	switch protoType {
	case "string":
		return str, el + ".getAsString()", "a JSON string"
	case "bytes":
		// proto3 JSON carries bytes as base64 (jsonBytes).
		return str, "jsonBytes(" + el + ")", "a JSON string"
	case "bool":
		return prim + " && " + el + ".getAsJsonPrimitive().isBoolean()", el + ".getAsBoolean()", "a JSON boolean"
	case "int32", "sint32", "sfixed32":
		return num, exact + ".intValueExact()", "a JSON integer"
	case "int64", "sint64", "sfixed64":
		return num, exact + ".longValueExact()", "a JSON integer"
	case "uint32", "fixed32":
		// Java holds a uint32 in an int: parseUnsignedInt refuses a negative
		// number and one above 2^32-1.
		return num, "Integer.parseUnsignedInt(Long.toString(" + exact + ".longValueExact()))", "a JSON integer"
	case "uint64", "fixed64":
		// Java holds a uint64 in a long, which cannot hold 2^63..2^64-1 to
		// check them, so the text is read as it is: not negative, at most
		// 2^64-1.
		return num, "Long.parseUnsignedLong(" + el + ".getAsString())", "a JSON integer"
	case "float", "double":
		// proto3 JSON writes NaN and the infinities as these strings.
		float := prim + " && !" + el + ".getAsJsonPrimitive().isBoolean() && " + el + ".getAsString().matches(" + javaJsonFloat + ")"
		if protoType == "float" {
			return float, "jsonFloat(" + el + ")", "a JSON number"
		}
		return float, "jsonDouble(" + el + ")", "a JSON number"
	default:
		return prim, el + ".getAsString()", "a JSON scalar"
	}
}

// javaJsonNumber is the Java string literal of the regular expression for an
// integer's text: JSON's number grammar with no fraction or exponent (ASCII
// digits, no sign but a leading minus, no leading zero, not -0), as Go and Rust
// read an integer, of at most 20 digits (javaJsonScalarRead). javaJsonFloat is a float's: JSON's number grammar, or the
// strings proto3 JSON writes for NaN and the infinities.
const (
	javaJsonNumber = `"0|-?[1-9][0-9]{0,19}"`
	javaJsonFloat  = `"-?(0|[1-9][0-9]*)(\\.[0-9]+)?([eE][+-]?[0-9]+)?|NaN|-?Infinity"`
)

func writeFromJsonScalarField(b *strings.Builder, field model.Field, javaName, elVar string) {
	if field.IsRepeated {
		cond, read, want := javaJsonScalarRead(field.Type, "item")
		fmt.Fprintf(b, "if (%s.isJsonArray()) {\n", elVar)
		fmt.Fprintf(b, "for (JsonElement item : %s.getAsJsonArray()) {\n", elVar)
		fmt.Fprintf(b, "if (%s) {\n", cond)
		fmt.Fprintf(b, "builder.add%s(%s);\n", javaName, read)
		writeFromJsonShapeError(b, field, want)
		b.WriteString("}\n")
		writeFromJsonShapeError(b, field, "a JSON array")
	} else {
		cond, read, want := javaJsonScalarRead(field.Type, elVar)
		fmt.Fprintf(b, "if (%s) {\n", cond)
		fmt.Fprintf(b, "builder.set%s(%s);\n", javaName, read)
		writeFromJsonShapeError(b, field, want)
	}
}

// writeToJsonFieldAssignment generates code to serialize a field from a protobuf
// message into a Gson JsonObject. Parity with Go's computeToJSONAssignment.
func writeToJsonFieldAssignment(b *strings.Builder, field model.Field, _fullTypeName string, crossHelpers map[string]string) {
	javaName := javaFieldNameUpper(field.Name)
	jsonName := field.Name // snake_case, matching Go's json tags
	if field.JsonKey != "" {
		jsonName = field.JsonKey
	}

	if field.IsMap {
		writeToJsonMapField(b, field, javaName, jsonName, crossHelpers)
	} else if field.IsOneOf {
		writeToJsonOneOfField(b, field, javaName, jsonName, crossHelpers)
	} else if field.IsEnum {
		writeToJsonEnumField(b, field, javaName, jsonName, crossHelpers)
	} else if field.IsMessage {
		writeToJsonMessageField(b, field, javaName, jsonName, crossHelpers)
	} else {
		writeToJsonScalarField(b, field, javaName, jsonName)
	}
}

func writeToJsonEnumField(b *strings.Builder, field model.Field, javaName, jsonName string, crossHelpers map[string]string) {
	toFunc := enumJsonValueFunc(field.Type, field.TypePackage, crossHelpers, "ToJsonValue")
	if field.IsRepeated {
		fmt.Fprintf(b, "if (msg.get%sCount() > 0) {\n", javaName)
		b.WriteString("JsonArray arr = new JsonArray();\n")
		fmt.Fprintf(b, "for (int i = 0; i < msg.get%sCount(); i++) {\n", javaName)
		fmt.Fprintf(b, "arr.add(%s(msg.get%sValue(i)));\n", toFunc, javaName)
		b.WriteString("}\n")
		fmt.Fprintf(b, "obj.add(%q, arr);\n", jsonName)
		b.WriteString("}\n")
	} else {
		fmt.Fprintf(b, "if (msg.get%sValue() != 0) {\n", javaName)
		fmt.Fprintf(b, "obj.add(%q, %s(msg.get%sValue()));\n", jsonName, toFunc, javaName)
		b.WriteString("}\n")
	}
}

func writeToJsonMessageField(b *strings.Builder, field model.Field, javaName, jsonName string, crossHelpers map[string]string) {
	if isWellKnownTypePackage(field.TypePackage) {
		// Well-known types: use JsonFormat
		if field.IsRepeated {
			fmt.Fprintf(b, "if (msg.get%sCount() > 0) {\n", javaName)
			b.WriteString("JsonArray arr = new JsonArray();\n")
			fmt.Fprintf(b, "for (int i = 0; i < msg.get%sCount(); i++) {\n", javaName)
			fmt.Fprintf(b, "arr.add(gson.fromJson(JsonFormat.printer().print(msg.get%s(i)), JsonElement.class));\n", javaName)
			b.WriteString("}\n")
			fmt.Fprintf(b, "obj.add(%q, arr);\n", jsonName)
			b.WriteString("}\n")
		} else {
			fmt.Fprintf(b, "if (msg.has%s()) {\n", javaName)
			fmt.Fprintf(b, "obj.add(%q, gson.fromJson(JsonFormat.printer().print(msg.get%s()), JsonElement.class));\n", jsonName, javaName)
			b.WriteString("}\n")
		}
		return
	}
	toFunc := msgToJsonFunc(field, crossHelpers)
	if field.IsRepeated {
		fmt.Fprintf(b, "if (msg.get%sCount() > 0) {\n", javaName)
		b.WriteString("JsonArray arr = new JsonArray();\n")
		fmt.Fprintf(b, "for (int i = 0; i < msg.get%sCount(); i++) {\n", javaName)
		fmt.Fprintf(b, "arr.add(gson.fromJson(%s(msg.get%s(i)), JsonElement.class));\n", toFunc, javaName)
		b.WriteString("}\n")
		fmt.Fprintf(b, "obj.add(%q, arr);\n", jsonName)
		b.WriteString("}\n")
	} else {
		fmt.Fprintf(b, "if (msg.has%s()) {\n", javaName)
		fmt.Fprintf(b, "obj.add(%q, gson.fromJson(%s(msg.get%s()), JsonElement.class));\n", jsonName, toFunc, javaName)
		b.WriteString("}\n")
	}
}

func writeToJsonMapField(b *strings.Builder, field model.Field, javaName, jsonName string, crossHelpers map[string]string) {
	fmt.Fprintf(b, "if (msg.get%sCount() > 0) {\n", javaName)
	b.WriteString("JsonObject mapObj = new JsonObject();\n")
	if field.MapValueIsEnum {
		// The enum values as numbers, so a value this schema does not declare
		// is written as its number, not lost as UNRECOGNIZED.
		fmt.Fprintf(b, "for (var entry : msg.get%sValueMap().entrySet()) {\n", javaName)
	} else {
		fmt.Fprintf(b, "for (var entry : msg.get%sMap().entrySet()) {\n", javaName)
	}

	// For non-string map keys, convert to String for JSON property names;
	// an unsigned key is written unsigned, as mapKeyParseExpr reads it.
	keyExpr := "entry.getKey()"
	switch field.MapKeyType {
	case "string":
	case "uint32", "fixed32":
		keyExpr = "Integer.toUnsignedString(entry.getKey())"
	case "uint64", "fixed64":
		keyExpr = "Long.toUnsignedString(entry.getKey())"
	default:
		keyExpr = "String.valueOf(entry.getKey())"
	}

	if field.MapValueIsMessage {
		if isWellKnownTypePackage(field.MapValueTypePackage) {
			fmt.Fprintf(b, "mapObj.add(%s, gson.fromJson(JsonFormat.printer().print(entry.getValue()), JsonElement.class));\n", keyExpr)
		} else {
			toFunc := strutil.ToLowerFirst(field.MapValueType) + "ToJson"
			if fq, ok := crossHelpers[field.MapValueTypePackage]; ok && field.MapValueTypePackage != "" {
				toFunc = fq + "." + toFunc
			}
			fmt.Fprintf(b, "mapObj.add(%s, gson.fromJson(%s(entry.getValue()), JsonElement.class));\n", keyExpr, toFunc)
		}
	} else if field.MapValueIsEnum {
		// The shared enum contract, as a singular enum field (AP-21).
		toFunc := enumJsonValueFunc(field.MapValueType, field.MapValueTypePackage, crossHelpers, "ToJsonValue")
		fmt.Fprintf(b, "mapObj.add(%s, %s(entry.getValue()));\n", keyExpr, toFunc)
	} else {
		switch field.MapValueType {
		case "string":
			fmt.Fprintf(b, "mapObj.addProperty(%s, entry.getValue());\n", keyExpr)
		case "bytes":
			fmt.Fprintf(b, "mapObj.addProperty(%s, Base64.getEncoder().encodeToString(entry.getValue().toByteArray()));\n", keyExpr)
		case "int32", "sint32", "sfixed32", "fixed32", "uint32", "int64", "sint64", "sfixed64", "fixed64", "uint64":
			fmt.Fprintf(b, "mapObj.addProperty(%s, %s);\n", keyExpr, javaJsonIntWrite(field.MapValueType, "entry.getValue()"))
		case "bool":
			fmt.Fprintf(b, "mapObj.addProperty(%s, entry.getValue());\n", keyExpr)
		case "float", "double":
			fmt.Fprintf(b, "mapObj.addProperty(%s, entry.getValue());\n", keyExpr)
		default:
			fmt.Fprintf(b, "mapObj.addProperty(%s, String.valueOf(entry.getValue()));\n", keyExpr)
		}
	}
	b.WriteString("}\n")
	fmt.Fprintf(b, "obj.add(%q, mapObj);\n", jsonName)
	b.WriteString("}\n")
}

func writeToJsonOneOfField(b *strings.Builder, field model.Field, javaName, jsonName string, crossHelpers map[string]string) {
	if field.IsEnum {
		toFunc := enumJsonValueFunc(field.Type, field.TypePackage, crossHelpers, "ToJsonValue")
		fmt.Fprintf(b, "if (msg.get%sValue() != 0) {\n", javaName)
		fmt.Fprintf(b, "obj.add(%q, %s(msg.get%sValue()));\n", jsonName, toFunc, javaName)
		b.WriteString("}\n")
	} else if field.IsMessage {
		if isWellKnownTypePackage(field.TypePackage) {
			fmt.Fprintf(b, "if (msg.has%s()) {\n", javaName)
			fmt.Fprintf(b, "obj.add(%q, gson.fromJson(JsonFormat.printer().print(msg.get%s()), JsonElement.class));\n", jsonName, javaName)
			b.WriteString("}\n")
		} else {
			toFunc := msgToJsonFunc(field, crossHelpers)
			fmt.Fprintf(b, "if (msg.has%s()) {\n", javaName)
			fmt.Fprintf(b, "obj.add(%q, gson.fromJson(%s(msg.get%s()), JsonElement.class));\n", jsonName, toFunc, javaName)
			b.WriteString("}\n")
		}
	} else {
		// Scalar oneof
		writeToJsonScalarField(b, field, javaName, jsonName)
	}
}

func writeToJsonScalarField(b *strings.Builder, field model.Field, javaName, jsonName string) {
	if field.IsRepeated {
		fmt.Fprintf(b, "if (msg.get%sCount() > 0) {\n", javaName)
		b.WriteString("JsonArray arr = new JsonArray();\n")
		fmt.Fprintf(b, "for (int i = 0; i < msg.get%sCount(); i++) {\n", javaName)
		if field.Type == "bytes" {
			fmt.Fprintf(b, "arr.add(Base64.getEncoder().encodeToString(msg.get%s(i).toByteArray()));\n", javaName)
		} else {
			fmt.Fprintf(b, "arr.add(%s);\n", javaJsonIntWrite(field.Type, fmt.Sprintf("msg.get%s(i)", javaName)))
		}
		b.WriteString("}\n")
		fmt.Fprintf(b, "obj.add(%q, arr);\n", jsonName)
		b.WriteString("}\n")
	} else {
		var cond, value string
		switch field.Type {
		case "string":
			cond, value = fmt.Sprintf("!msg.get%s().isEmpty()", javaName), fmt.Sprintf("msg.get%s()", javaName)
		case "bool":
			cond, value = fmt.Sprintf("msg.get%s()", javaName), fmt.Sprintf("msg.get%s()", javaName)
		case "bytes":
			cond, value = fmt.Sprintf("!msg.get%s().isEmpty()", javaName), fmt.Sprintf("Base64.getEncoder().encodeToString(msg.get%s().toByteArray())", javaName)
		default:
			// Numeric types — emit if non-zero
			cond, value = fmt.Sprintf("msg.get%s() != 0", javaName), javaJsonIntWrite(field.Type, fmt.Sprintf("msg.get%s()", javaName))
		}
		// A field with presence (optional, or a oneof member) is written when
		// it is set, at its default too, as Go and Rust write it.
		if field.IsOptional || field.IsOneOf {
			cond = fmt.Sprintf("msg.has%s()", javaName)
		}
		fmt.Fprintf(b, "if (%s) {\n", cond)
		fmt.Fprintf(b, "obj.addProperty(%q, %s);\n", jsonName, value)
		b.WriteString("}\n")
	}
}

// javaJsonIntWrite returns the JSON number to write for the value v of
// protoType: an unsigned integer's unsigned value, which Java holds in a
// signed int or long, so a uint32 above 2^31-1 is not written as a negative
// number that javaJsonScalarRead, Go and Rust refuse; any other value as it is.
func javaJsonIntWrite(protoType, v string) string {
	switch protoType {
	case "uint32", "fixed32":
		return "Integer.toUnsignedLong(" + v + ")"
	case "uint64", "fixed64":
		return "new java.math.BigInteger(Long.toUnsignedString(" + v + "))"
	default:
		return v
	}
}

// protoTypeToJavaBoxed returns Java boxed types for map iteration.
func protoTypeToJavaBoxed(protoType string) string {
	switch protoType {
	case "string":
		return "String"
	case "int32", "sint32", "sfixed32", "fixed32", "uint32":
		return "Integer"
	case "int64", "sint64", "sfixed64", "fixed64", "uint64":
		return "Long"
	case "float":
		return "Float"
	case "double":
		return "Double"
	case "bool":
		return "Boolean"
	default:
		return "String"
	}
}

// writeMessageSerialization writes serialization methods for a single message type.
// Field-by-field JSON walking for parity with Go's serial.go — no JsonFormat.parser().
func writeMessageSerialization(b *strings.Builder, msg model.Message, outerClassName string, crossHelpers map[string]string, utilsClass string) {
	fullTypeName := outerClassName + "." + msg.Name
	lowerName := strutil.ToLowerFirst(msg.Name)

	// toJson method — field-by-field serialization using xxxToString for enums, xxxToJson for messages
	fmt.Fprintf(b, "public static String %sToJson(%s msg) throws ProtoException {\n", lowerName, fullTypeName)
	b.WriteString("if (msg == null) {\n")
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"%s is null\");\n", msg.Name)
	b.WriteString("}\n")
	b.WriteString("try {\n")
	b.WriteString("Gson gson = new Gson();\n")
	b.WriteString("JsonObject obj = new JsonObject();\n")
	for _, field := range msg.Fields {
		writeToJsonFieldAssignment(b, field, fullTypeName, crossHelpers)
	}
	b.WriteString("return gson.toJson(obj);\n")
	b.WriteString("} catch (ProtoException e) {\n")
	b.WriteString("throw e;\n")
	b.WriteString("} catch (Exception e) {\n")
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INTERNAL, \"Failed to serialize %s to JSON: \" + e.getMessage(), e);\n", msg.Name)
	b.WriteString("}\n")
	b.WriteString("}\n")

	// toJsonPretty method — same as toJson (pretty formatting done by Gson)
	fmt.Fprintf(b, "public static String %sToJsonPretty(%s msg) throws ProtoException {\n", lowerName, fullTypeName)
	b.WriteString("if (msg == null) {\n")
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"%s is null\");\n", msg.Name)
	b.WriteString("}\n")
	b.WriteString("try {\n")
	b.WriteString("Gson gson = new GsonBuilder().setPrettyPrinting().create();\n")
	b.WriteString("JsonObject obj = new JsonObject();\n")
	for _, field := range msg.Fields {
		writeToJsonFieldAssignment(b, field, fullTypeName, crossHelpers)
	}
	b.WriteString("return gson.toJson(obj);\n")
	b.WriteString("} catch (ProtoException e) {\n")
	b.WriteString("throw e;\n")
	b.WriteString("} catch (Exception e) {\n")
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INTERNAL, \"Failed to serialize %s to JSON: \" + e.getMessage(), e);\n", msg.Name)
	b.WriteString("}\n")
	b.WriteString("}\n")

	// toBinary method (unchanged)
	fmt.Fprintf(b, "public static byte[] %sToBinary(%s msg) throws ProtoException {\n", lowerName, fullTypeName)
	b.WriteString("if (msg == null) {\n")
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"%s is null\");\n", msg.Name)
	b.WriteString("}\n")
	b.WriteString("return msg.toByteArray();\n")
	b.WriteString("}\n")

	// fromBytes method (unchanged - delegates to fromJson/fromYaml/etc)
	fmt.Fprintf(b, "public static %s %sFromBytes(byte[] data) throws ProtoException {\n", fullTypeName, lowerName)
	b.WriteString("if (data == null || data.length == 0) {\n")
	b.WriteString("throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"data is null or empty\");\n")
	b.WriteString("}\n")
	b.WriteString("String dataStr = new String(data).trim();\n")
	b.WriteString("if (dataStr.isEmpty()) {\n")
	b.WriteString("throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"empty data after trimming\");\n")
	b.WriteString("}\n")
	b.WriteString("if (dataStr.startsWith(\"{\") || dataStr.startsWith(\"[\")) {\n")
	b.WriteString("try {\n")
	fmt.Fprintf(b, "return %sFromJson(dataStr);\n", lowerName)
	b.WriteString("} catch (Exception e) {\n")
	b.WriteString("// Fall through to try other formats\n")
	b.WriteString("}\n")
	b.WriteString("}\n")
	b.WriteString("if (dataStr.contains(\":\") && !dataStr.contains(\"=\")) {\n")
	b.WriteString("try {\n")
	fmt.Fprintf(b, "return %sFromYaml(dataStr);\n", lowerName)
	b.WriteString("} catch (Exception e) {\n")
	b.WriteString("// Fall through to try other formats\n")
	b.WriteString("}\n")
	b.WriteString("}\n")
	b.WriteString("if (dataStr.contains(\"=\")) {\n")
	b.WriteString("try {\n")
	fmt.Fprintf(b, "return %sFromToml(dataStr);\n", lowerName)
	b.WriteString("} catch (Exception e) {\n")
	b.WriteString("// Fall through to try binary\n")
	b.WriteString("}\n")
	b.WriteString("}\n")
	b.WriteString("try {\n")
	fmt.Fprintf(b, "return %sFromBinary(data);\n", lowerName)
	b.WriteString("} catch (Exception e) {\n")
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INTERNAL, \"Failed to parse %s: unsupported format or invalid data: \" + e.getMessage(), e);\n", msg.Name)
	b.WriteString("}\n")
	b.WriteString("}\n")

	// fromFile method — reads a file and delegates to fromBytes. A service reads
	// its Secrets this way from SECRETS_PATH, never from environment variables.
	fmt.Fprintf(b, "public static %s %sFromFile(String path) throws ProtoException {\n", fullTypeName, lowerName)
	b.WriteString("byte[] data;\n")
	b.WriteString("try {\n")
	b.WriteString("data = java.nio.file.Files.readAllBytes(java.nio.file.Path.of(path));\n")
	b.WriteString("} catch (java.io.IOException | java.nio.file.InvalidPathException e) {\n")
	b.WriteString("throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"reading \" + path + \": \" + e.getMessage(), e);\n")
	b.WriteString("}\n")
	b.WriteString("try {\n")
	fmt.Fprintf(b, "return %sFromBytes(data);\n", lowerName)
	b.WriteString("} catch (ProtoException e) {\n")
	b.WriteString("throw new ProtoException(e.getCode(), \"parsing \" + path + \": \" + e.getMessage(), e);\n")
	b.WriteString("}\n")
	b.WriteString("}\n")

	// fromJson method — field-by-field JSON walking. No JsonFormat.parser().
	// Parity with Go's FromJSON: parse with Gson, walk each field, use parseXxx
	// for enums and xxxFromJson for nested messages.
	fmt.Fprintf(b, "public static %s %sFromJson(String json) throws ProtoException {\n", fullTypeName, lowerName)
	b.WriteString("if (json == null || json.isEmpty()) {\n")
	b.WriteString("throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"json is null or empty\");\n")
	b.WriteString("}\n")
	b.WriteString("try {\n")
	fmt.Fprintf(b, "%s.Builder builder = %s.newBuilder();\n", fullTypeName, fullTypeName)
	// Strictly, as Go and Rust read it (jsonReadObject), a message with no
	// fields included.
	if len(msg.Fields) == 0 {
		b.WriteString("jsonReadObject(json);\n")
	} else {
		b.WriteString("JsonObject obj = jsonReadObject(json);\n")
		// A oneof's members count as they are read: a second one fails, as in
		// Go and Rust, where the builder kept the last (AP-21, tacplus#1295).
		for _, oneof := range javaOneofNames(msg) {
			fmt.Fprintf(b, "int %s = 0;\n", javaOneofCounter(oneof))
		}
		for _, field := range msg.Fields {
			writeFromJsonFieldAssignment(b, field, fullTypeName, crossHelpers)
		}
	}
	b.WriteString("return builder.build();\n")
	b.WriteString("} catch (ProtoException e) {\n")
	b.WriteString("throw e;\n")
	b.WriteString("} catch (Exception e) {\n")
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"Failed to parse %s from JSON: \" + e.getMessage(), e);\n", msg.Name)
	b.WriteString("}\n")
	b.WriteString("}\n")

	writeJsonStrict(b, msg, fullTypeName, lowerName, crossHelpers, utilsClass)

	// fromBinary method (unchanged)
	fmt.Fprintf(b, "public static %s %sFromBinary(byte[] data) throws ProtoException {\n", fullTypeName, lowerName)
	b.WriteString("if (data == null || data.length == 0) {\n")
	b.WriteString("throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"data is null or empty\");\n")
	b.WriteString("}\n")
	b.WriteString("try {\n")
	fmt.Fprintf(b, "return %s.parseFrom(data);\n", fullTypeName)
	b.WriteString("} catch (InvalidProtocolBufferException e) {\n")
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"Failed to parse %s from binary: \" + e.getMessage(), e);\n", msg.Name)
	b.WriteString("}\n")
	b.WriteString("}\n")

	// toYaml method — uses toJson for enum correctness
	fmt.Fprintf(b, "public static String %sToYaml(%s msg) throws ProtoException {\n", lowerName, fullTypeName)
	b.WriteString("if (msg == null) {\n")
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"%s is null\");\n", msg.Name)
	b.WriteString("}\n")
	b.WriteString("try {\n")
	fmt.Fprintf(b, "String json = %sToJson(msg);\n", lowerName)
	b.WriteString("Gson gson = new Gson();\n")
	// TypeToken provides full generic type info, so no unchecked cast needed
	b.WriteString("Map<String, Object> map = gson.fromJson(json, new com.google.gson.reflect.TypeToken<Map<String, Object>>(){}.getType());\n")
	b.WriteString("Yaml yaml = new Yaml();\n")
	b.WriteString("return yaml.dump(map);\n")
	b.WriteString("} catch (ProtoException e) {\n")
	b.WriteString("throw e;\n")
	b.WriteString("} catch (Exception e) {\n")
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INTERNAL, \"Failed to serialize %s to YAML: \" + e.getMessage(), e);\n", msg.Name)
	b.WriteString("}\n")
	b.WriteString("}\n")

	// fromYaml method (unchanged — already delegates to fromJson)
	fmt.Fprintf(b, "public static %s %sFromYaml(String yamlStr) throws ProtoException {\n", fullTypeName, lowerName)
	b.WriteString("if (yamlStr == null || yamlStr.isEmpty()) {\n")
	b.WriteString("throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"yamlStr is null or empty\");\n")
	b.WriteString("}\n")
	b.WriteString("try {\n")
	b.WriteString("Yaml yaml = new Yaml();\n")
	b.WriteString("@SuppressWarnings(\"unchecked\")\n")
	b.WriteString("Map<String, Object> map = (Map<String, Object>) yaml.load(yamlStr);\n")
	b.WriteString("Gson gson = new Gson();\n")
	b.WriteString("String json = gson.toJson(map);\n")
	fmt.Fprintf(b, "return %sFromJson(json);\n", lowerName)
	b.WriteString("} catch (ProtoException e) {\n")
	b.WriteString("throw e;\n")
	b.WriteString("} catch (Exception e) {\n")
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INTERNAL, \"Failed to parse %s from YAML: \" + e.getMessage(), e);\n", msg.Name)
	b.WriteString("}\n")
	b.WriteString("}\n")

	// toToml method — uses toJson for enum correctness
	fmt.Fprintf(b, "public static String %sToToml(%s msg) throws ProtoException {\n", lowerName, fullTypeName)
	b.WriteString("if (msg == null) {\n")
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"%s is null\");\n", msg.Name)
	b.WriteString("}\n")
	b.WriteString("try {\n")
	fmt.Fprintf(b, "String json = %sToJson(msg);\n", lowerName)
	b.WriteString("Gson gson = new Gson();\n")
	// TypeToken provides full generic type info, so no unchecked cast needed
	b.WriteString("Map<String, Object> map = gson.fromJson(json, new com.google.gson.reflect.TypeToken<Map<String, Object>>(){}.getType());\n")
	b.WriteString("StringBuilder toml = new StringBuilder();\n")
	b.WriteString("if (map == null || map.isEmpty()) {\n")
	fmt.Fprintf(b, "return \"# Empty %s\\n\";\n", msg.Name)
	b.WriteString("}\n")
	b.WriteString("for (Map.Entry<String, Object> entry : map.entrySet()) {\n")
	b.WriteString("toml.append(entry.getKey()).append(\" = \");\n")
	b.WriteString("if (entry.getValue() instanceof String) {\n")
	b.WriteString("toml.append(\"\\\"\").append(entry.getValue()).append(\"\\\"\");\n")
	b.WriteString("} else {\n")
	b.WriteString("toml.append(entry.getValue());\n")
	b.WriteString("}\n")
	b.WriteString("toml.append(\"\\n\");\n")
	b.WriteString("}\n")
	b.WriteString("return toml.toString();\n")
	b.WriteString("} catch (ProtoException e) {\n")
	b.WriteString("throw e;\n")
	b.WriteString("} catch (Exception e) {\n")
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INTERNAL, \"Failed to serialize %s to TOML: \" + e.getMessage(), e);\n", msg.Name)
	b.WriteString("}\n")
	b.WriteString("}\n")

	// fromToml method (unchanged — already delegates to fromJson)
	fmt.Fprintf(b, "public static %s %sFromToml(String tomlStr) throws ProtoException {\n", fullTypeName, lowerName)
	b.WriteString("if (tomlStr == null || tomlStr.isEmpty()) {\n")
	b.WriteString("throw new ProtoException(ProtoException.INVALID_ARGUMENT, \"tomlStr is null or empty\");\n")
	b.WriteString("}\n")
	b.WriteString("try {\n")
	b.WriteString("Toml toml = new Toml().read(tomlStr);\n")
	b.WriteString("Map<String, Object> map = toml.toMap();\n")
	b.WriteString("Gson gson = new Gson();\n")
	b.WriteString("String json = gson.toJson(map);\n")
	fmt.Fprintf(b, "return %sFromJson(json);\n", lowerName)
	b.WriteString("} catch (ProtoException e) {\n")
	b.WriteString("throw e;\n")
	b.WriteString("} catch (Exception e) {\n")
	fmt.Fprintf(b, "throw new ProtoException(ProtoException.INTERNAL, \"Failed to parse %s from TOML: \" + e.getMessage(), e);\n", msg.Name)
	b.WriteString("}\n")
	b.WriteString("}\n")
}

// writeFromMap writes static fromMap/toMap methods into the Helpers class
func writeFromMap(b *strings.Builder, pf model.ProtoFile, outerClassName string) {
	for _, msg := range pf.Messages {
		if msg.ParamMapConfig != nil {
			writeFromMapMethods(b, msg, pf, msgOuterClass(msg, outerClassName))
		}
	}
}

// writeFromMapMethods writes fromMap and toMap methods for a single message
func writeFromMapMethods(b *strings.Builder, msg model.Message, pf model.ProtoFile, outerClassName string) {
	config := msg.ParamMapConfig
	keyEnumType := config.KeyEnum

	// Find the key enum
	var keyEnum *model.Enum
	for i := range pf.Enums {
		if pf.Enums[i].Name == keyEnumType {
			keyEnum = &pf.Enums[i]
			break
		}
	}

	if keyEnum == nil {
		return
	}

	// Build a map of enum value name -> json_return_value
	enumValueToJsonValue := make(map[string]string)
	for _, enumVal := range keyEnum.Values {
		if enumVal.JsonValue != "" {
			enumValueToJsonValue[enumVal.Name] = enumVal.JsonValue
		}
	}

	// Generate fromMap method
	fmt.Fprintf(b, "public static %s.%s.Builder %sFromMap(Map<String, String> params) throws ProtoException {\n",
		outerClassName, msg.Name, strutil.ToLowerFirst(msg.Name))
	fmt.Fprintf(b, "%s.%s.Builder builder = %s.%s.newBuilder();\n", outerClassName, msg.Name, outerClassName, msg.Name)

	b.WriteString("for (Map.Entry<String, String> entry : params.entrySet()) {\n")
	b.WriteString("String key = entry.getKey();\n")
	b.WriteString("String value = entry.getValue();\n")

	fmt.Fprintf(b, "%s.%s paramKey;\n", outerClassName, keyEnumType)
	b.WriteString("try {\n")
	fmt.Fprintf(b, "paramKey = %s.%s.valueOf(key.toUpperCase().replace('-', '_'));\n", outerClassName, keyEnumType)
	b.WriteString("} catch (IllegalArgumentException e) {\n")
	if config.Strict {
		b.WriteString("throw new ProtoException(ProtoException.INVALID_ARGUMENT,\"Invalid parameter key: \" + key);\n")
	} else {
		b.WriteString("continue; // Ignore unknown keys in non-strict mode\n")
	}
	b.WriteString("}\n")

	b.WriteString("switch (paramKey) {\n")

	for _, field := range msg.Fields {
		if field.ParamKey == "" {
			continue
		}

		fmt.Fprintf(b, "case %s -> {\n", field.ParamKey)

		setterName := "set" + javaFieldNameUpper(field.Name)

		isEnum := field.IsEnum || isEnumType(field.Type, pf.Enums)

		if field.IsRepeated {
			b.WriteString("if (value != null && !value.isEmpty()) {\n")
			if isEnum {
				b.WriteString("String[] parts = value.split(\",\");\n")
				b.WriteString("for (String part : parts) {\n")
				b.WriteString("try {\n")
				fmt.Fprintf(b, "builder.add%s(%s.%s.valueOf(part.toUpperCase().replace('-', '_')));\n",
					javaFieldNameUpper(field.Name), outerClassName, field.Type)
				b.WriteString("} catch (IllegalArgumentException e) {\n")
				b.WriteString("// Ignore invalid enum values\n")
				b.WriteString("}\n")
				b.WriteString("}\n")
			} else {
				fmt.Fprintf(b, "builder.addAll%s(Arrays.asList(value.split(\",\")));\n",
					javaFieldNameUpper(field.Name))
			}
			b.WriteString("}\n")
		} else if isEnum {
			b.WriteString("try {\n")
			fmt.Fprintf(b, "builder.%s(%s.%s.valueOf(value.toUpperCase().replace('-', '_')));\n",
				setterName, outerClassName, field.Type)
			b.WriteString("} catch (IllegalArgumentException e) {\n")
			b.WriteString("// Ignore invalid enum values\n")
			b.WriteString("}\n")
		} else if isIntegerType(field.Type) {
			b.WriteString("try {\n")
			if field.Type == "int64" {
				fmt.Fprintf(b, "builder.%s(Long.parseLong(value));\n", setterName)
			} else {
				fmt.Fprintf(b, "builder.%s(Integer.parseInt(value));\n", setterName)
			}
			b.WriteString("} catch (NumberFormatException e) {\n")
			b.WriteString("// Ignore invalid numbers\n")
			b.WriteString("}\n")
		} else if isFloatType(field.Type) {
			b.WriteString("try {\n")
			fmt.Fprintf(b, "builder.%s(Double.parseDouble(value));\n", setterName)
			b.WriteString("} catch (NumberFormatException e) {\n")
			b.WriteString("// Ignore invalid numbers\n")
			b.WriteString("}\n")
		} else {
			fmt.Fprintf(b, "builder.%s(value);\n", setterName)
		}
		b.WriteString("}\n") // close case arrow block
	}

	b.WriteString("default -> {\n")
	b.WriteString("// Unknown enum value\n")
	b.WriteString("}\n")
	b.WriteString("}\n")
	b.WriteString("}\n")
	b.WriteString("return builder;\n")
	b.WriteString("}\n")

	// Generate toMap method
	fmt.Fprintf(b, "public static Map<String, String> %sToMap(%s.%s m) {\n",
		strutil.ToLowerFirst(msg.Name), outerClassName, msg.Name)
	b.WriteString("Map<String, String> result = new HashMap<>();\n")
	b.WriteString("if (m == null) {\n")
	b.WriteString("return result;\n")
	b.WriteString("}\n")

	for _, field := range msg.Fields {
		if field.ParamKey == "" {
			continue
		}

		jsonKey, hasJsonKey := enumValueToJsonValue[field.ParamKey]
		if !hasJsonKey {
			continue
		}

		getterName := "get" + javaFieldNameUpper(field.Name)

		isEnum := field.IsEnum || isEnumType(field.Type, pf.Enums)

		if field.IsRepeated {
			getterListName := getterName + "List"
			fmt.Fprintf(b, "if (!m.%s().isEmpty()) {\n", getterListName)
			if isEnum {
				fmt.Fprintf(b, "result.put(\"%s\", m.%s().stream()\n", jsonKey, getterListName)
				b.WriteString(".map(e -> e.name().toLowerCase().replace('_', '-'))\n")
				b.WriteString(".collect(Collectors.joining(\",\")));\n")
			} else {
				fmt.Fprintf(b, "result.put(\"%s\", String.join(\",\", m.%s()));\n", jsonKey, getterListName)
			}
			b.WriteString("}\n")
		} else if isEnum {
			fmt.Fprintf(b, "if (m.has%s() && m.%s() != %s.%s.UNRECOGNIZED) {\n",
				javaFieldNameUpper(field.Name), getterName,
				outerClassName, field.Type)
			fmt.Fprintf(b, "result.put(\"%s\", m.%s().name().toLowerCase().replace('_', '-'));\n", jsonKey, getterName)
			b.WriteString("}\n")
		} else if strings.Contains(field.Type, "int") || strings.Contains(field.Type, "double") || strings.Contains(field.Type, "float") { // proto scalar type names (int32, int64, sint32, double, float)
			fmt.Fprintf(b, "if (m.has%s()) {\n", javaFieldNameUpper(field.Name))
			fmt.Fprintf(b, "result.put(\"%s\", String.valueOf(m.%s()));\n", jsonKey, getterName)
			b.WriteString("}\n")
		} else {
			fmt.Fprintf(b, "if (m.has%s() && !m.%s().isEmpty()) {\n",
				javaFieldNameUpper(field.Name), getterName)
			fmt.Fprintf(b, "result.put(\"%s\", m.%s());\n", jsonKey, getterName)
			b.WriteString("}\n")
		}
	}

	b.WriteString("return result;\n")
	b.WriteString("}\n")
}

// hasDefaultHostAnnotation returns true if any field in any message has a default_host annotation.
func hasDefaultHostAnnotation(pf model.ProtoFile) bool {
	for _, msg := range pf.Messages {
		for _, field := range msg.Fields {
			if av, ok := field.Annotations["default_host"]; ok && av.HostValue != nil {
				return true
			}
		}
	}
	return false
}

// messagesWithDefaults returns the set of messages across all parsed files that
// have defaults, keyed by model.DefaultsKey. A message has defaults if it has
// direct default annotations on its fields, if it has assert_required message
// fields (which need nil-initialization), or if it has a non-repeated, non-map
// message field whose type (same package or another) has defaults.
func messagesWithDefaults(allFiles []model.ProtoFile) map[string]bool {
	direct := make(map[string]bool)
	for _, pf := range allFiles {
		for _, msg := range pf.Messages {
			for _, field := range msg.Fields {
				for _, key := range defaultAnnotationKeys {
					if _, ok := field.Annotations[key]; ok {
						direct[model.DefaultsKey(pf.Package, msg.Name)] = true
					}
				}
				if _, ok := field.Annotations["default_const"]; ok {
					direct[model.DefaultsKey(pf.Package, msg.Name)] = true
				}
				// assert_required on message fields — Defaults must initialize nil fields
				if field.IsMessage && !field.IsRepeated && !field.IsMap && !field.IsOneOf && field.TypePackage == "" {
					if _, ok := field.Annotations["assert_required"]; ok {
						direct[model.DefaultsKey(pf.Package, msg.Name)] = true
					}
				}
			}
		}
	}

	return model.ExpandDefaults(allFiles, direct)
}

// writeTypeDefaults writes type defaults methods that apply default values to message builders
func writeTypeDefaults(b *strings.Builder, pf model.ProtoFile, outerClassName string, config *tactype.Config, hasDefaults map[string]bool) {
	crossHelpers := buildCrossPackageHelpersMap(pf, config)
	dupFields := findDuplicateDefaultFields(pf.Messages)

	for _, msg := range pf.Messages {
		fullTypeName := msgOuterClass(msg, outerClassName) + "." + msg.Name

		fmt.Fprintf(b, "/** Applies default values to zero-valued fields of %s. */\n", msg.Name)
		fmt.Fprintf(b, "public static %s.Builder %sDefaults(%s msg) {\n",
			fullTypeName, strutil.ToLowerFirst(msg.Name), fullTypeName)
		fmt.Fprintf(b, "if (msg == null) { return null; }\n")
		fmt.Fprintf(b, "%s.Builder builder = msg.toBuilder();\n", fullTypeName)

		// Direct field defaults
		for _, field := range msg.Fields {
			for _, annKey := range defaultAnnotationKeys {
				_, ok := field.Annotations[annKey]
				if !ok {
					continue
				}

				javaFieldName := javaFieldNameUpper(field.Name)
				getterName := "get" + javaFieldName
				constName := strutil.DefaultConstName(msg.Name, field.Name, dupFields)
				setterName := "set" + javaFieldName

				switch annKey {
				case "default_string":
					fmt.Fprintf(b, "if (msg.%s().isEmpty()) {\n", getterName)
					fmt.Fprintf(b, "builder.%s(Helpers.%s);\n", setterName, constName)
					b.WriteString("}\n")
				case "default_int":
					fmt.Fprintf(b, "if (msg.%s() == 0) {\n", getterName)
					if field.Type == "int32" || field.Type == "uint32" || field.Type == "sint32" || field.Type == "fixed32" || field.Type == "sfixed32" {
						fmt.Fprintf(b, "builder.%s((int) Helpers.%s);\n", setterName, constName)
					} else {
						fmt.Fprintf(b, "builder.%s(Helpers.%s);\n", setterName, constName)
					}
					b.WriteString("}\n")
				case "default_float":
					fmt.Fprintf(b, "if (msg.%s() == 0.0) {\n", getterName)
					fmt.Fprintf(b, "builder.%s(Helpers.%s);\n", setterName, constName)
					b.WriteString("}\n")
				case "default_bool":
					fmt.Fprintf(b, "if (!msg.%s()) {\n", getterName)
					fmt.Fprintf(b, "builder.%s(Helpers.%s);\n", setterName, constName)
					b.WriteString("}\n")
				case "default_host":
					av := field.Annotations[annKey]
					if av.HostValue != nil {
						fmt.Fprintf(b, "if (!msg.has%s()) {\n", javaFieldName)
						fmt.Fprintf(b, "builder.%s(HostOuterClass.Host.newBuilder().setHost(%q).setPort(%d).build());\n",
							setterName, av.HostValue.Host, av.HostValue.Port)
						b.WriteString("}\n")
					}
				}
			}

			// default_const: references a file-level constant by name
			if av, ok := field.Annotations["default_const"]; ok {
				refName := av.StringValue // e.g., "DEFAULT_PORT"
				javaFieldName := javaFieldNameUpper(field.Name)
				getterName := "get" + javaFieldName
				setterName := "set" + javaFieldName

				// Determine type from the file-level constant
				constType := ""
				for _, c := range pf.Constants {
					if c.Name == refName {
						constType = c.Type
						break
					}
				}

				switch constType {
				case "String", "string":
					fmt.Fprintf(b, "if (msg.%s().isEmpty()) {\n", getterName)
					fmt.Fprintf(b, "builder.%s(Helpers.%s);\n", setterName, refName)
					b.WriteString("}\n")
				default: // int64/long, float64/double
					fmt.Fprintf(b, "if (msg.%s() == 0) {\n", getterName)
					if field.Type == "int32" || field.Type == "uint32" || field.Type == "sint32" || field.Type == "fixed32" || field.Type == "sfixed32" {
						fmt.Fprintf(b, "builder.%s((int) Helpers.%s);\n", setterName, refName)
					} else {
						fmt.Fprintf(b, "builder.%s(Helpers.%s);\n", setterName, refName)
					}
					b.WriteString("}\n")
				}
			}
		}

		// Sub-message defaults (including assert_required initialization)
		for _, field := range msg.Fields {
			if field.IsOneOf || field.IsRepeated || field.IsMap || !field.IsMessage {
				continue
			}

			_, isRequired := field.Annotations["assert_required"]
			if field.TypePackage != "" {
				// Cross-package sub-message: apply its defaults when present, through the
				// other package's Helpers. assert_required initialization stays same-package.
				if !isRequired && hasDefaults[model.DefaultsKey(field.TypePackage, field.Type)] {
					javaFieldName := javaFieldNameUpper(field.Name)
					fmt.Fprintf(b, "if (msg.has%s()) {\n", javaFieldName)
					fmt.Fprintf(b, "builder.set%s(%s.%sDefaults(msg.get%s()).build());\n",
						javaFieldName, crossHelpers[field.TypePackage], strutil.ToLowerFirst(field.Type), javaFieldName)
					b.WriteString("}\n")
				}
				continue
			}
			transitive := hasDefaults[model.DefaultsKey(pf.Package, field.Type)]

			if !isRequired && !transitive {
				continue
			}

			javaFieldName := javaFieldNameUpper(field.Name)
			subFullType := fullTypeName[:strings.LastIndex(fullTypeName, ".")] + "." + field.Type

			if isRequired {
				// assert_required: initialize if not set, then apply defaults
				fmt.Fprintf(b, "if (!msg.has%s()) {\n", javaFieldName)
				fmt.Fprintf(b, "builder.set%s(%s.getDefaultInstance());\n", javaFieldName, subFullType)
				b.WriteString("}\n")
				if transitive {
					// Re-read from builder since we may have just set the default
					fmt.Fprintf(b, "builder.set%s(%sDefaults(builder.get%s()).build());\n",
						javaFieldName, strutil.ToLowerFirst(field.Type), javaFieldName)
				}
			} else {
				// Optional: only apply defaults if already set
				fmt.Fprintf(b, "if (msg.has%s()) {\n", javaFieldName)
				fmt.Fprintf(b, "builder.set%s(%sDefaults(msg.get%s()).build());\n",
					javaFieldName, strutil.ToLowerFirst(field.Type), javaFieldName)
				b.WriteString("}\n")
			}
		}

		b.WriteString("return builder;\n")
		b.WriteString("}\n")
	}
}

// writeTypeUndefaults generates the inverse of writeTypeDefaults: resets fields
// that match their default values back to zero so only user overrides are persisted.
func writeTypeUndefaults(b *strings.Builder, pf model.ProtoFile, outerClassName string, hasDefaults map[string]bool) {
	dupFields := findDuplicateDefaultFields(pf.Messages)

	for _, msg := range pf.Messages {
		fullTypeName := msgOuterClass(msg, outerClassName) + "." + msg.Name

		fmt.Fprintf(b, "/** Resets %s fields that match defaults back to zero for minimal persistence. */\n", msg.Name)
		fmt.Fprintf(b, "public static %s.Builder %sUndefaults(%s msg) {\n",
			fullTypeName, strutil.ToLowerFirst(msg.Name), fullTypeName)
		fmt.Fprintf(b, "if (msg == null) { return null; }\n")
		fmt.Fprintf(b, "%s.Builder builder = msg.toBuilder();\n", fullTypeName)

		for _, field := range msg.Fields {
			for _, annKey := range defaultAnnotationKeys {
				_, ok := field.Annotations[annKey]
				if !ok {
					continue
				}

				javaFieldName := javaFieldNameUpper(field.Name)
				getterName := "get" + javaFieldName
				constName := strutil.DefaultConstName(msg.Name, field.Name, dupFields)
				setterName := "set" + javaFieldName
				clearName := "clear" + javaFieldName

				switch annKey {
				case "default_string":
					fmt.Fprintf(b, "if (msg.%s().equals(Helpers.%s)) {\n", getterName, constName)
					fmt.Fprintf(b, "builder.%s();\n", clearName)
					b.WriteString("}\n")
				case "default_int":
					fmt.Fprintf(b, "if (msg.%s() == Helpers.%s) {\n", getterName, constName)
					fmt.Fprintf(b, "builder.%s(0);\n", setterName)
					b.WriteString("}\n")
				case "default_float":
					fmt.Fprintf(b, "if (msg.%s() == Helpers.%s) {\n", getterName, constName)
					fmt.Fprintf(b, "builder.%s(0.0);\n", setterName)
					b.WriteString("}\n")
				case "default_bool":
					fmt.Fprintf(b, "if (msg.%s() == Helpers.%s) {\n", getterName, constName)
					fmt.Fprintf(b, "builder.%s(false);\n", setterName)
					b.WriteString("}\n")
				case "default_host":
					av := field.Annotations[annKey]
					if av.HostValue != nil {
						fmt.Fprintf(b, "if (msg.has%s() && msg.%s().getHost().equals(%q) && msg.%s().getPort() == %d) {\n",
							javaFieldName, getterName, av.HostValue.Host, getterName, av.HostValue.Port)
						fmt.Fprintf(b, "builder.%s();\n", clearName)
						b.WriteString("}\n")
					}
				}
			}

			// default_const: references a file-level constant by name
			if av, ok := field.Annotations["default_const"]; ok {
				refName := av.StringValue
				javaFieldName := javaFieldNameUpper(field.Name)
				getterName := "get" + javaFieldName
				setterName := "set" + javaFieldName
				clearName := "clear" + javaFieldName

				constType := ""
				for _, c := range pf.Constants {
					if c.Name == refName {
						constType = c.Type
						break
					}
				}

				switch constType {
				case "String", "string":
					fmt.Fprintf(b, "if (msg.%s().equals(Helpers.%s)) {\n", getterName, refName)
					fmt.Fprintf(b, "builder.%s();\n", clearName)
					b.WriteString("}\n")
				default:
					fmt.Fprintf(b, "if (msg.%s() == Helpers.%s) {\n", getterName, refName)
					fmt.Fprintf(b, "builder.%s(0);\n", setterName)
					b.WriteString("}\n")
				}
			}
		}

		// Sub-message undefaults
		for _, field := range msg.Fields {
			if field.IsOneOf || field.IsRepeated || field.IsMap || !field.IsMessage || field.TypePackage != "" {
				continue
			}
			if !hasDefaults[model.DefaultsKey(pf.Package, field.Type)] {
				continue
			}
			javaFieldName := javaFieldNameUpper(field.Name)
			fmt.Fprintf(b, "if (msg.has%s()) {\n", javaFieldName)
			fmt.Fprintf(b, "builder.set%s(%sUndefaults(msg.get%s()).build());\n",
				javaFieldName, strutil.ToLowerFirst(field.Type), javaFieldName)
			b.WriteString("}\n")
		}

		b.WriteString("return builder;\n")
		b.WriteString("}\n")
	}
}

// writeMerge generates merge methods for every message in the proto file.
// Each method fills zero-valued fields in dst from src. dst takes precedence.
// Returns a Builder so callers can chain .build().
func writeMerge(b *strings.Builder, pf model.ProtoFile, outerClassName string) {
	// Build set of messages that will have merge methods (non-empty fields)
	hasMerge := map[string]bool{}
	for _, msg := range pf.Messages {
		if len(msg.Fields) > 0 {
			hasMerge[msg.Name] = true
		}
	}

	for _, msg := range pf.Messages {
		if len(msg.Fields) == 0 {
			continue
		}

		fullTypeName := msgOuterClass(msg, outerClassName) + "." + msg.Name
		funcName := "merge" + msg.Name

		fmt.Fprintf(b, "public static %s.Builder %s(%s dst, %s src) {\n",
			fullTypeName, funcName, fullTypeName, fullTypeName)
		fmt.Fprintf(b, "%s.Builder builder = dst.toBuilder();\n", fullTypeName)

		// Collect oneof groups so we can handle them after scalar fields
		oneofGroups := map[string][]model.Field{} // oneofName -> fields
		var oneofOrder []string                   // preserve insertion order

		for _, field := range msg.Fields {
			// Skip oneof fields — handled below as groups
			if field.IsOneOf {
				if _, seen := oneofGroups[field.OneOfName]; !seen {
					oneofOrder = append(oneofOrder, field.OneOfName)
				}
				oneofGroups[field.OneOfName] = append(oneofGroups[field.OneOfName], field)
				continue
			}

			javaFieldName := javaFieldNameUpper(field.Name)
			getterName := "get" + javaFieldName
			setterName := "set" + javaFieldName

			switch {
			case field.IsMap:
				mapGetterName := "get" + javaFieldName + "Map"
				putAllName := "putAll" + javaFieldName
				putName := "put" + javaFieldName
				if field.MapValueIsMessage && field.MapValueTypePackage == "" && hasMerge[field.MapValueType] {
					// Map with same-package message value: merge matching entries
					subFuncName := "merge" + field.MapValueType
					javaKeyType := protoTypeToJavaBoxed(field.MapKeyType)
					fmt.Fprintf(b, "if (dst.%s().isEmpty()) { builder.%s(src.%s()); }\n",
						mapGetterName, putAllName, mapGetterName)
					fmt.Fprintf(b, "else { for (%s mk : src.%s().keySet()) {\n",
						javaKeyType, mapGetterName)
					fmt.Fprintf(b, "if (dst.%s().containsKey(mk)) { builder.%s(mk, %s(dst.%s().get(mk), src.%s().get(mk)).build()); }\n",
						mapGetterName, putName, subFuncName, mapGetterName, mapGetterName)
					fmt.Fprintf(b, "else { builder.%s(mk, src.%s().get(mk)); }\n",
						putName, mapGetterName)
					b.WriteString("} }\n")
				} else {
					fmt.Fprintf(b, "if (dst.%s().isEmpty()) { builder.%s(src.%s()); }\n",
						mapGetterName, putAllName, mapGetterName)
				}
			case field.IsRepeated:
				listGetterName := "get" + javaFieldName + "List"
				addAllName := "addAll" + javaFieldName
				fmt.Fprintf(b, "if (dst.%s().isEmpty()) { builder.%s(src.%s()); }\n",
					listGetterName, addAllName, listGetterName)
			case field.IsMessage:
				hasName := "has" + javaFieldName
				if field.TypePackage == "" && hasMerge[field.Type] {
					// Same-package message with merge method: recurse if both have it
					subFuncName := "merge" + field.Type
					fmt.Fprintf(b, "if (!dst.%s() && src.%s()) { builder.%s(src.%s()); }\n",
						hasName, hasName, setterName, getterName)
					fmt.Fprintf(b, "else if (dst.%s() && src.%s()) { builder.%s(%s(dst.%s(), src.%s()).build()); }\n",
						hasName, hasName, setterName, subFuncName, getterName, getterName)
				} else {
					// Cross-package or empty message: take src if dst doesn't have it
					fmt.Fprintf(b, "if (!dst.%s() && src.%s()) { builder.%s(src.%s()); }\n",
						hasName, hasName, setterName, getterName)
				}
			case field.IsEnum:
				valueGetterName := "get" + javaFieldName + "Value"
				valueSetter := "set" + javaFieldName + "Value"
				fmt.Fprintf(b, "if (dst.%s() == 0) { builder.%s(src.%s()); }\n",
					valueGetterName, valueSetter, valueGetterName)
			case field.Type == "string":
				fmt.Fprintf(b, "if (dst.%s().isEmpty()) { builder.%s(src.%s()); }\n",
					getterName, setterName, getterName)
			case field.Type == "bool":
				fmt.Fprintf(b, "if (!dst.%s()) { builder.%s(src.%s()); }\n",
					getterName, setterName, getterName)
			case field.Type == "bytes":
				fmt.Fprintf(b, "if (dst.%s().isEmpty()) { builder.%s(src.%s()); }\n",
					getterName, setterName, getterName)
			case isIntegerType(field.Type):
				fmt.Fprintf(b, "if (dst.%s() == 0) { builder.%s(src.%s()); }\n",
					getterName, setterName, getterName)
			case isFloatType(field.Type):
				fmt.Fprintf(b, "if (dst.%s() == 0.0) { builder.%s(src.%s()); }\n",
					getterName, setterName, getterName)
			}
		}

		// Handle oneof groups: if dst has no variant set, copy from src
		for _, oneofName := range oneofOrder {
			fields := oneofGroups[oneofName]
			caseGetter := "get" + strutil.ToCamelCase(oneofName) + "Case"
			// Protobuf Java strips underscores from the oneof name in the NOT_SET constant:
			// e.g., oneof "start_from" → STARTFROM_NOT_SET (not START_FROM_NOT_SET)
			notSetValue := fullTypeName + "." + strutil.ToCamelCase(oneofName) + "Case." + strings.ToUpper(strings.ReplaceAll(oneofName, "_", "")) + "_NOT_SET"

			fmt.Fprintf(b, "if (dst.%s() == %s) {\n", caseGetter, notSetValue)
			fmt.Fprintf(b, "switch (src.%s()) {\n", caseGetter)
			for _, f := range fields {
				enumValue := strings.ToUpper(f.Name)
				fieldPascal := javaFieldNameUpper(f.Name)
				fmt.Fprintf(b, "case %s: builder.set%s(src.get%s()); break;\n",
					enumValue, fieldPascal, fieldPascal)
			}
			b.WriteString("default: break;\n")
			b.WriteString("}\n") // switch
			b.WriteString("}\n") // if
		}

		b.WriteString("return builder;\n")
		b.WriteString("}\n")
	}
}

// writeScopeToEntitlements generates the scopeToEntitlements static method for the entitlements
// Helpers class. The method scopes a full TokenEntitlements down to only exact grant tokens relevant to
// targetAud (the JWT audience string, which equals the proto package name of the target service).
// vServices are co-scoped with the physical service that hosts them (HostLabel).
// Returns an empty TokenEntitlements for unknown service names.
// Callers that need special handling for the IAM service itself (for example, returning the full
// entitlements for default-audience tokens) should check before delegating to this method.
func writeScopeToEntitlements(b *strings.Builder, svcRPCs []proto.ServiceRPCEntry, vsEntries []proto.VServiceEntry) {
	// Build hostTag → vservice names map for co-scoping.
	vsMap := make(map[string][]string)
	for _, vs := range vsEntries {
		vsMap[vs.HostLabel] = append(vsMap[vs.HostLabel], vs.Name)
	}

	b.WriteString("/**\n")
	b.WriteString(" * Scopes a full TokenEntitlements down to only the grants for targetAud.\n")
	b.WriteString(" * azp constraints are preserved whenever any grants survive.\n")
	b.WriteString(" * Returns an empty result for unknown service names.\n")
	b.WriteString(" */\n")
	b.WriteString("private static final java.util.logging.Logger SCOPE_LOG =\n")
	b.WriteString("        java.util.logging.Logger.getLogger(Helpers.class.getName() + \".scopeToEntitlements\");\n")
	b.WriteString("public static Entitlements.TokenEntitlements scopeToEntitlements(\n")
	b.WriteString("        Entitlements.TokenEntitlements entitlements, String targetAud) {\n")
	b.WriteString("    var b = Entitlements.TokenEntitlements.newBuilder();\n")
	b.WriteString("    java.util.Set<String> packages = new java.util.HashSet<>();\n")
	b.WriteString("    switch (targetAud) {\n")

	for _, svc := range svcRPCs {
		coVS := vsMap[svc.GrpcName]
		if len(coVS) == 0 {
			fmt.Fprintf(b, "        case %q -> packages.add(%q);\n",
				svc.GrpcName, svc.GrpcName)
		} else {
			fmt.Fprintf(b, "        case %q -> {\n", svc.GrpcName)
			fmt.Fprintf(b, "            packages.add(%q);\n", svc.GrpcName)
			for _, vsName := range coVS {
				fmt.Fprintf(b, "            packages.add(%q); // vservice\n", vsName)
			}
			b.WriteString("        }\n")
		}
	}

	b.WriteString("        default -> { return b.build(); }\n")
	b.WriteString("    }\n")
	b.WriteString("    java.util.List<String> unknownGrants = Grants.unknownTokens(entitlements.getGrantsList());\n")
	b.WriteString("    if (!unknownGrants.isEmpty()) {\n")
	b.WriteString("        SCOPE_LOG.warning(\"dropping unknown service_entitlements grant(s) while scoping for audience \"\n")
	b.WriteString("                + targetAud + \": \" + unknownGrants);\n")
	b.WriteString("    }\n")
	b.WriteString("    java.util.TreeSet<String> scoped = new java.util.TreeSet<>();\n")
	b.WriteString("    for (String grant : entitlements.getGrantsList()) {\n")
	b.WriteString("        for (String token : Grants.normalize(java.util.List.of(grant))) {\n")
	b.WriteString("            var grantInfo = Grants.lookup(token);\n")
	b.WriteString("            if (grantInfo.isPresent() && packages.contains(grantInfo.get().pkg)) {\n")
	b.WriteString("                scoped.add(token);\n")
	b.WriteString("            }\n")
	b.WriteString("        }\n")
	b.WriteString("    }\n")
	b.WriteString("    for (String token : scoped) {\n")
	b.WriteString("        b.addGrants(token);\n")
	b.WriteString("    }\n")
	b.WriteString("    b.addAllAzp(entitlements.getAzpList());\n")
	b.WriteString("    return b.build();\n")
	b.WriteString("}\n")
}
