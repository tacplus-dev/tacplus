# Local development recipes.

pkg := "github.com/tacplus-dev/tacplus/pkg/buildinfo"

# Every recipe below that regenerates or compiles writes this checkout's shared
# target/ and generated-sources/ trees. Several background jobs run these
# against the SAME checkout at once and have corrupted each other's results
# three times (2026-08-19, -08-22, -08-23). So those recipes run through
# scripts/with-tree-lock.sh, which serializes them on a lock scoped to this
# checkout; a second caller waits for the first instead of racing it. The lock
# is re-entrant, so a locked recipe may call `just <other-locked-recipe>`.
# If you add a recipe that regenerates or compiles, prefix it with {{lock}} too.
lock := "bash scripts/with-tree-lock.sh"

# Pinned host protoc. The generator shells out to the host `protoc`, and the
# gencode protoc emits declares a MINIMUM protobuf runtime version; the runtime
# refuses gencode newer than itself. So every protobuf-java pin in this repo
# must move in lockstep with this value:
#   cross-test/current-generation/run.sh  write_java_compile_pom()
#   cross-test/cert-stream/run.sh         write_java_compile_pom()
#   cross-test/external-token/testdata/pom.xml
#   cross-test/stream-expiry/testdata/pom.xml
#   cross-test/uni-config/testdata/java/pom.xml
#   cross-test/consumer-contract/run.sh   (pom heredoc)
#   cross-test/server-runtime/fixture/java/pom.xml
#   cross-test/wire-corpus/decoder/java/pom.xml
#   cross-test/**/dependencies.yaml       com.google.protobuf:protobuf-java{,-util}
# On 2026-08-22 a `brew upgrade` silently moved protoc to 36.0 while the pins
# said 4.35.x, and three mandatory gates died with a three-layers-deep Java
# ExceptionInInitializerError instead of a version error. `just protoc-check`
# exists so that never happens silently again.
protoc_version := "36.0"

default: install

generate:
  {{lock}} go generate ./pkg/internal/proto/spec/...

build: generate
  mkdir -p bin
  {{lock}} go build -trimpath -ldflags="-s -w" -o bin/tacplus .

install: generate
  #!/usr/bin/env bash
  set -euo pipefail
  tag=$(git describe --tags --abbrev=0 2>/dev/null || echo "v0.0.0")
  sha=$(git rev-parse --short HEAD 2>/dev/null || echo "unknown")
  # Local build: mark the commit as a local build so it's never mistaken for CI.
  ldflags="-s -w -X {{pkg}}.Version=${tag} -X {{pkg}}.GitSha=${sha}-local"
  {{lock}} go install -trimpath -ldflags="$ldflags" .
  echo "Installed: tacplus ${tag}"

# generate first: the compiler imports the generated spec descriptors under the
# git-ignored target/, which a fresh checkout (CI, the nightly gates) lacks.
test: generate soundness
  {{lock}} go test ./...

# Model/template soundness gate. Runs as part of `test`.
soundness:
  {{lock}} go run ./cmd/soundness -root .

vet:
  go vet ./...

# End-to-end example: generate, build and run the Go server + TypeScript client
# in example/. See example/README.md.
example:
  bash example/run.sh

# The tacplus.dev site (site/, MkDocs + Material). cmd/sitegen stages the
# published repository documents and generates the annotation reference from
# pkg/proto/sys/spec.proto into site/docs (git-ignored), then MkDocs builds
# into site/build. Needs protoc and python3; the pinned toolchain from
# site/requirements.txt is installed into site/.venv on first use.
site: site-venv
  go run ./cmd/sitegen
  site/.venv/bin/mkdocs build --strict -f site/mkdocs.yml

# Local preview at http://127.0.0.1:8000 with live reload of site/docs. An
# edit to a repository document (docs/*.md, CONTRIBUTING.md, ...) or to
# spec.proto shows up after re-running this recipe.
site-serve: site-venv
  go run ./cmd/sitegen
  site/.venv/bin/mkdocs serve --strict -f site/mkdocs.yml

site-venv:
  #!/usr/bin/env bash
  set -euo pipefail
  if [[ ! -x site/.venv/bin/mkdocs || site/requirements.txt -nt site/.venv/.installed ]]; then
    python3 -m venv site/.venv
    site/.venv/bin/pip install --quiet -r site/requirements.txt
    touch site/.venv/.installed
  fi

current-generation:
  {{lock}} bash cross-test/current-generation/run.sh

# current-generation's shards (tacplus#977), one per line, `SHARD [DEP...]`:
# every language of every fixture, then checks across them. `just gates` runs
# each, `just current-generation-shard SHARD`, as a leg of its own in its pool
# (scripts/gates.sh), so the gate's wall time is its slowest shards', not that
# of its own pool in one slot.
current-generation-shards:
  @bash cross-test/current-generation/run.sh --list-shards

current-generation-shard shard:
  {{lock}} bash cross-test/current-generation/run.sh --shard {{shard}}

current-generation-go:
  {{lock}} bash cross-test/current-generation/run.sh --language go

current-generation-java:
  {{lock}} bash cross-test/current-generation/run.sh --language java

current-generation-rust:
  {{lock}} bash cross-test/current-generation/run.sh --language rust

current-generation-typescript:
  {{lock}} bash cross-test/current-generation/run.sh --language typescript

determinism:
  {{lock}} bash cross-test/determinism/run.sh

determinism-go:
  {{lock}} bash cross-test/determinism/run.sh --language go

determinism-rust:
  {{lock}} bash cross-test/determinism/run.sh --language rust

determinism-python:
  {{lock}} bash cross-test/determinism/run.sh --language python

determinism-typescript:
  {{lock}} bash cross-test/determinism/run.sh --language typescript

determinism-java:
  {{lock}} bash cross-test/determinism/run.sh --language java

# Assert the host protoc is no newer than the pin above. Run as the first
# step of `gates`; run it by hand after any toolchain upgrade.
#
# This is a CEILING, not an equality: protoc gencode declares a MINIMUM
# protobuf runtime version, and the runtime refuses gencode newer than
# itself, so any protoc <= protoc_version is safe (CI's base image uses
# 28.3, well under the ceiling, and is fine). Only a protoc newer than the
# pin is dangerous - confirmed 2026-09-21: protoc 36.2 gencode throws
# ExceptionInInitializerError against the pinned 4.36.0 runtime.
protoc-check:
  #!/usr/bin/env bash
  set -uo pipefail
  if ! command -v protoc >/dev/null 2>&1; then
    echo "protoc-check: protoc not found on PATH (expected libprotoc <= {{protoc_version}})" >&2
    exit 1
  fi
  actual="$(protoc --version | awk '{print $2}')"
  IFS='.' read -r actual_major actual_minor _ <<< "$actual"
  IFS='.' read -r pin_major pin_minor _ <<< "{{protoc_version}}"
  if (( actual_major > pin_major || (actual_major == pin_major && actual_minor > pin_minor) )); then
    {
      echo "protoc-check: host protoc is ${actual}, which is NEWER than the pinned ceiling {{protoc_version}}."
      echo "  protoc gencode declares a minimum protobuf runtime version, and every"
      echo "  protobuf-java pin in this repo is matched to protoc {{protoc_version}}. The"
      echo "  runtime refuses gencode newer than itself, so a protoc above the pin"
      echo "  produces gencode the pinned runtime cannot load."
      echo "  A mismatch does NOT surface as a version error: it surfaces as a Java"
      echo "  ExceptionInInitializerError from the protobuf runtime check, several"
      echo "  layers below anything that names a version."
      echo "  Fix: install protoc {{protoc_version}} or older, or - if you are"
      echo "  deliberately moving the toolchain - update protoc_version in justfile"
      echo "  AND every protobuf-java pin listed in the comment beside it."
    } >&2
    exit 1
  fi
  echo "protoc-check: libprotoc ${actual} (pinned ceiling {{protoc_version}})"

# Run the mandatory gate set (soundness, test, current-generation,
# determinism, cert-stream, ..., tacplus-script) and report a trustworthy overall
# pass/fail: the last line is `=== OVERALL fail=N ===`, and each gate's output
# sits between `=== GATE ===` and `=== GATE rc=N ===`. A naive
# `for g in ...; do just "$g"; done` loop whose last command per iteration is
# `echo` always exits 0 regardless of what failed inside — do not write that
# pattern again; this recipe exists so nobody has to.
#
# scripts/gates.sh runs the gates, the language legs of a gate that only
# names its legs (cert-stream: cert-stream-go ...) and the shards of a gate
# that lists them (current-generation-shards, tacplus#977), concurrently:
# GATES_JOBS at once, the CPUs by default (tacplus#300). The output and the
# verdict are the same whatever the cap; a table of each gate's and each
# shard's wall time, and the pool's use of the machine, comes last.
# A gate added here runs concurrently with every other: it must not write a
# path another gate writes (each takes its own work directory, its Rust builds
# in $CARGO_TARGET_DIR, the tacplus binary in $TACPLUS_BIN).
#
# Runs against the HOST toolchain, so it starts with protoc-check. If your
# host protoc is newer than the pinned ceiling and no older build is
# installable, use `just gates-container` instead: it runs these same gates
# inside the CI base image, whose protoc is pinned well under the ceiling.
#
# The tree lock is held across the WHOLE suite, not once per gate: taking it
# per gate would let another job interleave a regeneration between two of them.
# The nested `just` calls re-enter this same lock.
gates:
  {{lock}} bash scripts/gates.sh soundness test current-generation determinism cert-stream stream-expiry rotation memberport claims-provenance accounting-identity w2s-validate c2d-server zero-rpc-s2s config-push llm-rule jwk-alg redact trace-carry trace-id trace-token floors uni-config flock tacplus-script

# The gates of one language (tacplus#976): what a land changing only
# pkg/internal/LANG/ or pkg/templates/LANG/ runs instead of `just gates`
# (gates.yaml). Every leg of `gates` that generates LANG, with soundness, test
# and floors, through the same scripts/gates.sh; scripts/gate-sets.sh names
# the legs, and a gate added to `gates` above is added to its table too
# (scripts/gate_sets_test.go).
gates-lang LANG:
  {{lock}} bash scripts/gates.sh $(bash scripts/gate-sets.sh legs {{quote(LANG)}})

# For a diff (BASE..HEAD; default: since origin/main), or the paths given
# (`just gate-audit --paths pkg/internal/go/x.go`): the gate sets gates.yaml
# chooses for it and why, the legs they run and their total minutes.
gate-audit *ARGS:
  @bash scripts/gate-sets.sh audit {{ARGS}}

# Run `just gates` inside the tacplus build image instead of against the
# host toolchain: every SDK and tool at the pinned versions, with no host
# installs. This is the image CI and the nightly gates run in.
gates-container:
  #!/usr/bin/env bash
  set -euo pipefail
  cd {{justfile_directory()}}
  # The full gate set inside the tacplus build image, as the nightly gates
  # run it. TACPLUS_BUILD_IMAGE=tacplus-local/build:latest uses the one
  # `just images` built instead of the published one.
  image="${TACPLUS_BUILD_IMAGE:-ghcr.io/tacplus-dev/tacplus/build:latest}"
  docker run --rm -v "$PWD:/workspace" -w /workspace "$image" \
    bash -c 'git config --global --add safe.directory /workspace && just gates'

# The gates of a change to documentation only: what a land of one runs instead
# of `just gates` (gates.yaml, tacplus#266; tacplus-dev/looper README, Gates
# scaled to the diff). Minutes, not hours:
#   - the planning files check, as the planning-files workflow runs it, against
#     LOOPER_GATES_BASE (the main a land is rebased on; else origin/main's
#     merge base). PLANNING_FILES_CHECK names a local copy; else the one on
#     PATH; else tacplus-dev/looper main's, fetched.
#   - every relative link of every tracked Markdown document resolves
#     (cmd/sitegen -check-links).
#   - no secret in the history (gitleaks with .gitleaks.toml, as CI runs it).
#   - `just test`: README.md is current with README.src.md and docs/snippets/
#     (TestReadmeIsCurrent), docs/*.md are compiled into the compiler and its
#     generated registry (docs/embed.go), and soundness and Go tests pin docs
#     text. docs/embed.go and docs/AGENT.md.tmpl are code: gates.yaml runs
#     the full gates for them.
docs:
  #!/usr/bin/env bash
  set -euo pipefail
  cd {{justfile_directory()}}
  base="${LOOPER_GATES_BASE:-$(git merge-base HEAD origin/main 2>/dev/null || true)}"
  check="${PLANNING_FILES_CHECK:-$(command -v planning-files-check || true)}"
  if [[ -z "$check" ]]; then
    check="$(mktemp)"; trap 'rm -f "$check"' EXIT
    curl -fsSL --retry 5 -o "$check" https://raw.githubusercontent.com/tacplus-dev/looper/main/planning-files-check
  fi
  echo "=== planning-files-check ${base:-(no base)} ==="
  bash "$check" "$base"
  echo "=== links ==="
  go run ./cmd/sitegen -check-links
  echo "=== gitleaks ==="
  if command -v gitleaks >/dev/null; then
    gitleaks git --no-banner --redact .
  else
    go run github.com/zricethezav/gitleaks/v8@v8.30.1 git --no-banner --redact .
  fi
  echo "=== test ==="
  just test

# Formal verification (#275): Kani on the generated Rust and OpenJML ESC on the
# generated Java of cross-test/proto (Go is not formally verified, by decision).
# NOT a gate, and `just gates` must never reach it (scripts/verify_test.go): it
# needs the build image's verifiers and far more memory and time than a land.
# The build pipeline runs it on every release tag, and nightly when
# `just verify-changed <last verified sha>` prints `run`. All of it lives in
# scripts/verify.sh, whose inputs verify-changed watches; keep this a call.
verify *LANGUAGES:
  {{lock}} bash scripts/verify.sh {{LANGUAGES}}

# Prints `run` when something `just verify` depends on changed since SHA (or
# when it cannot tell), else `skip: unchanged since SHA, verified then`.
verify-changed SHA="":
  @bash scripts/verify-changed.sh {{ if SHA == "" { "" } else { quote(SHA) } }}

# The code tacplus generates, for the build pipeline's security checks (#376,
# tacplus-dev/looper#108): every proto set the current-generation gate builds,
# in each language, written into DIR (empty or absent; outside the checkout
# unless git ignores it; relative to the checkout's root) as trees its
# scanners load. The gates job runs it after `just gates` and the security job
# scans DIR as generated/, with security-exceptions.yaml. NOT a gate
# (scripts/generated_test.go); all of it lives in scripts/generated.sh.
generated DIR:
  {{lock}} bash scripts/generated.sh {{quote(DIR)}}

# docs/USER.md's "Which services a fleet builds" table, regenerated from
# tacplus-dev/registry's main (#1038): each registered service with a contract,
# release or fleet, and why. Not a gate (it reads the network); CHECK=1 changes
# nothing and fails when the table is not the registry's.
fleet-built-table: generate
  #!/usr/bin/env bash
  set -euo pipefail
  cd {{justfile_directory()}}
  reg="$(mktemp -d)"; trap 'rm -rf "$reg"' EXIT
  git clone -q --depth 1 https://github.com/tacplus-dev/registry.git "$reg"
  go run . registry fleet-built --proto-dir "$reg" --doc docs/USER.md ${CHECK:+--check}

# The version floors tacplus hands its consumers, against OSV (#949): every
# floor a generated manifest (Cargo.toml, package.json, pyproject.toml, .csproj,
# Package.swift) or a dependencies.yaml inventory declares, the database
# queried at run time. Fails on an advisory the floor itself admits. A gate;
# all of it lives in scripts/floors.sh.
floors:
  {{lock}} bash scripts/floors.sh

# The build image's tacplus (images/tacplus.sh, #193) against a fake release
# forge: a pin runs exactly; a checksum mismatch, a missing pin and a line
# mismatch are refused; a cached version runs offline; and the same pinned
# commit built twice, before and after a newer patch, generates the same
# output with two real tacplus builds. Under dash (POSIX sh) when installed.
tacplus-script: generate
  {{lock}} bash images/tacplus_test.sh

# The generated member port (tacplus#212, on gRPC since #321, Go and Rust since
# #322): each language's memberport-peer and stream-expiry tests over real
# sockets, and Java's Hazelcast test. MEMBERPORT_SOAK=1 adds the soak.
memberport: memberport-java memberport-go memberport-rust

memberport-java:
  {{lock}} bash cross-test/memberport/run.sh --language java

memberport-go:
  {{lock}} bash cross-test/memberport/run.sh --language go --interop

memberport-rust:
  {{lock}} bash cross-test/memberport/run.sh --language rust --interop

# Behavioral coverage of the generated TLS/SMB cert-stream loops.
cert-stream: cert-stream-go cert-stream-java cert-stream-rust

cert-stream-go:
  {{lock}} bash cross-test/cert-stream/run.sh --language go

cert-stream-java:
  {{lock}} bash cross-test/cert-stream/run.sh --language java

cert-stream-rust:
  {{lock}} bash cross-test/cert-stream/run.sh --language rust

# Make-before-break stream rotation (tacplus#322): the generated Go, Java and
# Rust server and client carry each stream shape across several 3 s token lifetimes with no
# loss, duplication or reordering, and fail closed (mint failure, revocation,
# another subject, a leg cut without `last`, fallback to the plain method).
# The gate runs the client-only targets' legs too (rotation-clients below,
# tacplus#323), each a leg of its own: gates.sh splits a gate one level deep.
rotation: rotation-go rotation-java rotation-rust rotation-clients-typescript rotation-clients-python rotation-clients-csharp rotation-clients-swift rotation-clients-typescript-w2s rotation-clients-python-w2s rotation-clients-swift-w2s

rotation-go:
  {{lock}} bash cross-test/rotation/run.sh --language go

rotation-java:
  {{lock}} bash cross-test/rotation/run.sh --language java

rotation-rust:
  {{lock}} bash cross-test/rotation/run.sh --language rust

# Make-before-break stream rotation for the client-only targets (tacplus#323):
# the generated TypeScript, Python, C# and Swift C2S clients carry each stream shape across several
# 3 s token lifetimes on the generated Go server's <Svc>Rotating sibling, with
# no loss, duplication or reordering, and fail closed (another subject,
# revocation, fallback to the plain method). The -w2s legs run the TypeScript,
# Python and Swift W2S clients (SSE; WebSocket but Swift's) the same way, through a stand-in of
# the gateway's W2S rotation wire (tacplus-dev/gateway#67).
rotation-clients: rotation-clients-typescript rotation-clients-python rotation-clients-csharp rotation-clients-swift rotation-clients-typescript-w2s rotation-clients-python-w2s rotation-clients-swift-w2s

rotation-clients-typescript:
  {{lock}} bash cross-test/rotation-clients/run.sh --language typescript

rotation-clients-python:
  {{lock}} bash cross-test/rotation-clients/run.sh --language python

rotation-clients-csharp:
  {{lock}} bash cross-test/rotation-clients/run.sh --language csharp

rotation-clients-swift:
  {{lock}} bash cross-test/rotation-clients/run.sh --language swift

rotation-clients-typescript-w2s:
  {{lock}} bash cross-test/rotation-clients/run.sh --language typescript-w2s

rotation-clients-python-w2s:
  {{lock}} bash cross-test/rotation-clients/run.sh --language python-w2s

rotation-clients-swift-w2s:
  {{lock}} bash cross-test/rotation-clients/run.sh --language swift-w2s

# Server-side stream credential expiry (issue #260): a client-streaming, a
# server-streaming and a bidi stream opened with a short-lived token that is
# never rotated are ended by the real generated server at the token's exp,
# UNAUTHENTICATED (API.md, Client Send Contract).
stream-expiry: stream-expiry-go stream-expiry-java stream-expiry-rust

stream-expiry-go:
  {{lock}} bash cross-test/stream-expiry/run.sh --language go

stream-expiry-java:
  {{lock}} bash cross-test/stream-expiry/run.sh --language java

stream-expiry-rust:
  {{lock}} bash cross-test/stream-expiry/run.sh --language rust

# Behavioral coverage of the generated Java subscriber's backoff on a clean
# stream close: a peer that ends every stream with OK must not drive a tight
# re-resolve loop.
subscriber-clean-close:
  {{lock}} bash cross-test/subscriber-clean-close/run.sh

# Behavioral coverage of the generated Java static pool's latency: a slow READY
# endpoint must be shed for a fast one after a ping, as the Go and Rust chassis do.
endpoint-latency:
  {{lock}} bash cross-test/endpoint-latency/run.sh

# Three-hop chain of generated Rust ContractApi servers and clients (issue #38):
# leaf receives no more than the root's budget, its handler stops at the root's
# deadline, and it receives the root's trace_id through mid (#310). Not in
# `gates` yet (PROPOSALS.md).
outbound-deadline: generate
  {{lock}} bash cross-test/outbound-deadline/run.sh

# Fault-injection coverage of the generated unary client retry path (issue #57):
# retries are jittered, capped by a retry budget, and never start past the
# caller's deadline.
unary-retry: unary-retry-go unary-retry-java unary-retry-rust

unary-retry-go:
  {{lock}} bash cross-test/unary-retry/run.sh --language go

unary-retry-java:
  {{lock}} bash cross-test/unary-retry/run.sh --language java

unary-retry-rust:
  {{lock}} bash cross-test/unary-retry/run.sh --language rust

# Behavioral coverage of the generated external-audience token accessor
# (token_for_external): a fresh token minted per call, never cached.
external-token: external-token-go external-token-java external-token-rust

external-token-go:
  {{lock}} bash cross-test/external-token/run.sh --language go

external-token-java:
  {{lock}} bash cross-test/external-token/run.sh --language java

external-token-rust:
  {{lock}} bash cross-test/external-token/run.sh --language rust

# The uni-config (issue #262): the generated chassis reads the bootstrap config
# from the fixed BOOTSTRAP_CONFIG_PATH, the projected token file from the
# config's k8s_token_file, and a service's Secrets with the generated file
# reader; no environment variable the config types don't declare moves them.
uni-config: uni-config-go uni-config-java uni-config-rust

uni-config-go:
  {{lock}} bash cross-test/uni-config/run.sh --language go

uni-config-java:
  {{lock}} bash cross-test/uni-config/run.sh --language java

uni-config-rust:
  {{lock}} bash cross-test/uni-config/run.sh --language rust

# JWK alg selection (issue #179): every generated language verifies the one
# shared fixture of pre-signed tokens (cross-test/fixtures/jwk_alg_vectors.json)
# with its generated jwk and token chassis. The accepted algs come from the
# key; none, HMAC, PS* and other families are refused.
jwk-alg: jwk-alg-go jwk-alg-java jwk-alg-python jwk-alg-rust jwk-alg-typescript

jwk-alg-go:
  {{lock}} bash cross-test/jwk-alg/run.sh --language go

jwk-alg-java:
  {{lock}} bash cross-test/jwk-alg/run.sh --language java

jwk-alg-python:
  {{lock}} bash cross-test/jwk-alg/run.sh --language python

jwk-alg-rust:
  {{lock}} bash cross-test/jwk-alg/run.sh --language rust

jwk-alg-typescript:
  {{lock}} bash cross-test/jwk-alg/run.sh --language typescript

# Redact for any type (issue #274): go, java and rust each feed the one shared
# fixture (cross-test/fixtures/redact_vectors.json) through their generated
# Redact<T> and sensitive-field validators: byte-identical redacted output (a
# uni-config with planted secrets) and identical verdicts (required,
# placeholders, entropy floor), against hand-built expected bytes.
redact: redact-go redact-java redact-rust

redact-go:
  {{lock}} bash cross-test/redact/run.sh --language go

redact-java:
  {{lock}} bash cross-test/redact/run.sh --language java

redact-rust:
  {{lock}} bash cross-test/redact/run.sh --language rust

# trace_id across projections and stores (#313): a projection carries its
# source's trace_id; the record dispatch and the service_store disk helpers
# persist with field 200 empty, read back raw. And (#327) each generated helper
# that builds its own request has a traced form that puts the trace on every
# request it sends, and every generated sys message has field 200.
trace-carry: trace-carry-go trace-carry-java trace-carry-rust

trace-carry-go:
  {{lock}} bash cross-test/trace-carry/run.sh --language go

trace-carry-java:
  {{lock}} bash cross-test/trace-carry/run.sh --language java

trace-carry-rust:
  {{lock}} bash cross-test/trace-carry/run.sh --language rust

# The trace id's format (#265): go, java, python, rust and typescript each run
# their generated validation over cross-test/fixtures/trace_id_vectors.json; a
# non-empty trace_id is 22 base64url characters of enough entropy, and a
# refusal names the field and the reason, never the value.
trace-id: trace-id-go trace-id-java trace-id-python trace-id-rust trace-id-typescript

trace-id-go:
  {{lock}} bash cross-test/trace-id/run.sh --language go

trace-id-java:
  {{lock}} bash cross-test/trace-id/run.sh --language java

trace-id-python:
  {{lock}} bash cross-test/trace-id/run.sh --language python

trace-id-rust:
  {{lock}} bash cross-test/trace-id/run.sh --language rust

trace-id-typescript:
  {{lock}} bash cross-test/trace-id/run.sh --language typescript

# The trace token (#265): go, java and rust each verify the pre-signed tokens
# of cross-test/fixtures/trace_token_vectors.json with their generated
# VerifyTraceToken (chassis token) and reach each case's expect. Regenerate
# the fixture with `go run ./cross-test/trace-token/genvectors`.
trace-token: trace-token-go trace-token-java trace-token-rust

trace-token-go:
  {{lock}} bash cross-test/trace-token/run.sh --language go

trace-token-java:
  {{lock}} bash cross-test/trace-token/run.sh --language java

trace-token-rust:
  {{lock}} bash cross-test/trace-token/run.sh --language rust

# Flock state (tacplus#206): go, java and rust each generate the people table
# of cross-test/flock/proto and run, against their generated merge, the
# per-schema property tests (commutative, associative, idempotent over whole
# entries plus marks), the multi-copy simulation (convergence, no resurrection,
# no redirect cycles) and the cross-language vector
# (cross-test/fixtures/flock_vectors.txt, byte for byte).
flock: flock-go flock-java flock-rust

flock-go:
  {{lock}} bash cross-test/flock/run.sh --language go

flock-java:
  {{lock}} bash cross-test/flock/run.sh --language java

flock-rust:
  {{lock}} bash cross-test/flock/run.sh --language rust

# Generation gate against the REAL platform + app proto repos (not the
# cross-test/proto fixtures every other gate uses). This is the check that
# would have caught A2 (2026-08-22): all other gates build tacplus's own
# fixtures and stayed green while A2 broke generation for every real
# consumer. Requires ../platform and ../testapp checked out as siblings of
# this repo (override with PLATFORM_PROTO / APP_PROTO env vars).
# NOT YET in the mandatory set — proposed, cost not yet approved (~3min
# wall-clock as of 2026-08-22).
platform-generation:
  {{lock}} bash cross-test/platform-generation/run.sh

# Wire-level gate: accounting records carry the identity the Authorizer
# VERIFIED, and carry none at all when nothing verified one. Guards F10 — the
# generated Java wrapper used to emit every record with an empty identity map,
# leaving the caller-written x-request-id as the only correlation key.
# Needs the go and java (maven) toolchains. Not part of `just test`.
accounting-identity:
  {{lock}} bash cross-test/accounting-identity/run.sh

# Wire-level gate for claims provenance in the generated Java chassis (F11):
# identity claims must come from a VERIFIED token, never from a base64 decode of
# the bearer header. Part of `gates` (needs the go and java toolchains).
claims-provenance:
  {{lock}} bash cross-test/claims-provenance/run.sh

# Behavioral coverage of W2S request (ingress) validation in the generated
# Rust REST dispatch module.
# The image set (docs/VERSIONING.md, Images), built natively for this
# machine's architecture and tagged tacplus-local/*: base (every SDK) and
# build (base + every tool and verifier; what builds and the gates run in; its
# tacplus is images/tacplus.sh). TACPLUS_LINE=X.Y builds it as that line's
# image. CI builds and pushes the multi-arch set to ghcr.io
# (.github/workflows/images.yml), and runs images/smoke-pipeline.sh in it.
# images/cache-determinism.sh then builds compilers and an image (rootless
# BuildKit, which needs a user namespace: the two --security-opt) cold and
# warm in the new image, and requires one verdict and one set of digests.
images:
  docker build -f images/base.Dockerfile -t tacplus-local/base:latest .
  docker build -f images/build.Dockerfile --build-arg BASE_IMAGE=tacplus-local/base:latest --build-arg TACPLUS_LINE="${TACPLUS_LINE:-}" -t tacplus-local/build:latest .
  docker run --rm tacplus-local/build:latest tacplus-smoke
  docker run --rm -v "$PWD:/src:ro" tacplus-local/build:latest bash /src/images/smoke-pipeline.sh
  docker run --rm --security-opt seccomp=unconfined --security-opt apparmor=unconfined -v "$PWD:/src:ro" tacplus-local/build:latest bash /src/images/cache-determinism.sh

# The local fix looper (see CONTRIBUTING.md, Requesting a fix).
fix-looper *ARGS:
  bash scripts/fix-looper/run.sh {{ARGS}}

w2s-validate: w2s-validate-rust w2s-validate-go w2s-validate-java

w2s-validate-go:
  {{lock}} bash cross-test/w2s-validate/run.sh --language go

w2s-validate-rust:
  {{lock}} bash cross-test/w2s-validate/run.sh --language rust

w2s-validate-java:
  {{lock}} bash cross-test/w2s-validate/run.sh --language java

# Behavioral coverage of the generated Go, Java and Rust C2D server: starts a
# cluster-less daemon through the generated standalone host entry on its
# declared unix socket and calls it through the generated c2dm client, and
# through the generated Swift C2DClient's default socket. Its legs run as
# jobs of their own under `just gates` (scripts/gates.sh).
c2d-server: c2d-server-go c2d-server-java c2d-server-rust c2d-server-swift

# Behavioral coverage of a zero-rpc Rust host (#94): the generated ServiceManager
# of cross-test/proto-zerorpc runs new() + run() against a fake kernel and a fake
# llmproxy peer, makes one s2s call, and must not act as an instance of its
# parent service (no instance health, no serving cert, no listener).
zero-rpc-s2s:
  {{lock}} bash cross-test/zero-rpc-s2s/run.sh

# The config push over the wire (#927): a tenant's record store (stratum, a
# config_push store) and the owner of a pushed slice (tenancy), generated
# apart from one fleet, push and receive the slice over TCP: the snapshot, each
# version, a delete, the owner's restart and the receiver's refusals.
config-push: config-push-go

config-push-go:
  {{lock}} bash cross-test/config-push/run.sh --language go

# The LLM rule as a generated build gate (#909): an advisor whose manifest
# depends only on the generated model port builds; one that reaches a state
# client, an S2S client, a token, the core or any other crate of the service
# fails the build (Rust) or the generated gate test (Go, Java) with the gate's
# message.
llm-rule:
  {{lock}} bash cross-test/llm-rule/run.sh

c2d-server-go:
  {{lock}} bash cross-test/c2d-server/run.sh --language go

c2d-server-java:
  {{lock}} bash cross-test/c2d-server/run.sh --language java

c2d-server-rust:
  {{lock}} bash cross-test/c2d-server/run.sh --language rust

c2d-server-swift:
  {{lock}} bash cross-test/c2d-server/run.sh --language swift

# Compiles the generated Rust MCP dispatch against the EXACT rmcp version
# tacplus declares (rmcpCrateVersion), so a floor lower than the emitted code
# needs fails here instead of in a consumer.
mcp-floor-version:
  {{lock}} bash cross-test/mcp-floor-version/run.sh

# Cross-language serialization-equivalence corpus: one message, encoded once by
# go into checked-in golden bytes, decoded and value-asserted by all five
# generated languages. Local/manual — not part of `test`.
wire-corpus:
  {{lock}} bash cross-test/wire-corpus/run.sh

wire-corpus-go:
  {{lock}} bash cross-test/wire-corpus/run.sh --language go

wire-corpus-java:
  {{lock}} bash cross-test/wire-corpus/run.sh --language java

wire-corpus-python:
  {{lock}} bash cross-test/wire-corpus/run.sh --language python

wire-corpus-rust:
  {{lock}} bash cross-test/wire-corpus/run.sh --language rust

wire-corpus-typescript:
  {{lock}} bash cross-test/wire-corpus/run.sh --language typescript

# Re-encode the golden bytes from the fixture's own expect blocks. Manual only.
wire-corpus-emit:
  {{lock}} bash cross-test/wire-corpus/run.sh --emit

# PC-L-9 chaos soak: generates+builds a driver binary per run, too slow for
# `just test`. Excluded from `go test ./...` via the `soak` build tag.
leak-soak:
  {{lock}} go test -tags soak ./cross-test/chaos/leaksoak/...

consumer-build:
  {{lock}} bash cross-test/consumer-contract/run.sh

consumer-build-go:
  {{lock}} bash cross-test/consumer-contract/run.sh --language go

consumer-build-java:
  {{lock}} bash cross-test/consumer-contract/run.sh --language java

consumer-build-python:
  {{lock}} bash cross-test/consumer-contract/run.sh --language python

consumer-build-typescript:
  {{lock}} bash cross-test/consumer-contract/run.sh --language typescript

consumer-build-rust:
  {{lock}} bash cross-test/consumer-contract/run.sh --language rust

consumer-build-swift:
  {{lock}} bash cross-test/consumer-contract/run.sh --language swift

consumer-smoke:
  {{lock}} bash cross-test/consumer-smoke/run.sh

consumer-smoke-go:
  {{lock}} bash cross-test/consumer-smoke/run.sh --language go

consumer-smoke-java:
  {{lock}} bash cross-test/consumer-smoke/run.sh --language java

consumer-smoke-python:
  {{lock}} bash cross-test/consumer-smoke/run.sh --language python

consumer-smoke-rust:
  {{lock}} bash cross-test/consumer-smoke/run.sh --language rust

consumer-smoke-typescript:
  {{lock}} bash cross-test/consumer-smoke/run.sh --language typescript

clean:
  {{lock}} rm -rf bin target

# Scratch dirs are left behind only when a run is SIGKILLed before its cleanup
# can run. Never wired into `test` or any gate. Only touches top-level
# `tacplus-*` entries older than a day, so it can't race a running job.
# Manual housekeeping: remove leaked tacplus-* scratch dirs under ${TMPDIR}.
clean-scratch:
  #!/usr/bin/env bash
  set -euo pipefail
  dir="${TMPDIR:-/tmp}"
  # Strip trailing slashes; "/" collapses to "" and is rejected below.
  while [[ "$dir" == */ ]]; do dir="${dir%/}"; done
  if [[ -z "$dir" ]]; then
    echo "clean-scratch: refusing to run: TMPDIR resolves to '/' or is empty" >&2
    exit 1
  fi
  if [[ ! -d "$dir" ]]; then
    echo "clean-scratch: refusing to run: '$dir' is not a directory" >&2
    exit 1
  fi
  echo "clean-scratch: sweeping ${dir}/tacplus-* older than 1 day"
  find "$dir" -maxdepth 1 -name 'tacplus-*' -mtime +1 -print -exec rm -rf {} +
