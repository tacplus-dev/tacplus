// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestReleaseRejectsMalformedGenerationInputs(t *testing.T) {
	root := t.TempDir()
	fl, _ := twoServiceFleet(t, root, "1.2")
	commit := commitOfTag(t, "file://"+filepath.Join(root, "alpha-repo"), "v1.0.0")
	header := "releases:\n  - name: alpha\n    commit: " + commit + "\n    image: " + mainImage("alpha", commit) + "\n    generation_inputs:\n"
	digest := strings.Repeat("ab", 32)
	for _, record := range []string{
		"      inputs_digest: bad\n      contracts: {services/alpha.proto: " + digest + "}\n",
		"      inputs_digest: " + digest + "\n      contracts: {}\n",
		"      inputs_digest: " + digest + "\n      contracts: {services/alpha.proto: BAD}\n",
		"      inputs_digest: " + digest + "\n      contracts: {../alpha.proto: " + digest + "}\n",
	} {
		write(t, filepath.Join(fl, ReleasesFile), header+record)
		if _, err := Check(fl); err == nil || !strings.Contains(err.Error(), "alpha") || !strings.Contains(err.Error(), "generation_inputs") {
			t.Fatalf("check accepted malformed release metadata or missed service: %v", err)
		}
	}
	if _, err := Build(fl, filepath.Join(root, "out")); err == nil || !strings.Contains(err.Error(), "generation_inputs") {
		t.Fatalf("build accepted malformed metadata: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fl, LockFile)); !os.IsNotExist(err) {
		t.Fatalf("rejected release wrote a lock: %v", err)
	}
}

// Produce the release record from the publisher's descriptors. The consuming
// fleet starts in another directory with no lock to use as a baseline.
func TestReleaseComparesPublishedGenerationInputs(t *testing.T) {
	root := t.TempDir()
	publisher, beta := twoServiceFleet(t, root, "1.2")
	if _, err := Build(publisher, filepath.Join(root, "published")); err != nil {
		t.Fatal(err)
	}
	merged := filepath.Join(root, "published", "proto")
	scoper, err := NewScoper(merged)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := scoper.Scope("alpha", []string{"beta@1.2"}, false)
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := ReadGenerationInputs(merged, scope)
	if err != nil {
		t.Fatal(err)
	}
	commit := commitOfTag(t, "file://"+filepath.Join(root, "alpha-repo"), "v1.0.0")
	fl := filepath.Join(root, "consumer")
	for _, name := range []string{ManifestFile, "dependencies.yaml"} {
		write(t, filepath.Join(fl, name), goldenRead(t, filepath.Join(publisher, name)))
	}
	publish := func() {
		t.Helper()
		r := Release{Name: "alpha", Commit: commit, Image: mainImage("alpha", commit), GenerationInputs: inputs}
		b, err := yaml.Marshal(map[string][]Release{"releases": {r}})
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(fl, ReleasesFile), string(b))
	}
	publish()
	matched, err := Build(fl, filepath.Join(root, "matched"))
	if err != nil {
		t.Fatal(err)
	}
	if got := matched.Lock.Services[0].InputsDigest; got != inputs.InputsDigest {
		t.Fatalf("alpha inputs = %s, want %s", got, inputs.InputsDigest)
	}
	checkStale := func(want bool) {
		t.Helper()
		list, err := Check(fl)
		if err != nil {
			t.Fatal(err)
		}
		if list[0].Name != "alpha" || list[0].Stale() != want {
			t.Errorf("alpha = %+v, want stale %t", list[0], want)
		}
	}
	checkStale(false)
	digest := inputs.InputsDigest
	inputs.InputsDigest = strings.Repeat("ab", 32)
	publish()
	checkStale(true)
	if _, err := Build(fl, filepath.Join(root, "bad-summary")); err == nil || !strings.Contains(err.Error(), "alpha") {
		t.Errorf("mismatched aggregate: %v", err)
	}
	inputs.InputsDigest = digest
	publish()
	if err := os.Remove(filepath.Join(fl, LockFile)); err != nil {
		t.Fatal(err)
	}
	dir := strings.TrimPrefix(beta, "file://")
	contract := filepath.Join(dir, "proto", "services", "beta.proto")
	write(t, contract, strings.Replace(goldenRead(t, contract), "string m = 1;", "string m = 1; int32 extra = 2;", 1))
	release(t, dir, "v1.2.11")
	_, err = Build(fl, filepath.Join(root, "changed"))
	if err == nil || !strings.Contains(err.Error(), "alpha") || !strings.Contains(err.Error(), "services/beta.proto") {
		t.Fatalf("dependency drift must name alpha and services/beta.proto: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fl, LockFile)); !os.IsNotExist(err) {
		t.Fatalf("refused drift wrote a lock: %v", err)
	}
	manifest := filepath.Join(fl, ManifestFile)
	write(t, manifest, "images: source\n"+goldenRead(t, manifest))
	if _, err := Build(fl, filepath.Join(root, "source")); err != nil {
		t.Fatal(err)
	}
	checkStale(false)
}

// A changed descriptor set must be rejected even when a record incorrectly
// repeats the matching aggregate.
func TestReleaseComparesAddedAndRemovedContracts(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	a := &GenerationInputs{InputsDigest: digest, Contracts: map[string]string{"services/alpha.proto": digest}}
	b := &GenerationInputs{InputsDigest: digest, Contracts: map[string]string{"services/alpha.proto": digest, "services/beta.proto": digest}}
	if err := a.compare(b); err == nil || !strings.Contains(err.Error(), `"services/beta.proto" is absent from the released image`) {
		t.Errorf("contract missing from the release: %v", err)
	}
	if err := b.compare(a); err == nil || !strings.Contains(err.Error(), `"services/beta.proto" is absent from the fleet scope`) {
		t.Errorf("contract missing from the fleet: %v", err)
	}
}

// The released alpha client consumes beta's published contract, before any
// fleet knows which callers it will admit to beta's server.
func unstampedCallerFleet(t *testing.T, root string) (string, string, string, string) {
	t.Helper()
	fl, beta := twoServiceFleet(t, root, "1.2")
	a := filepath.Join(root, "alpha-repo")
	b := strings.TrimPrefix(beta, "file://")
	alphaProto := filepath.Join(a, "proto", "services", "alpha.proto")
	betaProto := filepath.Join(b, "proto", "services", "beta.proto")
	write(t, alphaProto, strings.Replace(goldenRead(t, alphaProto), "message PingRequest", "option (spec.grpc_s2s_client) = {service: \"beta.Beta\"};\nmessage PingRequest", 1))
	write(t, betaProto, strings.Replace(goldenRead(t, betaProto), `auth_services: ["*"]`, "auth_services_from_fleet: true", 1))
	config := filepath.Join(b, "tacplus.yaml")
	write(t, config, goldenRead(t, config)+"fleet-built: true\n")
	write(t, filepath.Join(b, "Dockerfile"), "FROM scratch\n")
	registerFleetBuilt(t, filepath.Join(root, "registry"), "beta")
	release(t, b, "v1.2.11")
	alpha := release(t, a, "v1.0.1")
	src := filepath.Join(root, "published", "proto")
	for _, p := range []string{alphaProto, betaProto} {
		write(t, filepath.Join(src, "services", filepath.Base(p)), goldenRead(t, p))
	}
	write(t, filepath.Join(src, "registry.yaml"), goldenRead(t, filepath.Join(root, "registry", "registry.yaml")))
	return fl, beta, commitOfTag(t, alpha, "v1.0.1"), src
}

func TestReleaseComparesBeforeCallerStamp(t *testing.T) {
	root := t.TempDir()
	fl, _, commit, src := unstampedCallerFleet(t, root)
	inputs, err := ReadGenerationInputs(src, &Scope{Files: []string{"services/alpha.proto", "services/beta.proto"}})
	if err != nil {
		t.Fatal(err)
	}
	r := Release{Name: "alpha", Commit: commit, Image: mainImage("alpha", commit), GenerationInputs: inputs}
	b, err := yaml.Marshal(map[string][]Release{"releases": {r}})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(fl, ReleasesFile), string(b))
	result, err := Build(fl, filepath.Join(root, "out"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(goldenRead(t, filepath.Join(result.ProtoDir, "services", "beta.proto")), `auth_services: ["alpha"]`) {
		t.Fatal("beta's generated server must still receive the actual caller list")
	}
	report, err := Check(fl)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range report {
		if item.Name == "alpha" {
			if item.Stale() {
				t.Fatalf("newly verified alpha is stale: %+v", item)
			}
			return
		}
	}
	t.Fatal("alpha absent from check report")
}
