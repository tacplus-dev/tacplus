// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package scripts

import (
	"go/version"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/mod/semver"
)

// goFloors sources images/smoke.sh and runs its go_floors_check against a
// fake docker-buildx and a fake gh. Each fake is a text file holding the
// `go version -m` output of the program it stands for; a fake go prints it.
func goFloors(t *testing.T, buildxDeps, ghDeps string) (string, error) {
	t.Helper()
	smoke, err := filepath.Abs("../images/smoke.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(path, data string) {
		if err := os.WriteFile(path, []byte(data), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(bin, "go"), "#!/usr/bin/env bash\n[[ $1 == version && $2 == -m ]] && exec cat \"$3\"\nexit 2\n")
	buildx := filepath.Join(dir, "docker-buildx")
	write(buildx, buildxDeps)
	write(filepath.Join(bin, "gh"), ghDeps)
	cmd := exec.Command("bash", "-c", `source "$1" && go_floors_check`, "smoke", smoke)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "TACPLUS_SMOKE_BUILDX="+buildx)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func dep(module, version string) string {
	return "\tdep\t" + module + "\t" + version + "\th1:x=\n"
}

func TestSmokeGoFloors(t *testing.T) {
	buildxOK := "/usr/local/libexec/docker/cli-plugins/docker-buildx: go1.27.3\n" +
		dep("github.com/containerd/containerd/v2", "v2.4.2") + dep("github.com/moby/go-archive", "v0.3.3") +
		dep("golang.org/x/net", "v0.64.0")
	const websocket = "v1.5.4-0.20240701034025-d67f41855da4"
	// gh carries each floor's module at the version given, the rest at their floor.
	gh := func(versions map[string]string) string {
		deps := "/usr/local/bin/gh: go1.27.5\n\tpath\tgithub.com/cli/cli/v2/cmd/gh\n"
		for _, m := range []struct{ module, floor string }{
			{"github.com/gorilla/websocket", websocket},
			{"go.opentelemetry.io/otel", "v1.47.0"},
			{"go.opentelemetry.io/otel/trace", "v1.47.0"},
			{"golang.org/x/net", "v0.64.0"},
		} {
			v, ok := versions[m.module]
			if !ok {
				v = m.floor
			}
			if v != "" {
				deps += dep(m.module, v)
			}
		}
		return deps
	}
	ghOK := gh(nil)
	for _, tc := range []struct {
		name, buildx, gh string
		refused          string // empty: accepted
	}{
		{"gh at every floor", buildxOK, ghOK, ""},
		{"gh past the x/net floor", buildxOK, gh(map[string]string{"golang.org/x/net": "v0.100.1"}), ""},
		// GO-2026-7051/7052 (tacplus#1169): buildx 0.39.1 and gh 2.105.0.
		{"buildx with x/net v0.62.0", strings.Replace(buildxOK, "v0.64.0", "v0.62.0", 1), ghOK, "carries golang.org/x/net v0.62.0, below v0.64.0"},
		{"gh with x/net v0.62.0", buildxOK, gh(map[string]string{"golang.org/x/net": "v0.62.0"}), "carries golang.org/x/net v0.62.0, below v0.64.0"},
		// CVE-2026-78661 (#350): gh's releases through 2.103.3 build with x/net v0.60.0.
		{"gh below the x/net floor", buildxOK, gh(map[string]string{"golang.org/x/net": "v0.60.0"}), "carries golang.org/x/net v0.60.0, below v0.64.0"},
		{"gh without x/net", buildxOK, gh(map[string]string{"golang.org/x/net": ""}), "carries golang.org/x/net none, below v0.64.0"},
		// GO-2026-6974 (#969): gh's releases through 2.103.x build with otel v1.44.0.
		{"gh below the otel/trace floor", buildxOK, gh(map[string]string{"go.opentelemetry.io/otel/trace": "v1.44.0"}), "carries go.opentelemetry.io/otel/trace v1.44.0, below v1.47.0"},
		{"gh below the otel floor", buildxOK, gh(map[string]string{"go.opentelemetry.io/otel": "v1.44.0"}), "carries go.opentelemetry.io/otel v1.44.0, below v1.47.0"},
		// GO-2026-6278 (#969): every gh release through 2.105.0 builds with
		// websocket v1.5.3; the fix is in an untagged commit, a pseudo-version
		// that a later release (v1.5.4) or pseudo-version passes.
		{"gh below the websocket floor", buildxOK, gh(map[string]string{"github.com/gorilla/websocket": "v1.5.3"}), "carries github.com/gorilla/websocket v1.5.3, below " + websocket},
		{"gh below the websocket floor's commit", buildxOK, gh(map[string]string{"github.com/gorilla/websocket": "v1.5.4-0.20240101000000-0123456789ab"}), "carries github.com/gorilla/websocket v1.5.4-0.20240101000000-0123456789ab, below " + websocket},
		{"gh at a websocket release past the floor", buildxOK, gh(map[string]string{"github.com/gorilla/websocket": "v1.5.4"}), ""},
		{"gh at a websocket commit past the floor", buildxOK, gh(map[string]string{"github.com/gorilla/websocket": "v1.5.4-0.20250101000000-0123456789ab"}), ""},
		{"buildx below the go-archive floor", strings.Replace(buildxOK, "v0.3.3", "v0.2.0", 1), ghOK, "carries github.com/moby/go-archive v0.2.0, below v0.3.0"},
		// CVE-2026-95839 (#930): buildx through 0.38.x vendors containerd v2.4.1.
		{"buildx below the containerd floor", strings.Replace(buildxOK, "v2.4.2", "v2.4.1", 1), ghOK, "carries github.com/containerd/containerd/v2 v2.4.1, below v2.4.2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := goFloors(t, tc.buildx, tc.gh)
			if tc.refused == "" {
				if err != nil {
					t.Fatalf("refused: %v\n%s", err, out)
				}
				return
			}
			if err == nil {
				t.Fatalf("accepted; want refused with %q\n%s", tc.refused, out)
			}
			if !strings.Contains(out, tc.refused) {
				t.Fatalf("refused with\n%s\nwant %q", out, tc.refused)
			}
		})
	}
}

// buildkitFloors sources images/smoke.sh and runs its buildkit_floors_check
// against fake buildkitd, buildctl, buildkit-runc and rootlesskit: text files
// holding the `go version -m` output of the program each stands for, which a
// fake go prints. deps maps a program to its deps; one not named carries none.
func buildkitFloors(t *testing.T, deps map[string]string) (string, error) {
	t.Helper()
	smoke, err := filepath.Abs("../images/smoke.sh")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	write := func(name, data string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(data), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("go", "#!/usr/bin/env bash\n[[ $1 == version && $2 == -m ]] && exec cat \"$3\"\nexit 2\n")
	for _, name := range []string{"buildkitd", "buildctl", "buildkit-runc", "rootlesskit"} {
		write(name, "/usr/local/bin/"+name+": go1.27.5\n"+deps[name])
	}
	cmd := exec.Command("bash", "-c", `source "$1" && buildkit_floors_check`, "smoke", smoke)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestSmokeBuildkitFloors (#315, #1109): BuildKit, its runc and RootlessKit
// are built from source with modules bumped past advisories their releases
// carry. Each bumped module a program carries is at least at its floor; one
// it does not carry (RootlessKit has no OpenTelemetry) is no finding.
// BuildKit 0.34.2 carries otel and otel/sdk v1.46.0 (GO-2026-6974,
// GO-2026-6975), fixed in v1.47.0.
func TestSmokeBuildkitFloors(t *testing.T) {
	buildkit := dep("github.com/moby/go-archive", "v0.3.3") + dep("golang.org/x/net", "v0.64.0") +
		dep("go.opentelemetry.io/otel", "v1.47.0") + dep("go.opentelemetry.io/otel/sdk", "v1.47.0") +
		dep("go.opentelemetry.io/otel/trace", "v1.47.0")
	ok := map[string]string{
		"buildkitd":     buildkit,
		"buildctl":      buildkit,
		"buildkit-runc": dep("golang.org/x/net", "v0.64.0"),
		"rootlesskit":   dep("golang.org/x/net", "v0.65.0"),
	}
	with := func(name, deps string) map[string]string {
		m := map[string]string{}
		for k, v := range ok {
			m[k] = v
		}
		m[name] = deps
		return m
	}
	for _, tc := range []struct {
		name    string
		deps    map[string]string
		refused string // empty: accepted
	}{
		{"every module at or past its floor", ok, ""},
		{"no bumped module at all", map[string]string{}, ""},
		{"buildkitd with otel v1.46.0", with("buildkitd", strings.ReplaceAll(buildkit, "v1.47.0", "v1.46.0")),
			"buildkitd carries go.opentelemetry.io/otel v1.46.0, below v1.47.0"},
		{"buildctl with otel/sdk v1.46.0", with("buildctl", strings.Replace(buildkit, "otel/sdk\tv1.47.0", "otel/sdk\tv1.46.0", 1)),
			"buildctl carries go.opentelemetry.io/otel/sdk v1.46.0, below v1.47.0"},
		{"buildkitd with go-archive v0.2.0", with("buildkitd", strings.Replace(buildkit, "v0.3.3", "v0.2.0", 1)),
			"buildkitd carries github.com/moby/go-archive v0.2.0, below v0.3.0"},
		{"runc with x/net v0.62.0", with("buildkit-runc", dep("golang.org/x/net", "v0.62.0")),
			"buildkit-runc carries golang.org/x/net v0.62.0, below v0.64.0"},
		{"runc with x/net v0.59.0", with("buildkit-runc", dep("golang.org/x/net", "v0.59.0")),
			"buildkit-runc carries golang.org/x/net v0.59.0, below v0.64.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := buildkitFloors(t, tc.deps)
			if tc.refused == "" {
				if err != nil {
					t.Fatalf("refused: %v\n%s", err, out)
				}
				return
			}
			if err == nil {
				t.Fatalf("accepted; want refused with %q\n%s", tc.refused, out)
			}
			if !strings.Contains(out, tc.refused) {
				t.Fatalf("refused with\n%s\nwant %q", out, tc.refused)
			}
		})
	}
}

// goStdlibCheck sources images/smoke.sh and runs its go_stdlib_check against
// fake docker, gh and go binaries. Each holds its own `go version` output,
// which the go command on PATH prints.
func goStdlibCheck(t *testing.T, dockerVersion, ghVersion, goVersion string) (string, error) {
	t.Helper()
	smoke, err := filepath.Abs("../images/smoke.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/usr/bin/env bash\n[[ $1 == version && $# == 2 ]] && exec cat \"$2\"\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fake := func(name, version string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(path+": "+version+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	cmd := exec.Command("bash", "-c", `source "$1" && go_stdlib_check`, "smoke", smoke)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"),
		"TACPLUS_SMOKE_DOCKER="+fake("docker", dockerVersion), "TACPLUS_SMOKE_GH="+fake("gh", ghVersion),
		"TACPLUS_SMOKE_GO="+fake("go", goVersion))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestSmokeGoStdlibCheck (#901): the docker CLI is copied from
// docker:DOCKER_VERSION-cli, built with whatever Go upstream used. Its
// standard library must be at least the fixed release of its own Go line
// (CVE-2026-97054: go1.26.11, go1.27.4); a line older than every floor is
// unfixed, a line newer than every floor never had the bug. gh and the Go toolchain
// used to build services need go1.27.5 (GO-2026-7037/7038/7039/7049/7051/7052,
// tacplus#1169).
func TestSmokeGoStdlibCheck(t *testing.T) {
	for _, tc := range []struct {
		docker, gh, toolchain string
		refused               string // empty: accepted
	}{
		{"go1.27.4", "go1.27.5", "go1.27.5", ""},
		{"go1.27.10", "go1.27.5", "go1.27.5", ""},
		{"go1.26.11", "go1.27.5", "go1.27.5", ""},
		{"go1.28.0", "go1.27.5", "go1.27.5", ""},
		{"go1.26.10", "go1.27.5", "go1.27.5", "docker is built with go1.26.10, below go1.26.11"},
		{"go1.27.3", "go1.27.5", "go1.27.5", "docker is built with go1.27.3, below go1.27.4"},
		{"go1.25.9", "go1.27.5", "go1.27.5", "docker is built with go1.25.9, below go1.26.11"},
		{"go1.27.4", "go1.27.10", "go1.27.5", ""},
		{"go1.27.4", "go1.28.0", "go1.27.5", ""},
		{"go1.27.4", "go1.27.3", "go1.27.5", "gh is built with go1.27.3, below go1.27.5"},
		{"go1.27.4", "go1.26.11", "go1.27.5", "gh is built with go1.26.11, below go1.27.5"},
		{"go1.27.4", "go1.27.4", "go1.27.5", "gh is built with go1.27.4, below go1.27.5"},
		{"go1.27.4", "go1.27.5", "go1.27.4", "go is built with go1.27.4, below go1.27.5"},
		{"go1.27.4", "go1.27.5", "go1.28.0", ""},
	} {
		t.Run("docker "+tc.docker+" gh "+tc.gh+" go "+tc.toolchain, func(t *testing.T) {
			out, err := goStdlibCheck(t, tc.docker, tc.gh, tc.toolchain)
			if tc.refused == "" {
				if err != nil {
					t.Fatalf("refused: %v\n%s", err, out)
				}
				return
			}
			if err == nil {
				t.Fatalf("accepted; want refused with %q\n%s", tc.refused, out)
			}
			if !strings.Contains(out, tc.refused) {
				t.Fatalf("refused with\n%s\nwant %q", out, tc.refused)
			}
		})
	}
}

// The base image and its smoke check enforce the same Go floor (tacplus#1169).
func TestBaseGoFloor(t *testing.T) {
	base, err := os.ReadFile("../images/base.Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^ARG GO_FLOOR=(go[0-9]+\.[0-9]+\.[0-9]+)$`).FindStringSubmatch(string(base))
	if m == nil || version.Compare(m[1], "go1.27.5") < 0 {
		t.Fatal("base.Dockerfile must declare GO_FLOOR at least go1.27.5")
	}
	// Join Dockerfile continuations to inspect the RUN that checks the copy.
	lines := strings.ReplaceAll(string(base), "\\\n", " ")
	run := regexp.MustCompile(`(?m)^COPY --from=go /usr/local/go /usr/local/go\nRUN (.*)$`).FindStringSubmatch(lines)
	if run == nil || !strings.Contains(run[1], "/usr/local/go/bin/go") || !strings.Contains(run[1], "GO_FLOOR") || !strings.Contains(run[1], "sort -V") {
		t.Fatal("base.Dockerfile must check the copied toolchain against GO_FLOOR")
	}
	smoke, err := os.ReadFile("../images/smoke.sh")
	if err != nil {
		t.Fatal(err)
	}
	check := regexp.MustCompile(`(?ms)^go_stdlib_check\(\) \{\n(.*?)^\}`).Find(smoke)
	floor := regexp.MustCompile(`(?m)^\s*go_stdlib_floor "\$\{TACPLUS_SMOKE_GO:-\$\(command -v go\)\}" (go[\d.]+)(?: \|\| return 1)?$`).FindSubmatch(check)
	if floor == nil || string(floor[1]) != m[1] {
		t.Errorf("go_stdlib_check must check the image's Go against %s", m[1])
	}
}

// smokeFiles sources images/smoke.sh and runs the check against an image
// directory containing the given files.
func smokeFiles(t *testing.T, check, env string, files map[string]string, refused string) {
	t.Helper()
	dir := t.TempDir()
	for name, data := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", "-c", `source "$1" && "$2"`, "smoke", "../images/smoke.sh", check)
	cmd.Env = append(os.Environ(), env+"="+dir)
	out, err := cmd.CombinedOutput()
	if refused == "" {
		if err != nil {
			t.Fatalf("refused: %v\n%s", err, out)
		}
		return
	}
	if err == nil {
		t.Fatalf("accepted; want refused with %q\n%s", refused, out)
	}
	if !strings.Contains(string(out), refused) {
		t.Fatalf("refused with\n%s\nwant %q", out, refused)
	}
}

// npm's own tree must carry tar at its floor, including any nested copy (cloud#134).
func TestSmokeNpmTarCheck(t *testing.T) {
	const pkg = "node_modules/tar/package.json"
	tar := func(v string) string {
		return `{"name": "tar", "version": "` + v + `", "engines": {"node": ">=18"}}`
	}
	for _, tc := range []struct {
		name    string
		files   map[string]string
		refused string // empty: accepted
	}{
		{"below the floor", map[string]string{pkg: tar("7.5.22")}, "npm carries tar 7.5.22, below 7.5.24"},
		{"at the floor", map[string]string{pkg: tar("7.5.24")}, ""},
		{"past the floor", map[string]string{pkg: tar("8.0.2")}, ""},
		{"nested tar below the floor", map[string]string{pkg: tar("7.5.24"), "node_modules/foo/" + pkg: tar("7.5.22")}, "npm carries tar 7.5.22, below 7.5.24"},
		{"no tar", nil, "npm carries no tar"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			smokeFiles(t, "npm_tar_check", "TACPLUS_SMOKE_NPM", tc.files, tc.refused)
		})
	}
}

// Every SDK tool that carries Microsoft.Bcl.Cryptography needs the fix (cloud#134).
func TestSmokeDotnetFloorsCheck(t *testing.T) {
	const path = "sdk/10.0.405/DotnetTools/dotnet-user-jwts/10.0.16-servicing.26569.110/tools/net10.0/any/dotnet-user-jwts.deps.json"
	deps := func(lib string) string {
		return `{"libraries": {"` + lib + `": {"type": "package"}}}`
	}
	for _, tc := range []struct {
		name    string
		files   map[string]string
		refused string // empty: accepted
	}{
		{"below the floor", map[string]string{path: deps("Microsoft.Bcl.Cryptography/10.0.2")}, path + " carries Microsoft.Bcl.Cryptography 10.0.2, below 10.0.16"},
		{"at the floor", map[string]string{path: deps("Microsoft.Bcl.Cryptography/10.0.16")}, ""},
		{"past the floor", map[string]string{path: deps("Microsoft.Bcl.Cryptography/11.0.1")}, ""},
		{"without the library", map[string]string{path: deps("Microsoft.Bcl.AsyncInterfaces/10.0.2")}, ""},
		{"empty SDK directory", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			smokeFiles(t, "dotnet_floors_check", "TACPLUS_SMOKE_DOTNET", tc.files, tc.refused)
		})
	}
}

// The base image pins npm's replacement tar and both .NET SDK archives (cloud#134).
func TestBaseNpmTarAndDotnetPins(t *testing.T) {
	base, err := os.ReadFile("../images/base.Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	pin := regexp.MustCompile(`(?m)^ARG NPM_TAR_VERSION=([0-9]+\.[0-9]+\.[0-9]+)$`).FindSubmatch(base)
	if pin == nil || semver.Compare("v"+string(pin[1]), "v7.5.24") < 0 {
		t.Fatal("base.Dockerfile must declare NPM_TAR_VERSION at least 7.5.24")
	}
	for _, arg := range []string{
		`NPM_TAR_SHA256=[0-9a-fA-F]{64}`,
		`DOTNET_SDK_VERSION=10\.0\.[0-9]+`,
		`DOTNET_SDK_SHA512_AMD64=[0-9a-fA-F]{128}`,
		`DOTNET_SDK_SHA512_ARM64=[0-9a-fA-F]{128}`,
	} {
		if !regexp.MustCompile("(?m)^ARG " + arg + "$").Match(base) {
			t.Errorf("base.Dockerfile must declare %s", arg)
		}
	}
	lines := strings.ReplaceAll(string(base), "\\\n", " ")
	npm := regexp.MustCompile(`(?m)^RUN npm install -g .*npm@\$\{NPM_VERSION\}.*$`).FindString(lines)
	if !strings.Contains(npm, "sha256sum -c -") || !strings.Contains(npm, "NPM_TAR_SHA256") || !strings.Contains(npm, "node_modules/npm/node_modules/tar") {
		t.Error("base.Dockerfile must verify npm's replacement tar against NPM_TAR_SHA256")
	}
	dotnet := regexp.MustCompile(`(?m)^RUN .*dotnet-sdk-\$\{DOTNET_SDK_VERSION\}.*$`).FindString(lines)
	if !strings.Contains(dotnet, "sha512sum -c -") || strings.Contains(dotnet, "dotnet-install.sh") ||
		!strings.Contains(dotnet, `rm -rf "/usr/share/dotnet/sdk/${DOTNET_SDK_VERSION}/DotnetTools/dotnet-user-jwts"`) {
		t.Error("base.Dockerfile must verify the pinned SDK archive and remove dotnet-user-jwts")
	}
	smoke, err := os.ReadFile("../images/smoke.sh")
	if err != nil {
		t.Fatal(err)
	}
	check := regexp.MustCompile(`(?ms)^npm_tar_check\(\) \{\n(.*?)^\}`).Find(smoke)
	floor := regexp.MustCompile(`\bmin=([0-9]+\.[0-9]+\.[0-9]+)\b`).FindSubmatch(check)
	if floor == nil || string(floor[1]) != string(pin[1]) {
		t.Errorf("npm_tar_check must check the image's tar against %s", pin[1])
	}
}

// idmapCheck sources images/smoke.sh and runs its idmap_check against a fake
// newuidmap and newgidmap. Each fake's capabilities are what a fake getcap
// prints for it: the text of <fake>.cap, nothing when there is none.
func idmapCheck(t *testing.T, setuid bool, uidCap, gidCap string) (string, error) {
	t.Helper()
	smoke, err := filepath.Abs("../images/smoke.sh")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	write := func(name, data string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(data), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("getcap", "#!/usr/bin/env bash\n[[ -f $1.cap ]] && echo \"$1 $(cat \"$1.cap\")\"\nexit 0\n")
	for name, c := range map[string]string{"newuidmap": uidCap, "newgidmap": gidCap} {
		write(name, "")
		if c != "" {
			write(name+".cap", c)
		}
		if setuid {
			if err := os.Chmod(filepath.Join(bin, name), 0o755|os.ModeSetuid); err != nil {
				t.Fatal(err)
			}
		}
	}
	cmd := exec.Command("bash", "-c", `source "$1" && idmap_check`, "smoke", smoke)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestSmokeIdmapCheck (#830): rootless BuildKit's newuidmap and newgidmap
// carry file capabilities, never Debian's setuid bit. Setuid root, they write
// the map as root, which needs CAP_SYS_ADMIN a container without --privileged
// lacks: on GitHub's runner the write failed, Operation not permitted.
func TestSmokeIdmapCheck(t *testing.T) {
	for _, tc := range []struct {
		name           string
		setuid         bool
		uidCap, gidCap string
		refused        string // empty: accepted
	}{
		{"file capabilities", false, "cap_setuid=ep", "cap_setgid=ep", ""},
		{"setuid root, as Debian ships them", true, "", "", "newuidmap is setuid"},
		{"setuid and file capabilities", true, "cap_setuid=ep", "cap_setgid=ep", "newuidmap is setuid"},
		{"no capabilities", false, "", "", "newuidmap has no cap_setuid=ep"},
		{"newgidmap without its capability", false, "cap_setuid=ep", "", "newgidmap has no cap_setgid=ep"},
		{"each with the other's capability", false, "cap_setgid=ep", "cap_setuid=ep", "newuidmap has no cap_setuid=ep"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := idmapCheck(t, tc.setuid, tc.uidCap, tc.gidCap)
			if tc.refused == "" {
				if err != nil {
					t.Fatalf("refused: %v\n%s", err, out)
				}
				return
			}
			if err == nil {
				t.Fatalf("accepted; want refused with %q\n%s", tc.refused, out)
			}
			if !strings.Contains(out, tc.refused) {
				t.Fatalf("refused with\n%s\nwant %q", out, tc.refused)
			}
		})
	}
}

// TestZigbuildVersionCheck (#830, #195): the image build and the smoke test
// ask cargo-zigbuild for its version as the program itself. `cargo zigbuild
// --version` passes the flag to the zigbuild subcommand, which refuses it
// (unexpected argument '--version'), so every build of the image failed.
func TestZigbuildVersionCheck(t *testing.T) {
	for _, path := range []string{"../images/build.Dockerfile", "../images/smoke.sh"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "cargo zigbuild --version") {
			t.Errorf("%s runs `cargo zigbuild --version`, which cargo-zigbuild refuses; run `cargo-zigbuild --version`", path)
		}
		if !strings.Contains(string(data), "cargo-zigbuild --version") {
			t.Errorf("%s does not check `cargo-zigbuild --version`", path)
		}
	}
}

// openjmlCheck sources images/smoke.sh and runs its openjml_check against a
// fake openjml: a script whose body is given.
func openjmlCheck(t *testing.T, body string) (string, error) {
	t.Helper()
	smoke, err := filepath.Abs("../images/smoke.sh")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "openjml"), []byte("#!/usr/bin/env bash\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-c", `source "$1" && openjml_check`, "smoke", smoke)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestSmokeOpenjmlCheck (#1169): the build image's openjml must prove a
// method with the prover tacplus verify runs. The x86-64 bundle on arm64 was
// on PATH and every proof of the release's verify failed to start; a bundle
// without the prover ends each proof in ERROR.
func TestSmokeOpenjmlCheck(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		refused    bool
	}{
		{"proves the method", "echo 'Starting proof of Smoke.next(int) with prover z3-4.16.0'\necho 'Completed proof of Smoke.next(int) with prover z3-4.16.0 - no warnings [0.05 secs]'\n", false},
		{"another architecture's JDK", "echo \"$0: line 37: jdk/bin/javac: cannot execute binary file: Exec format error\" >&2\nexit 126\n", true},
		{"no such prover in the bundle", "echo 'error: No executable is known for prover z3-4.16.0 - use --exec, or put the solver in the SMT_SOLVER_DIR folder'\necho 'Completed proof of Smoke.next(int) with prover z3-4.16.0 - ERROR [0.04 secs]'\nexit 1\n", true},
		{"a warning", "echo 'Completed proof of Smoke.next(int) with prover z3-4.16.0 - with warnings [0.05 secs]'\nexit 1\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := openjmlCheck(t, tc.body)
			if tc.refused != (err != nil) {
				t.Fatalf("refused = %v, want %v\n%s", err != nil, tc.refused, out)
			}
			if tc.refused && !strings.Contains(out, "openjml proved nothing") {
				t.Fatalf("refused with\n%s\nwant openjml reported as proving nothing", out)
			}
		})
	}
}

// TestSmokeOpenjmlProverIsVerifys: the smoke proves with the prover tacplus
// verify passes to openjml, so an OpenJML bundle without it fails the image
// build, not a release's verify.
func TestSmokeOpenjmlProverIsVerifys(t *testing.T) {
	src, err := os.ReadFile("../pkg/verification/openjml.go")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^const openjmlProver = "([^"]+)"$`).FindSubmatch(src)
	if m == nil {
		t.Fatal("pkg/verification/openjml.go declares no openjmlProver")
	}
	smoke, err := os.ReadFile("../images/smoke.sh")
	if err != nil {
		t.Fatal(err)
	}
	if want := "--prover " + string(m[1]) + " "; !strings.Contains(string(smoke), want) {
		t.Errorf("images/smoke.sh's openjml_check does not prove with %q, tacplus verify's prover", want)
	}
}
