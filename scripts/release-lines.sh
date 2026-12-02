#!/usr/bin/env bash
# List the supported release lines (docs/VERSIONING.md, Backports): what the
# nightly line rebuild (.github/workflows/images.yml) and a fix's backports
# walk, so neither keeps a list or a cutoff of its own (#1151).
#
# Usage:  scripts/release-lines.sh
#
# Run from main's checkout, with origin's release/* branches and the tags
# fetched. Prints one supported branch per line (release/X.Y), oldest first,
# and on stderr why each other release/X.Y is not. A line is supported while
# its first release (vX.Y.Z, its .0 or its first good patch) is under twelve
# months old, unless main's release-lines.yaml lists it under retired: (Jody
# retires a line nothing runs before its year; tacplus-dev/looper#292). A line
# with no release yet is supported: its first is about to be cut.
set -euo pipefail

# retired: <branch> <decision>, one per line, from release-lines.yaml's
# retired: map (two-space keys, the decision quoted or not).
retired=""
if [[ -f release-lines.yaml ]]; then
  retired="$(awk '
    /^[^ #]/ { in_retired = ($0 ~ /^retired:/) ; next }
    in_retired && /^  release\/[0-9]+\.[0-9]+:/ {
      branch = $1; sub(/:$/, "", branch)
      why = $0; sub(/^  [^:]+:[ ]*/, "", why); gsub(/^"|"$/, "", why)
      print branch " " why
    }' release-lines.yaml)"
fi

cutoff=$(( $(date -u +%s) - 365*24*3600 ))
for ref in $(git for-each-ref --format='%(refname:strip=3)' 'refs/remotes/origin/release/*' | sort -t. -k1,1V -k2,2n); do
  line="${ref#release/}"
  [[ "$line" =~ ^[0-9]+\.[0-9]+$ ]] || continue
  if why="$(awk -v b="$ref" '$1 == b { found = 1; $1 = ""; sub(/^ /, ""); print; exit } END { exit !found }' <<< "$retired")"; then
    echo "$ref: retired (release-lines.yaml: $why)" >&2; continue
  fi
  first="$(git tag -l "v$line.*" | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -t. -k3,3n | head -1 || true)"
  if [[ -n $first ]] && (( $(git log -1 --format=%ct "$first") < cutoff )); then
    echo "$ref: out of support (first release $first)" >&2; continue
  fi
  echo "$ref"
done
