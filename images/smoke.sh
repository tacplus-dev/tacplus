#!/usr/bin/env bash
# Smoke test shipped as /usr/local/bin/tacplus-smoke. Every tool the build
# image promises answers: codegen for every language, every SDK, the test
# tools, the verifiers (Kani, JBMC, OpenJML) and the fuzzers (Go's own, cargo-fuzz), and
# its tacplus is the launcher of the pinned release (images/tacplus.sh), not a
# compiler. images/smoke-pipeline.sh then runs generate, test, verify and fuzz.
set -euo pipefail
# docker-buildx and gh are built from source with dependencies bumped past
# advisories their releases have not taken yet (build.Dockerfile, the buildx
# and gh stages): each must carry every bumped module at least at its floor,
# and buildx the modules its release moved past an advisory (containerd, #930).
# Both need x/net v0.64.0 for GO-2026-7051/7052 (tacplus#1169).
# A floor may be a pseudo-version (an untagged fix): it compares as Go orders
# it, below the release it precedes (v1.5.4-0.2024... < v1.5.4).
# scripts/images_smoke_test.go sources this file for these two functions.
go_floors() {
  local bin=$1 floor mod min have; shift
  for floor in "$@"; do
    mod=${floor%@*} min=${floor#*@}
    have=$(go version -m "$bin" | awk -v m="$mod" '$1 == "dep" && $2 == m { print $3 }')
    [[ -n "$have" && "$(printf '%s\n%s\n' "${min//-/\~}" "${have//-/\~}" | sort -V | head -n 1)" == "${min//-/\~}" ]] \
      || { echo "${bin##*/} carries $mod ${have:-none}, below $min" >&2; return 1; }
  done
}
go_floors_check() {
  go_floors "${TACPLUS_SMOKE_BUILDX:-/usr/local/libexec/docker/cli-plugins/docker-buildx}" \
    github.com/containerd/containerd/v2@v2.4.2 github.com/moby/go-archive@v0.3.0 golang.org/x/net@v0.64.0 || return 1
  # gh (#969): its releases through 2.103.x build with otel v1.44.0 (GO-2026-6974)
  # and every release through 2.105.0 with websocket v1.5.3 (GO-2026-6278, fixed
  # only in an untagged commit); through 2.103.3 with x/net 0.60.0 (CVE-2026-78661, #350).
  go_floors "$(command -v gh)" github.com/gorilla/websocket@v1.5.4-0.20240701034025-d67f41855da4 \
    go.opentelemetry.io/otel@v1.47.0 go.opentelemetry.io/otel/trace@v1.47.0 golang.org/x/net@v0.64.0
}
# A Go program copied from upstream must be built with at least the fixed
# release of its own Go line (floors oldest line first): a line older than
# every floor is unfixed, a line newer than the oldest floor with none of its
# own never had the bug.
go_stdlib_floor() {
  local bin=$1 floor have min=; shift
  have=$(go version "$bin" | awk '{ print $NF }')
  for floor in "$@"; do
    [[ ${floor%.*} == "${have%.*}" ]] && min=$floor
  done
  if [[ -z $min ]]; then
    [[ "$(printf '%s\n%s\n' "${1#go}" "${have#go}" | sort -V | head -n 1)" == "${1#go}" ]] && return 0
    min=$1
  fi
  [[ "$(printf '%s\n%s\n' "${min#go}" "${have#go}" | sort -V | head -n 1)" == "${min#go}" ]] \
    || { echo "${bin##*/} is built with ${have:-no Go}, below $min" >&2; return 1; }
}
go_stdlib_check() {
  # CVE-2026-97054 (#901): the docker CLI comes from docker:DOCKER_VERSION-cli
  # (build.Dockerfile), built with whatever Go upstream used; 29.9.3's was go1.26.10.
  go_stdlib_floor "${TACPLUS_SMOKE_DOCKER:-$(command -v docker)}" go1.26.11 go1.27.4 || return 1
  # GO-2026-7037/7038/7039/7049/7051/7052 (tacplus#1169): gh and the Go
  # toolchain whose standard library is linked into every service built here.
  go_stdlib_floor "${TACPLUS_SMOKE_GH:-$(command -v gh)}" go1.27.5 || return 1
  go_stdlib_floor "${TACPLUS_SMOKE_GO:-$(command -v go)}" go1.27.5
}
# RootlessKit maps build's subordinate IDs with newuidmap and newgidmap, which
# carry file capabilities, not Debian's setuid bit (build.Dockerfile, #830):
# setuid root, they write the map as root, which needs CAP_SYS_ADMIN, and a
# container without --privileged has none (newuidmap: write to uid_map
# failed: Operation not permitted). As build, with only CAP_SETUID (SETGID),
# they write it as the namespace's owner, which needs nothing more.
# scripts/images_smoke_test.go sources this file for this function too.
idmap_check() {
  local name cap path
  for name in newuidmap newgidmap; do
    cap=cap_setuid
    [[ $name == newgidmap ]] && cap=cap_setgid
    path=$(command -v "$name") || { echo "missing: $name" >&2; return 1; }
    [[ ! -u $path ]] || { echo "$name is setuid: it must carry $cap=ep instead" >&2; return 1; }
    [[ "$(getcap "$path")" == "$path $cap=ep" ]] || { echo "$name has no $cap=ep (getcap: $(getcap "$path"))" >&2; return 1; }
  done
}
# BuildKit, its runc and RootlessKit are built from source the same way
# (build.Dockerfile, buildkit and runc stages, #315): each bumped module a
# program carries is at least at its floor; one it does not carry is no
# finding (RootlessKit has no OpenTelemetry). BuildKit 0.34.2 carries otel and
# otel/sdk v1.46.0 (GO-2026-6974, GO-2026-6975; fixed in v1.47.0, #1109).
# x/net fixes GO-2026-7051/7052 in v0.64.0 (tacplus#1169).
# scripts/images_smoke_test.go sources this file for this function too.
buildkit_floors_check() {
  local bin floor mod min have
  for bin in buildkitd buildctl buildkit-runc rootlesskit; do
    for floor in github.com/moby/go-archive@v0.3.0 golang.org/x/net@v0.64.0 \
      go.opentelemetry.io/otel@v1.47.0 go.opentelemetry.io/otel/sdk@v1.47.0; do
      mod=${floor%@*} min=${floor#*@}
      have=$(go version -m "$(command -v "$bin")" | awk -v m="$mod" '$1 == "dep" && $2 == m { print $3 }')
      [[ -z "$have" || "$(printf '%s\n%s\n' "$min" "$have" | sort -V | head -n 1)" == "$min" ]] \
        || { echo "$bin carries $mod $have, below $min" >&2; return 1; }
    done
  done
}
# OpenJML is a bundle per architecture (build.Dockerfile, #1169): its JDK and
# solvers. On PATH is not enough, the x86-64 bundle was on arm64 too; it must
# prove a method with the prover tacplus verify runs (openjmlProver,
# pkg/verification/openjml.go). scripts/images_smoke_test.go sources this
# file for this function too.
openjml_check() {
  local dir out
  dir=$(mktemp -d)
  cat >"$dir/Smoke.java" <<'EOF'
public class Smoke {
    //@ requires x >= 0 && x < 1000;
    //@ ensures \result > x;
    public static int next(int x) { return x + 1; }
}
EOF
  out=$(openjml --esc --progress --prover z3-4.16.0 --method next "$dir/Smoke.java" 2>&1) || true
  rm -rf "$dir"
  grep -q '^Completed proof of Smoke.next(int) with prover z3-4.16.0 - no warnings' <<<"$out" ||
    { echo "openjml proved nothing with z3-4.16.0:" >&2; tail -n 20 <<<"$out" >&2; return 1; }
}
# npm's own node_modules must carry tar past its advisories, even in a
# nested dependency (cloud#134). scripts/images_smoke_test.go sources this
# file for this function too.
npm_tar_check() {
  local dir=${TACPLUS_SMOKE_NPM:-/usr/local/lib/node_modules/npm} min=7.5.24 file have found=
  find "$dir" -path '*/node_modules/tar/package.json' -print0 | {
    while IFS= read -r -d '' file; do
      found=1
      have=$(grep -o '"version": *"[^"]*"' "$file" | cut -d'"' -f4)
      [[ -n "$have" && "$(printf '%s\n%s\n' "$min" "$have" | sort -V | head -n 1)" == "$min" ]] \
        || { echo "npm carries tar $have, below $min" >&2; return 1; }
    done
    [[ -n $found ]] || { echo "npm carries no tar" >&2; return 1; }
  }
}
# dotnet-user-jwts carried Microsoft.Bcl.Cryptography 10.0.2 (cloud#134).
# Check every SDK tool that lists the library in its deps.json.
# scripts/images_smoke_test.go sources this file for this function too.
dotnet_floors_check() {
  local dir=${TACPLUS_SMOKE_DOTNET:-/usr/share/dotnet} min=10.0.16 file lib have
  { grep -rHoZ --include='*.deps.json' '"Microsoft\.Bcl\.Cryptography/[^"]*"' "$dir" || [[ $? == 1 ]]; } |
    while IFS= read -r -d '' file && IFS= read -r lib; do
      have=${lib#*/} have=${have%\"}
      [[ "$(printf '%s\n%s\n' "$min" "$have" | sort -V | head -n 1)" == "$min" ]] \
        || { echo "${file#"$dir"/} carries Microsoft.Bcl.Cryptography $have, below $min" >&2; return 1; }
    done
}
(return 0 2>/dev/null) && return 0
gen=(protoc protoc-gen-go protoc-gen-go-grpc protoc-gen-grpc-java protoc-gen-es protoc-gen-prost protoc-gen-tonic protoc-gen-prost-serde protoc-gen-prost-crate protoc-gen-swift protoc-gen-grpc-swift-2 git node gofmt python3)
sdk=(go java mvn cargo rustc swift dotnet npm just jq jbmc openjml gh docker gcloud black cargo-kani kani cargo-fuzz cargo-zigbuild zig curl tacplus)
# Image builds inside the container and the compiler cache (#315).
build=(buildkitd buildctl buildkit-runc rootlesskit newuidmap newgidmap setpriv sccache tacplus-image-build tacplus-cache)
for t in "${gen[@]}" "${sdk[@]}" "${build[@]}"; do
  command -v "$t" >/dev/null || { echo "missing: $t" >&2; exit 1; }
done
# The verifiers are every user's, not root's alone (#1020): a job may run as
# another user, or mount a cache over root's home.
if [[ "$(id -u)" == 0 ]]; then
  setpriv --reuid=build --regid=build --init-groups bash -c 'command -v openjml >/dev/null' ||
    { echo "openjml is out of reach of a user other than root" >&2; exit 1; }
fi
openjml_check
# gcloud ships without its bundled Python; it must still start on the system one.
gcloud --version >/dev/null || { echo "gcloud does not start" >&2; exit 1; }
# protoc executes each plugin, so a plugin must be a program for this image's
# architecture. A file of another architecture, or a saved download, fails only
# at generation time, with a shell syntax error. ELF e_machine is b7 00 for
# aarch64 and 3e 00 for x86-64; a script (a shebang) is accepted as it is.
case "$(uname -m)" in
  aarch64 | arm64) machine=b700 ;;
  x86_64) machine=3e00 ;;
  *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac
for t in "${gen[@]}"; do
  [[ "$t" == protoc-gen-* ]] || continue
  p=$(command -v "$t")
  case "$(head -c 4 "$p" | od -An -tx1 | tr -d ' \n')" in
    7f454c46) [[ "$(od -An -tx1 -j18 -N2 "$p" | tr -d ' \n')" == "$machine" ]] || { echo "wrong architecture: $t" >&2; exit 1; } ;;
    2321*) ;;
    *) echo "not a program: $t" >&2; exit 1 ;;
  esac
done
# docker-buildx and gh, built from source (go_floors_check above), must start
# and carry each bumped module at least at its floor.
docker buildx version
gh --version
go_floors_check
# Check the Go standard libraries in docker, gh and the image toolchain.
go_stdlib_check
# So do BuildKit, its runc and RootlessKit (build.Dockerfile, buildkit and
# runc stages, #315), for each bumped module they carry.
buildkit_floors_check
# Maven's guava is replaced past its advisories (base.Dockerfile, #222): one
# guava in Maven's lib/, at least at its floor.
guava=(/usr/share/maven/lib/guava-*.jar)
[[ ${#guava[@]} -eq 1 && -f ${guava[0]} ]] || { echo "Maven's lib/ carries ${#guava[@]} guava jars" >&2; exit 1; }
have=${guava[0]##*/guava-} have=${have%-jre.jar}
[[ "$(printf '%s\n%s\n' 33.7.2 "$have" | sort -V | head -n 1)" == 33.7.2 ]] \
  || { echo "Maven carries guava $have, below 33.7.2" >&2; exit 1; }
mvn --version
# npm must start with its replacement tar (base.Dockerfile, cloud#134).
npm_tar_check
npm --version
python3 -c 'import grpc_tools.protoc'
protoc --version; protoc-gen-swift --version; protoc-gen-grpc-swift-2 --version; node --version
go version; java -version 2>&1 | head -1; cargo --version; swift --version 2>&1 | head -1; dotnet --version
# Check the SDK tools' Microsoft.Bcl.Cryptography dependencies.
dotnet_floors_check
jbmc --version; just --version; cargo kani --version; cargo +"$RUST_NIGHTLY" fuzz --version
# The fleet builder's rust: client recipe (#195): cargo-zigbuild, zig, and the
# three cross targets it builds from Linux.
zig version; cargo-zigbuild --version
for target in x86_64-unknown-linux-musl aarch64-unknown-linux-musl x86_64-pc-windows-gnu; do
  rustup target list --installed | grep -qx "$target" || { echo "missing Rust target: $target" >&2; exit 1; }
done
# Rootless BuildKit runs as `build`, from its subordinate IDs, and emulates a
# foreign platform's RUN steps with its own QEMU helper (images/image-build.sh).
buildkitd --version; buildctl --version; rootlesskit --version; sccache --version
{ grep -q '^build:' /etc/subuid && grep -q '^build:' /etc/subgid; } || { echo "user build has no subordinate IDs" >&2; exit 1; }
idmap_check
[[ "$(stat -c %U /run/buildkit)" == build ]] || { echo "/run/buildkit is not build's" >&2; exit 1; }
case "$(uname -m)" in
  aarch64 | arm64) command -v buildkit-qemu-x86_64 >/dev/null ;;
  x86_64) command -v buildkit-qemu-aarch64 >/dev/null ;;
esac || { echo "missing BuildKit's QEMU helper for the other platform" >&2; exit 1; }
# Nothing configured is a cold build: tacplus-cache changes nothing.
[[ -z "$(env -u TACPLUS_CACHE_BUCKET -u TACPLUS_CACHE_DIR tacplus-cache env)" ]] || { echo "tacplus-cache env is not empty with no cache configured" >&2; exit 1; }
# tacplus is the launcher (a POSIX sh script), never a compiler binary.
[[ "$(head -n 1 "$(command -v tacplus)")" == '#!/bin/sh' ]] || { echo "tacplus is not the launcher (images/tacplus.sh)" >&2; exit 1; }
# No Debian package beyond the image's declared lists (images/*.packages, #554).
tacplus-packages-check /usr/local/share/tacplus/packages/base /usr/local/share/tacplus/packages/build
echo "tacplus-smoke: OK (build image, line ${TACPLUS_LINE:-none})"
