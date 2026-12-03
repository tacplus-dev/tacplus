# Roadmap: tacplus

Owned by Jody; changed only by an agent at Jody's request. Loopers propose in PROPOSALS.md.

## Now
tacplus compiles annotated proto definitions into complete services (Go, Rust, Java) and clients (TypeScript, Python, Swift, C#).
Latest release: v2.4.1 (2026-10-27). 2.4 is the line with the global registry and the version floor (#161).
Release lines with branches: 2.0 through 2.4.

## Next
- The security floor reads the versions tacplus hands its consumers: every generated manifest's floor checked against OSV by a `just floors` gate, and resolved locks for the generated Python, C# and Swift trees (#949). Hub, on Jody's standing authority, 2026-11-22 (`tacplus-dev/roadmap:suggestions/2026-11-22-the-security-floor-reads-the-versions-tacplus-hands-its-consumers-every-generated-manifest-s-floor-checked-against-osv-and-a-resolved-lock-for-the-generated-python-c-and-swift-trees.md`).
- The LLM rule as a generated build gate: an agent's advisor module gets no state client and no token handle (#909). Hub, at Jody's request (Skipper/Admiral huddles), 2026-11-19.
- Product layer: `/products/<name>` between `/system` and the tenants; tenant → product and product → `/system` only; tenant data there only as a custodian keyed by the token's tid; design first (#475) (Jody, 2026-11-08)
- Formal verification out of the gates: nightly (and on release tags), not per land (#275) (Jody, 2026-11-02)
- Redact for any type: annotated sensitive fields, deterministic generated Redact<T>, Secrets redacted by construction, a gate for unannotated sensitive-looking fields; the uni-config's redacted view for LLM review (#274) (Jody, 2026-11-01)
- Accounting: typed outcome (permitted/denied/failed) and typed metrics (e.g. records returned), no data ever (f (#273) (Jody, 2026-11-01)
- Event trace revisited: owner-bound trace sessions, generated propagation, ephemeral never-recorded events, WatchTrace; the fleet CLI with trace start / --trace (#265) (Jody, 2026-11-01)
- Chassis reads config, not env: token file and audience and config path from config; the ge (#262) (Jody, 2026-11-01)
- Sign-in config in proto: providers, tenant OIDC IdP and domains, join mode, durations (#224)
- Release v2.6.0 (build image #193, record-plane tenant routing #207) once #207 closes (#213)
- Generated member port: Hazelcast member traffic over server TLS plus framed bearer tokens, no mTLS (#212); moves onto gRPC with #259
- macOS build image per release line (`macos-build:X.Y`, pinned like `build:X.Y`: Rust, Go, just, protoc, tacplus), built on the Mac runner, for #195's darwin builds (#261) (Jody, 2026-10-31)
- Long-lived streams survive token expiry by make-before-break rotation: acquire token, open, send, acquire new token, open new stream, cut over, close old; the member port moves onto gRPC (#259, before #236/#237) (Jody, 2026-10-31)
- Release v2.5.0 (routing #170, records #163) once #163 closes (#198)
- Kitchensink: formal verification and fuzzing once per release on a covering proto set; coverage check in every service build; no harnesses in services (#196, after #193)
- Move CI, images, releases and nightlies from GitHub Actions to the GitLab build pipeline (#194, after looper#17)
- No tacplus image: `build:X.Y` per line with a `tacplus` script that fetches and verifies the newest binary; verify (Kani, JBMC) and fuzzing run there; Go not formally verified (#193)
- Fetch layer: authenticate GitHub clones with GH_TOKEN, only to github.com (#191)
- Images: bump moby/go-archive to 0.3.0 (CVE-2026-17106) and patch the release lines (#190)
- Generated Rust chassis: rsa and crypto-bigint advisories (#186)
- Fleets pin services by release line (MAJOR.MINOR to latest patch), not commit (#180)
- JWK verification: infer a missing alg from the token within the key's family (#179)
- Route tenant-owned RPCs by a declared target-tenant field (#170)
- Records: generated write surface, entry/map locks, durability levels, Watch, for 2.5 (#163) (needs Jody's decision)
- diskstore archive: public wiring helper for hand-opened RedoLogs (#145): the archive is in Java, Go and Rust, Jody's 2026-10-26 condition. Hub, on its recommendation (tp-act-on-recommendations), 2026-11-28.
- Make the three well-known platform names proto-declared instead of baked into the generator (#1) (needs Jody's decision)
- **Parallel gates:** run independent gates and cross-test legs concurrently, bounded by the machine, with a deterministic verdict; lands go from hours to under one (#300). Agent, at Jody's request, 2026-11-03 ("I just want stuff to go faster … much of this can be done in parallel").
- Build image: rootless BuildKit for image builds inside the container, shared build caches, cold and warm identical (#315). Agent, at Jody's request, 2026-11-03 (`tacplus-dev/roadmap:decisions/looper-job-per-issue-2026-11-03.md`).
- Member port onto gRPC: a bidi byte stream with make-before-break session rotation, Java (#321). Agent, at Jody's request, 2026-11-05 (#259's split, approved).
- Generated S2S streams survive token expiry by make-before-break rotation in Go, Java and Rust: the additive Rotating sibling service (#322). Agent, at Jody's request, 2026-11-05 (#259's split).
- Make-before-break rotation for the client-only targets and C2S through the gateway (#323). Agent, at Jody's request, 2026-11-05 (#259's split).
- trace_id in 2.7: field 200 on every sys wire message, additive traced helper forms (#327). Agent, at Jody's request, 2026-11-06.
-  (#266). Agent, at Jody's request, 2026-11-06.
-  (#257). Agent, at Jody's request, 2026-11-06.
- Security floor: a `generated` recipe, so tacplus's security checks scan its generated output (the kitchensink) once, at the source (#376; looper#108). Agent, at Jody's request, 2026-11-08 (hub triage under Jody's delegation).
- current-generation runs a chassis self-test once per gate when its rendered source is identical across fixtures (content hash), so full gates fit under 45 min (#843). Hub, at Jody's request (tacplus speed is the top priority), 2026-11-17.
- Generated Rust without chrono: a chrono-free well-known-types crate in place of prost-wkt-types and `Token::expires_in` on a std type, in the next minor/major per docs/VERSIONING.md (#862; split from #855). Hub, on its recommendation (tp-act-on-recommendations), 2026-11-18.
- Gates a change can afford: per-language gate sets for `pkg/**`, failing closed (#976), and `current-generation` sharded so a full gate run is under 15 minutes on 8 CPUs (#977). Hub, at Jody's request, 2026-11-25 (`tacplus-dev/roadmap:decisions/agentic-dev-flow-2026-11-25.md`, approved after a panel review).
- current-generation's shards share one Rust target directory with sccache, and rust/base is lighter, so a full gate run is under 15 minutes on 8 CPUs (#979; follows #977). Hub, on its recommendation (tp-act-on-recommendations), 2026-11-26.
- Generated tenant-to-owner config push: a tenant config_slice with push delivery (#927; tacplus-dev/kernel#70). Hub, on its recommendation with Jody's standing agreement (tp-act-on-recommendations), 2026-11-26.
- State export allow-list: an exported service_state root names the services allowed to import it (#928; tacplus-dev/kernel#71). Hub, on its recommendation with Jody's standing agreement (tp-act-on-recommendations), 2026-11-26.
- TypeScript W2S client: W2SError carries the error body's message (#953). Hub, on its recommendation with Jody's standing agreement (tp-act-on-recommendations), 2026-11-26.
- fleet build locks a service at a main release: a given commit and its image by digest (#981; tacplus-dev/fleet-seatrials#82). Hub, on its recommendation with Jody's standing agreement (tp-act-on-recommendations), 2026-11-26.
- looper.yaml: tacplus's looper/builder VM spec, at the size that runs today (#968; tacplus-dev/looper#240). Hub, on its recommendation with Jody's standing agreement (tp-act-on-recommendations), 2026-11-26.
- Release tacplus v2.8.0, the generated tenant-to-owner config push, once #830's amd64 build image works (#1019; tacplus-dev/kernel#70). Hub, on its recommendation (tp-act-on-recommendations), 2026-11-28.
- Fleet build `box: true`: a service's run facts from a `box:` section of its own tacplus.yaml, fleetbox pinned by digest in dependencies.yaml, and `fleet build` writing the manifest and box lock while `tacplus fleet box --push` builds and pushes the image (#951). Hub, on its recommendation (tp-act-on-recommendations), 2026-11-28.
- Fleet build: a service declares fleet_built (it handles the fleet's types) or runs its released image as is; fleet.lock records which and why; USER.md table (#1038; Jody, 2026-11-29).
- Publish images to Google Artifact Registry through WIF, with no tokens ([#223](https://github.com/tacplus-dev/tacplus/issues/223)). Jody, 2026-12-01: "Yes approve" (Google's native services for everything except Rust).
- Release cycle: a consumer pins a tacplus main build by digest and relocks automatically ([#1154](https://github.com/tacplus-dev/tacplus/issues/1154)). Jody, 2026-12-01 (roadmap decisions/release-cycle-2026-12-01.md).
- Chassis pod identity and advertised host from config, not POD_NAME/HOSTNAME/SERVICE_ADVERTISE_HOST env (uni-config, operator#17) ([#1061](https://github.com/tacplus-dev/tacplus/issues/1061)). Part of operator#17 (the uni-config defines a deployment entirely), approved and in the first release's scope; hub, 2026-12-01, under Jody's "I think we need all of this. And we should do it in parallel".
- Inherited (looper#264): fleet gateway: --platform, to build a linux/arm64 gateway from an amd64 host (fleet-seatrials#73) (#1052), the other half of tacplus-dev/fleet-seatrials#73, which a ROADMAP.md links and Jody approved; its approval came with it. The looper, 2026-11-30.
- Inherited (looper#264): Generated budget lanes in the owning service: declared lanes and limits, metered around its llmproxy calls (llmproxy#1's other half) (#1228), the other half of tacplus-dev/llmproxy#1, which is approved; its approval came with it (looper#342). The looper, 2026-12-02.

## Later
- Generated S2S clients to a peer service in another cluster or deployment (#204): parked (Jody, 2026-11-06). Cross-deployment work is a future item and needs a deeper huddle with Jody before any design or build. (Was: redo site-to-site, redo#1 option A, 2026-10-28; flock gossip.)
- flock state: `(spec.service_state)` labelled `flock`, field merge rules, generated merge, duplicate detection and deletion marks; first user the people table (people#1); kernel stays in-cluster, flock spans clusters (#206; tacplus-dev/roadmap:items/flock-design-2026-10-28.md; no hurry)
- Fleet builder gathers service webapp pieces and clients, builds the merged webapp and the fleet's gateway (#195, after #180; contract needs Jody's OK)
- Split the build image by language (build-go, build-rust, build-java, …), each with its toolchain and verifier (tacplus-dev/roadmap:decisions/tacplus-images-2026-10-27.md)
- Retire the linked claim from the generated namespace backstop (#171), blocked on #170 and tacplus-dev/kernel#4
- diskstore archive: stable member id across restarts (#143), blocked on #163
- diskstore archive: retention of old segments and checkpoints (#144), blocked on #163
- **Known-bad secret values:** extend the required-secret check (#274) with a list of known-bad values beyond its fixed placeholders. Agent, at Jody's request, 2026-11-02: "looks random is better then no check at all. we could expand this later to check for known bad values".

## Not doing
- Nothing recorded yet.
