# tacplus User Guide

Reference for developers using tacplus to build services — writing proto files, configuring `tacplus.yaml`, and understanding what gets generated. For the conceptual model, see [THEORY.md](THEORY.md). For generated API contracts, see [API.md](API.md). For working on the tacplus compiler itself, see [DEVELOPMENT.md](DEVELOPMENT.md).

---

## Table of Contents

1. [Patterns for Service Implementers](#patterns-for-service-implementers)
2. [tacplus.yaml Reference](#tacplusyaml-reference)
3. [Service Registry](#service-registry)
4. [CLI Commands](#cli-commands)
5. [Annotation Reference](#annotation-reference)
6. [Conditional Requirements](#conditional-requirements)
7. [Redact for Any Type](#redact-for-any-type)
8. [Formal Verification Annotations](#formal-verification-annotations)
9. [REST Method Control](#rest-method-control)
10. [Governed RPC Verbs](#governed-rpc-verbs)
11. [Tags](#tags)
12. [State System](#state-system)
13. [Auth System](#auth-system)
14. [Record / Event / Store / Projection Annotations](#record--event--store--projection-annotations)
15. [registry.json and the Semantic IR](#registryjson-and-the-semantic-ir)
16. [Generated Libraries](#generated-libraries)
17. [Service Lifecycle](#service-lifecycle)
18. [An LLM Advisor: The LLM Rule](#an-llm-advisor-the-llm-rule)
19. [Distributed Tracing](#distributed-tracing)
20. [Well-Known Names (Conventions)](#well-known-names-conventions)

---

## Patterns for Service Implementers

See [API.md](API.md) for generated API contracts and [DEVELOPMENT.md](DEVELOPMENT.md#compiler-development-patterns) for compiler-side pattern rules. Code examples for each pattern are below.

### Use the Generated Service Manager

```go
// Correct: create the generated manager, then run your handler
func main() {
    sm, err := s2sm.New()
    if err != nil {
        log.Fatal(err)
    }
    if err := sm.Run(internal.NewHandler()); err != nil {
        log.Fatal(err)
    }
}

// Wrong: manually wiring gRPC servers, TLS, auth interceptors
lis, _ := net.Listen("tcp", addr)
grpc.NewServer(grpc.Creds(...), grpc.UnaryInterceptor(...))
```

### Use Generated gRPC Wrappers

```go
// Correct: implement the generated Handler interface and run the manager —
// the generated wrappers dispatch transport/auth/validation to your handler.
sm.Run(&myServiceImpl{sm: sm}) // myServiceImpl implements the generated Handler

// Wrong: manually implementing grpc.ServiceDesc, calling grpc.Dial directly
```

### Use Generated Clients and State Accessors

```go
// Correct: reach downstream service clients and state through the manager.
api := sm.Grpc().Clients().Other().OtherApiClient() // typed downstream client
sc := sm.StateClients()                             // typed access to state boundaries

// Wrong: dialing the service/state gRPC address and calling raw RPCs
```

### Use Generated Serializers and Deserializers

```go
// Correct: use the generated helper
config, err := mypkg.ConfigFromBytes(data)
bytes, err := mypkg.ConfigToJSON(config)

// Wrong: json.Unmarshal(&config, data) — bypasses aliases, defaults, error typing
```

Rust reads and writes YAML (the model's `_to_yaml`/`_from_yaml`/`_from_bytes`,
`GrpcServerConfig::from_yaml_str`) with `serde-saphyr`, which a Rust
`dependencies.yaml` must pin (the fixtures pin 2.1.1); `serde_yaml` is no longer used
(#320). YAML is read as YAML 1.2 Core: only `true`/`false` are booleans, so an
unquoted `yes` or `on` is a string. A duplicate key, a non-finite float
(`.inf`, `.nan`) and nesting deeper than 64 are refused. The model writes
strings that need quotes in double quotes, and also quotes a string a YAML 1.1
reader would take for a bool or a number (`"yes"`, `"n"`).

### Use Generated Validation

```go
// Correct: validation helpers are package-level functions, not methods
if err := mypkg.ValidateFooRequest(req); err != nil {
    return nil, err
}

// Wrong: manual string length checks, regex matching, etc. for annotated fields
```

### Hand-Written Code Is Allowed Exactly Here

```go
// internal/handler.go — the ONLY hand-written file: implement the generated
// Handler interface, then run the manager.
func NewHandler(ctx context.Context, sm *s2sm.ServiceManager) error {
    return sm.Run(&myServiceImpl{sm: sm})
}
```

Service implementations (`myServiceImpl`) contain business logic. Everything else — transport, auth, state, serialization, health — is generated.

---

## tacplus.yaml Reference

`tacplus.yaml` is the project-local generation config. It should declare only facts that cannot logically be defined in proto: the target language, generated package/module name, output location, proto source, config composition, and which client transport surfaces this package emits. Service shape belongs in proto annotations: service categories, auth policy, state imports/exports, gRPC client dependencies, REST routes, and store/state behavior are all derived from annotated proto definitions.

Only `language` and `output-dir` are required. `pkg` is commonly set explicitly, but may be derived from the host project when omitted.

### Top-Level Fields

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `language` | string | Yes | Full-service targets: `go`, `rust`, `java`. Full-client targets: `python`, `typescript`. Lite client targets: `swift`, `csharp`. |
| `output-dir` | string | Yes | Output subdirectory relative to project dir |
| `pkg` | string | No | Canonical package name (Java-style reverse DNS, e.g. `com.example.myservice`). Each segment must be a valid identifier (letters, digits, underscores — no hyphens). Converted to native format per language (see table below). |
| `kind` | string | No | What this project is: `service` (hosts a surface, has a registry identity; a fleet runs it), `client` (calls services, hosts nothing: a CLI, daemon or app), `library` (contracts only: protos other projects build against). A statement of intent the generator and the fleet build can check against the protos. Unset means not stated. |
| `depends` | list | No | Services this one calls, by registry name: `llmproxy` (its contract repo's default branch, at its head when the build runs), `weather@1.2` (MAJOR.MINOR, the latest patch; never a patch pin) or `kernel@main` (the dependency's main, at the commit `tacplus.lock` locks; [Following a dependency's main](#following-a-dependencys-main)). Each is resolved through the global registry named by `global:` in `proto/registry.yaml` to the repo that declares it, fetched at that version, and merged into this generation, so the `(spec.grpc_s2s_client)` declared in proto has a proto to generate from. A dependency's own `depends` are followed too, each name once; a name this project's own proto declares is never fetched, so a dependency that depends back on this project sees this checkout's proto, not the published one. Fetched with the same credentials as `src` (below). |
| `advisor` | mapping | No | Where this service's LLM advisor lives: `advisor: {path: advisor}`, a directory of this repo (relative, without `..`, not the root, outside `output-dir`). tacplus generates the advisor's model port, the core's adapter over the `llmproxy` S2S client and the build gate that fails the build when the advisor's unit depends on anything else of the service, and marks the service `advisor: true` in `registry.json`. Needs `llmproxy` in `depends`. Refused on `kind: client` and `kind: library`. Rust, Go and Java; in Java the path is a package directory of the service's sources, `src/main/java/<package>`. See [An LLM Advisor](#an-llm-advisor-the-llm-rule). |
| `contribute` | mapping | No | What a `kind: service` project contributes to its fleet's gateway: a `webapp` module (`dir`, `title`) and `clients`, each by one fixed recipe key (`rust:`, `go:`, `swift:`, `dotnet:`). Refused on any other kind. See [Contributing to the gateway](#contributing-to-the-gateway). |
| `box` | mapping | No | How a `kind: service` project runs in its fleet's box (fleetbox): what it copies from its image (`copy`), its `binary`, `args`, `env`, `ports`, `readiness`, `config` and `stop_timeout_seconds`. Required of every service of a fleet with `box: true`. Refused on any other kind. See [The fleet's box](#the-fleets-box). |
| `tacplus` | string | No | Minimum tacplus `MAJOR.MINOR` this project needs, e.g. `"2.2"`. A floor, not a pin: MAJOR must match and the running MINOR must be at least this. A patch component is rejected: the exact release a build runs is pinned in [`tacplus.lock`](#tacpluslock-the-pinned-release), not here. Unset means no floor. An unstamped local build (`0.0.0`) cannot satisfy a floor. |
| `header` | string | No | Free-form text stamped as a comment at the top of every generated file, e.g. a copyright line and an `SPDX-License-Identifier:` line. Its first line is the author of generated package manifests; its SPDX expression is the `license` of every generated Rust crate, which also declares `publish = false`, so `cargo-deny check licenses` passes them. Unset: no copyright line, and the Rust crates declare no license. |

#### Package Name Conversion

Given a canonical `pkg` (e.g. `com.example.myservice`) and `output-dir` name
(default `model`), the native package/module/crate name is derived per language:

| Language | Rule | Example (`com.example.myservice`, output `model`) |
|----------|------|---------------------------------------------------|
| java | `pkg.output` | `com.example.myservice.model` |
| go | reverse TLD to host, `/`-join rest, append output | `example.com/myservice/model` |
| rust | last segment + `-` + output | `myservice-model` |
| typescript | last segment + `-` + output | `myservice-model` |
| python | last segment + `_` + output | `myservice_model` |
| swift | PascalCase(last segment) + PascalCase(output) | `MyserviceModel` |
| csharp | PascalCase(last segment) + PascalCase(output) | `MyserviceModel` |

Swift and C# use the same PascalCase folding: segments split on `-`, `_`, and
`.` are title-cased and concatenated. This means distinct canonical packages
that differ only in segments before the last (e.g. `com.a.identity` vs
`com.b.identity`) produce **the same** native name for rust/ts/python/swift/csharp.
Proto package names must be globally unique; choose last segments that are
unique across the system to avoid collisions in these languages.
| `src` | string | No | Primary proto source — local path or git URL. No default — must be supplied via `--src` or `tacplus.yaml`. In a GitLab CI job an `https://` URL on `CI_SERVER_HOST` is fetched with `CI_JOB_TOKEN`; an `https://github.com/` URL is fetched with `GH_TOKEN` (else `GITHUB_TOKEN`, as GitHub Actions sets it), which is how `depends` reach a private registry or contract on GitHub; no other host, and nothing over `http://`, receives a credential. |
| `layer` | string | No | Layer name of `src` (e.g. `app`). Carried as `source` on every `registry.json` service and entitlement grant whose package comes from that tree. Not derived from the path, so a local checkout and a git URL label the same tree the same way. |
| `sources` | list | No | Additional proto sources merged with `src` into one generation (e.g. a shared base plus a reusable service's protos). Each entry is a path/URL string, or a `{src: <path/URL>, layer: <name>}` mapping to name its layer. All sources form one proto tree; a file at the same path in two sources must be byte-identical (deduplicated; the first source listed keeps the file's layer) or it is a hard error, and `dependencies.yaml` is merged across sources (conflicting pins error). A source is read only inside itself: a symlink in it that resolves outside the source (or is absolute) fails the merge with an error naming it; a relative symlink to a file inside the same source merges. Repeatable `--src` on the CLI overrides `src`+`sources` and its sources carry no layer. |
| `import` | string | No | Path to base config to import (resolved relative to this file) |

### Client Transport Surfaces

Client transport surfaces are a function of the proto graph, not YAML config.
Tacplus generates the surface for a declared client dependency; there is **no**
`clients.*.enabled` switch (it is obsolete and rejected — see the note below).

Proto declares the dependency:

- `option (spec.grpc_c2s_client) = {service: "pkg.Service"};` → a C2S
  (native gRPC) client manager (`c2sm`).
- `option (spec.grpc_w2s_client) = {service: "pkg.Service"};` → a W2S
  (gRPC-over-REST / web) client manager (`w2sm`).
- a `service X { option (spec.service_c2d) = {...} }` in the package → a C2D
  (client-to-local-daemon) client manager (`c2dm`).

If a dependency is not declared, no manager for that surface is emitted. C2S and
W2S are distinct surfaces from distinct declarations (they are not merged); W2S
is the runtime web-transport alternative to C2S, and the application chooses
which client to use at runtime.

Language targets do not all support the same surface set:

- Full-service targets (`go`, `rust`, `java`) generate service runtimes and any
  declared C2S/W2S/C2D client surfaces.
- Full-client targets (`python`, `typescript`) generate C2S, W2S, C2D, and REST
  *client* surfaces. Service-side output — S2S clients, server wrappers,
  ServiceManager runtime, EventBus subscriber/publisher runtime, health runtime,
  SMB runtime, service state, or service stores — is rejected loudly.
- Lite client targets (`swift`, `csharp`) generate C2D, C2S, and W2S client
  surfaces. Swift's W2S carries unary methods over HTTP/JSON and
  server-streaming methods over SSE (as an `AsyncThrowingStream`, with no
  deadline — cancel the enclosing `Task` to end it; it outlives its token by
  rotating, see "Streams End At Their Token's Expiry"; a stream ended with a
  gRPC code the gateway carries throws `W2SClientError.status(code:message:)`,
  a case new in this release, so an exhaustive `switch` over
  `W2SClientError` needs it). It streams through a URLSession data delegate,
  so it builds on Linux too. C#'s W2S is unary-only.
  A streaming method the target cannot carry — client-streaming and bidi for
  Swift, which the gateway serves over WebSocket, and every streaming method
  for C# — is emitted as a **compile-time-unavailable stub**, not omitted, so a
  mixed unary+streaming service still produces a compilable client and no
  declared method silently disappears. Use the Go/Java/Rust W2S client for
  those. Unlike the full-client tier they currently emit no client-side request
  validation and no default request deadline. Any service-side surface is
  rejected loudly.

Full-service targets generate a `c2dm` manager for services marked with
`(spec.service_c2d)`, with typed gRPC clients over local daemon IPC. Go and Rust
dial a Unix-domain socket. Java accepts a caller-supplied local-daemon
`ManagedChannel` so the embedding app chooses the local IPC adapter.

Swift and C# emit lite client packages that include a C2D surface: Swift emits a
SwiftPM package with a Unix-domain socket `C2DClient` helper, while C# emits a
.NET package that defaults to named pipes on Windows and Unix-domain sockets
elsewhere. They also emit C2S and W2S client surfaces (Swift's W2S adds server-streaming
over SSE; C#'s is unary-only). Python
and TypeScript emit a C2D client-side surface for `(spec.service_c2d)` services,
alongside their C2S/W2S/REST client surfaces.

W2S is a full client surface, not a REST-only subset. Unary RPCs use HTTP/REST,
server-streaming RPCs use SSE, and client-streaming or bidirectional RPCs use
WebSockets. Tacplus surfaces blocked or timed-out transports as errors; polling
fallback is application behavior.

A failed unary W2S call carries the server's message, not the HTTP status line:
the Go, Python, Rust, Java and TypeScript W2S clients take the message from the
JSON error body's `error`
(TypeScript's `W2SError.message` also reads `message`, and falls back to
`gRPC-over-REST error: <status> <statusText>` when the body has neither). This
is how a backend's refusal (a `FAILED_PRECONDITION` asking the person to
confirm, say) reaches the person. TypeScript's `W2SError.code` is the gRPC code
the gateway carries (the `grpc-status` header, else the body's `code`), else the
code mapped from the HTTP status.

The obsolete `clients.c2s/w2s/c2d.enabled` YAML block is **rejected** with a
config error. Two builds of the same proto graph, service identity, language, and
package name produce the same surfaces regardless of local build settings —
declare client dependencies in proto, not in `tacplus.yaml`.

### How `pkg` Becomes A Native Package Name

`pkg` is a canonical reverse-DNS name (`com.example.identity`). Each target
language renders it differently, with the `output-dir` name appended as the
generated-model segment (`model` below):

| Language | Transform | `com.example.identity` → |
|---|---|---|
| java | canonical + `.` + output name | `com.example.identity.model` |
| go | TLD and host swapped, rest joined with `/` | `example.com/identity/model` |
| rust, typescript | **last segment** + `-` + output name | `identity-model` |
| python | **last segment** + `_` + output name | `identity_model` |
| swift, csharp | **last segment**, PascalCased, + PascalCased output name | `IdentityModel` |

Only java and go carry the whole canonical name. The other five keep the last
segment alone, and swift/csharp additionally fold `-`, `_` and `.` away, so
`com.example.identity`, `com.other.identity` and `com.other.ident_ity` all render
as the same swift module. tacplus cannot detect that: one build sees one `pkg`.
Distinct services must therefore differ in the LAST segment of `pkg`, not only in
its prefix — the D-5 convention that proto package names are globally unique
applies to that segment.

### Config Composition

Configs can import a base file and override specific fields:

```yaml
# tacplus-base.yaml
language: go
src: https://gitlab.com/org/proto.git
pkg: com.example.myservice
output-dir: tacplus

# tacplus.yaml
import: tacplus-base.yaml
pkg: com.example.myservice.ci
```

Multiple config files via CLI:

```bash
tacplus build -c tacplus-base.yaml -c tacplus-overrides.yaml
```

Merge rules:

- **Strings**: overlay wins if non-empty
- **Lists**: overlay replaces entirely if non-empty

### CLI Flag Equivalents

| YAML Key | CLI Flag |
|----------|----------|
| `src` | `--src` |

CLI flags override YAML values when both are specified.

### tacplus.lock: the pinned release

A build is fully determined by its commit: the same commit generates the same
code whoever builds it, and whenever. So a repository pins, in `tacplus.lock`
beside `tacplus.yaml` (or `fleet.yaml`), the exact tacplus release its builds
run and the build image they run in, by digest:

```yaml
tacplus: 2.6.1
build_image: ghcr.io/tacplus-dev/tacplus/build:2.6.1@sha256:<64 hex>
```

| Field | Meaning |
|---|---|
| `tacplus` | The exact release, `MAJOR.MINOR.PATCH`. A line (`2.6`) or a pre-release is refused. |
| `build_image` | The build image of that release, by digest (`<name>[:<tag>]@sha256:<64 hex>`); the digest is what pulls. A tag naming a version must be of the pin's line. |

The build image's `tacplus` (a launcher, not the compiler; see
[docs/INSTALL.md](INSTALL.md)) runs exactly the pinned release, downloaded once
and checked against the release's `checksums.txt`, and it refuses to run in a
repository without a `tacplus.lock` or whose pin is of another line than the
image. The floor (`tacplus:` in `tacplus.yaml`) says what the repository needs;
the lock says what it runs, and it must satisfy the floor.

**Moving the pin is a commit, never something a build does.** `tacplus pin`
writes the lock:

| Command | Pins |
|---|---|
| `tacplus pin` | the newest patch of the pin's line (of the floor's line when there is no pin yet) |
| `tacplus pin --version 2.7` | the newest patch of `2.7` |
| `tacplus pin --version 2.7.0` | exactly `v2.7.0` |
| `tacplus pin --check` | nothing: fails when pinning would change the lock ([a dependency's main](#following-a-dependencys-main) moved, or a newer patch or main build is out) |

It refuses a version below the floor, a release whose binaries
(`checksums.txt`) or build image (`build:X.Y.Z`) are not published yet, and a
repository with no `tacplus.yaml` or `fleet.yaml`. Then commit `tacplus.lock`;
the next build runs it. A patch is fixes only ([versioning](VERSIONING.md)), so
moving a pin within its line is always safe to take.

#### Following main

Until tacplus-dev's first external release, services and fleets follow tacplus
**main** (#1154; tacplus-dev/roadmap `decisions/release-cycle-2026-12-01.md`,
rule 5): they pin main's newest **green** build, never a floating tag, and need
no floor and no release. A consumer writes nothing by hand; it runs

```bash
tacplus pin --version main      # then commit tacplus.lock
```

which pins the commit main was last found green at (the branch `main-green`,
tacplus-dev/looper#249) and the build image tacplus's own gates ran that commit
in (tacplus's `build.lock` there), by digest:

```yaml
tacplus: main
commit: 0123456789abcdef0123456789abcdef01234567           # 40 hex
build_image: ghcr.io/tacplus-dev/tacplus/build:20261201-0123456@sha256:<64 hex>
```

| Field | Meaning |
|---|---|
| `tacplus` | `main`. |
| `commit` | The main build's full commit, 40 lower-case hex. Only a main pin has it. |
| `build_image` | The build image main's gates ran that commit in, by digest, of whatever tag. |

A main build publishes no binary. The build image's `tacplus` builds the
pinned commit from source once (fetched with git, which verifies it: the commit
names its tree; with the image's Go, protoc and protoc-gen-go, as `just build`
does), stamps it `main-<12 hex>` (`tacplus version`), caches it like a release,
and runs exactly it: the same commit of the repository still builds the same
way. The image's release line does not apply to a main pin.

- **Relocking.** `tacplus pin` in a repository on main moves the pin to main's
  newest green build, the commit and the build image together, forward only (a
  pin past `main-green` is left as it is), and prints the tacplus commit range
  it moved across (`tacplus changes: https://github.com/tacplus-dev/tacplus/compare/<old>...<new>`).
  The looper does this for every repository on main when main has a newer green
  build: one mechanical commit of `tacplus.lock` per repository, landed on the
  repository's gates, no issue filed. When those gates fail, the failure is
  reported against tacplus with that commit range.
- **No floor.** A main build is taken to be past every release: it satisfies
  any `tacplus: "MAJOR.MINOR"` floor, so a consumer on main declares none. A
  consumer that needs what only main has may say `tacplus: main` in
  `tacplus.yaml` or `fleet.yaml`: only a main build satisfies it (a release
  refuses it and says to pin main), and a plain `tacplus pin` then pins main.
- **A build image alone.** A repository with no `tacplus.yaml` or `fleet.yaml`
  that pins only its build image in `build.lock` follows main the same way:
  `tacplus pin --version main` writes the same three lines into `build.lock`.
- **Back to a release.** `tacplus pin --version X.Y` moves a pin from main to a
  release line. After the first external release, released lines work as
  [versioning](VERSIONING.md) says; nothing here changes a pin on a line.

`tacplus upgrade --version main` replaces an installed `tacplus` with main's
newest green build, built from source the same way (it needs git, Go, protoc
and protoc-gen-go); a main build's plain `tacplus upgrade` follows main.

#### Following a dependency's main

Services follow each other's main the same way, per dependency (rule 5 again):
no service cuts a tag for an internal build, so a service that needs what only a
dependency's main has (eventbus calling the kernel's new `AuthorizeTraceWatch`)
says so in `tacplus.yaml`:

```yaml
depends:
  - kernel@main        # the kernel's contract at the commit tacplus.lock locks
  - opa@0.3            # a line: its newest v0.3.PATCH tag, exactly as before
```

and runs `tacplus pin`, which locks the contract repo's `main` head (the
registry's `contract:` for the name) by commit in `tacplus.lock`, beside the
tacplus pin, whichever that is:

```yaml
tacplus: main
commit: 0123456789abcdef0123456789abcdef01234567
build_image: ghcr.io/tacplus-dev/tacplus/build:20261201-0123456@sha256:<64 hex>
depends:
  - name: kernel
    version: main-89abcdef0123                              # main-<12 hex> of the commit
    commit: 89abcdef0123456789abcdef0123456789abcdef        # the contract's commit, 40 hex
```

| Field | Meaning |
|---|---|
| `depends[].name` | A registry name the project follows at main, directly or through a dependency (below). Each once, sorted. |
| `depends[].version` | `main-<12 hex>`, as `fleet.lock` records a main release. |
| `depends[].commit` | The contract repo's commit the build generates the dependency's client from, 40 lower-case hex. |

- **A build takes exactly the lock.** `tacplus build` fetches the locked commit
  of a `name@main` dependency and never a head; a `name@main` the lock does not
  lock is refused (run `tacplus pin`). The rest of `depends` resolves as it
  always has.
- **Relocking.** `tacplus pin` moves every locked dependency to its contract's
  main head, forward only (a lock past the head is left as it is), prints the
  range each moved across, and drops a name no longer followed at main.
  `tacplus pin --check` writes nothing and fails when pinning would change the
  lock: a dependency's main moved, or a newer tacplus build or release is out.
  The looper relocks every repository that follows a dependency at main when
  that dependency's main moves: one mechanical commit of `tacplus.lock` per
  repository, landed on the repository's gates, as for tacplus main.
- **Through a dependency.** A dependency's own `name@main` brings `name` at
  main: a project that follows anything at main locks it too. One that follows
  nothing at main itself gets it at the contract's head, as an unversioned
  name, so a dependency taking up `@main` breaks none of its dependents. A
  project that names `name` at a line while a dependency follows it at main is
  refused: the dependency's proto needs main's contract.
- **No floor.** A main contract is taken to be at or past every line, so
  `name@main` states none; the fleet build reads it as an unversioned
  dependency. A name at main and at a line at once (in `depends` and
  `test-depends` together) is refused.
- **Back to a line.** Write `name@X.Y` and run `tacplus pin`: the name leaves
  the lock.

A `name@main` needs a tacplus that knows it: pin a main build (`tacplus pin
--version main`) or a release that has this feature.

---

## Service Registry

Service and vservice ids are field numbers in the generated `TokenEntitlements`
message and values of the `ServiceName` enum, so they must be unique across every
proto repo that may be composed into one kernel. `registry.yaml` at a proto root
records them. Three shapes exist:

- **An authority** declares `scope: global` or `scope: private` and allocates ids.
  The global registry (`github.com/tacplus-dev/registry`) is the one place ids that
  must be globally unique come from; it allocates 101-1023. A private registry is
  one a fleet owner keeps for services that will only ever live in fleets they
  control; it allocates 1024-2047. Both are append-only: ids are never reused or
  renumbered. Each entry names the service's **contract**, the repo that holds its
  proto. That repo may be public, shared with a partner, or private: the registry
  decides ids, not who may read what. Register from a checkout of the authority:

  ```bash
  tacplus registry register NAME --kind service --contract <proto repo URL> --visibility public --proto-dir .
  ```

  A service that declares a tenant- or project-scope `(spec.config_slice)` also
  registers its field in the generated `TenantConfig` / `ProjectConfig`: those are
  wire numbers too, read by every kernel that holds tenant configs, so the authority
  decides them once like ids (global from 1, private from 1024):

  ```bash
  tacplus registry register NAME --tenant-slice --proto-dir .    # --project-slice likewise
  ```

  Given with `--contract` for a new service, the id and the field are registered
  together.

  Use `--fleet-built WHY` to record why every fleet builds a service against its
  merged protos. For an existing service, this flag alone updates the reason.

- **A lock** is a per-proto-repo `registry.yaml` that names its authorities in order:

  ```yaml
  registries:
      - https://github.com/tacplus-dev/registry.git
      - https://gitlab.com/acme/registry.git
  services:
      - name: doppelganger
        id: 101
  ```

  `tacplus registry --proto-dir .` unions the authorities (a name or an id in two of
  them is an error, never a precedence call), syncs the lock for every service
  declared in the tree, and refuses to allocate or renumber. A declared service in
  no authority is an error naming the registration step, and so is, at build time,
  a declared config slice whose field no authority has registered (a build never
  assigns one). Builds read only the lock, so generation is reproducible offline.

- **A legacy per-repo registry** has neither `scope:` nor `registries:` and keeps the
  original allocation (1-99 with an optional `id_min` floor), unchanged.

Ids 1-99 are frozen wherever their service sits; 100 is reserved. The registry
never pins versions: a fleet's manifest pins what that fleet runs, and a service's
`depends` names the oldest MAJOR.MINOR of a dependency it was built against. Which
implementation of a service a fleet runs is the fleet manifest's choice; the
registry's contract field only says where the proto lives, so a fleet may run its
own implementation of, say, kernel under the same name and id.

## CLI Commands

| Command | Purpose |
|---------|---------|
| `tacplus build` | Generate proto types and services for a single language |
| `tacplus validate` | Validate proto files |
| `tacplus verify` | Run formal verification on Rust or Java code |
| `tacplus registry` | Update the service / vservice / trait registry from proto definitions |
| `tacplus fleet build` | Lock each service's version and commit, and its release image when used. Check ids and dependencies, merge the protos, run the whole-fleet checks and write `fleet.lock`. `--check` lists newer patches and minors (see [Fleet Build](#fleet-build)) |
| `tacplus fleet gateway` | Build the fleet's gateway image from `fleet.lock` alone: the gateway with its own webapp, every contributed webapp module and client, and the launcher, reproducibly, into an OCI layout; write the lock's `gateway:` section; `--check` rebuilds and fails on any digest that differs (see [The gateway image](#the-gateway-image)) |
| `tacplus fleet images` | Build declared fleet-built service images from `fleet.lock` and record them under `built:`. `--check` rebuilds and compares them (see [Fleet-built service images](#fleet-built-service-images)) |
| `tacplus fleet box` | Package every service in one container using the box manifest, box lock and the fleet's built images. Push it with `--push <registry>` and write the lock's `box:` section (see [The fleet's box](#the-fleets-box)) |
| `tacplus upgrade` | Upgrade tacplus to the latest patch release |
| `tacplus version` | Print the version and build information |

### Common Usage

```bash
# Generate for a single language from a config + proto source
tacplus build --config tacplus.yaml --src /path/to/proto --tag latest

# Layer multiple configs (later files override earlier)
tacplus build -c tacplus-base.yaml -c tacplus-overrides.yaml

# Go integration via go:generate
//go:generate tacplus build --config tacplus.yaml --src ./proto --tag latest
go generate ./...
```

---

## Annotation Reference

RPC naming is governed: every RPC is `Verb<Noun>` against a closed verb
registry with fold rules (Search/Query→List, New/Add→Create,
…). The authored compiler dictionary lives at
`pkg/internal/common/verbs/registry.json`; the registry, pattern taxonomy, and
fold test are documented in [API.md → RPC Patterns And Verbs](API.md). Name new
RPCs canonically; the classifier rejects non-canonical names during descriptor
parsing.

### Field Constraint Annotations

| Annotation | What It Validates |
|------------|-------------------|
| `assert_required` | Non-zero value (scalars), non-empty (strings/repeated) |
| `assert_ipaddr_type` | IPv4, IPv6, subnet mask, CIDR network |
| `assert_net_port` | Valid TCP/UDP port (1-65535) |
| `assert_url` | HTTP, HTTPS, or either |
| `assert_email` | Email address format |
| `assert_fqdn` | Fully qualified domain name |
| `assert_host` | IP address OR FQDN |
| `assert_listen_addr` | host:port format |
| `assert_base64` | Valid base64 encoding |
| `assert_enc_type` | RSA/EC/Ed25519 key or X.509 cert in PEM |
| `assert_semver` | Semantic version (e.g., "1.2.3") |
| `assert_duration` | Positive or non-negative duration |
| `assert_file_path` | Absolute, relative, or either |
| `assert_enum_defined` | Enum is not the zero/unspecified value |
| `assert_max_size` | Maximum byte size for string/bytes (default 32KB) or element count for repeated/map (runtime default 1024; user protos should set explicit bounds) |
| `assert_gt` / `assert_ge` / `assert_lt` / `assert_le` | Numeric comparisons |
| `assert_numeric` | Complex numeric constraints (in, not_in, multiple_of) |
| `assert_float` | Float constraints with epsilon tolerance; a field with any of `gt`/`ge`/`lt`/`le` refuses NaN |
| `assert_sql` | Valid SQL statement of permitted type (SELECT, etc.), rejects injection patterns |
| `assert_invariant` | Formal invariant (assumed by every `#[kani::proof]` harness of the message via `kani::assume()` in Rust; a comment beside the Java validator's JML specs) |
| `assert_min_size` | Minimum byte length (string/bytes) or element count (repeated/map) |
| `assert_registrable_domain` | A domain name someone can register, never a public suffix (`com`, `co.uk`, `github.io`): ASCII (an IDN in its `xn--` form), at least two labels, matched case-insensitively against the Public Suffix List snapshot tacplus embeds (one table, every language) |
| `assert_not_address` | Not address-shaped: a value containing `@` (an email address, a UPN) is refused |
| `assert_enum_not_in` | Enum values, by number, the field refuses (never 0: use `assert_enum_defined`), e.g. `[(spec.assert_enum_not_in) = 2]` |

### gRPC Client Dependency Annotations

These are **file-level** options declared once per proto file. Proto package names are globally unique (a gRPC requirement), so no file path is needed — tacplus resolves the package name to its proto file at build time.

```protobuf
// S2S: this service calls identity.Mint (service-to-service, uses service credentials)
option (spec.grpc_s2s_client) = {service: "identity.Mint"};

// Client-facing service dependency. tacplus.yaml selects C2S, W2S, or both.
option (spec.grpc_c2s_client) = {service: "gateway.TokenMint"};

// Older transport-named spelling, also treated as a client-facing dependency.
option (spec.grpc_w2s_client) = {service: "dashboard.Dashboard"};
```

Multiple clients of the same type can be declared with repeated options:

```protobuf
option (spec.grpc_s2s_client) = {service: "identity.Mint"};
option (spec.grpc_s2s_client) = {service: "eventbus.Admin"};
```

tacplus generates typed client wrappers for each declared dependency and makes them available via the service manager (`sm.Grpc().Clients().<Host>().<Service>Client()` in Go; in Rust use `sm.s2s().<host>().<service>_client()` from an S2S service, or `sm.grpc().<host>().<service>_client()` from a c2s/w2s/c2d client).

### Local Daemon Services

Services marked with `(spec.service_c2d) = {socket_path: "/run/mydaemon.sock"};` are local daemon RPC surfaces. `socket_path` is required — there is no default (a shared default would collide between daemons on the same host).
The Swift `C2DClient()` dials the services' `socket_path` by default; when its services declare several, it has no default and `socketPath` is required.
When a package's proto graph declares in-scope `(spec.service_c2d)` services,
full-service targets emit a `c2dm` manager and client-only targets emit their
language-specific C2D helpers for those services (no YAML flag is involved). C2D
clients do not attach generated bearer tokens; the local IPC boundary is the
operating-system transport and its permissions.

### Member Port (black-box member traffic)

A service whose own members exchange opaque traffic (Hazelcast's member
protocol, say) declares `option (spec.member_port) = {};` on its service. Its
generated ServiceManager then owns a **member port**, the only way that traffic
crosses the network: a gRPC bidi stream of byte chunks per connection, on its
own listener, with the member's auto-TLS certificate plus kernel-signed bearer
tokens, never mTLS (tacplus#212, on gRPC since #321; the wire contract is in
[API.md → Member Port](API.md#member-port)).

```protobuf
service GridService {
  option (spec.service_s2s) = {label: "grid"};
  option (spec.member_port) = {};
  ...
}
```

- The service's `(spec.service_state)` must declare `auto_tls`: the port serves
  that certificate, and generation fails without it. Kernel alone, the
  certificate authority, may declare `(spec.member_port)` without `auto_tls`
  (tacplus#1222): its ServiceManager then owns no member port, and kernel's own
  bootstrap constructs the generated member port with its own serving
  certificate. Server TLS and the member token checks are the same.
- `(spec.member_port)` and the deprecated `(spec.smb)` may not be declared on the
  same service.
- Generated for **Java**, **Go** and **Rust** (Go and Rust since tacplus#322),
  one wire for all three: a member in one language tunnels to a member in
  another. The accessor is `getMemberPort()` (Java), `MemberPort()` (Go) or
  `member_port()` (Rust).
- Addresses are runtime config, `grpcconfig.member_port`:
  `listen_address` is the pod's member port; `target_address` is where the
  black-box protocol binds, and must be loopback (startup refuses anything else).
  Both are required; startup fails without them.

The implementer's side:

- Bind the black-box protocol to `target_address` only (loopback).
- For each other member, `sm.getMemberPort().forward(remoteMemberPort)` returns
  a loopback address; the protocol dials that address instead of the member. The
  mapping from a member to its loopback address (Hazelcast's
  `MemberAddressProvider`, say) is the service's own glue: tacplus knows nothing
  of the protocol.
- A member that holds its sessions in code needs no loopback at all (kernel's
  Raft, tacplus#1222): `getMemberPort().listen(listenAddress, handler)` hands
  each admitted session to `handler`, and `open(remoteMemberPort)` opens one;
  both are a `ByteSession` (streams, `shutdownOutput()` for `fin`, `close()`).
  Go's are `ListenHandler` and `Open`, Rust's `listen_handler` and `open`. A
  dropped session fails the session's next read or write with an I/O error,
  never an EOF ([API.md → Member Port](API.md#member-port)).
- The member port's tokens are minted for audience `member:<service>` through the
  generated identity manager. The token authority must allow a service to mint
  that audience for its own label (tacplus-dev/kernel#30).
- A member admits only a member of the same service in the same namespace (for a
  tenant-owned service, the same tenant; for a product's, the same product),
  forwards nothing before a valid token,
  and has no plaintext fallback. A connection outlives its tokens: the port
  rotates its stream onto a new token at about 75% of each lifetime
  (make-before-break, no reconnect, no byte lost or reordered), so the black-box
  protocol never sees a rotation. It does see a dropped tunnel: a refused
  member, a member whose identity can no longer mint (cut off at its token's
  `exp`) and a broken stream all reset the loopback connection (`ECONNRESET`),
  and the protocol reconnects as it would after any network fault.

`(spec.smb)`, `(spec.smb_authority)` and `sys/smbcert.proto`'s `SmbCertService`
are deprecated in 2.6 (the mTLS-era member feature, with a per-SMB CA) and will
be removed in 3.0.

### Serialization Annotations

| Annotation | Effect |
|------------|--------|
| `json_key` | Override JSON output key (when proto field was renamed) |
| `json_aliases` | Additional keys accepted during JSON deserialization |
| `default_string` / `default_int` / etc. | Default values generated per language |
| `string_const` / `int_const` / etc. | Constants generated at file level |

### Enum Annotations

| Annotation | Effect |
|------------|--------|
| `json_return_value` | Override JSON representation of an enum value |

---

## Conditional Requirements

Fields can be conditionally required based on sibling field values:

```protobuf
// Required when disable_tls == false
string cert_path = 5 [(spec.required_if_false) = "disable_tls"];

// Required when action == "ACTION_REDIRECT"
string redirect_url = 3 [(spec.required_if_eq) = {field: "action", value: "ACTION_REDIRECT"}];
```

---

## Redact for Any Type

A message can carry secrets, credentials, key material or personal data. Mark
those fields, and tacplus generates a **deterministic redacted view** of the
message: what a tool shows a human, or hands to an LLM to review (a uni-config,
say), with no secret material in it (tacplus#274).

```protobuf
message UniConfig {
  string name = 1;
  Secrets secrets = 2;                                  // redacted by construction
  Database database = 3 [(spec.sensitive) = {}];        // every string/bytes leaf below
  repeated string api_tokens = 4 [(spec.sensitive) = {}, (spec.assert_max_size) = 8];
  map<string, bytes> signing_keys = 5 [(spec.sensitive) = {}, (spec.assert_max_size) = 8];
  string page_token = 6 [(spec.not_sensitive) = true];  // looks sensitive, is not
}

message Secrets {
  option (spec.sensitive_message) = {};                 // every string/bytes leaf
  string api_token = 1 [(spec.sensitive) = {required: true}];
  bytes signing_key = 2 [(spec.sensitive) = {min_entropy_bits: 256}];
  string secret_version = 3 [(spec.not_sensitive) = true]; // which secret is in use stays visible
}
```

| Annotation | Meaning |
|---|---|
| `(spec.sensitive) = {}` | marks a field as sensitive. Allowed on `string` and `bytes` fields (singular, repeated, or a map's value) and on message-typed fields, where it covers every string and bytes leaf beneath them. A direct mark is refused on any other type (int, bool, enum, a map of those) and on a oneof member, with an error naming the field |
| `(spec.sensitive) = {required: true}` | also validated: empty fails; a set value is checked (placeholders, entropy floor, default 128 bits) |
| `(spec.sensitive) = {min_entropy_bits: N}` | a set value is checked against an N-bit entropy floor (empty passes unless `required`) |
| `option (spec.sensitive_message) = {...}` | on a message: every string and bytes leaf of it is sensitive, recursively through its message fields, except a `(spec.not_sensitive)` field. For a message that is secret by construction (a uni-config's `Secrets`, PKI, OAuth client secrets). Its `required` / `min_entropy_bits` apply to each direct string/bytes field without a `(spec.sensitive)` of its own |
| `(spec.not_sensitive) = true` | the explicit answer for a field that looks sensitive and is not (a `page_token`, a secret's version reference); inside a sensitive message it keeps the field visible |

### The generated `Redact<T>`

For every message with a sensitive leaf in its tree, tacplus generates in Go,
Rust and Java a `Redact<T>` returning a redacted **copy**:

- a set sensitive `string` becomes `"REDACTED"`; a set sensitive `bytes` value
  becomes the bytes of `REDACTED`; an empty or unset value stays empty;
- the companion `<field>_redacted` bool (injected at `50000 + the field's number`)
  is set where a value was replaced, so a reader can tell a redacted value from
  an authentic one;
- it recurses through nested messages, repeated fields and map values (map keys
  are identifiers and are kept); the injected `trace_id` is never redacted;
- no key, no entitlement, no randomness: the same input gives the same output,
  byte for byte, in every language (`cross-test/redact`, in `just gates`).

| Language | Call |
|---|---|
| Go | `redacted := pkg.Redact<T>(m)` (in the type's package) |
| Rust | `redact_<snake_t>(&m)` in the package's `helpers.rs` |
| Java | `Helpers.redact<T>(m)` in the package's `Helpers` class |

A tool that shows a typed message to a person or a model shows `Redact<T>(m)`,
never `m` (a uni-config's `show --redacted` is the first: tacplus-dev/operator#17).

A sensitive tree crosses proto packages (tacplus#929): a parent's `Redact<T>`
calls the generated redaction of a child type in another package, so a config
that holds a sys `x509.X509CertChain`, or each service's own `Config`, is
redacted down to the leaves. For that call, each package exports its in-place
helpers too. Only the generated code of another package calls them:

| Language | In place, annotated leaves | In place, every leaf (reached through a sensitive field) |
|---|---|---|
| Go | `Redact<T>InPlace(m)` | `RedactAll<T>InPlace(m)` |
| Rust | `redact_<snake_t>_in_place(&mut m)` | `redact_all_<snake_t>_in_place(&mut m)` |
| Java | (copies: `Helpers.redact<T>(m)`) | `Helpers.redactAll<T>(m)`, a copy |

A sensitive path covers the active string, bytes or message member of a oneof
and sets its redaction indicator by the same rules as any other field.
`Redact<T>` also recurses into an active message member with sensitive leaves
of its own. Generation refuses a string or bytes oneof member that inherits
`required` or `min_entropy_bits` from `(spec.sensitive_message)`.

Well-known types with no string or bytes leaves (`Timestamp`, `Duration`,
`Empty`, and the numeric and boolean wrappers) pass through redaction intact.
Generation refuses other unresolvable types on a sensitive path, including
well-known types with string or bytes leaves such as `Struct` and `Any`.

**The sys secrets.** The sys types that hold private key material are
annotated, so every type that reaches them gets a `Redact<T>`:

| Field | Annotation | Reached through |
|---|---|---|
| `key.Key.base64` (the PEM private key) | `(spec.sensitive)` | `x509.X509CertChain.key`, `grpcconfig.Config.private_key`, `httpclient.HttpClientConfig.client_cert`, `tlscert`/`smbcert` deliveries |
| `grpcconfig.Config.anonymize_hmac_key` | `(spec.sensitive)` | `grpcconfig.Config` |
| `grpcconfig.Config.k8s_token_file` | `(spec.not_sensitive)` (a path) | `grpcconfig.Config` |

The redacted copy of a `key.Key` holds `REDACTED`, which is not a valid key: it
fails `Validate` (`assert_base64`, `assert_enc_type`), as any redacted copy of a
validated secret does. Store or show a redacted copy; never validate or load it
as a live key.

The same messages get no clear-text file writer in Python: of the model's
`<t>_save_json` / `_save_yaml` / `_save_toml`, which write the message to a
file, none is generated for a message with a sensitive leaf in its tree
(tacplus#1238). Its `_to_*`, `_from_*` and `_load_*` stay; where the bytes go is
the caller's decision.

### The sensitive-name gate

Generation fails when, in the tree of any message with a generated `Redact<T>`,
a `string` or `bytes` field **looks** sensitive and is not covered. A field looks
sensitive when a word of its name (split on `_`) is, or ends with, `secret`,
`password`, `passwd`, `token`, `key`, `private` or `credential` (plurals too:
`api_token`, `client_secrets`, `apikey`), or when it carries an
`(spec.assert_enc_type)` that admits a private key. It is covered by its own
`(spec.sensitive)`, a `(spec.sensitive_message)`, or a sensitive ancestor on the
path; answer a false positive with `(spec.not_sensitive)`. A missed annotation is
caught at build time, not found in an LLM transcript. A proto that declares no
sensitive annotation at all is not gated, so no existing build breaks.

The gate walks a tree across packages. A type can need `Redact<T>` only because
a type it reaches in another package is annotated: a type of yours holding a sys
`x509.X509CertChain`, say. A finding reached only from such types is a
generation **warning** in 2.x, naming each field, and becomes an error in 3.0.
A type whose own package annotates its tree is gated as above.

### Validated secrets

A `required` or `min_entropy_bits` sensitive field gets a generated check in its
message's `Validate` (Go, Rust and Java, identical verdicts, `cross-test/redact`).
In order:

1. `required` and empty fails;
2. a set value that is a known placeholder fails: `REDACTED` or `changeme` (ASCII
   case-insensitive), or one character repeated (one byte, for `bytes`);
3. a set value whose estimated entropy is below the floor fails. The estimate is
   length × 8 for `bytes`; for a `string`, its length in code points ×
   log2(the size of the character classes present: lower 26, upper 26, digits 10,
   any other character 33). A 32-byte CSPRNG value passes; 10 lowercase letters
   (47 bits) do not.

The error names the field and the rule, never the value:
`field Secrets.api_token (sensitive): estimated entropy below 128 bits`.

### Migrating from the legacy record redaction

`(spec.redact)`, `(spec.data_entitlement)`, `RedactMode`'s egress modes, and the
generated `Sanitize<T>` / `<T>Entitlement` are **legacy**: deprecated in 2.6
(generation warns, naming each use) and removed in 3.0. They still generate
unchanged until then. To move a record:

| Legacy | Now |
|---|---|
| `[(spec.redact) = {mode: REDACT_MODE_DROP}]` on a string/bytes field | `[(spec.sensitive) = {}]`: the value becomes `REDACTED` instead of being cleared |
| `(spec.redact)` DROP on a message-typed field | `[(spec.sensitive) = {}]` on the field: its string/bytes leaves are redacted, its shape is kept |
| `option (spec.data_entitlement) = {mode: REDACT_MODE_DROP}` | `option (spec.sensitive_message) = {}` |
| `PSEUDONYMIZE`, `MAY_REDACT`, `MAY_ANONYMIZE` | no keyed or caller-decided mode: `Redact<T>` treats the field as sensitive. A store that must still pseudonymize keeps the legacy annotation until 3.0 |
| `Sanitize<T>(m, ent, key)` | `Redact<T>(m)` |
| `(spec.redact)` on an int, bool or enum | no equivalent: only string and bytes values are secret material; drop the field from the view instead |

A field may not carry both `(spec.redact)` and `(spec.sensitive)`.

## Formal Verification Annotations

In Rust, each integer or enum field bound (`assert_gt`, `assert_ge`,
`assert_lt`, `assert_le`, `assert_net_port`, `assert_duration`,
`assert_duration_min`, `assert_duration_max`) gets a generated
`#[kani::proof]` harness, `verify_<message>_<field>_<annotation>`, proving that
`validate()` refuses every value outside the bound: the message is left at its
default, the field takes any value the bound refuses, and the harness asserts
`validate().is_err()`. No harness claims `validate()` accepts a value, which
would depend on every other check of the message. Each harness stubs
`std::fmt::format` with `#[kani::stub]`, so Kani does not model the error
message's text (it cannot finish `core::fmt`, and no check depends on it); the
generated `Cargo.toml` enables it for `cargo kani` with
`[package.metadata.kani.unstable] stubbing = true`. A message gets none when its
`validate()` reaches code Kani cannot compile or run: an `assert_email`,
`assert_fqdn`, `assert_host` or `assert_semver` field (the regex crate), a
nested message field, a map field, or a `(spec.sensitive)` check. String,
bytes, float, repeated and oneof fields get none (#211).

A field can also carry a formal invariant via `(spec.assert_invariant)`:

```protobuf
string token = 1 [(spec.assert_invariant) = "self.ttl > 0 && self.ttl <= 86400"];
```

`validate()` checks it with `debug_assert!`, and every Rust harness of the
message assumes it (`kani::assume(msg.ttl > 0 && ...)`, `self.` read as the
harness's `msg.`). The `tacplus verify` command runs these proofs (Rust or
Java only).

**Java: OpenJML ESC.** Each generated strict validator (`validate<Type>` and
`validate<Type>Depth` in `Helpers`) carries JML specs: one `//@ ensures` per
bound the validator enforces (`assert_gt`/`ge`/`lt`/`le`, `assert_net_port`,
`assert_numeric`, `assert_enum_defined`, `assert_required` on a string,
`assert_max_size` on bytes, repeated and map fields), in the comparison it
makes (a `uint32`/`uint64` is
ordered as unsigned). In Java `tacplus verify` runs OpenJML's extended static
checker over them: it proves that a validator returning normally accepted only
values within every declared bound, for every value the message's getters can
return. A validator also states what it assigns: nothing (`//@ assignable
\nothing`), where its code calls only code ESC knows assigns nothing, and each
of its loops carries its frame, which ESC checks. ESC does not read protobuf-java: `tacplus verify` writes spec stubs
(`target/openjml-specs`) that model each message as immutable, its getters
pure, each returning a fixed, arbitrary value. Run it in the Maven module that
compiles the generated code: it compiles the module and takes its classpath.
A string's byte bound has no spec (the validator measures `String.getBytes`,
which no pure expression states); the fuzzers cover it. The build image
carries OpenJML's bundle for its own architecture, amd64 or arm64, and
`tacplus verify` runs the bundle's z3 4.16.0 (OpenJML 21.0.29 or later). An
`openjml` that is not on `PATH`, or that runs but reads nothing (another
architecture's JDK), is an error of `tacplus verify`'s own, which runs no
validator: it does not report each one as unproven.

**Where verification runs.** Formal verification is not part of tacplus's
gates: a land never runs Kani or OpenJML. tacplus's build pipeline runs it with
`just verify`, in the build image of the line:

- on every release tag, so no release ships unverified;
- nightly, only when something verification depends on changed since the last
  verified commit: the generator (`pkg/**`), the protos and fixtures it
  generates from, the harnesses, or the toolchain pins. `just verify-changed
  <sha>` decides, prints `skip: unchanged since <sha>, verified then` otherwise,
  and runs when it cannot tell. A failure is filed as a `bug` naming the harness
  and its counterexample. The nightly schedule starts once the generated
  harnesses verify (#257).

Go is not formally verified, by decision; it is fuzzed and tested.

> `(spec.proof_requires)` / `(spec.proof_ensures)` exist and are parsed, but no
> generator consumes them yet — they emit nothing today.

---

## REST Method Control

RPC methods can declare additional HTTP methods beyond the implicit POST:

```protobuf
rpc GetConfig(GetConfigRequest) returns (Config) {
  option (spec.rest_method) = {methods: [REST_METHOD_GET]};
  option (spec.rest_path) = ".well-known/openid-configuration";
}
```

`rest_path` creates an alias REST route in addition to the convention path. Available methods: `GET`, `PATCH`, `PUT`, `DELETE`.

Every other c2s REST route decodes its JSON request body strictly
(tacplus#1275): a key the request message does not declare, at any depth, is
answered `400` with a message that names it, and the backend is never called.
So is anything the lenient decode would drop or coerce, in all three
languages alike:
- a member named twice in one object, at any depth, however its name is
  escaped (`duplicate key`);
- a field given under more than one of its keys, present even as `null`
  (`duplicate field`), and two members of one oneof;
- two keys of a map that parse to one entry (`1` and `01` for an integer key),
  and a map key that does not parse;
- a nested message, or an element of one, that does not decode;
- a value of the wrong JSON shape (a repeated field or a map that is not an
  array or an object, a scalar or an element that is an object or an array);
- a scalar of another JSON kind (a number or a bool for a string, a string for
  a bool, a fraction or an out-of-range number for an integer);
- an enum name or number the enum does not declare.

Keys are matched exactly, so `Owner` is an unknown key where the message
declares `owner`. The strict decoders accept the keys the lenient decode reads,
the same in all three languages: a field's proto name, its proto3 JSON name
(`anyOf` for `any_of`) or, in its place, its `json_key`, and its
`json_aliases`.

Everything else follows the lenient decode's shared JSON contract (AP-21,
tacplus#1295), one rule per field kind in Go, Java and Rust alike, which
`cross-test/current-generation/testdata/json_decode_cases.json` pins: a `null`
field reads as unset and a `null` element or map value is refused; `""` and
`"undefined"`, which earlier writers emitted for an enum value with no name,
read as the zero value; an integer is `0|-?[1-9][0-9]*`, as a number or a
string, in range (no `+`, exponent, fraction or leading zero), and so is an
enum given as a number or a numeric string (`"01"`, `"+1"` and `"-0"` are
refused); a float is a number, a string in number grammar, or `"NaN"`,
`"Infinity"` or `"-Infinity"`, in range; bytes are base64 whose unused trailing
bits may be set (`"aGl"` reads as `hi`, as protojson reads it); a field given
under one of its `json_aliases` follows its field's rules, and an alias beside
one of the field's own keys is not read at all; a `BoolValue` is a JSON boolean
and a `StringValue` a JSON string, and a `FloatValue` or `DoubleValue`
follows its scalar's rule; the body is strict RFC 8259 JSON (no
comments, unquoted names, bare `NaN`, byte order mark, unpaired surrogate such
as `\ud800` alone, or nesting past 100 levels).

Three Rust deviations from proto3 JSON (the first two pinned by a test in
each language):
- A `FloatValue` or `DoubleValue` refuses `"NaN"`, `"Infinity"` and
  `"-Infinity"` in Rust, where Go and Java read them as protojson writes them:
  prost holds these wrappers as a bare float that pbjson reads from a JSON
  number only, and serde_json's numbers cannot hold NaN. A plain `float` or
  `double` field reads them in all three.
- Rust reads a `float` or `FloatValue` written as a JSON number through a
  double and rounds it again, so a number whose nearest double is exactly
  halfway between two floats, but which is not itself halfway, can read one
  float apart from Go and Java (`1.00000005960464477539062500000000001` reads
  as `1` in Rust and as `1.0000001` in Go and Java). The same text written as
  a JSON string reads alike in all three.
- Rust holds a `BytesValue` as a byte vector, which it reads and writes as a
  JSON array of numbers, not base64.

An unknown key is named in all three languages; the other refusals carry each
decoder's own words.
`cross-test/w2s-validate/testdata/rest_strict_decode_vectors.json` pins each
language's answer to the same bodies. The strict entry points are Go `<T>FromJSONStrict`, Rust `<t>_from_json_strict`
and Java `<t>FromJsonStrict`. Config files, and every other caller of the
lenient `<T>FromJSON` / `<t>_from_json` / `<t>FromJson`, keep ignoring keys
they do not know, and read a field, or a oneof, given a second time as `null`;
they refuse everything else listed above. A request field must therefore be
added to a server before any client sends it.

A c2s RPC whose REST route is a browser form target, such as an identity
provider's `form_post` callback, declares `rest_browser`:

```protobuf
rpc BrokerFormPostCallback(FormPostCallbackRequest) returns (FormPostCallbackResponse) {
  option (spec.rest_browser) = {form_body: true, redirect_field: "redirect_url"};
}
```

- `form_body` makes the route accept an `application/x-www-form-urlencoded`
  body as well as JSON. Each pair becomes a string value keyed by proto field
  name. A key sent twice gets a 400. A key the request does not declare is
  ignored, on a form or a JSON body, because an identity provider posts
  parameters the request does not declare.
- `redirect_field` names a singular string field of the response. The route
  answers `303 See Other` with `Location` set to that field and
  `Cache-Control: no-store`, instead of JSON.

Both are emitted into the generated route table (Rust
`rest_dispatch::RouteInfo` `form_body` / `redirect_field`, Go
`restdispatch.RouteInfo` `FormBody` / `RedirectField`, Java
`RestDispatch.RouteInfo` `formBody` / `redirectField`; the redirect field is
spelled as its proto3 JSON name in all three) and carried out by its
`form_body_to_json` and `redirect_response` (Rust), `FormBodyToJSON` and
`RedirectResponse` (Go) or `formBodyToJson` and `redirectResponse` (Java),
which a REST host calls. Generation refuses the option on a streaming RPC, on
an RPC with no c2s REST route, and when `redirect_field` is missing from the
response or is not a singular string.

---

## Governed RPC Verbs

RPC method names should be `Verb<Noun>` with a canonical verb from the tacplus
registry. The verb defines the method pattern, static access kind, retry
posture, audit meaning, and entitlement capability. Do not invent synonyms for
existing patterns, and do not overload one RPC so a branch changes its
capability, for example a read method that conditionally writes.

Core verbs:

| Verb | Pattern | Access | Use |
|------|---------|--------|-----|
| `Get` | `GET` | `READ` | Fetch one resource by identity |
| `List` | `LIST` | `READ` | Collection read declared with `method_collection` |
| `Watch` | `WATCH` | `READ` | Snapshot/delta change stream |
| `Create` | `CREATE` | `WRITE` | Bring durable resource state into existence |
| `Update` | `UPDATE` | `WRITE` | Modify an existing resource |
| `Delete` | `DELETE` | `WRITE` | Remove resource state |

Action verbs: `Mint`, `Revoke`, `Authorize`, `Send`, `Publish`, `Subscribe`,
`Broker`, `Execute`, `Cancel`, `Retry`, `Reset`, `Ping`, `Proxy`, and `Merge`.

Agent verbs: `Generate`, `Embed`, `Classify`, `Rank`, `Assist`, `Guard`, and
`Evaluate`.

Known synonyms such as `Search`, `Query`, `Fetch`, `Add`,
`Remove`, `Logout`, `Summarize`, and `Rerank` are rejected with canonical
rename guidance. (`Subscribe` and `Broker` are *canonical* action verbs, not
synonyms — a bidi/stream subscription is `Subscribe<Noun>`, not `Watch<Noun>`.) If a real operation does not fit the closed set, document the
new pattern and update tacplus instead of hiding the distinction in consumer
code.

Migration guidance:

- Rename folded verbs to their canonical form: `Search`/`Query`/`Find`/`Filter`
  become `List`, `Fetch`/`Load` become `Get`, and `Add`/`New` become `Create`.
- Match the wire shape to the verb: `List` requires `method_collection`
  (`SNAPSHOT` or `PAGE`), `Watch` requires a server-streaming
  `method_collection` with `WATCH`, and client/bidirectional streams must use
  action or agent verbs.
- Treat the classifier error as the source of truth. Do not rely on missing
  `registry.json` fields or package-wide entitlement wildcards as a migration
  bridge; generation now fails before those artifacts are emitted.

`registry.json` exposes the resolved fields on each `RpcInfo`: `rpc_verb`,
`rpc_noun`, `method_pattern`, `access_kind`, `verb_class`,
`entitlement_scopes`, `retry_policy`, `capability_scope`, `verb_definition`,
`verb_boundary`, `audit_meaning`, `rejected_verbs`, `allowed_patterns`, and
`handler_shape`.

---

## Tags

tacplus embeds `sys/tags.proto` for Kubernetes-style tag sets and selectors.
Tags are runtime model data, not compiler annotations, so they live outside
`sys/spec.proto`. Import `sys/tags.proto` when a service needs portable
key/value grouping or selector matching:

```protobuf
import "sys/tags.proto";

message Workload {
  string id = 1;
  tags.TagSet tags = 2;
}

message ListWorkloadsRequest {
  tags.TagSelector selector = 1;
}
```

The embedded proto shape is:

```protobuf
package tags;

message TagSet {
  map<string, string> tags = 1;
}

message TagSelector {
  map<string, string> match_tags = 1;
  repeated TagSelectorRequirement match_expressions = 2;
}

message TagSelectorRequirement {
  string key = 1;
  TagSelectorOperator operator = 2;
  repeated string values = 3;
}

enum TagSelectorOperator {
  TAG_SELECTOR_OPERATOR_UNSPECIFIED = 0;
  TAG_SELECTOR_OPERATOR_IN = 1;
  TAG_SELECTOR_OPERATOR_NOT_IN = 2;
  TAG_SELECTOR_OPERATOR_EXISTS = 3;
  TAG_SELECTOR_OPERATOR_DOES_NOT_EXIST = 4;
}
```

`sys/` and `chassis/` are reserved tacplus namespaces: `sys/` holds the embedded
declarative proto primitives (import `sys/spec.proto`, `sys/tags.proto`, etc.),
and `chassis/` holds the generated runtime machinery. Tacplus owns and injects
both — a proto authored under `sys/` or `chassis/` in your source tree is
rejected at build time. Import from `sys/`; never author files there.

Generated package locations follow the embedded library convention. Proto-derived
types live under the declarative `sys/` namespace (emitted as `types/sys/...`);
the runtime machinery (helpers and library code) lives under the `chassis/`
namespace, separated from the declarative types:

- Go: protobuf types in `types/sys/tags`, helpers in `chassis/tags`.
- Java: protobuf types in `{package}.types.sys.tags`, helpers in
  `{package}.chassis.tags`.
- Rust: protobuf types under the generated `types::sys::tags` module, helpers
  in the generated `chassis/tags` crate.
- Python: protobuf types under `types.sys.tags`, helpers in `chassis.tags`.
- TypeScript: protobuf types in the generated `types/sys/tags` package, helpers
  in the `chassis/tags` package.

The generated runtimes include helpers for:

- subset checks: every key/value in one `TagSet` exists in another;
- selector matching: `match_tags` plus `match_expressions`;
- explicit key/value and selector validation.

Subset helpers return true when every key/value pair in `want` exists with the
same value in `have`. Empty `want` returns true. Empty or absent `have` matches
only empty `want`. Extra tags in `have` are ignored.

Selector semantics follow Kubernetes:

- `match_tags` is equivalent to an `In` expression with one value;
- all requirements are ANDed;
- `In` requires a present key whose value is in `values`;
- `NotIn` matches when the key is missing or its value is not in `values`;
- `Exists` matches any present key and takes no values;
- `DoesNotExist` matches an absent key and takes no values.
- `UNSPECIFIED` is invalid and validation fails loudly on it.

Validation is explicit. Matching helpers do not validate keys or selectors
implicitly, so callers can separate "is this selector well-formed?" from "does
this selector match these tags?" Validation follows Kubernetes label syntax:

- Key: optional DNS-subdomain prefix plus `/`, then a required name segment.
- Name segment: 1-63 characters, alphanumeric at both ends, with `-`, `_`, and
  `.` allowed between.
- Value: 0-63 characters; when non-empty, it follows the same boundary and
  character rules as the key name segment.
- Kubernetes-reserved prefixes are not reserved by tacplus unless a future
  tacplus-owned prefix policy says otherwise.

---

## State System

### service_state

A message annotated with `(spec.service_state)` becomes a state root — a named partition of distributed state:

```protobuf
message MyServiceState {
  option (spec.service_state) = {label: ["myservice"], export: true};

  Config config = 1;

  repeated Session sessions = 2 [(spec.indexed) = true];
}

message Session {
  string id = 1;
  // In a collection, the state store computes TTL = exp - now and auto-evicts
  // the entry on expiry. epoch_expiration is for int64 collection fields only.
  int64 expires_at = 2 [(spec.epoch_expiration) = true];
}
```

Every message-typed field of a state root is a **boundary** — stored independently
and convergent (lockless, last-writer-wins / append-only). The repeated `label`
field routes the state to its backing store services. The `export` flag makes the state available
for read-only import by other services; `export_to` narrows it to the packages it names (see
[Cross-Service State Access](#cross-service-state-access)).

tacplus generates:

- A **gRPC state service** with Get/Set/Watch/Delete RPCs for every boundary
- **state boundary bindings** for each boundary field
- **Typed client wrappers** so other services access state through generated accessors
- **Watch streams** — live subscriptions that push state changes to subscribers

### Boundary Types

Fields within a state root can be:

| Type | How to Declare | Behavior |
|------|----------------|----------|
| **Singleton** | Non-repeated field | One value per service. Singleton: a single value, no entry key. |
| **Collection** | Repeated field with `(spec.indexed)` on one sub-field | The indexed field is the entry key. |
| **Queue** | `(spec.queue) = true` | FIFO delivery. One consumer gets each item. |
| **Priority Queue** | `(spec.priority_queue) = "severity"` | Consumed in priority order. |
| **Topic** | `(spec.topic) = true` | Pub/sub. Every subscriber gets every message. |
| **View** | `(spec.view_sources)` or `(spec.view_member)` | Read-only union of multiple collections. |

A topic's state service declares two bidi-streaming RPCs, `PublishTo<Field>`
(the topic message in, `eventbus_support.PublishResponse` acks out) and
`SubscribeTo<Field>` (`eventbus_support.SubscribeRequest` in,
`<Root><Field>SubscribeRecord` records out: EventBus metadata and the payload).
The generated state client wraps them. In Go, `<Field>().Publish(ctx, msg)`
publishes one message and returns the broker's ack, and
`<Field>().Subscribe(ctx, req)` sends `req` (nil for the defaults) and returns
the stream: `Recv` the records, `Send` later flow control, and cancel `ctx` to
end the subscription. A read-only client has no `Publish`.

### Cross-Service State Access

**1. The owning service exports its state:**

```protobuf
message OwnerState {
  option (spec.service_state) = {label: ["ownerservice"], export: true};

  OwnerRecord current_record = 1;
}
```

**2. The consuming service imports the needed field at field level:**

```protobuf
message ConsumerState {
  option (spec.service_state) = {label: ["consumerservice"]};

  ownerservice.OwnerRecord current_owner_record = 1 [
    (spec.state_import) = "ownerservice.OwnerState.current_record"
  ];
}
```

tacplus derives the imported state root from the field-level projection, then
generates read-only typed accessors (Get/Watch) for imported state. The
projection currently supports singular message fields. The consuming service
never gets Set/Delete — imports are always read-only. The
access is enforced server-side: the backing store validates the caller's token
against the proto-declared permissions. Writing a custom gRPC client to call
the raw Set RPC will fail.

**3. Optionally, the owner names who may import it.** `export: true` alone lets
any package import the root, tenant-owned ones included. `export_to` lists the
proto packages allowed to:

```protobuf
message DeploymentState {
  option (spec.service_state) = {label: ["kernel"], export: true, export_to: ["admiral"]};

  DeploymentConfig redacted = 1;
}
```

- A `state_import` or file-level `state_imports` of the root from a package the
  list does not name fails generation, naming the importer, the root and the list:
  `consumer.proto: field ConsumerState.deployment in package "acme" imports state
  root "kernel.DeploymentState" (declared in kernel/deploy.proto), whose export_to
  is ["admiral"]; "acme" is not listed`.
- The root's generated state service authorizes (`auth_services`) the owner and
  the listed importers in the build only, never an unlisted one.
- With no `export_to`, `export: true` means what it always has.
- `export_to` requires `export: true`. Each entry is a proto package name, listed
  once, and not the owner's own package. A package absent from this build is
  accepted: the importer may be built in another project.
- A root with `(spec.topic)` boundaries may not set it: an exported topic root is
  a client-reachable event surface that `export_to` does not narrow. Put the
  restricted state in a root of its own. Likewise `export_to` does not govern the
  tenant-pinned config reads below, nor the canonical backing store, which holds
  every partition RW.

What it binds: the check runs in the builds that see the owner's proto as the
owner wrote it. The owner's generated server authorizes only the listed
importers, and an importer's build refuses to import from an unlisted package.
It does not stop a party who edits their own copy of the owner's proto from
compiling an import; that party's calls are then refused at runtime by the
owner's server.

### Fleet Deployment Config Held in a State Root

Mark a direct field of a `(spec.service_state)` message with
`(spec.deployment_config) = true` when the owner writes fleet config in-process
at startup or during an authorized pipeline apply. The generated state-plane
policy grants no caller network write access to **any field of that root**.
Reads and watches follow the root's usual policy. A direct field whose message
type carries `(spec.grpc_config)` gives the root the same protection, including
the per-service config state that tacplus injects.

Generation rejects `(spec.instance_keyed)`, `(spec.disable_auth_message)`, and
`(spec.boundary_callers)` on these roots because each would permit network writes.

### Per-Tenant Config Held in a State Root

A tenant's per-service configuration — the generated `tenant_config.TenantConfig`,
one field per `(spec.config_slice)` — may be held by an exported state root as
a collection keyed by tenant:

```protobuf
message TenantConfigEntry {
  string                     tenant_name = 1 [(spec.indexed) = true];
  tenant_config.TenantConfig config      = 2;
}

message ConfigState {
  option (spec.service_state) = {label: ["kernel"], export: true};
  repeated TenantConfigEntry tenant_configs = 2;
}
```

Every service owning a slice of that TenantConfig is then subscribed read-only
to that one collection — no `state_import` needed — and holds a
**tenant-pinned** read of it, enforced by the serving side:

- a caller in exactly `/tenants/<t>` sees only its own entry, keyed either
  by the bare tenant name `<t>` or by the tenant's namespace `/tenants/<t>`
  (kernel keys `tenant_configs` by namespace); both name the same tenant, so
  neither form reaches another tenant's entry. A Get/ContainsKey of another
  key is `PERMISSION_DENIED`, and GetAll/KeySet/Size/Watch/Query/WatchQuery
  carry only its own entry;
- a caller in `/system` (or below) sees every tenant's entry;
- a caller in any other namespace is `PERMISSION_DENIED`;
- every entry it receives is projected to the key and its own slice — another
  service's slice never reaches it.

The grant covers that collection's read RPCs only: nothing else of the root and
no write. The owner and services declaring a whole-root `state_import` keep
their access unchanged. The item needs a singular string `(spec.indexed)` key
and exactly one singular TenantConfig field; any other shape that holds a
TenantConfig fails generation. The Go and Java state-service wrappers render
the filter; a store implemented outside tacplus reads the grant from
`codegen-config.json` (`securityPolicies[].tenantPinnedReads`), never from
`boundaryGrants`.

The same grant covers a `(spec.grpc_config)` Config that holds the TenantConfig
in a `map<string, tenant_config.TenantConfig>` field (the owner's injected
`<Owner>ConfigState` service): each slice owner is subscribed read-only to the
Config and is an allowed caller of its `GetConfig` and `WatchConfig` only —
never `SetConfig`. A pinned caller receives the Config reduced to that map, the
map reduced to the tenants above, each entry projected to its own slice; the
Config's other fields are the owner's and never leave it. The Config must hold
exactly one such map with a string key, directly (not inside a wrapper message);
any other shape that holds a TenantConfig map fails generation.

### Per-Tenant Config Pushed to Its Owner (in progress)

A tenant-scope slice can instead be pushed from each tenant to its owner
(tacplus#927; tacplus-dev/roadmap `decisions/skipper-and-admiral-2026-11-01.md`,
addendum 2026-11-19). The tenant's settings live in its own record store, and
the owner, a `/system` service, holds them in memory only:

```protobuf
message KernelTenantSettings {
  option (spec.config_slice) = {
    scope: CONFIG_SLICE_SCOPE_TENANT, service_name: "kernel",
    delivery: CONFIG_SLICE_DELIVERY_PUSH
  };
  signin.Tenant signin = 1;
}
```

A pushed slice is not a field of the generated `TenantConfig`, and no state
root holds it. Its identity on the wire is its owner's registered
`tenant_slice_field` (`tacplus registry register NAME --tenant-slice`). The
owner's durable `TenantConfig` slice, if it has one, keeps the same number in
`TenantConfig`, which is a different contract. Generation refuses the following:

- `CONFIG_SLICE_DELIVERY_PUSH` on a project-scope slice;
- a pushed slice whose owner has no registered `tenant_slice_field`, in a lock or
  a legacy registry alike. A build never assigns this number;
- a pushed slice whose owner is tenant-owned (`(spec.service).tenant_owned`):
  the push goes from a tenant to a `/system` service;
- a second pushed slice for one owner.

The wire is `sys/configpush.proto` (see The Sys Contract a Fleet Provides): one
stream for each tenant and owner, which opens with a snapshot and then carries
each new version. The owner refuses a version that is not newer than the one
it holds, and admits only the tenant's own record store. Its comment is the
contract.

The owner's receiver is generated in Go, Java and Rust (API.md, Pushed Tenant Config Slices):
the ServiceManager serves `configpush.ConfigPush` beside the service and holds
each tenant's slice in memory, read through `sm.ConfigPush().KernelTenantSettings(tid)`,
(Java: `sm.configPush().kernelTenantSettings(tid)`; Rust: `sm.config_push().kernel_tenant_settings(tid)`),
which is false (null, None) until the tenant's first snapshot arrives. The `Handler` then
implements `HoldsTenant(ctx, tid)` (Java: `holdsTenant(tid)`; Rust: `holds_tenant(tid)`), the
owner's tenant registry, which admits a tenant's record store.

The publisher's engine is generated in Go, Java and Rust (`chassis/configpush`: Go
`configpush.Publisher`, Java `ConfigPushPublisher`, Rust `configpush::Publisher`; API.md,
Pushed Tenant Config Slices). The record store feeds it each change of a slice at the revision
the store gave the write. It holds one stream to each owner it holds a slice of. It sends a
snapshot when the stream opens and then each newer version, never an older one. After any end
of the stream (a break, the owner's restart, a refusal) it opens the stream again on the
jittered reconnect schedule and sends the snapshot again.

A tenant's record store (a tenant-owned `(spec.record_store)`) holds the publisher in its
ServiceManager: `sm.ConfigPushPublisher()` (Java: `sm.configPushPublisher()`; Rust:
`sm.config_push_publisher()`). Its owners are every service its registry gives a
`tenant_slice_field`, by that field: the store's run never holds an owner's proto, so it cannot
tell a pushed slice from a `TenantConfig` one. A field the store feeds is pushed, and an owner
that serves no `configpush.ConfigPush` refuses the stream, which the publisher retries on its
schedule. Each owner's stream goes on a connection to the owner's label, its endpoints from
service health, with a token for that owner. The store's own code feeds it each acked write of
a slice, `Put(field, revision, value)` or `Remove(field, revision)`, and every slice it holds
again after a restart. A store implemented outside tacplus reads the same owners from its
`codegen-config.json` (`configPushOwners[]`, `{sliceField, owner}`): each stream's token is for
its owner.

A store that declares `(spec.record_store) = {config_push: true}` feeds it itself. Its record
plane then carries the sys record `configpush.TenantSliceRecord {slice_field, value}`, keyed by
the slice's registered field. By default the trait's peer audience writes the slice through
the S2S record plane. A store can give the slice its own credential-facing write grant by
naming an entitled C2S service it hosts. Tacplus generates `CreateTenantSliceRecord`,
`UpdateTenantSliceRecord`, `DeleteTenantSliceRecord`, and `GetTenantSliceRecord` on that service. The peer plane
retains its reads and watch and reserves the retired `Apply` case numbers.
The store's ServiceManager watches the slice through its own `WatchTenantSliceRecordChanges` (the
Handler is called with no caller) and pushes each acked write at its revision, a delete as
absent. After any end of that watch it watches again from the snapshot. Generation refuses
`config_push` on a store that is not tenant-owned, or that no `(spec.trait)` hosts a record
plane on:

```protobuf
option (spec.service) = {name: "stratum", tenant_owned: true};
option (spec.record_store) = {no_bus_ingest: true, config_push: true};
```

For example, a store proto in package `stratum` can declare the writer this way:

```protobuf
option (spec.record_store) = {
  no_bus_ingest: true, config_push: true,
  config_push_writers: {c2s_service: "stratum.SliceWriter", auth_actors: ["skipper"]}
};
service SliceWriter {
  option (spec.service_c2s) = {auth_entitled_users: true};
}
```

A tenant admin or a test client of that tenant writes settings through the tenant API.
The client needs the exact grant for the operation in the target tenant. Package and
capability wildcards do not grant these writes. The writer refuses callers outside the
tenant, including parent namespaces, the platform, products and other tenants. The fleet
pipeline never supplies tenant settings.

To create settings, use `STRATUM_SLICE_WRITER_CREATE_TENANT_SLICE_RECORD` for the writer's
audience. Send the target tenant ID and the encoded slice to
`CreateTenantSliceRecord`. The store inserts the row at its slice field and returns
`ALREADY_EXISTS` if that key is present. To read settings, call `GetTenantSliceRecord` with
the get grant (`..._GET_TENANT_SLICE_RECORD`), target tenant ID, and slice field: it returns
the slice and its revision, or `NOT_FOUND`. To replace existing settings, call
`UpdateTenantSliceRecord` with the update grant. To clear settings, call
`DeleteTenantSliceRecord` with the delete grant, target tenant ID, and slice field. The store
publishes the deletion on its change feed. Each handler returns the positive revision and
durability acknowledged by the store.
An update and a delete must name `expected_revision`, the revision they were made against
(from `GetTenantSliceRecord` or the last write), so two admins editing one slice never lose
an update silently (tacplus#1275). The generated wrapper refuses a request without one
(`INVALID_ARGUMENT`). The store compares it with the entry's current revision under the
entry's lock and refuses a stale one (`ABORTED`) without writing; nothing retries, so the
caller reads again and decides. A store implementing the handler must make that comparison
and the write one atomic step. There is no field mask: the slice is opaque bytes, written
whole.
The generated wrapper checks the instance route and enforces the LOCAL durability floor.
Optional `auth_actors` entries name delegates allowed to use an entitled user's token.
An omitted list permits direct callers only.

### Views Across Boundaries

`view_member` aggregates collections across state roots into a single read-only view:

```protobuf
// In ServiceA's state
repeated jwk.Jwk verifying_keys = 1 [
  (spec.view_member) = "JwkVerifyingKeysView"
];

// In ServiceB's state
repeated jwk.Jwk verifying_keys = 1 [
  (spec.view_member) = "JwkVerifyingKeysView"
];
```

tacplus generates a `JwkVerifyingKeysViewService` with Watch/Get RPCs that unions both collections through a single Watch stream.

Views serve two purposes: they expose a single read surface of the same type across multiple producing services, and they let consumers bind against a typed interface without knowing specific implementation details of each producer. The same-type restriction is intentional — views are not arbitrary mashup layers.

### Persistence and Eviction

| Annotation | Effect |
|------------|--------|
| `(spec.persistence) = true` | Requests boundary durability. **No store implements it today** — kernel is in-memory coordination and holds no durable user data, and generated state clients write nothing to local disk. On a **kernel-labelled** state root it is a generation error: *durable data belongs in stored records* (use `(spec.record)` + `(spec.record_store)`). Elsewhere it is accepted and carried descriptively to `registry.json` (`BoundaryInfo.persistence`) for a future store to act on. Unrelated to typed disk persistence, which is keyed off `(spec.service_store)`. |
| `(spec.eviction_max_size) = 5000` | Bounds the number of entries the generated Go state wrapper will accept for the boundary. |
| `(spec.epoch_expiration) = true` | An int64 field inside a **collection item** is treated as a Unix epoch expiry timestamp; the state store computes TTL at write time. The future and within-a-year check runs when the value is written or accepted on the wire, not when a stored copy is loaded from disk: stored data ages, so a restarted service loads an expired record and its owner retires it. On a scalar state-root field it is rejected at generation time. On an int64 inside a singleton-only boundary message it is accepted but ignored (documented carve-out — see spec.proto). |
| `(spec.instance_keyed) = true` | Server composes the entry key from the caller's token claims (`service_id@instance_id`), enforcing per-instance write isolation. |

`(spec.eviction_ttl_seconds)`, `(spec.eviction_max_idle_seconds)`, `(spec.eviction_policy)`, `(spec.eviction_max_size_policy)`, `(spec.sync_backup_count)` and `(spec.async_backup_count)` (and the `state_*` message-level defaults for the same three concerns) are declared in `spec.proto` but **not implemented** — no generator reads them. Generation rejects them rather than accept a retention or durability intent it will not honour. For per-entry expiry use `(spec.epoch_expiration)` on an int64 inside the collection item.

### Leader Election

Boundaries annotated with `(spec.leader) = true` participate in distributed leader election. Only the leader processes writes. Lease renewal and failover are generated.

### service_store

A message annotated with `service_store` becomes a durable key-value store backed by the state store with synchronous replication. Unlike `service_state` (convergent, Watch-based), `service_store` is:

- Write-with-quorum — writes acked only after replication to 2+ nodes
- Read-on-demand — no Watch streams, no client-side caching
- No boundary decomposition — the message IS the value

```protobuf
message CredPair {
  option (spec.service_store) = {label: ["myservice"]};
  string client_id = 1 [(spec.store_key) = true];
  Jwk public_key = 2;
}
```

tacplus generates Put/Get/Delete/List RPCs.

### Quorum Writes

Fields annotated with `(spec.quorum_write) = true` require a write to be durable on `(spec.min_durable_copies)` distinct nodes (default 2) before it is acked. Below that floor the write is refused with FAILED_PRECONDITION, never degraded; a single-node development tree declares `min_durable_copies: 1`. Valid on fields within `service_state` or `service_store` messages.

For a `service_store`, the generated disk helpers carry the store's floor (the strictest declared on any of its fields, since a row is written whole) and a gate the store's write path calls with the number of durable copies it can reach: `MinDurableCopies<Type>` / `Require<Type>Quorum(n)` (Go), `MIN_DURABLE_COPIES_<TYPE>` / `require<Type>Quorum(n)` (Java), `MIN_DURABLE_COPIES_<TYPE>` / `require_<type>_quorum(n)` (Rust). A store whose rows are partitioned across a cluster narrows its disk-log roll baseline to its own rows by implementing `diskstore.LocalRows` (Go, Java), or by overriding `Handler::<store>_local_rows` (Rust).

Java can also ship the redo log to a Google Cloud Storage bucket: set `grpcconfig.disk_persistence.archive` (`gcs_bucket`, `prefix`, `checkpoint_interval_seconds`, `segment_interval_seconds`, and `member`, a name that survives restarts such as the pod name, to archive under instead of the instance id) and pin `com.google.cloud:google-cloud-storage` in `dependencies.yaml` (2.76.0 or later: 2.75.0 resolves jackson-databind 2.18.3, with seventeen advisories). The SDK still declares guava 33.6.0-jre (GHSA-xxph-c9ww-hj94) and opentelemetry-api 1.62.0 (GHSA-ccrj-gw8r-854m): pin guava 33.7.2-jre and import the `io.opentelemetry:opentelemetry-bom` 1.67.0 under your build's `<dependencyManagement>` (Gradle: a platform or constraint), as `cross-test/lib/java-compile.sh` does. Restore uses `ArchiveRestore.restore`. A `RedoLog` a service opens itself is wired the same way with `DiskStoreArchive` (Go `AttachArchive` / `RunSchedules`, Rust `attach_archive` / `run_schedules`). The writer never deletes from the bucket: expire old segments and checkpoints with a bucket lifecycle rule whose age is well beyond `checkpoint_interval_seconds` (7 days or more for the daily default), because an age-based rule cannot tell that the newest checkpoint is the restore anchor and a shorter age deletes the live recovery chain. See `docs/API.md`, Archive to an object store.

### flock state (fleet-wide convergent state)

Kernel's state stays within its cluster. **flock** state spans the fleet: every
cluster holds a copy of each flock table, copies take writes on their own
(through a partition too), and they converge with no locks of any kind. Both use
the one state model; a flock table is a state root labelled `flock`, and moving
a root from kernel to flock is a label change plus merge rules. Design:
tacplus-dev/roadmap `items/flock-design-2026-10-28.md` and
`decisions/flock-panel-2026-10-28/SYNTHESIS.md` (tacplus#206). tacplus generates
the merge code; the flock service that runs the copies and gossips between them
is a follow-up.

```protobuf
import "sys/flock.proto";

message Link {
  string idp = 1 [(spec.identity) = true];        // idp + subject identify a link
  string subject = 2 [(spec.identity) = true];
  int64 added_ms = 3 [(spec.merge) = MERGE_RULE_MIN];
}

message Person {
  string key = 1 [(spec.store_key) = true, (spec.indexed) = true]; // flock creates it
  flock.Hlc created = 2 [(spec.merge) = MERGE_RULE_IMMUTABLE];   // the creation stamp
  flock.Hlc written = 3 [(spec.store_epoch) = true];             // the hybrid clock of the last write
  flock.DeletionMark deleted = 4 [(spec.deleted_flag) = true];   // the deletion mark
  uint64 generation = 5 [(spec.merge) = MERGE_RULE_MAX];
  string display = 6 [(spec.merge) = MERGE_RULE_LAST_WRITE];
  Profile profile = 7;                                           // merged field by field
  repeated Link links = 8 [(spec.merge) = MERGE_RULE_SET_REMOVE_WINS, (spec.unique) = true, (spec.assert_max_size) = 64];
  map<string, Device> devices = 9 [(spec.merge) = MERGE_RULE_SET_REMOVE_WINS, (spec.assert_max_size) = 64];
}

message Session {                                  // replaced whole: no per-field rules
  string key = 1 [(spec.store_key) = true, (spec.indexed) = true];
  flock.Hlc created = 2 [(spec.merge) = MERGE_RULE_IMMUTABLE];
  flock.Hlc written = 3 [(spec.store_epoch) = true];
  flock.DeletionMark deleted = 4 [(spec.deleted_flag) = true];
  string device_id = 5;
}

message PeopleState {
  option (spec.service_state) = {label: ["flock"], export: true};
  repeated Person people = 1 [(spec.persistence) = true, (spec.assert_max_size) = 100000];
  repeated Session sessions = 2 [(spec.persistence) = true, (spec.assert_max_size) = 100000,
                                 (spec.merge) = MERGE_RULE_LAST_WRITE];
}
```

**The shape.** Every field of a flock root is a boundary: a `repeated` entry
message with `(spec.persistence)` and `(spec.assert_max_size)`. Every entry has
four system fields: a string `(spec.store_key)` that is also `(spec.indexed)`
(flock creates it at random, never the caller), one `flock.Hlc` with
`(spec.merge) = MERGE_RULE_IMMUTABLE` (the creation stamp flock sets, which ranks
duplicates), a `flock.Hlc` `(spec.store_epoch)` (the hybrid clock of the last
write) and a `flock.DeletionMark` `(spec.deleted_flag)`. tacplus adds the merge
metadata, `flock.Meta flock_meta = 100000`, to every entry message. Readers use
`(spec.state_import)` and the same generated state clients and Watch as for
kernel. `flock` is a well-known routing label, like `kernel`.

**Merge rules.** Generation refuses a flock root with a field that has no rule.

| Rule | Field | Merge |
|---|---|---|
| `MERGE_RULE_IMMUTABLE` | singular scalar, enum, bytes, `flock.Hlc` | set once; two copies that set it differently are a conflict, kept in `flock_meta.conflicts`, which fails closed |
| `MERGE_RULE_MIN` / `MERGE_RULE_MAX` | singular integer or string | the smallest / largest value set (an unset value takes no part) |
| `MERGE_RULE_LAST_WRITE` | any non-map field | the value of the newest write, by hybrid clock |
| `MERGE_RULE_SET_ADD_WINS` / `MERGE_RULE_SET_REMOVE_WINS` | repeated scalar, repeated message, map of messages | a set with causal metadata: each add and remove is an op with its own clock time that names what it saw, so a re-add after a remove and the removal of a device both survive any delivery order; an add concurrent with a remove wins under ADD_WINS and loses under REMOVE_WINS |
| *(none)* | singular message | merged field by field; its fields need rules |
| `MERGE_RULE_LAST_WRITE` on a boundary | the entry | the newer entry replaces the whole entry (its fields take no rules) |

A set of messages names its elements' identity with `(spec.identity)` (at least
one field); a map's key is its identity. An element's other fields merge by MIN,
MAX or LAST_WRITE. `(spec.unique)` on a set field says no two live entries share
an element. A merge rule never changes once released: the first generation pins
each rule in the proto source's `registry.yaml` (`flock:`), and a later
generation that changes one fails.

**Generated helpers** (Go, Rust, Java; API.md, Flock):

- `merge(a, b)`: two copies of one entry, two arguments only. It is commutative,
  associative and idempotent over whole entries plus marks, so more copies are a
  fold.
- `merge_entries(a, b, at)`: two different entries that are one. The older (by
  creation stamp, then key) survives, whatever the order and on whatever copy,
  and absorbs the other in a full join, removals included; the other is returned
  with a `MERGED` mark into it. Re-apply it whenever new state for the loser
  arrives.
- The unique check: a conflict seen on a **local write is refused**
  (`check_unique`); two live entries that gossip brings together sharing an
  element **merge only in the partition race** (both were created with the
  element, within the window: `overlap` says `AUTO_MERGE`), and **any other
  overlap is quarantined**: no use of that element, an alert, and a person
  resolves it with proof. An entry is created with an element when the add's
  clock time is the entry's creation stamp.
- Writers per field path (`set`, `add`, `remove`, `put`, `purge`), which keep
  the clock stamps and ops; the deletion mark helpers; and a digest (SHA-256 over
  the canonical encoding) that is equal on two copies exactly when they hold the
  same entry, in every language.

**Purging a removed set element** (tacplus#1260). A remove keeps the element's
identity (its `(spec.identity)` values or map key) and every add's payload in
`flock_meta`, on every copy. When that history must go (an account's link
subjects and device keys on deletion, a deleted tenant's name), remove the
element, then call the field's `purge` writer (`FlockPurge<T><Path>(e, v, at)`,
same arguments as `remove`). It refuses a live element (`FAILED_PRECONDITION`);
otherwise it deletes every op of the element and keeps only their dots (clock
time and copy id: no part of the key, no hash of it) in
`flock_meta.sets[].purged`. Those dots replicate with the entry: each copy that
merges it drops the element's ops, and any op that follows them (an update, a
re-add or a remove made by a copy that held the element and had not yet seen the
purge), so nothing comes back and the copies converge. An add of the same key
made after the purge, or by a copy that never held any op of the element, is a
fresh element: nothing remembers the key to refuse it, so a caller that must keep
it out refuses the write itself (a marked entry is refused by `live`) and purges
again if one appears. A `merge_entries` loser keeps its own op sets: remove
and purge the element there too. To erase the history of every removed element
of a field without naming them (an account's earlier unlinked links, on
deletion), call `FlockPurgeRemoved<T><Path>(e, at)`. Use either only once every
copy runs a tacplus with it: an older copy's merge does not keep `purged`.

**Deletion marks.** A mark (`DELETE_REASON_MERGED`, `_USER`, `_EXPIRED`) wins
every merge and is never undone, and a marked entry is refused at once (`live`):
a MERGED one names its survivor (`redirect`), the others are gone. Two marks are
ordered deterministically (USER over MERGED over EXPIRED; for MERGED, the oldest
target, then the target key; then the earliest), and a redirect only ever points
to an older entry, so a chain has no cycle. A mark is purged once **every** copy
in the membership list has acknowledged it (`ack`, `purge_ready`), and a copy
drops replicated state older than `FLOCK_MAX_MESSAGE_AGE_MS` (10 minutes), so a
message in flight cannot bring a purged entry back. A copy absent for more than
30 days (`must_rebuild`) is wiped and rebuilt from its peers, never merged. A
MERGED entry's redirect stub lasts for the longest credential lifetime, which the
runtime passes to `stub_expired`.

**The clock.** `(spec.store_epoch)` on a flock entry is a hybrid logical clock
(`flock.Hlc`: wall milliseconds, a counter, the copy). The generated clock's
`now()` is later than everything the copy has made or seen; `observe(remote)`
refuses a time more than `FLOCK_MAX_SKEW_MS` (60 s) ahead of local time without
moving the clock, and the write is held until local time catches up.

`cross-test/flock` (`just flock`) runs, in every language, the per-schema
property tests, a deterministic multi-copy simulation (random delivery order,
partitions, purges, a far-ahead clock, a long absence; it checks convergence, no
resurrection and no redirect cycles) and a cross-language vector of digests.

### Commands

Fields annotated with `(spec.command) = true` become mutation RPCs on the state service. The field type is the request message; the response is always `google.protobuf.Empty`. Use `boundary_callers` to restrict which services can invoke the command cross-namespace.

### Automatic TLS (auto_tls)

State roots can opt into automatic TLS certificate lifecycle:

```protobuf
option (spec.service_state) = {label: ["myservice"], auto_tls: TLS_KEY_TYPE_ED25519};
```

tacplus generates a bidi stream subscription to the token minting service's TLS cert endpoint. The service generates keypairs locally; the signing service delivers certs, triggering renewal at half-life.

### Event Bus Integration

State roots can declare event-bus topic subscriptions:

```protobuf
option (spec.subscribe) = {source: "producer.ProducerState.event_stream"};
```

And expose topic RPCs through the API gateway:

```protobuf
option (spec.service_event) = {label: "eventbus", export: true};
```

### File-Level Service Identity

Every service proto declares its identity at file level:

```protobuf
option (spec.service) = {name: "identity", store: true};   // backing store service
option (spec.service) = {name: "gateway", gateway: true};  // API gateway (browser TLS)
option (spec.service) = {name: "dashboard"};               // application service
```

The `name` is the canonical service identity used across the mesh. `store: true` declares a backing store service. `gateway: true` changes TLS handling to use public certificates (for browser-facing TLS termination).

### File-Level Contract Identity (vservice, trait)

A proto file can instead declare a **contract** — not a process, but a named surface
that some physical service implements and that callers are entitled against by that
name. Two options carry the same identity shape (a canonical name used as the
entitlement key, plus an optional `id` — the stable `TokenEntitlements` field
number for that contract):

```protobuf
option (spec.vservice) = {id: 30, name: "telemetry"};   // a DATA contract
```

```protobuf
option (spec.trait) = {                                     // an RPC contract
  name: "query"              // entitlement key AND the audience callers authenticate against
  host: "recordstore"            // routing label of the physical implementor
  s2s_service: "RecordMap"   // emitted peer-facing service name
  c2s_service: "RecordQuery" // emitted client-facing service name
  auth_services: ["argus"]   // peer identities allowed onto the S2S half
};
```

`host` becomes the `(spec.service_s2s)` / `(spec.service_c2s)` `label` on the emitted
services, so the gateway dials the host — but the audience the caller's token is
checked against is `name`, never the host label. **The audience is the contract, not
the implementor**, so a second implementor of the same trait needs no client change.
A `label` that no loaded service serves fails generation, and so does a `label` on a
file that declares no trait.

Everything the surface needs is in the declaration rather than in generator source:
delete the file and the surface is not generated at all. `query` is the shipped
example — it asks the record store for the record query plane; see
[`RECORD_EVENT_MODEL.md`](RECORD_EVENT_MODEL.md).

---

## Auth System

### Service-Level Auth Annotations

**`service_s2s`** — declares a service-to-service gRPC service. Only authenticated service identities can call these RPCs. `label` names the physical service hosting a vservice or trait interface:

```protobuf
service InternalAdmin {
  option (spec.service_s2s) = {};
}

service RecordStoreHosted {
  option (spec.service_s2s) = {label: "recordstore"};
}

// The caller list belongs to the fleet, not to this contract: the fleet build
// fills it with every fleet service that declares (spec.grpc_s2s_client) of
// this service. A standalone build admits no callers.
service ModelEgress {
  option (spec.service_s2s) = {auth_services_from_fleet: true};
}
```

`host_tenant_owned: true` says the service the `label` names is tenant-owned, for a surface generated without that service's proto in the run (a sys contract): its rpcs are tenant-routed and declare `(spec.rpc).route_field` (see "Tenant-owned services are routed by a declared field").

`auth_services_from_fleet` and a literal `auth_services` are mutually exclusive (`ValidateServiceSurfaces`). Use it for a service whose callers differ per fleet (a shared model-egress proxy: one fleet's product services, another fleet's doppelganger); the contract repo then never names one fleet's services.

For privileged S2S operations, set `option (spec.service_s2s) = {auth_services_from_fleet_allowlist: true};` on a dedicated service. Every method must declare `RPC_PRINCIPAL_SERVICE` with internal exposure, no flags and no method-level caller list. The fleet build requires both a named client declaration and an explicit grant. For example, a fleet can grant a hypothetical onboarding service access in `fleet.yaml` with

```yaml
s2s-allowlist:
  kernel.TenantProvisioning: [onboarding]
```

The onboarding service must also declare `option (spec.grpc_s2s_client) = {service: "kernel.TenantProvisioning"};`. A catch-all client declaration alone cannot qualify. An empty or absent list admits no callers. As with other fleet-stamped policies, the host must be fleet-built even if the list is empty.

**`service_c2s`** — declares a client-to-service gRPC service, exposed through the API gateway to end users. `auth_entitled_users` is the service-level default policy. `label` is the twin of the `service_s2s` one — it names the physical host for a trait's client-facing surface, while the audience the gateway checks the caller's token against stays the file's `(spec.trait).name`:

```protobuf
// Entitlement check applies to every RPC (the default C2S policy)
service Dashboard {
  option (spec.service_c2s) = {auth_entitled_users: true};
}

// A trait's client-facing surface: dialed at the record store, entitled against the trait
service RecordQuery {
  option (spec.service_c2s) = {auth_entitled_users: true, label: "recordstore"};
}
```

A service may declare only **one** caller surface (`ValidateServiceSurfaces`), so a contract that must serve both peers and users is two sibling services — which is why the `query` trait declares both an `s2s_service` and a `c2s_service`.

**`rpc`** — declares one RPC's call surface: who calls it (`principal`), where it
is reachable from (`exposure`), its non-exclusive protocol `flags`, the service
identities allowed to call it (`auth_services`), the request field carrying
the target namespace (`target_namespace_field`), and, on a tenant-owned service,
the request field carrying the target tenant (`route_field`, see
[Tenant-owned services are routed by a declared field](#tenant-owned-services-are-routed-by-a-declared-field)).
Everything that can legitimately
differ between two RPCs of the same service lives here:

```protobuf
service Auth {
  option (spec.service_c2s) = {auth_entitled_users: true};

  // Public endpoint (no token required at all)
  rpc Discovery(Req) returns (Resp) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_USER, exposure: RPC_EXPOSURE_EXTERNAL, flags: [RPC_FLAG_PUBLIC_NO_AUTH]};
  }

  // Any authenticated user, no entitlement check
  rpc Exchange(Req) returns (Resp) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_USER, exposure: RPC_EXPOSURE_EXTERNAL, flags: [RPC_FLAG_AUTH_ANY_USER]};
  }
}

service RestrictedAPI {
  option (spec.service_s2s) = {};

  // Only these two service identities may call
  rpc SensitiveOperation(Req) returns (Resp) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_SERVICE, auth_services: ["serviceA", "serviceB"]};
  }

  // Authenticates the caller from the request body, so no bearer token
  rpc Bootstrap(Req) returns (Resp) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_SERVICE, flags: [RPC_FLAG_SELF_AUTHENTICATES], auth_services: ["*"]};
  }
}
```

**One rpc for users AND listed services.** `auth_services` on a user rpc of a
`service_c2s` service adds those service identities to the users it already
admits. It is still one rpc on one surface, with one handler:

```protobuf
service Chat {
  option (spec.service_c2s) = {auth_entitled_users: true};

  // Entitled users post as today; the "assistant" service may post too.
  rpc CreateChatMessage(Req) returns (Resp) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_USER, flags: [RPC_FLAG_AUTH_ENTITLED_USERS], auth_services: ["assistant"]};
  }
}
```

A user token is authorized by its entitlements, a service token by
`auth_services` (matched against the token's location-agnostic service path, so
`"assistant"` matches every tenant's `assistant`), and an unlisted service is refused.
`"*"` admits service callers only. An ephemeral workload (a pigeon, minted as
`<service>/workloads/pigeon-<run_id>`) is admitted only by a pattern that names
`/workloads/`. Each generated server language exports the pattern for any pigeon,
`PIGEON_SERVICE_PATH` (Go `PigeonServicePath`, Rust/Python/Java/TypeScript
`PIGEON_SERVICE_PATH`), and a function that scopes it to one parent service:
`PigeonServicePathFor(service)` in Go, `pigeon_service_path_for(service)` in Rust and
Python, `pigeonServicePathFor(service)` in Java and TypeScript.
The calling service declares `option (spec.grpc_s2s_client) = {service:
"pkg.Chat"};` and uses the generated client. The handler's `Caller` is the
verified token's identity, so `(spec.principal)` / `(spec.namespace)` request
fields bind to the service's SPIFFE ID and its namespace, never to a value the
caller chose.

**A tenant-owned instance refuses another tenant at the door.** A token's `aud`
is the service name, which every tenant's instance of a `tenant_owned` service
accepts, so `target_namespace_field` (which only exists on RPCs that name a
target) cannot be the only tenant check. Every generated server language reads
the namespace of the instance's own service token at startup; when it is exactly
`/tenants/<t>`, the generated Authorizer refuses with PERMISSION_DENIED, before
any handler runs, every caller whose namespace is not at-or-above `/tenants/<t>`
and not `/system` or below (fleet-wide readers keep passing). A caller's
tenant is always the one of its namespace claim, never of its subject: since
kernel#23 a tenant-owned service's subject (its token's `sub` and its
certificate's SAN) is `spiffe://<td>/tenants/<tid>/services/<svc>`, while its
namespace claim stays `/tenants/<name>`, like its tenant's users'. A shared service's
instance, running in `/system`, is unchanged. An instance that cannot read its
own identity at startup fails to start rather than serve unpinned. That door is
the default policy, "members of the target tenant only"; an rpc that declares
`RPC_FLAG_ANY_TENANT` opens it to other tenants' **users**, so "any
authenticated user of any tenant may call this" is expressible (see the next
section).

When a tenant is recreated under the same name, its new instances refuse the old
incarnation's unexpired tokens (kernel#35). In every generated server language,
a tenant-owned instance compares the tid in its own service token's subject with
the caller's `tid` claim when the caller's namespace is the host tenant or below
it. A mismatch returns `PERMISSION_DENIED` with `stale tenant incarnation: the token's tid is not the tid of this instance's tenant "<host>"`.
The check skips comparison if either tid is missing. A shared `/system` instance
knows no tenant's current tid and skips the check. The claim names the top
tenant, so recreating a sub-tenant keeps the same tid (kernel#32).

On an entitled user RPC of a tenant-owned service, `RPC_FLAG_TENANT_EXPLICIT_GRANT`
requires the RPC's exact grant and a caller in the instance's own tenant namespace
(`/tenants/<t>`) or below it. No wildcard admits the call. A shared instance with
no tenant refuses it.

**S2S never crosses tenants** (tacplus-dev/roadmap
[`decisions/s2s-never-crosses-tenants-2026-10-31.md`](https://github.com/tacplus-dev/roadmap/blob/main/decisions/s2s-never-crosses-tenants-2026-10-31.md)).
A service calling another service is an edge fixed at build time, and the
allowed edges are tenant → `/system`, `/system` → `/system` and, technically,
`/system` → tenant. A tenant's service never calls another tenant's service:
cross-tenant traffic is C2S only, a user (or a delegate acting for one)
authorized by the target's policy. So a tenant-owned instance refuses another
tenant's **service** token (`sub_type` `service` or `workload`) at the door on
every rpc, an `RPC_FLAG_ANY_TENANT` one included (`PERMISSION_DENIED`, before
any handler runs, in every generated server language); the flag never admits
another tenant's service. The generated S2S client (Go, Java, Rust) holds the
same line before sending: a tenant's own service (its token's `sub_type` is
`service` or `workload` and its namespace is in `/tenants`) routes every call
to a tenant-owned service to its own tid, its token's `tid` claim. A call whose
route field is empty goes there, the field stamped with that tid; a call naming
another tid, or made with a token in a tenant that carries no `tid` claim, is
refused `PERMISSION_DENIED` before anything is dialled. A `/system` service, and
a user's token, still name the target tenant. Black-box member traffic stays inside the service's
own pods: a `(spec.member_port)` service's `grpcconfig.member_port.target_address`
must be loopback, and startup refuses any other.

### Tenant-owned services are routed by a declared field

The request says which tenant it is directed to; the token says who is asking;
whether it is allowed is policy at the target. So every rpc of a
`tenant_owned` service names the request field that carries the **target
tenant id**, and that field decides which tenant's instance receives the call,
and nothing else:

```protobuf
option (spec.service) = {name: "crew", tenant_owned: true};

message GetSkipperRequest {
  string tenant = 1;   // the target tenant's tid
}

service Crew {
  option (spec.service_c2s) = {auth_entitled_users: true};

  // Members of the target tenant only (the default door).
  rpc GetSkipper(GetSkipperRequest) returns (Skipper) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_USER, exposure: RPC_EXPOSURE_EXTERNAL, route_field: "tenant"};
  }

  // Any authenticated user of any tenant: a user may talk to another tenant's crew.
  rpc SendMessage(SendMessageRequest) returns (SendMessageResponse) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_USER, exposure: RPC_EXPOSURE_EXTERNAL, route_field: "tenant",
                         flags: [RPC_FLAG_AUTH_ANY_USER, RPC_FLAG_ANY_TENANT]};
  }
}
```

- **A tid** is exactly 8 characters of `[0-9a-z]`. All-digit ids are reserved for
  the platform, and no tenant holds one: the personal identity tenant, if the
  deployment declares one, has an ordinary tid (kernel#142). A tenant's instances carry it in their
  subject, `spiffe://<td>/tenants/<tid>/services/<svc>` (kernel#23); their
  namespace claim names the tenant by name, `/tenants/<name>`.
- **A caller's tid is its `tid` claim** (`JWT_PAYLOAD_TYPE_TID`, `sys/token.proto`).
  The namespace claim of a user, session or service token names its tenant,
  `/tenants/<name>`, never the tid, so kernel stamps the tenant's tid at mint as
  a claim of its own, on every token whose namespace is in a tenant, and none on
  a root or `/system` one (tacplus-dev/kernel#32). Where generated code needs
  the caller's own tenant (the MCP session and the client-facing record reader,
  below) it reads that claim only, through `TokenWrapper.GetTid`/`getTid`/`tid`
  and `serviceconnection.CallerTenant` (Go), `RouteTenant.callerTenant` (Java)
  or `tenant_route::caller_tenant` (Rust). It never derives a tid from the
  namespace, whatever the namespace spells, so a tenant whose name looks like
  another tenant's tid is still in its own tenant. A token with no `tid` claim,
  or one that is not a tid, is in no tenant there: the call is refused,
  `PERMISSION_DENIED` (#284).
- **Required.** Generation fails for an rpc of a tenant-owned service that does
  not declare `route_field` (`ValidateTenantRouting`, also run by the fleet
  build). This covers the service's own `service_s2s`/`service_c2s` services and
  any surface hosted on it through a `label`. The field must be a top-level,
  singular, plain (not `optional`) `string` of the request.
- **A contract generated without its host.** A hosted surface is known to be
  tenant-routed from its host's proto, when that is in the run. A contract whose
  callers generate without it declares it itself: `option (spec.service_s2s) =
  {label: "ledger", host_tenant_owned: true};`. Its rpcs then declare
  `route_field` like the host's own, in every run. `host_tenant_owned` requires a `label`, and when the host's
  proto is in the run it must declare `tenant_owned` (`ValidateHostTenantOwned`).
- **Refused at run time, never defaulted.** A call whose route field is empty or
  not a tid is refused with `INVALID_ARGUMENT` (HTTP `400` at the gateway's REST
  surface) before it is routed. It is never filled in from the caller's token,
  except by a tenant's own service's S2S client, which may only call its own
  tenant and stamps its own tid (above). A tenant with no healthy instance is `UNAVAILABLE`, never another tenant's
  instance. A tenant-owned instance also refuses, before the handler, a request
  routed to a tenant other than its own, the tid of its own subject, never read
  from its namespace claim (`PERMISSION_DENIED`; an instance whose subject
  names no tid serves no routed call).
- **The same rule everywhere.** The gateway's generated route table (one table
  for REST and the gRPC proxy) carries each route's field (name, JSON name and
  wire number). The REST dispatcher reads it from the decoded request, and the
  gRPC proxy reads it from the first request frame with the generated wire
  helper. Either one asks its `Dispatcher` for that tenant's connection. The
  generated S2S clients (Go, Java, Rust) keep one connection pool per tenant
  and send each call to the pool its route field names. The client-only
  targets (Python, TypeScript, Swift, C#) reach a tenant-owned service through
  the gateway and refuse an empty or malformed route field before sending. So
  a call routes the same way from outside the cluster as from inside it. A
  client-streaming or bidi stream is opened for one tenant: the S2S stream-open
  takes the tid, and every message on the stream must name it.
- **MCP: the model never sets the tenant.** The MCP session carrier of a
  tenant-owned service declares `mcp.McpRequest.tenant` as its route field.
  A session is opened in the caller's own tenant, its token's `tid` claim
  (a caller with none, such as a `/system` one, has no MCP session there,
  `PERMISSION_DENIED`). The carrier stamps
  each inbound frame's `tenant` from the token and refuses a frame that names
  another tenant (`PERMISSION_DENIED`); the MCP proxy stamps it from the token
  too, and never passes a client's value through. A tool's own route field is
  left out of its schema, a tool call that names it anyway is refused, and the
  generated dispatch fills it from the session tenant (Go, Java, Rust).
- **The record plane of a tenant-owned record store** is routed the same way.
  When the trait's `host` declares `tenant_owned`, every request of both halves
  of the generated plane (the query lifecycle, the write surface, `Apply`, and
  the shared `QueryHandle`, so a handle names its tenant) carries
  `string target_tenant = 15`, and every rpc declares it as its route field.
  The generated clients pool the store per tenant. The typed record readers
  take the tenant as their first argument. The client-facing reader
  (`(spec.record_read).c2s`) reads from its caller's own tenant, its token's
  `tid` claim, and refuses a caller with none (`PERMISSION_DENIED`). The store's instance refuses, whoever the caller is
  (`/system` included), a call routed to another tenant and an entry whose
  `(spec.store_namespace)` value is not in that tenant's namespace or below:
  the instance's own namespace claim, `/tenants/<name>`, since `target_tenant`
  is its subject's tid (`PERMISSION_DENIED`). A shared instance, which knows no
  tenant's name, holds the entry to `/tenants/<target_tenant>`. A record whose key or tenant field is itself named
  `target_tenant` fails generation on such a host. A shared record store's
  plane carries no route field (#207).
- **Platform services** (no `tenant_owned`) declare no route field, and
  `RPC_FLAG_ANY_TENANT` is refused there too. They are never addressed by
  tenant, and their generated code is unchanged.
- **Authorization is separate from routing.** Routing never implies
  `target_namespace_field`; that stays an authorization rule only. Who may call
  is the token, `auth_services`, entitlements, `target_namespace_field` and the
  tenant door: members of the target tenant (and `/system`) by default, users
  of any tenant with `RPC_FLAG_ANY_TENANT`, never another tenant's service.

`registry.json` carries `route_field`, `route_field_number` and `any_tenant` on
every rpc.

### Product services: `/products/<name>` (in progress)

A fleet's own product code runs between `/system` (tacplus.dev's platform only)
and the tenants, at `spiffe://<td>/products/<name>/services/<svc>`, once per
fleet (decision `products-layer-2026-11-08`; design
[roadmap/PRODUCTS_LAYER.md](../roadmap/PRODUCTS_LAYER.md), #475). The proto
declares it:

```protobuf
option (spec.service) = {name: "billing", product: "ledger"};

message RecordUsageRequest {
  string tenant = 1 [(spec.caller_tid) = true];  // the caller's token's tid, never the client's value
  int64 units = 2;
}
```

What this release checks, in the service's own build and again over the
fleet's merged protos:

- **The name** is `[a-z][a-z0-9-]{0,30}[a-z0-9]`, not a tid's shape (8 of
  `[0-9a-z]`: the product's namespace is `tac-<deployment>-<name>`, a tenant's
  shape) and not `system`, `tenants`, `products` or `tacplus`. `product` is
  exclusive with `tenant_owned` and `pinned_tenant`, and a sys contract never
  declares it.
- **The S2S edges.** A tenant may call a product, a product may call `/system`
  and its own product; a product never calls a tenant or another product, and
  `/system` never calls a product. Every edge a service declares
  (`(spec.grpc_s2s_client)`, a hosted surface resolved to its host,
  `(spec.record_read)`, a `state_import`, a literal `auth_services` caller)
  that the table refuses fails generation, naming both ends and the rule. The
  record plane is hosted at `/system`, but its rows are tenants' and the
  platform's: a product's `(spec.record_read)`, or its client of a record
  plane's S2S half, fails generation too.
  `all_grpc_s2s_clients` generates no client for a refused edge (on a product
  service: none for a tenant's, another product's or the record plane's S2S
  half; on a `/system` service: none for a product's), and
  `auth_services_from_fleet` admits an `all_grpc_s2s_clients` caller only
  where its edge is allowed. User traffic (C2S) is not an edge.
- **`(spec.caller_tid)`** goes on one plain `string` field of an rpc's
  request. On a product service every request field named `tenant`,
  `tenant_id` or `tid` must carry it: a product keeps a tenant's data only as
  its custodian, keyed by the caller's token's tid.
- **No config slice.** A product owns no `(spec.config_slice)` of the tenant
  (or project) config in this release: its per-tenant settings are its own
  rows, set and read through `caller_tid` rpcs. A tenant-pinned config read by
  a product's caller is refused at run time too.
- **The registry** entry of a product service names its product
  (`tacplus registry register NAME --product <name>`), and the fleet build
  refuses a registry that disagrees with the proto. `fleet.lock` lists the
  fleet's `products:` and each service's `product:`; `registry.json`'s
  service info carries `product`.

The generated Go, Java and Rust servers enforce the layer at the door, on
every entry point (authorize, authenticate, the at-or-below check and the
enforcing interceptors), `PERMISSION_DENIED` before the handler runs:

- **A product's instance** (its own namespace `/products/<p>`) admits the
  service and workload callers of any tenant and of product `<p>`, and refuses
  the platform's (`/system`), another product's, and one whose subject is in
  another layer than its namespace claim. Users pass it, to meet entitlements.
- **A tenant-owned instance** refuses a product's caller on every rpc,
  `RPC_FLAG_ANY_TENANT` included, whatever its `sub_type`.
- **A `/system` instance** admits a product's services.
- **At startup** an instance refuses an identity in another layer than its
  proto declares: a product's service runs at exactly `/products/<p>`, and a
  service with no `product` never at a product's namespace.

The generated Go, Java and Rust S2S clients check the same table from the
caller's own token before sending. A client of a tenant's or a product's
service refuses, `PERMISSION_DENIED` and before anything is sent, a call by a
service or workload whose own token is in a layer that may not call its target:
a product's caller to a tenant-owned service or to another product's, a
`/system` caller to a product's. A user's token and a call without a token
pass, for the target's door to decide. The build already refuses a client for
such an edge; this covers a client deployed with another identity than the one
it was generated for. A client of a `/system` service checks nothing.

The generated Go, Java and Rust server wrappers bind `(spec.caller_tid)` on
every rpc shape (a request stream, on every message) before the handler runs:
an empty field is filled with the caller's token's `tid` claim, the same value
passes, and another tenant, or a caller without a `tid` claim (the platform, a
product), is `PERMISSION_DENIED`. A handler keying its rows by that field
reaches only the calling tenant's. The generated MCP tool surface binds it the
same way: the field is absent from the tool's schema, a call naming it is
refused, and it is bound to the session caller's `tid` claim.

The generated Go, Java and Rust servers of a record plane's S2S half (its
reads, watches and record write surface) refuse a caller whose namespace claim
is in a product's layer, `PERMISSION_DENIED` on every rpc before any tenant pin
reads its namespace.

A **server** of a product service, or of an rpc binding `(spec.caller_tid)`,
generates in Go, Java and Rust, the languages whose servers have these doors;
Python and TypeScript servers of either are refused at generation rather than
generated without them. A `(spec.caller_tid)` field may not also be
`assert_required` or `assert_min_size`: the request is validated before the
binding fills it, so the client must be free to leave it empty.

A product's custodian rows go with their tenant (tenant-deletion-2026-10-27). A
**product** service binding `(spec.caller_tid)` is a custodian, and its
generated server requires one more `Handler` method:

```go
// Go
OnTenantDeleted(ctx context.Context, tid string) error
```

```java
// Java
void onTenantDeleted(String tid) throws Exception;
```

```rust
// Rust
async fn on_tenant_deleted(&self, tid: &str) -> Result<(), Box<dyn std::error::Error + Send + Sync>>;
```

The ServiceManager reads the fleet's record of deleted tenants,
`tenantdeletion.TenantDeletions` (`sys/tenantdeletion.proto`, held by the state
host, read-only; nothing to declare), and calls `OnTenantDeleted` once for each
tid in it, as it arrives, one at a time. A call that returns an error (throws,
in Java), or panics, is retried with backoff (1s, doubling to 5m) until it returns nil, and
the other tids go on meanwhile. The record keeps every deleted tid, so after a
restart the method is called again for each. Its rules:

- Delete every row the tid owns, wherever the service keeps it, and nothing
  else: never another tenant's rows.
- Be idempotent: deleting nothing (the rows went before a restart) is a success.
- Return an error while a row is left; the call comes again.

Python and TypeScript do not generate it, so a product service binding
`(spec.caller_tid)` is refused at generation there. Clients of a product
service generate as before, with the check above.

**Implementer rule: no reads across tenants.** A product service's own code
holds every tenant's rows; no rpc of it returns data of a tenant other than the
caller's `caller_tid` (decision 5, 2026-11-09). A product owner's view across
tenants (a billing view, say) is not in this release (PROPOSALS.md).

**Not running yet.** The generated code is complete; a fleet cannot yet run a
product service: the kernel mints no `/products/<name>` token
(tacplus-dev/kernel#63) and holds no `tenantdeletion.TenantDeletions`
(tacplus-dev/kernel#75), and the operator deploys no product namespace
(tacplus-dev/operator#33).

### Every user RPC is also an MCP tool

**An rpc on a `(spec.service_c2s)` service is published as an MCP tool
automatically.** No annotation asks for it. The predicate is:

> a c2s rpc that is not `RPC_PRINCIPAL_SERVICE`, minus `RPC_FLAG_PUBLIC_NO_AUTH`
> and `RPC_FLAG_SELF_AUTHENTICATES`

— that is, an rpc whose caller is an authenticated human. An rpc with **no
`(spec.rpc)` at all**, user-facing only by the service's `auth_entitled_users`,
is the common case and is auto-exposed like any other. Token-minting
(`RPC_FLAG_SELF_AUTHENTICATES`) and public no-auth endpoints never are: the
first mints credentials, the second has no caller identity to scope a tool call
by. An RPC carrying `RPC_FLAG_TENANT_EXPLICIT_GRANT` is also excluded because
MCP dispatch authorizes the session carrier and calls tool handlers directly.

There is deliberately **no opt-out annotation**. A service's whole user surface
is its tool catalogue, and catalogue size is the MCP proxy's
progressive-disclosure problem, not a filter configured here.

Auto-exposure is **additive**. The rpc keeps its gRPC call, its REST route, its
verb classification and its entitlement grant, and the tool shares the handler
method the generated service wrapper already calls — so a service author writes
nothing extra, and the tool cannot drift from the call.

Two shapes are excluded from auto-exposure rather than refused, because
auto-exposure is not a request the author made:

- **streaming**, on either side — a tool call is one request and one response,
  and the generated session carrier is itself a bidi rpc on its own service;
- **`(spec.method_collection)` in any mode but `PAGE`** — a SNAPSHOT read hands
  the handler a materialized collection, a cursor or a stream, none of which a
  tool call has a frame for. `PAGE` **is** auto-exposed; see below.

Declaring `RPC_PRINCIPAL_MCP` on either shape is still a hard generation
failure, because there the tool *was* asked for.

#### A `PAGE` read is a paged tool

A `COLLECTION_MODE_PAGE` rpc is published as a tool like any other user rpc, and
the model drives the pager itself — the same way any other client of the gRPC
call does. Nothing new is annotated and nothing is truncated:

- **`page_size`** and **`page_token`** are already ordinary fields of a PAGE
  request (collection validation requires them), so they are ordinary tool
  arguments. The generated schema states the window: `page_size` carries the
  rpc's resolved `default_page_size` in its description and the trust tier's
  ceiling as its JSON Schema `maximum`. Both are optional.
- The result is the page's items plus **`next_page_token`**, exactly the
  response message the gRPC call returns. An empty `next_page_token` means there
  is no next page; `total_count` is carried when the response declares it.
- The dispatch calls the **same three-argument handler** the gRPC PAGE wrapper
  calls — `(caller, request, PageParams)` — building `PageParams` from the tool
  call's `page_size`/`page_token` with the same token codec and the same
  trust-tier clamp. A malformed `page_token` is `INVALID_ARGUMENT`, never a
  silent reset to page 1, and the `(spec.store_principal)` /
  `(spec.store_namespace)` egress filters run over the page exactly as they do
  on the gRPC path.

So a service author who writes a paged read writes nothing else: the page is
paged on both surfaces, off one handler.

Because carrier injection is a proto-text operation it is language-blind, so
tacplus refuses (**MCP-6**) to generate a service that owns tools for a language
that emits a service wrapper but has no MCP dispatch backend. Today every such
language — Go, Java and Rust — has the backend, so the gate refuses nothing.
Python, TypeScript, Swift and C# are client targets: they emit no service
wrapper (Python refuses one loudly), cannot host, and are not gated — a
TypeScript client of a tool-owning service (the webapp), or a Python client of
any C2S service, generates normally.

### `RPC_PRINCIPAL_MCP`: a tool with no gRPC twin

`RPC_PRINCIPAL_MCP` remains, for the tool that has no rpc of its own: the rpc
declares an **MCP tool** and nothing else. tacplus generates its schema and a
handler interface method the service implements by hand, and maps it to no gRPC
RPC — what the handler body does (call its own RPC, call another service, fold a
Watch into one snapshot, nothing) is ordinary application code. Because
`principal` holds one value, such a tool is never *also* a gRPC call; a service
wanting both surfaces for related functionality declares two rpcs, or — far more
often now — just writes the user RPC and lets auto-exposure publish it.

```protobuf
service Tickets {
  option (spec.service_c2s) = {auth_entitled_users: true};

  // GetTicketBrief summarizes one ticket for a model.
  rpc GetTicketBrief(GetTicketRequest) returns (GetTicketResponse) {
    option (spec.rpc) = {
      principal: RPC_PRINCIPAL_MCP,
      exposure: RPC_EXPOSURE_EXTERNAL,
      flags: [RPC_FLAG_AUTH_ENTITLED_USERS]
    };
  }
}
```

Everything else is reuse, deliberately:

- **Authorization is unchanged.** `flags` / `auth_services` /
  `target_namespace_field` mean the same thing against whatever `Caller` the MCP
  session captured at handshake as they do against a gRPC caller. There are no
  MCP-specific authorization fields, because two independently-maintained
  authorization surfaces are exactly what drifts.
- **`(spec.principal)` / `(spec.store_principal)` on the request message are
  honored identically.** That is the mechanism behind "the owner predicate is
  server-computed and never an LLM-writable tool argument": the wrapper stamps
  the field from the caller and refuses a request that supplied a different one.
- **The tool name and description come from the rpc itself** — name = the RPC
  name in snake_case (`GetTicketBrief` -> `get_ticket_brief`), description = the
  rpc's own leading `//` doc comment — so there is no second description to drift
  from the real one. This is true of an auto-exposed user RPC too: its doc
  comment is what the model reads to decide whether to call it, so a c2s rpc
  worth calling is worth a sentence. `mcp_tool_name` overrides only the name, for
  the rare RPC whose name makes a bad tool name; it must be snake_case, and
  declaring it on an rpc that publishes no tool at all fails generation rather
  than being ignored.
- **Streaming is a hard generation failure**, unconditionally: a tool call has no
  wire representation for a stream. A handler may drive a `Watch` internally and
  fold it into one response.
- **The session-carrying transport is never declared.** A service owning at least
  one tool — declared or auto-exposed — is what generates it; its exposure is the
  most-permissive `exposure` across those rpcs. Under auto-exposure that means in
  practice every c2s service gets a carrier, an MCP SDK dependency and an
  entitlement grant for it. The registry records both as
  `ServiceInfo.mcp` and `ServiceInfo.mcp_exposure`.

  The transport itself is one extra rpc on that service,
  `Broker<Service>McpSession`, marked `mcp_session_carrier` in the registry.
  tacplus does not synthesize it in the model: it injects a real declaration

  ```proto
  rpc Broker<Service>McpSession(stream mcp.McpRequest) returns (stream mcp.McpResponse) {
    option (spec.rpc) = {
      principal: RPC_PRINCIPAL_USER,
      exposure: <the service's mcp_exposure>,
      flags: [RPC_FLAG_AUTH_ENTITLED_USERS]
    };
  }
  ```

  into the service's own proto before protoc runs. So it is an ordinary rpc
  everywhere downstream: a real `grpc_path`, the hosting service's `auth_model`,
  a REST route, an entitlement grant, an authorizing server wrapper, a method on
  the tonic trait and on grpc-java's `ImplBase`, and clients in every language —
  none of it MCP-specific. The frames are the shared sys types `mcp.McpRequest`
  and `mcp.McpResponse` (`sys/mcp.proto`), each one complete JSON-RPC 2.0 message
  in a `payload` string, bounded at 1 MiB in and 4 MB out.

  **In Rust, tacplus generates the whole termination above that rpc** and the
  carrier is therefore NOT a handler method: the generated service wrapper
  authorizes the session exactly as it authorizes any bidi rpc, refuses one with
  no verified caller, and hands the stream to a generated `rmcp` worker
  transport. What the service implements is only the tools, as ordinary typed
  handler methods. Alongside the wrapper the Rust generator emits, per service:

  - `<SERVICE>_MCP_TOOLS` — the published tool set: name, the rpc's own doc
    comment, and a JSON Schema derived from the request message. Fields the
    server computes are ABSENT from that schema rather than merely ignored —
    `(spec.principal)`, `(spec.store_principal)`, `(spec.namespace)`,
    `(spec.store_namespace)`, and the injected `trace_id`/`noop` pair — and a
    tool call that names one is refused.
  - `<Service>McpSurface` — an `rmcp::ServerHandler` answering `tools/list` and
    `tools/call`. A call decodes into the rpc's own typed request, runs the same
    request validation, principal/namespace stamps and egress row filters the
    gRPC wrapper runs, dispatches to `<Service>Handler::<rpc>`, and encodes the
    typed response as the tool result.
  - `serve_<service>_mcp_session(...)` and its worker — one MCP session over one
    gRPC stream, bounding outbound frames at `mcp.McpResponse.payload`'s
    `(spec.assert_max_size)` so an over-size tool result fails that one request
    instead of the whole session.
  - a `#[cfg(test)]` module asserting the tool set is published, that a tool call
    reaches its typed handler with the arguments decoded, and that a
    client-supplied server-computed field is refused.

  The Rust model crate depends on `rmcp` only when a service in the build
  declares an MCP tool.

  **In Go, tacplus generates the same termination**, against the official
  `github.com/modelcontextprotocol/go-sdk`. The carrier is likewise NOT a handler
  method: the generated wrapper authorizes it, refuses a session with no verified
  caller, and hands the validated stream to a generated transport. Beside the
  wrapper the Go generator emits `<service>_mcp.go`, holding:

  - `<Service>McpTools()` — the published tool set as `[]*mcp.Tool`, each with
    the generated JSON Schema, omitting the same server-computed fields.
  - `<Service>McpSurface` — the per-session surface. A `tools/call` decodes into
    the rpc's own protobuf request with `protojson` (which REJECTS an unknown
    field, so `additionalProperties: false` is enforced server-side too), runs
    the generated request validation, stamps `(spec.principal)` /
    `(spec.namespace)` from the verified `Caller`, dispatches to
    `<Service>Handler.<Rpc>`, filters `(spec.store_principal)` /
    `(spec.store_namespace)` rows out of the response, and frames the typed
    result. A tool failure is a `CallToolResult` with `IsError`, not a JSON-RPC
    protocol error, so the model can read and correct its own call.
  - `<Service>McpSurface.Call(ctx, name, arguments)` — the session-free entry
    point. An in-process caller (a service acting as its own MCP client, e.g.
    an agentic loop dispatching its own tool calls) reuses the generated
    argument decode, validation and caller-scoping through it; the `tools/call`
    handlers are thin wrappers around it.
  - `serve<Service>McpSession(...)` and an `mcp.Transport` over the gRPC bidi
    stream — one complete JSON-RPC frame per stream message, bounded at
    `mcp.McpResponse.payload`'s `(spec.assert_max_size)`.
  - `<service>_mcp_test.go` — a generated gate that drives a whole session
    (initialize, `tools/list`, one `tools/call`) over that transport and asserts
    the typed handler was reached and a client-supplied caller-scoped field was
    refused.

  Go's generated code lands in the consuming module, so tacplus writes no
  manifest for it: `go mod tidy` resolves the SDK, and the version inventory
  lives in `dependencies.yaml`. The SDK's own module requires `go >= 1.25.0`, so
  a consumer module below that cannot build a service with an MCP tool.

  **In Java, tacplus generates the same termination**, against the official
  `io.modelcontextprotocol.sdk:mcp`. The carrier is likewise NOT a handler
  method: it goes through the wrapper's ordinary bidi branch — same
  authorization, same caller extraction, same frame validation — with a
  fail-closed check that the session has a verified caller, and delegates to a
  generated class. Beside the wrapper the Java generator emits `<Service>Mcp`,
  holding:

  - `<Service>Mcp.tools()` — the published tool set as `List<McpSchema.Tool>`,
    each built from the generated JSON Schema, omitting the same server-computed
    fields.
  - `<Service>Mcp.Surface` — the per-session surface, bound to one verified
    `Caller`. Its `call(name, arguments)` is the session-free entry point an
    in-process caller uses; the `tools/call` handlers are thin wrappers
    around it. It holds the caller as a FIELD rather than reading it off the gRPC
    `Context`, because the SDK dispatches a tool call on its own scheduler
    thread where `Auth.callerFromContext()` is not in scope. A `tools/call`
    decodes into the rpc's own protobuf request with `JsonFormat.parser()`
    (which REJECTS an unknown field, so `additionalProperties: false` is
    enforced server-side too), runs the generated request validation, stamps
    `(spec.principal)` / `(spec.namespace)` from that `Caller`, dispatches to
    `<Service>Handler.<rpc>`, filters `(spec.store_principal)` /
    `(spec.store_namespace)` rows out of the response — with the record plane's
    own `Runtime.getRuntime().halt(1)` backstop on a foreign-tenant row — and
    frames the typed result. A tool failure is a `CallToolResult` with
    `isError`, not a JSON-RPC protocol error, so the model can read and correct
    its own call.
  - `<Service>Mcp.serve(...)` and an `McpServerTransportProvider` over the gRPC
    bidi `StreamObserver` pair — one complete JSON-RPC frame per stream message,
    bounded at `mcp.McpResponse.payload`'s `(spec.assert_max_size)`. An
    undecodable frame is answered with a JSON-RPC parse error and the session
    survives it.
  - `<Service>McpTest` — a generated main-method self-test (the shape every
    other generated Java test takes) that drives each tool through the dispatch,
    asserts the typed handler was reached with the server-STAMPED value the call
    never carried, asserts a client-supplied caller-scoped field is refused
    before the handler is reached, and drives a whole session over the carrier as
    raw JSON-RPC frames.

  Java's generated code lands in the consuming Maven module, so tacplus writes no
  `pom.xml` for it: the consumer declares the SDK, and the version inventory
  lives in `dependencies.yaml`. The SDK requires Java 17 or later.

  Pin two of its transitive dependencies in your own pom's
  `<dependencyManagement>`, as every tacplus harness pom does (#200): the SDK
  (2.0.1, and 2.1.0 too) declares `tools.jackson.core:jackson-databind` and
  `jackson-core` 3.1.4, with nine parser and databind advisories reachable
  from the caller-supplied JSON the termination parses, and grpc-java (1.79.0
  through 1.85.1) declares a `com.google.guava:guava` with GHSA-xxph-c9ww-hj94.
  Pin `tools.jackson.core:jackson-core`, `tools.jackson.core:jackson-databind`
  and `tools.jackson.dataformat:jackson-dataformat-yaml` at 3.1.7 or later
  (the harnesses use 3.1.8), and `com.google.guava:guava` at 33.7.2-android or
  later.

### Entitlements Model

For `service_c2s` services with `auth_entitled_users: true`, user tokens carry
the generated `service_entitlements` claim. The claim has the shape of the
generated `entitlements.TokenEntitlements` proto: a flat `grants` list of
generated entitlement tokens, plus optional `azp` scoping.

```json
{
  "sub": "user@example.com",
  "aud": "myservice",
  "service_entitlements": {
    "grants": [
      "DASHBOARD_DASHBOARD_GET_DASHBOARD",
      "DASHBOARD_DASHBOARD_WATCH_DASHBOARD"
    ],
    "azp": ["webapp"]
  }
}
```

Generated grant helpers can expand package/capability wildcard tokens into
exact RPC grant tokens. Do not use a string wildcard such as `"*"` for generated
C2S authorization.

Tacplus now also emits governed RPC metadata (`entitlement_scopes` and
`capability_scope`) and carries a language-agnostic helper contract for
expanding package/capability wildcard grants into exact RPC grants. Generated
per-language helpers expand exact and wildcard grant tokens, and generated
runtime authorizers normalize `service_entitlements.grants` through those
helpers before checking the exact package/service/RPC grant for a call.

### Identity Profiles

Identity profiles are named sets of entitlements. The token minting service resolves profile names to concrete RPCs during token minting.

```protobuf
message IdentityProfile {
  string id = 1;                               // e.g., "admin", "viewer"
  repeated ServiceEntitlement entitlements = 2; // service_name + allowed RPC enum values
}
```

### Service-to-Service Auth

S2S authentication uses credential pairs (Ed25519 key pairs). Each service:

1. Has a public/private Ed25519 key pair
2. Signs a bootstrap JWT with its private key (`sub = service_name`, `kid = public_key.kid`)
3. Presents the bootstrap JWT to the token minting service
4. Receives refresh + access tokens for subsequent S2S calls

The token minting service validates the signature against the registered public key and maps the `kid` to a service identity via `ServiceEntitlementMapping`.

For services running in cloud environments (AWS, GCP, Azure), cloud-native identity mechanisms (SigV4-presigned STS requests, OIDC identity tokens) replace credential pairs.

### Streams End At Their Token's Expiry

A streaming RPC (client-, server- or bidi-streaming) carries the one token it opened with, and the generated server ends it at that token's `exp` with `UNAUTHENTICATED` (Go, Java and Rust; see API.md, Client Send Contract). A handler sees the stream end as it would any other end: its stream context is cancelled (Go `stream.Context()`, Java `Context.current()`, Rust the response stream is dropped) and further sends and receives fail. A handler that loops on a stream must watch for that, not run on after it. A client that needs a stream longer than one token lifetime reopens it with a fresh token; the generated reconnect paths do.

Between generated services (Go, Java and Rust, in any pairing: one wire) the stream does not end at all (tacplus#322): the generated server also serves a `<Svc>Rotating` sibling of each service with streaming rpcs, and the generated S2S client carries the stream across tokens on it, make-before-break, with nothing lost, duplicated or reordered. The handler keeps one stream and one context, the caller one stream; nothing in your code changes or mentions it. A caller that can no longer get a token (revoked, its identity gone) is still cut off within one token lifetime, and a broken connection still ends the stream: the handler's context is cancelled and the caller gets the status, as on any stream. Against a server that does not serve the sibling (one generated before 2.6) the client falls back to the plain method, which ends at `exp` as above. See API.md, Client Send Contract.

The same holds for a C2S service's streams through the gateway (tacplus#323): the generated server serves the sibling for a token-carrying C2S service too, and the C2S clients of the client-only targets TypeScript, Python, C# and Swift carry each streaming call across tokens on it, with the method, its signature and its return type unchanged. The gateway sends every leg of a stream to the backend instance that opened it and admits a leg only for the same subject: another user's token with a valid session id is refused (`PERMISSION_DENIED`). The token provider you hand the client is asked for a fresh token at about 75% of each token's lifetime; a token with no readable `exp` (an opaque one) is not rotated, and its stream ends at the server's own expiry. Not yet rotated: the Go, Java and Rust `c2sm` clients, which end at their token's `exp` (KNOWN_TEST_GAPS RT-2).

W2S streams rotate the same way through the gateway's W2S wire (tacplus#323, tacplus-dev/gateway#67), with the method, its signature and its return type unchanged. The TypeScript, Python and Swift W2S clients open a server stream (SSE) with `x-tacplus-session: new`; the gateway names the stream's session first (`event: session`), and each later leg is a new request with a fresh token and that session id, the old response read to its `event: last` before the new one. The TypeScript and Python clients' client-streaming and bidi calls (WebSocket) rotate in place on their one socket: a `{"type":"rotate"}` frame with the fresh token, answered `{"type":"rotated"}`. The token provider is asked for a fresh token at about 75% of each token's lifetime, as above; another user's token is refused (`PERMISSION_DENIED`), and a stream whose rotation is refused, or that cannot get a token, ends at its current token's `exp`. A stream the gateway does not rotate (an older gateway, a backend without the sibling, an opaque token) ends at its token's `exp` as before. Two things are the deployment's: a cross-origin web client needs `x-tacplus-session` in the gateway's CORS allow-list, and an SSE rotation is a new request, so it must reach the gateway replica that holds the session (the gateway's session table is per process). The Go, Java and Rust W2S clients do not rotate yet, and C#'s carries no stream.

---

## Record / Event / Store / Projection Annotations

These annotations wire the eventbus, the record stores, and their projections.
The authoritative, exhaustive contract is in
[`RECORD_EVENT_MODEL.md`](RECORD_EVENT_MODEL.md); the hand-written surface is:

**Message-level:**

| Annotation | Meaning |
|------------|---------|
| `(spec.event) = {c2s?, s2s?}` | eventbus topic + publish RPC (at least one producer surface required) |
| `(spec.record) = {key, owner, c2s?, s2s?, residency?, min_group_size?, s2s_write?, durability?}` | **delivery**: an `event` that is also stored in `record_store` and is projectable — `key` is the id field, `owner` the ownership field, `residency` the store's lifecycle as two clocks (`{idle_seconds, deleted_max_age_seconds}`; unset falls back to a live platform default, never "never"), `min_group_size` the smallest result size the record's size-only query surfaces will disclose (see below), `s2s_write` the services allowed to write the stored rows through the store's generated write surface, `durability` the level a write of the type is acked at (`DURABILITY_MEMORY` / `LOCAL`, the default / `REMOTE`; see "Record write surface" below) |
| `(spec.transformation) = {…}` | **transformation**: a pure typed conversion of this message into a derived row type. Needs no `record`, no topic and no subscription, and carries no residency — declaring a transformation and declaring delivery are independent |
| `(spec.public_view) = true` | **public view**: every field declares `(spec.visibility)`; tacplus generates `<T>Public` (the SHOW fields only) and the conversion to it — see below |

**Field-level (on a `record` message's fields):**

| Annotation | Meaning |
|------------|---------|
| `(spec.query_field) = {op: EQ\|RANGE}` | expose the field as a typed filter in the `query` trait's record query plane |
| `(spec.redact) = {mode: DROP\|PSEUDONYMIZE\|MAY_REDACT\|MAY_ANONYMIZE}` | **legacy** (deprecated in 2.6, removed in 3.0; use [`(spec.sensitive)`](#redact-for-any-type)): marks a field for **data entitlement** (see below). DROP/PSEUDONYMIZE always apply (hard floor); MAY_REDACT/MAY_ANONYMIZE let the caller decide at egress. Valid on scalars, message-typed fields (redact clears the whole sub-message), and repeated fields; ANONYMIZE requires string/bytes |
| `(spec.visibility) = VISIBILITY_SHOW\|VISIBILITY_BACKGROUND` | on a field of a `public_view` message: SHOW may be rendered outside the company, BACKGROUND never leaves it (see below) |
| `(spec.deleted_flag) = true` | marks this record type's soft-delete `bool` field (exactly one per record type). The query plane's `Open<T>QueryRequest`/`Refine<T>Request` carry `include_deleted` (default false: flagged-deleted rows excluded); the row is purged `residency.deleted_max_age_seconds` after the flag was set |

#### Data entitlement (egress redaction)

> **Legacy.** Data entitlement (`(spec.redact)`, `(spec.data_entitlement)`,
> `Sanitize<T>`, `<T>Entitlement`) is deprecated in 2.6 and removed in 3.0:
> generation warns where it is used. Use [Redact for Any Type](#redact-for-any-type);
> its migration table says how a record moves.

Data entitlement sanitizes a record on its way out of a service. It is a lattice —
`pass-through < anonymize < redact` — where the effective transform for a field is
`max(annotation floor, caller level)`: the caller can only ratchet a field *tighter*.

- **Four annotations.** `DROP` (always cleared), `PSEUDONYMIZE` (always keyed-HMAC'd),
  `MAY_REDACT` / `MAY_ANONYMIZE` (the caller decides per call via an entitlement).
- **Recursive.** A message-typed field can be redacted as a whole (the entire
  sub-message is cleared, cascading to everything beneath it) or field-by-field,
  to any depth.
- **Generated surface.** For each record `T`, tacplus generates the proto message
  `<T>Entitlement` (a per-field `EntitlementLevel` the caller sets, recursing into
  nested `<Sub>Entitlement`) and, in the full-service languages (Go/Rust/Java), the
  transform `Sanitize<T>(m, ent, hmacKey)` returning a redacted copy.
- **Redacted indicator.** Because a redacted scalar is indistinguishable from a
  genuine zero, tacplus injects a companion `<field>_redacted` bool (a stable high
  field number) into the record; `Sanitize` sets it true when it redacts the field.
- **Anonymize** is a keyed HMAC-SHA256 — the same value+key yields the same surrogate
  (so pseudonymized records still join) but cannot be reversed without the key.
- **Format-preserving.** A field with a format constraint anonymizes to a valid
  value of that format: `(spec.assert_email)` → a synthetic email, `assert_ipaddr_type`
  IPV4/IPV6 → a valid IP (private / documentation range), `assert_fqdn` → a valid
  hostname. Fields without a format constraint get the `pseud:<hex>` token.

#### Minimum group size (size-only query refusal)

`(spec.record).min_group_size = N` is the smallest result size this record's
**size-only** query surfaces will disclose. `0` / unset is no guard: the annotation is
additive, so a record that does not declare it gets exactly the plane it got before.

- **What it guards.** The three RPCs of the generated query plane that return a size and
  no rows — `Get<T>Count` and `Subscribe<T>Count` (`RecordCount.count`), and
  `Update<T>Query` (`QueryStats.size`, the match count of the *newly installed*
  predicate; left open, it is a one-RPC bypass of the `Get<T>Count` guard). Both halves of
  the plane are guarded, the S2S `RecordMap` and the C2S `RecordQuery`, unary and
  streaming alike. `Update<T>Query` and `Subscribe<T>Count` are emitted only for a
  filterable `T`, so an unfilterable record is guarded on `Get<T>Count` alone.
- **Where the line is.** It does **not** cover `List<T>`'s `total_count`: that size
  accompanies rows the caller has just been handed and discloses nothing the rows
  themselves do not. `Delete<T>Query`'s `QueryStats.size` is a hardcoded zero and carries
  no stamp. A future change that makes a paged read return counts without rows has crossed
  that line.
- **The refusal is an error, never a value.** The generated wrapper — never the handler —
  throws `PERMISSION_DENIED` when the size is below `N`. There is no sentinel count and no
  `suppressed` flag: a caller that knows nothing about suppression must not be able to
  read the refusal as data. The message names the annotation and the declared threshold
  and nothing tighter — "only 2 matched" would disclose exactly what the guard withholds.
  A stream is **terminated** with that error, on its first frame or on a later crossing,
  rather than silently filtered: a live count that just goes quiet at `N-1` discloses the
  crossing by silence.
- **Declared on the record, enforced off the method.** The record-map injector propagates
  the value onto each guarded RPC as `option (spec.min_group_size) = N;`, and the
  downstream generators read that method option — none of them re-derives `T` from an RPC
  name.
- **Two generation-time errors.** A negative threshold fails generation, and so does a
  threshold declared into a fleet where no `(spec.trait)` hosts a record query plane (no
  trait whose host declares `(spec.record_store)`) — a threshold with no guarded surface
  behind it is decoration, and an unread annotation fails generation here the same way it
  does everywhere else. Enforcement is generated for **Go, Java and Rust** service wrappers; each generator
  fails the build on a stamped method whose guard it cannot render rather than serve a
  size-only RPC unguarded.

#### Record write surface, durability and Watch

Since 2.5 the record store hosts a generated **write surface** beside the query plane,
on the plane's S2S half only (there is no C2S write: a user-token write needs an
owner-pin rule for writes, which is its own decision). For each record type `T` keyed
by a string or integer `key`:

| RPC | Answer |
|---|---|
| `Get<T>(Get<T>Request{key})` | `{item, revision}`, or `NOT_FOUND` |
| `Put<T>(Put<T>Request{item})` | `RecordWriteResult{revision, durability}` |
| `InsertIfAbsent<T>(…{item})` | the same, or `ALREADY_EXISTS` |
| `ReplaceIfUnchanged<T>(…{item, expected_revision \| expected_item})` | the same, or `ABORTED` when the entry changed underneath, `NOT_FOUND` when absent |
| `Delete<T>(…{key})` | the same, or `NOT_FOUND` |
| `Update<T>(…{item, update_mask, expected_revision?})` | the same, or `NOT_FOUND` when absent (never an upsert), `ABORTED` when the entry is not at `expected_revision` or changed during the update, `INVALID_ARGUMENT` for a bad mask, `INTERNAL` when `Get<T>` answers a revision of 0 or less or another entry |
| `Watch<T>Changes(Watch<T>ChangesRequest{from_revision})` | `stream <T>WatchEvent`: a snapshot then the change feed (`from_revision` 0), or the tail after `from_revision` |
| `Apply(RecordApplyRequest{ops, durability})` | one atomic, all-or-nothing operation of conditional ops (Put / InsertIfAbsent / ReplaceIfUnchanged / Delete, across types); one `RecordWriteResult` per op |

- **Who may call.** Writes carry `(spec.record).s2s_write.auth_services`, `Get<T>` the
  `s2s_read` audience and `Watch<T>Changes` the `s2s_subscribe` one, each falling back
  to the trait-wide `(spec.trait).auth_services` when the record declares none.
  `Apply`'s audience is the union of its types' write audiences, and the generated
  wrapper authorizes **each op** exactly as its single-type RPC, so an `Apply` never
  writes a type its caller could not write directly. A declared-but-empty `s2s_write`,
  one on a `private` record, or one with no `(spec.trait)` hosting the plane fails
  generation.
- **What is emitted.** A `private` record gets no write surface and no change feed. An
  `APPEND_ONLY` record gets `Get<T>`, `InsertIfAbsent<T>` and `Watch<T>Changes` only. A
  record written through a config-push writer gets no `Update<T>` (its writes are the
  writer's), and `configpush.TenantSliceRecord` never gets one: its value is the slice as
  opaque bytes, which no mask can address.
- **Update** (3.0, tacplus#1275) changes the fields its `update_mask` names and keeps
  the rest (AIP-134). It is not a handler method: the generated store wrapper (Go, Rust,
  Java) serves it as `Get<T>`, a merge under the mask, then `ReplaceIfUnchanged<T>` at the
  revision it read, so a write in between answers `ABORTED`; nothing is retried. Give
  `expected_revision` to update only the revision you read (`ABORTED` otherwise, before
  anything is written). The mask is checked before anything is read: an empty mask, `*`,
  a path naming no field, the key or the tenant field, a oneof member, or two paths where
  one repeats or lies inside the other are `INVALID_ARGUMENT`. A dotted path
  (`label.text`) descends into a singular message field; a repeated or map field, or a
  `google.protobuf` type, is replaced whole and cannot be descended into. A masked field
  unset in `item` is cleared. `item` is validated as a `Put`'s is, so it must satisfy
  `T`'s asserts, and so is the merged row before it is written (`INVALID_ARGUMENT`, "the
  merged entry is invalid", nothing written): clearing a nested field can break an assert
  the stored row met; a stored row that predates an assert it breaks refuses every
  `Update<T>` until a `Put<T>` repairs it. `Update<T>` has no `Apply` op; its write audience and tenant pin are a
  `Put`'s.
- **Locks are the store's.** No RPC takes or holds a lock. Each write locks its entry
  inside the store (an absent one too, for `InsertIfAbsent`), and `Apply` takes every
  entry lock it names in the **canonical order** — record type full name, then key
  (strings by their UTF-8 bytes, integers numerically). `Apply`'s ops must be listed in
  that order, each entry once; the generated wrapper refuses any other request with
  `INVALID_ARGUMENT`.
- **Revision.** Every entry carries a store-assigned `int64` revision, increasing per
  write. Every write and `Get<T>` returns it; `ReplaceIfUnchanged` compares against it
  or the stored value; `Watch<T>Changes` resumes from it (a resume point older than the
  store retains answers `OUT_OF_RANGE`: re-watch from 0 for snapshot then tail).
- **Durability** is a per-type floor: `MEMORY` (acked in memory on the store's members;
  lost on a full restart) and `LOCAL` (acked once the local redo has it on disk; the
  default). There is no stronger level: `REMOTE` was retired in 3.0 (tacplus#1275,
  its numbers and names reserved) because no remote redo exists to deliver it. `LOCAL`
  makes no zone-loss promise: ordinary block storage gives no guarantee that a write
  survives the loss of the zone its disks are in. A write may ask
  for more in its `durability` field, never less (`INVALID_ARGUMENT`); one naming none
  reaches the handler at the floor; an `Apply` is acked at the highest level its ops
  involve. The wrapper never answers a write the store reports acked below the level it
  owed (`INTERNAL`). `Watch<T>Changes` delivers a write only after its ack. Unrelated to
  `(spec.quorum_write)` / `(spec.min_durable_copies)`, which govern diskstore fields.
- **Tenant.** For a record with a `(spec.store_namespace)` field, a caller whose verified
  namespace is a tenant is held to its own tenant on every
  request — the row's field on a write that carries one, a tenant field beside the key on
  `Get<T>`, `Delete<T>` and `Watch<T>Changes`: unset is stamped, anything else refused.
  A `/system` peer keeps the fleet-wide reach. On a tenant-owned record store,
  every request also names its `target_tenant` (the instance it is routed to),
  and the entry's tenant field must be in that tenant, whoever the caller is: see
  "Tenant-owned services are routed by a declared field".
- **The bus.** A record is still an event in 2.5. A store that takes its rows only
  through this surface declares `(spec.record_store) = {no_bus_ingest: true}` and
  derives no EventBus subscription.

#### Public view (SHOW / BACKGROUND fields)

`(spec.public_view) = true` marks a message whose fields split between what may be
shown outside the company (a prospect's page) and what never leaves it. Example:

```protobuf
message Prospect {
  option (spec.public_view) = true;
  string company_name = 1 [(spec.visibility) = VISIBILITY_SHOW];
  string deal_notes   = 2 [(spec.visibility) = VISIBILITY_BACKGROUND];
  Contact champion    = 3 [(spec.visibility) = VISIBILITY_SHOW]; // Contact is itself public_view
}
```

- **No default.** Every field of a `public_view` message must declare a visibility;
  an unannotated field fails generation, so a new field forces a decision.
- **Generated surface.** `<T>Public` (proto, so every language gets the type) holds the
  SHOW fields at their own names and numbers; a SHOW field typed as another
  `public_view` message becomes `<Sub>Public`. The conversion parses T's bytes as
  `<T>Public` with unknown fields discarded: Go `<T>ToPublic`, Java `to<T>Public`,
  Rust/Python `<t>_to_public`, TypeScript `<t>ToPublic`. Swift and C# generate no
  message helpers and get the type only. `<T>Public` carries no injected trace fields.
- **What a renderer is handed.** Only `<T>Public`. T's own read paths (state, record
  plane, MCP, REST, events) are authenticated company surfaces and return T whole —
  BACKGROUND means "never leaves the company", not "never leaves the service".
- **Generation-time errors.** A SHOW field (singular, repeated or map value) typed as
  a message that is not a top-level `public_view` message; a SHOW oneof member;
  `(spec.visibility)` outside a `public_view` message; either annotation on a nested
  declaration; a declared message named `<T>Public`; and any RPC callable without a
  caller token (`RPC_FLAG_PUBLIC_NO_AUTH`, `RPC_FLAG_SELF_AUTHENTICATES`, C2S
  `auth_disabled`, `service_c2d`) whose request or response reaches a `public_view`
  message.

**Service-level (once per service):**

| Annotation | Service |
|------------|---------|
| `(spec.record_store) = {no_bus_ingest?, config_push?, config_push_writers?}` | the full-record store; `no_bus_ingest: true` = it takes rows only through its generated write surface and derives no EventBus subscription; `config_push: true` = a tenant's store holds its pushed config slices as `configpush.TenantSliceRecord` and feeds its config push publisher from it (see Per-Tenant Config Pushed to Its Owner) |

Example — a stored, projectable record:

```protobuf
message SensorEvent {
  option (spec.record) = {key: "event_id", owner: "email", s2s: {auth_services: ["argus"]}};
  string event_id = 1;
  string email = 2 [(spec.query_field) = {op: EQ}];
  int64 timestamp_ms = 3 [(spec.query_field) = {op: RANGE}];
}
```

You write only the annotations above. The projection **output** messages and
their internal `timeseries_type` marker, the eventbus topic +
publish RPCs, the per-store subscriptions, and the query plane are all
**generated** — never hand-written. The read surface of a `record_store` is the
generated refinable-query plane over record keys —
`Create<T>Query` / `Update<T>Query` / `Get<T>Count` / `Get<T>Sample` / `List<T>` /
`Watch<T>` / `Subscribe<T>Count` / `Delete<T>Query`, the same governed spelling on
both caller surfaces — not a hand-written subscription handler. Its write surface
(`Get<T>`, `Put<T>`, `InsertIfAbsent<T>`, `ReplaceIfUnchanged<T>`, `Delete<T>`,
`Update<T>`, `Watch<T>Changes`, `Apply`) is generated on the S2S half alone (above). That plane is asked
for by a `(spec.trait)` declaration, not by the `record_store` annotation alone: see
[`RECORD_EVENT_MODEL.md`](RECORD_EVENT_MODEL.md).

---

## registry.json and the Semantic IR

tacplus generates a canonical `registry.json` that acts as the normalized semantic model of the service.

`registry.json` includes, in normalized form:

- Services, methods, types
- State roots and views
- Labels and ownership relationships
- Auth metadata and generation intent
- RPC verb, noun, pattern, access-kind, collection, retry policy, capability,
  handler shape, entitlement-scope, and governed dictionary metadata
- A root-level `entitlement_grants` catalog for entitlement-checked C2S methods:
  exact package/service/RPC grants plus package and capability wildcards with
  explicit `expands_to` lists
- tacplus's own documentation set, embedded verbatim under `docs` — including the
  generated `AGENT.md` (rendered from tacplus's template against this registry).
  Consumer-authored `agent.md` files are NOT read: nothing in tacplus ingests
  them, so authoring one has no effect on generation or on `registry.json`.

Proto files are the authored source. `registry.json` is the compiled semantic
model. Consumer tooling that needs tacplus semantics should read
`registry.json`, not parse proto files directly.

When the build names source layers (`layer` on `src` and on `sources` entries in
`tacplus.yaml`), each `entitlement_grants` entry and each service carries a
`source` field with the layer of the tree its package came from, so a consumer
can tell platform grants from application grants without a hand-kept list.
`source` is omitted when the tree declared no layer, the package is built into
tacplus, or the package's files come from differently-layered trees. It is a
classification input for the consumer's own policy, never authority to act.

Wildcard entitlement grants are convenience inputs for policy, operators, and
UI. Consumers should expand them to the exact package/service/RPC grants listed
in `entitlement_grants.expands_to` before making an authorization decision.

### Runtime Discovery

When served from a well-known REST endpoint (e.g., by an API gateway), `registry.json` makes the semantic model available at both:

- **Build time** — for generation, linting, testing, docs, and analysis
- **Runtime** — for discovery, tooling, agents, and system introspection

### TypeID / RpcID Enums

After generation, each processed proto file gets injected enums:

```protobuf
enum TypeID {
  TYPE_ID_UNSPECIFIED = 0;
  TYPE_ID_MY_MESSAGE = 1;
  // ... one per message
}

enum RpcID {
  RPC_ID_UNSPECIFIED = 0;
  RPC_ID_MY_SERVICE_MY_METHOD = 1;
  // ... one per RPC method
}
```

These stable numeric IDs are used in the per-proto registry for O(1) type and RPC lookups.

### AGENT.md (generated)

tacplus generates `AGENT.md` from an internal template (`docs/AGENT.md.tmpl`)
and embeds it into `registry.json` under the `docs` key. It is a generated
artifact — there is no mechanism for consumer projects to supply or override it.
The agentic analysis pass uses it to check for cross-language parity drift,
suspicious service shapes, and architectural anti-patterns.

---

## Generated Libraries

tacplus generates runtime libraries from templates. Full-service targets get
language-appropriate implementations of:

| Library | Purpose |
|---------|---------|
| `servicemanager` | The ServiceManager (`sm`): top-level runtime surface wiring config, clients, state, and health |
| `grpcserver` | gRPC + HTTP server with TLS, auth interceptor, static file serving |
| `serviceconnection` | Managed gRPC endpoint connections (go/java) |
| `service_im` | Service identity manager: acquires the service's own identity (credential pair or cloud-native), mints and refreshes S2S tokens, and pins the bootstrap trust domain |
| `token` | JWT creation, parsing, signature verification |
| `jwk` | JWK key management, immutable key wrapper, key rotation |
| `key` | Ed25519 key generation and management |
| `x509` | X.509 certificate and CA operations |
| `spiffe` | SPIFFE ID parsing/construction and trust-domain helpers |
| `logger` | Structured logging with dynamic level control |
| `grpcconfig` | Runtime config loading from shared state |
| `healthreporter` | Periodic health/metrics publishing to `ServiceHealthState` |
| `httpclient` | Typed HTTP client (trusts exactly its configured `root_certs`, plus this target's public roots only when the caller sets `pub_default_certs` ([trust](#typed-http-client-trust)), never a bundled root set, and fails construction when that trust is empty, http-only clients included; an HTTPS proxy's CA must be among them too; Python's `get_session()` keeps verifying against them whatever `verify` says; mTLS, timeouts, retry) with proto-validated responses; per-request headers from a provider called on every attempt (an external API's own credential, never logged, and never sent on to a redirect's URL: a call with a provider does not follow redirects), any redirect a call ends on is an error carrying its status, headers and body (never a success), a provider's failure is an INTERNAL error rather than the provider's own (so a token endpoint's 404 never reads as the resource's), the status, headers and body on errors (409 a conflict), the body's content type per call (form-encoded token requests included), trace logs (Go, Java, Python, Rust; TypeScript logs no bodies) that show JSON bodies but leave out non-JSON ones (JOSE and JWK types included), both bodies of a form-encoded call and any call marked sensitive, and response variants that return the decoded body with the status and headers |
| `diskstore` | Durable disk-backed snapshot store (UC1 self-persistence) |
| `collection` | Keyset-pagination (PAGE) collection helpers |
| `ip` | IP address parsing and validation helpers |
| `tags` | Kubernetes-style tag sets and selectors |
| `am` | Typed accounting event helpers and claim projection support |
| `jwkview` | Watch client for signing key views (go only) |
| `wkt` | The `google.protobuf` well-known types the generated messages carry, with serde in their proto3 JSON form (rust only) |

These are not generic utility libraries. Each is generated with the service's module path baked in and the correct proto imports resolved.

**Rust well-known types (2.7).** A generated Rust message's
`google.protobuf.Any`, `Timestamp`, `Duration`, `Struct`, `Value` and
`ListValue` fields are the `wkt` chassis crate's types (`wkt::Timestamp`, ...),
not prost-wkt-types', which depends on chrono 0.4, unmaintained
(RUSTSEC-2026-0543); no generated crate depends on chrono (#862). A service with
MCP tools (any user-facing c2s rpc, [above](#every-user-rpc-is-also-an-mcp-tool))
still locks it through rmcp, the MCP SDK, which requires it. They are the
same prost messages, field for field, with the same JSON: a `Timestamp` is RFC
3339 in UTC, a `Duration` seconds with an `s` suffix (now with 0, 3, 6 or 9
fractional digits, not always 9), a `Struct` the object it holds (keys sorted),
and an `Any` `{"@type": ..., "value": [bytes]}` (the generated code has no type
registry to embed the packed message's own JSON), read back from that form or
with `value` in base64. `token::Token::expires_in()` returns
`Option<std::time::Duration>`, zero once the token has expired, where it
returned a signed `chrono::Duration`.

Moving a Rust service to 2.7: replace `prost_wkt_types::` with `wkt::` and
depend on the generated crate (`wkt = { path = "<output-dir>/chassis/wkt" }`)
instead of prost-wkt-types; `Timestamp`/`Duration` convert to and from
`std::time::SystemTime`/`std::time::Duration`, `Value` from and to its kinds as
before, and `Any` packs and unpacks with `from_msg`/`to_msg`
(`try_pack`/`try_unpack`, which needed prost-wkt's registry, are gone). Code
that read `expires_in()` as a `chrono::Duration` reads a `std::time::Duration`.
A consumer's `dependencies.yaml` may drop its `chrono`, `prost-wkt-types` and
`prost-wkt-build` pins: nothing generated references them.

**Which algorithm a token is verified with.** The JWK decides, never the
token. A JWK accepts the algorithms of its key's family: RSA `RS256`, `RS384`
and `RS512`; EC the one its curve fixes (`P-256` `ES256`, `P-384` `ES384`,
`P-521` `ES512`); OKP `Ed25519` `EdDSA`. A JWK that declares `alg` accepts only
that alg, and a declared alg outside the key's family refuses the key. A JWK
with no `alg` (Microsoft's JWKS publishes none and signs `RS256`) verifies any
alg of its family; the token's `alg` only chooses among them, and that checked
alg, not the header, selects the verification method. `none`, HMAC (`HS*`),
RSA-PSS (`PS*`), another family's alg and a missing or non-string header `alg`
are always refused. The JWK reports the alg it declares (`""` when none) and
the set it accepts (`AcceptedAlgs` / `getAcceptedAlgs` / `accepted_algs` /
`acceptedAlgs`). Keys tacplus issues always declare their alg. Every language
is held to one shared fixture, `cross-test/fixtures/jwk_alg_vectors.json`
(`just jwk-alg`).

Identity is split into two managers (D-4). `service_im` (above) is emitted for
full-service targets and owns the service's *own* identity. `client_im` is
emitted wherever a client surface is generated — full-client (`python`,
`typescript`) and lite client (`swift`, `csharp`) targets included — and owns
the token lifecycle for non-service code: CLI tools and daemons that
authenticate as users (OAuth) or via credential pairs.

Client-only targets do not have a supported service runtime library surface.
Accepted builds should use only the generated C2D/C2S/W2S client helpers, the
`client_im` identity manager, and any client-side primitives they import.

**The generated Python package needs Python 3.10 or later.** Its runtime
libraries import `cryptography`, `httpx`, `requests` and `urllib3`, so the
generated `pyproject.toml` declares them as root dependencies at the floors
`dependencies.yaml` sets, and `requires-python = ">=3.10"`. Set
`cryptography: '>=50.0.0'`, `requests: '>=2.33.0'` and `urllib3: '>=2.8.0'`
or higher, as `example/proto/dependencies.yaml` does: older floors admit
releases with known advisories, which a lockfile or another constraint holding
the package back would install. Those releases do not install on 3.8 or 3.9
(#264). Its build backend and the types packages' `dev` extra are tacplus's
own floors, not `dependencies.yaml`'s: `setuptools>=84.1.0` and
`pytest>=9.0.3`, the first releases with no known advisory (#309). A
regeneration over an existing root `pyproject.toml` raises `requires-python`,
the root floors and `setuptools` in place; a types package's is rewritten.

**The floors a generated manifest declares are `dependencies.yaml`'s.** Each
Rust chassis crate takes every crate `dependencies.yaml` lists from the
generated workspace (`{ workspace = true }`), and each TypeScript chassis
package's `typescript` is `tools.typescript`, so raising a pin there raises it
in every generated manifest at once (#949). A Rust build whose
`dependencies.yaml` lacks a crate a generated chassis crate takes fails
generation naming it (`rust dependencies.yaml missing required workspace
dependency versions`): copy its pin from `example/proto/dependencies.yaml`. Its
chassis crates are written for `base64` 0.22 and `tonic` 0.14.6 or later.
tacplus checks every floor its own inventories and generated manifests declare
against OSV on each land (`just floors`).

### Typed HTTP client trust

A typed HTTP client trusts the root CAs its `HttpClientConfig` names and nothing
else by default (#1300):

- **`root_certs`**: private CAs, such as the in-cluster CA, from configuration.
  Every certificate of every entry is trusted. Parsing is strict: an entry that
  does not decode, holds no certificate, or holds a PEM block that does not
  parse fails building the client. Every language reads an entry's `base64` as
  base64url, as `sys/x509.proto` specifies, or standard base64, with or without
  padding (Python and Rust read standard base64 only before #1300);
  `client_cert` is read the same way. Only CERTIFICATE blocks are read: a
  key or other block in an entry is skipped. Configure root CAs. A
  certificate that is not a self-signed root is treated differently per
  language (each pinned by a test); such a client builds, and a refusal comes
  at the handshake:

  | Language | An intermediate CA as the only root | The server's leaf as the only root |
  |---|---|---|
  | Go | accepted | accepted |
  | Java | accepted | accepted |
  | Rust (rustls) | accepted | refused (unknown issuer) |
  | Python | refused (no chain to a self-signed root) | refused |
  | TypeScript | refused (no chain to a self-signed root) | refused |
- **`pub_default_certs`**: set it with `load_pub_default_certs` (Go
  `httpclient.LoadPubDefaultCerts(cfg)`, Java
  `TypedClient.loadPubDefaultCerts(builder)`, Python
  `load_pub_default_certs(config)`, Rust
  `cfg.load_pub_default_certs()` from `httpclient::LoadPubDefaultCerts`,
  TypeScript `loadPubDefaultCerts(config)`), or `pub_default_certs: true` in a
  config read from YAML or JSON, to also trust this target's public roots. They
  are resolved when the client is built. What they are depends on the target:
  - **A service target** (a fleet service: a Go, Java or Rust build that
    generates a ServiceManager and is not a c2d daemon) trusts the fleet's
    pipeline-defined public roots, `grpcconfig.Config.public_root_certs`, read
    from the bootstrap file at startup only. The ServiceManager parses the set
    as strictly as `root_certs` at boot, so a malformed entry fails startup,
    and hands it once to the typed client; other code can at most make the
    ServiceManager's own install, and so its boot, fail. A client built with
    `pub_default_certs` before the ServiceManager has started fails with
    FAILED_PRECONDITION ("public roots not initialised"). An installed empty
    set adds nothing. An expired root is skipped with a warning, never an
    error. A service target never reads the OS trust store.
  - **A client target** (every other build: a c2d daemon, a build with no
    ServiceManager, and Python and TypeScript always) trusts the OS trust
    store. A c2d daemon build, whose ServiceManager hosts `service_c2d`
    services and no other server service, runs on a user's machine, off the
    fleet: it is a client target whatever else it does (state, peers,
    subscriptions), and its ServiceManager installs no public roots. The OS
    trust store is: Go `x509.SystemCertPool`, Java the JVM's default
    trust store (the JDK's own, or the OS store where the JVM is configured to
    use it; OS-installed roots the JVM is not configured for are not seen),
    Python the stdlib `ssl` context's `load_default_certs` (not certifi's
    bundle or requests' `verify`; on macOS it reads OpenSSL's paths, not the
    keychain, and python.org's `Install Certificates.command` links those paths
    to certifi's bundle), Rust `rustls-native-certs` (with the built-in roots off), and
    TypeScript Node's system CA certificates, which needs Node 22.15 or later
    on 22, or 24 or later (an older Node, 23.0 to 23.9 included, fails building
    such a client; the generated `engines` is `>=22.15.0 <23 || >=24`).
    On Linux, `SSL_CERT_FILE` and `SSL_CERT_DIR` select the store
    for Go, Python, Rust and Node; Rust honours them on every platform. A Go binary that installs fallback roots
    (`x509.SetFallbackRoots`, `golang.org/x/crypto/x509roots/fallback`) gets
    them from `SystemCertPool` where the OS store is missing: do not link it
    into a client target that should trust the OS store alone. The TypeScript client is Node-only: in a
    browser the page's own trust applies and none of this can.

A client whose final trust is empty fails at construction with
INVALID_ARGUMENT: no `root_certs` and no `pub_default_certs`, or a
`pub_default_certs` whose roots are all empty (a service fleet with no
unexpired public root, or an OS store with no root: Go on Linux and other
Unix, Java, Rust, TypeScript and Python check; Python counts the roots it
loaded and, since OpenSSL reads a certificate directory lazily, any
hash-named certificate file in the OpenSSL default directory, `SSL_CERT_DIR`
included). This holds for a client that only calls plain-http URLs too (D7:
the typed client has no base URLs to tell such a client apart). Redirects:
Go, Python and Rust follow one (on a call without a header provider) with the
same trust, so a redirect to an untrusted server is refused at its
handshake; Java and TypeScript, and every call with a header provider, do not
follow redirects. Any second HTTP client
the typed client builds uses the same trust.

Combining `root_certs` with `pub_default_certs` merges them into one set: a
private CA in `root_certs` can then vouch for any host name, public ones
included, as a public root can. Keep a private CA's client separate from a
public endpoint's when that matters.

#### Migrating to explicit trust

Before #1300 a client with no `root_certs` trusted its language's default
roots (a bundled set or the system store). It now fails construction. For each
client:

1. If it talks to a service behind a private CA, set `root_certs` to that CA.
2. If it talks to a public endpoint, such as a SaaS API, call
   `load_pub_default_certs` on its config. On a service target, the fleet's
   uni-config must then carry `public_root_certs`: a client built before the
   ServiceManager starts fails, and so does one with no `root_certs` when the
   set is empty.
3. A client that only calls plain-http URLs needs a trust too: give it the
   CA of any server it might reach over https, or `load_pub_default_certs`.
4. Build clients at startup, after the ServiceManager, so a trust error stops
   the service rather than a later request.
5. Add `rustls-native-certs` (a client target, a c2d daemon included) or `x509-cert` (a service
   target) to a Rust build's `dependencies.yaml`, as
   `example/proto/dependencies.yaml` pins them; generation names any missing
   pin. httpclient no longer uses `webpki-roots`. Node builds need Node 22.15
   or later on 22, or 24 or later (`>=22.15.0 <23 || >=24`).
6. Python: a trust error is the client's `ProtoError` (INVALID_ARGUMENT or
   FAILED_PRECONDITION), not a `RuntimeError`. The session from
   `get_session()` ignores `verify`, and a `cert` argument or `session.cert`
   raises ValueError: the client presents `client_cert`, to https proxies
   too.

---

## Service Lifecycle

When tacplus processes a full-service target whose proto definitions declare
services and state, it generates a service entry point and a service-to-service
manager (`s2sm`). The hand-written code is minimal:

```go
// internal/handler.go -- the ONLY hand-written file (Go example): implement the
// generated Handler interface, then run the manager.
func NewHandler(ctx context.Context, sm *s2sm.ServiceManager) error {
    return sm.Run(&myServer{sm: sm})
}
```

The equivalent service runtime exists in the full-service targets (`go`, `rust`,
`java`). The generated `ServiceManager` handles:

1. Connect to the backing store cluster
2. Subscribe to signing key views (for token verification)
3. Fetch runtime config from `ServiceConfigState`
4. Create the Authorizer (token signature verification + entitlement checking)
5. Start the gRPC server with TLS and auth interceptor
6. Start the health reporter (periodic metrics publishing)
7. Call the hand-written entry point

The generated entry point is ~20 lines in any language: parse flags, create `ServiceManager`, call `Run()`.

Hand-written code is allowed only where platform law intentionally ends.

**Client-only (zero-rpc) Rust hosts.** A Rust build that declares no rpc of any
kind (no `service_s2s`/`service_c2s`/`service_c2d`/MCP rpc, no `smb`, no event
subscription) but does declare an s2s client edge is a client-only host, for a
workload such as a platform-minted pigeon that only dials peers. Its `run()`
serves no listener, publishes no `ServiceHealthState` instance (it is not an
instance of its parent service, so peers never dial it) and does not wait for a
serving certificate in `new()`. It still runs the health poller, so the
generated s2s clients (`sm.s2s().<package>().<client>()`) reach their dynamic
peers, each over the SPIFFE verifier narrowed to that peer. A zero-rpc build with
no s2s client edge keeps the health-only server. Covered by
`cross-test/zero-rpc-s2s`.

### Where a service's configuration comes from

A deployment's uni-config is its whole configuration (tacplus-dev/operator#17),
so the generated code reads configuration only from what the config types
declare, delivered from it by file or by an env var the deployment rendered
from it. Nothing else in the environment moves it.

| What | Where the generated code reads it |
|------|----------------------------------|
| The bootstrap `grpcconfig.Config` | The file a `-c`/`--config` argument names, else the platform's fixed path `BOOTSTRAP_CONFIG_PATH`, `/etc/tacplus/bootstrap.yaml`, when it exists; merged with any `PROTO_SYS_GRPCCONFIG_CONFIG_*` env vars, the file winning. There is no `BOOTSTRAP_CONFIG` env var any more. |
| The projected Kubernetes service-account token the identity manager exchanges | `grpcconfig.Config.k8s_token_file`. It replaces `KERNEL_K8S_TOKEN_FILE`; empty means cloud-native identity is tried instead. |
| The host the health endpoint advertises (the name peers dial) | `grpcconfig.Config.advertise_host`, else `listen_address.host` when it is not a wildcard (`""`, `0.0.0.0`, `::`), else the OS hostname (a syscall, not an env var). It replaces `SERVICE_ADVERTISE_HOST` (Go) and `HOSTNAME` (Rust; the cert SAN in Python and TypeScript). The service still binds `listen_address`, so it can bind `0.0.0.0` and advertise the name the operator rendered for it: a StatefulSet member's `<pod>.<svc>.<ns>.svc.cluster.local`. Every chassis resolves it with its grpcconfig package's `AdvertiseHost(cfg)` / `advertise_host(&cfg)` / `GrpcConfigLoader.advertiseHost(cfg)` / `advertise_host(cfg)` / `advertiseHost(cfg)`. Python and TypeScript also put it on the minted cert as a DNS SAN. |
| The pod's own identity, where it must be stable across restarts | `grpcconfig.Config.instance_id`, else the OS hostname. It replaces `POD_NAME`: a Java record topic's per-instance consumer group is `<service label>-<instance_id>`, so render the pod's name there to keep the groups that exist today. An empty `instance_id` still means a random id for leader election. |
| A service's `Secrets` message | The platform's fixed path `SECRETS_PATH`, `/etc/tacplus/secrets.yaml`, one serialized message, read with the generated file reader: `SecretsFromFile(grpcconfig.SecretsPath)` in Go, `secrets_from_file(SECRETS_PATH)` in Rust, `secretsFromFile(SECRETS_PATH)` in Java (each from its package's `Helpers`, the path from grpcconfig's). Every message has this reader beside `FromBytes`, in any format `FromBytes` accepts. Replace a `SecretsFromEnvVar(os.Environ())` call with it. |

`KERNEL_BOOTSTRAP_TOKEN_FILE` stays an env var: a parent workload writes it for
the child process it starts, so it is not deployment config. The audience of
the projected token is the token authority's to check, in its own config; the
generated chassis never reads it. `pkg/internal/common/uni_config_env_test.go`
lists each environment read left in generated code and why it is not deployment
config, and fails on a new one. `cross-test/uni-config` covers the loader, the
token file, the advertised host and the Secrets rows above in Go, Java and Rust.

---

## An LLM Advisor: The LLM Rule

The platform's rule (tacplus-dev/roadmap
`decisions/skipper-and-admiral-2026-11-01.md`, 2026-11-19): **an LLM may
propose; it never holds a token or a write path.** A service built around an
LLM (the Skipper, the Admiral) has a deterministic core, which alone holds the
state clients, the S2S clients and the tokens, and works with no model at all;
and an advisor, which reads what the core hands it and proposes typed values
the core validates, shows and acts on with the user's approval. tacplus makes
the split structural: the advisor is its own unit, and the build fails if that
unit depends on anything of the service but the one interface tacplus
generates for it.

Declare where the advisor lives in `tacplus.yaml` (a crate in Rust, a package
directory of the service's module in Go, a package of the service's sources in
Java: `src/main/java/com/example/skipper/advisor`), and depend on llmproxy, the one
service an advisor reaches a model through:

```yaml
kind: service
language: rust
depends: [llmproxy]
advisor:
  path: advisor     # the advisor's own crate
```

and declare the client in proto as for any S2S call:
`option (spec.grpc_s2s_client) = {service: "llmproxy.LlmProxy"};`.
Generation refuses an advisor whose service has no S2S client to the service
whose `(spec.service).name` is `llmproxy`.

### What tacplus generates (Rust)

| Generated | Where | What it is |
|---|---|---|
| The model port | `<output>/advisor/`, crate `<crate>-advisor` | `ModelPort`, one async method per unary rpc of llmproxy's service, typed on llmproxy's own messages (`wire::`), each taking the `trace_id` of the request the advisor answers. `wire::` re-exports llmproxy's messages and enums only, never the raw transport client beside them. `ModelPortError` carries the failed call's status code and message. |
| The gate | `<output>/advisor/build.rs` | Fails every build of the model crate, so every build of the core, when the advisor's `Cargo.toml` could reach the service. |
| The core's adapter | `<crate>::advisor_port::ModelPortAdapter` | `ModelPort` over the generated llmproxy S2S client: the service's own token on every call, and the advisor's `trace_id` on the request. |

The core builds the adapter from its ServiceManager and passes the advisor
only the port:

```rust
use std::sync::Arc;
use skipper_model::advisor_port::{ModelPort, ModelPortAdapter};

let model: Arc<dyn ModelPort> = Arc::new(ModelPortAdapter::new(sm.clone()));
let advisor = advisor::Advisor::new(model, reads); // reads: a trait the advisor defines, the core implements
```

The advisor's crate depends on the port and nothing else of the service:

```toml
[dependencies]
skipper-model-advisor = { path = "../target/generated-sources/model/advisor" }
```

What else it reads (ticket status, the redacted config) it defines as traits
of its own, which the core implements and passes in: the advisor imports
nothing of the core, the state clients or the chassis.

### The gate

The port's build script reads the advisor's manifest as TOML, never its source
text, and refuses a dependency, in any of its dependency tables (normal, dev,
build, and target-specific ones), when:

- its package is a crate of the generated tree, renamed or not: the model
  crate (its state clients, S2S clients and ServiceManager), the types crate
  (its raw transport stubs), any chassis crate (`token`, `key`,
  `servicemanager`, ...);
- it is a path dependency other than the port: the core, or any other crate of
  the repository;
- it comes from git;
- the advisor's manifest, or the workspace it belongs to, patches or replaces
  it.

A `{ workspace = true }` dependency is judged by the entry it inherits. An
advisor directory with no readable `Cargo.toml` fails the build too. The build
fails with `tacplus LLM rule:` and one line per dependency it refused. It is
an ordinary build failure: a service's `just gates` runs it with no tacplus
verb.

### What tacplus generates (Go)

| Generated | Where | What it is |
|---|---|---|
| The model port | `<output>/advisor/`, package `advisor` | `ModelPort`, one method per unary rpc of llmproxy's service: `Generate(ctx, traceID string, req *CompleteRequest) (*CompleteResponse, error)`, typed on llmproxy's own messages, which the package aliases (`advisor.CompleteRequest`), with their oneof wrapper types and enum values, and never the raw transport client beside them. An error is the call's gRPC status error. |
| The gate | `<output>/advisor/llm_rule_test.go` | `TestLLMRule`, run by the service's `go test ./...`: fails when the advisor's packages could reach the service. |
| The core's adapter | `<output>/s2sm/advisor_port.go`: `sm.NewModelPortAdapter(*ServiceManager)` | `advisor.ModelPort` over the generated llmproxy S2S client, with a copy of the request carrying the advisor's `trace_id`. |

```go
import (
	"example.com/skipper/advisor"            // the advisor: imports only model/advisor
	sm "example.com/skipper/model/s2sm"
)

var model = sm.NewModelPortAdapter(serviceManager) // an advisor.ModelPort
```

The Go gate reads what `go list -deps -test` resolves for the advisor's
packages, not their source text. It fails when one of them (its tests
included) imports, of the service's module or the generated tree, anything but
the model port and the advisor's own packages: the ServiceManager and its
clients, the state clients, the chassis (`token`, `key`, ...), the types
packages (their raw transport stubs), the core. And it fails when anything the
advisor depends on there is not something the model port itself depends on.
An advisor directory with no Go package fails too.

### What tacplus generates (Java)

The advisor is a package of the service's own Maven module, as tacplus.yaml
names its directory, e.g. `src/main/java/com/example/skipper/advisor`, which is
`com.example.skipper.advisor`: it and its subpackages are the advisor. It may
not be the generated tree's package (`<base>`), inside it or contain it.

| Generated | Where | What it is |
|---|---|---|
| The model port | `<base>.advisor` in `<output>/src/main/java` | `ModelPort`, one method per unary rpc of llmproxy's service: `Upstreamllm.CompleteResponse generate(String traceId, Upstreamllm.CompleteRequest request)`, typed on llmproxy's own message classes, and never the raw transport stub (`LlmProxyGrpc`) beside them. A failed call throws `ModelPortException`, unchecked, with its status code (`getCode()`). |
| The gate | `<base>.advisor.LlmRule`, and `<output>/src/test/java/.../advisor/LlmRuleTest.java` | `LlmRule.check()` fails when the advisor's classes could reach the service; `LlmRuleTest`, a JUnit 5 test, runs it in the service's tests. |
| The core's adapter | `<base>.s2sm.ModelPortAdapter`, `new ModelPortAdapter(serviceManager)` | `ModelPort` over the generated llmproxy S2S client, with a copy of the request carrying the advisor's `trace_id`. |

```java
import com.example.skipper.advisor.Advisor;               // the advisor: references only <base>.advisor and the messages
import com.example.skipper.model.advisor.ModelPort;
import com.example.skipper.model.s2sm.ModelPortAdapter;

ModelPort model = new ModelPortAdapter(serviceManager);
Advisor advisor = new Advisor(model, reads); // reads: an interface the advisor defines, the core implements
```

tacplus writes no pom: the service's module compiles the generated tree beside
its own sources, as every Java service does, and, with an advisor, also takes
`<output>/src/test/java` as a test source root (with `build-helper-maven-plugin`'s
`add-test-source`, or `maven-compiler-plugin`'s `compileSourceRoots`) and JUnit
Jupiter as a test dependency, so its `mvn test` runs `LlmRuleTest`.

The Java gate reads the compiled classes, as the JVM links them, never their
source: it runs the JDK's `jdeps` in process (`java.util.spi.ToolProvider`), so
it needs a JDK, not a JRE. The service is every class compiled into the same
directory as `LlmRule` (`target/classes`) and beside it for the tests
(`target/test-classes`; Gradle's `build/classes/java/test`). The check fails
when a class of the advisor's packages, its tests' included, references a class
of the service other than the port's and what the port itself references (the
message classes, and what they reference): the ServiceManager and its clients,
the state clients, the chassis (`TokenWrapper`, the key), the raw transport
stubs, the core, the adapter. It fails too when there is no class of the
advisor's package. A class compiled in another module is not seen as the
service's: keep the advisor in the module that compiles the generated tree.

The gate is about what the advisor can name. It does not stop an advisor that
depends on a third-party network library (a crates.io crate, a Go module, a
Maven artifact) from
opening a connection of its own; such a connection carries no token, so a
tacplus service refuses it. Nor does it see a class loaded by name at run time
(Java reflection), which names nothing a linker resolves.

## Distributed Tracing

A trace follows one piece of work through the fleet in the `trace_id` field
(field 200). The rules (`tacplus-dev/roadmap:decisions/trace-propagation-2026-11-03.md`, #313):

- the field is on the message itself;
- your code copies it onto every message its work causes;
- tacplus copies it across projections and transformations;
- it is cleared whenever a value is stored.

### Where the field is

tacplus injects `string trace_id = 200;` and `bool noop = 201;` into every
message of your protos. That includes the messages it generates from them:
transformation outputs, the state service's requests, the record query plane
and the write surface. Since 2.7 (#327) it also injects them into every message
of the sys contract (`sys/*.proto`): its requests, responses, events, records,
state and redo types, e.g. `redolog.RedoAppend`, `query`, `mcp` and
`servicehealth`. `sys/tokenrequest.proto` and `trace.TraceRequest` declare the
two fields themselves. These are the exceptions, each for a reason:

| Message | Why it has no field 200 |
|---|---|
| `sys/spec.proto`'s option schemas | Annotation schemas, read by the compiler and never sent on the wire. |
| `<T>Public` (public view) | A renderer is handed only the SHOW fields, so a trace never reaches it (privacy). `<T>ToPublic` has nothing to copy it into. |
| `trace.TraceEvent` | It is the trace's own record. It carries the trace it reports as `trace_id = 1`. |
| A message that already declares `trace_id` or `noop` at another number | The field is the author's own and is left as declared. In 3.0 it is a generation error, and a warning before that (#328). |

### Your code propagates it

No context, thread-local or task-local value carries a trace. A generated
wrapper cannot know which of your outgoing calls a request caused: one S2S
channel multiplexes many users' work. So when a handler receives a message
with a non-empty `trace_id`, it **must** copy that value onto every message it
sends because of that request: an RPC, a publish or a command. A call that the
request does not cause does not carry it: background work, unrelated fan-out,
batching across requests. Say why where you make that call, e.g.
`// trace: unrelated: <why>`.

```go
// Go
func (s *myServiceImpl) HandleRequest(ctx context.Context, req *pb.MyRequest) (*pb.MyResponse, error) {
    downstream := &otherpb.OtherRequest{
        // ... business fields ...
        TraceId: req.TraceId,  // propagate: always copy
    }
    return s.sm.Grpc().Clients().Other().OtherApiClient().DoSomething(ctx, downstream)
}
```

```rust
// Rust
async fn handle_request(&self, req: MyRequest) -> Result<MyResponse, ProtoError> {
    let downstream = OtherRequest {
        trace_id: req.trace_id.clone(),  // propagate
        ..Default::default()
    };
    self.sm.s2s().other().other_api_client().do_something(downstream).await
}
```

The same pattern applies in Java, TypeScript and Python. Omitting the
`trace_id` on a causal call breaks the trace chain from there on.

### Test that it propagates

Because propagation is your code, each handler that makes causal calls has a
test asserting that the `trace_id` it received arrives on each of them (a
standing rule for loopers, tacplus-dev/looper#51). Give the handler its
downstream client through an interface you can replace, send it a request
with a valid trace id (see The trace id's format) and read field 200 off what
it sent:

```go
// Go: a fake of the generated gRPC client interface records the request.
type recordingOther struct {
    otherpb.OtherApiClient
    got *otherpb.OtherRequest
}

func (r *recordingOther) DoSomething(ctx context.Context, in *otherpb.OtherRequest, _ ...grpc.CallOption) (*otherpb.OtherResponse, error) {
    r.got = in
    return &otherpb.OtherResponse{}, nil
}

func TestHandleRequestPropagatesTrace(t *testing.T) {
    other := &recordingOther{}
    s := &myServiceImpl{other: other}
    const trace = "okSty4Lx0b2iMa8ciGOpGQ"
    if _, err := s.HandleRequest(context.Background(), &pb.MyRequest{TraceId: trace}); err != nil {
        t.Fatal(err)
    }
    if other.got.GetTraceId() != trace {
        t.Fatalf("downstream trace_id = %q, want %q", other.got.GetTraceId(), trace)
    }
}
```

```java
// Java: an in-process server stands in for the downstream service.
@Test
void handleRequestPropagatesTrace() throws Exception {
    AtomicReference<OtherRequest> got = new AtomicReference<>();
    String name = InProcessServerBuilder.generateName();
    Server server = InProcessServerBuilder.forName(name).directExecutor()
        .addService(new OtherApiGrpc.OtherApiImplBase() {
            @Override
            public void doSomething(OtherRequest req, StreamObserver<OtherResponse> out) {
                got.set(req);
                out.onNext(OtherResponse.getDefaultInstance());
                out.onCompleted();
            }
        }).build().start();
    ManagedChannel channel = InProcessChannelBuilder.forName(name).directExecutor().build();
    MyServiceImpl service = new MyServiceImpl(OtherApiGrpc.newBlockingStub(channel));

    String trace = "okSty4Lx0b2iMa8ciGOpGQ";
    service.handleRequest(MyRequest.newBuilder().setTraceId(trace).build());

    assertEquals(trace, got.get().getTraceId());
    channel.shutdownNow();
    server.shutdownNow();
}
```

```rust
// Rust: the handler is generic over a trait for its downstream call.
struct Recording(std::sync::Mutex<Option<OtherRequest>>);

#[tonic::async_trait]
impl OtherApi for Recording {
    async fn do_something(&self, req: OtherRequest) -> Result<OtherResponse, ProtoError> {
        *self.0.lock().unwrap() = Some(req);
        Ok(OtherResponse::default())
    }
}

#[tokio::test]
async fn handle_request_propagates_trace() {
    let other = Recording(Default::default());
    let svc = MyService { other: &other };
    let trace = "okSty4Lx0b2iMa8ciGOpGQ";
    svc.handle_request(MyRequest { trace_id: trace.into(), ..Default::default() })
        .await
        .unwrap();
    assert_eq!(other.0.lock().unwrap().as_ref().unwrap().trace_id, trace);
}
```

A call you mark `// trace: unrelated: <why>` gets the opposite assertion: it
carries no `trace_id`.

### Helpers that build the request take the trace

A generated helper that builds its request itself, from a key or from nothing
(a state client's `Fetch<F>(ctx, key)`, the record readers), has no request
of yours to copy the trace onto. Since 2.7 (#327) each has a **traced form**
that takes the `trace_id` and puts it on every request it sends; today's form
is the traced one with no trace, and stays until 3.0, which keeps only the
traced one (#328).

| Language | Traced form |
|---|---|
| Go | `<Helper>Traced(<same arguments>, traceID string)`, e.g. `FetchPlayersTraced(ctx, key, req.TraceId)` |
| Java | an overload with a trailing `String traceId`, e.g. `fetchPlayers(key, req.getTraceId())` |
| Rust | `<helper>_traced(<same arguments>, trace_id: &str)`, e.g. `fetch_players_traced(key, &req.trace_id)` |

```go
// Go: the read this handler causes carries its trace.
player, err := s.state.FetchPlayersTraced(ctx, req.PlayerId, req.TraceId)
```

The helpers with a traced form:

| Helper | Go / Java / Rust | Requests it traces |
|---|---|---|
| State singleton fetch | `<F>().FetchTraced` / `fetch<F>(traceId)`, `<f>().fetch(traceId)` / `<f>().fetch_traced` | `Get<F>` |
| State collection fetch-all, put, delete | `FetchAll<F>Traced`, `Put<F>Traced`, `Delete<F>Traced` / `fetchAll<F>`, `put<F>`, `delete<F>` overloads / `fetch_all_<f>_traced`, `put_<f>_traced`, `delete_<f>_traced` | `GetAll<F>`, `Put<F>` (the stored value still keeps no trace), `Delete<F>` |
| State collection fetch by key, query (Go) | `Fetch<F>Traced`, `Query<F>Traced`, `WatchQuery<F>Traced` | `Get<F>`, `Query<F>`, `WatchQuery<F>` |
| State view reads (Go) | `Fetch<V>Traced`, `FetchAll<V>Traced`, `ContainsKey<V>Traced`, `KeySet<V>Traced`, `Size<V>Traced`, `Watch<V>Traced`, `Query<V>Traced`, `WatchQuery<V>Traced` | the view's RPC |
| State queue consume/peek/size (Go) | `ConsumeTraced`, `PeekTraced`, `SizeTraced` | the boundary's RPC |
| Record reader | `GetTraced`, `ListTraced` / `get`, `list` overloads / `get_traced`, `list_traced` | the read; a list's create, page and release |
| External token | `TokenForExternalTraced` / `tokenForExternal(audience, traceId)` / `token_for_external_traced` | `MintExternalServiceTokenRequest` |

The rows marked (Go) are helpers only the Go state client has; the Java and
Rust state clients read those boundaries from their local cache, which sends
nothing. In Java, pass `""`, never `null`, for no trace.

Not traced, by design:
- the state client's background watch loops and the ServiceManager's startup
  config fetch: no request causes them;
- the helpers that send your own message (a singleton's `Set`, a topic's
  `Publish`, a queue's `Offer`, a command): you set its `trace_id`, as on any
  message you build. `Set` sends the value it stores, whose trace is cleared,
  so a `Set` goes out untraced;
- a topic's `Subscribe` (Go): it sends the EventBus `SubscribeRequest` you
  pass, which mirrors the platform's EventBus contract and has no field 200;
- the generated record C2S read handlers need nothing from you: they call the
  reader's traced form with their own request's `trace_id`.

`cross-test/trace-carry` (in `just gates`) drives each traced form in Go, Java
and Rust and reads field 200 off every request it sends, and checks that every
generated sys message has field 200.

### Projections and transformations copy it

Every generated projection carries its source's `trace_id`. This covers each
`(spec.transformation)` output and each projection a `(spec.record)` /
`(spec.event)` source dispatches: Go `Extract<Row>From<Source>` and
`<Source>ToProjections`, Java `extract<Row>From<Source>` and
`<source>ToProjections`, Rust `extract_<row>_from_<source>` and
`<source>_to_projections`. A split message stays on its trace.

### Stores clear it

A trace is never recorded. Every generated path that persists a value clears
field 200 on a copy just before it is written, and leaves your message as it
was:

| Store path | Go / Java / Rust |
|---|---|
| The record dispatch hands each projection row to its insert callback | `Handle<Source>` / `handle<Source>` / `handle_<source>` (Rust's `<Row>Row` holds only the timeseries columns) |
| A `service_store`'s disk helpers write a snapshot or a redo record | `Save<T>`, `Record<T>`, `Snapshot<T>` / `save<T>`, `record<T>`, `snapshot<T>` / `save_<t>`, `record_<t>`, `snapshot_<t>` |
| A store service's generated wrapper hands its handler the row to write | `<T>StoreService.Put`, and the record write surface's `Put<T>`, `InsertIfAbsent<T>`, `ReplaceIfUnchanged<T>` (item and `expected_item`) and each `Apply` op. The call's own trace still goes to its trace events. |
| A record store's subscription (its write path) hands its handler the event | The store-derived subscriptions of a `(spec.record_store)`. The trace event is published first. |
| A state client sends a value to be stored | `Put<F>` and a singleton's `Set` |

A read therefore never returns a stored `trace_id`. The trace stays on
messages that are delivered rather than stored: topic publishes, queue offers,
commands, and the subscriptions of a service that is not a store. Their
receiver propagates it. `cross-test/trace-carry` (in `just gates`) checks the
projection copy and a write followed by a raw read of the store, in Go, Java
and Rust.

### The trace id's format

A trace id is 22 characters of the base64url alphabet (`A`–`Z`, `a`–`z`,
`0`–`9`, `-`, `_`, no padding): 128 bits from a CSPRNG (#265). An empty
`trace_id` means the message is not traced. Generated validation checks a
non-empty field 200 on every message, at every service wrapper (Go, Java,
Rust) and before a client sends (Python, TypeScript); the Swift and C# lite
clients validate no fields and leave it to the server. The first check that
fails refuses the message with `INVALID_ARGUMENT`, naming the field and the
reason and never echoing the value:

| Check, in order | Reason |
|---|---|
| Every character is in the alphabet (checked first, so a non-ASCII value is refused here whatever a language counts as its length) | `trace_id: invalid character` |
| Exactly 22 characters | `trace_id: wrong length` |
| Enough entropy: at least 10 distinct characters; no period of 11 or less (`s[i] == s[i+p]` all along); fewer than 11 of its 21 neighbouring pairs a step of −1, 0 or +1 in the alphabet's order | `trace_id: low entropy` |

So a hand-typed or guessable value (`trace-1`, a UUID, `AAAA…`, `ABCD…`) never
counts as a trace. A random id fails the entropy check about once in 10⁸
draws; whoever issues ids draws again. An author's own `trace_id` at another
number, and `trace.TraceEvent.trace_id = 1`, are not checked. Every language is
held to one fixture, `cross-test/fixtures/trace_id_vectors.json`
(`just trace-id`). In tests, set a valid id such as `okSty4Lx0b2iMa8ciGOpGQ`.

### `trace_id` on HTTP routes is reserved

On REST and W2S over HTTP the gateway reads a `trace_id` query parameter and
sets it into field 200 before routing, so the name belongs to the platform.
Generation fails when an rpc with an HTTP route (an rpc of a c2s service, or a
gateway event service's `Publish` route) takes a request with a field of its
own that would be read as the trace: named `trace_id` or `traceId` at a number
other than 200, or with a JSON name, `(spec.json_key)` or
`(spec.json_aliases)` of either. Rename the field.

### Starting and watching a trace

A trace is a troubleshooting session, never a record. The platform's half
(tacplus-dev/kernel#113, tacplus-dev/eventbus#63, tacplus-dev/gateway#101):

- **Trace tokens.** The kernel issues a trace token on request: a compact
  JWS signed with the kernel's EdDSA or ES256 key, whose header is exactly
  `alg` and `kid` and whose payload is exactly `aud` (`trace`), `trace_id`,
  `scope` (a tenant's tid, or `platform`), `requester` (a compact subject: the
  SPIFFE path without `spiffe://<trust domain>`), `iat` and `exp` (at most an
  hour after `iat`, no renewal), at most 512 bytes. It has no `iss`, so it
  never passes as an identity token. `sys/trace.proto`'s `TraceTokenClaims` is
  its payload, typed.
- **Generated verification.** The token chassis verifies one against the
  kernel's JWKS (the generated `JwkCache`'s keys): Go
  `token.VerifyTraceToken(raw, keyFor, now)`, Java
  `TraceTokens.verify(raw, keyFor, nowEpochSeconds)`, Rust
  `token::verify_trace_token(raw, key_for, now)`. Each returns the claims, or
  refuses naming the failing check (`trace token: expired`, `aud is not
  trace`, ...) and never the token; a reader drops a refused token silently.
  `cross-test/trace-token` holds the three to one fixture
  (`cross-test/fixtures/trace_token_vectors.json`, `just trace-token`).
- **Attaching** a request needs only the token (possession): the CLI's
  `--trace` flag or `TACPLUS_TRACE_ID`, the gateway's `?trace_id=` or the
  webapp's trace icon. The gateway verifies it and puts the trace id inside it
  into field 200; a token that fails is dropped silently, and a query
  parameter that differs from the body's field 200 is refused with `400`.
  Downstream hops carry only the id, in field 200, which every generated
  server wrapper validates (The trace id's format) and your code propagates as
  above.
- **Watching** (`WatchTrace` on the event bus) needs the token and a trace role
  covering its scope: the tenant trace role within one tenant, the platform
  trace role across tenants. Every watch is audited. A hop in another tenant
  than a tenant-scoped watch's shows as one `TRACE_EVENT_KIND_CROSSED_CONTEXT`
  event: the trace id, the kind and the time, nothing else.
- **Events** are the wrappers' typed `trace.TraceEvent`s, published by the Go,
  Java and Rust server wrappers for a request with a non-empty, valid
  `trace_id`, after its auth and validation pass: on arrival
  (`INTERNAL_REQUEST`) and on response (`INTERNAL_RESPONSE`). Each carries the
  service and instance (`round`), the method (`rpc`), the time, the hop's
  tenant (`tid`, the verified caller's) and the caller's compact subject
  (`peer`); a response event adds the gRPC `status`, `duration_ms` and, on
  failure, `error`. Never a body, a secret, a token, a name or an address. They
  go to an ephemeral topic: no retention, archive or redo, dropped when nobody
  watches.

## Accounting

Accounting says who called what, and what became of it: "user x made call y to
service s, and it was permitted, denied or failed", with typed numbers such as
the records a query returned. It never carries data (#273). It is durable and
always on, unlike a trace, which is never recorded; the two share only
`trace_id` and `request_id`.

### One record per call

The generated Go, Java and Rust service wrappers emit exactly one
`accounting.RpcCompleted` per call of an accounted RPC, on every exit path:
a call refused by authentication, by its auth check, by request validation or
a declared guard is recorded as well as one its handler served. The record
carries the method, the duration, the gRPC status `code`, a typed `outcome`
and a typed `reason`, the verified caller's claims (`sub`, `aud`, `iss`,
`azp`, `act`; none when authentication failed) and the handler's metrics.

The outcome is a function of the status code alone, the same in every
language (`pkg/internal/common/accountingpolicy`):

| Code | Outcome | Level |
|---|---|---|
| `OK` | `PERMITTED` | INFO |
| `UNAUTHENTICATED` | `DENIED_AUTHN` | WARN |
| `PERMISSION_DENIED` | `DENIED_AUTHZ` | WARN |
| `INVALID_ARGUMENT`, `NOT_FOUND`, `ALREADY_EXISTS`, `FAILED_PRECONDITION`, `OUT_OF_RANGE` | `INVALID` | WARN |
| any other | `FAILED` | ERROR |

The reason says where the call stopped: `TOKEN_REJECTED` (authentication),
`NOT_ENTITLED` (the method's auth check), `POLICY_DENIED` (a declared guard:
namespace, owner, tenant, device, egress), `REQUEST_INVALID`, `HANDLER_ERROR`
(the handler returned the error), `RESPONSE_INVALID` or `INTERNAL`; none on a
permitted call. A denied call is therefore `DENIED_AUTHZ` with `NOT_ENTITLED`
or `POLICY_DENIED`, never reconstructed from an error text.

### Metrics a handler attaches

A handler may attach typed numbers to its call's record (`RpcMetrics`):
`records_returned` and `bytes`. Numbers only, so they cannot carry data. A
call outside an accounted RPC ignores them.

| Language | Attach |
|---|---|
| Go | `am.SetRecordsReturned(ctx, n)`, `am.AddBytes(ctx, n)` on the context the handler received (unary RPCs) |
| Java | `AccountingManager.Metrics.setRecordsReturned(n)`, `AccountingManager.Metrics.addBytes(n)` on the handler's thread |
| Rust | `am::set_records_returned(n)`, `am::add_bytes(n)` inside the handler's future |

### No data, enforced

Every string or bytes field reachable from `accounting.Event`, and from a
declared `accountingrecord.AccountingRecord`, must be an identifier or an
enum-like code and say so with `(spec.accounting_safe)`; generation fails on
one that does not, and refuses the annotation on any other type. Error texts
and stack traces go to the console at DEBUG only, never to the sink. The free
text events of earlier releases (`RpcError`, `TokenRejected`,
`CommandExecuted`, `ToolUsed`, `SubagentStarted`, `FileModified`,
`Diagnostic`, `ErrorContext`) are gone, with their emitter methods.

A proto set that declares the accounting record declares the typed fields the
sink fills: `accounting.RpcOutcome outcome`, `accounting.RpcReason reason`,
`int64 records_returned` and `int64 bytes`, beside `method`, `code` and
`duration_ms` (`cross-test/proto-accounting-sink`).

### Accounting never accounts for itself

Storing accounting is itself RPCs, and every RPC is accounted, so:

- the accounting topic's own publish RPC is not accounted (by type, in the
  generated broker wrapper);
- the generated accounting publisher sends `x-tacplus-accounting-internal`,
  and a wrapper that sees it on a call whose verified caller is a service
  (token `sub_type` `service`) records nothing. A user's call is recorded with
  or without it: a user cannot switch its own accounting off. (S2S RPCs are not
  accounted at all: the accounting enums carry the C2S RPCs);
- the pipeline's own health is counted, never recorded: the sink's
  ingested, dropped and spool-depth counters (Go `EventBusSink.Stats()`).

Accounting records go to the tenant's own Stratum, the system's to the system
Stratum; the store side is `tacplus-dev/stratum#24`.

### Calls to non-tacplus HTTP APIs

A call that is not a tacplus RPC (the Kubernetes API, a cloud provider, any third-party HTTP API) has no field 200, so the trace travels as a request header instead. When the request has a non-empty `trace_id`, every outgoing HTTP call made in the course of fulfilling it carries:

- the W3C Trace Context `traceparent` header, `00-<trace_id>-<parent-id>-01`, when the `trace_id` is a W3C trace-id (32 lowercase hex characters, not all zero); `<parent-id>` is 16 lowercase hex characters, fresh for the call and not all zero;
- otherwise `X-Tacplus-Trace-Id: <trace_id>`, the value verbatim, percent-encoded only if it holds a character no header value can carry.

An empty `trace_id` sends neither header. Most HTTP servers accept and ignore a header they do not know, so the header is safe to send to any API. Log the `trace_id` on the handler's own log lines too, so the chain can be joined from the service's logs. (Decided in tacplus-dev/kmaker#12.)

```go
// Go
func setTraceHeader(h http.Header, traceID string) {
    if traceID == "" {
        return
    }
    if isW3CTraceID(traceID) { // 32 lowercase hex, not all zero
        var parent [8]byte
        for parent == [8]byte{} {
            _, _ = rand.Read(parent[:])
        }
        h.Set("traceparent", "00-"+traceID+"-"+hex.EncodeToString(parent[:])+"-01")
        return
    }
    h.Set("X-Tacplus-Trace-Id", traceID) // percent-encode if it holds a control character
}
```

## Fleet Build

A service is generated alone, in its own repo, against its own proto plus the sys
contract and the protos of its `depends`. A **fleet** is what runs those services
together, and it is declared in a deployment repo, one per fleet:

```yaml
# fleet.yaml
registries:
  - https://github.com/tacplus-dev/registry.git     # ordered; disjoint; unioned
  - https://gitlab.com/acme/registry.git            # a private one, if any
tacplus: "2.2"                                      # floor, MAJOR.MINOR (a fleet on main: none, or main; tacplus.lock, Following main)
images: release                                     # optional: release (default) or source, below
services:
  - name: kernel
    version: "0.1"                                  # release line, MAJOR.MINOR -> its highest released patch; required
    repo: https://github.com/acme/our-kernel.git    # the implementation THIS fleet runs; required, no default
  - name: llmproxy
    version: "0.2.1-rc.1"                           # an explicit pre-release: only when named
    repo: https://github.com/tacplus-dev/llmproxy.git
launcher:                                           # required with a gateway: what its image runs under
  version: "0.1"                                    # a release line, as for a service
  repo: https://github.com/tacplus-dev/launcher.git
box: true                                           # optional: also the fleet's box, below
```

### Service versions

A fleet pins each service by **release line**, never by commit or branch, the same rule
as the tacplus floor:

| `version:` | runs |
|---|---|
| `"0.4"` (MAJOR.MINOR) | the highest released `v0.4.PATCH` tag of the service's repo, by number; pre-releases are never taken |
| `"0.4.3-rc.1"` (MAJOR.MINOR.PATCH-pre) | exactly the tag `v0.4.3-rc.1`: a fleet that needs an unreleased fix says so, per service |
| `"0.4.3"` | refused: state the line; `fleet.lock` records the patch |
| missing | refused: there is no implicit `main` |

A line with no release, or a pre-release that was never tagged, is refused by name. The
service's repo must be a git repository (a local clone as `file:///path`): a plain
directory has no releases to resolve.

**Release images come from the service's repo.** Its release CI publishes
`ghcr.io/<owner>/<repo>:<version>` from its `vX.Y.Z` tag. Under `images: release`
the fleet skips the image lookup for the gateway and services that declare `fleet-built: true`.
For every other tagged service, the fleet looks up the digest and refuses a release
without its image. The lookup requires a repo on github.com. A private package needs
`GH_TOKEN` (or `GITHUB_TOKEN`) with `read:packages`, the token the fetch layer already
sends to github.com.

**A fleet that builds its own images says `images: source`.** Then the fleet build asks
for no published image: it locks each service's release by its tag's commit, which is
what the fleet's own image build (`images/build.sh` in a deployment repo, say) builds
from, with `build/proto`. `fleet.lock` reads `images: source` and records no `image` for
any tagged service; everything else (the version resolution, the floors, the dependency closure,
the proto merge and the whole-fleet checks) is unchanged. The build makes no request to
ghcr.io and needs no `read:packages` token. It is the bridge for services whose release
images are not published yet (tacplus-dev/roadmap `decisions/ci-on-gitlab-2026-10-27.md`,
2026-11-22 addendum): a published image proves the service's own release built it, a
source lock only the commit. Deleting the line restores the `images: release` rules.
Any other value of `images` is refused.

`dependencies.yaml` beside it holds the language and tool pins for everything
generated from the fleet's merged protos (its `tools.node` is the `engines.node` of every
generated TypeScript chassis package, `>=22.15.0 <23 || >=24` when it has none). `tacplus fleet build` then:

1. unions the registries, refusing a name or id that appears in two;
2. resolves each service's version to its exact release and, when the fleet uses it,
   that release's image (above),
   fetches the implementation at its tag (for its commit and its `depends`) and gathers its **contract** from the registry's home for it: the proto
   whose file-level identity is the name, plus everything it imports, so a proto repo
   shared by many services contributes only this service's files. The contract's
   `registry.yaml` must carry the registry's id (a fleet may run its own kernel, never
   under a different number) and the proto must declare the registered name;
3. checks every `depends` of every service is in the fleet, at a version satisfying the
   dependent's floor: this is where the kernel build follows the dependency;
4. merges the protos (each service's protos and lock, the fleet's pins) into `build/proto`,
   stamps the fleet's caller lists (every `service_s2s` declaring
   `auth_services_from_fleet` gets the fleet services that declare a client of it), and
   runs the whole-fleet checks: routing and C2S host labels served, one SMB authority,
   exactly one minter, a complete and collision-free registry;
5. writes `fleet.lock`: the commit of every registry and, for every service, the exact
   version, its commit, its release image by digest when used,
   its `inputs_digest`, and what it contributes to the gateway
   ([below](#contributing-to-the-gateway)); and the launcher's version and commit; with
   `box: true`, the fleet's box manifest and box lock ([below](#the-fleets-box)). A
   re-lock that moves nothing keeps the recorded builds under `gateway:`, `built:` and `box:`.

```yaml
# fleet.lock (excerpt)
services:
  - name: kernel
    id: 1
    version: 0.1.4
    repo: https://github.com/acme/our-kernel.git
    commit: 6f1c0a…
    image: ghcr.io/acme/our-kernel@sha256:9b2e…
    inputs_digest: 41d7…
```

A deploy from a lock is reproducible, and diffing two locks shows which services moved and
to which version. Re-running `tacplus fleet build` re-locks: it takes a new patch of every
stated line by itself; a new minor is a one-line `fleet.yaml` change (on `0.x` a minor may
break). `tacplus fleet build --check` changes nothing: it lists, per service, the locked
version, a newer patch of its line (which re-locking takes) and a newer minor, and exits
non-zero when re-locking would change `fleet.lock`. For a pre-release pin it reports the
line's release once one is out, so the fleet can return to the line.

**A service can run its main release instead of its line's (#981).** A deployment that
rolls a service to the commit its `main` was last green at names it in `releases.yaml`,
beside `fleet.yaml`, with the commit and the image built from it, as the release record
tacplus-dev/build publishes (`release-<repo>`, version `main`) gives them:

```yaml
# releases.yaml: written by the deployment (a job, from the records), not by hand
releases:
  - name: kernel
    commit: 0123456789abcdef0123456789abcdef01234567                    # the full commit, 40 hex
    image: us-docker.pkg.dev/acme/tacplus/kernel:main-0123456789ab@sha256:9b2e…   # by digest
```

The service is locked at that commit exactly as it would be at a tag's: its `tacplus.yaml`
(`depends`, `contribute`) and, when the contract lives in its own repo, its contract are
read there, so `build/proto`, the whole-fleet checks and its `inputs_digest` are the
commit's; swapping only the image would run main's code against the tag's contracts. Its
lock entry records `version: main-<12 hex>`, the commit and `pinned: true`, which
a reader of the lock checks before taking `version` for a release. `fleet.yaml` still
states its line: a dependent's floor on it is checked against that line, a main release
being taken to be at or past it. A service `releases.yaml` does not name resolves its
line as before; without the file nothing changes. The build refuses a name the fleet does
not run or one given twice, a commit that is not 40 lower-case hex or that the repo does
not have, an image not by digest (`<name>@sha256:<64 hex>`), and an image tagged other than
the commit's `main-<12 hex>`. **Under `images: source` the image is optional:** the fleet
builds every image itself from the locked commit, so an entry may give only `name` and
`commit`, and its lock entry then records no image, as for a tag's; one that does give an
image is checked and recorded unless the service is the gateway. Under `images: release`
a main record for the gateway or a declared fleet-built service may omit the image.
The lock omits the image for both. Other main records require an image by digest. The commit is trusted to be a release the deployment chose:
the build checks that it exists, not that it is on `main`. `--check` reports such a service
as `pinned main-<12 hex> (releases.yaml)`, never behind its line. A changed commit, a
different release image, or a switch between source and declared fleet builds marks it
stale. For a new commit without an image, only the build checks the declaration.
`tacplus fleet gateway` checks a pinned service, and a pinned gateway, out at its commit.

The state host, gateway and operator use the merged tree for generation. They run
`tacplus build --src build/proto` at their locked commits. Under `images: release`,
the fleet takes published service images except for the gateway and services that
declare `fleet-built: true`. The fleet builds those images in separate steps; every
other image is built and published by its own repo's release or, under `images: source`,
by the fleet from the locked commit, and the shared registry locks guarantee the two agree.
See [The gateway image](#the-gateway-image) and [Fleet-built service images](#fleet-built-service-images).

### Which services a fleet builds

A service generated from its own contract and its `depends` can run the image its release
published, as is: oauth is one. A service that handles the fleet's own types cannot: it is
generated from the fleet's merged protos, so its release, built without this fleet, does
not know them, and the fleet must build it from its locked commit against `build/proto`.
The state host is one (it holds every service's config and state), the gateway another.
**The service says so itself**, in its `tacplus.yaml` (#1038):

```yaml
# tacplus.yaml
fleet-built: true   # a fleet builds me from my locked commit; unset: my release image runs as is
```

The authority records the same fact as `fleet_built: <why>`, set with
`tacplus registry register NAME --fleet-built WHY`. Under `images: release` (the
default), `tacplus fleet build` refuses a service when its `tacplus.yaml` at the
locked commit and the registry disagree, and reports what each says. The fleet
always builds the gateway. It also refuses a release image when a service
requests a whole-fleet scope or hosts an RPC service with
`auth_services_from_fleet: true`, even when both declarations are missing.
Under `images: source`, either declaration is accepted.

For a service with `depends`, `inputs_digest` describes the contracts in this
fleet. To check them against a pinned main release, run `tacplus build` with
`--generation-inputs` when generating the model for the image. This writes
`generation-inputs.json` to the model output directory, including on a cache
hit. Once the compiler resolves the output directory it removes the previous
metadata before generation. Publish only the output of a successful build.
The file contains the aggregate `inputs_digest` and a `contracts` map of proto
paths to SHA-256 digests of normalized descriptors.

Copy that JSON object into the matching `releases.yaml` entry as
`generation_inputs`, alongside the commit and image digest. Use the output
from the successful build of that image. A fleet lock describes the consuming
fleet and cannot establish what went into a release.

Under `images: release`, `tacplus fleet build` compares supplied metadata for
each pinned release image with its merged scope and names the service and
differing contract on a mismatch. A released client is checked against each
dependency's original contract before the fleet supplies its server's caller
list. Generate release metadata from the original service contracts before
any fleet supplies caller lists. In the presence of release metadata the
client lock digest covers these same original inputs. Without metadata the
lock retains the digest of the merged fleet inputs. The fleet-built server
still uses the actual caller list. The `--check` report only compares the
aggregate with the lock.

For a release selected by tag, put the evidence in a `tagged_releases` list
beside `releases` in `releases.yaml`. Each entry supplies the service `name`,
full `commit`, `image` as `repository@sha256:<digest>` and the same
`generation_inputs` object. Use the published index digest for a multi-platform
image and verify that all platforms share the same generation inputs.
A service can appear in only one list. The fleet still selects the version
from its line and resolves the image normally. If the selected commit or
image differs from the supplied evidence, refresh the evidence from the
matching release before relocking. The tag record never pins a version.

Older releases without evidence still build without the contract comparison.

For each public service in the global registry, the table gives its image source
when a fleet includes it under `images: release`. The reason for a fleet build
comes from the service's `fleet_built` entry.

<!-- Set REGISTRY_YAML to the absolute path of the global authority's registry.yaml.
Run these from the tacplus repository root to refresh the table or check for drift.
go run ./cmd/sitegen -fleet-registry "$REGISTRY_YAML"
go test ./cmd/sitegen -run '^TestFleetTableIsCurrent$' -fleet-registry "$REGISTRY_YAML"
-->
<!-- BEGIN generated fleet services -->

| Service | Image source | Why |
|---|---|---|
| admiral | Release | No `fleet_built` declaration. |
| blobstore | Release | No `fleet_built` declaration. |
| coop | Release | No `fleet_built` declaration. |
| doppelganger | Release | No `fleet_built` declaration. |
| eventbus | Fleet | generated from every service's config and state (`states: all`) |
| gateway | Fleet | dispatches to every service's surface (`grpc-servers: all`); `tacplus fleet gateway` builds its image |
| kernel | Fleet | holds every service's config and state (`states: all`) |
| kmaker | Release | No `fleet_built` declaration. |
| letsencrypt | Release | No `fleet_built` declaration. |
| llmproxy | Fleet | admits the callers the fleet stamps into its contract (`LlmProxy`'s `auth_services_from_fleet`) |
| mailbox | Release | No `fleet_built` declaration. |
| messaging | Release | No `fleet_built` declaration. |
| oauth | Release | No `fleet_built` declaration. |
| onscreen | Release | No `fleet_built` declaration. |
| opa | Fleet | authorizes every service's RPCs (`grpc-servers: all`) |
| operator | Fleet | composes every service's config and state (`states: all`) |
| pigeonhost | Release | No `fleet_built` declaration. |
| redo | Release | No `fleet_built` declaration. |
| seatrials | Release | No `fleet_built` declaration. |
| skipper | Release | No `fleet_built` declaration. |
| stratum | Fleet | subscribes to every record in the fleet (`records: all`) |
| tenantecho | Release | No `fleet_built` declaration. |
| webapp | Fleet | the gateway's own webapp, built into its image by `tacplus fleet gateway` |

<!-- END generated fleet services -->

How an author decides: a service whose generation reads the fleet is fleet-built. That is
one whose `tacplus.yaml` widens a scope to the whole fleet (`grpc-servers`, `grpc-clients`,
`states` or `records: all`), or whose contract declares `auth_services_from_fleet` (the
fleet stamps its callers, so a standalone build admits none). A service that reads only
its own contract and its `depends`' leaves the key unset.

`fleet.lock` says, for every service, where its image comes from and why:

```yaml
# fleet.lock (excerpt)
images: release
services:
  - name: oauth
    image: ghcr.io/tacplus-dev/oauth@sha256:5c1e…
    image_from: release              # the image above, its release's
  - name: gateway
    image_from: fleet                # no image: the fleet builds it from the commit
    fleet_built_by: gateway          # the fleet's gateway (tacplus fleet gateway)
  - name: stratum
    commit: 3ad52f…
    image_from: fleet
    fleet_built_by: fleet-built      # tacplus fleet images builds it
    fleet_built: true                # its tacplus.yaml declares fleet-built: true
```

`image_from` is `release` when the lock records an image from a tag or `releases.yaml`.
Otherwise it is `fleet`, and `fleet_built_by` gives the reason. The gateway records
`gateway`. Other services record `fleet-built` for a declaration under `images: release`,
or `images-source` under `images: source`. `fleet_built: true` records the declaration
at the locked commit. The build and `--check` print an `image` column. `--check`
prints `-` for a lock written before these fields, which stays valid (a re-lock adds them).

Under `images: release` (the default), `tacplus fleet build` locks a declared service by
its commit. It skips the release image lookup and omits any image given in `releases.yaml`.
For a declared service other than the gateway, the build refuses the locked commit if
it lacks a root `Dockerfile`, names an external base image without a digest, or declares
a `tacplus.yaml` language without a recipe. The supported languages are `go`, `rust` and
`java`. The fleet accepts `FROM ${BASE_IMAGE}` when a single global
`ARG BASE_IMAGE=repository@sha256:<digest>` sets a literal pinned default before the
first stage. The fleet recipe leaves this argument unchanged and records the resolved
base in the image lock. Other variable base references are refused.

Under `images: source` the declaration has no effect on
image selection. A pinned non-gateway service still uses its record's image if supplied.

### Contributing to the gateway

A fleet has one gateway, built for that fleet (decision gateway-per-fleet). A service the
fleet runs may contribute a **webapp module** and **clients** to it, declared in the
service's own `tacplus.yaml` (contract accepted on #195, 2026-10-30):

```yaml
# tacplus.yaml of tenantecho
kind: service                        # only a service contributes; client and library are refused
contribute:
  webapp:
    dir: web                         # an npm package in this repo: package.json and package-lock.json
    title: "Echo"                    # its entry in the merged webapp's index
  clients:
    - {name: echo, rust: echo}                     # a cargo bin of this repo (the default language)
    - {name: echo-go, go: ./cmd/echo}              # a Go main package, for a service written in Go
    - {name: echo-mac, swift: EchoMac}             # a SwiftPM executable product (the Mac client)
    - {name: echo-win, dotnet: win/EchoWin.csproj} # a .NET project (the Windows client)
```

**Trust.** Every contributed module runs on the gateway's origin, shares the gateway's
session and can act as the signed-in user across the whole fleet. Contributing a module is
full trust. The fleet's operator grants that trust by choosing the fleet's services: list
only services whose webapp you would run as your own.

**Version.** A contribution has no version of its own. It is read and built from the commit
`fleet.lock` records for the service (its release tag on the stated line). A new or changed
contribution reaches a fleet only by a new release of the service and a re-lock. A service
cannot contribute from another repo or ref.

**Namespacing.** Everything a service contributes is owned by its **registry name**, which
the fleet's registries already make unique, under the `/-/` prefix no proto route can use
(routes are `/{package}/{Service}/{Rpc}`, and no proto identifier starts with `-`). A
contributor cannot choose its own mount:

| Path | Serves |
|---|---|
| `/-/apps/<service>/` | the service's webapp module, built with this as its base path |
| `/-/clients/<service>/<client>/<os>/<arch>` | a client binary, with the same sign-in rule as the gateway's other downloads |
| `/-/apps.json` | the index: `[{service, title, version, path}]`, sorted by service; the gateway's signed-in page lists the modules from it |

**Separate bundles, one origin.** Each module is its own static build in its own directory,
never compiled into one bundle with another, so two services never fight over a dependency
version and a module that fails to build is named. A module shares the gateway's session
because it runs on the same origin; it signs nobody in itself and sends a signed-out user
to `/`. The gateway's own webapp is the base at `/`, not a contribution.

**Recipes.** Nothing a contributor writes is run as a command: no npm `scripts` beyond
`build`, no build scripts of its own. Each client names exactly one recipe key, and the
fleet builder runs that fixed recipe, after `tacplus build` against the fleet's merged
protos, so a type change reaches every module and client in the next fleet build:

| Key | Builds | Targets | Built on | Requires in the repo |
|---|---|---|---|---|
| `webapp` | `npm ci --ignore-scripts`, `npm run build` with `TACPLUS_WEB_BASE=/-/apps/<service>/`, output `dir/dist/` | (static) | the Linux build image | `dir/package.json`, `dir/package-lock.json` |
| `rust: <bin>` | `cargo build --release --locked --bin <bin>`, `--remap-path-prefix`, fixed `SOURCE_DATE_EPOCH` | linux/amd64, linux/arm64, windows/amd64, darwin/arm64 | Linux and Windows: the build image (cargo-zigbuild); darwin/arm64: the `macos` runner, natively | `Cargo.toml`, `Cargo.lock` |
| `go: ./<pkg>` | `CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags='-s -w -buildid='` | linux/amd64, linux/arm64, windows/amd64, darwin/arm64 | the build image | `go.mod`, the package |
| `swift: <product>` | the SwiftPM product, release configuration | darwin/arm64 | the `macos` runner | `Package.swift` |
| `dotnet: <proj>.csproj` | `dotnet publish -r win-x64` from the locked restore | windows/amd64 | the build image; a Windows runner if that proves not reproducible | the project, `packages.lock.json` beside it |

macOS means Apple silicon: there is no `darwin/amd64` build. A local daemon (a C2D server
on the user's host) is a `rust:` client like any other. More recipes may be added, always as
another fixed key.

The module's Vite config takes its base path from the build: `base: process.env.TACPLUS_WEB_BASE`.
When `dir` has its own `tacplus.yaml`, the recipe first generates its TypeScript W2S client
from the fleet's merged protos there.

**What the fleet build checks and locks.** `tacplus fleet build` reads each service's
`contribute:` at the locked commit, refuses one whose recipe inputs (the table's last
column) are missing, naming the service and the file, and records it under the service:

```yaml
# fleet.lock (excerpt)
services:
  - name: tenantecho
    commit: 6f1c0a…
    contribute:
      webapp: {dir: web, title: Echo, tree: 3be1…, path: /-/apps/tenantecho/}   # tree: the dir's git tree at commit
      clients:
        - {name: echo, recipe: rust, source: echo, targets: [darwin/arm64, linux/amd64, linux/arm64, windows/amd64], path: /-/clients/tenantecho/echo/}
```

A webapp module from the gateway itself is refused: its own webapp is the base at `/`.

### The gateway image

`tacplus fleet gateway` builds the fleet's gateway image from `fleet.lock` alone: it never
re-resolves, and refuses a tag that no longer points at its locked commit. It runs after
`tacplus fleet build` (it reads the merged protos that wrote under `build/proto`, and refuses
a tree that is not this lock's), in the build image, named by digest in
`TACPLUS_BUILD_IMAGE` (`CI_JOB_IMAGE` on GitLab when it is a digest):

1. **The gateway**, at its locked release: `tacplus build --src build/proto`, then
   `cargo build --release --locked` (for another platform than this machine's,
   `cargo zigbuild --release --locked --target <arch>-unknown-linux-musl`, a static binary),
   with the checkout's and cargo's paths remapped and `SOURCE_DATE_EPOCH` the commit's time.
2. **The merged webapp**: the gateway's own `webapp/` at `/`, then each contributed module by
   the `webapp` recipe at `/-/apps/<service>/`, each from its own build (never one bundle), and
   the index `/-/apps.json`, `[{"service","title","version","path"}]` sorted by service.
   A module's `dir` must still be the tree the lock recorded.
3. **The clients**, each by its recipe after `tacplus build --src build/proto` in the service's
   checkout, as `clients/<service>/<client>/<client>-<os>-<arch>[.exe]`, which the gateway
   serves at `/-/clients/<service>/<client>/<os>/<arch>`. Rust builds linux/amd64, linux/arm64
   (musl, static) and windows/amd64 (mingw) with `cargo zigbuild`, which the build image carries
   with zig and those three Rust targets.
4. **The launcher**, at its locked commit, by the `go:` recipe for the image's platform, as
   `launcher-linux-<arch>`.
5. **The image**: the gateway's Dockerfile over those parts (and an empty `web-dist/`: a fleet
   has no customer web app), built by `tacplus-image-build` for the platform (`--platform`,
   below) at the gateway commit's `SOURCE_DATE_EPOCH` with `rewrite-timestamp=true`, into
   `build/gateway/image.tar`, an OCI layout. Nothing is pushed: publishing is the pipeline's.
   Every base image of the Dockerfile (`FROM`, `COPY --from`) must be pinned by digest.

`--platform linux/amd64` or `--platform linux/arm64` names the image's platform; the default
is this machine's. A fleet whose nodes are arm64 but whose pipeline runs on amd64 builds its
gateway with `--platform linux/arm64`, and `--check` with the same flag. The gateway binary and
the launcher are cross-compiled, which needs no emulation; the Dockerfile's `RUN` steps (the
gateway's `apt-get upgrade`) run for the image's platform, which on another one is emulation:
`tacplus-image-build` runs them under BuildKit's own QEMU helpers, which the build image carries
for the other of amd64 and arm64 and which need no binfmt registration on the host. Emulated
`RUN` steps are slower, not different. The gateway binary is: a native build (`cargo build`,
glibc) and a cross build (`cargo zigbuild`, musl) of it differ, so `--check` rebuilds the
lock's `binary` only on a machine of the arch that wrote it: a linux/arm64 lock written on
amd64 is checked on amd64, with `--platform linux/arm64`. The lock's `platform` is the
image's, and `--check` names it when the rebuild's differs.

The darwin/arm64 builds of `rust:` clients and every `swift:` client are the `macos`
runner's: there, `tacplus fleet gateway --clients-only` builds just those into
`build/gateway/clients`, and the Linux build takes that directory as `--prebuilt <dir>` (it
refuses, naming the runner, when one is missing). Their digests are locked like any other.

The step writes the lock's `gateway:` section (into `fleet.lock` and the merged tree's copy):

```yaml
# fleet.lock (excerpt)
launcher: {version: 0.1.0, repo: https://github.com/tacplus-dev/launcher.git, commit: d130ea…}
gateway:
  version: 0.3.0
  commit: 04d76a…
  platform: linux/amd64
  build_image: ghcr.io/tacplus-dev/tacplus/build@sha256:5c1f…
  base_images:
    - debian:trixie-slim@sha256:a72b…
    - ghcr.io/grpc-ecosystem/grpc-health-probe:v0.4.63@sha256:1d6c…
  outputs:                                  # each part's sha256 (a directory's over its paths, modes and contents)
    - {name: binary, sha256: 7e0a…}
    - {name: client/tenantecho/echo/linux/amd64, sha256: 91bd…}
    - {name: launcher, sha256: 2c44…}
    - {name: webapp, sha256: e1f9…}          # the merged webapp
    - {name: webapp/gateway, sha256: 0b7d…}  # the gateway's own
    - {name: webapp/tenantecho, sha256: 5a12…}
  image: sha256:c3d8…
```

`tacplus fleet gateway --check` rebuilds and fails, naming each part, when any digest differs
from the lock's; it changes nothing. Building twice gives the same image: that is the check.

### Fleet-built service images

`tacplus fleet images` builds each service marked `fleet_built_by: fleet-built` in
`fleet.lock`. It reports an error if the lock has no such service. It takes its
versions and commits from the lock alone. Run it after
`tacplus fleet build`, in the Linux build image. Set `TACPLUS_BUILD_IMAGE` to that
image by digest (or use a digest in `CI_JOB_IMAGE` on GitLab).

1. Check out the service at its locked commit. A moved tag or a `build/proto` tree
   whose lock differs from `fleet.lock` is refused.
2. Run `tacplus build --src build/proto` against the fleet's merged protos, then
   run the recipe for the checkout's `tacplus.yaml` language.
3. Build the root Dockerfile with `tacplus-image-build`. The build sets
   `SOURCE_DATE_EPOCH` to the service commit's time and writes an OCI archive to
   `build/images/<service>/image.tar` with `rewrite-timestamp=true`.

| Language | Recipe | Outputs in the checkout |
|---|---|---|
| `go` | Build `./cmd/<name>` if that directory exists, otherwise `.`, for the target Linux architecture. | `bin/<name>-linux-<arch>` and `bin/<name>`. The lock records the digest as `binary`. |
| `rust` | Run `cargo build --release --locked` natively. For the other architecture, run `cargo zigbuild --release --locked --target <triple>` with its Linux musl target. | `bin/<name>-linux-<arch>` and `target/release/<name>`. The lock records the digest as `binary`. |
| `java` | Run `mvn -B -q package -Dmaven.test.skip=true -Dproject.build.outputTimestamp=<commit time>`. | JARs under each `target/` directory, excluding `original-*.jar`. The lock records each as `jar/<repo-relative path>`. Reproducing the JARs depends on the project's build settings. |

Each run builds one platform. Use `--platform linux/amd64` or `--platform linux/arm64`.
The default is the host's architecture. The pipeline publishes each archive to
`<registry>/<service>`.

The command writes `built:` to `fleet.lock` and the merged tree's copy. Each entry
has the service name and the same fields as `gateway:`.

```yaml
# fleet.lock (excerpt)
built:
  - name: stratum
    version: 0.1.4
    commit: 3ad52f…
    platform: linux/arm64
    build_image: ghcr.io/tacplus-dev/tacplus/build@sha256:5c1f…
    base_images:
      - debian:trixie-slim@sha256:a72b…
    outputs:
      - {name: binary, sha256: 8b0e…}
    image: sha256:24ae…
```

`tacplus fleet images --check` rebuilds in a temporary directory. It compares the
service entries, inputs, output digests and image digests with `built:`. It fails on
differences, naming the service, and leaves the lock intact. Use the same platform
and, for Rust, the same host architecture as the recorded build. A re-lock that
moves nothing keeps `built:`.

### The fleet's box

A fleet can also run as one container, its **box**: the fleetbox image
([tacplus-dev/fleetbox](https://github.com/tacplus-dev/fleetbox), `docs/USER.md`), whose
supervisor runs every service of the fleet as a process of its own (decision
`fleetbox-2026-11-22.md`; #951). It is off by default: `box: true` in `fleet.yaml` turns it on,
and a fleet without it builds exactly as before. Like the gateway image it is two steps:
`tacplus fleet build` writes and checks what the box is made of, with no container runtime, and
`tacplus fleet box` builds and pushes it.

**How a service runs in the box is its own fact**, declared in its `tacplus.yaml` (`kind:
service` only) and read at the commit `fleet.lock` records for it, as `contribute:` is: a change
reaches a fleet only by a new release and a re-lock.

```yaml
# tacplus.yaml of oauth
kind: service
box:
  copy: [{from: /usr/local/bin/oauth, to: /opt/oauth/oauth}]   # from its release image into the box
  binary: /opt/oauth/oauth          # or /usr/bin/java (the box's Java runtime), the jar among its copies
  args: ["--config", "{config}", "--secrets", "{secrets}"]
  env: {RUST_LOG: info}             # optional
  ports: [9001]                     # what it listens on; no two services of a box share one
  readiness: {http: {port: 9001, path: /healthz}}   # or tcp: {port}, or exec: {command: [...]}; timeout_seconds, interval_ms
  config: {secrets: oauth}          # what of the uni-config is rendered for it: service (its name), secrets
  stop_timeout_seconds: 30          # optional, 10 by default
```

The fields are those of a service in fleetbox's manifest, with fleetbox's rules: an absolute
`binary` that is `/usr/bin/java` or under one of the service's copies; at least one copy, every
path absolute, of letters, digits and `._+@=,:-` alone, with no `.` or `..`, and none over the
fleetbox image's own (`/usr/local/bin/fleetbox`, `/etc/fleetbox`, `/run/fleetbox`,
`/usr/bin/java`); exactly one readiness check; `{config}` only with `config`, `{secrets}` only
with `config.secrets`. `tacplus.yaml` is refused when they do not hold. A service never states
its `depends_on`: that comes from the fleet.

**The fleetbox image is pinned** by digest in the fleet's `dependencies.yaml`:

```yaml
# dependencies.yaml of the deployment repo
fleetbox: us-docker.pkg.dev/acme/tacplus/fleetbox:0.1.0@sha256:…
```

**`tacplus fleet build`**, with `box: true`, then writes two files under `build/box`, in
fleetbox's formats (version 1), and checks them as fleetbox does:

- `manifest.yaml`: the kernel (the service named `kernel`, which starts first and depends on
  nothing), and every service with its `box:` section and its `depends_on`, the names of its
  `depends` (each is in the fleet: the closure is checked first). The kernel's own `depends` are
  not the box's: the box starts it first.
- `box.lock` records the pinned fleetbox image, the gateway (whose ports are the box's
  only exposed ones), and each service's `copy`. It takes release images by digest from
  `fleet.lock`. It leaves the gateway's image empty. Under `images: release` it also leaves
  declared fleet-built services' images empty and adds a header line explaining why.

Across the services it checks that no two share a port or copy over each other, that every
dependency is in the box with no cycle, and that the gateway has a port. It refuses `box: true`
without a `kernel` or a `gateway`, a service with no `box:` section (by name), a pin missing or
not by digest, and a service that needs a release image but has none by digest. Under
`images: source` every non-gateway service still needs a locked image for the box.
The build records both files by digest in `fleet.lock`.

```yaml
# fleet.lock (excerpt)
box:
  fleetbox: us-docker.pkg.dev/acme/tacplus/fleetbox:0.1.0@sha256:…
  manifest: 0c1d…                    # sha256 of build/box/manifest.yaml
  lock: 7e42…                        # sha256 of build/box/box.lock
  platform: linux/arm64              # this and below: tacplus fleet box's
  gateway_image: us-docker.pkg.dev/acme/tacplus/gateway@sha256:c3d8…
  service_images:
    stratum: us-docker.pkg.dev/acme/tacplus/stratum@sha256:24ae…
  image: us-docker.pkg.dev/acme/tacplus/box:box-4b1e9a07c2d5@sha256:…
```

A re-lock that moves nothing keeps what `tacplus fleet box` built, as it keeps the `gateway:`
section.

**`tacplus fleet box --push <registry>`** runs in the build image after the pipeline
publishes the gateway and any images built by `tacplus fleet images`. It checks that
`build/box` matches the lock. It fills in the gateway from `gateway:` as
`<registry>/gateway@<locked digest>` (or `--gateway-image <ref>` at that digest).
For each declared fleet-built service it takes the digest from `built:` and adds
`<registry>/<service>@<built digest>` to the completed box lock. If the pipeline
pushed elsewhere, pass `--service-image NAME=REF` once per override. The name must be
a declared fleet-built service and the reference must carry its built digest.

The box build refuses a service with a missing `built:` entry, one for another commit
or version, or one for a different platform than the box (`linux/<this machine's arch>`).
With the completed lock, the pinned fleetbox image writes the box's Dockerfile (its
`fleetbox image`, run in a `tacplus-image-build` stage).
`tacplus-image-build` builds it with rewritten timestamps and pushes it to
`<registry>/box:box-<12 hex>`. In both copies of `fleet.lock`, the `box:` section
records the platform, gateway image, declared services' image references under
`service_images` (when present), and the pushed box image by digest.
Run the box with `docker run -p 8443:8443 <image> run`.

## The Sys Contract a Fleet Provides

Some things every hosted service needs are provided by the fleet, not by the
service, and tacplus declares them itself in its `sys/` protos so a service
generates alone, against its own proto plus `sys/`, without the fleet's protos
in the run. The fleet build loads the real implementors. Today:

| Declared in | What | Hosted by |
|-------------|------|-----------|
| `sys/minter.proto` (`minter.Minter`) | The minting contract every generated ServiceManager calls: `MintServiceToken`, `MintExternalServiceToken`, `MintToken`, `MintX509Cert`. It is the one authoritative `(spec.token_minter)` in every run; a consumer must not declare another. | The token authority, at routing label `kernel`. It implements `minter.Minter` and keeps its own policy RPCs in a service of its own; that service carries `(spec.approval_broker)` when the fleet has `(spec.rpc).requires_device` rpcs (see below). |
| `sys/redo.proto` (`redolog.Redo`) | The record store's durability: the contract between the record store and the redo service (the log is the database). `Append` (bidi: the store sends each operation, a single write or a whole `Apply`, at the next `seq` of the tenant's log; the redo service acks it at `DURABILITY_LOCAL` once it is on local disk; there is no second site and no stronger level) and `Replay` (the tenant's compacted snapshot, then the tail, then the end). Neither is tenant-routed nor `RPC_FLAG_ANY_TENANT`: a tenant's store calls redo in `/system` (#258); the tenant a write belongs to is the caller's tid, from its token, never a field. Callers: `stratum`. Field numbers are frozen (field 1 of `RedoAppend` and `RedoReplayRequest`, the old route tenant, is reserved). | The redo service, at routing label `redo`: a `/system` service, the custodian of every tenant's log, kept apart by the caller's tid. Its own proto is package `redo` (its identity, hence the contract's package `redolog`) and declares only `option (spec.service) = {name: "redo"};`; it serves `redolog.Redo` by the label. |
| `sys/configpush.proto` (`configpush.ConfigPush`) | A pushed tenant config slice, from a tenant's record store to the slice's owner (tacplus#927; see Per-Tenant Config Pushed to Its Owner). `Push` is bidi, one stream for each tenant and owner. The first frame is a snapshot, then each new version of one slice follows. A slice is its owner's registered `tenant_slice_field` plus the slice message's bytes, because the record store's run never holds the owner's proto. The tenant is the caller's identity, never a field. Each slice gets an ack, `ACCEPTED`, or `STALE` for a version that is not newer, which leaves the stream open. A first frame that is not a snapshot ends the stream with `FAILED_PRECONDITION`; an unknown slice or invalid value ends it with `INVALID_ARGUMENT`. Field numbers are frozen. | Every owner of a pushed slice, at its own routing label. The service carries no `(spec.service_s2s)`: the generated receiver admits only `spiffe://<td>/tenants/<tid>/services/stratum` for a tenant its tenant registry holds. The receiver and the publisher are generated in Go, Java and Rust; a tenant's record store's ServiceManager holds the publisher, which the store's own code feeds, or, with `(spec.record_store).config_push`, the store's own `configpush.TenantSliceRecord` entries (a sys record of the same file, carried on that store's record plane alone). |
| `sys/servicehealth.proto` (`servicehealth.ServiceHealth`) | The service-instance health root every service reports into. Field numbers are frozen. | The state host (`kernel`), which imports it rather than declaring a copy. |
| `sys/tenantdeletion.proto` (`tenantdeletion.TenantDeletions`) | The fleet's deleted tenants: one row per tombstoned tid, keyed by tid, never removed (#475). A product service binding `(spec.caller_tid)` reads it, read-only, and its generated runner calls `OnTenantDeleted` for each tid; the host's generated state service authorizes every such service of the merged tree. It names tids only. Field numbers are frozen. | The state host (`kernel`, tacplus-dev/kernel#75), which imports it, writes a row when it tombstones a tid and every tombstoned tid again when it starts. |
| routing label `kernel` | The state host. Counts as served in every run (see Well-Known Names); config state routes there when no store is loaded. | The fleet's state host. |

A service that declared these itself before now imports them; declaring a second
copy is an error that names the sys file.

The approval broker is not part of the minting contract. A `(spec.rpc).requires_device`
(or `requires_device_when`) rpc's generated check calls the one rpc taking
`BrokerPendingApprovalRequest` and returning `BrokerPendingApprovalResponse` on the
service annotated `option (spec.approval_broker) = {};`. The token authority declares it
on its policy service, which must be a `(spec.service_s2s)` service with exactly one such
rpc; at most one service in a run may carry the annotation. A service with a
`requires_device` rpc therefore names that service's contract in `depends`, so the broker
is in its run; without it, generation fails and says so.

## Sign-in Configuration

`sys/signin.proto` (package `signin`, tacplus#224) declares the sign-in
configuration so it is generated, typed and validated in every language
rather than written by hand. tacplus declares the types and their validation;
the token authority (`kernel`) holds a tenant's `signin.Tenant` in its own
tenant config slice (a `(spec.config_slice)` message with a `signin.Tenant`
field) and enforces the flow. The accepted design is tacplus-dev/roadmap
`items/login-flow-design-2026-10-29.md` with
`decisions/login-flow-panel-2026-10-29/SYNTHESIS.md`, which takes precedence.

| Message | What it holds |
|---------|---------------|
| `Deployment` | `account_model`: the deployment-level switch. `ACCOUNT_MODEL_PERSONAL_AND_COMPANY` applies the whole design; `ACCOUNT_MODEL_SINGLE` is one account type, no personal links and no link prompt (a single-organization deployment; its exact shape is still to be designed). Required. |
| `Tenant` | `providers` offered (`PROVIDER_APPLE`, `PROVIDER_GOOGLE`, `PROVIDER_MICROSOFT`, `PROVIDER_CUSTOM`; at least one); `idp`, the authorized `OidcIdp`; `domains`, the registered `Domain`s; `join_mode` (`JOIN_MODE_AUTOMATIC` or `JOIN_MODE_ADMIN_APPROVAL`; guests always need approval); the durations, in seconds: `merge_redirect_seconds` and `registration_grace_seconds` (defaults `DEFAULT_MERGE_REDIRECT_SECONDS` and `DEFAULT_REGISTRATION_GRACE_SECONDS`, 30 days, filled by the generated defaults), `max_proof_age_seconds` and `dns_lapse_grace_seconds` (required: the design gives them no default). |
| `OidcIdp` | `protocol` (OIDC; `IDP_PROTOCOL_SAML` is refused), `issuer` (an https URL), `client_id`, `multi_tenant` and `idp_tenant` (the exact Entra tid or Workspace customer, required when `multi_tenant`), `subject_claim` and `subject_non_reassignable`, the tenant's declaration that the claim is never reassigned (refused when false). |
| `Domain` | `name` (`assert_registrable_domain`: a public suffix is refused), `include_subdomains` (covered by suffix at the registered label), `state` (`DOMAIN_STATE_PENDING`, `VERIFIED`, `LAPSED`), `verified_at`, `lapsed_at` (unix seconds). |
| `Subject` | A person at an IdP, the key of a tenant mapping or a personal link: `issuer`, `idp_tenant`, `subject` (`assert_not_address`: an address-shaped subject is refused). |

No client secret is declared: a confidential client's secret is the token
authority's to keep, never configuration.

## Well-Known Names (Conventions)

Three names from the platform tacplus was first built for are, for now,
expected by the generator itself rather than declared in the proto graph.
They are conventions: a proto set that follows them generates correctly, one
that does not will not get the behavior described. Replacing each with a
proto-declared equivalent is tracked in [https://github.com/tacplus-dev/tacplus/issues/1](https://github.com/tacplus-dev/tacplus/issues/1).

| Name | Where it is expected | What it means |
|------|---------------------|---------------|
| `eventbus` (proto package) | EventBus wire-contract gate (`pkg/internal/proto/eventbus_wire_contract.go`) | The canonical EventBus proto is found by its package name. The gate compares the synthesized `eventbus_support.proto` against it and fails generation on any field-level drift. If no package named `eventbus` is in the build inputs, the gate has nothing to compare against and is skipped. |
| `"kernel"` (value of `(spec.service_state).label`) | Routing-label check (`pkg/internal/common/parser/routing_label_validate.go`) | The fleet's state host. Counts as served even when no loaded service serves it, so a service generates alone against its own proto plus the sys contract; the fleet build loads the real host. Every other label must be served by a loaded service. |
| `"kernel"` (value of `(spec.service_state).label`) | State placement rules (`pkg/internal/proto/state.go`) | A state root carrying this label is a kernel boundary: `(spec.persistence)` on any of its fields is a generation error unless the root also sets `identity_snapshot = true` (Rule 3b, see the `spec.service_state` reference above). Other label values carry no generator meaning. |
| `AZP_KERNEL` (enum `spec.Azp`) | Token claims (`pkg/proto/sys/spec.proto`) | The authorized-party value for tokens minted from trusted internal context by the platform's token service. The name reflects the first platform's service name; the meaning is "internal mint", not a dependency on a service called kernel. |
