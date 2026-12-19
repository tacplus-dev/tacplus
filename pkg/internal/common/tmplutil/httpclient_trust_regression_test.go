// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package tmplutil

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"text/template"
	"text/template/parse"
)

// The generated typed HTTP client trusts exactly HttpClientConfig.root_certs,
// in every language (tacplus#1300, AP-15): no template of chassis/httpclient
// may read a default root set. The per-language trust tests exercise the
// behaviour; this catches a default store that only a test with a real public
// CA could see (webpki-roots, Node's bundled roots). load_pub_default_certs()
// loads the OS trust store on client targets, only when a caller asks: each
// such call is a named exception below (httpclientClientTargetReads), never
// a broader pattern.
var httpclientDefaultRootsRe = regexp.MustCompile(strings.Join([]string{
	`SystemCertPool\(|http\.DefaultTransport|http\.DefaultClient|http\.(?:Get|Head|Post|PostForm)\(`,                                 // Go: the system pool, or a client that uses it
	`\btls\.(?:Dial|DialWithDialer|Client)\(|(?:Transport|transport)\)?\.Clone\(\)|new\(http\.Client\)|\bvar\s+\w+\s+http\.Client\b`, // Go: a TLS connection or a transport outside the one configured
	`\.getAcceptedIssuers\(\)`,                                           // Java: copying a trust manager's roots
	`\.init\(\s*\(KeyStore\)\s*null\s*\)`,                                // Java: the JVM default trust store
	`\.init\([^,()]*,\s*null\s*,|\.init\([^;]*?,\s*null\s*,[^;]*?\)\s*;`, // Java: SSLContext.init with null trust managers is the default store
	`SSLContext\.getDefault\(\)|HttpClient\.newHttpClient\(\)|getDefaultSSLSocketFactory|SSLSocketFactory\.getDefault`,                                        // Java: the default store
	`openConnection\(|openStream\(|HttpsURLConnection|Windows-ROOT|KeychainStore|\bcacerts\b|java\.home|javax\.net\.ssl\.trustStore`,                          // Java: the default or an OS store
	`(?m:^[ \t]*(?:from|import)[ \t]+[\w \t,.]*\bcertifi\b)|\bcertifi\.\w+|requests\.certs\b|DEFAULT_CA_BUNDLE_PATH`,                                          // Python: certifi
	`\brequests\.(?:get|post|put|patch|delete|head|request)\(|urlopen\(|urllib3\.PoolManager\(|HTTPSConnection(?:Pool)?\(|ProxyManager\(|requests\.session\(`, // Python: a client on certifi or system roots
	`\bhttpx\b|\baiohttp\b|\btruststore\b`, // Python: other stacks, or the OS store
	`(?m:^[ \t]*from[ \t]+requests(?:\.sessions)?[ \t]+import\b[^\n]*\b[Ss]essions?\b)|(?m:^[ \t]*import[ \t]+requests[\w.]*[ \t]+as\b)|\bsessions\.Session\(|(?:^|[^.\w])Session\(`, // Python: a session not built as requests.Session(, so not counted below
	`load_default_certs\(|set_default_verify_paths\(|create_default_context\(|get_default_verify_paths\(|urllib3\.request\(`,                                                         // Python: ssl's defaults
	`webpki[-_]roots|native[-_]certs|native[-_]roots|native[-_]tls|platform[-_]verifier`,                                                                                             // Rust: bundled or OS roots
	`tls_built_in_\w*_certs\(\s*true|reqwest::get\(|blocking::get\(|\bClient::(?:new|default)\(\)|\bClient::builder\(\)|ClientBuilder::default\(`,                                    // Rust: reqwest's built-in roots (compiled in)
	`tls\.rootCertificates|getCACertificates\(|setDefaultCACertificates\(|NODE_USE_SYSTEM_CA|use-system-ca`,                                                                          // Node's bundled or system roots
	`globalAgent|\bfetch\(|\bundici\b|agent:\s*(?:false|undefined|null)\b|\bhttps?\.(?:get|request)\(|\btls\.connect\(`,                                              // Node: a request on the default CAs
	`/etc/(?:ssl|pki)/|ca-certificates\.crt|ca-bundle\.crt`,                                                                                                                          // any language: a system bundle by path
}, "|"))

// Each client must also keep the configured trust in place, in code rather
// than a comment: the workspace's reqwest compiles in webpki roots, and only
// these calls keep them out of the Rust client; Python's adapter keeps
// requests' CA bundle variables out; Java's and Node's clients would
// otherwise fall back to their default stores.
var httpclientRequired = map[string][]*regexp.Regexp{
	"client.go.tmpl": {
		regexp.MustCompile(`(?m)^[^/\n]*tlsClientConfig\.RootCAs = rootPool$`),
		regexp.MustCompile(`(?m)^[^/\n]*TLSClientConfig:\s+tlsClientConfig,$`),
	},
	"config.rs.tmpl": {
		regexp.MustCompile(`(?m)^[^/\n]*\.use_preconfigured_tls\(`),
		regexp.MustCompile(`(?m)^[^/\n]*\.tls_built_in_root_certs\(false\)`),
	},
	"typed_client.py.tmpl": {
		regexp.MustCompile(`(?m)^[^#\n]*adapter = _TrustAdapter\(`),
		regexp.MustCompile(`(?m)^[^#\n]*\.mount\("https://", adapter\)`),
		regexp.MustCompile(`(?m)^[^#\n]*\.mount\("http://", adapter\)`),
		// requests' verify never reaches the pool: True would load certifi.
		regexp.MustCompile(`(?m)^[^#\n]*kwargs\["ssl_context"\] = self\._context`),
		regexp.MustCompile(`(?m)^[ \t]*conn\.cert_reqs = "CERT_REQUIRED"\n[ \t]*conn\.ca_certs = None\n[ \t]*conn\.ca_cert_dir = None$`),
		regexp.MustCompile(`(?m)^[^#\n]*return super\(\)\.get_connection_with_tls_context\(request, self\._context,`),
		regexp.MustCompile(`(?m)^[^#\n]*context = ssl\.SSLContext\(ssl\.PROTOCOL_TLS_CLIENT\)`),
	},
	"TypedClient.java.tmpl": {
		regexp.MustCompile(`(?m)^[^/\n]*\.sslContext\(`),
		// The one SSLContext gets the configured trust managers, never null
		// (the JVM default store) or another variable.
		regexp.MustCompile(`(?m)^[^/\n]*TrustManager\[\] trustManagers = configuredTrustManagers\(`),
		regexp.MustCompile(`(?m)^[^/\n]*sslContext\.init\(keyManagers, trustManagers, null\);`),
	},
	"TypedClient.ts.tmpl": {
		regexp.MustCompile(`(?m)^[^/\n]*httpsOptions\.ca = `),
		// Every request goes through the configured agent: a request without
		// one uses the global agent and Node's bundled CAs.
		regexp.MustCompile(`(?m)^[^/\n]*const agent = isHttps \? this\.httpsAgent : this\.httpAgent;$`),
		regexp.MustCompile(`(?m)^[ \t]*agent,$`),
	},
}

// httpclientClientTargetReads are the only reads of a default store allowed:
// load_pub_default_certs() on a client target, the OS trust store. Each must
// appear exactly once in its file. A service target never reads one: the Go,
// Java and Rust templates rendered for a service build (IsService) hold none
// of these, nor anything else the patterns forbid.
var httpclientClientTargetReads = map[string][]string{
	"client.go.tmpl":        {"pool, sysErr = x509.SystemCertPool()"},
	"TypedClient.java.tmpl": {"defaults.init((KeyStore) null);", "x509.getAcceptedIssuers()"},
	// Python also reads where the OS store's certificate directory is, to tell an empty store
	// (D7), never to load it.
	"typed_client.py.tmpl": {"context.load_default_certs(ssl.Purpose.SERVER_AUTH)", "paths = ssl.get_default_verify_paths()"},
	"config.rs.tmpl":       {"rustls_native_certs::load_native_certs()"},
	"Cargo.toml.tmpl":      {"rustls-native-certs = { workspace = true }"},
	"TypedClient.ts.tmpl":  {"return getCACertificates('system');"},
}

// The languages with service targets, whose templates branch on IsService.
var httpclientServiceTargetLanguages = map[string]bool{"go": true, "java": true, "rust": true}

// The languages the patterns are written for.
var httpclientLanguages = map[string]bool{"go": true, "java": true, "python": true, "rust": true, "typescript": true}

// Each of these builds the one client of its language, so it appears exactly
// once: a second one would be a client without the configured trust.
var httpclientBuiltOnce = map[string]string{
	"go":         "http.Transport{",
	"java":       "HttpClient.newBuilder(",
	"python":     "requests.Session(",
	"rust":       "ClientBuilder::new(",
	"typescript": "new https.Agent(",
}

// Each of these makes the one request of its language's client, so it
// appears exactly once: a second could omit the configured agent.
var httpclientRequestOnce = map[string]string{
	"typescript": "client.request(",
}

// The trust tests read the default stores on purpose, as their controls. The
// Java ones are emitted into src/main beside the client, so they ship: they
// make no connection except through the TypedClient.
var httpclientTestTemplateRe = regexp.MustCompile(`(_test\.go|/TypedClient\w*Test\.java)\.tmpl$`)

func TestHTTPClientTemplatesReadNoDefaultRoots(t *testing.T) {
	root := filepath.Join("..", "..", "..", "templates")
	langs, err := filepath.Glob(filepath.Join(root, "*", "chassis", "httpclient"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	built := map[string]int{}
	for _, dir := range langs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || httpclientTestTemplateRe.MatchString(filepath.ToSlash(path)) {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			lang := strings.Split(filepath.ToSlash(rel), "/")[0]
			if !httpclientLanguages[lang] {
				t.Errorf("%s: a chassis/httpclient template for %s, which this test has no patterns for: add them", path, lang)
			}
			seen[lang] = true
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if once, ok := httpclientBuiltOnce[lang]; ok {
				built[lang] += strings.Count(string(data), once)
			}
			if once, ok := httpclientRequestOnce[lang]; ok {
				built["request "+lang] += strings.Count(string(data), once)
			}
			// A Go http.Client without a Transport uses http.DefaultTransport.
			if lang == "go" {
				if n, m := strings.Count(string(data), "http.Client{"), len(goClientWithTransportRe.FindAll(data, -1)); n != m {
					t.Errorf("%s builds %d http.Client literals, %d of them with Transport first: a client without one uses http.DefaultTransport and the system pool", path, n, m)
				}
			}
			if httpclientServiceTargetLanguages[lang] {
				// Rendered with IsService true and every other condition all
				// false, all true, and each one alone true and alone false, so a
				// read nested in other conditions of the service branch is seen.
				for _, rendered := range renderForServiceTarget(t, path, data) {
					if m := httpclientDefaultRootsRe.Find(rendered.out); m != nil {
						t.Errorf("%s, rendered for a service target (%s), reads a default root set (%q): a service target trusts only root_certs and the fleet's public roots", path, rendered.name, m)
					}
				}
			}
			for _, read := range httpclientClientTargetReads[filepath.Base(path)] {
				if n := bytes.Count(data, []byte(read)); n != 1 {
					t.Errorf("%s holds %q %d times, want once: the client target's one read of the OS trust store", path, read, n)
				}
				data = bytes.Replace(data, []byte(read), nil, 1)
			}
			if m := httpclientDefaultRootsRe.Find(data); m != nil {
				t.Errorf("%s reads a default root set (%q): the client must trust only HttpClientConfig.root_certs", path, m)
			}
			for _, want := range httpclientRequired[filepath.Base(path)] {
				if !want.Match(data) {
					t.Errorf("%s no longer matches %s: the client could fall back to a default root set", path, want)
				}
				seen["required "+filepath.Base(path)] = true
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for lang, once := range httpclientBuiltOnce {
		if built[lang] != 1 {
			t.Errorf("%s chassis/httpclient templates call %s %d times, want once: every client must carry the configured trust", lang, once, built[lang])
		}
	}
	for lang, once := range httpclientRequestOnce {
		if built["request "+lang] != 1 {
			t.Errorf("%s chassis/httpclient templates call %s %d times, want once: every request must use the configured agent", lang, once, built["request "+lang])
		}
	}
	for file := range httpclientRequired {
		if !seen["required "+file] {
			t.Errorf("no chassis/httpclient template named %s found under %s", file, root)
		}
	}
	for lang := range httpclientLanguages {
		if !seen[lang] {
			t.Errorf("no chassis/httpclient template found for %s under %s", lang, root)
		}
	}
}

// goClientWithTransportRe is an http.Client literal whose first field is its
// Transport.
var goClientWithTransportRe = regexp.MustCompile(`http\.Client\{\s*Transport:`)

// renderForServiceTarget renders a chassis/httpclient template as a service
// build does (IsService true), once with every other field a condition tests
// ({{if .X}}, {{with .X}}, not, and, or; in any defined template too) false,
// once with all true, and once with each alone true and each alone false.
// Fields only printed are absent: they render as "<no value>", which no
// pattern matches. The templates use no functions beyond the builtins.
func renderForServiceTarget(t *testing.T, path string, data []byte) []struct {
	name string
	out  []byte
} {
	t.Helper()
	tmpl, err := template.New(filepath.Base(path)).Parse(string(data))
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	seen := map[string]bool{"IsService": true}
	var fields []string
	for _, tt := range tmpl.Templates() {
		for _, name := range conditionFields(tt.Tree.Root) {
			if !seen[name] {
				seen[name] = true
				fields = append(fields, name)
			}
		}
	}
	var out []struct {
		name string
		out  []byte
	}
	render := func(name string, value func(field string) bool) {
		values := map[string]any{"IsService": true}
		for _, f := range fields {
			values[f] = value(f)
		}
		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, values); err != nil {
			t.Fatalf("render %s for a service target (%s): %v", path, name, err)
		}
		out = append(out, struct {
			name string
			out  []byte
		}{name, buf.Bytes()})
	}
	render("other conditions false", func(string) bool { return false })
	render("other conditions true", func(string) bool { return true })
	for _, f := range fields {
		render(f+" alone true", func(g string) bool { return g == f })
		render(f+" alone false", func(g string) bool { return g != f })
	}
	return out
}

// conditionFields returns the top-level field names the template's if and
// with actions test.
func conditionFields(node parse.Node) []string {
	var names []string
	var pipe func(p *parse.PipeNode)
	pipe = func(p *parse.PipeNode) {
		if p == nil {
			return
		}
		for _, cmd := range p.Cmds {
			for _, arg := range cmd.Args {
				switch a := arg.(type) {
				case *parse.FieldNode:
					names = append(names, a.Ident[0])
				case *parse.PipeNode:
					pipe(a)
				}
			}
		}
	}
	var walk func(n parse.Node)
	walk = func(n parse.Node) {
		switch n := n.(type) {
		case *parse.ListNode:
			if n != nil {
				for _, c := range n.Nodes {
					walk(c)
				}
			}
		case *parse.IfNode:
			pipe(n.Pipe)
			walk(n.List)
			walk(n.ElseList)
		case *parse.WithNode:
			pipe(n.Pipe)
			walk(n.List)
			walk(n.ElseList)
		case *parse.RangeNode:
			walk(n.List)
			walk(n.ElseList)
		}
	}
	walk(node)
	return names
}
