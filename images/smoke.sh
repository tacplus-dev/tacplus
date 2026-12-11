#!/usr/bin/env bash
# Smoke test shipped as /usr/local/bin/tacplus-smoke. Every tool the build
# image promises answers: codegen for every language, every SDK, the test
# tools, the verifiers (Kani, JBMC) and the fuzzers (Go's own, cargo-fuzz), and
# its tacplus is the launcher of the pinned release (images/tacplus.sh), not a
# compiler. images/smoke-pipeline.sh then runs generate, test, verify and fuzz.
set -euo pipefail
# docker-buildx and gh are built from source with dependencies bumped past
# advisories their releases have not taken yet (build.Dockerfile, the buildx
# and gh stages): each must carry every bumped module at least at its floor,
# and buildx the modules its release moved past an advisory (containerd, #930).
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
    github.com/containerd/containerd/v2@v2.4.2 github.com/moby/go-archive@v0.3.0 golang.org/x/net@v0.62.0 || return 1
  # gh (#969): its releases through 2.103.x build with otel v1.44.0 (GO-2026-6974)
  # and every release through 2.105.0 with websocket v1.5.3 (GO-2026-6278, fixed
  # only in an untagged commit); through 2.103.3 with x/net 0.60.0 (CVE-2026-78661, #350).
  go_floors "$(command -v gh)" github.com/gorilla/websocket@v1.5.4-0.20240701034025-d67f41855da4 \
    go.opentelemetry.io/otel@v1.47.0 go.opentelemetry.io/otel/trace@v1.47.0 golang.org/x/net@v0.62.0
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
  # GO-2026-6859 (#969): gh, built from its module, with go1.27.4 or later.
  go_stdlib_floor "${TACPLUS_SMOKE_GH:-$(command -v gh)}" go1.27.4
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
sdk=(go java mvn cargo rustc swift dotnet npm just jq jbmc gh docker gcloud black cargo-kani kani cargo-fuzz curl tacplus)
for t in "${gen[@]}" "${sdk[@]}"; do
  command -v "$t" >/dev/null || { echo "missing: $t" >&2; exit 1; }
done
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
# The docker CLI, copied from upstream's image, and gh are built with a fixed Go.
go_stdlib_check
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
# tacplus is the launcher (a POSIX sh script), never a compiler binary.
[[ "$(head -n 1 "$(command -v tacplus)")" == '#!/bin/sh' ]] || { echo "tacplus is not the launcher (images/tacplus.sh)" >&2; exit 1; }
# No Debian package beyond the image's declared lists (images/*.packages, #554).
tacplus-packages-check /usr/local/share/tacplus/packages/base /usr/local/share/tacplus/packages/build
echo "tacplus-smoke: OK (build image, line ${TACPLUS_LINE:-none})"
