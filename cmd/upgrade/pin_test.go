// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package upgrade

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/tacplusyaml"
)

const (
	digest260 = "sha256:2600000000000000000000000000000000000000000000000000000000000000"
	digest261 = "sha256:2610000000000000000000000000000000000000000000000000000000000000"
	digest270 = "sha256:2700000000000000000000000000000000000000000000000000000000000000"
)

// fakeForge serves the GitHub releases API and release downloads for tags, and
// a ghcr-style registry holding a build image per tag in images (tag → digest).
// A release in noBinaries has no checksums.txt.
func fakeForge(t *testing.T, tags []string, images map[string]string, noBinaries ...string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/"+upgradeRepo+"/releases", func(w http.ResponseWriter, _ *http.Request) {
		var items []map[string]any
		for _, tag := range tags {
			items = append(items, map[string]any{"tag_name": tag, "draft": false})
		}
		_ = json.NewEncoder(w).Encode(items)
	})
	for _, tag := range tags {
		tag := tag
		skip := false
		for _, n := range noBinaries {
			skip = skip || n == tag
		}
		if skip {
			continue
		}
		mux.HandleFunc("/"+upgradeRepo+"/releases/download/"+tag+"/"+checksumsAsset, func(w http.ResponseWriter, _ *http.Request) {
			v := strings.Split(strings.TrimPrefix(tag, "v"), ".")
			fmt.Fprintf(w, "%s  tacplus-%s-%s-%s-linux-amd64\n", strings.Repeat("a", 64), v[0], v[1], v[2])
		})
	}
	mux.HandleFunc("/v2/{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="http://`+r.Host+`/token",service="ghcr.io"`)
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("scope") != "repository:"+pinImageRepo+":pull" {
			http.Error(w, "bad scope", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"token": "anon"})
	})
	mux.HandleFunc("/v2/"+pinImageRepo+"/manifests/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer anon" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		d, ok := images[strings.TrimPrefix(r.URL.Path, "/v2/"+pinImageRepo+"/manifests/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Docker-Content-Digest", d)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// withForge points the release and registry lookups at srv.
func withForge(t *testing.T, srv *httptest.Server) {
	t.Helper()
	withServer(t, srv.URL)
	old := pinRegistryBase
	pinRegistryBase = srv.URL
	t.Cleanup(func() { pinRegistryBase = old })
}

// project writes a tacplus.yaml with the given floor ("" = none) and returns its directory.
func project(t *testing.T, floor string) string {
	t.Helper()
	dir := t.TempDir()
	yml := "language: go\n"
	if floor != "" {
		yml += "tacplus: \"" + floor + "\"\n"
	}
	if err := os.WriteFile(filepath.Join(dir, tacplusyaml.Filename), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func image(tag, digest string) string {
	return pinImageName + ":" + tag + "@" + digest
}

func TestPin_FloorLineNewestPatch(t *testing.T) {
	// Newest first by date, as the API orders them: a 2.6 backport (2.6.1) was
	// cut after 2.7.0, and the highest patch wins over the API order.
	withForge(t, fakeForge(t, []string{"v2.6.1", "v2.7.0", "v2.6.0"},
		map[string]string{"2.6.0": digest260, "2.6.1": digest261, "2.7.0": digest270}))
	dir := project(t, "2.6")

	if err := pin(dir, "", false); err != nil {
		t.Fatal(err)
	}
	got, err := tacplusyaml.ReadLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := tacplusyaml.Lock{Tacplus: "2.6.1", BuildImage: image("2.6.1", digest261)}
	if !got.Equal(want) {
		t.Fatalf("lock = %+v, want %+v", *got, want)
	}
}

func TestPin_ExistingLockKeepsItsLine(t *testing.T) {
	withForge(t, fakeForge(t, []string{"v2.7.0", "v2.6.1", "v2.6.0"},
		map[string]string{"2.6.0": digest260, "2.6.1": digest261, "2.7.0": digest270}))
	// Floor 2.4: the pin is on 2.6 and moves within 2.6, not to 2.7.
	dir := project(t, "2.4")
	if err := tacplusyaml.WriteLock(dir, tacplusyaml.Lock{Tacplus: "2.6.0", BuildImage: image("2.6.0", digest260)}); err != nil {
		t.Fatal(err)
	}
	if err := pin(dir, "", false); err != nil {
		t.Fatal(err)
	}
	got, _ := tacplusyaml.ReadLock(dir)
	if got.Tacplus != "2.6.1" {
		t.Fatalf("pin moved to %s, want 2.6.1", got.Tacplus)
	}
}

func TestPin_VersionFlag(t *testing.T) {
	withForge(t, fakeForge(t, []string{"v2.7.0", "v2.6.1", "v2.6.0"},
		map[string]string{"2.6.0": digest260, "2.6.1": digest261, "2.7.0": digest270}))
	dir := project(t, "2.6")

	if err := pin(dir, "2.6.0", false); err != nil {
		t.Fatal(err)
	}
	if got, _ := tacplusyaml.ReadLock(dir); got.Tacplus != "2.6.0" || got.BuildImage != image("2.6.0", digest260) {
		t.Fatalf("--version 2.6.0 pinned %+v", got)
	}
	if err := pin(dir, "2.7", false); err != nil {
		t.Fatal(err)
	}
	if got, _ := tacplusyaml.ReadLock(dir); got.Tacplus != "2.7.0" {
		t.Fatalf("--version 2.7 pinned %s", got.Tacplus)
	}
}

func TestPin_Refusals(t *testing.T) {
	withForge(t, fakeForge(t, []string{"v2.6.2", "v2.6.1", "v2.6.0", "v2.5.0"},
		map[string]string{"2.6.0": digest260, "2.6.1": digest261, "2.5.0": digest260}, "v2.6.2"))
	cases := []struct {
		name, floor, version, wantErr string
	}{
		{"no floor, no lock, no version", "", "", "--version"},
		{"below the floor", "2.6", "2.5", "needs tacplus 2.6"},
		{"no such line", "2.6", "2.9", "no release"},
		{"no such release", "2.6", "2.6.7", "no release v2.6.7"},
		{"release without binaries", "2.6", "2.6.2", "checksums.txt"},
		{"no build image for the release", "", "2.5.0", ""}, // has one: control
		{"bad version", "2.6", "2", "MAJOR.MINOR"},
	}
	for _, c := range cases {
		dir := project(t, c.floor)
		err := pin(dir, c.version, false)
		if c.wantErr == "" {
			if err != nil {
				t.Errorf("%s: pin = %v, want success", c.name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.wantErr) {
			t.Errorf("%s: pin = %v, want error containing %q", c.name, err, c.wantErr)
		}
		if _, statErr := os.Stat(filepath.Join(dir, tacplusyaml.LockFilename)); statErr == nil {
			t.Errorf("%s: a refused pin wrote %s", c.name, tacplusyaml.LockFilename)
		}
	}
}

func TestPin_BuildImageNotPublished(t *testing.T) {
	withForge(t, fakeForge(t, []string{"v2.6.1", "v2.6.0"}, map[string]string{"2.6.0": digest260}))
	dir := project(t, "2.6")
	err := pin(dir, "", false)
	if err == nil || !strings.Contains(err.Error(), "build:2.6.1") {
		t.Fatalf("pin with no build:2.6.1 = %v, want an error naming it", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, tacplusyaml.LockFilename)); statErr == nil {
		t.Fatal("pin wrote a lock without a build image digest")
	}
}

func TestPin_NoProject(t *testing.T) {
	err := pin(t.TempDir(), "2.6", false)
	if err == nil || !strings.Contains(err.Error(), tacplusyaml.Filename) {
		t.Fatalf("pin outside a project = %v, want an error naming %s", err, tacplusyaml.Filename)
	}
}

const (
	mainOld   = "1111111111111111111111111111111111111111"
	mainNew   = "2222222222222222222222222222222222222222"
	digestOld = "sha256:1110000000000000000000000000000000000000000000000000000000000000"
	digestNew = "sha256:2220000000000000000000000000000000000000000000000000000000000000"
)

// fakeMain serves main's newest green build (#1154): main-green's head
// commit, build.lock at each commit in buildLocks (commit → its build_image),
// and the compare API, where ahead[old+"..."+new] is "ahead" and any other
// pair "behind".
func fakeMain(t *testing.T, head string, buildLocks map[string]string, ahead map[string]bool) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/"+upgradeRepo+"/commits/"+pinMainBranch, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"sha": head})
	})
	mux.HandleFunc("/repos/"+upgradeRepo+"/contents/build.lock", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/vnd.github.raw" {
			http.Error(w, "want raw", http.StatusBadRequest)
			return
		}
		img, ok := buildLocks[r.URL.Query().Get("ref")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, "# the build image\nbuild_image: %s\n", img)
	})
	mux.HandleFunc("/repos/"+upgradeRepo+"/compare/", func(w http.ResponseWriter, r *http.Request) {
		status := "behind"
		if ahead[strings.TrimPrefix(r.URL.Path, "/repos/"+upgradeRepo+"/compare/")] {
			status = "ahead"
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"status": status})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func mainLock(commit, digest string) tacplusyaml.Lock {
	return tacplusyaml.Lock{Tacplus: tacplusyaml.Main, Commit: commit, BuildImage: image("20261128-336b3fa", digest)}
}

// --version main pins main-green's head and the build image its build.lock
// names there; no floor is needed.
func TestPin_Main(t *testing.T) {
	withForge(t, fakeMain(t, mainNew, map[string]string{mainNew: image("20261128-336b3fa", digestNew)}, nil))
	dir := project(t, "")
	if err := pin(dir, "main", false); err != nil {
		t.Fatal(err)
	}
	got, err := tacplusyaml.ReadLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := mainLock(mainNew, digestNew); !got.Equal(want) {
		t.Fatalf("lock = %+v, want %+v", *got, want)
	}
}

// A lock on main follows main: a plain `tacplus pin` (the relock) moves it to
// main's newest green build, forward only, and says the commit range.
func TestPin_MainRelock(t *testing.T) {
	withForge(t, fakeMain(t, mainNew,
		map[string]string{mainNew: image("20261128-336b3fa", digestNew)},
		map[string]bool{mainOld + "..." + mainNew: true}))
	dir := project(t, "2.6") // a floor is no obstacle: main is past every release
	if err := tacplusyaml.WriteLock(dir, mainLock(mainOld, digestOld)); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		if err := pin(dir, "", false); err != nil {
			t.Fatal(err)
		}
	})
	if got, _ := tacplusyaml.ReadLock(dir); !got.Equal(mainLock(mainNew, digestNew)) {
		t.Fatalf("relock = %+v, want main at %s", *got, mainNew)
	}
	if want := upgradeDownloadBase + "/" + upgradeRepo + "/compare/" + mainOld + "..." + mainNew; !strings.Contains(out, want) {
		t.Fatalf("relock output does not name the range %s:\n%s", want, out)
	}
}

// main-green behind the lock's commit (a lock moved by hand to a newer
// commit): the pin never moves backwards.
func TestPin_MainNeverBackwards(t *testing.T) {
	withForge(t, fakeMain(t, mainOld, map[string]string{mainOld: image("20261128-336b3fa", digestOld)}, nil))
	dir := project(t, "")
	if err := tacplusyaml.WriteLock(dir, mainLock(mainNew, digestNew)); err != nil {
		t.Fatal(err)
	}
	if err := pin(dir, "", false); err != nil {
		t.Fatal(err)
	}
	if got, _ := tacplusyaml.ReadLock(dir); !got.Equal(mainLock(mainNew, digestNew)) {
		t.Fatalf("pin moved a main lock backwards: %+v", *got)
	}
}

// A floor of main (tacplus: main in tacplus.yaml or fleet.yaml) pins main,
// and refuses a release.
func TestPin_MainFloor(t *testing.T) {
	srv := fakeMain(t, mainNew, map[string]string{mainNew: image("20261128-336b3fa", digestNew)}, nil)
	withForge(t, srv)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "fleet.yaml"), []byte("tacplus: main\nservices: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := pin(dir, "", false); err != nil {
		t.Fatal(err)
	}
	if got, _ := tacplusyaml.ReadLock(dir); !got.IsMain() || got.Commit != mainNew {
		t.Fatalf("a fleet on main pinned %+v", *got)
	}
	// A release pin under a floor of main moves to main.
	if err := tacplusyaml.WriteLock(dir, tacplusyaml.Lock{Tacplus: "2.6.1", BuildImage: image("2.6.1", digest261)}); err != nil {
		t.Fatal(err)
	}
	if err := pin(dir, "", false); err != nil {
		t.Fatal(err)
	}
	if got, _ := tacplusyaml.ReadLock(dir); !got.IsMain() {
		t.Fatalf("a release pin under tacplus: main stayed %+v", *got)
	}
	// And a release asked for is refused there.
	if err := pin(dir, "2.6.1", false); err == nil || !strings.Contains(err.Error(), "follows tacplus main") {
		t.Fatalf("pin --version 2.6.1 under tacplus: main = %v, want a refusal", err)
	}
}

// A main build whose build.lock is missing or not by digest is refused, and
// nothing is written.
func TestPin_MainRefusals(t *testing.T) {
	for name, locks := range map[string]map[string]string{
		"no build.lock":          {},
		"build image by tag":     {mainNew: pinImageName + ":latest"},
		"build image not ghcr's": {mainNew: "docker.io/library/debian@" + digestNew},
	} {
		withForge(t, fakeMain(t, mainNew, locks, nil))
		dir := project(t, "")
		if err := pin(dir, "main", false); err == nil || !strings.Contains(err.Error(), "build.lock") {
			t.Errorf("%s: pin = %v, want an error naming build.lock", name, err)
		}
		if _, statErr := os.Stat(filepath.Join(dir, tacplusyaml.LockFilename)); statErr == nil {
			t.Errorf("%s: a refused pin wrote %s", name, tacplusyaml.LockFilename)
		}
	}
}

// A repository that pins only its build image (build.lock, no tacplus.yaml or
// fleet.yaml) may follow main too: the pin goes into build.lock.
func TestPin_MainBuildLock(t *testing.T) {
	withForge(t, fakeMain(t, mainNew, map[string]string{mainNew: image("20261128-336b3fa", digestNew)}, nil))
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "build.lock"), []byte("build_image: "+image("2.6.1", digest261)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := pin(dir, "main", false); err != nil {
		t.Fatal(err)
	}
	got, err := tacplusyaml.ReadLockFile(dir, "build.lock")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Equal(mainLock(mainNew, digestNew)) {
		t.Fatalf("build.lock = %+v", *got)
	}
	if _, statErr := os.Stat(filepath.Join(dir, tacplusyaml.LockFilename)); statErr == nil {
		t.Fatal("a build.lock repository got a tacplus.lock")
	}
}

func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	done := make(chan string)
	go func() {
		data, _ := io.ReadAll(r)
		done <- string(data)
	}()
	defer func() { os.Stdout = old }()
	f()
	w.Close()
	os.Stdout = old
	return <-done
}

// dependsProject is a project on floor 2.6 that follows kernel at main:
// kernel's contract a git repository the registry names. It returns the
// project's directory and a function committing on kernel's main.
func dependsProject(t *testing.T) (string, func() string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir()) // the proto cache
	root := t.TempDir()
	kernel := filepath.Join(root, "kernel")
	write := func(p, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(kernel, "proto", "dependencies.yaml"), "{}\n")
	write(filepath.Join(kernel, "proto", "registry.yaml"), "services:\n    - {name: kernel, id: 8}\n")
	git(t, kernel, "init", "-q", "-b", "main")
	n := 0
	commit := func() string {
		n++
		write(filepath.Join(kernel, "proto", "services", "kernel.proto"), fmt.Sprintf("syntax = \"proto3\";\npackage kernel;\n// %d\n", n))
		git(t, kernel, "add", ".")
		git(t, kernel, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "main")
		return strings.TrimSpace(git(t, kernel, "rev-parse", "HEAD"))
	}
	commit()
	global := filepath.Join(root, "registry")
	write(filepath.Join(global, "registry.yaml"), "scope: global\nservices:\n    - {name: kernel, id: 8, contract: file://"+kernel+", visibility: public}\n")
	dir := filepath.Join(root, "eventbus")
	write(filepath.Join(dir, tacplusyaml.Filename), "language: go\ntacplus: \"2.6\"\noutput-dir: out\nsrc: proto\ndepends: [kernel@main]\n")
	write(filepath.Join(dir, "proto", "dependencies.yaml"), "{}\n")
	write(filepath.Join(dir, "proto", "registry.yaml"), "registries: ["+global+"]\nservices:\n    - {name: eventbus, id: 18}\n")
	return dir, commit
}

// tacplus pin locks a dependency followed at main at its contract's main head
// beside the release, and moves it when main moves; --check writes nothing
// and fails exactly when pinning would change the lock.
func TestPin_DependsAtMain(t *testing.T) {
	withForge(t, fakeForge(t, []string{"v2.6.1", "v2.6.0"}, map[string]string{"2.6.0": digest260, "2.6.1": digest261}))
	dir, commitKernel := dependsProject(t)
	first := commitKernel()

	if err := pin(dir, "", true); err == nil {
		t.Fatal("pin --check with no lock passed")
	}
	if _, err := os.Stat(filepath.Join(dir, tacplusyaml.LockFilename)); err == nil {
		t.Fatal("pin --check wrote a lock")
	}
	if err := pin(dir, "", false); err != nil {
		t.Fatal(err)
	}
	locked := func() tacplusyaml.Lock {
		t.Helper()
		l, err := tacplusyaml.ReadLock(dir)
		if err != nil {
			t.Fatal(err)
		}
		return *l
	}
	want := tacplusyaml.Lock{Tacplus: "2.6.1", BuildImage: image("2.6.1", digest261),
		Depends: []tacplusyaml.LockedDepend{{Name: "kernel", Version: tacplusyaml.MainVersion(first), Commit: first}}}
	if got := locked(); !got.Equal(want) {
		t.Fatalf("lock = %+v, want %+v", got, want)
	}
	if err := pin(dir, "", true); err != nil {
		t.Fatalf("pin --check of a current lock = %v", err)
	}

	second := commitKernel()
	if err := pin(dir, "", true); err == nil || !strings.Contains(err.Error(), "run tacplus pin") {
		t.Fatalf("pin --check after kernel's main moved = %v, want a failure", err)
	}
	if got := locked(); !got.Equal(want) {
		t.Fatalf("pin --check changed the lock to %+v", got)
	}
	if err := pin(dir, "", false); err != nil {
		t.Fatal(err)
	}
	want.Depends[0] = tacplusyaml.LockedDepend{Name: "kernel", Version: tacplusyaml.MainVersion(second), Commit: second}
	if got := locked(); !got.Equal(want) {
		t.Fatalf("relocked = %+v, want %+v", got, want)
	}

	// The release moving is reported by --check as well.
	withForge(t, fakeForge(t, []string{"v2.6.2", "v2.6.1"}, map[string]string{"2.6.1": digest261, "2.6.2": digest260}))
	if err := pin(dir, "", true); err == nil {
		t.Fatal("pin --check with a newer patch out passed")
	}
}
