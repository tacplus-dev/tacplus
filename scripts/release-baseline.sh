#!/usr/bin/env bash
# Select the release whose system contracts a tag is checked against
# (docs/VERSIONING.md, Comparing release descriptors; #1275).
#
# Usage:  scripts/release-baseline.sh <tag>
#
# Run from the tag's checkout, with the tags fetched. Prints the immediately
# preceding release on the tag's major, by version, not lexically: the newest
# earlier patch of the same line for a PATCH, and the newest release of an
# earlier line for a MINOR. `tacplus validate release` cannot know which
# releases exist, so a baseline that skips one would hide its removals.
#
# A pre-release (vX.Y.Z-rc.N) is never a baseline. It is checked as the
# release vX.Y.Z it precedes, so pass the caller that version as the
# candidate tag.
#
# The first release of a major has no baseline and prints nothing,
# successfully, only when the checkout's release-lines.yaml records that major
# transition's approval under majors:. Otherwise this fails.
set -euo pipefail

if [[ ! "$1" =~ ^v([0-9]+)\.[0-9]+\.[0-9]+(-.+)?$ ]]; then
  echo "release-baseline.sh: expected vMAJOR.MINOR.PATCH, got $1" >&2
  exit 1
fi
major="${BASH_REMATCH[1]}"
tag="${1%%-*}"

baseline="$( { git tag -l "v$major.*"; echo "$tag"; } | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' |
  sort -u -t. -k1.2,1n -k2,2n -k3,3n | awk -v t="$tag" '$0 == t { print prev; exit } { prev = $0 }')"
if [[ -n $baseline ]]; then
  echo "$baseline"
  exit 0
fi

# majors: v<N>: <decision>, two-space keys, the decision quoted or not.
approval=""
if [[ -f release-lines.yaml ]]; then
  approval="$(awk -v k="v$major:" '
    /^[^ #]/ { in_majors = ($0 ~ /^majors:/); next }
    in_majors && $1 == k { sub(/^  [^:]+:[ ]*/, ""); gsub(/^"|"$/, ""); print; exit }' release-lines.yaml)"
fi
if [[ -z $approval ]]; then
  echo "release-baseline.sh: $tag is the first release of v$major, a major transition; record its approval under majors: in release-lines.yaml" >&2
  exit 1
fi
echo "$tag: first release of v$major (release-lines.yaml: $approval)" >&2
