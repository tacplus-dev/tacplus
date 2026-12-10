// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var updateGoldens = flag.Bool("update", false, "rewrite fleet lock goldens")

func goldenRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func goldenBuild(t *testing.T, fl, out string) *Lock {
	t.Helper()
	res, err := Build(fl, out)
	if err != nil {
		t.Fatal(err)
	}
	return res.Lock
}

// Compare the written bytes, sharing token numbers across files in argument
// order. Only fakeImage digests (which include the temp path) and the hash
// of box.lock (which contains those images) are variable SHA-256 values.
func checkGoldenFiles(t *testing.T, fl, out string, lock *Lock, files ...string) {
	t.Helper()
	variableSHA := map[string]bool{}
	for _, s := range lock.Services {
		image, err := fakeImage(s.Repo, s.Version)
		if err != nil {
			t.Fatal(err)
		}
		_, digest, _ := strings.Cut(image, "@sha256:")
		variableSHA[digest] = true
	}
	if lock.Box != nil {
		data := goldenRead(t, filepath.Join(out, BoxDir, BoxLockFile))
		variableSHA[sha256Hex([]byte(data))] = true
	}
	commits, hashes := map[string]string{}, map[string]string{}
	hex := regexp.MustCompile(`\b([0-9a-f]{40}|[0-9a-f]{64})\b`)
	for _, file := range files {
		path := filepath.Join(fl, LockFile)
		switch file {
		case BoxManifestFile, BoxLockFile:
			path = filepath.Join(out, BoxDir, file)
		}
		data := strings.ReplaceAll(goldenRead(t, path), filepath.Dir(fl), "ROOT")
		got := hex.ReplaceAllStringFunc(data, func(value string) string {
			seen, prefix := commits, "COMMIT"
			if len(value) == 64 {
				if !variableSHA[value] {
					return value
				}
				seen, prefix = hashes, "SHA"
			}
			if seen[value] == "" {
				seen[value] = fmt.Sprintf("%s-%d", prefix, len(seen)+1)
			}
			return seen[value]
		})
		wantPath := filepath.Join("testdata", "golden", file)
		if *updateGoldens {
			write(t, wantPath, got)
		} else if want := goldenRead(t, wantPath); got != want {
			t.Errorf("%s differs from %s\nwant:\n%s\ngot:\n%s", path, wantPath, want, got)
		}
	}
}

func goldenImagesFleet(t *testing.T, images, golden string) {
	t.Helper()
	root := t.TempDir()
	fl, _ := twoServiceFleet(t, root, "1.2")
	manifest := filepath.Join(fl, ManifestFile)
	write(t, manifest, "images: "+images+"\n"+goldenRead(t, manifest))
	out := filepath.Join(root, "build")
	checkGoldenFiles(t, fl, out, goldenBuild(t, fl, out), golden)
}

func TestGoldenLockWithoutFleetBuilt(t *testing.T) {
	goldenImagesFleet(t, "release", "without-fleet-built.lock")
}

func TestGoldenLockImagesSource(t *testing.T) {
	goldenImagesFleet(t, "source", "images-source.lock")
}

func goldenBoxFleet(t *testing.T) (string, string) {
	t.Helper()
	fl, _ := boxFleet(t, nil, testFleetbox)
	// Keep the kernel, gateway and beta (the kernel's dependency).
	manifest := filepath.Join(fl, ManifestFile)
	echo := regexp.MustCompile(`(?m)^  - \{name: echo,.*\}\n`)
	write(t, manifest, echo.ReplaceAllString(goldenRead(t, manifest), ""))
	return fl, filepath.Join(fl, "build")
}

func TestGoldenLockWithBox(t *testing.T) {
	fl, out := goldenBoxFleet(t)
	checkGoldenFiles(t, fl, out, goldenBuild(t, fl, out), "with-box.lock", BoxManifestFile, BoxLockFile)
}

func TestGoldenOldLockKeepsBuiltGatewayAndBox(t *testing.T) {
	fl, out := goldenBoxFleet(t)
	old := goldenBuild(t, fl, out)
	for i := range old.Services {
		s := &old.Services[i]
		s.ImageFrom, s.FleetBuiltBy, s.FleetBuilt = "", "", false
		if s.Name == GatewayService {
			old.Gateway = &LockedGateway{
				Version: s.Version, Commit: s.Commit, Platform: "linux/amd64",
				BuildImage: "example.org/builder@" + mainDigest,
				BaseImages: []string{"example.org/base@" + mainDigest},
				Outputs:    []LockedOutput{{Name: "binary", SHA256: strings.Repeat("cd", 32)}},
				Image:      "example.org/gateway@" + mainDigest,
			}
		}
	}
	old.Box.Platform = old.Gateway.Platform
	old.Box.GatewayImage = old.Gateway.Image
	old.Box.Image = "example.org/box@" + mainDigest
	path := filepath.Join(fl, LockFile)
	if err := writeLock(old, path); err != nil {
		t.Fatal(err)
	}
	input := goldenRead(t, path)
	for _, key := range []string{"image_from:", "fleet_built_by:", "fleet_built:"} {
		if strings.Contains(input, key) {
			t.Fatalf("old lock fixture contains %s", key)
		}
	}
	checkGoldenFiles(t, fl, out, goldenBuild(t, fl, out), "old-lock-rebuilt.lock")
}
