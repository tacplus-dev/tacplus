# Cross-Test Gates

The active cross-test gates generate current tacplus output into ignored
`target/` directories. Generated language output is not committed here.

## Shared Rust target directory

Every leg that builds generated Rust compiles the same dependencies (tonic,
prost, tokio, rustls, ...). Legs therefore share one Cargo target directory,
`target/cross-test/cargo` under the repository root, so each dependency
compiles once per gate run instead of once per leg. A leg sources
`cross-test/lib/cargo-target.sh`, which exports `CARGO_TARGET_DIR` and sets
`CROSS_TEST_CARGO_TARGET`; binaries are found under
`$CROSS_TEST_CARGO_TARGET/debug/`, so a crate that a leg runs must have a
name no other leg builds. Set `TACPLUS_CROSS_TEST_CARGO_TARGET` to move it.

A leg that must not share (a deliberate clean-build test, or a feature set
that would thrash the shared cache) keeps its own directory and says why with
a `separate-cargo-target:` comment on the line that sets it; no leg does
today. `scripts/cross_test_cargo_target_test.go` (run by `just test`) fails if
a leg sets its own directory without that comment or runs cargo without
sourcing the helper. The shared directory is build output under `target/`.

Nothing removes it between gates, so each leg bounds it: once a leg passes,
it calls `prune_cargo_workspace` (from the same helper) on the workspaces it
built. That removes their own crates and keeps the shared dependencies for
the next leg. `current-generation` also deletes each fixture's directory (its
Go module and Maven tree) once that fixture passes. A failing leg keeps
everything for diagnosis, and so does `--keep`. Without this, one gate run
grew `target/cross-test` past 100G and filled the runner's disk (#282). The
same test fails if a leg runs cargo and never prunes.

## Concurrent gates and legs

`just gates` (`scripts/gates.sh`) runs its gates concurrently, and runs the
language legs of a gate that only names its legs (`cert-stream:
cert-stream-go cert-stream-java cert-stream-rust`) as jobs of their own:
`GATES_JOBS` at once, the CPUs by default (#300, #977), with the bounded
scheduler in `cross-test/lib/jobs.sh`. It prints each job's output whole, in
the order the jobs were added, so the log and the verdict are the same
whatever the cap; `scripts/gates_test.go` runs the gates with two caps and
compares. `current-generation` run by itself runs its fixtures, one job per
fixture and language, on its own worker pool
(`cross-test/lib/parallel-jobs.sh`, #812). Under `just gates` its shards are
jobs of the gates' pool instead (#977): `just current-generation-shards`
lists them (`run.sh --list-shards`, `SHARD [DEP...]`: every
`LANGUAGE/FIXTURE`, each build of a fixture of two as
`LANGUAGE/FIXTURE/SIDE`, every Rust shard after `rust/base`, whose
dependencies it starts from, and `checks`, the checks across the languages'
main fixtures, after every other), and `just current-generation-shard SHARD`
runs one, so they fill every slot the other gates leave and the gate takes
as long as its slowest chain of shards. The wall-time table gives each
shard's time under its gate, and its last line the pool's use of the
machine: how busy its slots were, and the CPU time its processes used
against the CPUs'. Each job builds with the share of the CPUs a job of a
pool half as wide would get (`jobs_share`, through `CARGO_BUILD_JOBS` and
`GOFLAGS -p`), since left to their defaults cargo and the go tool use every
CPU in every job and the heavy `go test` packages ran past their deadline;
`just gates` also gives `go test` a 40-minute deadline
(`GATES_GO_TEST_TIMEOUT`) for a package that runs beside the other gates.

A gate's output waits for every gate named before it, so `scripts/gates.sh`
also prints one line as each gate ends, in the order they end: `gates: GATE
rc=N pass|FAIL in Ss, D of T done; running: LEG...` (#893). It stops a leg
that runs past `GATES_TIMEOUT` seconds (default 5400; 0 for none) with
every process it started, through timeout(1), and fails it with rc=124 and a
line naming it: a hung gate held a build slot for hours, the trace silent on
which.

Every JVM a script starts names a logback configuration
(`-Dlogback.configurationFile`), `cross-test/lib/logback-test.xml` unless
the fixture has its own, and every surefire run gets that file as its
`src/test/resources/logback-test.xml`: unconfigured, logback logs grpc-java's
Netty lines at DEBUG, some 10,500 a run, and cut the gates job's trace at
GitLab's 4 MiB (#877, #893). `scripts/java_test_logging_test.go` holds every
script and configuration to it.

Cargo locks a target directory for a whole build, so two jobs running at once
never share one: each job slot of `just gates` gets its own directory under
`target/gates/cargo-slotN` (through `TACPLUS_CROSS_TEST_CARGO_TARGET`), and
each `current-generation` worker one beside its slot's. The jobs that run one after another in a slot share its directory,
so its dependency builds, as before; a run that passes removes the slot
directories. The dependencies are shared across the slots through sccache
(#979), when it is on PATH (the build image carries it): every leg's rustc
goes through `cross-test/lib/sccache-rustc.sh`, which drops the slot's
`CARGO_TARGET_DIR` (sccache keys a compile on the `CARGO_` variables), into
one cache, the build's own (`tacplus-cache env`) or `target/cross-test/sccache`.
`scripts/gates.sh` starts its server before the legs and the wall-time table
gives its hits; `TACPLUS_CROSS_TEST_SCCACHE=0` turns it off. Before the gates, `scripts/gates.sh` generates once and builds
one tacplus binary for every gate (`TACPLUS_BIN`, `TACPLUS_BIN_PREBUILT`),
and runs each leg with `just --no-deps`, so no two gates regenerate into the
same paths at once. A new gate must not write a path another gate writes.

## Commands

```bash
just -f cross-test/justfile
just -f cross-test/justfile current-generation
just consumer-build
just -f cross-test/justfile runtime-smoke
just -f cross-test/justfile server-runtime
just -f cross-test/justfile server-runtime-clients
just -f cross-test/justfile wire-corpus
just consumer-smoke
just consumer-smoke-go
just consumer-smoke-java
just consumer-smoke-python
just consumer-smoke-rust
just consumer-smoke-typescript
```

`current-generation` runs `cross-test/proto` through Go, Java, and Rust
generation, asserts that the output uses the current `sys/spec.proto` model
rather than the old committed `special` fixture layout, and compiles each
generated output with that language's normal local tooling. It also generates
the TypeScript model of `cross-test/proto` and compiles it with `tsc` (#464).

`consumer-build` is the stronger public API gate for public surface shape. It
generates a focused consumer-contract fixture into a temporary work directory,
validates client surface selection, compiles generated outputs where supported,
and compiles handwritten downstream consumers.

`runtime-smoke` is the cross-language runtime gate: a go fixture server built
from the generated go servers (canonical consumer-contract fixture) hosts C2S
gRPC and hand-written W2S HTTP/SSE/WebSocket endpoints on localhost, and the
python/typescript generated CLIENTS exercise them over the wire — auth gating,
validation codes, watch/list streams, the PAGE auto-pager, W2S upload/chat
WebSocket framing, the fail-closed unwired-auth wrapper, and the audit
accounting/trace seams (observed via the fixture's `/fixture/stats` endpoint).
It runs in the `runtime-smoke-mr` CI job and the nightly matrix; it lives
outside `consumer-contract` because it needs go build + python + node
runtimes concurrently.

`server-runtime` is the cross-language runtime gate for java and rust, in both
directions. Real generated JAVA and RUST `ContractApi` servers are each hosted
on a TCP port and driven by the generated GO C2S client; the generated JAVA C2S
client then drives the RUST-hosted server and the generated RUST C2S client
drives the JAVA-hosted server. Every leg asserts the same four things (unary
`auth_disabled`, `auth_any_user` SNAPSHOT stream, `auth_any_user` PAGE with
keyset continuation, and the fail-closed rejection of an `auth_entitled_users`
method before the handler). It is the only in-repo evidence that java and rust
generated code interoperates with another language's generated code over the
wire. It is one cross-language pairing per driving client, not the full N x N
matrix: python/typescript/swift/csharp against java/rust hosts, java/rust
against a go host, and W2S against java/rust hosts remain uncovered.
It needs go + maven + cargo concurrently, so it is not in `just test`; it runs in
`just gates` (and so in the nightly gates) since #455. See
`cross-test/server-runtime/README.md`.

`wire-corpus` is the serialization-equivalence gate: one `CorpusRecord`
message is encoded ONCE by go into checked-in golden bytes
(`cross-test/fixtures/wire_corpus.json`), and all five generated languages
decode that same blob and assert every decoded field value against the expected
constants in that fixture. It is the only in-repo evidence of cross-language
wire-VALUE equivalence — every other gate here is source parity, compile, or RPC
behavior. It covers only the shapes this repo actually uses and that actually
differ between runtimes (int64 at the boundary, uint64 above 2^53,
`map<string,string>`, proto3 `optional` present-with-zero vs absent, and
non-UTF-8 bytes); constraint-class enforcement and the encode direction remain
uncovered. Local/manual — it needs go + maven + cargo + python + node
concurrently, so it is not in CI, not in the nightly matrix, and not in
`just test`. See `cross-test/wire-corpus/README.md`.

`consumer-smoke` runs the focused runtime consumer smokes. Go currently covers:
the generated C2S client calling `PublicRead` through a `bufconn` gRPC server
and generated server wrapper; the generated W2S client calling the same method
through local HTTP/JSON; one W2S `Watch` SSE event; W2S `Upload` WebSocket
`start`/`message`/`complete` frames; one bidirectional `Chat` WebSocket message
in each direction; and generated C2D `LocalRead`/`LocalWatch` clients against
a local Unix-socket daemon. Python and TypeScript are client-only targets, so
their smoke coverage should stay limited to supported client surfaces and
service-side rejection behavior.
Java currently runs the generated `both` consumer main after `javac`, proving
runtime classpath compatibility and exercising a local W2S bidirectional
WebSocket smoke with `start`/`message`/`complete` frames, bearer auth, wrapped
message decoding, and auth-required fail-closed behavior.
Rust currently runs the generated `both` consumer binary after `cargo check`,
including a local W2S bidirectional WebSocket smoke that sends from
`on_connect`, verifies bearer auth on outbound frames, decodes a wrapped
message response, sends `complete` with `finish()`, and verifies auth-required
W2S calls fail without a token provider.

The old broad runtime matrix was removed because it depended on committed
generated outputs from a pre-parity layout. Rebuilding wire-level runtime tests
should start from generated scratch output, not checked-in generated trees.
