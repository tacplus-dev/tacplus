#!/usr/bin/env bash
# Build a release's assets (#194): the tacplus binary for every platform
# `tacplus upgrade` supports, and checksums.txt over them, in sha256sum's
# format. `tacplus upgrade` and `tacplus pin` read exactly this layout, and the
# looper checks the assets against checksums.txt before it creates the GitHub
# release from them. The release tag's build in the GitLab build pipeline runs
# it (`just dist <tag>`), as .github/workflows/release.yml's "Build binaries"
# step did.
#
# Usage:  scripts/release-dist.sh <tag> [<out>]    build into <out> (default dist)
#         scripts/release-dist.sh --assets <tag>   print the asset names, build nothing
#
# Run from the repository checkout at the tag's commit, after `just generate`:
# the binary is stamped with the tag's version and HEAD's commit.
# RELEASE_DIST_TARGETS (GOOS/GOARCH, space-separated) builds fewer platforms:
# the tests' host-only build.
set -euo pipefail

targets=(linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64)
[[ -z "${RELEASE_DIST_TARGETS:-}" ]] || read -r -a targets <<< "$RELEASE_DIST_TARGETS"

list=false
if [[ "${1:-}" == --assets ]]; then list=true; shift; fi
tag="${1:-}"
out="${2:-dist}"
if [[ ! "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "release-dist.sh: '$tag' is not a release tag vX.Y.Z (or vX.Y.Z-pre)" >&2
  exit 2
fi
version="${tag#v}"
# The patch part keeps a pre-release's suffix: tacplus-2-9-0-rc.1-linux-amd64.
IFS=. read -r major minor patch <<< "$version"

asset() { # GOOS/GOARCH
  local ext=""
  [[ "${1%/*}" != windows ]] || ext=.exe
  echo "tacplus-${major}-${minor}-${patch}-${1%/*}-${1#*/}${ext}"
}

if $list; then
  for target in "${targets[@]}"; do asset "$target"; done
  echo checksums.txt
  exit 0
fi

sha="$(git rev-parse HEAD)"
pkg=github.com/tacplus-dev/tacplus/pkg/buildinfo
ldflags="-w -s -X ${pkg}.Version=${version} -X ${pkg}.GitSha=${sha::8} -X ${pkg}.BuildID=${sha} -X ${pkg}.ProjectPath=tacplus-dev/tacplus"
if [[ -e "$out" && -n "$(ls -A "$out")" ]]; then
  echo "release-dist.sh: $out is not empty: a release's assets are only what this run builds" >&2
  exit 2
fi
mkdir -p "$out"
for target in "${targets[@]}"; do
  echo "building $out/$(asset "$target")"
  CGO_ENABLED=0 GOOS="${target%/*}" GOARCH="${target#*/}" go build -trimpath -ldflags="$ldflags" -o "$out/$(asset "$target")" .
done
(cd "$out" && sha256sum -- * > checksums.txt && cat checksums.txt)
