# Proposals: tacplus

Written by loopers. Each proposal: what, why, links. Jody promotes accepted ones into ROADMAP.md (via an agent);
the looper then marks it `promoted` or `declined` here with the date.

## Open
- **Java's and Rust's dynamic pools stop routing to an UNHEALTHY last endpoint, as Go's does** (2026-12-08, from
  #1246): #1246 fixed Go only. Java's `ServiceConnection.selectActive` keeps `active` when no endpoint is routable and
  `conn()` returns it, else any connected channel, whatever its status; Rust's `do_select_active` keeps `active_idx` and
  `conn()` returns its channel, else the first connected one. Both mean a call still goes to an instance health says is
  UNHEALTHY. The Go fix and its test (`chassis/serviceconnection/serviceconnection_test.go`) are the model; the static
  pools (pinged, not health-fed, and the bootstrap's "hand back the reconnecting channel" in Java) need their own look.
- **The CI build images run as a non-root user by default** (2026-12-07, from #1240): images/base.Dockerfile and
  images/build.Dockerfile end as root (trivy DS-0002, HIGH; the main release's security job fails on it). The build image
  already creates `build` (uid 1000) for Rootless BuildKit; fleet-seatrials' build image (its #56) ends with `USER build`,
  root only installing, and its CI and lands run so. The same here needs the `images` gate set (the image built, the gates
  run in it as uid 1000) and a look at what GitLab's jobs and looper-vm's lands write under $HOME and /workspace: the
  hub's GitLab runners already run jobs as uid 1000, looper-vm's lands hand the gates root-owned trees and a root-only
  docker socket (a looper-vm change first), the GitHub workflows' container jobs need `--user root` (#1240, the
  prepared branch and its findings). The release does not wait for it: the hub classed a CI image's Dockerfile
  findings as CI tooling under the ship-only policy (#1238), so security-tooling.yaml names images/*.Dockerfile and
  the scan reports DS-0002 there without failing. Jody's decision, after the first release.
- **assert_email: one language in all five** (2026-12-07, from #1238): Go's per-field validator calls
  `utils.ValidateAssertEmail` (RFC-style labels: accepts `a@localhost`, `a@b.c`, `u@123.45`, refuses `a@-b.com`);
  Rust, Python, Java and (since #1238) TypeScript check `^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$`, the
  reverse on each of those. Pick the contract (Jody), make every emitter check it, and extend
  `pkg/internal/common/assert_email_pattern_parity_test.go` to Go; a verdict change for one side, with a release note.
- **Python's validators accept a trailing newline** (2026-12-07, from #1238): `_validate_email` and the other
  `$`-anchored checks use `re.match`, whose `$` also matches before a final `\n`: `"user@example.com\n"` passes in
  Python and fails in Rust, Java, TypeScript and Go. `fullmatch` makes the verdicts equal.
- **The environment reads left in generated code after the uni-config** (2026-11-08, #262): #262 moved the bootstrap
  config path, the projected token file and the Secrets reader to config, and
  `pkg/internal/common/uni_config_env_test.go` now lists every other environment read with its reason. Of those, these
  are configuration the uni-config does not yet show (the addendum of
  `tacplus-dev/roadmap:decisions/deterministic-deployments-2026-11-02.md` forbids downward-API env): the logger's level and
  format overrides (`LogLevelEnvVar`/`LogFormatEnvVar`; `grpcconfig.logger` already carries both). They need a
  derivation from config, and its test. The pod-identity reads (`SERVICE_ADVERTISE_HOST`, `POD_NAME`, `HOSTNAME`) are
  config since #1061 (`advertise_host`, `instance_id`). The cloud identity
  variables (`AWS_*`, set by the provider's identity webhook) and `KERNEL_BOOTSTRAP_TOKEN_FILE` (a parent workload's
  handoff to its child) are not deployment config.
- **The kernel reads its projected-token audience from its config** (2026-11-08, #262): `KERNEL_K8S_TOKEN_AUDIENCE` is read
  by the kernel's own code (`ClusterServer.kubernetesTokenAudience`), not by any generated chassis, so #262 had nothing
  to change for it here; the kernel moves it to `Kernel.Config` (tacplus-dev/kernel), as its own decision record of
  2026-09-21 already proposes, and the operator renders it from the uni-config. The kernel's hand-written
  `Bootstrap.resolveConfig` also still reads `BOOTSTRAP_CONFIG`; it moves to `BOOTSTRAP_CONFIG_PATH` with it.
- **The operator delivers the two files at the fixed paths** (2026-11-08, #262, tacplus-dev/operator#17): a service built on
  tacplus 2.8 reads `/etc/tacplus/bootstrap.yaml` (it ignores `BOOTSTRAP_CONFIG`, which the operator points at
  `/data/bootstrap.yaml` or `/bootstrap/bootstrap.yaml` today), takes the projected token from
  `k8s_token_file` in that file (not `KERNEL_K8S_TOKEN_FILE`), and reads its `Secrets` from
  `/etc/tacplus/secrets.yaml`, one serialized message (not `PROTO_SERVICES_*_SECRETS_*` env vars). Each service
  replaces its `SecretsFromEnvVar` call with `SecretsFromFile(SecretsPath)` when it moves to 2.8, in step with the
  operator.
- **A malformed present field fails `FromJson`** (2026-12-01, from #1060): Java's generated `FromJson` swallows a
  field's parse error (`catch (Exception e) {}`) for every field kind (well-known types, nested messages, enums,
  repeated scalars, map values), and Go's oneof well-known-type branch keeps a value only `if err == nil`: a present but
  malformed value vanishes instead of failing the read. #1060 fixed the well-known types' object-only guard (they were
  dropped even when well-formed) and kept that behaviour; making a malformed value fail is a contract change, for every
  field kind in Java, Go and Rust at once, with a release note: a service whose config or snapshot carries such a
  value today would then refuse it at startup (kernel's `IdentitySnapshot`: an outage where today it loses a field).
- **A fleet builds only the services whose generation reads the fleet** (2026-11-29, #1038; Jody approved the
  declared `fleet-built`, 2026-12-03). Done (2026-12-10): the `tacplus.yaml` key, `fleet.lock`'s `image_from` /
  `fleet_built_by` / `fleet_built`, the `--check` column, the USER.md rule. (1) Done on 2026-12-10. Under
  `images: release` the fleet locks a declared service by commit. `tacplus fleet images` builds it from the lock
  and the box packages it by its built digest. (3) is done. The USER.md table is generated from the global
  registry's public service entries and their `fleet_built` reasons. The field, `register --fleet-built` and
  the build's declaration/registry agreement check landed on 2026-12-11. The build also refuses a release
  image for an undeclared service with whole-fleet scope or `auth_services_from_fleet`.
  For (2), `tacplus build --generation-inputs` writes optional release fingerprints. A pinned main
  release with `generation_inputs` in `releases.yaml` is checked against its merged scope, naming
  the differing contract. Optional `tagged_releases` records undergo the same comparison after normal
  tag selection and a match on commit and image digest. The publisher still needs to carry this
  metadata with the image. Older records remain accepted. Also left in (4) are images on
  registries other than ghcr.io (SeaBeam's Artifact Registry, Jody 2026-11-30). The hub's `hub/wip-tacplus-1038`
  (bf4632a6) holds a draft of (1) to (3) with the review faults listed on #1038 (2026-12-08).
  Under `images: release`, a pinned `releases.yaml` record can omit the image for the gateway or
  a declared fleet-built service. OPA's `FROM ${BASE_IMAGE}` is supported with its digest-pinned
  global default. Java JAR reproducibility depends on the project's reproducible-build settings.
  `tacplus fleet images` builds one platform per run.
- **images.yml's line rebuild takes its lines from scripts/release-lines.sh** (2026-12-01, #1151): the `lines` job
  still keeps its own twelve-month cutoff, so it rebuilds the retired `release/2.0` to `2.5` images weekly. The change:
  in its "Dispatch a line rebuild per supported line" step, replace the `cutoff=` line, the `for-each-ref` loop head,
  the `[[ "$line" =~ ... ]]` filter and the `first=` cutoff block with `for ref in $(scripts/release-lines.sh); do`
  (keeping `line="${ref#release/}"`), and point the job's comment at it; then extend `TestSupportedLinesReadReleaseLines`
  to require `scripts/release-lines.sh` in that step and no `365`. The looper's token cannot push a change under
  `.github/workflows/`: it needs `looper:workflows` on #1151 (a member's label) or a person.
- **images.yml drops the run start images-check-index.sh no longer reads** (2026-12-01, #830): the check now asks
  which run built each image by its `dev.tacplus.apt-refresh` label (`$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT`), as a
  reproducible image's `created` is its commit's time. The plan job's `started` output, the second argument both
  calls pass, and the header comment ("both created during the run") are left in `.github/workflows/images.yml`:
  the looper's token cannot push a change there (no workflows permission). A person with it removes them and the
  script's optional argument.
- **A roll that fails after its redirect leaves appends on the temp log** (2026-11-29, #145): a roll moves appends
  to `<log>.temp` before it takes its snapshot. #145 undoes that when the snapshot fails (Java, Go, Rust), but a
  roll that fails later (writing or promoting the baseline, shipping its segment) still leaves the writer on the
  temp log in Java and Go. A rotation after it then puts newer writes in the active log, and restore folds the temp
  log after the active one, so an older write replays over a newer one (`DiskStoreTest`'s and `wiring_test.go`'s
  failed-snapshot legs show it). Rust holds off rotation (`rolling`) until the next good roll instead. Undoing the
  redirect on every failure path before the commit point, as for a failed snapshot, would close it in all three.
- **Go and Rust ServiceManagers read `archive`** (2026-11-29, #145): their `openDiskStoreLogs` /
  `open_disk_store_logs` ignore `grpcconfig.disk_persistence.archive` (`roadmap/LANGUAGE_PARITY.md`); the wiring is
  now the public `AttachArchive` / `RunSchedules` (`attach_archive` / `run_schedules`) and `ArchiveMember`
  (`archive_member`) their ServiceManagers already roll through, so what is left is a GCS sink and the config read,
  as Java's `openDiskStoreLogs`. It needs the GCS client pinned in each language and its own issue.
- **Release v2.8.0, for the generated tenant-to-owner config push** (2026-11-28, #1019): cut v2.8.0 from main, as
  #954 cut 2.7.0. The steps: VERSIONING/CONTRIBUTING/README name 2.8, then the tag, `release/2.8`, the binaries,
  `build:2.8.0` / `build:2.8`, and the digest in STATE.md. No deploy. #927 closed on 2026-11-28 and no release
  carries it, and a feature ships only in a minor. kernel#70 (a pushed `KernelTenantSettings`, the generated receiver)
  and Stratum's publisher need a 2.8 pin. kernel#70's approval does not cover the standing cost of a new supported
  line: `images.yml` rebuilding `base:2.8` / `build:2.8` weekly and nightly when stale, and a backport PR per fix,
  for twelve months. 2.8.0 also freezes #475's product-layer steps built so far, while #475 is still open. Asked on
  #1019 (https://github.com/tacplus-dev/tacplus/issues/1019#issuecomment-7239696788).
- **A dated tag that already exists is never pushed again** (2026-11-27, #1003): docs/VERSIONING.md calls
  `build:<yyyymmdd>-<sha7>` (and `base:`'s) immutable, but only the nightly line rebuild keeps it so
  (`scripts/images-line-stale.sh` skips a line whose tag for today exists). A weekly run, a dispatch or a re-run on
  the same day and commit would move the tag to a new digest; the old one stays (nothing deletes it), untagged.
  `images.yml` could refuse an existing dated tag as it refuses an existing `X.Y.Z`, or give a second build of the
  day its own tag (a run-number suffix), once the consumers that parse the tag (the relock tools) agree on the form.
- **A nightly check that every digest the org pins resolves** (2026-11-27, #1003): on 2026-11-27 a GKE node
  reported `NotFound` for `build@sha256:72fcd044…` while ghcr served it (index, both platforms, every blob; its
  package version never deleted). A scheduled job resolving each `build.lock`, `tacplus.lock` and `pin.yaml` `job:`
  of tacplus-dev, anonymously, would tell a deleted digest from a registry or node fault on the day it happens.
- **The Java LLM-rule gate sees one module** (2026-11-26, #909): `LlmRule` takes the service to be the classes
  compiled beside it (`target/classes`, `target/test-classes`). A service split into Maven modules, with its core in
  another module than the generated tree, would let the advisor reference the core's classes unseen (jdeps reports
  them "not found", as a library's). Every Java service is one module today; a multi-module service would need the
  gate to take the other modules' class directories too (a system property, or the surefire classpath).
- **A gate that runs the generated Rust model tests of the sys protos** (2026-11-26, #830): the generated
  `from_str_invalid` test asserted `"invalid"` is refused, which `sys.RpcOutcome` (RPC_OUTCOME_INVALID) accepts.
  No gate ran it: only images.yml's pipeline smoke (`cargo test -p proto-model-types`, on a build-image rebuild)
  did, after the build image itself was fixed. A gate running `cargo test` on a generated model with the sys protos
  would catch a generated test that fails before a release image needs it.
- **The LLM-rule gate in Java** (2026-11-20, #909): Rust and Go generate the advisor's model port, the core's
  adapter and the gate; Java refuses `advisor:`. The accepted Java gate ("a Maven module with only those
  dependencies") needs the generated Java tree split into Maven modules, which it is not today (one source tree the
  service's pom compiles). Recommended instead, asked on #909
  (https://github.com/tacplus-dev/tacplus/issues/909#issuecomment-7045044397): a generated JUnit test running the
  JDK's `jdeps` (in process, `ToolProvider`) over the advisor package's compiled classes, failing on any reference to
  the generated tree or the service's other packages but the port's, as Go's `go list` check does.
- **The advisor's port re-exports top-level types only** (2026-11-20, #909): `wire::` (Rust) and the Go aliases
  cover the model service's top-level messages, enums, oneof modules and wrappers and enum values. A message declared
  inside a message (its prost module, its Go `Outer_Inner` type) is not reached, since `parser.MessageDescriptor`
  carries no nested declarations. llmproxy's messages are all top-level today; the parser would need the nesting
  for the port to follow one that is not.
- **A runtime test of the advisor adapter's trace** (2026-11-20, #909): the adapters' `trace_id` on the llmproxy
  call is pinned by render tests (`advisor_gen_test.go`, Rust and Go) and compiled by `cross-test/llm-rule`, which
  does not run them against a peer. `cross-test/zero-rpc-s2s` already runs a fake kernel and a fake llmproxy for
  Rust; an adapter call through it, with the peer asserting the trace it received, would make it a runtime proof.
- **The Go advisor templates in the security scan** (2026-11-20, #909): `scripts/generated.sh` generates the zerorpc
  set (Rust) with an advisor, so the Rust port, its build script and the adapter are scanned. Its sets are the
  current-generation fixtures, and none builds an advisor in Go, so the Go port, its gate test and the adapter are
  not scanned. If current-generation built `cross-test/proto-advisor` in Go, both lists could take it.
- **The advisor gate and third-party network libraries** (2026-11-20, #909): the gate refuses every part of the
  service but the port; it does not refuse a crates.io crate or Go module that opens a network connection (a
  tokenless connection, which a tacplus service refuses). If the platform wants the advisor to have no network
  path at all, the gate could refuse a named set of network crates and modules too; that is a policy choice.
- **Chassis crates' license is tacplus's, not the consumer's header** (2026-11-08, #368): every generated Rust crate
  now declares the SPDX expression of tacplus.yaml's `header:` as its `license` (none when the header names none),
  as #368 asks. The chassis crates (am, grpcserver, httpclient, ...) are tacplus's own Apache-2.0 source copied into
  the output, and their `.rs` files keep tacplus's `Copyright (c) 2026 Jody Scott` / Apache-2.0 header whatever the
  consumer's header says. A consumer with a proprietary header (or none) gets a chassis crate whose manifest says
  otherwise. Declaring `license = "Apache-2.0"` on the chassis crates always, and the header's license only on the
  `<svc>-model` and `<svc>-model-types` crates, would match the source; it is a choice for Jody.
- **cargo-deny on the generated sample in current-generation** (2026-11-08, #368): nothing in the gates runs
  cargo-deny on the Rust tacplus emits, so #368 (22 unlicensed crates) was found by a service's scan
  (tacplus-dev/mailbox#15). `cargo-deny check licenses sources bans` with looper-scan's default policy needs no
  advisory database and is deterministic; with cargo-deny in the build image it could run after `cargo check` in
  current-generation. The advisories check would then follow #308, #319 and #320 (today's four unmaintained crates).
- **Accounting records name their tenant** (2026-11-08, #273 → tacplus-dev/stratum#24): accounting goes to the tenant's
  own Stratum, but the generated sink leaves `AccountingRecord.namespace` (its `store_namespace`) unset and the
  emitter's identity map carries only `sub`/`aud`/`iss`/`azp`/`act`. Either the sink fills it from the verified
  caller's `namespace` claim in Go, Java and Rust, or the event bus stamps it at publish as it stamps the owner;
  which one is the event bus's and Stratum's contract to settle with stratum#24, so it is not guessed here.
- **Handler metrics on Go stream RPCs** (2026-11-08, #273): Go's `am.SetRecordsReturned`/`AddBytes` reach the record
  of a unary call only; a stream handler takes its context from the stream, and the wrapper does not yet hand it a
  stream whose `Context()` carries the call's `RpcMetrics` (Java's io.grpc.Context and Rust's task-local cover
  streams). The record of a stream is still written, with its outcome and reason.
- **Exempt every accounting-topic RPC by type, not only the publish** (2026-11-08, #273): the broker wrapper drops only
  the accounting topic's publish RPC from its accounting map. A subscribe or watch of the accounting topic (Stratum's
  ingest) is one record per stream, not per record, so it cannot amplify, and S2S RPCs are not accounted at all; if
  either changes, widen the exclusion to every RPC whose request or response carries `AccountingRecord`.
- **Release note for 2.7: the `am` free-text emitters are gone** (2026-11-08, #273): `RpcError`, `TokenRejected`,
  `Diagnostic`, the agent-telemetry events and the `ErrorContext` helpers are removed from `sys/accounting.proto` and
  every language's `am`, as #273 asks; a service that called them directly must move to the typed record. The
  2.7 notes should say so, since docs/VERSIONING.md otherwise keeps a minor additive.
- **Durable accounting spool self-test is timing-bound under load** (2026-11-08, #273):
  `TestDurableSpoolReplaysUnacknowledgedAfterRestart` (cross-test/current-generation/testdata/go) failed once with
  the cursor at 2 of 3 while the whole generated module's tests ran in parallel, and passed five times alone. Its
  one-second bound may be too tight on a loaded runner.
- **The Go, Java and Rust C2S clients rotate as their S2S clients do** (2026-11-22, #323): the generated `c2sm`
  clients of the full-service targets still open the plain method, though the server now serves the sibling for
  C2S services. Their S2S clients' machinery (`rotation.NewConn`, `StreamRotation.channel`, `RotatingChannel`)
  takes a token source; the `c2sm` token provider is one.
  Their W2S clients (`w2sm`) do not rotate either: they would speak the gateway's W2S wire as the TypeScript,
  Python and Swift ones do (2026-12-01, #323; tacplus-dev/gateway#67), `x-tacplus-session` on SSE and
  `rotate`/`rotated` on a WebSocket.
- **A generated W2S client through the real gateway** (2026-12-01, #323): `cross-test/rotation-clients`' W2S legs
  run against a stand-in of the gateway's W2S wire, and the gateway's `e2e_w2s_rotation` (gateway#67) against a
  stand-in backend; nothing runs both generated ends through the gateway's SSE and WebSocket paths, as
  `e2e_rotation_generated` (gateway#68) does for C2S. A W2S leg there (its TypeScript client is already built)
  would pin the wire. Belongs in the gateway repo.
- **Release note: Swift's `W2SClientError` gains `.status(code:message:)`** (2026-12-01, #323): a W2S stream's end
  with the gRPC code the gateway carries (a refused rotation, a leg's end at `exp`) throws it. A caller's exhaustive
  `switch` over the enum needs the case (or a `default`); the release notes should say so.
- **Swift's W2S client over WebSocket** (2026-12-01, #323): its client-streaming and bidi methods are
  compile-time-unavailable stubs, so a Swift caller has no W2S path for them, rotating or not.
- **The Python rotating stream's end must not wait on a full buffer** (2026-11-23, #323): `RotatingStream._finish`
  (`chassis/servicemanager/rotation.py`) ends the caller's iteration with `await self._items.put(_END)` on a
  64-message queue. A caller that stops reading with the buffer full leaves that task waiting for good, and
  `_pump`, which turns a cancelled read into `_finish`, can then hold `asyncio.run`'s shutdown. Putting the end
  without waiting (`put_nowait`, and `__anext__` ending once the queue is empty and the stream finished) closes it.
- **chrono out of the generated Rust graph, the breaking half** (2026-11-18, #855, #862): 2.6.2 drops the unused
  `pbjson-types` and the logger chassis's unused `chrono`. chrono 0.4 (RUSTSEC-2026-0543) still reaches every
  generated Rust service through `prost-wkt-types` (the sys protos' WKT fields) and the `token` chassis's public
  `expires_in() -> Option<chrono::Duration>`. Replacing them changes the generated surface, so it is #862, for the
  next minor or major (its ROADMAP.md line is the hub's).
- **The c2d-server swift leg's socket is one path per machine, not per run** (2026-11-15, #778): the go, java and
  rust self-tests now serve on a socket under a per-run `mktemp -d` (`C2D_SELFTEST_SOCKET`, set by
  `cross-test/c2d-server/run.sh`): `just gates` runs the four legs at once, and on the one declared path
  (`/tmp/tacplus-c2d-server-check/daemon.sock`) a leg's daemon took another's socket, which hung the Java slow-bind
  run on main. The swift leg still serves its Go daemon on the declared path, because it tests the Swift
  `C2DClient()` default dial. Two gate runs in different checkouts on one runner can still collide there:
  `scripts/with-tree-lock.sh` serializes one checkout only. A machine-wide lock around that leg, or a Swift
  default taken from an env override in the test only, would isolate it.
- **Work down the generated tree's security baseline** (2026-11-18, #854): `security-baseline.json` records the
  generated tree's 8827 MEDIUM, LOW and UNKNOWN findings of the 2026-11-18 scan (Jody's decision on #854: baseline
  them, no issue per finding). #854's triage says what to read first, since a few of them may be real defects:
  semgrep `bypass-tls-verification` in the Go `x509.go` and `memberport.go` templates (check them against #359's
  fix), `missing-ssl-minversion` (Go httpclient, x509) and `weak-ssl-context` (Java `ImmutableCertChain`,
  `TypedClient`), spotbugs `REDOS`, `PATH_TRAVERSAL_IN`, `NP_NULL_ON_SOME_PATH_FROM_RETURN_VALUE` and the `AT_*`
  races, `python-logger-credential-disclosure` in the Python `client_im/manager.py`, and RUSTSEC-2026-0543
  (`chrono` unmaintained: a `time` or `jiff` dependency decision, like #308 and #320). Its "accept by design" list
  is the rest: G103 in protoc-gen-go output, `use-snakeyaml-constructor` (SnakeYAML 2.5), G101, G104, G304, B110,
  `DM_DEFAULT_ENCODING`, and the jitter math/rand hits. Each fix lowers its entries' counts: re-record them. The
  baseline keys a finding by file, so one template's finding is an entry per set that renders it (up to 19):
  keying generated findings once per template (looper-scan, the path less its `generated/<set>/`) would shrink
  the file by an order of magnitude and survive a set's rename.
- **stream-expiry Go leg: the short token's 3 s also pay for the first dial** (2026-11-13, #627): the Java leg now
  opens its long-token control stream first and waits for a tick, so the channel's TLS handshake is done before the
  3 s token is minted; a stream the server sees only after its exp is refused at open and its expiry mid-stream is
  never tested. The Go leg (`cross-test/stream-expiry/testdata/stream_expiry_behavior_test.go`) dials lazily
  (`grpc.NewClient`) under `-race`, and its three subtests mint their tokens before that first handshake: on a
  loaded runner they would fail the `earliest` check. `conn.Connect()` and waiting for `Ready` in `startServer` would
  close it. The Rust leg connects before minting.
- **Rust self-tests once per content hash in the other gates that run them** (2026-11-17, #843):
  `current-generation` runs each Rust chassis crate's self-tests once per gate for each source they test
  (`cross-test/lib/rust-selftest-once.sh`). `cross-test/consumer-contract/run.sh` runs some of the same crates'
  tests (`cargo test -p spiffe`, `-p grpcserver`, `-p collection`) per leg; `rust_selftest_reused` and
  `rust_selftest_record` with that gate's own `RUST_SELFTEST_PASSED_DIR` would skip its repeats. Go and Java were
  left as they are because the rule doesn't pay there. A Go fixture's tests take seconds once #841's keepalive test runs in one fixture only, and Go's own test
  cache can't help because the module path differs per fixture. The Java self-tests each run one class's `main`
  after the Maven compile every fixture needs anyway.
- **One dependency resolution for the generated Rust crates in every project** (2026-11-18, #843): a chassis
  self-test is reused only where `cargo tree` resolves the same versions and features, and several fixtures don't
  resolve them the same way. In requires-device the model types crate has `sha2` as a normal dependency, where
  main has it as a dev-dependency (#829's `moveUnusedCrateDependencies` places it by what each project's
  generated code uses). That turns on `memchr`'s `default` feature, so every chassis crate over `regex` or `memchr`
  (key/jwk/token, httpclient, logger, grpcconfig, servicemanager) is a different build there and runs again. If
  the generator pinned the features of such shared dependencies in `[workspace.dependencies]`, every project
  would get one resolution. More fixtures would then reuse their self-tests, and so would a consumer's
  `cargo test` cache. Since #812 runs a fixture's crates in one `cargo test`, features unify over everything it
  selects, the fixture's root package too, so a root package's dependencies can also make a chassis crate's
  build differ. The gate log lists each crate that ran with its hash, so a mismatch can be traced to its cause.
- **The looper's job home is no longer the build image's tool path** (2026-11-29, #1020): the build image keeps
  OpenJML in `/opt/openjml` now, not `/root/.cache/tacplus/tools/openjml`, so tacplus-dev/looper's
  `model_job_private` (repo-looper) and its README need not keep `/root` traversable for it; their comments name
  the old path.
- **ESC: what is left once every validator is framed** (2026-12-07, #1169): every strict validator calling only
  framed code is `assignable \nothing`, over the whole build (another package's validators included), and the
  Validation helpers' JDK calls are five listed assumptions (`javaJdkAssumptions`, in Validation.java's header):
  `scripts/verify.sh java` proves all 778 harnesses of cross-test/proto natively on arm64 (STATE.md). Left:
  `validateRegistrableDomain` is not framed, since it loads the public suffix table on first use, so sys/signin's
  Domain and Tenant validators are not either (they prove their bounds; a loop calling them is `\everything`); a
  table loaded at class initialization would let it be framed. The largest proof left is the field annotations
  of validateProductDepth (67 s of the 300 s solver limit, arm64, under parallel load; amd64 unmeasured): the
  default checks after them already run in parts (`withJmlCheckParts`), the annotations do not, since they
  establish the ensures clauses; splitting them too would need each part's ensures to be its fields' clauses.
  The protobuf-java and JDK stubs remain assumptions: a sixth JDK assumption goes through `javaJdkAssumptions`,
  nowhere else. The check parts (`validate<X>DepthPart<N>`) are public, a partial validator a caller could use
  in place of the whole: package-private would need verify's stubs to read package members (`javap -package`,
  not `-public`), since a part may land in another HelpersPart class than its validator.
- **Java: `assert_ipaddr_type` and `assert_host` resolve names through DNS** (2026-12-07, found under #1169):
  `Validation.validateIPAddress`, `validateCIDR` and `validateHost` call `InetAddress.getByName`, which resolves
  a host name: `localhost` passes `IP_ADDR_TYPE_IP_V4` (checked), and a validator makes a DNS lookup on input
  it was given. Go parses a literal (`net.ParseIP`). A literal-only parse (no resolution) would match Go; it
  changes which values Java accepts, so it wants its own change and cross-test vectors.
- **Java: an unsigned bound's refusal prints the signed value** (2026-12-07, #1169): since a uint32/uint64 bound
  is ordered unsigned, 4294967295 is refused for `assert_le: 65535`, but the message reads `got: -1`
  (`String.format` of the int). `Integer.toUnsignedString` would match Go's text, once ESC has a spec for it.
- **Retire JBMC from the build image** (2026-11-07, #257): `tacplus verify` runs OpenJML ESC for Java, not JBMC;
  `images/build.Dockerfile` still installs JBMC and `images/smoke.sh` still checks it. #196 removes the Java
  generator's JBMC harnesses (`pkg/internal/java/types/proof.go`).
- **JML specs for string byte bounds** (2026-11-07, #257): the Java validator measures a string with
  `getBytes(UTF_8).length`, which allocates, so no pure JML expression states `assert_max_size`/`assert_min_size` on
  a string and `jmlSpecs` writes none: they are fuzzed only. A validator that measures `getXBytes().size()` (the same
  bytes; protobuf-java caches them) would let ESC prove them. The same holds for `assert_float` (`in`/`not_in` still
  stream over a lambda) and the element bounds of repeated fields (checked in a loop ESC needs an invariant for).
- **TypeScript: `required_if_eq` on an enum sibling declared in another file** (2026-11-09, #464): the fix resolves
  the protobuf-es member against the enums of the message's own file, and for an enum declared elsewhere drops the
  `UPPER_SNAKE(EnumName)_` prefix when the value carries it, which is wrong for an enum whose values do not all share
  it. `helpers.ts` also imports only its own file's enums (`getEnumNames(pf.Enums)`), so such a check may not compile
  at all. Not verified: no fixture has the case. When the kitchensink (#196) lands, give it one, compiled with `tsc`.
- **The generated TypeScript model's `npm install` warns** (2026-11-09, #464): npm 11 reports `protobufjs`'s
  postinstall as an install script not yet covered by `allowScripts`, so every consumer's install of a generated
  model prints `npm warn install-scripts`. `current-generation` now holds only the `tsc` build to a clean log. Either
  the generated `package.json` names the script it allows, or the dependency on `protobufjs` goes, if nothing needs it.
- **CI's own jobs read `build.lock` instead of floating `build:latest`** (2026-11-12, #340): the build pipeline
  (tacplus-dev/build) runs this repository's gates in the image `build.lock` pins by digest, but
  `.github/workflows/nightly-gates.yml`, `nightly-security.yml`, `nightly-fixes.yml`, `site.yml` and
  `just gates-container` still run in `build:latest`, which moves on every release and every main push of
  `images/`. Reading the pin instead makes every gate run in the same image, and moving it one reviewed commit;
  the cost is a pin to bump after each release (a pin older than `images/` on main gates against an image that does
  not match the Dockerfile in the tree).
- **The G115 exception of #340 ends with the last of its four issues** (2026-11-15, #340): `security-exceptions.yaml`
  accepts each rule as a whole (the scanner knows no path key), so a rule's entry stays until every finding of
  the rule is fixed, and a new finding of an excepted rule is accepted silently until 2026-12-31. The issue of
  each entry's reason is the list to work down; the scanner growing a path key (tacplus-dev/looper) would let an
  entry shrink as its issues close instead of lapsing at once.
- **Retire the run-shell-injection bridge entry now that #584 has landed** (2026-11-19, #580): its reason names #584
  as the fix, and the 2026-11-19 scan of main reports no `run-shell-injection` finding. #580 retired its own
  `missing-user` entry the same way; this one is #584's to retire.
- **#340's 2026-12-31 also ends #376's G115, G404, G703 and gRPC-plaintext entries** (2026-11-16, #340): one id has
  one entry for both trees the build scans (the scanner takes the first of a repeated id, and fails on any expired
  one), so the rules #376 accepted in the generated code until 2027-02-14 or 2027-05-14 and #340 in the compiler's
  source until 2026-12-31 share #340's earlier date, Jody's. If #359 has not fixed the generated Go by then, renewing
  the generated code's part is a decision of its own; a path or tree key in the scanner would keep the two apart.
- **`prune_cargo_workspace` and its test assume cargo's old `target/debug/deps` layout** (2026-11-16, #340): with
  cargo 1.100 (the looper hosts' toolchain) a build leaves its rlibs under `debug/build/<crate>/<hash>/out/`, so
  `TestPruneCargoWorkspaceKeepsSharedDependencies` fails on the host ("the build left no rlib to prune") on main as
  well; the build image's pinned Rust still uses the old layout. The cross-test's pruning stops pruning, silently,
  the day the image's Rust reaches the new layout: teach `cross-test/lib/cargo-target.sh` both layouts.
- **A red gates run's security job cannot load the Go modules** (2026-11-18, #340): looper-build keeps the gates'
  built files (built/) only when the gates pass, so after a red run (pipeline 3085075375, the #840 flake) the
  security job scans a bare checkout, where the root module lacks the ignored `target/proto/spec/sys` that `just
  generate` writes, and govulncheck fails `loading packages` (a Problem) for it and every module whose `replace`
  points at generated code. It hides the real cause behind a second failure; keeping built/ on a red run too, or
  generating the descriptors in the scan (tacplus-dev/looper), would leave only the gates' failure.
- **Java state client topics: read which RPCs the state service declares** (2026-11-09, #454): the Go state client now
  calls only the topic RPCs `proto.StateTopicRPCSurface` says the state service declares. The Java one
  (`pkg/internal/java/types/statewrapper_gen.go`, the topic case) classifies a topic before its private check and calls
  both `publishTo<F>` and `subscribeTo<F>` unconditionally, so a private topic, or an event-C2S state service (a
  record/event topic with a `c2s` surface, or an exported root) that omits one of them, would not compile. Unverified
  by a build: no fixture declares those shapes. Read the same surface there and add the shape to the
  eventbus-backpressure fixture (or #196's kitchensink).
- **Concurrent legs inside the other cross-test runners** (2026-11-06, #300): `just gates` runs gates and their
  language legs concurrently, and current-generation its fixtures (#812), but the runners that run several fixtures or
  peers one after another inside one leg (memberport, redact, determinism, ...) still do. The gate wall-time table
  `just gates` prints names the longest; that one would move to a worker pool next.
- **One job scheduler for the gates** (2026-11-18, #300): `scripts/gates.sh` runs the gates on
  `cross-test/lib/jobs.sh` (dependencies, output in the order added, per-slot state, wall times), and
  current-generation its fixtures on `cross-test/lib/parallel-jobs.sh` (#812: labelled output in the order finished,
  stop on the first failure, per-worker cargo directories). The two landed side by side; one library would do both,
  with each caller choosing ordered or labelled output.
- **Ports and timing in cross-tests that now run side by side** (2026-11-06, #300): the first concurrent `just gates`
  (load ~22 on 8 CPUs) failed stream-expiry twice: the Go test dialled before its server listened, and the Java test
  minted a 3 s token before its TLS channel was up, so its streams reached the server after exp. #300 fixed both,
  and the DiskStoreTest flake below as far as a wall-clock bound allows (10 appends, a 60s bound, the writer joined
  before `close()`); the second run hit that flake, and the third a 1s bound in the Java cert-stream test (widened to
  20s). Other self-tests share the pattern of picking a free port, releasing it and binding it later (`freePort`),
  which two concurrent legs can race for; binding port 0 and reading the port back would remove it. And more
  wall-clock bounds sized for an idle machine may surface as concurrent gates load the runner. The rotation fixture's
  Java leg (#322) was one: 3 s tokens floored to whole seconds left its cutover ~0.5 s; it now uses 4 s tokens and a
  connected channel. Its Go and Rust legs keep 3 s and passed under the same load, but share that margin.
- **Land time per gate set in the nightly recap** (2026-11-06, #300): `just gates` now prints each gate's wall time
  and the total; tacplus-dev/looper#57's recap could read them from the land's log to show the gain per gate set.
- **gosec on the generated Go in tacplus's own gates** (2026-11-08, #359): #359 cleared G402, G123, G115, G404,
  G703 and G704 from the generated example service (fixed or `#nosec`-annotated with a reason in the templates),
  but nothing here keeps them out: tacplus-dev/looper#108's scan sees a regression only after a release. A gate
  (or a step of `current-generation`) that runs a pinned gosec over the generated Go of cross-test/proto and the
  example, failing on those rules, would catch it at land. The other rules gosec reports there (G103 in protoc's
  gencode, G104, G304, G101, G117, G301/G302) need a decision on each before they join it.
- **The generated Rust crates' dependencies from the generator, not from a scan** (2026-11-16, #829): cargo 1.100
  warns on a dependency nothing in the crate uses (`cargo::unused_dependencies`) unless another dependency pulls it in,
  and on an unused `[workspace.dependencies]` entry. The generated manifests declared every dependency any
  configuration might need, so #829 moves the ones a crate's generated source does not reference to
  `[dev-dependencies]` (`moveUnusedCrateDependencies`, `pkg/internal/rust/types/cargo.go`), by a textual scan for
  `name::`, `use name` and `extern crate name`. That is exact for the generated code today, but a crate reached only
  through a macro's expansion would read as unused. Each generator stating the crates its output uses would be exact
  by construction. Also: no gate builds the generated Rust with a cargo older than the runner's, so a manifest key a
  pre-1.100 cargo rejects (`[lints.cargo]` is one: "unused manifest key") would pass the gates.
- **One version resolver for `depends`/`src` and the fleet build** (2026-11-06, #214): `pkg/protosrc/resolve.go`
  (`findLatestPatchTag`, `compareSemverTags`, `exactVersionRe`) and `pkg/fleet/version.go` (`parseVersion`,
  `highest`, `resolveVersion`) each parse and rank `vMAJOR.MINOR.PATCH[-pre]` tags. #214 was the protosrc copy
  disagreeing with the fleet one on pre-releases. A small shared package (parse, compare, latest release of a line)
  used by both would keep "a line is its latest patch release, pre-releases only when named" in one place.
- **Point the GitLab build jobs at the `ci` cache, and give them a user namespace** (2026-11-06, #315): the
  build image reads its cache from the build's configuration, and the tacplus-dev/build jobs (looper
  `ci/build.gitlab-ci.yml`) are where that configuration belongs:
  - `TACPLUS_CACHE_BUCKET=gs://tacplus-ci-build-cache`;
  - `TACPLUS_CACHE_REGISTRY=<region>-docker.pkg.dev/tacplus-ci/build-cache` (tacplus-dev/cloud#5);
  - `eval "$(tacplus-cache env)"`, with `tacplus-cache restore` before the build and `tacplus-cache save` after it.

  Rootless BuildKit also needs `security_opt = ["seccomp=unconfined", "apparmor=unconfined"]` on the build jobs'
  containers (cloud's `jobs.build`, kept apart for this) and SETUID/SETGID among their capabilities (no `cap_drop`):
  newuidmap and newgidmap carry them as file capabilities (#830).
  Two things are not verified yet: sccache's GCS backend authenticating through Workload Identity Federation
  (external_account ADC), and gcloud's for the snapshots.
- **Hermetic base and build Dockerfiles** (2026-11-06, #315): the cache keeps an image's digest the same cold and
  warm, but two cold builds on different days still differ, because the inputs move: `apt-get update && upgrade`,
  `rust:1` and the other base tags, `npm install -g` and git clones by tag. Making the same commit give the same
  digest on any day takes snapshot.debian.org at a pinned date, base images by digest and locked tool installs.
  `images/cache-determinism.sh` proves the cache on a hermetic fixture.
- **images.yml: drop the buildx fallback, and `just images` in the build image** (2026-11-07, #315): #315's images.yml
  builds base and build with `tacplus-image-build` in `build:latest` and falls back to buildx
  on the runner while `build:latest` predates the tool. Once a `build:latest` carrying `tacplus-image-build` is published, the fallback
  is dead code: drop it. `just images` still builds with the host's Docker (it bootstraps an image set from
  nothing); a variant that builds inside a published build image would need BuildKit named contexts for base → build.
- **The rest of the way to a 45-minute full gate run** (2026-11-16, 2026-11-18, #812): `current-generation` runs each
  language of each fixture as a job on a CPU-bounded pool, each Rust fixture's self-tests are one `cargo test` (a
  `cargo test -p <crate>` per crate rebuilt the generated types crate a minute each time, for each of ~13 crates), and
  cross-test crates build without debuginfo or incremental caches. On an 8-CPU arm64 runner from a cold
  `target/cross-test` it takes about 33 minutes (47 before the last two, 2h26m serially): Go jobs about a minute,
  Java 4–6 (tenantrecord 13), Rust 3.5–7.5, the two-build Rust fixtures (`tenantrecord`, `tenantroute`, `redo`) 12–15,
  and those start last, so they are the tail. Since #977 (2026-11-26) `just gates` runs current-generation's shards
  in its own pool, `GATES_JOBS` the CPUs, each two-build fixture as a shard per build, every Rust shard as soon as
  `rust/base` passed, and prints each shard's time and the pool's use of the machine (slots busy, CPU time against
  the CPUs'). Next: (1) read those numbers off a full run on an 8-CPU runner and tune from them: the order the shards
  start in (longest first, by measured time), the cap, and the share each job builds with (half the pool's width
  today, so that `go test ./...` alone is not slowed); (2) each slot copies `rust/base`'s target directory (several
  GB) and compiles the dependency feature sets a fixture adds: since #979 every leg's rustc goes through sccache
  when it is on PATH (`cross-test/lib/sccache.sh`; the wrapper drops the slot's `CARGO_TARGET_DIR`, which sccache
  keys on: 0 hits across two slots with it, 522 of 530 without) and the shards copy nothing, since 2026-12-01
  (#979) in the gates too: `build.lock` pins v2.8.0's build image, main's line's, which carries sccache (the 2.6 line's had none; measured below on v2.7.2's, the same sccache).
  Measured on the 8-CPU looper VM, 2026-12-01, full gates on main-green 4682609: the 2.6 image (copies, beside another
  build) 2790 s, current-generation 1592 s; the 2.7 image with sccache cold 1567 s (current-generation 939 s), warm and
  alone 1509 s (current-generation 895 s, `rust/base` 148 s, the other Rust shards 104-256 s, Java 76-131 s, Go 23-44
  s; sccache 3887 hits, 2479 misses, 1125 not cacheable; the gates' CPU time 7655 s, 5.1 of 8 CPUs). That CPU time
  alone is 957 s of 8 CPUs, so the 15 minutes need less work, not better packing. Warm, the Rust shards' steps were
  `cargo check` 1058 s in all, `cargo test` 1453 s, doc tests 107 s, the rest (generation, pruning) about 1300 s; the
  misses are the generated members, new paths every shard: sccache keys a Rust compile on its paths (checked with
  sccache 0.19.0: one crate built from two directories misses twice, from one twice hits; `SCCACHE_BASEDIRS` does not
  apply to Rust), and a build's checkout is a new directory each time (`builds/tacplus-XXXXXX/src`), so a generated
  crate never hits across builds either. A work directory at a path every build shares (the container's own) would
  let an unchanged generator's crates hit; it saves the cache server's CPU, not the pool's. A `cargo build` in place of the check (so the test reuses
  its units) was slower, not faster: 109 s a shard against 46 s, and the test 90 s against 63 s (#979, 9 shards),
  so it was dropped. Left to try: a lighter rust/base (fewer chassis crates checked a shard when their rendered
  source is one the run tested already, as #843 does for tests). The gates after current-generation (determinism
  300 s, rotation 311 s, memberport 332 s, llm-rule 315 s, c2d-server 244 s) waited for its last shard to start and
  set the tail; since #979 they start before the shards (rust/base first), which packs the pool but cannot take the
  run below its CPU time;
  (3) `cross-test/consumer-contract/run.sh` still runs a `cargo test -p` per crate
  (not in `just gates`). `gates.yaml`'s `full: minutes` is 45 since #812, from the looper VM: 2362-2825 s, each
  run beside one other full build (2026-11-26; 2825 s was red on #990, memberport-java's 60 s stall under load);
  alone on 8 CPUs with sccache warm, 1509 s (2026-12-01, #979, above). The first sharded run (2026-11-26, #977, a looper VM's
  local build of 41742e1a, shared with other builds: load average about 50 on 8 CPUs, the gates' own processes 2.5 CPUs
  on average) took 3770 s, current-generation 2455 s of it with the slots 97% busy: `rust/base` 850 s, then the other
  Rust shards 365-683 s, Java 245-432 s, Go 68-107 s. Its critical path is `rust/base` and then its slowest
  dependant, about 1530 s there; the rest was the slots' queue, so the 15 minutes need less work per shard (2 above,
  and `rust/base` itself), not only more slots.
- **More gate slots than CPUs** (2026-11-26, #979): a full `just gates` on the looper VM (main 654a7b3, beside
  another build: load average 40-70) took 2457 s with its 8 slots 97% busy but its own processes using 3.9 of 8 CPUs
  (48%), so the slots, not the CPUs, are the queue: legs wait on JVM start-up, sockets and their tests' sleeps. Try
  `GATES_JOBS` at 1.5 or 2 times the CPUs on a machine with nothing else building, against the timing-bound tests
  (rotation's, now bounded by a hang rather than a fixed 5 s, #979).
- **The OS-advisory image fix a looper can run** (2026-11-15, #757, #711): an OS package advisory is fixed by
  rebuilding `base` (docs/VERSIONING.md, Images). That takes a `rebuild: base` dispatch on main and on each
  `release/X.Y`. The looper's token cannot dispatch a workflow (HTTP 403, no `actions: write`). Its only image path is
  a patch tag, which rebuilds `build` alone, so #711 left `base:latest` and every `base:X.Y` behind. Either give the
  looper `actions: write` on images.yml, or have a release tag's run also rebuild `base` and push `base:X.Y` (and
  `base:latest` for the newest release). The second changes the Images contract in VERSIONING.md and costs a base
  build per release.
- **The nightly image sweep scans every `base:X.Y`** (2026-11-15, #757): the Published images job scans `base:latest`
  and each `build:X.Y`, but no `base:X.Y`. A stale line base is found only once a patch builds on it. Add
  `base:${minor#release/}` beside `build:` in the loop of `.github/workflows/nightly-security.yml`.
- **A release tag never builds on another line's base** (2026-11-08, #283): a release tag's Images run starts its fresh
  `build` from its line's `base:X.Y`, else `base:latest` (main's). Before any line rebuild had pushed a `base:X.Y`, the
  v2.1.13–v2.5.13 runs took main's base (Swift 6.4.2) under their lines' Swift 6.1.3 plugins and failed the smoke test
  (`protoc-gen-swift: undefined symbol`, run 42428041155), and so did every 2.1–2.5 tag cut since (v2.1.14–v2.5.15).
  v2.0.20 passed, so `build:2.0.20` carries main's SDKs instead of 2.0's pins. Once the weekly line rebuild has pushed every `base:X.Y`, the fallback is unreachable for a supported
  line (the line rebuilds of 2026-11-09 pushed them, and the 2.1–2.5 tags cut since pass). Still, the plan step should rebuild `base` from the tag when `base:X.Y` is missing, not fall back. That change
  goes in `images.yml` on main and on each `release/*`.
- **Python generation mangles a proto line whose trailing comment holds `[`...`]`** (2026-11-09, #284): an enum value
  with a field option and a comment containing `[/...]` (#284's first `JWT_PAYLOAD_TYPE_TID` comment) came out of the
  Python generator's proto copy cut from the option's `[` to the comment's `]`, so protoc refused `sys/token.proto` and
  the determinism gate failed. The comment was reworded; the option stripping should stop at the option's own `]`
  (not found by name in `pkg/internal/python` in the time this run had). A `bug` to file.
- **Run every generated Java MCP gate in current-generation** (2026-11-04, #284): `<Service>McpTest.java` (the
  main-method gate `mcp_dispatch_tests_gen.go` emits beside each Java MCP dispatch) ran nowhere: no gate executed
  it, so its tool-reach and stamped-field cases were compile-checked only. #284 runs the tenant-routed ones (the
  session tenant from the `tid` claim); running all of them (`run_java_generated_self_tests`) is the rest, after
  checking each fixture's gate passes today.
- **Product layer: a product's owner tenant reads across tenants' custodian data** (2026-11-10, #475; option B of
  roadmap/PRODUCTS_LAYER.md section 5, which Jody chose as the follow-up to A on 2026-11-09): `fleet.yaml` names, per
  product, the tenant that owns it (`products: [{name: ledger, owner_tenant: <tid>}]`); an rpc flagged
  `RPC_FLAG_ACROSS_TENANTS` on a product service admits only **users** of that tenant holding an entitlement to it
  (C2S, run-time policy within build-time entitlements), its `caller_tid` binding is lifted on that rpc only, and
  every call is audited with the owner user's identity. No service principal ever reads across tenants. Why: a
  product owner's billing view over per-tenant usage. Needs its own design and a ROADMAP.md line; after #475.
- **Product layer: a surface hosted by an unloaded label has no layer** (2026-11-26, #475): `(spec.service_s2s).label`
  names the package that hosts a surface; when that package is not in the build, `parser.ClientTargetLayer` and the
  build's edge check read the target as in no layer, so the generated client carries no layer check and a refused
  edge is not refused at generation (the target's door still refuses it). The product-layer fixture first declared
  `label: "MeterService"` on meter's own surface and its client came out unguarded. Either refuse a label nothing in
  the build serves on a service's own surface (as `ValidateRoutingLabels` does for state roots), or read such a
  surface's layer as its declaring service's. Why: the client check is the second door, and it should not depend on
  a label being spelled right.
- **Product layer: OnTenantDeleted remembers the tids it handled** (2026-11-28, #475): the generated runner keeps
  the handled tids in memory only, so after every restart a product custodian's `OnTenantDeleted` is called again
  for every tenant the fleet ever deleted (`sys/tenantdeletion.proto` never drops a row). That is correct (the
  method is idempotent) but its cost grows with the fleet's history. A per-service watermark (the highest
  `deleted_at_ms` handled, in the service's own state, or a `(spec.persistence)` boundary) would make a restart call
  only the new ones. Why: a fleet with thousands of deleted tenants restarts a custodian into thousands of calls.
- **cmd/soundness reads every file through one os.Root** (2026-11-13, #566): #566 moved the store-vendor walk onto
  `os.OpenRoot` (gosec G122, HIGH). gosec still reports eleven G304 (CWE-22, MEDIUM, not blocking) in
  `cmd/soundness/main.go`: the other checks `os.ReadFile` paths joined under `-root` (the SPIFFE walk among them).
  Opening `-root` once and reading through it everywhere would clear them and confine the whole gate to its tree.
- **No PEM header gitleaks reads as a private key in generated service managers** (2026-11-13, #628): the
  Python, TypeScript and Rust `service_manager` templates assemble a PKCS#8 PEM at run time, and gitleaks'
  `private-key` rule matches from the `-----BEGIN PRIVATE KEY-----` literal to the END one across the code between
  them (5 matches; tacplus's `.gitleaks.toml` allowlists the templates, a generating project's scan does not). Build
  the header from a label (`"PRIVATE KEY"`) so no line pair reads as a key, as #628 did for the chassis tests' token
  fixtures (`TestNoTokenShapedLiteralInTemplates` could grow the rule).
- **`just example` in a gate** (2026-11-13, #583): the example (`example/run.sh`: generate, build and run the Go
  server and the TypeScript client, and check the server refuses a non-loopback `NOTES_ADDR`) runs in no gate set,
  not `just gates` nor `gates.yaml`'s map, so the README's quick start can break unnoticed. Add it to the full gates,
  and map `example/**` to a set that runs it.
- **runtime-smoke in a gate, so its setup cannot rot unseen** (2026-11-13, #581 → #657): `cross-test/runtime-smoke/run.sh`
  has failed at setup since #161 removed the `health.proto` it copies, and no land noticed because `just gates` does
  not run it (only `cross-test/justfile` and the nightly matrix do). Once #657 makes it pass, put it in a gate set
  (or `gates.yaml` for `cross-test/runtime-smoke/**`) so a land that breaks it fails.
- **runtime-smoke in the gates** (2026-11-13, #657, #665): `cross-test/runtime-smoke/run.sh` runs only in the nightly
  matrix, so it rotted unnoticed through four contract changes (the 2.4 sys contract #161, MCP-7 doc comments,
  `grpc-servers` scoping, PAR-9's Python error shape). `--consumer typescript` takes a few minutes; add it to
  `just gates`, and `--consumer python` once #665 lets Python generate a client of a C2S service.
- **Work down the security baseline: file modes, unchecked errors, pinned actions** (2026-11-14, #585):
  `security-baseline.json` records the 1331 MEDIUM and LOW findings of the 2026-11-13 security run (Jody's decision
  on #585: a baseline, no per-finding exceptions), so the scan files only new ones. The issue's triage still holds:
  gosec G306 (317) and G301 (233), files and directories the compiler writes wider than 0600/0750, want one policy
  (0644/0755 is intended for generated source: tighten the rest, or `#nosec` with a reason); G104 (46) unchecked
  errors want checking; the 34 `github-actions-mutable-action-tag` want actions pinned by SHA (overlaps #194). Each
  fixed finding lowers its entry's count: re-record with `looper-scan baseline` (tacplus-dev/looper#146).
- **More of the gate map** (2026-11-08, #266; the per-language sets landed in #976): `gates.yaml` runs the full gates
  for any change under `pkg/**` but one language's generator and templates, `cmd/**`, `cross-test/**`, `scripts/**`
  or `.github/`. Next: `cross-test/<gate>/**` to that gate's legs alone (its fixture, its testdata; `cross-test/lib/**`
  and the shared protos stay full); `cmd/sitegen/**` and `site/**` to `just docs` plus `just site`;
  `.github/workflows/**` to a workflow lint. Also for `just docs`: it checks relative links but not their anchors
  (GitHub's heading slugs) nor external URLs, and does not build the site (`site/docs/*.md` link to site paths;
  `just site` checks them, needing a venv).
- **The per-language gate sets' cost** (2026-11-26, #976): a change to two languages runs both sets one after
  another (the looper joins them with `&&`), so soundness, test and floors run twice and go+rust's estimate (120
  minutes) passes full's (100). Either the looper runs full when the chosen sets' minutes reach full's (a
  tacplus-dev/looper change, for every repository's map), or `just gates-lang` takes several languages and runs the
  union of their legs once (a map whose sets are language lists). `floors` generates every language for each set: a
  `--language` filter on `scripts/floors.sh` would save its other six generations. And a set runs
  `current-generation-<lang>` whole, on a pool of its own, not as #977's shards in the gates' pool: a
  `current-generation-<lang>-shards` recipe (`--list-shards` filtered to the language) would let it.
- **The single-account mode of the sign-in config** (2026-11-07, #224): `signin.ACCOUNT_MODEL_SINGLE` is declared
  (one account type, no personal links, no link prompt) but its exact shape is still to be designed (tacplus-dev/roadmap
  `decisions/login-flow-panel-2026-10-29/SYNTHESIS.md`, last note): which `Tenant` fields it ignores or refuses (a
  people tenant, `merge_redirect_seconds`, `registration_grace_seconds`) is a cross-field rule tacplus can generate once
  it is decided.
- **Refresh the embedded Public Suffix List** (2026-11-07, #224): `assert_registrable_domain` matches the snapshot in
  `pkg/internal/common/publicsuffix/public_suffix_list.dat` (VERSION 2026-11-06). The list changes weekly; a stale
  snapshot accepts a suffix added since. A scheduled job (the nightly scan) could download it and open a pull request
  when it moved, so a release always carries a recent one.
- **One copy of the public suffix table per generated module in Python and Rust** (2026-11-07, #224): Go, Java and
  TypeScript emit the ~10k-rule table once, in their utils; the Python emitter appends it to the `helpers.py` of each
  proto file that uses `assert_registrable_domain` (the shared `validation.py` template's helpers raise `ValueError`,
  not the generated error type), and the Rust emitter writes it into each `.rs` module that does. Today only
  `sys/signin` uses it; a shared module in each would keep one copy as consumers adopt the annotation.
- **Field asserts on a oneof member are dropped** (2026-11-07, #224): the Go and TypeScript validation emitters (and,
  by the shape of their code, the others) honour only `assert_max_size` on a field inside a oneof and skip every other
  `assert_*` without an error, so such a field is generated unvalidated. Either validate them or refuse them at
  generation; a silent drop fails open.
- **The enum refusal text of `assert_enum_not_in`** (2026-11-07, #224): Go and Java name the refused value
  (`must not be IDP_PROTOCOL_SAML`); Rust and Python name it when the enum is declared in the same file, else its
  number; TypeScript gives the number. The model carrying enum value names to every emitter would make them one.
- **Kernel holds `signin.Tenant` and `signin.Deployment`** (2026-11-07, #224): tacplus declares the types and their
  validation only; kernel's tenant config slice holding them, the domain lookup, the binding ceremony and the
  per-tenant pairwise identifiers (SYNTHESIS.md A) are tacplus-dev/kernel's to build.
- **Kitchensink members for the sign-in asserts** (2026-11-21, #224): `assert_registrable_domain`,
  `assert_not_address` and `assert_enum_not_in` landed before #196's kitchensink was on main, so no member uses them
  and a service build's coverage check reports them uncovered. A kitchensink member carrying each (Go, Java, Rust,
  Python, TypeScript) and `just kitchensink-manifest` would cover them.
- **Release-line Python floors that need no interpreter drop** (2026-11-08, #264): release/2.0–2.5 keep Python 3.8,
  so their cryptography/requests/urllib3 floors stop at the newest 3.8 releases (47.0.0, 2.32.4, 2.2.3) and 13
  advisories stay accepted in their USER.md. A floor keyed by `python_version` marker (`"urllib3>=2.8.0;
  python_version>='3.10'"` beside the 3.8 floor) would give 3.10+ consumers on those lines the clean floors with no
  interpreter drop; the generator writes one floor per name today. Also: the build image's venv pins
  `cryptography>=49.0.0` (images/build.Dockerfile); PYSEC-2026-3552 now needs 50.0.0.
- **A public Artifact Registry for `base` and `build`** (#223, option A of its 2026-12-01 comment; not built): the
  issue asked for `base`, `build` and the services' release images on a public Artifact Registry, ghcr.io deprecated.
  Its registry (`us-docker.pkg.dev/jody1-328023/tacplus`) went with jody1-328023 (tacplus-dev/cloud#15), and a public
  one needs an `allUsers` reader, which the host organization's `iam.allowedPolicyMemberDomains` and cloud's
  `ci/policy.sh` ("nothing is public") both refuse, and pays egress on every public pull of a ~3 GiB image. #223 was
  built as option B: `base` and `build` stay on ghcr.io, pushed with the workflow's `GITHUB_TOKEN` (no stored token),
  pulled in-region through cloud#134's ghcr.io cache; tag releases go to a private registry in tacplus-ci through a
  tags provider (cloud's half); `tacplus pin`'s and the fleet build's registry client (`pkg/oci`) follows the
  registry's `WWW-Authenticate` challenge, so a move later is a change of name only. Moving `base`/`build` would
  need: a project with an org-policy exception and a `ci/policy.sh` allow-list entry, the images' architectures
  (an arm64-only `build` breaks the amd64 GitHub CI that runs inside it), the first AR-only line (2.9 or later), and
  `tacplus pin`'s fallback to ghcr.io for older lines.
- **The flock service, and its gossip between clusters** (2026-11-06, #206): tacplus now generates the merge, the
  unique check, the marks and the clock of a flock table, but nothing runs copies yet. The service needs: the
  explicit, versioned membership list that purge counts (not health state); gossip of whole entries over generated
  S2S clients to a peer in another cluster (#204, the ROADMAP entry shared with redo#1); catch-up by comparing the
  generated digests (a Merkle tree over them); serving nothing until a returning copy has caught up; quarantine
  alerts for the overlaps `overlap` refuses to merge; and the panel's rate breaker (stop and quarantine if merges
  exceed N per window). The issue names it a separate follow-up; it needs Jody's design OK, and
  tacplus-dev/people#1 builds on it.
- **flock: `scope: FLEET` instead of the `flock` label** (2026-11-06, #206): the design note's 2026-10-29 *Decided*
  section replaces the flock service with an annotation-driven replication capability (`scope: FLEET` / `CLUSTER` on
  a `(spec.service_state)` root) hosted by kernel. #206 built what the issue and ROADMAP.md say (`label: ["flock"]`),
  behind the single predicate `parser.IsFlockRoot`; moving to `scope` is that predicate plus the annotation, the
  generated merge unchanged. Needs Jody's decision.
- **flock: compaction of set ops** (2026-11-06, #206): every add and remove of a SET_* element is kept as an op in
  `flock_meta`, so an entry's metadata only grows (a device updated daily adds an op a day). The panel asked for
  tombstone cleanup of the causal metadata: an op every copy has acknowledged, and that no live op names, can be
  folded away, with the same every-copy rule as marks. Needs the membership list (the service, above).
- **flock: what the generator refuses today** (2026-11-06, #206): a map of scalars, `oneof` and proto3 `optional`
  fields, IMMUTABLE or nested messages inside a set element, and a map anywhere in a value stored whole (no
  canonical encoding). Each could merge with more design; none is needed by the people table.
- **flock: the consistency contract in the generated type, and new fields** (2026-11-06, #206): the panel's point 10
  (a caller that reads, checks and writes against a table that moved to flock compiles and silently loses the
  guarantee) is still open for Jody; and a new field should take no writes until the whole fleet runs a build that
  knows its rule, which needs the service's membership and versions. Rules are pinned in `registry.yaml` so a
  released rule cannot change.
- **trace_id in 2.7: field 200 on every sys wire message, additive traced helper forms** (2026-11-06, #313 → #327):
  the hub's split of #313. Every request-building generated helper (state clients' `Fetch`/`Delete`/`Query`, record
  readers, record-plane and kernel state helpers) gets a form that takes `trace_id`, beside today's, and every sys
  contract wire message gets field 200 (not `spec.proto` option schemas, `<T>Public` or `TraceEvent`). Unblocks
  coop#7, oauth#19, blobstore#12, llmproxy#18/#19, mailbox#12, stratum#29. On ROADMAP.md since 2026-11-06.
- **trace_id beyond #327: generated/ protos, the approval check, the EventBus subscriber, `Set`** (2026-11-08, #327):
  #327 puts field 200 on every `sys/*.proto` message and a traced form on the state clients, record readers and
  `TokenForExternal`. Left: the protos tacplus synthesizes under `generated/` (`entitlements`, `persisted_store`,
  `services`, and `eventbus_support`'s wire values `EventBusRecordMeta`/`*SubscribeRecord`) still get no field 200,
  since `InjectTraceFields` skips every infra proto outside `sys/`; the `(spec.rpc).requires_device` gate's
  `BrokerPendingApprovalRequest` is a call the inbound request causes, and goes out untraced because the gate does not
  pass the request's `trace_id` to the generated check; the EventBus `Subscriber` builds its `SubscribeRequest`
  untraced (a subscription is usually not caused by one request, but Go/Rust already take options it could go in),
  and so does the Go state client's topic `Subscribe` (#454 made it send the caller's `SubscribeRequest`, which
  mirrors `eventbus.SubscribeRequest` and has no field 200);
  a state singleton's `Set` sends the value it stores, so it cannot carry a trace without the state service clearing
  it on the server side; Go's Empty-input gRPC client methods (infra RPCs only, after `SwapEmptyInputs`) build
  `emptypb.Empty`. Each is a design choice for the 3.0 contract (#328).
- **trace_id in 3.0: one traced signature per helper; a message without field 200 fails generation** (2026-11-06,
  #313 → #328): drops the untraced forms #327 adds, and turns today's silent skip of a message that lacks field 200
  or declares `trace_id`/`noop` at another number (`InjectTraceFields`) into an error (a warning from 2.7). Needs a
  ROADMAP.md line citing #313.
- **Trace clearing on queue and command state paths** (2026-11-06, #313): the #313 patch clears `trace_id` where a value is
  stored (state `Put`/`Set`, store-derived subscriptions, store wrappers, disk helpers) and leaves it on topic
  publishes, queue offers and commands, which deliver a message to a consumer that propagates it. If a queue is to
  count as storage (its items persist until taken), the consumer loses the trace; that is a decision, not a fix.
- **State client parity for queues and commands in Rust and Java** (2026-11-09, #456): #456 gave the Java
  `StateClient` the queue accessors Go has (`offerTo<F>`, `consumeFrom<F>`, `peek<F>`, `size<F>` for a `(spec.queue)`
  and a `(spec.priority_queue)`). The Rust state client (`pkg/templates/rust/types/statewrapper.rs.tmpl`) still has
  none: it compiles, but a Rust service reaches its queues only through the raw tonic stub. And the Java generator
  collects `(spec.command)` boundaries (`javaCommandBoundary`) but its template renders none, where Go has one method per
  command. `cross-test/proto-statequeue` is where the Rust queue leg would be asserted.
- **release/2.0: a Go service that is its own store does not compile** (2026-11-09, #456): on 2.0, a service declared
  `{name: "helper", store: true}` with no gRPC service and its own `ServiceHealth` root gets a Go
  `chassis/service_im/service_im.go` whose `audienceFromMethod` switch repeats `case "grpcconfig"` (the fixed
  infrastructure case, then the state-store mapping of `ServiceConfigState`), so `go build` fails. 2.1 and later
  generate the same proto cleanly. #456's 2.0 backport gives its fixture a gRPC service instead. If 2.0 is to get
  the fix, it is a `bug` against that line.
- **release/2.0: its unit tests are red on cargo 1.100** (2026-11-21, #456): `TestPruneCargoWorkspaceKeepsSharedDependencies`
  fails on release/2.0 itself ("the build left no rlib to prune"), so every 2.0 pull request's "Unit tests and
  soundness" check is red (#881's is). Main fixed the test for cargo 1.100's layout in 88caed68 (#829); release/2.0
  never got it. Backporting #829's test change would make 2.0's check meaningful again.
- **Kani harnesses beyond integer bounds** (2026-11-06, #211): the generated Rust harnesses now prove only that
  `validate()` refuses each integer/enum bound, and skip a message whose `validate()` reaches the regex crate (Kani
  0.68 panics compiling it), a nested message, a map field (prost's `HashMap` default makes a syscall Kani does not
  model) or a sensitive check; they stub `std::fmt::format`, which Kani cannot finish. Wider coverage: bounded
  strings/bytes (`kani::vec::any_vec` behind `String::from_utf8`) for the size checks; same-package nested messages
  (the generator can see their validators); a stub of `RandomState::new` for map fields; regex validators stubbed by
  `#[kani::stub]` with the claim restricted to the other fields. The "accepts every value inside the bounds" claim
  needs a model of every check of the message, which #196's kitchensink is the place for.
- **Verification only under the nightly set in gates.yaml** (2026-11-04, #275): once tacplus-dev/looper#48 maps
  tacplus, its `gates.yaml` lists `just verify` under the nightly and release sets only, never a land's. tacplus has no
  gates.yaml yet, so #275 landed without it.
- **`just verify` covers only cross-test/proto** (2026-11-04, #275): it generates the base fixture in Rust and Java and
  verifies its harnesses. The kitchensink (#196) is the set meant to cover every feature; when it lands, `scripts/verify.sh`
  generates it instead and `scripts/verify-changed.sh` watches it.
- **Redact<T> across packages, and the sys types that hold secrets** (2026-11-04, #274; design 2026-12-02, #929): a
  sensitive tree must stay in one proto package (`validateSensitiveTrees` refuses a cross-package one), and no sys type
  carries `(spec.sensitive)`, so kernel#71's redacted `kernel.Config` cannot reach `x509.X509CertChain.key` or
  `services_config.Services` without `(spec.not_sensitive)` on private keys. Proposed: drop the refusal and call the
  child package's helpers (Go gains exported in-place `RedactInPlace<T>`/`RedactAllInPlace<T>`, Java's `redactAll<T>`
  goes public, Rust's are already `pub`), and annotate `key.Key.base64`. That also annotates what the gate then
  requires in `grpcconfig.Config` (`anonymize_hmac_key` sensitive, `k8s_token_file` not). It needs recursion into a
  message oneof member (`TlsCertServerMsg.cert`, `SmbCertServerMsg.cert` reach `key.Key`), and, so no consumer build
  breaks in a 2.x minor, a gate finding caused only by another package's annotation warns until 3.0. Jody approved
  the issue ("Hub: approved"); it still needs a ROADMAP.md entry and answers to the questions on #929
  (https://github.com/tacplus-dev/tacplus/issues/929#issuecomment-7361661663).
- **Redact<T> and sensitive validators in the client-only targets** (2026-11-04, #274): Python, TypeScript, Swift
  and C# generate neither `Redact<T>` nor the required/entropy check of a sensitive field (the issue asks for them
  "where useful"). A client that sends a secret could check its entropy before sending, and a client-side tool could
  show a redacted view. Needs a decision on which targets get which half.
- **Kani harness for a message with a required sensitive field** (2026-11-04, #274): the generated Rust proof harness
  asserts that a default message validates, which a required sensitive field makes false, so `proof.go` skips the
  harness for such a message. A harness that builds a valid value first would keep it covered.
- **Sensitive leaves in a oneof** (2026-11-04, #274): `(spec.sensitive)` on a oneof member, and a sensitive tree that
  reaches a string/bytes/message oneof member, are refused at generation. Supporting them is per-language oneof
  plumbing (Go wrapper structs, prost enums, Java cases), like the legacy Sanitize<T> recursion has.
- **The sensitive-name gate on every message in 3.0** (2026-11-04, #274): the gate checks only the trees of messages
  with a generated `Redact<T>`, so a proto with no sensitive annotation is not gated and no existing consumer's build
  breaks in a 2.x minor (docs/VERSIONING.md). Gating every message in 3.0 would catch a secret in a type nobody has
  marked yet, at the price of a `(spec.not_sensitive)` on each `page_token`/`partition_key`-style name.
  Since #929, a finding that only another package's annotation brings into a tree warns in 2.x; 3.0 would make it an
  error with the rest.
- **The other sys secrets** (2026-12-03, #929): #929 annotated the private key path (`key.Key.base64`, and
  `grpcconfig.Config.anonymize_hmac_key`). Other sys types still hold secret material unannotated:
  `token.Exchange.access_token` / `id_token`, `token.Token.signature`, `jwk.Jwk`'s private parameters,
  `sys/credpair.proto`. Each one gives a `Redact<T>` to, and gates, every consumer type that reaches it, so each
  is a release note. A message member of a oneof is redacted since #929; a covered oneof member (every leaf) and a
  string/bytes oneof leaf are still refused.
- **Remove the legacy egress redaction in 3.0** (2026-11-04, #274): `(spec.redact)`, `(spec.data_entitlement)`,
  `RedactMode`'s egress modes, `Sanitize<T>`, `<T>Entitlement`, `Build<T>Entitlement`, `sys/entitlement.proto`'s
  `EntitlementLevel` and the pseudonymize helpers are deprecated in 2.6 (generation warns); 3.0 removes them. The
  record store's egress (Sample/Pull/Watch) would then apply `Redact<T>` or nothing, a decision for the store.
- **A `just generated <dir>` recipe, so the build's security checks scan what tacplus emits** (2026-11-03, nightly
  scan): the build pipeline scans a repository's generated code only through a `generated` recipe (looper README,
  Security checks; looper#49, which notes "tacplus has no `generated` recipe yet"). tacplus has none, and
  `dependencies.yaml` is not a lockfile, so no scanner reads the versions the generated manifests declare. Tonight's
  scan found advisories in exactly those: #312 (TypeScript, Rust, Go), #309 (Python build/dev floors), #308
  (rustls-pemfile), after #264. A recipe that generates the cross-test models for every language into `<dir>`, with a
  lock-resolved manifest per language, would make OSV-Scanner and cargo-deny catch the next one in the build.
- **golang.org/x/crypto back on a tag** (2026-11-09, #312): GO-2026-5932 (openpgp, unmaintained) is fixed only in
  v0.58.1-0.20261009181718-2f1f834330b2, after v0.58.0, the newest tag, so five fixture dependencies.yaml and eight
  harness go.mods pin that pseudo-version, and `scripts/go_dependency_floor_test.go` floors it. Nothing generated
  imports openpgp. x/crypto tagged v0.59.0 on 2026-11-11 (OSV: clean, go 1.26.0 like the pseudo-version,
  x/net v0.62.0 like the pins): move the pins, `cross-test/lib/go-compile.sh` and the floor to it, and the backports.
- **SpotBugs over the rendered Java chassis, in the `generated` recipe (#376)** (2026-11-14, #712): no gate runs
  SpotBugs on the Java chassis templates, so kernel's security job found `USO_UNSAFE_OBJECT_SYNCHRONIZATION` in the
  generated `CollectionRuntime` (HIGH, failing the fleet's policy) in a consumer's build, not here. #712 fixes it and
  pins the shape with a Go test over the template text, which is a floor, not SpotBugs. When #376's recipe scans the
  kitchensink, it should run `spotbugs -effort:max -low` on the compiled Java chassis; today's remaining findings on
  `CollectionRuntime` are low priority (`DE` on the drain's `changeIter.close()` catch, `THROWS` on its rethrow), so the
  recipe would start green at the fleet's HIGH threshold. Checking for a monitor on `this` in every Java template
  (`synchronized` methods, `synchronized (this)`, `X.this`) under `cmd/soundness` would catch the next one before any
  scanner: `grep -n 'synchronized (\(\w*\.\)\?this)\|^\s*\(public\|private\|protected\)\?\s*synchronized ' pkg/templates/java -r`
  lists the candidates: 15 templates on 2026-11-14 (ServiceConnection, the minters, the subscriber), a sweep of its own.
  Update (2026-12-01, #1072): the recipe did run SpotBugs on the `requiresdevice` bytecode (every chassis), but #376's
  triage accepted `USO_UNSAFE_OBJECT_SYNCHRONIZATION` rule-wide in `security-exceptions.yaml`, so the 25 sites 2.7 added
  in `MemberPort` and `StreamRotation` (a package-private `sendLock`, a captured `leg` locked in a listener) passed here
  and failed every Java consumer. #1072 fixes them, drops the exception and adds
  `TestJavaTemplatesSynchronizeOnPrivateLocks` (every Java template, the three shapes SpotBugs reports). Left: the
  `this`-monitor sweep above, and a rule-wide exception for generated code is a standing risk of the same kind (each
  later instance is accepted unseen): the path-scoped exceptions below would bound it.
- **Path-scoped security exceptions, so accepting a rule in the generated code does not accept it in the compiler**
  (2026-11-14, #376): `security-exceptions.yaml` matches a finding by id alone, across both trees the build scans
  (the checkout and `generated/`). Accepting G115, G404, G703 or G704 for the generated Go (#359's Also list) also
  accepts them in tacplus's own source, where nobody reviewed them. A `where` prefix on an exception (say
  `generated/`) would scope it; that is a looper change (looper-scan's `read_exceptions` and policy), to propose
  there. Update (nightly scan 2026-11-21): looper-scan now reads a `where` on an exception (looper README, Security
  checks). Its report (run 20261121T093834Z-scan, summary.md "Warnings") warns on each of the 74 rule-wide
  entries, for example "exception G404 has no where: it accepts G404 in every file (scope it: where)". So what is
  left is tacplus's part: give each entry in `security-exceptions.yaml` the `where` its reason names
  (`generated/` for #359's list, the named compiler files for the #340 bridge), and drop the header comment saying
  the scanner has no path key.
- **Make the generated tree cheaper to scan** (2026-11-14, #376): `just generated` writes 21 proto sets, 57 trees,
  about 1.5 GB, most of it the same chassis and sys types again in each set. On a loaded runner the generation took
  about 25 minutes with 3 sets at once, and `looper-scan local` spent 66 minutes in Semgrep alone (4.4 GB resident). #196's kitchensink (one proto set reaching every emitter) replaces the list; until then, a
  set could keep only the files no earlier set generated identically, at the price of trees that no longer build.
- **Compile every fixture in every language** (2026-11-14, #376): the current-generation gate compiles c2sonly in Go
  only, healthonly and zerorpc in Rust only and eventbus-backpressure in Java only, so `just generated` scans them in
  those languages only. eventbus-backpressure's Go output does not compile (#454); the others are untested.
- **SpotBugs per directory in looper-scan** (2026-11-14, #376): looper-scan runs SpotBugs once over every
  `target/classes` of a tree, in its default 768 MB heap. Four sets of generated Java bytecode run it out of memory
  (and the tool error fails the scan), so `just generated` compiles one set's (requiresdevice). One run per
  directory, as gosec and govulncheck do, or a `-maxHeap`, would let every set's bytecode be read: a looper change.
- **clippy-clean generated Rust** (2026-11-14, #376): the security scan of `just generated` runs clippy with
  `-D clippy::correctness -D clippy::suspicious` and finds `absurd_extreme_comparisons` (the validator checks an
  unsigned field's `assert_ge: 0` as `x < 0`), `empty_docs` and `empty_line_after_doc_comments`, accepted in
  `security-exceptions.yaml` until 2027-02-14. Skip the comparison for unsigned fields, emit no empty doc comment,
  and add a clippy run with those lints to the current-generation gate so they stay out.
- **Run outbound-deadline in the gates** (2026-11-03, #310): `cross-test/outbound-deadline/run.sh` (the issue #38
  deadline and lifetime facts, and with #310 the trace fact) has no recipe and runs in no gate or workflow, so a
  regression there is invisible. #310 adds the recipe; joining the mandatory `gates` set is a cost decision (one
  more Rust model build per gates run). It had already rotted unseen: since #161 the consumer-contract tree
  generates ContractApi only with `grpc-servers: all`, so the fixture no longer compiled until #310 set it.
- **server-runtime and keepalive-rust have likely rotted the same way** (2026-11-08, #310): both generate the
  consumer-contract tree without `grpc-servers: all` and import the `contract::contractclient` modules (and `c2sm`)
  it then drops, as outbound-deadline did, and neither has a recipe or runs in any gate. Each needs the setting, a
  recipe, and a run to confirm; then the same gates cost decision.
- **Decide whether `assert_float` with only `not_in` refuses NaN** (2026-11-02, #256): a field with any of
  `gt`/`ge`/`lt`/`le` now refuses NaN in every validating language, and `in` always refused it (no candidate is
  within epsilon of NaN). A field whose only constraint is `not_in` still accepts NaN, which is arguably right (NaN
  is not one of the forbidden values) but surprising next to the rest. Refusing NaN on any `assert_float` (or adding
  an explicit `allow_nan`) would make it one rule; that changes accepted input, so it belongs in a minor.
- **Retry Go module downloads in CI** (2026-11-02, nightly scan): CI on main at ce69bf89 (run 41456279271) failed
  `current-generation-go` on one transient checksum-database error (`verifying go.mod: ... reading
  https://sum.golang.org/tile/8/0/x192/982: stream error: stream ID 139; INTERNAL_ERROR`), not on code. A
  `go mod download` with a short retry before each Go fixture build (or a warmed module cache in the build image)
  would keep one network hiccup from failing a gate.
- **Long MCP sessions end at their token's exp** (2026-11-01, #260): the MCP session carrier is a bidi stream, so
  like every stream it now ends at the opening token's `exp` (Go, Java, Rust). An MCP client holding one session
  for longer than a token lifetime must reconnect with a fresh token; #259's make-before-break rotation is the
  transparent fix if that turns out to matter.
- **`just gates-container` in a git worktree** (2026-10-31, #255): it mounts only the checkout at `/workspace`, and a
  worktree's `.git` is a file pointing at the main checkout's `.git/worktrees/<name>`, so the first git call in the
  gates fails (`fatal: not a git repository`, exit 128). Mounting `$(git rev-parse --git-common-dir)` at its own path
  (and marking it a safe directory) would let loopers, which each work in a worktree, run it as written.
- **Memberport's stalled-mint expiry check is wall-clock bound** (2026-11-01, #255): `MemberPortBehaviorTest.
  stalledMintDropsTheConnectionAtExpiry` (`cross-test/memberport/testdata`) asserts the drop within 8s of real time.
  With two gate runs on one 8-CPU runner it took 10010ms and failed `memberport-java`; the same image, uncontended,
  passed it. A shorter token lifetime with a bound relative to it, or an injected clock, would keep it from
  flaking on a loaded runner.
- **The member port's client counts the channel's connect against its 10s attach wait** (2026-11-15, #722): in the
  Java `MemberPort.OutboundSession.openOnce`, the `ADMISSION_TIMEOUT_MS` wait for the receiver to attach a stream
  starts before the channel to the peer has connected, so every stream opened on a cold channel shares its one TLS
  connect. With the JVM starved of CPU (the member port test pinned to one core beside 16 spinners), the connect
  alone outlasted 10s and 31 of 48 tunnels were refused ("did not attach the stream in time"). When the receiver had
  already attached, the cancel also dropped its session ("stream ended without last (CANCELLED)"), which is how #722
  first showed it. The server side bounds the handshake on its own (`handshakeTimeout`). Starting the client's clock
  once the transport is ready, or a configurable admission deadline, is a product decision; #722 only warmed the
  test's tunnel before its burst.
- **The member port's rotation leaves a quarter of what is left of a stream, with no floor** (2026-11-15, #737): the
  Java `MemberPort.OutboundSession.schedule` rotates at 75% of the stream's remaining lifetime, measured once the
  stream is attached, and the receiver drops the session if the client's `last` has not reached it by the old
  stream's `exp` (API.md, Expiry). A slow open shrinks that remainder: with the test's 3-second tokens on a loaded
  runner, a first open left 1074ms, the rotation got 270ms, and the cutover landed 22ms before `exp`, too late for
  the receiver. With real token lifetimes (minutes) the quarter is ample; #737 gave the two rotation tests 6-second
  tokens. A floor on the time the rotation leaves (say, rotate at least a few seconds before `exp` when the
  lifetime allows), or an early warning when a stream is attached with little of its lifetime left, would make the
  margin hold for short-lived tokens too.
- **The Go and Rust member port rotation tests still run on 3-second tokens** (2026-11-20, #919): #737 gave the
  Java `byteSessionRunsAcrossSeveralTokenLifetimesBothWaysAtOnce` and `aRotationCarriesTheReceiversRenewedToken`
  6-second tokens (a cutover a second or more before `exp`), and #919 the interop leg; their Go twins
  (`memberport_behavior_test.go`, `newMinter(..., 3, 2)`) and Rust twins (`memberport_behavior.rs`,
  `Minter::new(..., 3, 2)`) keep the half-second margin a loaded runner outlasted. The same change there (6, 4,
  1.6 MB, two lifetimes of 12.5 s) would keep them from the same flake.
- **Cargo's retried network errors fail the clean-log check** (2026-11-01, #255): `assert_clean_log` in
  `cross-test/current-generation/run.sh` (and its copies in the other cross-tests) fails on any `warning:` line, so
  cargo's `warning: spurious network error (3 tries remaining): [16] Error in the HTTP2 framing layer`, which cargo
  then retries successfully, failed `current-generation` and the land of #255. Pre-fetching the crates
  (`cargo fetch`) before the checked build, or not counting cargo's retry warnings, would keep a network blip from
  failing a 3h gate run.
- **The macos runner's job in a fleet's pipeline** (2026-11-22, #195): `tacplus fleet gateway --clients-only` on the
  `macos` runner builds the darwin/arm64 `rust:` and `swift:` clients, and the Linux job takes its
  `build/gateway/clients` as `--prebuilt`. No fleet's pipeline wires the two jobs yet, and the Mac needs the
  `macos-build:X.Y` image (#261) to run a pinned tacplus there. A fleet with only `go:` clients and webapp modules
  does not need it.
- **A multi-architecture gateway image** (2026-11-22, #195): `tacplus fleet gateway` builds the image for the
  machine's own `linux/<arch>` (the gateway binary is a native cargo build) and records it as `platform`. A fleet
  whose nodes are another architecture builds on a runner of that architecture. Building both (cargo-zigbuild for
  the other, `tacplus-image-build --platform linux/amd64,linux/arm64`) and locking each digest would remove that.
- **The fleet's box, end to end** (2026-11-29, #951): `tacplus fleet build` writes and checks the box's manifest and
  box lock, and `tacplus fleet box --push` builds and pushes it, but only against test doubles of
  `tacplus-image-build`: no gate has a container runtime, fleetbox has no published image yet to pin (its PROPOSALS.md,
  "The fleetbox image as a release"), and no service declares a `box:` section yet. A deployment's pipeline job
  (fleet build, gateway, pushing `build/gateway/image.tar` to `<registry>/gateway`, then fleet box) and a smoke that
  runs the box to healthy would prove it; each service (kernel, gateway, eventbus, oauth, ...) needs its `box:`
  section in a release first.
- **A multi-architecture box** (2026-11-29, #951): `tacplus fleet box` builds for the machine's own `linux/<arch>`,
  as the gateway image does (above), and fleetbox is arm64 first. Building both, once the gateway and fleetbox images
  have both, would follow the gateway's.
- **Per-client target subsets** (2026-10-31, #195): each recipe builds its fixed target set (rust/go: four, swift:
  darwin/arm64, dotnet: windows/amd64). A Linux-only CLI or a daemon with no Windows port has no way to say so; an
  optional `targets:` narrowing the recipe's set (never widening it) would cover that, if a service needs it.
- **Cap the member port's established tunnels** (2026-10-30, #212): admission is bounded (a 10-second deadline and at
  most 256 connections proving themselves), but authenticated tunnels are not counted: a member of the same service
  and tenant can open as many as it likes, each with two threads. A configurable cap would bound a misbehaving or
  compromised member. Same design in all three languages (Go and Rust since #322).
- **Check Java's reading of an Ed25519 PKCS#8 v2 key** (2026-11-08, #322): building the Rust↔Java member port
  interop leg, a kernel key that Rust wrote as PKCS#8 v2 (seed plus public key) signed tokens the Java chassis could
  not verify; written as v1 (seed only, as Go writes it) they verify. Unconfirmed: if Java's `ImmutableKey` mishandles
  a v2 key, a consumer holding one gets "failed to verify token". A Java key test with a v2 PEM would settle it (file a
  `bug` if it fails).
- **Run the generated ServiceManager's member port end to end** (2026-10-30, #212; docs/KNOWN_TEST_GAPS.md MP-1):
  `cross-test/memberport` drives `MemberPort` with a fake kernel; the ServiceManager wiring (the `member:<svc>` token,
  the JWKS watch, the auto-TLS certificate) is compiled and grep-asserted only, until a fake-kernel ServiceManager leg
  or Stratum's adoption (stratum#17, after kernel#30).
- **Retire `(spec.smb)`, `(spec.smb_authority)` and `SmbCertService` in 3.0** (2026-10-30, #212): deprecated in 2.6,
  superseded by `(spec.member_port)`; kernel, their only user, is dropping Hazelcast. Remove the parser, the three
  ServiceManagers' SMB cert streams, `sys/smbcert.proto`, `cross-test/smb` and the SMB legs of `cert-stream` then (or
  sooner, if Jody decides once kernel's rewrite drops them).
- **The record plane's tenant checks compare tids against namespace segments** (2026-10-30, #207): the route
  check (`CheckRoute`) takes the instance's tenant from its own token's namespace (`/tenants/<t>`), and the new
  route pin holds an entry's `(spec.store_namespace)` value to `/tenants/<target_tenant>` or below. Both assume what
  tacplus documents today, a tenant's namespace is `/tenants/<tid>`. kernel#23 keeps user and session namespaces at
  `/tenants/<name>` and moves only the instance SAN to the tid; if a row's namespace (stamped from a user's claim)
  carries a name, every write to a tenant's store is refused. #202 owns that switch: the instance tenant should come
  from the SAN, and a writer acting for a user needs a defined name → tid (or a tid claim).
- **Stamp `(spec.identity_spiffe_subject)` / `(spec.identity_spiffe_actor)` on the record write surface**
  (2026-10-30, #207, its "Related" section): eventbus publish stamped them; the write surface does not, so a record
  whose `owner` is its `spiffe_id` (messaging.Message) is stored with an empty owner unless the writer fills its own
  identity in, which the annotation exists to prevent. The generated wrapper should stamp them on Put,
  InsertIfAbsent, ReplaceIfUnchanged and each Apply op, as the publish wrapper did.
- **Apply's inner ops carry an unused `target_tenant`** (2026-10-30, #207): on a tenant-owned record store the
  single-type requests carry the route field, and Apply's `RecordOp` cases reuse those messages, so each op has a
  `target_tenant` the wrapper ignores (the Apply routes by its own). Refusing an op whose value is set and differs
  would make the shape honest; a dedicated op message per case would remove it, at a wire change.
- **current-generation's retired-`linked` check sees nothing under its default workdir** (2026-10-30, #207): the
  record-egress check drops every hit whose path contains `/target/` (meant for cargo's build dirs), and the default
  `WORK_ROOT` is `target/cross-test/current-generation`, so in a normal run it filters out the whole generated tree.
  Run with `--workdir` outside `target/`, it fails on main on the reserved `JWT_PAYLOAD_TYPE_LINKED` name in
  `token.pb.go`'s descriptor bytes. Excluding paths relative to `$output` (and the reserved name in descriptors)
  would make the check real.
- **The Watch<T>Changes wrapper checks its pins before validating the request** (2026-10-30, #207): Go renders the
  tenant pin (and now the route pin) of a WATCH seam ahead of request validation and the route check, so an empty
  `target_tenant` there is refused by the pin (`PERMISSION_DENIED`) rather than as `INVALID_ARGUMENT`. Both fail
  closed; the unary seams check in the documented order.
- **Drop the from-source docker-buildx once a buildx release carries the fixes** (2026-10-29, #190; 2026-11-20,
  #930): the build image builds buildx v0.39.1 from source with moby/go-archive 0.3.3, because no buildx release
  (through 0.39.1) has taken it; 0.39.0 took golang.org/x/net 0.62.0 and containerd v2.4.2 (CVE-2026-95839), so
  that bump is gone. When one does, set `BUILDX_VERSION` to it and drop the stage, copying it from
  `docker:${DOCKER_VERSION}-cli` again; `tacplus-smoke` keeps the floors.
- **The build pipeline scans the pinned build image, and a build-image finding is filed once, on tacplus**
  (2026-11-20, #930; tacplus-dev/roadmap suggestions/2026-11-20-a-high-in-the-build-image-is-tacplus-s-bug-patched-on-the-line-buildx-past-containerd-v2-4-1-cve-2026-95839-on-main-and-2-6-and-a-build-image-finding-filed-once-upstream-not-as-a-needs-decision-per-pinned-repository.md): the half of #930's
  suggestion that is not this repository's. The pipeline's security job reports 0 findings for a repository's
  `build_image` (registry#16, registry's PROPOSALS since 2026-11-12), so consumers find build-image CVEs by hand and
  file needs-decision (registry#16, fleet-seatrials#60). In tacplus-dev/looper: the security job runs `trivy image`
  on build.lock's digest (as fleet-seatrials' ci/security.sh does for its CI image), and looper-scan files a
  build_image finding on tacplus-dev/tacplus (approved, priority:high when a fixed release exists) with a
  `Blocked-by` in each consumer that finds it (looper#129's rule).
- **Drop the gh websocket override once a gh release requires the fixed github.com/gorilla/websocket**
  (2026-11-07, #350; 2026-11-25, #969): the build image builds gh v2.105.0 from its module, in a module made in
  its stage, with `GH_WEBSOCKET_VERSION` (v1.5.4-0.20240701034025-d67f41855da4, GO-2026-6278), because every gh
  release through 2.105.0 requires websocket v1.5.3. 2.105.0 already requires x/net 0.62.0 (CVE-2026-78661) and
  otel v1.47.0 (GO-2026-6974). When a release requires the fix, set `GH_VERSION` to it and drop the override;
  `tacplus-smoke` keeps the floors.
  A nightly check that the image's Go binaries carry no module under a known fix (what Trivy found here) before the
  sweep fails would make the next one a patch rather than a red run.
- **Drop the replaced Maven guava once a Maven release bundles 33.7.2 or later** (2026-11-02, #222): Maven 3.9.16
  (the newest 3.9) ships guava 33.6.0-jre (CVE-2026-102554), so `images/base.Dockerfile` swaps in
  `MAVEN_GUAVA_VERSION` (checksum-pinned). When a Maven release ships a fixed guava, drop the swap;
  `tacplus-smoke` keeps the floor. One does now (2026-11-25, nightly scan): Maven 3.10.2's
  `org/apache/maven/maven/3.10.2/maven-3.10.2.pom` sets `<guavaVersion>33.8.0-jre</guavaVersion>`, while 3.9.16 is
  still the newest 3.9. Moving `MAVEN_VERSION` to 3.10 (a Maven line move: see "Name the line every image pin
  follows" below) would let the swap go.
- **Take the npm release that moves to tar 8, and the 10.0 SDK that fixes dotnet-user-jwts** (2026-12-11,
  cloud#134): every npm through 12.2.3 bundles tar 7.5.22. `images/base.Dockerfile` swaps in tar 7.5.24
  (`NPM_TAR_VERSION`, checksum-pinned), which fixes CVE-2026-140242 only. The other 21 HIGH tar advisories
  (CVE-2026-140118..CVE-2026-140252) are `< 8.0.0` or `< 8.0.2` in GitHub's advisories, and tar 8's new API breaks
  npm 11.21.1 (`npm pack`: `tar.c(...).on is not a function`; `npm install` leaves the package's directory empty).
  So they stay in the base image, and the build image, until npm/cli#10404 (npm/pacote#549, #561; node-gyp 13.2.0
  already takes tar 8) ships in an npm release. Then move `NPM_VERSION`, drop the swap and raise
  `npm_tar_check`'s floor to 8.0.2 (8.1.5 for GHSA-qxp6-2fh7-hvwj). Every 10.0 SDK through 10.0.405 bundles
  Microsoft.Bcl.Cryptography 10.0.2 in dotnet-user-jwts (CVE-2026-128145), so base removes that tool. Drop the
  removal once a 10.0 SDK bundles 10.0.16 or later (`dotnet_floors_check` keeps the floor).
- **One crypto library in the generated Rust service** (2026-10-29, #186): the chassis keys (RSA, ECDSA) are
  aws-lc-rs's, because ring cannot generate RSA keys nor sign with one over 4096 bits, both of which the chassis
  offers in every language (`generate_rsa_8192_key`); TLS stays on rustls's ring provider. A service now compiles
  both. Moving rustls to its aws-lc-rs provider (`rustls/aws_lc_rs`, the rustls default) would leave one; it changes
  the TLS stack of every generated Rust service, so it is a minor's change, with the TLS parity gates.
- **DiskStoreTest "appends must not wait on a failing upload" flakes under load** (2026-10-31, #200): in
  `pkg/templates/java/chassis/diskstore/DiskStoreTest.java.tmpl` the writer thread's 100 appends (each fsynced)
  outlived the 20s `join` on a runner running two gate suites at once; the test then closed the log under the still
  running thread (an NPE on `RedoLog.writer`). current-generation passed on a re-run. Asserting the appends are not
  blocked by the shipper (a latch, or a bounded append count), rather than a wall-clock bound, would make it
  deterministic, and joining the writer before `close()` would stop the NPE masking the real failure.
- **osv-scanner of the Java harness poms in the gates, and one shared pom** (2026-10-31, #200): the Java harness
  poms are ten hand-kept copies (six checked in, four written by `cross-test/lib/java-compile.sh`,
  `consumer-contract`, `cert-stream` and `memberport`), and `scripts/java_dependency_floor_test.go` holds only the
  floors already named (guava, tools.jackson). A new advisory on any other artifact they resolve is found by the
  nightly scan after it lands. Running `osv-scanner scan source` over the poms the gates write (osv-scanner in the
  build image) would fail on the first one, and one pom template the scripts and fixtures derive from would turn
  the next bump into one edit. The `google-cloud-storage` dependency `add_java_gcs_archive_dependency` splices in
  for the GCS archive build is outside every scan today (it is not in any pom on disk): since #263
  `TestJavaGcsArchivePomMeetsItsFloors` holds the floors already named for it (the SDK, guava -jre,
  opentelemetry), and a new advisory on anything else it resolves is again found only by the nightly scan.
- **govulncheck of the generated Go modules in the gates** (2026-10-30, #199): the harnesses pin the generated
  chassis's Go dependencies by hand, and `scripts/go_dependency_floor_test.go` holds only the floors already named
  (golang.org/x/net). A new advisory on any other module the chassis reaches (grpc, x/crypto, gin) is found by the
  nightly scan after it lands. Running `govulncheck ./...` in `target/cross-test/current-generation/go` at the end
  of current-generation (govulncheck in the build image, its database fetched at run time) would fail the gate on
  the first reachable one; the harness pins could then move to one shared list instead of eleven copies.
- **cargo audit of a generated sample, nightly** (2026-10-29, #186): current-generation now refuses the two crates of
  #186 by name in the generated lockfile, but a new advisory on any other crate the chassis locks is found only by
  each service's own scan. A nightly `cargo audit` of a generated sample (cargo-audit in the build image, the
  advisory database fetched at run time) would find it first. It also reported four unmaintained crates
  (`rustls-pemfile`, `backoff`, `instant`, `unsafe-libyaml`); `backoff` and `instant` left in #319, `unsafe-libyaml`
  with serde_yaml in #320, `rustls-pemfile` is #308. GitHub-only advisories (no RUSTSEC id,
  like #215's block-buffer) need OSV, not cargo-audit.
- **Refuse a W2S `tokio-tungstenite` pin below 0.30** (2026-10-30, #215): the generated W2S client takes
  `tokio-tungstenite` from the consumer's dependencies.yaml, and 0.28 locks sha1 0.10, so digest 0.10 and
  block-buffer 0.10 (GHSA-qwgh-2vcv-g2f7) through the consumer's own pin. The fixtures and the example pin 0.30;
  the generator could refuse an older pin (as it refuses a missing one) or pin it in the template, as it now pins
  x509-cert.
- **A fleet service whose image is not ghcr.io/<owner>/<repo>** (2026-10-29, #180): the fleet build names a
  service's release image from its repo, `github.com/<owner>/<repo>` → `ghcr.io/<owner>/<repo>`, and refuses any
  other forge. A fleet running its own implementation from GitLab (the private-registry case docs/USER.md shows), or
  a service publishing elsewhere, needs a way to say where its image lives: an `image:` per service in fleet.yaml,
  or the image named by the service's own repo (a field in its tacplus.yaml, or the release's OCI labels). It is a
  public fleet.yaml/tacplus.yaml contract, so it needs a decision.
- **Fleet deploys from dev builds** (2026-10-29, #180): the issue allows "a pre-release or a dev build" for an
  unreleased fix; today the only explicit form is a pre-release tag (`version: "0.4.3-rc.1"`), whose image the
  service's release CI must publish. A dev build without a tag (an image by digest from a branch build) has no
  form; if fleets need one, it is a new per-service field and needs design.
- **`tacplus fleet build --check` for CI and bots** (2026-10-29, #180): `--check` prints a table and fails when a
  re-lock would move a service. A `--json` output would let a fleet's CI open the re-lock pull request itself.
- **A per-pod archive member from one shared config** (2026-10-28, #143): `grpcconfig.disk_persistence.archive.member`
  is a config value, but a StatefulSet's pods usually share one ConfigMap, so each pod needs its own rendered config
  (or a per-pod env override) to get its own member. The Java ServiceManager already takes a stable per-instance name
  from `instance_id`, else the hostname, for the record topic's consumer group (`perInstanceConsumerGroup`, #1061). An opt-in
  source for the member (a `member_from_pod_name` flag, say) would make the one-config case work. The default stays
  the instance id: changing it would move existing archives.
- **Continuity token for the Java Kubernetes minter** (2026-10-28, #143 option d): the instance id is reassigned on
  every bootstrap exchange because the Java k8s minter sends no continuity token, so instance-keyed state (not only
  the archive, which `archive.member` now decouples) starts afresh on each restart. Stabilising the id itself changes
  minting and restore semantics in every language; it was split out of #143 and needs its own decision.
- **Writer-side pruning of the archive** (2026-10-28, #144, deferred by decision of 2026-10-26): retention is a
  bucket lifecycle rule today (docs/API.md, Archive to an object store, Retention), which can only expire by age and
  so deletes a stopped writer's whole chain once the age passes. Pruning after a checkpoint ships (an opt-in
  `archive.retain_checkpoints`, an `ArchiveSink.delete`, delete only after the new checkpoint is durable) would keep
  exactly the live chain. Revisit once #99 brings the archive to Go and Rust, so the sink interface changes once for
  all three; it needs a new issue then.
- **Go and Rust ServiceManager archive wiring honours `archive.member`** (2026-10-28, #143): Go and Rust have the
  archive layer as a library only (`roadmap/LANGUAGE_PARITY.md`); when their ServiceManager reads `archive` (#99),
  it must take the member from `archive.member` before the instance id, as Java's `ArchiveShipper.member` does.
  Since #145 that is `diskstore.ArchiveMember` / `diskstore::archive_member`.
- **The redo contract names its caller and host** (2026-10-28, #163 D5): `sys/redo.proto` admits
  `auth_services: ["stratum"]` and is hosted at label `"redo"`, as decided ("redo hosts it, Stratum calls it"), so a
  fleet that runs its record store under another name cannot call it, and tacplus's sys tree now carries two platform
  service names beside `kernel` (docs/USER.md "Well-Known Names", tacplus#1). `auth_services_from_fleet` cannot stand
  in: the fleet stamps caller lists in the merged tree, and sys protos are not in it, and a standalone build of the
  host would admit no callers. If another record store or a second redo implementor appears, a declared audience
  for sys contracts (say, the fleet stamping sys contracts too) would remove the names.
- **Rust: the (spec.store_namespace) predicate pin on the record query plane** (2026-10-28, #163): Go and Java pin a
  tenant-held caller's query predicate to its own tenant before the store is asked (`goPredicateNamespacePin`,
  `javaPredicateNamespacePin`); the Rust wrapper renders none (cross-test/current-generation/run.sh says so for the
  principal pin). A /tenants peer's foreign-tenant predicate then reaches the store and trips the egress abort
  backstop instead of being refused. The record write surface carries its own tenant pin in all three languages
  (#163), so writes are covered; reads through Create/Update<T>Query and Get<T>Rows are not, in Rust only.
- **A generated helper that orders Apply's ops** (2026-10-28, #163): Apply refuses ops that are not in canonical lock
  order (record type full name, then key), so every caller sorts by hand. A generated client-side
  `SortRecordOps`/equivalent per language would remove that tax; it must use the same comparison as the wrapper
  (UTF-8 bytes for string keys, numeric for integer keys).
- **Records written only through the store still declare a bus surface** (2026-10-28, #163 D2): in 2.5 a record is
  still an event, so it must declare `c2s`/`s2s` even when its store declares `no_bus_ingest` and nothing publishes
  it. Removing the bus path for records (D2-B) is a major change: propose it for 3.0 with `s2s_write` counting as the
  record's producer surface.
- **A runtime gate against a real record store** (2026-10-28, #163): the write surface's guards are driven in-process
  against each language's generated wrapper with a fake handler (current-generation host leg). The store-side
  semantics the handler owns (InsertIfAbsent/ReplaceIfUnchanged answers, lock order, ack-before-watch) have no
  generated-code gate; Stratum's own tests are where they live today.
- **MCP on a tenant-owned service for a caller of no tenant** (2026-10-27, tacplus-dev/tacplus#170): an MCP
  session of a tenant-owned service is opened in the tenant of the caller's token namespace, so a `/system`
  caller (or any caller whose namespace names no tenant) has no MCP session there (`PERMISSION_DENIED`), although
  it passes the tenant door for the same rpcs over gRPC. If platform operators or agents need MCP on tenant
  instances, the platform would have to choose that tenant from something other than the model (a token claim
  for the target tenant, say); needs design.
- **MCP sessions are same-tenant only** (2026-10-27, tacplus-dev/tacplus#170): because the session tenant is
  the token's, an `RPC_FLAG_ANY_TENANT` tool is reachable over MCP only in the caller's own tenant, while its
  gRPC/REST twin reaches any tenant. Deliberate (the model must never set the tenant); a cross-tenant MCP path
  would need the platform to choose the target, e.g. from a user-confirmed selection outside the model. Needs
  design if SeaBeam's "talk to another tenant's crew" should work through an assistant.
- **Kernel's linked-claim tests on the 2.6 floor** (2026-10-28, #171): 2.6 generates no `linked` accessor in any
  language (`TokenWrapper.getLinked` and friends are gone; `JwtPayloadType` 29 is reserved). tacplus-dev/kernel's
  `TenantUserLinkTest` (lines 176 and 200 on its main today) asserts `token.getLinked().isEmpty()` and will not
  compile when kernel moves its floor to 2.6. `token.getListField("linked").isEmpty()` keeps the same assertion
  (kernel#4's "no minted token carries linked"). No other tacplus-dev repository reads the claim. Removing a
  generated accessor in a minor goes against docs/VERSIONING.md ("a major is a breaking change"); #171 chose the next
  minor, because kernel stopped stamping the claim first (kernel#4).
- **The query-predicate pin also runs on a record write's row** (2026-10-28, found in #171): in Go and Java the
  `(spec.store_namespace)` predicate pin treats `PutVaultRowRequest.item` (a `VaultRow`, whose namespace is an EQ
  filter criterion) as a query predicate, so a foreign-tenant Put is refused by it, with "item.namespace names a
  tenant other than the caller's; the tenant boundary is not the predicate's to choose", before the write surface's
  own pin ("PutVaultRow: item.namespace ... not the caller's to choose") runs. Rust renders no predicate pin and
  answers with the write pin's message. The outcome is the same refusal; the message differs by language. The
  predicate pin should skip the write surface's requests (`method.RecordEntry` set).
- **Forge credentials beyond github.com and the CI GitLab** (2026-10-29, #191): the fetch layer now sends
  `GH_TOKEN`/`GITHUB_TOKEN` to `https://github.com` and `CI_JOB_TOKEN` to `CI_SERVER_HOST`, and nothing anywhere
  else. A private contract or registry on GitHub Enterprise (`GH_HOST`) or on a GitLab other than the job's own (a
  `GITLAB_TOKEN` for gitlab.com outside CI) still cannot be cloned except through the user's own git credential
  helper, which git already consults. Either is a new host/token pairing (a feature), each needing the same
  exact-host, https-only checks. Not backported to 2.0-2.3: they have no registry or `depends`, so no GitHub fetch
  that 2.4 made necessary.

- **The looper image's tacplus has no 2.6 image to run** (2026-10-29, #193): tacplus-dev/looper's `tacplus` wrapper
  runs `ghcr.io/tacplus-dev/tacplus/tacplus:<floor>`, and from 2.6 there is no tacplus image (deprecated; the tags up
  to 2.5 stay). A repository whose floor moves to 2.6 gets no compiler in its looper. The wrapper can run the
  repository's pinned release instead: `images/tacplus.sh` with `TACPLUS_LINE` unset is the same launcher, POSIX sh,
  and needs only curl and sha256sum (or the build image, though loopers do not run in it by decision). A change in
  tacplus-dev/looper, before any repository's floor reaches 2.6.
- **The compiler does not read tacplus.lock** (2026-10-29, #193): the pin is enforced by the build image's launcher;
  a binary run directly (an installed `tacplus`, `just install`) generates in a pinned repository at whatever version
  it is, and stamps that version into the output. A warning (or a refusal with an override) when the running version
  is not the lock's would make a stray local build visible. Needs a decision: a refusal would break a developer's
  `just install` workflow on the repository itself.
- **Java fuzzing in the build image** (2026-10-29, #193): the image fuzzes Go (`go test -fuzz`) and Rust (cargo-fuzz on
  `$RUST_NIGHTLY`), and verifies Rust (Kani) and Java (JBMC, OpenJML); there is no Java fuzzer (Jazzer, say). The
  kitchensink's per-release fuzzing (#196) is where a Java fuzz target would first be needed.
- **A new release is not pinnable until its build image is pushed** (2026-10-29, #193): `tacplus pin` refuses a
  release without `build:X.Y.Z`, which `images.yml` builds from the tag, the arm64 half under QEMU, for hours, while
  the binaries are out in minutes. Native arm64 runners (or the GitLab pipeline, #194) would close the gap.
- **README's install command names an unreleased build image** (2026-10-30, #201): on main, README.md and
  docs/snippets/install-container.md run `build:2.6 tacplus pin`, and `build:2.6` does not exist until v2.6.0
  (#213); the 2.5 images predate `tacplus pin`. The README on GitHub is main's, so until 2.6.0 ships a user copying
  it gets a pull error. Either cut 2.6.0 soon or have README name the newest released line's workflow. A check that
  the snippet's line equals the newest `v*` tag's MAJOR.MINOR (the issue's optional guard) would fail by design
  between a minor's first doc change and its release, so `TestDocsPinNoTacplusImage` guards only the retired image.
- **GitHub's "Latest" release follows the newest line, not the last one published** (2026-10-31, nightly scan):
  `.github/workflows/release.yml` runs `gh release create` with no `--latest` flag, so whichever patch publishes
  last becomes "Latest". On 2026-10-30 six lines were patched within a minute and `gh release list` now shows
  `v2.2.3 Latest` while v2.5.4 is the newest. Nothing in tacplus reads the flag (`images/tacplus.sh` and
  `tacplus pin` list all releases), but the release page and `/releases/latest` send people to 2.2. Passing
  `--latest=false` unless the tag is the newest `v*` (the rule `scripts/images-tags.sh` already applies to
  `build:latest`, #160) would fix it.
- **A gate that refuses protojson/prototext layout in generators, and a cross-binary determinism check** (2026-11-08,
  #307): `registry.json` flipped between one and two spaces after `:` from release to release, and between amd64 and
  arm64 builds of one release, because protojson's `Multiline` layout adds a space when a hash of the binary is odd
  (protobuf's internal/detrand). #307 gives `registry.json` its own formatter and a golden test. Nothing stops the next
  generator from writing protojson's or prototext's layout (`Multiline`, `Indent`, `protojson.Format`,
  `prototext.Format`) into a generated file: a soundness rule could refuse it under `pkg/internal`. `cross-test/determinism`
  compares two runs of one binary, which agree even with the defect; it could also run a second binary of the same
  source that differs only in a padded `-X` string, so the hash differs.
- **Name the line every image pin follows, not only Go, Node and Swift** (2026-11-11, nightly scan): the rule
  written beside the pins in `images/base.Dockerfile` and `images/build.Dockerfile` (#255: Go the newest release,
  Node the newest LTS, Swift the newest release) is what the nightly scan checks drift against. `JDK_VERSION=25`,
  `DOTNET_CHANNEL=10.0`, `MAVEN_VERSION=3.9`, `DOCKER_VERSION=29` and `RUST_VERSION=1` have no rule, so the scan
  cannot tell drift from a choice. On 2026-11-11 the lines next to them were JDK 27 (newest feature release; 25 is
  the newest LTS, per api.adoptium.net), .NET 11.0 (STS, released 2026-11-10; 10.0 is the newest LTS, per the
  dotnet releases-index.json), Maven 4.0.0-rc-7 (only an rc above 3.9) and Docker 29.9.3. #255 called JDK 25 and
  .NET 10.0 current, which reads as "newest LTS". Writing that down beside the pins (JDK and .NET the newest LTS,
  Maven the newest non-rc release, Docker the newest major, Rust stable via `1`) would let the scan file a missed
  move as a `bug` instead of leaving it to judgment. On 2026-11-25 (nightly scan) Maven 3.10 is out (3.10.0, 3.10.1,
  3.10.2 in Maven Central's `org/apache/maven/maven/maven-metadata.xml`; Docker Hub publishes
  `maven:3.10-eclipse-temurin-25`), so `MAVEN_VERSION=3.9` is now a line behind; with no rule for Maven it is left
  to judgment again, not filed. JDK 27 (`eclipse-temurin:27-jdk`) is still the newest feature release over LTS 25.
  On 2026-11-29 (nightly scan) Docker Hub publishes `maven:4.0.0-*` and `maven:4-*` tags (updated 2026-11-24), while
  Maven Central's `org/apache/maven/maven/maven-metadata.xml` still names `4.0.0-rc-7` its release and has no
  `4.0.0/maven-4.0.0.pom` (404). So "Maven the newest non-rc release" should say whose release counts (Maven
  Central's, not an image tag). 3.10.2 is still the newest 3.10; JDK 25 and Node 26 (Lithium) are still the newest
  LTS, and Go 1.27 and Docker 29 are still current.
- **Every write into a tree the compiler owns goes through `fsroot`, checked by a rule** (2026-11-15, #754): #754 moved
  the 43 writes gosec's G703 taint analysis reaches onto `os.Root` (`pkg/internal/common/fsroot`, or a root the
  function opens), but G703 only follows paths it sees as tainted: many writes into the same output and staged-proto
  trees still go through a joined path (`header.ReplaceProtocHeader`, most template emitters' `os.WriteFile` under
  `config.OutputDir`), and a symlink there would redirect them the same way. A soundness rule refusing
  `os.WriteFile`/`MkdirAll`/`Rename`/`RemoveAll` under `pkg/internal/` and `pkg/fleet`/`pkg/runner`/`pkg/registry` outside
  `fsroot` (as #753 proposes for `filepath.Walk`) would cover them and keep the next one from being written the old way.
- **The security report's `new` keys on `file:line`, so an edit above a finding makes it new again** (2026-11-15,
  nightly scan; tacplus-dev/looper, Security checks): the build's report of 2026-11-15 marked 320 findings `new since
  the previous run`, 216 of them MEDIUM/LOW ones #585 already lists at a line a few above (every G306/G301/G304 of
  `pkg/internal/go/types/generator.go` moved up four lines; `rust/types/builder.go`, `typescript/types/generator.go`
  and `registry/registry.go` likewise), so each night that touches a generator re-files its backlog as new. Keying
  `new` on the finding's identity without its line (tool, rule, file, and the matched source text or a hash of the
  enclosing function, as gosec's `-track-suppressions`/SARIF fingerprints do) would leave `new` meaning new. Until
  then the scan compares the lists by hand; it also means `security-baseline.json`, once written, would go stale on
  every edit above a finding. A change in tacplus-dev/looper.
- **`tacplus registry` checks declared config slices against their registered fields** (2026-11-07, #352): since
  #352 a build whose registry is a lock refuses a `(spec.config_slice)` with no registered `TenantConfig` /
  `ProjectConfig` field, but the lock sync (`tacplus registry --proto-dir .`) scans only service and vservice
  declarations, so it reports a missing slice registration only at build time. Scanning the tree's own slices
  (`configSliceOwner`, today in `pkg/internal/proto`, out of `cmd/`'s reach) in the sync would name it with the
  service ids. A legacy per-repo registry's `tacplus registry` likewise never records slice fields: the build still
  assigns them (now in file order), into whichever registry.yaml the build reads (a merged or fetched build's is a
  temporary copy).
- **A listener seam on the generated Go GrpcServer, so Go tests keep the port they bind** (2026-11-15, #531 → #713):
  #531 fixed the reserve-then-rebind port race in five Rust cross-test fixtures (bind port 0, keep the listener,
  `serve_with_incoming`), and `scripts/cross_test_listener_test.go` now refuses the pattern in cross-test Rust. Two Go
  tests keep it: `cross-test/stream-expiry/testdata/stream_expiry_behavior_test.go` `freePort` and the generated
  `pkg/templates/go/chassis/grpcserver/keepalive_enforcement_test.go.tmpl` `keepaliveTestPort`, because the generated
  `GrpcServer.Listen` only binds the address its config names. The race there is across processes on a shared runner
  (parallel gates, #300; several runs per machine), not between parallel tests. Fix on a minor (a generated surface,
  `docs/VERSIONING.md`): `Listen` takes an optional bound `net.Listener` (or `New` an option), both tests use it, and
  the guard test grows a Go rule (`net.Listen("tcp", "...:0")` then `defer l.Close()` and `return ... Port`) over
  `cross-test/` and `pkg/templates/go/`.
- **Self-tests wait on state, not the clock, wherever the work fsyncs** (2026-11-07, #341): the durable accounting
  spool's Go and Java self-tests waited a fixed 1s (or slept 300ms) for fsync'd appends, and main went red when a
  loaded runner disk was slower. #341 fixed those two. Other hand-written fixture self-tests and generated
  `_test` templates that sleep or poll against an RPC-sized bound for disk work (redo log, append log, cursor and
  snapshot writes) have the same exposure. Audit them: wait on the observable state, with a generous hang bound
  separate from any timing assertion. A cheap way to find them is #341's reproduction: a 100ms sleep before each
  fsync in a scratch copy of the generated diskstore, then run the self-tests. Size the hang bound for a shared
  runner, not a quiet disk: on the looper host with several gate runs' fsync-heavy tests in flight (load average
  40-130, 2026-11-15), one `dsync` 4 KiB write took 0.2s to 3s on both the overlay `/tmp` and the ext4 `/builds`
  volume, so fifty fsync'd appends ran 8s to over 60s and a 60s bound failed 2 runs in 10; #341 uses 180s. The
  same pressure is behind #539, #721 and #723. A standing fix for all of them: run the fixtures' disk tests on a
  tmpfs (`TMPDIR`, which `t.TempDir` and `Files.createTempDirectory` honour), where fsync is a no-op and the
  self-tests test the code, not the host's disk queue.
  One instance left after #341 and #690 landed together (#804): the Rust durable twin,
  `cross-test/current-generation/testdata/rust/accounting_sink_durable.rs`, yields on its own `BOUND` of 10s for the
  same fsync'd appends (Go and Java now wait on a 180s progress bound), so it is the next to fail on that runner.
- **Return the Swift clients to grpc-swift's `withGRPCClient` once Swift 6.3.1 is every consumer's floor** (2026-11-15,
  #803): the generated Swift `C2DClient` and `C2SClient` run each call's `GRPCClient` on a plain `withThrowingTaskGroup`
  (run the connections, call, `beginGracefulShutdown`, wait) because `withGRPCClient` does the same on a
  `withThrowingDiscardingTaskGroup`, whose teardown on Swift toolchains before 6.3.1 (swiftlang/swift#75501, fixed by
  swiftlang/swift#87665) aborts the whole process with "freed pointer was not the last allocation" about once in four
  hundred teardowns. The lines 2.0–2.5 build with Swift 6.1.3, and a consumer's Xcode is what it is, so the
  workaround stays while any supported line or consumer runs an older toolchain; when 6.3.1 is the floor everywhere,
  the ten-line helper can go back to the one-call upstream form.
- **The looper's gates run on a Swift the main build image left behind** (2026-11-15, #803): main's `build` image
  carries Swift 6.4.2 (#255), but the runner the looper's gates run in has Swift 6.1.3, so a land's `c2d-server`
  swift leg compiles the generated package with a toolchain main no longer ships. It is what surfaced #803 (6.4.2
  has the runtime fix), which argues for keeping a 6.1-era toolchain in some gate while 2.0–2.5 are supported;
  but a gate on main should also build with main's image (`just gates-container`), or its verdict says nothing about
  what main's consumers get. A change in tacplus-dev/looper's runner image, or in which image the gates run in.
- **consumer-contract's swift legs fail on the linker's own warnings** (2026-11-15, #803): `cross-test/consumer-contract/run.sh
  --language swift --case c2s` on the looper's runner ends in `ERROR: warning/error output found in .../swift-build.log`
  after `Build complete!` with no `error:` line: the only warnings are `/usr/bin/ld: warning: ... has a LOAD segment with
  RWX permissions`, binutils ≥ 2.39 on SwiftPM's own plugin and manifest binaries, nothing generated. The check should
  look for the compiler's diagnostics (`error:`, `warning:` from swiftc on a generated source), not for any line with
  the word in it, or the leg says nothing on a runner with a recent binutils. It is not in `just gates`, so #803
  compile-checked the generated `C2SClient` by reading that log instead.
- **The generated clients' stream rotation leaves a quarter of a leg's lifetime, with no floor** (2026-11-17, #840):
  `StreamRotation.ClientSession.schedule` (Java; Go's `rotation.RotateAt` and Rust's `ROTATE_AT` alike) rotates a leg at 75% of
  what is left of its token, so the mint, the new leg's open and the cutover get the last quarter before the server
  ends the old leg at its `exp`. With 3-second tokens (exp in whole seconds: 2 to 3 s left) that is 0.5 to 0.75 s,
  and a loaded runner's Java bidi stream at 2 ms ticks missed it 6 times in 6 (`UNAUTHENTICATED, stream credential
  expired`). The quarter must also drain what is in flight: the old leg's `last` comes back behind every message
  queued on it, and a sender that outruns the runner (that test's, unpaced) queues seconds of them; with 6-second
  tokens alone it still missed 1 in 6. #840 gave the Java rotation test 6-second tokens and at most 100 ticks in
  flight (10 in 10 at the same load); at a load average of 100 on 8 CPUs (2026-11-18) that still missed twice, once
  on a cold JVM's opening leg and once on 100 ticks echoed at 20 a second, so it also warms the JVM with one
  throwaway rotated stream before the first test and keeps at most 10 ticks in flight (3 in 3). With real lifetimes (minutes) the quarter is ample; a floor on the time the
  rotation leaves before `exp` (when the lifetime allows) would make it hold for short-lived tokens too. Same shape
  as the member port's entry from #737.
- **Cut the Java AppendLog concurrency self-test's fsyncs too** (2026-11-15, #723): #723 cut the Go
  `TestAppendLogConcurrentAppendsStayWholeLines` from 8x50 to 8x4 appends (each an fsync under one lock: 42s of
  the Go diskstore package's 61s on an unloaded runner, all of go test's 10m on a load-200 one) and still fails
  every time without the lock. Java's `AppendLogTest.testConcurrentAppendsStayWholeAndComplete`
  (`pkg/templates/java/chassis/diskstore/AppendLogTest.java.tmpl`) does 4x200, twice Go's old count, with no
  timeout to hit but the same minutes spent on a loaded `current-generation` run.
- **Proto3 JSON for a Rust `Any`** (2026-11-18, #862): the `wkt` chassis crate writes a `google.protobuf.Any` as
  `{"@type", "value": [bytes]}` (prost-wkt-types' fallback, kept) because the generated Rust has no registry of
  message types; Go's protojson and Java's JsonFormat embed the packed message's fields. A generated registry (every
  message's type URL to its decoder and serde) would let `wkt::Any` write and read the proto3 form, so a
  `sys/errors.proto` `Error.details` reads the same in every language.
- **The other well-known types in Rust** (2026-11-18, #862): only `Any`, `Timestamp`, `Duration`, `Struct`, `Value`
  and `ListValue` map to `wkt::`; a user field of `google.protobuf.FieldMask`, `Empty` or a wrapper (`StringValue`,
  ...) falls to prost-types, which has no serde. Unverified whether the generated serde then compiles; if not, add
  them to `wkt` (wrappers are their inner value in JSON, `FieldMask` a comma-joined string).
- **chrono through rmcp** (2026-11-18, #862): with prost-wkt-types and the token chassis gone, a generated Rust
  service still locks chrono 0.4 (RUSTSEC-2026-0543) if it has MCP tools, i.e. any user-facing c2s rpc: rmcp,
  the MCP SDK the generated MCP dispatch is written against, requires chrono (to its latest, 3.11.0) and names
  `chrono::DateTime<Utc>` in its model, and enables schemars' `chrono04`. Nothing tacplus generates can drop it;
  rmcp would have to make chrono optional upstream (modelcontextprotocol/rust-sdk), or tacplus would carry its
  own MCP termination. Until then those services accept the advisory for that path; current-generation refuses
  chrono through anything else.
- **`expires_in` across languages** (2026-11-18, #862): Rust's `Token::expires_in()` and Python's `expires_in()` are
  zero once a token has expired; Go's `ExpiresIn()` and Java's `expiresIn()` go negative. One rule for all four.
- **The member port's refused rotation can overtake its session's clean end** (2026-11-18, #877): #877 found the
  generated stream rotation's clients (Go, Java, Rust) faulting a stream PERMISSION_DENIED when a rotation reached the
  server just after the handler returned (the session forgotten: "no such live session"), over the handler's own
  end, and made a refused rotation end the stream with its current leg instead. The member port (`memberport.go`
  `rotation refused` fault, `MemberPort.java`, Rust `session.rs`) has the same shape: a session whose both `fin`s
  have just closed it on the server, with a rotation on the way, ends in a reset instead of a clean close. Same
  fix: a refused rotation stops rotating and lets the current stream end (clean, or at its `exp`).
- **A timeout per gate from its measured wall time** (2026-11-19, #893): `scripts/gates.sh` stops any leg past
  `GATES_TIMEOUT` (one value for every leg, 5400 s by default), so a hung leg of a gate that takes two minutes
  still holds its slot for an hour and a half. The wall-time table each run prints gives each gate's usual time; a budget per
  gate (say three times its usual, beside its name in the justfile or gates.yaml) would stop a hung short gate in
  minutes.
- **Run `just consumer-build-typescript` in the gates** (2026-11-17, #839): `just consumer-build` is in no gate, so
  its TypeScript leg rotted on main unseen twice over: the client-only proto lost its MCP-6 description once
  descriptions were enforced, and the c2d case's generation log carried the generator's own w2sm WARN. #839 fixes
  both and the leg passes (some ten minutes, mostly npm and tsc). Its python leg waits on #665, its rust leg on
  #829 and its swift legs on the linker-warning entry above. Once each leg passes, adding it to `gates.yaml` is a
  cost decision.
- **The generated build-system's `wheel` has no floor** (2026-11-19, #309): both generated `pyproject.toml`s
  require `"wheel"` bare, which admits wheel 0.30 (GHSA-qwmp-2cf2-g9g6, HIGH, fixed 0.38.1). setuptools 70.1 and
  later build wheels without it, so on main (`setuptools>=84.1.0`) the entry can go; on the 3.8 release lines,
  `wheel>=0.38.1`.
- **`export_to` beyond `state_import`** (2026-11-26, #928, which built `export_to` for `state_import` and
  `state_imports`): two follow-ups the design left out. (1) `registry.json` / `codegen-config.json` carry neither
  `export` nor `export_to`, so a store built outside tacplus cannot enforce the list; one descriptive field on the
  state root would let it. (2) `export_to` does not govern the tenant-pinned TenantConfig reads (`tenant_pin.go`
  subscribes each config-slice owner to an exported root's TenantConfig collection with no `state_import`); generation
  refuses `export_to` on a topic root, so the event-C2S surface is closed off, but a TenantConfig collection on a
  restricted root stays readable by each slice owner. Either refuse that combination too, or intersect the pinned
  callers with the list.
- **The `images` gate rebuilds base and build cold on every run** (2026-11-21, #947): gates.yaml's `images` set
  (`just test && just images && just tacplus-script`) builds both images from scratch with `docker build`. A
  change to a base pin never got a verdict from tacplus-dev/build for #947: pipeline 3097248374 failed and 3097659078
  ran 10803 s, the requester's 3h wait, with the set at 30 minutes; #930's two pre-land builds of an images/ change
  got no verdict either. Neither log is readable by agents (404). #947 raised the set to 180 minutes (a wait of
  3h30m) and declares each `ARG` just before the `RUN` that uses it (`pkg/images`, TestDockerfilesDeclareArgsWhereUsed),
  so a pin bump rebuilds only its own layers onward, given a cache. The gate still has none: keeping the build
  runner's BuildKit cache between runs, or building the changed Dockerfile on top of the published base (cached
  from the registry, as images.yml does), would bring an images/ land back to minutes.
- **The versions generator code still names, outside `dependencies.yaml`** (2026-11-22, #949): `just floors`
  checks them where they are emitted, but they move only by a change to tacplus: the C# (`Google.Protobuf`,
  `Grpc.*`) and Swift (`swift-protobuf`, `grpc-swift-*`) defaults in `pkg/internal/{csharp,swift}/types/generator.go`,
  used when `dependencies.yaml` has no `csharp`/`swift` section; the Python `[build-system]` `setuptools` and the
  `dev` extra's `pytest`/`mypy` (`pkg/internal/python/types/{generator,pyproject}.go`); and the Rust chassis crates
  no inventory lists (`rand`, `sha2`, `hmac`, `ed25519-dalek`, `url`, `x509-parser`, `hyper-util`, ...). #949 raised
  the three that admitted advisories (setuptools 84.1.0, pytest 9.0.3, url 2.5.9). Declaring them in
  `dependencies.yaml` would make it the one place every floor moves, at the cost of every consumer's inventory
  growing those entries (a missing one fails generation, as for the crates #949 moved).
- **uv in the build image** (2026-11-22, #949): `just generated` locks the Python tree with `uv pip compile`, and the
  image has no uv, so `scripts/generated.sh` installs its pinned `UV_VERSION` into the work directory on each run.
  Installing it into the image's `/opt/venv` beside black and twine would drop that download.
- **Generated tenant-to-owner config push** (2026-11-20, #927; kernel#70): a tenant-scope `config_slice` declares
  `delivery: PUSH`, and tacplus generates three things. First, a sys contract `configpush.ConfigPush`: one bidi
  stream per (tenant, owner) that carries a snapshot, then versions. Each slice goes as its registered field number
  plus bytes, because the owner's proto is never in the tenant store's run. Second, a publisher in the tenant's
  Stratum that watches the slice's record and uses the record revision as the version. Third, the owner's receiver:
  it holds slices in memory only, fails closed until the first snapshot, accepts only a higher version, and accepts
  only the tenant's own `stratum` subject, which it checks through a tenant-registry hook the owner implements
  (kernel#69). The publisher reconnects and sends the snapshot again after a break or an owner restart. Why: the
  2026-11-19 addendum of roadmap `decisions/skipper-and-admiral-2026-11-01.md` decided that tenant config reaches
  the kernel by push, from tenant to system. Generating the contract keeps the kernel from setting a hand-written
  one that tacplus would then have to follow. Depends on #352 (registered slice field numbers). Open questions are
  on the issue: which Stratum record holds a slice, the version's source, whether the owner keeps a slice after its
  stream breaks, the slice's identity, and Java-first parity. Approved as designed (2026-11-26) and on ROADMAP.md.
  The first part has landed: the `delivery` annotation, its generation refusals and `sys/configpush.proto`. One
  finding from building it: the registry gives each service one `tenant_slice_field`, and the kernel keeps its
  durable `KernelTenantConfig` under it. So a pushed slice uses its owner's number in `configpush`, a contract
  separate from `TenantConfig`, and an owner declares at most one pushed slice. Two pushed slices per owner would
  need a second registered number (`--pushed-slice`, say). The owner's receiver is generated in Go, Java and
  Rust, and `cross-test/proto-tenantslice`'s tenancy owns a pushed slice (`TenancyTenantSettings`), whose receiver
  every language's tenancy build asserts and compiles. The publisher's engine is generated in Go, Java and
  Rust, and each language's self-test runs it against that language's generated receiver in process. A tenant-owned
  record store's ServiceManager holds the publisher, its owners every registered `tenant_slice_field` (the registry
  records no delivery, so the store cannot tell a pushed slice from a `TenantConfig` one: what it is fed it pushes),
  each on a connection to the owner's label with a token for it. Its feed is generated when the store opts in,
  `(spec.record_store).config_push`: the store's plane carries the sys record `configpush.TenantSliceRecord
  {slice_field, value}` on its S2S half, and its ServiceManager watches it and pushes each acked write at its
  revision (an opt-in, because a record type on a plane adds handler methods every store must implement). The gate
  `cross-test/config-push` runs a store's generated publisher and feed against an owner's generated receiver over
  TCP. The two are generated apart, from one fleet (`cross-test/proto-configpush`), and run in Go. Still open: the
  same leg across languages (a Java or Rust store against an owner in another language), and with both
  ServiceManagers run whole against a fake kernel's tokens and service health. The gate's opener and token are its
  own, since a ServiceManager cannot run without a kernel.
- **Rebuild the build images when an upstream stage image moves** (2026-11-20, #901): `docker:29-cli` moved to
  29.10.0 (go1.27.4, fixing CVE-2026-97054) on 2026-11-16 22:07Z. Every `build:*` had been built that morning, so the
  nightly sweep failed for days on a fix that was already published. `build:latest` is rebuilt only when its files
  change, and each `build:X.Y` only by the weekly line rebuild or a patch tag. The Images workflow could record
  the digest of each floating `FROM` it copies a binary from (`docker:29-cli`, `golang:1.27-trixie`) and rebuild
  `build` when one moves. Another option: the nightly sweep dispatches a rebuild when a finding is `fixed` upstream.
  Since #966 (2026-11-23) each `build:X.Y` is rebuilt the night after an upstream image it starts from is updated
  (`scripts/images-line-stale.sh`); `build:latest` on main still waits for a change or the weekly run.
- **A line's dated tag is immutable only by the nightly check** (2026-11-23, #966): `scripts/images-line-stale.sh`
  skips a line whose `build:<yyyymmdd>-<sha7>` exists, but a release branch's own images.yml (which a line rebuild
  runs) re-pushes the tag on a second dispatch of the same commit the same day (a manual dispatch, then the
  nightly). Proposed: build-manifest refuses an existing dated tag on a line rebuild, as it refuses an existing
  `X.Y.Z`, shipped with the line's next minor (no backport: rule of the issue flow).
- **W2S clients honour the gateway's carried gRPC code** (2026-11-26, #988, from #953): the Go, Python, Rust and
  Java W2S clients take a failed call's message from the body's `error` but its code from the HTTP status alone, so
  a FAILED_PRECONDITION the gateway answers as 500 (with `grpc-status` and the body's `code`, gateway#2) arrives as
  UNKNOWN. TypeScript's `w2sResponseCode` already reads the header, then the body's `code`, then the HTTP mapping.
  Proposed: the same order in the four. Swift and C# carry no gRPC code at all (the HTTP status and raw body).

- **A Rust client stream's open stamps a tenant's own tid too** (2026-11-18, #258): the generated S2S client of a
  tenant's own service fills an empty route field with its own `tid` claim on unary, server-streaming and bidi calls
  (`tenant_route::caller_route_tenant`), but a Rust client-streaming open is not async, so it cannot read the token
  first: it still refuses an empty `tenant` (`INVALID_ARGUMENT`) and checks the token only in the stream's task.
  An async open (or one taking the token) would make the three languages agree; Go and Java stamp at open.
- **The typed clients stamp the route field before validating the request** (2026-11-18, #258): Go, Java and Rust
  validate the request (`(spec.assert_required)` and friends) before the route check stamps an empty route field
  with the caller's own tid, so a route field the proto marks required is refused as missing before it is stamped.
  No contract marks its route field required today; swapping the two (stamp, then validate) removes the trap.
- **Publish a main build's binaries** (2026-12-01, #1154): a main pin (`tacplus: main`, `commit:`) publishes no
  binary, so the build image's launcher and `tacplus upgrade --version main` build the commit from source (git, Go,
  protoc, protoc-gen-go), a minute or so once per commit and cache, and out of reach of a Mac without those tools.
  The branch release of main (tacplus-dev/looper#252) could publish the binaries per platform with a
  `checksums.txt` for each green main build, as release.yml does for a tag. The launcher would then verify and
  download them as it does a release's, and keep building from source only where none was published.
- **The relock of tacplus's own build.lock onto main's image** (2026-12-01, #1154): a main pin's build image is
  tacplus's `build.lock` at the pinned commit. Today that is the 2.8.0 release image, whose launcher refuses `tacplus: main`.
  Until `build.lock` names an image built from main after #1154 (images.yml pushes one, `build:<yyyymmdd>-<sha7>`,
  when `images/tacplus.sh` changes), a main pin builds nowhere. The looper's relock moves `build.lock` to its line's
  newest dated build and cannot place a main-built one (no release branch holds its commit). Once tacplus itself
  follows main, `build.lock` should follow main's newest image (tacplus-dev/looper#344).
- **`tacplus fleet box --platform`, and the box refusing a gateway of another platform** (2026-11-30, #1052):
  `fleet gateway --platform linux/arm64` builds an arm64 fleet's gateway from an amd64 host, but `fleet box`
  still builds `linux/<this machine's arch>` (`pkg/fleet/box.go`) over the gateway image, so an arm64 box fleet
  boxed on amd64 gets an amd64 box over an arm64 gateway. The same flag there, and a box that refuses a lock whose
  `gateway.platform` is not its own, would close it.
- **Prove the cross-built gateway binary on the real gateway** (2026-11-30, #1052): `fleet gateway` for another
  platform builds the gateway with `cargo zigbuild --target <arch>-unknown-linux-musl` (the build image's Rust
  targets; a static binary runs on the Debian base). The gateway's lock carries `aws-lc-sys` and `ring`, whose C
  builds under zig are untested here: the looper's container cannot build the gateway at all (more than 4 GB per
  rustc, fleet-seatrials#73). fleet-seatrials#73's first arm64 build is that proof; if musl fails, the alternative
  is `aarch64-unknown-linux-gnu` (and `x86_64-…-gnu`) in the build image, through `cargo zigbuild` with a glibc
  version.
- **A release line's build.lock follows its own line, never main's** (2026-12-02, #1065): #1033's relock of main
  (`build:20261128-336b3fa`, "the 2.6 line's newest build", main's line then) was cherry-picked onto release/2.7 and
  release/2.8. Both lines then ran their gates and release verify in a 2.6 image whose OpenJML is under `/root`, and
  release/2.7's release build went red (#1065; relocked by #1196 and #1197). Proposed: a backport of a relock commit
  re-resolves the pin to the target line's newest build instead of copying main's digest, and `scripts/build_lock_test.go`
  checks on a release branch that the pinned tag is that line's (`X.Y.Z` of the branch's `X.Y`, or a nightly
  `<date>-<sha>` built from that branch).
- **The generated Rust chassis moves from ring to aws-lc-rs** (2026-12-06): rustls 0.23.48 marks
  `rustls::crypto::ring::default_provider()` `#[deprecated(note = "no support for post-quantum algorithms")]`, and
  every fresh lock takes it, so the Rust cross-tests' zero-warning check failed. The ring provider cannot be rebuilt
  from rustls' public parts (its secure-random/key-provider and signature-algorithm table are private), so the six
  generated call sites and the memberport test support keep ring under a `#[allow(deprecated)]` on the statement or
  function, pointing here. The ring provider itself is unchanged and supported; it lacks only post-quantum key
  exchange (X25519MLKEM768), which the fleet does not use today. Moving means: `rustls` in
  `pkg/internal/rust/types/cargo.go` takes `aws_lc_rs` (or `aws-lc-rs`, `prefer-post-quantum`) instead of `ring`,
  `tokio-rustls` likewise, tonic's and reqwest's TLS features follow so one provider is compiled, and the call sites
  use `rustls::crypto::aws_lc_rs::default_provider()`; the generated code's own `ring` uses (signing, digests) are a
  separate choice. Build implications: aws-lc-sys compiles C (cmake, a C compiler, and NASM or the `prebuilt-nasm`
  feature on x86_64) for every service: slower cold builds, the base image already has cmake and build-essential, but
  the linux/arm64 cross builds on Cloud Build and the fleet builder's `cargo zigbuild` client recipe (#195) must be
  shown to build and link aws-lc-sys (zig as the C compiler and linker), and a FIPS build would be a further step.
  Who decides: Jody (a backend and build-toolchain change for every generated Rust service), then one change of the
  pins, templates and images with the arm64 and zigbuild legs proven; until then a later rustls that removes the ring
  provider's `default_provider` would force the decision.
## Promoted / declined
- **An in-process byte session on the member port** (2026-12-02, #1222, tacplus-dev/kernel#42): promoted 2026-12-02,
  tacplus-dev/roadmap ROADMAP.md's line for #1222 (Jody: "We can allow kernel to do that"; kernel's Raft on the member
  port is 3.0's). Built by #1222, not as proposed on the certificate: kernel, and only kernel (the certificate
  authority), declares `(spec.member_port)` without `auto_tls` and supplies its own serving certificate to the
  member port it constructs; it does not construct one outside that declaration, and every other service without
  `auto_tls` is still refused. The in-process form (`listen(addr, SessionHandler)`, `open(remote)`, `ByteSession`)
  is in Java, Go and Rust at once, over the session code the loopback forms use.
- **Rust enum normalization reaches every field of an enum-bearing type** (2026-12-01, #1059): promoted 2026-12-01,
  Jody relabelled #1059 a bug (a bug needs no ROADMAP line). Built by #1059 with the memoized predicate: every
  message field whose type reaches an enum or alias gets its normalizer, recursive ones included. Release note:
  `*_to_api_json` now writes those fields' enums as strings, as the same enum elsewhere.
- **`looper.yaml`, tacplus's looper/builder VM spec** (2026-11-26, #968): promoted 2026-11-26, ROADMAP.md's line for
  #968 (hub, Jody's approval). Built by #968 at `c4a-standard-8`, what the VM runs on today (#976, #977, #979), not
  the issue's `c4a-standard-32`, with `/looper.yaml` in `docs`' paths in `gates.yaml`. Its key names (`machine`, as
  the issue; the approval wrote `machine_type`) and whether `vm:` or `LOOPER_VM_REPOS` switches the kicker are
  tacplus-dev/looper#240's and #241's to settle: a change there is a change to this file.
- **fleet build locks a service at a main release** (2026-11-26, #981): promoted 2026-11-26, ROADMAP.md's line for
  #981 (Jody's standing agreement, hub: "approved as designed"). Built by #981 on main, with #950's `images: source`
  forward-ported first (it was on `release/2.6` only): `releases.yaml` beside `fleet.yaml`, `pinned: true` lock
  entries at `main-<12 hex>`, `--check` and `fleet gateway` following them. Main only (a feature ships in the next
  minor, no backport): fleet-seatrials gets it with v2.7.0, not a v2.6.x.
- **A floor check over every version tacplus emits, and template manifests that take versions from one place**
  (2026-11-06, #338) and **`just generated`: a resolved Python lock, and the C# and Swift trees** (2026-11-18, #854):
  promoted 2026-11-22, ROADMAP.md's line for #949 (Jody's standing authority, hub). Built by #949: `just floors`,
  the soundness rule on chassis manifests, and the three locks.
- **`just generated <dir>`: tacplus's security checks scan its generated output** (2026-11-09, #376): promoted
  2026-11-09, ROADMAP.md's line for #376 (Jody, hub). Built by #376.
- **Member port onto gRPC with make-before-break session rotation (Java)** (2026-11-06, #321): promoted 2026-11-05,
  ROADMAP.md's line for #321 (Jody, #259's split).
- **ROADMAP lines for #259's split** (2026-11-05, #259): promoted 2026-11-05, ROADMAP.md's lines for #321, #322 and
  #323 (Jody, #259's split). Built by #321, #322 and #323; tacplus-dev/gateway#26 is closed.
- **flock: what the element purge leaves** (2026-12-11, #1260): `FlockPurge<T><Path>` erases a removed element's key
  and payloads from `flock_meta` and keeps only the keyless dots of its ops (`FieldOps.purged`), which only grow (no
  compaction, as for set ops above). An add of the purged key made by a copy that never held any of its ops (or after
  the purge) is a fresh element: nothing keyed is kept to refuse it, so the caller refuses it (kernel: a marked
  entry) and purges again. A copy on an older tacplus drops `purged` when it merges, so the purge is for fleets whose
  copies all run it. Whether a fresh add after the purge should instead be refused needs Jody's decision.
