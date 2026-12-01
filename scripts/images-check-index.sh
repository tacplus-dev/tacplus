#!/usr/bin/env bash
# Check an image index .github/workflows/images.yml just pushed (#369).
#
# Usage:  scripts/images-check-index.sh <image-ref> [<run-start-epoch>]
#
# Fails unless the index holds a linux/amd64 and a linux/arm64 image and each
# one's dev.tacplus.apt-refresh label is the APT_REFRESH this run gave its
# builds, $GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT (images.yml): an image the registry cache handed back whole is an
# older run's, with that run's OS packages, and must not be published as this
# run's. v2.6.2's arm64 image was v2.6.1's, built three days before, without
# the zlib1g fix. The label, not the config's created time, says which run
# built it: a reproducible build (SOURCE_DATE_EPOCH, images/image-build.sh)
# is created at the commit's time, before any run that builds it (#830).
# <run-start-epoch>, what images.yml passes for the check that compared it,
# is ignored: the workflow change dropping it needs the workflows permission
# the looper's token lacks (PROPOSALS.md on main).
set -euo pipefail

ref="$1"
refresh="${GITHUB_RUN_ID:?not in a GitHub Actions run}-${GITHUB_RUN_ATTEMPT:?not in a GitHub Actions run}"

image="$(docker buildx imagetools inspect "$ref" --format '{{json .Image}}')"
for platform in linux/amd64 linux/arm64; do
  if ! jq -e --arg p "$platform" 'type == "object" and (.[$p] | type) == "object"' <<<"$image" >/dev/null; then
    echo "::error::$ref has no $platform image" >&2
    exit 1
  fi
  built="$(jq -r --arg p "$platform" '.[$p].config.Labels["dev.tacplus.apt-refresh"] // ""' <<<"$image")"
  if [[ "$built" != "$refresh" ]]; then
    echo "::error::$ref: $platform was built by run ${built:-(none)}, not this run ($refresh); it is an older build the cache handed back" >&2
    exit 1
  fi
  echo "$ref: $platform built by run $built"
done
