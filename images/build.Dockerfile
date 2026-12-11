# tacplus build image, ghcr.io/tacplus-dev/tacplus/build:X.Y, one per release
# line, rebuilt on every patch of it (#193): the base image plus every tool
# that generating, building, testing, fuzzing and formally verifying uses:
# protoc and the plugin for every target language, grpcio-tools and the Python
# packaging tools, the verifiers (Kani for Rust; JBMC and OpenJML for Java),
# cargo-fuzz and the nightly Rust it runs on, cargo-zigbuild and zig (the
# fleet builder's rust: client recipe), just, the gh CLI, the docker CLI,
# gcloud, rootless BuildKit (tacplus-image-build builds images inside the
# container, #315) and sccache. tacplus itself is not in it: /usr/local/bin/tacplus is
# images/tacplus.sh, which runs the release the repository pins
# (tacplus.lock), checked against the release's checksums.txt. This is also
# the image tacplus's own gates run in (CI, the nightly gates,
# `just gates-container`). See docs/VERSIONING.md, Images.
#
# protoc is pinned at the ceiling the justfile allows (protoc-check); the
# Java runtime the generated models pin (protobuf-java 4.36.0) must be at
# least the protoc gencode version.
ARG BASE_IMAGE=ghcr.io/tacplus-dev/tacplus/base:latest@sha256:f5554d97a64ce1dab8df169c79d1f3369780daf98276a5e9f5d2afce7164cbb8
# Which line each SDK follows (#255): Go the newest release, Node the newest
# LTS, Swift the newest release (a full x.y.z: swift.org has no line alias).
# The nightly scan flags a pin that falls behind its line. Go, Node and Swift
# are pinned in both base.Dockerfile and build.Dockerfile; move them together.
ARG GO_VERSION=1.27
ARG RUST_VERSION=1
ARG NODE_VERSION=26
ARG SWIFT_VERSION=6.4.2
# The docker CLI is copied from docker:DOCKER_VERSION-cli, built with whatever
# Go upstream used: 29.9.3's go1.26.10 carried CVE-2026-97054 (HIGH), fixed in
# 29.10.0's go1.27.4 (#901). A rebuild takes the newest 29.x; images/smoke.sh
# checks its Go against each line's fixed release (go_stdlib_check).
ARG DOCKER_VERSION=29
# docker-buildx is built from its release's source rather than copied from
# the docker CLI image: its releases (through 0.39.1) vendor moby/go-archive
# 0.2.0 (CVE-2026-17106, HIGH; fixed in 0.3.0) (#190). 0.39.0 took containerd
# v2.4.2 (CVE-2026-95839, #930). Both buildx 0.39.1 and gh 2.105.0 require
# x/net 0.62.0, the fix of CVE-2026-78669, CVE-2026-78661 and CVE-2026-97045
# (#350, #930); GO-2026-7051 and GO-2026-7052 are fixed in v0.64.0 (tacplus#1169).
# Drop the overrides once their releases carry the fixes; images/smoke.sh
# checks the floors. gh is built from its module with at least go1.27.5
# (GO-2026-7049, tacplus#1169). 2.105.0 requires otel v1.47.0 (2.103.x's
# v1.44.0 has GO-2026-6974) but still carries gorilla/websocket v1.5.3
# (GO-2026-6278, fixed only in an untagged commit): GH_WEBSOCKET_VERSION, a
# version upstream did not test (only gh codespace uses it) (#969).
ARG BUILDX_VERSION=0.39.1
ARG GO_ARCHIVE_VERSION=0.3.3
ARG X_NET_VERSION=0.64.0
ARG PROTOC_VERSION=36.0
ARG PROTOC_GEN_GO_VERSION=1.36.11
ARG PROTOC_GEN_GO_GRPC_VERSION=1.6.0
ARG GRPC_JAVA_VERSION=1.79.0
ARG PROTOC_GEN_ES_VERSION=2.11.0
ARG PROTOC_GEN_PROST_VERSION=0.5.0
ARG PROTOC_GEN_TONIC_VERSION=0.5.0
ARG PROTOC_GEN_PROST_SERDE_VERSION=0.4.0
ARG PROTOC_GEN_PROST_CRATE_VERSION=0.5.0
ARG SWIFT_PROTOBUF_VERSION=1.38.0
ARG GRPC_SWIFT_PROTOBUF_VERSION=2.4.0
ARG GRPCIO_TOOLS_VERSION=1.76.0
ARG JUST_VERSION=1.58.0
ARG GH_VERSION=2.105.0
ARG GH_WEBSOCKET_VERSION=1.5.4-0.20240701034025-d67f41855da4
ARG GCLOUD_VERSION=549.0.0
# OpenJML is a release bundle per architecture (its own patched JDK and SMT
# solvers; tacplus verify runs its z3 4.16.0), checked against its sha256: an
# x86-64 bundle on arm64 has nothing that executes (#1169). Move the version
# with its two digests.
ARG OPENJML_VERSION=21.0.29
ARG OPENJML_SHA256_AMD64=4fd633e1f555399e47bad8bbbe5ee1f4ae682dab74511ae9e4d7f0a10eeb914b
ARG OPENJML_SHA256_ARM64=a7fff5ebd5ff805c259e7c34053fba3e9ed5179d410c6233d55ad70da6648408
ARG KANI_VERSION=0.68.0
ARG CARGO_FUZZ_VERSION=0.13.2
# The fleet builder's rust: client recipe (tacplus fleet gateway, #195)
# cross-builds linux/amd64, linux/arm64 (musl) and windows/amd64 (mingw)
# with cargo-zigbuild, which links with zig: a release archive, checked
# against its sha256 per architecture. Move the version with its two digests.
ARG CARGO_ZIGBUILD_VERSION=0.24.1
ARG ZIG_VERSION=0.17.1
ARG ZIG_SHA256_AMD64=3581863e3cbcfd0fce0efc682ce7e9e93da96668a977791d356a26d2a7e9b17a
ARG ZIG_SHA256_ARM64=a1546d5646eb184437918d6635ca6b762a0e889eac09cef720ee7a1ed3fe7795
# Rootless BuildKit and the compiler cache (#315). buildkitd, buildctl, runc
# (the one BuildKit's release ships) and RootlessKit are built from their
# release tag, checked to be the pinned commit: their release binaries carry
# go-archive 0.2.0 and x/net 0.55.0-0.59.0 (the advisories of the buildx stage
# below; x/net below v0.64.0 also GO-2026-7051/7052, tacplus#1169) and older
# Go standard libraries, so each takes GO_ARCHIVE_VERSION and X_NET_VERSION
# and Go GO_VERSION. BuildKit 0.34.2 carries otel and otel/sdk
# v1.46.0 (GO-2026-6974, GO-2026-6975), so it also takes OTEL_VERSION for
# otel, otel/sdk and otel/trace (#1109). BuildKit's QEMU helpers (C) and sccache
# (Rust) are release archives, checked against their sha256 per architecture.
# Move a version with its commit, or with its two digests.
ARG OTEL_VERSION=1.47.0
ARG BUILDKIT_VERSION=0.34.2
ARG BUILDKIT_COMMIT=8c579433824224dc64a158cf8734495b6e2b186a
ARG BUILDKIT_SHA256_AMD64=b9f18b8e37eb450e9e5df03117045237cdd12d3c4a0034ffeeaa857852a15e13
ARG BUILDKIT_SHA256_ARM64=a4ad483a33b2f1544c5ccce1c5956c559e1a6e84b8bf6cedd847d695885237a3
ARG RUNC_VERSION=1.5.2
ARG RUNC_COMMIT=29dd3dc2b13b4123162e5fe132504bb4b15569f1
ARG ROOTLESSKIT_VERSION=3.3.0
ARG ROOTLESSKIT_COMMIT=888c3189e9cdf34dcdb19011e1c7c34eb94b5393
ARG SCCACHE_VERSION=0.19.0
ARG SCCACHE_SHA256_AMD64=aa73c7270c997894038c0d8f0d297865f57569e1687883322bc431713d4bb9dd
ARG SCCACHE_SHA256_ARM64=3e47fc4a71b1ddd1b4294a0de9d34498922fdf41e3cd0bda5df3954e3d6deb9d
# cargo-fuzz needs a nightly Rust (sanitizers); a dated one, so a rebuild of
# the same file installs the same toolchain.
ARG RUST_NIGHTLY=nightly-2026-10-15
# The release line this image is built for (MAJOR.MINOR; .github/workflows/images.yml
# sets it from the release tag). Its tacplus refuses a repository pinned to
# another line. Empty for a build of main: no line check.
ARG TACPLUS_LINE=

FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0 AS fetch
ARG TARGETARCH
ARG PROTOC_VERSION
ARG GRPC_JAVA_VERSION
ARG JUST_VERSION
ARG GCLOUD_VERSION
ARG OPENJML_VERSION
ARG OPENJML_SHA256_AMD64
ARG OPENJML_SHA256_ARM64
ARG BUILDKIT_VERSION
ARG BUILDKIT_SHA256_AMD64
ARG BUILDKIT_SHA256_ARM64
ARG SCCACHE_VERSION
ARG SCCACHE_SHA256_AMD64
ARG SCCACHE_SHA256_ARM64
ARG ZIG_VERSION
ARG ZIG_SHA256_AMD64
ARG ZIG_SHA256_ARM64
SHELL ["/bin/bash", "-o", "pipefail", "-c"]
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl unzip xz-utils \
    && rm -rf /var/lib/apt/lists/*
RUN case "$TARGETARCH" in \
      arm64) PROTOC_ARCH=aarch_64; JUST_ARCH=aarch64; GCLOUD_ARCH=arm ;; \
      amd64) PROTOC_ARCH=x86_64; JUST_ARCH=x86_64; GCLOUD_ARCH=x86_64 ;; \
      *) echo "unsupported TARGETARCH '$TARGETARCH'" >&2; exit 1 ;; \
    esac \
    && curl -fsSL --retry 30 --retry-delay 5 -o /tmp/protoc.zip \
       "https://github.com/protocolbuffers/protobuf/releases/download/v${PROTOC_VERSION}/protoc-${PROTOC_VERSION}-linux-${PROTOC_ARCH}.zip" \
    && unzip -q /tmp/protoc.zip -d /opt/protoc && rm /tmp/protoc.zip \
    && curl -fsSL --retry 30 --retry-delay 5 -o /opt/protoc/bin/protoc-gen-grpc-java \
       "https://repo1.maven.org/maven2/io/grpc/protoc-gen-grpc-java/${GRPC_JAVA_VERSION}/protoc-gen-grpc-java-${GRPC_JAVA_VERSION}-linux-${PROTOC_ARCH}.exe" \
    && chmod +x /opt/protoc/bin/protoc /opt/protoc/bin/protoc-gen-grpc-java \
    && mkdir -p /opt/just \
    && curl -fsSL --retry 30 --retry-delay 5 --retry-all-errors -o /tmp/just.tar.gz \
       "https://github.com/casey/just/releases/download/${JUST_VERSION}/just-${JUST_VERSION}-${JUST_ARCH}-unknown-linux-musl.tar.gz" \
    && tar -xz -C /opt/just -f /tmp/just.tar.gz just && rm /tmp/just.tar.gz \
    && curl -fsSL --retry 30 --retry-delay 5 --retry-all-errors -o /tmp/gcloud.tar.gz \
       "https://dl.google.com/dl/cloudsdk/channels/rapid/downloads/google-cloud-cli-${GCLOUD_VERSION}-linux-${GCLOUD_ARCH}.tar.gz" \
    && tar -xz -C /opt -f /tmp/gcloud.tar.gz && rm /tmp/gcloud.tar.gz \
    && rm -rf /opt/google-cloud-sdk/platform/bundledpythonunix /opt/google-cloud-sdk/bin/gcloud-crc32c
# OpenJML, the bundle of the image's architecture (#1169).
RUN case "$TARGETARCH" in \
      arm64) OJ_OS=ubuntu-arm64; OJ_SHA=$OPENJML_SHA256_ARM64 ;; \
      amd64) OJ_OS=ubuntu-24.04; OJ_SHA=$OPENJML_SHA256_AMD64 ;; \
      *) echo "unsupported TARGETARCH '$TARGETARCH'" >&2; exit 1 ;; \
    esac \
    && curl -fsSL --retry 30 --retry-delay 5 --retry-all-errors -o /tmp/openjml.zip \
       "https://github.com/OpenJML/OpenJML/releases/download/${OPENJML_VERSION}/openjml-${OJ_OS}-${OPENJML_VERSION}.zip" \
    && echo "${OJ_SHA}  /tmp/openjml.zip" | sha256sum -c - \
    && mkdir -p /opt/openjml && unzip -q /tmp/openjml.zip -d /opt/openjml && rm /tmp/openjml.zip && chmod -R +x /opt/openjml
# BuildKit's QEMU helper for the other architecture (a foreign platform's RUN
# steps, with no binfmt registration on the host), and sccache.
RUN case "$TARGETARCH" in \
      arm64) SC_ARCH=aarch64; BK_SHA=$BUILDKIT_SHA256_ARM64; SC_SHA=$SCCACHE_SHA256_ARM64 ;; \
      amd64) SC_ARCH=x86_64; BK_SHA=$BUILDKIT_SHA256_AMD64; SC_SHA=$SCCACHE_SHA256_AMD64 ;; \
      *) echo "unsupported TARGETARCH '$TARGETARCH'" >&2; exit 1 ;; \
    esac \
    && mkdir -p /opt/buildkit/bin \
    && curl -fsSL --retry 30 --retry-delay 5 --retry-all-errors -o /tmp/buildkit.tar.gz \
       "https://github.com/moby/buildkit/releases/download/v${BUILDKIT_VERSION}/buildkit-v${BUILDKIT_VERSION}.linux-${TARGETARCH}.tar.gz" \
    && echo "${BK_SHA}  /tmp/buildkit.tar.gz" | sha256sum -c - \
    && tar -xz --strip-components=1 -C /opt/buildkit/bin -f /tmp/buildkit.tar.gz --wildcards 'bin/buildkit-qemu-*' \
    && find /opt/buildkit/bin -name 'buildkit-qemu-*' ! -name '*-x86_64' ! -name '*-aarch64' -delete \
    && rm /tmp/buildkit.tar.gz \
    && curl -fsSL --retry 30 --retry-delay 5 --retry-all-errors -o /tmp/sccache.tar.gz \
       "https://github.com/mozilla/sccache/releases/download/v${SCCACHE_VERSION}/sccache-v${SCCACHE_VERSION}-${SC_ARCH}-unknown-linux-musl.tar.gz" \
    && echo "${SC_SHA}  /tmp/sccache.tar.gz" | sha256sum -c - \
    && tar -xz --strip-components=1 -C /opt/buildkit/bin -f /tmp/sccache.tar.gz "sccache-v${SCCACHE_VERSION}-${SC_ARCH}-unknown-linux-musl/sccache" \
    && rm /tmp/sccache.tar.gz && chmod +x /opt/buildkit/bin/*
# zig, which cargo-zigbuild links with (the rust: client recipe, #195).
RUN case "$TARGETARCH" in \
      arm64) ZIG_ARCH=aarch64; ZIG_SHA=$ZIG_SHA256_ARM64 ;; \
      amd64) ZIG_ARCH=x86_64; ZIG_SHA=$ZIG_SHA256_AMD64 ;; \
      *) echo "unsupported TARGETARCH '$TARGETARCH'" >&2; exit 1 ;; \
    esac \
    && curl -fsSL --retry 30 --retry-delay 5 --retry-all-errors -o /tmp/zig.tar.xz \
       "https://ziglang.org/download/${ZIG_VERSION}/zig-${ZIG_ARCH}-linux-${ZIG_VERSION}.tar.xz" \
    && echo "${ZIG_SHA}  /tmp/zig.tar.xz" | sha256sum -c - \
    && mkdir -p /opt/zig && tar -xJ --strip-components=1 -C /opt/zig -f /tmp/zig.tar.xz && rm /tmp/zig.tar.xz

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-trixie AS go-tools
ARG TARGETARCH
ARG PROTOC_GEN_GO_VERSION
ARG PROTOC_GEN_GO_GRPC_VERSION
RUN GOARCH=${TARGETARCH} go install "google.golang.org/protobuf/cmd/protoc-gen-go@v${PROTOC_GEN_GO_VERSION}" \
    && GOARCH=${TARGETARCH} go install "google.golang.org/grpc/cmd/protoc-gen-go-grpc@v${PROTOC_GEN_GO_GRPC_VERSION}" \
    && mkdir -p /out && find /go/bin -type f \( -name protoc-gen-go -o -name protoc-gen-go-grpc \) -exec cp {} /out/ \;

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-trixie AS buildx
ARG TARGETARCH
ARG BUILDX_VERSION
ARG GO_ARCHIVE_VERSION
ARG X_NET_VERSION
RUN git clone --depth 1 --branch "v${BUILDX_VERSION}" https://github.com/docker/buildx /src/buildx \
    && cd /src/buildx \
    && go get "github.com/moby/go-archive@v${GO_ARCHIVE_VERSION}" "golang.org/x/net@v${X_NET_VERSION}" \
    && go mod tidy && go mod vendor \
    && CGO_ENABLED=0 GOARCH=${TARGETARCH} go build -mod=vendor -trimpath \
       -ldflags "-X github.com/docker/buildx/version.Version=v${BUILDX_VERSION} -X github.com/docker/buildx/version.Package=github.com/docker/buildx" \
       -o /out/docker-buildx ./cmd/buildx

# buildkitd, buildctl (upstream's build tags and version stamp) and
# RootlessKit: pure Go, cross-compiled.
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-trixie AS buildkit
ARG TARGETARCH
ARG BUILDKIT_VERSION
ARG BUILDKIT_COMMIT
ARG ROOTLESSKIT_VERSION
ARG ROOTLESSKIT_COMMIT
ARG GO_ARCHIVE_VERSION
ARG X_NET_VERSION
ARG OTEL_VERSION
RUN git clone --depth 1 --branch "v${BUILDKIT_VERSION}" https://github.com/moby/buildkit /src/buildkit \
    && cd /src/buildkit && test "$(git rev-parse HEAD)" = "${BUILDKIT_COMMIT}" \
    && go get "github.com/moby/go-archive@v${GO_ARCHIVE_VERSION}" "golang.org/x/net@v${X_NET_VERSION}" \
       "go.opentelemetry.io/otel@v${OTEL_VERSION}" "go.opentelemetry.io/otel/sdk@v${OTEL_VERSION}" \
       "go.opentelemetry.io/otel/trace@v${OTEL_VERSION}" && go mod tidy && go mod vendor \
    && ldflags="-X github.com/moby/buildkit/version.Version=v${BUILDKIT_VERSION} -X github.com/moby/buildkit/version.Revision=${BUILDKIT_COMMIT} -X github.com/moby/buildkit/version.Package=github.com/moby/buildkit" \
    && CGO_ENABLED=0 GOARCH=${TARGETARCH} go build -mod=vendor -trimpath -ldflags "$ldflags" \
       -tags "osusergo netgo static_build seccomp" -o /out/buildkitd ./cmd/buildkitd \
    && CGO_ENABLED=0 GOARCH=${TARGETARCH} go build -mod=vendor -trimpath -ldflags "$ldflags" -o /out/buildctl ./cmd/buildctl \
    && git clone --depth 1 --branch "v${ROOTLESSKIT_VERSION}" https://github.com/rootless-containers/rootlesskit /src/rootlesskit \
    && cd /src/rootlesskit && test "$(git rev-parse HEAD)" = "${ROOTLESSKIT_COMMIT}" \
    && go get "golang.org/x/net@v${X_NET_VERSION}" && go mod tidy \
    && CGO_ENABLED=0 GOARCH=${TARGETARCH} go build -trimpath -o /out/rootlesskit ./cmd/rootlesskit

# runc, as BuildKit's release builds it (buildkit-runc): cgo and a static
# libseccomp, so it builds for the target platform rather than across.
FROM golang:${GO_VERSION}-trixie AS runc
ARG RUNC_VERSION
ARG RUNC_COMMIT
ARG X_NET_VERSION
RUN apt-get update && apt-get install -y --no-install-recommends libseccomp-dev && rm -rf /var/lib/apt/lists/*
RUN git clone --depth 1 --branch "v${RUNC_VERSION}" https://github.com/opencontainers/runc /src/runc \
    && cd /src/runc && test "$(git rev-parse HEAD)" = "${RUNC_COMMIT}" \
    && go get "golang.org/x/net@v${X_NET_VERSION}" && go mod tidy && go mod vendor \
    && CGO_ENABLED=1 go build -mod=vendor -trimpath -tags "apparmor seccomp netgo cgo static_build osusergo" \
       -ldflags "-X main.version=${RUNC_VERSION} -X main.gitCommit=${RUNC_COMMIT} -extldflags -static" -o /out/buildkit-runc . \
    && /out/buildkit-runc --version

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-trixie AS gh
ARG TARGETARCH
ARG GH_VERSION
ARG GH_WEBSOCKET_VERSION
ARG X_NET_VERSION
# The golang image pins GOTOOLCHAIN=local; auto takes the module's toolchain
# line, go1.27.5, when the stage's Go is older.
WORKDIR /src/gh
RUN c=github.com/cli/cli/v2 && export GOTOOLCHAIN=auto GOFLAGS=-mod=mod \
    && go mod init tacplus.local/gh && go mod edit -toolchain go1.27.5 \
    && go mod edit -require "$c@v${GH_VERSION}" -tool "$c/cmd/gh" \
       -require "golang.org/x/net@v${X_NET_VERSION}" \
       -require "github.com/gorilla/websocket@v${GH_WEBSOCKET_VERSION}" \
    && go mod tidy \
    && CGO_ENABLED=0 GOARCH=${TARGETARCH} go build -trimpath \
       -ldflags "-w -X $c/internal/build.Version=${GH_VERSION}" \
       -o /out/gh "$c/cmd/gh" \
    && go version -m /out/gh | grep -q "^[[:space:]]*dep[[:space:]]*github.com/gorilla/websocket[[:space:]]*v${GH_WEBSOCKET_VERSION}[[:space:]]"

FROM rust:${RUST_VERSION}-trixie AS rust-tools
ARG PROTOC_GEN_PROST_VERSION
ARG PROTOC_GEN_TONIC_VERSION
ARG PROTOC_GEN_PROST_SERDE_VERSION
ARG PROTOC_GEN_PROST_CRATE_VERSION
ARG KANI_VERSION
ARG CARGO_FUZZ_VERSION
ARG CARGO_ZIGBUILD_VERSION
RUN cargo install --locked --root /out \
    "protoc-gen-prost@${PROTOC_GEN_PROST_VERSION}" \
    "protoc-gen-tonic@${PROTOC_GEN_TONIC_VERSION}" \
    "protoc-gen-prost-serde@${PROTOC_GEN_PROST_SERDE_VERSION}" \
    "protoc-gen-prost-crate@${PROTOC_GEN_PROST_CRATE_VERSION}" \
    "kani-verifier@${KANI_VERSION}" \
    "cargo-fuzz@${CARGO_FUZZ_VERSION}" \
    "cargo-zigbuild@${CARGO_ZIGBUILD_VERSION}"

FROM node:${NODE_VERSION}-trixie-slim AS node-tools
ARG PROTOC_GEN_ES_VERSION
RUN npm install -g "@bufbuild/protoc-gen-es@${PROTOC_GEN_ES_VERSION}" "@bufbuild/protobuf@${PROTOC_GEN_ES_VERSION}"

# The Swift plugins, built with the same Swift release the base image
# carries. /opt/swift-runtime holds the shared libraries they need.
FROM swift:${SWIFT_VERSION}-bookworm AS swift-tools
ARG SWIFT_PROTOBUF_VERSION
ARG GRPC_SWIFT_PROTOBUF_VERSION
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates git && rm -rf /var/lib/apt/lists/*
RUN git clone --depth 1 --branch "${SWIFT_PROTOBUF_VERSION}" https://github.com/apple/swift-protobuf /tmp/swift-protobuf \
    && swift build --package-path /tmp/swift-protobuf -c release --product protoc-gen-swift \
    && git clone --depth 1 --branch "${GRPC_SWIFT_PROTOBUF_VERSION}" https://github.com/grpc/grpc-swift-protobuf /tmp/grpc-swift-protobuf \
    && swift build --package-path /tmp/grpc-swift-protobuf -c release --product protoc-gen-grpc-swift-2 \
    && mkdir -p /out/bin /out/swift-runtime/lib \
    && cp /tmp/swift-protobuf/.build/release/protoc-gen-swift /tmp/grpc-swift-protobuf/.build/release/protoc-gen-grpc-swift-2 /out/bin/ \
    && cp -a /usr/lib/swift/linux/. /out/swift-runtime/lib/ \
    && find /usr/lib -type f -name 'libicu*.so*' -exec cp -L -t /out/swift-runtime/lib {} +

FROM docker:${DOCKER_VERSION}-cli AS docker-cli

FROM ${BASE_IMAGE}
ARG GRPCIO_TOOLS_VERSION
ARG RUST_NIGHTLY
ARG TACPLUS_LINE
LABEL org.opencontainers.image.title="tacplus build" \
      org.opencontainers.image.description="tacplus base plus protoc and every plugin, grpcio-tools, Kani, JBMC/OpenJML, cargo-fuzz, cargo-zigbuild and zig, just, the docker CLI, gcloud, rootless BuildKit and sccache; its tacplus runs the repository's pinned release" \
      org.opencontainers.image.source="https://github.com/tacplus-dev/tacplus"
# The Debian packages it adds are images/build.packages (#554); both lists are
# copied, as the base it starts from may predate this file's.
COPY images/base.packages /usr/local/share/tacplus/packages/base
COPY images/build.packages /usr/local/share/tacplus/packages/build
COPY images/packages-check.sh /usr/local/bin/tacplus-packages-check
# A value unique to each images.yml run (#369): it is part of this layer's
# cache key, so every run upgrades the OS packages. Without it the registry
# cache hands back the last run's layer, with its packages, for as long as
# the base image has not moved: v2.6.2's arm64 image was v2.6.1's.
ARG APT_REFRESH=
# The run that built this image, which images-check-index.sh reads (#830).
LABEL dev.tacplus.apt-refresh="${APT_REFRESH}"
RUN : "${APT_REFRESH}" && apt-get update && apt-get upgrade -y \
    && sed 's/#.*//' /usr/local/share/tacplus/packages/build | xargs apt-get install -y --no-install-recommends \
    && rm -rf /var/lib/apt/lists/*
# Rootless BuildKit runs as `build`, never root (images/image-build.sh): its
# subordinate IDs are the range RootlessKit maps into the daemon's user
# namespace, and /run/buildkit holds the daemon's socket, state and log.
# newuidmap and newgidmap, which write that mapping, carry file capabilities
# instead of Debian's setuid bit (#830): Debian builds them without shadow's
# capability code, so setuid they write the map as root, which needs
# CAP_SYS_ADMIN a container without --privileged lacks. With CAP_SETUID
# (SETGID) alone they write it as build, the namespace's owner, which Docker's
# default capabilities allow (tacplus-smoke checks it).
RUN useradd --create-home --uid 1000 --user-group --shell /bin/bash build \
    && echo build:100000:65536 > /etc/subuid && echo build:100000:65536 > /etc/subgid \
    && install -d -o build -g build -m 0755 /run/buildkit \
    && chmod u-s /usr/bin/newuidmap /usr/bin/newgidmap \
    && setcap cap_setuid=ep /usr/bin/newuidmap && setcap cap_setgid=ep /usr/bin/newgidmap
COPY --from=fetch /opt/protoc/bin/protoc /opt/protoc/bin/protoc-gen-grpc-java /usr/local/bin/
COPY --from=fetch /opt/protoc/include /usr/local/include
COPY --from=fetch /opt/just/just /usr/local/bin/just
COPY --from=gh /out/gh /usr/local/bin/gh
COPY --from=fetch /opt/google-cloud-sdk /opt/google-cloud-sdk
# OpenJML is outside any home (#1020): under /root's cache it was out of reach
# of a job that runs as another user or mounts a cache over ~/.cache, and
# every Java harness of the release's verify failed with openjml not found.
COPY --from=fetch /opt/openjml /opt/openjml
COPY --from=fetch /opt/buildkit/bin/ /usr/local/bin/
COPY --from=fetch /opt/zig /opt/zig
COPY --from=buildkit /out/ /usr/local/bin/
COPY --from=runc /out/buildkit-runc /usr/local/bin/buildkit-runc
COPY --from=go-tools /out/ /usr/local/bin/
COPY --from=rust-tools /out/bin/ /usr/local/bin/
COPY --from=node-tools /usr/local/lib/node_modules/@bufbuild /usr/local/lib/node_modules/@bufbuild
COPY --from=swift-tools /out/bin/ /usr/local/bin/
COPY --from=swift-tools /out/swift-runtime /opt/swift-runtime
COPY --from=docker-cli /usr/local/bin/docker /usr/local/bin/docker
COPY --from=buildx /out/docker-buildx /usr/local/libexec/docker/cli-plugins/docker-buildx
COPY images/smoke.sh /usr/local/bin/tacplus-smoke
COPY images/tacplus.sh /usr/local/bin/tacplus
COPY images/image-build.sh /usr/local/bin/tacplus-image-build
COPY images/cache.sh /usr/local/bin/tacplus-cache
# Kani's setup downloads its CBMC bundle and installs the pinned nightly it
# compiles with; cargo-fuzz runs on RUST_NIGHTLY: cargo +"$RUST_NIGHTLY" fuzz.
RUN cargo kani setup \
    && rustup toolchain install "${RUST_NIGHTLY}" --profile minimal \
    && cargo kani --version && cargo +"${RUST_NIGHTLY}" fuzz --version
# The rust: client recipe's cross targets (cargo zigbuild, #195).
RUN ln -s /opt/zig/zig /usr/local/bin/zig \
    && rustup target add x86_64-unknown-linux-musl aarch64-unknown-linux-musl x86_64-pc-windows-gnu \
    && zig version && cargo-zigbuild --version
RUN ln -s ../lib/node_modules/@bufbuild/protoc-gen-es/bin/protoc-gen-es /usr/local/bin/protoc-gen-es
# Python codegen runs `python -m grpc_tools.protoc`; black/twine/build are
# what the Python client gates use. One venv, first on PATH. The floors
# on cryptography, pyOpenSSL, jaraco.context and wheel (transitive deps of
# twine) are the first versions Trivy does not flag at HIGH.
RUN python3 -m venv /opt/venv \
    && /opt/venv/bin/pip install --no-cache-dir "grpcio-tools==${GRPCIO_TOOLS_VERSION}" black build twine \
       "cryptography>=49.0.0" "pyOpenSSL>=26.0.0" "jaraco.context>=6.1.0" "wheel>=0.46.2"
# No Debian package beyond images/base.packages and images/build.packages,
# Debian's base system and their dependencies (#554): OpenEXR came in
# through a base image's packages, and the build failed nowhere.
RUN tacplus-packages-check /usr/local/share/tacplus/packages/base /usr/local/share/tacplus/packages/build
# gcloud runs on the image's system Python: the SDK's bundled Python and its
# gcloud-crc32c binary (a Go program) are removed in the fetch stage because
# they pin cryptography, pyOpenSSL and a Go stdlib that Trivy flags at
# HIGH/CRITICAL, and no gate uses them.
ENV CLOUDSDK_PYTHON=/usr/bin/python3 \
    PATH="/opt/venv/bin:/opt/google-cloud-sdk/bin:/opt/openjml:${PATH}" \
    TACPLUS_CONTAINER=1 \
    TACPLUS_IMAGE=build \
    TACPLUS_LINE=${TACPLUS_LINE} \
    RUST_NIGHTLY=${RUST_NIGHTLY}
