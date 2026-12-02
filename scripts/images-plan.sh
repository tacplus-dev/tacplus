#!/usr/bin/env bash
# Decide which image layers a .github/workflows/images.yml run rebuilds.
#
# Usage:  scripts/images-plan.sh <event_name> <ref_type> <rebuild_input> [<ref_name>]
#
# Run from the repository checkout. Prints "<base> <build>" (true or false).
# A run on a release/X.Y branch is a line rebuild (#283): base and build, from
# that branch, so the line's images take every OS security fix.
# A branch push diffs against its previous head, the event's before, read from
# GITHUB_EVENT_PATH (the event payload Actions hands every step): the merge
# train pushes a batch of commits at once (#901).
# The first-publish rule (no build:latest on the registry yet) needs docker and
# stays in the workflow.
set -euo pipefail

event="$1"
ref_type="$2"
rebuild="$3"
ref_name="${4:-}"
before=""
if [[ -n "${GITHUB_EVENT_PATH:-}" && -r "$GITHUB_EVENT_PATH" ]]; then
  before="$(jq -r '.before // empty' "$GITHUB_EVENT_PATH" 2>/dev/null || true)"
fi

base=false; build=false
case "$event" in
  schedule) base=true ;;
  workflow_dispatch)
    [[ "$rebuild" == base ]] && base=true
    build=true ;;
  push)
    # A release tag diffs against the previous release tag on its line, not its
    # parent commit: a backport can land on the release branch before the tag is
    # cut, and the tag's own commit would not show it.
    # A branch push diffs against its previous head, so a push of several
    # commits sees an image change in any of them (#901). With none (the
    # branch's first push) or one the clone does not hold (a force push), its
    # parent commit.
    from=HEAD~1
    if [[ "$ref_type" == branch && -n "$before" && ! "$before" =~ ^0+$ ]] &&
      git cat-file -e "$before^{commit}" 2>/dev/null; then
      from="$before"
    fi
    if [[ "$ref_type" == tag ]]; then
      # build:X.Y is rebuilt on every patch of its line, so each release has its
      # own immutable build:X.Y.Z with the line's tacplus launcher (#193).
      build=true
      if ! from="$(git describe --tags --abbrev=0 --match 'v*' HEAD^ 2>/dev/null)"; then
        # First release on this line: nothing to diff against, so rebuild everything.
        base=true
      fi
    fi
    changed="$(git diff --name-only "$from" HEAD 2>/dev/null || true)"
    # An image's declared packages and their check are part of it (#554).
    grep -qE '^images/(base\.Dockerfile|base\.packages|packages-check\.sh)$' <<<"$changed" && base=true
    # So are the scripts build COPYs in, the tacplus launcher among them: main's
    # build image carries main's launcher (#1154, a main pin's).
    grep -qE '^images/(build\.Dockerfile|build\.packages|smoke\.sh|tacplus\.sh|image-build\.sh|cache\.sh)$' <<<"$changed" && build=true ;;
esac
[[ "$ref_type" == branch && "$ref_name" =~ ^release/[0-9]+\.[0-9]+$ ]] && base=true
[[ $base == true ]] && build=true
echo "$base $build"
