#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
# shellcheck source=../lib/cargo-target.sh
source "$ROOT_DIR/cross-test/lib/cargo-target.sh"
# shellcheck source=../lib/tree-guard.sh
source "$ROOT_DIR/cross-test/lib/tree-guard.sh"
tree_guard_begin "$ROOT_DIR"
# shellcheck source=../lib/java-compile.sh
source "$ROOT_DIR/cross-test/lib/java-compile.sh"
# shellcheck source=../lib/go-compile.sh
source "$ROOT_DIR/cross-test/lib/go-compile.sh"
# shellcheck source=../lib/retired-claims.sh
source "$ROOT_DIR/cross-test/lib/retired-claims.sh"
# shellcheck source=../lib/parallel-jobs.sh
source "$ROOT_DIR/cross-test/lib/parallel-jobs.sh"
# shellcheck source=../lib/rust-selftest-once.sh
source "$ROOT_DIR/cross-test/lib/rust-selftest-once.sh"
PROTO_SRC="$ROOT_DIR/cross-test/proto"
HEALTHONLY_PROTO_SRC="$ROOT_DIR/cross-test/proto-healthonly"
ZERORPC_PROTO_SRC="$ROOT_DIR/cross-test/proto-zerorpc"
C2SONLY_PROTO_SRC="$ROOT_DIR/cross-test/proto-c2sonly"
REQUIRESDEVICE_PROTO_SRC="$ROOT_DIR/cross-test/proto-requiresdevice"
STATEQUEUE_PROTO_SRC="$ROOT_DIR/cross-test/proto-statequeue"
# testdata/, not a plain directory: the go tool ignores directories named
# testdata, and this tree is Go source written against the GENERATED module
# (gitlab.com/example/dummy/vault/...), which `go vet ./...` in this repo cannot
# resolve. Anywhere else it breaks the repo vet gate.
SELFTESTS_SRC="$ROOT_DIR/cross-test/current-generation/testdata"
RECORDEGRESS_PROTO_SRC="$ROOT_DIR/cross-test/proto-recordegress"
EVENTBUS_BACKPRESSURE_PROTO_SRC="$ROOT_DIR/cross-test/proto-eventbus-backpressure"
ACCOUNTING_SINK_PROTO_SRC="$ROOT_DIR/cross-test/proto-accounting-sink"
OWNERDEFAULT_PROTO_SRC="$ROOT_DIR/cross-test/proto-ownerdefault"
QUORUMWRITE_PROTO_SRC="$ROOT_DIR/cross-test/proto-quorumwrite"
TENANTSLICE_PROTO_SRC="$ROOT_DIR/cross-test/proto-tenantslice"
EPOCHLOAD_PROTO_SRC="$ROOT_DIR/cross-test/proto-epochload"
TENANTROUTE_PROTO_SRC="$ROOT_DIR/cross-test/proto-tenantroute"
REDO_PROTO_SRC="$ROOT_DIR/cross-test/proto-redo"
TENANTRECORD_PROTO_SRC="$ROOT_DIR/cross-test/proto-tenantrecord"
PRODUCTLAYER_PROTO_SRC="$ROOT_DIR/cross-test/proto-productlayer"
WKT_PROTO_SRC="$ROOT_DIR/cross-test/proto-wkt"
WORK_ROOT="${TACPLUS_CURRENT_GENERATION_WORKDIR:-$ROOT_DIR/target/cross-test/current-generation}"
TACPLUS_BIN="${TACPLUS_BIN:-}"
PYTHON_BIN="${TACPLUS_PYTHON:-}"
LANG_FILTER=""
FIXTURE_FILTER=""
SIDE_FILTER=""
JOBS="${TACPLUS_CURRENT_GENERATION_JOBS:-}"
KEEP=false
SHARD=""
LIST_SHARDS=false

usage() {
  cat <<'USAGE'
Usage:
  cross-test/current-generation/run.sh [options]

Options:
  --language LANG   Run one language: go, java, rust, or typescript (the main
                    fixture's model only)
  --fixture NAME    Run one fixture (base, c2sonly, ..., tenantslice-config-owner)
  --side NAME       Run one build of a fixture of two (tenantroute: harbor or
                    crew; redo: stratum or redo; tenantrecord: tstratum or
                    tmessaging; productlayer: billing or hub); needs --fixture
  --jobs N          Run N fixture builds at once (default: the CPUs; 1 runs
                    them one after another in this process)
  --list-shards     List the run's shards, one per line: SHARD [DEP...]
  --shard SHARD     Run one shard (LANGUAGE/FIXTURE[/SIDE], or checks) once
                    those it depends on passed: `just gates` runs each as a leg
  --workdir DIR     Use a specific generated-output work directory
  --tacplus BIN     Use an existing tacplus binary
  --keep            Keep generated outputs after success
  -h, --help        Show this help

Environment:
  TACPLUS_BIN                         Existing tacplus binary to use
  TACPLUS_CURRENT_GENERATION_WORKDIR  Work directory for generated outputs
  TACPLUS_PYTHON                      Python interpreter for grpc_tools.protoc
  TACPLUS_CURRENT_GENERATION_JOBS     Default for --jobs
USAGE
}

die() {
  echo "ERROR: $*" >&2
  exit 1
}

need_value() {
  local flag="$1"
  local value="${2:-}"
  [[ -n "$value" ]] || die "$flag requires a value"
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --language)
      need_value "$1" "${2:-}"
      LANG_FILTER="$2"
      shift 2
      ;;
    --fixture)
      need_value "$1" "${2:-}"
      FIXTURE_FILTER="$2"
      shift 2
      ;;
    --side)
      need_value "$1" "${2:-}"
      SIDE_FILTER="$2"
      shift 2
      ;;
    --jobs)
      need_value "$1" "${2:-}"
      JOBS="$2"
      shift 2
      ;;
    --workdir)
      need_value "$1" "${2:-}"
      WORK_ROOT="$2"
      shift 2
      ;;
    --tacplus)
      need_value "$1" "${2:-}"
      TACPLUS_BIN="$2"
      shift 2
      ;;
    --keep)
      KEEP=true
      shift
      ;;
    --list-shards)
      LIST_SHARDS=true
      shift
      ;;
    --shard)
      need_value "$1" "${2:-}"
      SHARD="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      die "unknown argument: $1"
      ;;
  esac
done

[[ -d "$PROTO_SRC" ]] || die "cross-test proto fixture not found: $PROTO_SRC"

all_languages=(go java rust)
# Model-only languages generate and compile the main fixture alone (#464: a
# TypeScript model of cross-test/proto that tsc refused went unnoticed).
model_languages=(typescript)
case "$LANG_FILTER" in
  "" ) languages=("${all_languages[@]}") ;;
  go|java|rust ) languages=("$LANG_FILTER"); model_languages=() ;;
  typescript ) languages=(); model_languages=("$LANG_FILTER") ;;
  * ) die "unsupported language: $LANG_FILTER" ;;
esac

# Every fixture, the longest first (a parallel run starts them in this order),
# and the languages it builds (fixture_builds). A fixture block below builds
# the languages fixture_languages names for it: those of this run, none if
# --fixture names another or the run's jobs built it.
all_fixtures=(base tenantrecord tenantroute redo productlayer recordegress recordegress-host
  tenantslice tenantslice-owner tenantslice-config-owner accountingsink
  requiresdevice quorumwrite epochload ownerdefault healthonly zerorpc c2sonly
  eventbus-backpressure statequeue wkt)
fixture_builds() {
  local fixture="$1" language="$2"
  case "$fixture" in
    c2sonly) [[ "$language" == go ]] ;;
    healthonly|zerorpc) [[ "$language" == rust ]] ;;
    eventbus-backpressure) [[ "$language" == java || "$language" == go ]] ;;
    wkt) [[ "$language" == java || "$language" == rust ]] ;;
    *) return 0 ;;
  esac
}
fixture_languages() {
  local fixture="$1" language
  [[ "${FIXTURES_BUILT:-}" != true ]] || return 0
  [[ -z "$FIXTURE_FILTER" || "$FIXTURE_FILTER" == "$fixture" ]] || return 0
  for language in "${languages[@]}"; do
    if fixture_builds "$fixture" "$language"; then
      echo "$language"
    fi
  done
}
if [[ -n "$FIXTURE_FILTER" && " ${all_fixtures[*]} " != *" $FIXTURE_FILTER "* ]]; then
  die "unknown fixture: $FIXTURE_FILTER (one of: ${all_fixtures[*]})"
fi
[[ -z "$JOBS" || "$JOBS" =~ ^[1-9][0-9]*$ ]] || die "--jobs takes a positive number: $JOBS"

# The builds of a fixture of two, each a shard of its own: built one after
# another they were the gate's longest shards, 12-15 minutes in Rust (#977).
fixture_sides() {
  case "$1" in
    tenantroute) echo harbor crew ;;
    redo) echo stratum redo ;;
    tenantrecord) echo tstratum tmessaging ;;
    productlayer) echo billing hub meter ;;
  esac
}
# The builds of fixture $1 this run builds: one with --side, else every one.
fixture_selves() {
  local self
  for self in $(fixture_sides "$1"); do
    [[ -z "$SIDE_FILTER" || "$SIDE_FILTER" == "$self" ]] && echo "$self"
  done
  return 0
}
if [[ -n "$SIDE_FILTER" && " $(fixture_sides "$FIXTURE_FILTER") " != *" $SIDE_FILTER "* ]]; then
  die "--side $SIDE_FILTER is not a build of --fixture ${FIXTURE_FILTER:-(none)}"
fi

# The run's shards (tacplus#977), each with the shards it depends on: every
# language of every fixture, LANGUAGE/FIXTURE, and each build of a fixture of
# two, LANGUAGE/FIXTURE/SIDE. A pool starts the ones ready in this order, so
# the longest come first: rust/base, whose chassis self-tests every other Rust
# shard reuses, then those, which start as soon as it passed, then Java's
# (4-6 minutes each), then the rest (Go's about one).
# `just gates` runs each as a leg of its own in the gates' pool
# (scripts/gates.sh), and then checks (--list-shards), after every other; a run
# of the gate by itself runs them on its worker pool below.
current_generation_shards() {
  local language fixture self deps
  [[ " ${languages[*]} " != *" rust "* ]] || echo rust/base
  for language in rust java "${model_languages[@]}" go; do
    [[ " ${languages[*]} ${model_languages[*]} " == *" $language "* ]] || continue
    deps=""
    [[ "$language" != rust ]] || deps=" rust/base"
    for fixture in "${all_fixtures[@]}"; do
      [[ "$language/$fixture" != rust/base ]] || continue
      [[ " ${model_languages[*]} " != *" $language "* || "$fixture" == base ]] || continue
      fixture_builds "$fixture" "$language" || continue
      if [[ -z "$(fixture_sides "$fixture")" ]]; then
        echo "$language/$fixture$deps"
      fi
      for self in $(fixture_sides "$fixture"); do
        echo "$language/$fixture/$self$deps"
      done
    done
  done
}
if [[ "$LIST_SHARDS" == true || -n "$SHARD" ]]; then
  shards="$(current_generation_shards)"
  # checks: the checks across the languages' main fixtures, which it reads
  # from the work root, and then the work root cleared: after every shard.
  shards+=$'\n'"checks $(cut -d' ' -f1 <<<"$shards" | tr '\n' ' ' | sed 's/ $//')"
fi
if [[ "$LIST_SHARDS" == true ]]; then
  printf '%s\n' "$shards"
  exit 0
fi
if [[ -n "$SHARD" ]]; then
  [[ -z "$LANG_FILTER" && -z "$FIXTURE_FILTER" ]] || die "--shard runs one shard: not with --language or --fixture"
  cut -d' ' -f1 <<<"$shards" | grep -qxF -- "$SHARD" || die "unknown shard: $SHARD (one of: $(cut -d' ' -f1 <<<"$shards" | tr '\n' ' '))"
  if [[ "$SHARD" == checks ]]; then
    # Every fixture was built by its shard: this run checks across them.
    FIXTURES_BUILT=true
    JOBS=1
  fi
fi

if [[ -n "$PYTHON_BIN" && "$PYTHON_BIN" == */* && ! -x "$PYTHON_BIN" ]]; then
  die "TACPLUS_PYTHON is not executable: $PYTHON_BIN"
fi

mkdir -p "$WORK_ROOT"
WORK_ROOT="$(cd "$WORK_ROOT" && pwd)"
# The Rust chassis crates whose self-tests passed in this run, by content hash:
# a later fixture rendering the same source reuses them (rust_selftest_reused,
# #843). A job of the worker pool below shares the pool's.
# A shard joins the record rust/base, the first Rust shard, started.
if [[ -n "$SHARD" && "$SHARD" != rust/base ]]; then
  export RUST_SELFTEST_PASSED_DIR="$WORK_ROOT/rust-selftests-passed"
fi
rust_selftest_start "$WORK_ROOT/rust-selftests-passed" "$([[ -n "$FIXTURE_FILTER$SHARD" ]] && echo true || echo false)"

if [[ -z "$TACPLUS_BIN" ]]; then
  TACPLUS_BIN="$ROOT_DIR/target/tacplus-current-generation"
  echo "==> Building local tacplus binary"
  (cd "$ROOT_DIR" && go generate ./pkg/internal/proto/spec/... && go build -o "$TACPLUS_BIN" .)
fi

if [[ "$TACPLUS_BIN" == */* ]]; then
  TACPLUS_BIN="$(cd "$(dirname "$TACPLUS_BIN")" && pwd)/$(basename "$TACPLUS_BIN")"
fi

write_config() {
  local dir="$1"
  local language="$2"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.proto"
src: "$PROTO_SRC"
output-dir: "tacplus"
EOF
}

write_c2sonly_config() {
  local dir="$1"
  local language="$2"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.c2sonly"
src: "$C2SONLY_PROTO_SRC"
output-dir: "tacplus"
EOF
}

write_healthonly_config() {
  local dir="$1"
  local language="$2"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.healthonly"
src: "$HEALTHONLY_PROTO_SRC"
output-dir: "tacplus"
EOF
}

write_zerorpc_config() {
  local dir="$1"
  local language="$2"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.zerorpc"
src: "$ZERORPC_PROTO_SRC"
output-dir: "tacplus"
depends: ["llmproxy"]
EOF
}

write_requiresdevice_config() {
  local dir="$1"
  local language="$2"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.vault"
src: "$REQUIRESDEVICE_PROTO_SRC"
output-dir: "tacplus"
EOF
}

write_statequeue_config() {
  local dir="$1"
  local language="$2"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.helper"
src: "$STATEQUEUE_PROTO_SRC"
output-dir: "tacplus"
EOF
}

# Generation is scoped to the project's own protos plus its depends, so each
# fixture below names the services it uses: egressvault publishes to eventbus
# and its records are read through egressstratum's record plane; agentsensor
# publishes to eventbus (and, in the accounting-sink fixture, its accounting
# records to the accountingrecord topic); ledger subscribes to its tenant slice
# in both owners, tenancy and registrar.
write_recordegress_config() {
  local dir="$1"
  local language="$2"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.egressvault"
src: "$RECORDEGRESS_PROTO_SRC"
output-dir: "tacplus"
depends: ["eventbus", "egressstratum"]
EOF
}

write_eventbus_backpressure_config() {
  local dir="$1"
  local language="$2"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.agentsensor"
src: "$EVENTBUS_BACKPRESSURE_PROTO_SRC"
output-dir: "tacplus"
depends: ["eventbus"]
EOF
}

write_accounting_sink_config() {
  local dir="$1"
  local language="$2"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.agentsensor"
src: "$ACCOUNTING_SINK_PROTO_SRC"
output-dir: "tacplus"
depends: ["eventbus", "accountingrecord"]
EOF
}

write_ownerdefault_config() {
  local dir="$1"
  local language="$2"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.ownerdesk"
src: "$OWNERDEFAULT_PROTO_SRC"
output-dir: "tacplus"
EOF
}

write_wkt_config() {
  local dir="$1"
  local language="$2"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.wkt"
src: "$WKT_PROTO_SRC"
output-dir: "tacplus"
EOF
}

write_quorumwrite_config() {
  local dir="$1"
  local language="$2"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.quorumvault"
src: "$QUORUMWRITE_PROTO_SRC"
output-dir: "tacplus"
EOF
}

write_epochload_config() {
  local dir="$1"
  local language="$2"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.epochload"
src: "$EPOCHLOAD_PROTO_SRC"
output-dir: "tacplus"
EOF
}

write_tenantslice_config() {
  local dir="$1"
  local language="$2"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.ledger"
src: "$TENANTSLICE_PROTO_SRC"
output-dir: "tacplus"
depends: ["tenancy", "registrar"]
EOF
}

# The tenant-routing fixture (issue #170), built as harbor (the platform
# service whose build carries the route table and the tenant-routed S2S client)
# or as crew (the tenant-owned service, whose server checks the route field and
# opens its tenant door per RPC_FLAG_ANY_TENANT).
write_tenantroute_config() {
  local dir="$1"
  local language="$2"
  local self="$3"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.$self"
src: "$TENANTROUTE_PROTO_SRC"
output-dir: "tacplus"
EOF
  if [[ "$self" == "harbor" ]]; then
    echo 'depends: ["crew"]' >> "$dir/tacplus.yaml"
  fi
}

# The product-layer fixture (#475), built as billing (product ledger's
# service: its server behind the product door, its clients of the platform's
# hub and of its own product's meter) or as hub (the platform's service: its
# client of the tenant-owned crew).
write_productlayer_config() {
  local dir="$1"
  local language="$2"
  local self="$3"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.$self"
src: "$PRODUCTLAYER_PROTO_SRC"
output-dir: "tacplus"
EOF
  case "$self" in
    billing) echo 'depends: ["hub", "meter"]' >> "$dir/tacplus.yaml" ;;
    hub) echo 'depends: ["crew"]' >> "$dir/tacplus.yaml" ;;
  esac
}

# The redo-contract fixture (issue #163 D5), built as stratum (the record store,
# from its own proto alone: the redo host's proto is not in the run) or as redo
# (the host, which serves the sys contract redolog.Redo by its label).
write_redo_config() {
  local dir="$1"
  local language="$2"
  local self="$3"
  local side="caller"
  [[ "$self" == "redo" ]] && side="host"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.$self"
src: "$REDO_PROTO_SRC/$side"
output-dir: "tacplus"
EOF
}

# The tenant-record fixture (#207), built as tstratum (the TENANT-OWNED record
# store, which hosts the record plane by the trait's label and checks every
# call's route and every entry's tenant) or as tmessaging (the platform writer,
# whose plane client must be pooled per tenant and route every call by
# target_tenant).
write_tenantrecord_config() {
  local dir="$1"
  local language="$2"
  local self="$3"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.$self"
src: "$TENANTRECORD_PROTO_SRC"
output-dir: "tacplus"
EOF
  if [[ "$self" == "tstratum" ]]; then
    echo 'records: "all"' >> "$dir/tacplus.yaml"
  else
    echo 'depends: ["eventbus", "tstratum"]' >> "$dir/tacplus.yaml"
  fi
}

# The same fixture built as registrar, the OWNER of the service_state shape:
# RegistrarState.tenant_configs holds each tenant's TenantConfig (issue #130);
# or, with owner "tenancy", as the OWNER of the grpc_config shape: its Config's
# tenants map holds them (issue #135).
write_tenantslice_owner_config() {
  local dir="$1"
  local language="$2"
  local owner="${3:-registrar}"

  # An owner holds every tenant's whole TenantConfig, so it generates from
  # every service's slice: `states: all`, not its own protos and depends.
  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.$owner"
src: "$TENANTSLICE_PROTO_SRC"
output-dir: "tacplus"
states: "all"
EOF
}

# The same fixture built as the record plane's HOST — the service declaring
# (spec.record_store), which the trait names in `host`. This is the arrangement
# every real declaration has: the trait lives in its own package, so the plane's
# two services are HOSTED VSERVICES and reach the host through the host tag, not
# through own-package discovery. Go resolved only the own-package half until
# 2026-09-22, so this build emitted clients to the plane and no server for it.
# As the record store it declares `records: all`: the plane serves every record
# in the tree, so egressvault's must be in its generation.
write_recordegress_host_config() {
  local dir="$1"
  local language="$2"

  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF
language: "$language"
pkg: "com.gitlab.example.dummy.egressstratum"
src: "$RECORDEGRESS_PROTO_SRC"
output-dir: "tacplus"
records: "all"
EOF
}

assert_no_legacy_fixture_output() {
  local output="$1"

  if find "$output" -type f \( \
    -path '*/proto/special/*' -o \
    -path '*/types/special/*' -o \
    -name 'special_pb2.py' -o \
    -name 'special_pb.ts' -o \
    -name 'special.pb.go' -o \
    -name 'special.rs' \
  \) -print -quit | grep -q .; then
    find "$output" -type f \( \
      -path '*/proto/special/*' -o \
      -path '*/types/special/*' -o \
      -name 'special_pb2.py' -o \
      -name 'special_pb.ts' -o \
      -name 'special.pb.go' -o \
      -name 'special.rs' \
    \) | sed 's/^/legacy fixture output: /' >&2
    die "generated output still contains legacy special fixture files"
  fi

  if rg -n 'special/special\.proto|special/errors\.proto|from special|import special|special_pb2|GrpcS2SClients\.java|class S2SClients|struct S2SClients|export class S2SClients|contract_s2_s|types\.services\.UNKNOWN|UNKNOWN_pb2_grpc|UNKNOWN\.Mint|TOKEN_EXCHANGER_PACKAGE = '\''UNKNOWN'\''|DEFAULT_AUDIENCE = '\''UNKNOWN'\''' "$output"; then
    die "generated output still contains stale generated symbols"
  fi

  if rg -n '%![A-Za-z]' "$output"; then
    die "generated output contains fmt formatter artifacts"
  fi

  if rg -n '^import org\.apache\.commons\.compress' "$output"; then
    die "Java generated source must not require commons-compress at compile time"
  fi
}

# SPIFFE soundness (plan: Soundness Rules): no raw spiffe:// FORMATTING and no
# hand-rolled spiffe:// PARSING in generated code outside sys/spiffe and tests —
# printf verbs, format!/{} and ${} interpolation, f-strings, string concatenation
# onto a spiffe literal, prefix comparisons, and URI path splitting. All SPIFFE
# construction and parsing must go through the generated sys/spiffe helpers.
# Plain mentions in doc comments, protos, and registry metadata are fine.
assert_spiffe_soundness() {
  local output="$1"
  local hits
  hits="$(rg -n 'f["'\'']spiffe:|spiffe://%|spiffe://\{|spiffe://\$|spiffe:[^"'\''\x60]*["'\''\x60][[:space:]]*\+|\+[[:space:]]*["'\''\x60]spiffe:' "$output" \
    --glob '!**/sys/spiffe/**' \
    --glob '!**/chassis/spiffe/**' \
    --glob '!**/*.proto' \
    --glob '!**/*.json' \
    --glob '!**/*_test.go' \
    --glob '!**/test_*.py' \
    --glob '!**/*.test.ts' \
    --glob '!**/*Test.java' \
    --glob '!**/*.md' \
    || true)"
  if [[ -n "$hits" ]]; then
    printf '%s\n' "$hits" >&2
    die "raw spiffe:// formatting found outside sys/spiffe — use the generated spiffe helpers"
  fi

  # Formatting is only half the rule: hand-rolled PARSING (prefix comparison,
  # URI path splitting) is the other half, and the repo probe already owns those
  # patterns. Run that same rule set over the generated output rather than
  # keeping a second copy of the patterns here, so the two cannot drift.
  if ! (cd "$ROOT_DIR" && go run ./cmd/soundness -spiffe-scan "$output"); then
    die "hand-rolled SPIFFE parsing found in generated output — use the generated spiffe helpers"
  fi
}

dump_step_log() {
  local log="$1"
  if [[ -f "$log" ]]; then
    cat "$log" >&2
    return
  fi
  # The log is missing, which means the step never ran: bash could not create
  # the redirect target, failed the command before it started, and the `cat`
  # that used to sit here then died with "No such file or directory" — burying
  # the real cause (this is what killed the gate on 21 Aug). Name the actual
  # problem instead.
  local dir
  dir="$(dirname "$log")"
  echo "step failed before it could write $log — the command never ran" >&2
  if [[ ! -d "$dir" ]]; then
    echo "  cause: log directory does not exist: $dir" >&2
  elif [[ ! -w "$dir" ]]; then
    echo "  cause: log directory is not writable: $dir" >&2
  else
    echo "  log directory exists and is writable: $dir" >&2
    echo "  cause: the redirect failed for another reason (out of disk? see any bash redirection error above)" >&2
  fi
}

assert_clean_log() {
  local log="$1"
  if [[ ! -s "$log" ]]; then
    return
  fi
  if rg -n '(WARN|WARNING|warning:|npm warn|ERROR|panic:|fatal:|error TS[0-9]+|JsonWebKey)' "$log"; then
    die "warning/error output found in $log"
  fi
}

# Go fixture tests: each package's test binary may take go test's -timeout,
# twice the 10m default, since a fsync-heavy package on a loaded runner took all
# of 10m (#723). The `go test -json` events are kept in $json, and $log gets
# what plain `go test` would print (package lines, and the output of failed,
# unfinished and non-test events) so assert_clean_log reads no passing test's
# t.Log. The gate's log gets a timing line for each of the five slowest packages
# naming its slowest tests, so a package nearing the budget shows which tests
# used it.
GO_FIXTURE_TEST_TIMEOUT=20m

# The generated grpcserver keepalive test waits a real-time 140 s for the
# fourth keepalive ping and reads nothing fixture-specific: in every Go fixture
# it was 42 of the gate's 47 Go minutes (#841). The base fixture runs it and
# asserts that it passed; every later Go fixture skips it.
GO_KEEPALIVE_TEST='TestKeepaliveOverrideDoesNotGOAWAYGeneratedClient'
GO_KEEPALIVE_TEST_SKIP=false

run_go_fixture_tests() {
  local dir="$1"
  local log="$2"
  local json="${log%.log}.json"
  local status=0
  local skip=()
  [[ "$GO_KEEPALIVE_TEST_SKIP" == true ]] && skip=(-skip "^${GO_KEEPALIVE_TEST}\$")
  (cd "$dir" && go mod tidy && SPIFFE_VECTOR_FIXTURE="$ROOT_DIR/cross-test/fixtures/spiffe_vectors.json" go test -timeout "$GO_FIXTURE_TEST_TIMEOUT" "${skip[@]}" -json ./... >"$json") >"$log" 2>&1 || status=$?
  [[ -f "$json" ]] || return "$status"
  python3 -I - "$json" "$log" <<'GO_TEST_JSON_PY' || return 1
import json, sys

src, log = sys.argv[1], sys.argv[2]
out = []         # lines of the plain log, in order
held = {}        # (package, test) -> its output, until it passes or fails
elapsed = {}     # package -> its elapsed seconds
tests = {}       # package -> [(seconds, test)] for finished top-level tests
for raw in open(src, encoding="utf-8", errors="replace"):
    try:
        ev = json.loads(raw)
    except ValueError:
        out.append(raw)
        continue
    action, pkg, test = ev.get("Action"), ev.get("Package") or ev.get("ImportPath", ""), ev.get("Test")
    if action in ("build-output", "output") and not test:
        text = ev.get("Output", "")
        # A test still running when its binary died (a timeout's panic, a
        # crash) never gets a pass or fail: its output is the failure, shown
        # before the package's own result line.
        if text.startswith(("FAIL\t", "ok  \t")):
            for key in [k for k in held if k[0] == pkg]:
                out.extend(held.pop(key))
        out.append(text)
    elif action == "output":
        held.setdefault((pkg, test), []).append(ev.get("Output", ""))
    elif test and action in ("pass", "skip", "fail"):
        lines = held.pop((pkg, test), [])
        if action == "fail":
            out.extend(lines)
        if "/" not in test and "Elapsed" in ev:
            tests.setdefault(pkg, []).append((ev["Elapsed"], test))
    elif not test and action in ("pass", "fail", "skip") and "Elapsed" in ev:
        elapsed[pkg] = ev["Elapsed"]
for lines in held.values():
    out.extend(lines)
with open(log, "a", encoding="utf-8") as f:
    f.writelines(out)
for pkg in sorted(elapsed, key=elapsed.get, reverse=True)[:5]:
    slow = sorted(tests.get(pkg, []), reverse=True)[:3]
    names = ", ".join(f"{t} {s:.1f}s" for s, t in slow if s >= 0.1)
    print(f"    go test {elapsed[pkg]:7.1f}s {pkg}" + (f" (slowest: {names})" if names else ""))
GO_TEST_JSON_PY
  return "$status"
}

# The one Go fixture that runs the keepalive test must have run it: a rename or
# a template that stops emitting it would otherwise leave no fixture running it.
assert_go_keepalive_test_passed() {
  assert_go_test_passed "$1" "$GO_KEEPALIVE_TEST" "base Go fixture"
}

# assert_go_test_passed JSON TEST WHAT dies unless the `go test -json` events in
# JSON show TEST passed: a test file that was copied in but never ran is
# otherwise as quiet as one that passed.
assert_go_test_passed() {
  local json="$1"
  python3 -I - "$json" "$2" <<'GO_KEEPALIVE_PY' || die "$3: $2 did not run and pass (see $json)"
import json, sys

src, name = sys.argv[1], sys.argv[2]
for raw in open(src, encoding="utf-8", errors="replace"):
    try:
        ev = json.loads(raw)
    except ValueError:
        continue
    if ev.get("Test") == name and ev.get("Action") == "pass":
        sys.exit(0)
sys.exit(1)
GO_KEEPALIVE_PY
}

# assert_rust_test_passed LOG TEST WHAT dies unless the cargo test log LOG shows
# TEST passed, for the same reason.
assert_rust_test_passed() {
  grep -qxF "test $2 ... ok" "$1" || die "$3: $2 did not run and pass (see $1)"
}

# TypeScript generation is client-only, so it does not emit chassis/httpclient
# (typeScriptClientOnlyLibTemplate, pkg/internal/typescript/types/libs.go) and
# no build compiles those templates. Type-check them inside the built model,
# against its generated errors.ts, with its tsc and @types/node (tacplus#1292).
# They carry no template actions, so they are copied as they are.
run_typescript_latent_httpclient_check() {
  local output="$1"
  local log_dir="$2"
  local src="$ROOT_DIR/pkg/templates/typescript/chassis/httpclient"
  local dst="$output/chassis/httpclient"
  local log="$log_dir/tsc-latent-httpclient.log"
  local templates=("$src"/*.ts.tmpl)
  local template

  [[ -f "${templates[0]}" ]] || die "typescript: no chassis/httpclient templates under $src"
  [[ ! -e "$dst" ]] || die "typescript: $dst was generated; type-check it as generated output instead"
  local rc=0
  grep -l '{{' "${templates[@]}" >&2 || rc=$?
  [[ $rc -eq 1 ]] || die "typescript: the chassis/httpclient templates above carry template actions (or grep failed, rc=$rc); render them before the type-check"
  # The copies live only in this subshell: its own EXIT trap removes them
  # however it ends, and the script's traps are untouched. Errexit does not
  # apply inside it (it is on the left of ||), so each step is chained.
  # --listFiles: the check proves nothing unless the model's tsconfig takes the
  # copies in. Its lines are absolute paths; the diagnostics are the rest.
  (
    trap 'rm -rf "$dst"' EXIT
    mkdir -p "$dst" || exit 1
    for template in "${templates[@]}"; do
      cp "$template" "$dst/$(basename "$template" .tmpl)" || exit 1
    done
    cd "$output" && npx --no-install tsc -p tsconfig.json --noEmit --listFiles
  ) >"$log" 2>&1 || {
    dump_step_log "$log"
    return 1
  }
  for template in "${templates[@]}"; do
    grep -qF "/chassis/httpclient/$(basename "$template" .tmpl)" "$log" \
      || die "typescript: tsc did not compile $dst/$(basename "$template" .tmpl); the model's tsconfig no longer includes it"
  done
  grep -v '^/' "$log" >"$log.diagnostics" || true
  assert_clean_log "$log.diagnostics"
  echo "    typescript: chassis/httpclient templates type-check"
}

run_java_generated_self_tests() {
  local output="$1"
  local compile_dir="$2"
  local log_dir="$3"
  local classpath_log="$log_dir/java-generated-selftests-classpath.log"
  local classpath_file="$log_dir/java-generated-selftests.classpath"
  local test_log="$log_dir/java-generated-selftests.log"
  local java_env
  java_env="$(java_home_env)"

  if [[ -n "$java_env" ]]; then
    (cd "$compile_dir" && env "$java_env" mvn -q dependency:build-classpath -Dmdep.outputFile="$classpath_file") >"$classpath_log" 2>&1 || {
      dump_step_log "$classpath_log"
      return 1
    }
  else
    (cd "$compile_dir" && mvn -q dependency:build-classpath -Dmdep.outputFile="$classpath_file") >"$classpath_log" 2>&1 || {
      dump_step_log "$classpath_log"
      return 1
    }
  fi
  assert_clean_log "$classpath_log"

  local java_home=""
  if [[ -n "$java_env" ]]; then
    java_home="${java_env#JAVA_HOME=}"
  elif [[ -n "${JAVA_HOME:-}" ]]; then
    java_home="$JAVA_HOME"
  fi
  local java_cmd="java"
  if [[ -n "$java_home" && -x "$java_home/bin/java" ]]; then
    java_cmd="$java_home/bin/java"
  fi

  local deps_cp=""
  [[ -f "$classpath_file" ]] && deps_cp="$(cat "$classpath_file")"
  local cp="$compile_dir/target/classes"
  [[ -n "$deps_cp" ]] && cp="$cp:$deps_cp"

  : >"$test_log"
  local pattern source_file package_name class_name
  for pattern in '*/chassis/spiffe/SpiffeVectorsTest.java' '*/chassis/x509/ImmutableCertChainTest.java' '*/chassis/grpcserver/AuthorizerBehaviorTest.java' '*/chassis/grpcserver/HealthProbeTest.java' '*/chassis/collection/CollectionRuntimeTest.java' '*/chassis/approval/ApprovalCanonicalTest.java' '*/chassis/grpcconfig/ConfigDefaultsTest.java' '*/chassis/grpcconfig/RedactionInstalledTest.java' '*/chassis/logger/LogbackConfiguratorSecurityTest.java' '*/chassis/diskstore/DiskStoreTest.java' '*/chassis/diskstore/AppendLogTest.java' '*/chassis/backoff/BackoffTest.java' '*/chassis/service_im/IdentityManagerRejectionTest.java' '*/chassis/token/TokenProductTest.java' '*/chassis/configpush/ConfigPushReceiverTest.java' '*/chassis/configpush/ConfigPushPublisherTest.java' '*/chassis/configpush/ConfigPushFeedTest.java' '*/chassis/tenantdeletion/TenantDeletionRunnerTest.java'; do
    source_file="$(find "$output/src/main/java" -type f -path "$pattern" -print -quit)"
    [[ -n "$source_file" ]] || die "missing generated Java self-test source: $pattern"
    package_name="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$source_file")"
    [[ -n "$package_name" ]] || die "could not determine Java package for $source_file"
    class_name="$package_name.$(basename "$source_file" .java)"
    SPIFFE_VECTOR_FIXTURE="$ROOT_DIR/cross-test/fixtures/spiffe_vectors.json" "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$class_name" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
  done
  # The java sys walk copies ALL lib templates unconditionally, so
  # ServiceConnectionTest is emitted for every java build (go emits its
  # serviceconnection chassis unconditionally too, since 53955c71; the go leg
  # asserts that separately). Run its fail-closed/fail-fast self-test
  # (NEW-18/NEW-21). The `if` is defensive; in practice it is always present.
  local sc_test sc_class
  sc_test="$(find "$output/src/main/java" -type f -path '*/chassis/serviceconnection/ServiceConnectionTest.java' -print -quit)"
  if [[ -n "$sc_test" ]]; then
    sc_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$sc_test").$(basename "$sc_test" .java)"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$sc_class" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
  fi
  # The HTTP client's Retry-After self-test (issue #36), emitted beside
  # TypedClient.java for every java build, so it runs in every java build.
  local rh_test rh_class
  rh_test="$(find "$output/src/main/java" -type f -path '*/chassis/httpclient/TypedClientRetryAfterTest.java' -print -quit)"
  [[ -n "$rh_test" ]] || die "java: TypedClientRetryAfterTest not generated under $output"
  rh_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$rh_test").$(basename "$rh_test" .java)"
  "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$rh_class" >>"$test_log" 2>&1 || {
    dump_step_log "$test_log"
    return 1
  }
  grep -q '^TypedClientRetryAfterTest: all checks passed$' "$test_log" \
    || die "java: TypedClientRetryAfterTest did not report its checks passed"
  # Its per-request headers, status and body on errors, and mutation content
  # type self-test (#1292), emitted beside it the same way.
  local hh_test hh_class
  hh_test="$(find "$output/src/main/java" -type f -path '*/chassis/httpclient/TypedClientHeadersTest.java' -print -quit)"
  [[ -n "$hh_test" ]] || die "java: TypedClientHeadersTest not generated under $output"
  hh_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$hh_test").$(basename "$hh_test" .java)"
  "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$hh_class" >>"$test_log" 2>&1 || {
    dump_step_log "$test_log"
    return 1
  }
  grep -q '^TypedClientHeadersTest: all checks passed$' "$test_log" \
    || die "java: TypedClientHeadersTest did not report its checks passed"
  # Its trust self-test (#1300): it trusts exactly root_certs, never the JVM's
  # default trust store, emitted beside it the same way.
  local tt_test tt_class
  tt_test="$(find "$output/src/main/java" -type f -path '*/chassis/httpclient/TypedClientTrustTest.java' -print -quit)"
  [[ -n "$tt_test" ]] || die "java: TypedClientTrustTest not generated under $output"
  tt_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$tt_test").$(basename "$tt_test" .java)"
  "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$tt_class" >>"$test_log" 2>&1 || {
    dump_step_log "$test_log"
    return 1
  }
  grep -q '^TypedClientTrustTest: all checks passed$' "$test_log" \
    || die "java: TypedClientTrustTest did not report its checks passed"
  # The record-egress HOST fixture's record write surface self-test (#163),
  # copied in by install_record_write_guard_selftest, so it is present exactly
  # in that build.
  local rw_test rw_class
  rw_test="$(find "$output/src/main/java" -type f -path '*/chassis/grpcserver/RecordWriteGuardTest.java' -print -quit)"
  if [[ -n "$rw_test" ]]; then
    rw_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$rw_test").$(basename "$rw_test" .java)"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" \
      -Dtacplus.recordUpdateVectors="$(dirname "$rw_test")/record_update_vectors.json" -cp "$cp" "$rw_class" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
    grep -q '^RecordWriteGuardTest: all checks passed$' "$test_log" \
      || die "record-egress host fixture (java): RecordWriteGuardTest did not report its checks passed"
  fi
  # The tenant-record HOST fixture's route self-test (#207), copied in by
  # install_tenant_record_route_selftest, so it is present exactly in that build.
  local tr_test tr_class
  tr_test="$(find "$output/src/main/java" -type f -path '*/chassis/grpcserver/TenantRecordRouteTest.java' -print -quit)"
  if [[ -n "$tr_test" ]]; then
    tr_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$tr_test").$(basename "$tr_test" .java)"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$tr_class" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
    grep -q '^TenantRecordRouteTest: all checks passed$' "$test_log" \
      || die "tenant-record host fixture (java): TenantRecordRouteTest did not report its checks passed"
  fi
  # The tenant-record WRITER fixture's c2s reader self-test (#284), copied in by
  # install_tenant_record_c2s_selftest, so it is present exactly in that build.
  local trc_test trc_class
  trc_test="$(find "$output/src/main/java" -type f -path '*/s2sm/TenantRecordC2STest.java' -print -quit)"
  if [[ -n "$trc_test" ]]; then
    trc_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$trc_test").$(basename "$trc_test" .java)"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$trc_class" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
    grep -q '^TenantRecordC2STest: all checks passed$' "$test_log" \
      || die "tenant-record writer fixture (java): TenantRecordC2STest did not report its checks passed"
  fi
  # The tenant-route fixture's harbor client self-test (#258), copied in by
  # install_tenantroute_client_selftest, so it is present exactly in that build.
  local trcl_test trcl_class
  trcl_test="$(find "$output/src/main/java" -type f -path '*/s2sm/internal/grpc/clients/services/crew/TenantRouteClientTest.java' -print -quit)"
  if [[ -n "$trcl_test" ]]; then
    trcl_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$trcl_test").$(basename "$trcl_test" .java)"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$trcl_class" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
    grep -q '^TenantRouteClientTest: all checks passed$' "$test_log" \
      || die "tenant-route harbor fixture (java): TenantRouteClientTest did not report its checks passed"
  fi
  # The product-layer fixture's client self-tests (#475), copied in by
  # install_productlayer_client_selftest, so each is present exactly in its
  # side's build.
  local plcl_test plcl_class plcl_name
  while IFS= read -r plcl_test; do
    plcl_name="$(basename "$plcl_test" .java)"
    plcl_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$plcl_test").$plcl_name"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$plcl_class" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
    grep -q "^$plcl_name: all checks passed\$" "$test_log" \
      || die "product-layer fixture (java): $plcl_name did not report its checks passed"
  done < <(find "$output/src/main/java" -type f -path '*/s2sm/internal/grpc/clients/services/*/ProductLayer*ClientTest.java')
  # The generated MCP gate of a tenant-routed service (#170, #284): its session
  # tenant is the caller's tid claim, never a tid read off its namespace. Run
  # for the services whose carrier is routed (the tenant-route fixture's crew),
  # and for those with a tool binding (spec.caller_tid) (#475: the
  # product-layer fixture's hub), whose field is the caller's tid claim too.
  local mcp_test mcp_class
  while IFS= read -r mcp_test; do
    grep -qF -e 'sessionTenant(' -e 'RefusesACallerWithNoTid(' "$mcp_test" || continue
    mcp_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$mcp_test").$(basename "$mcp_test" .java)"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$mcp_class" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
    grep -q "^PASS $(basename "$mcp_test" .java)" "$test_log" \
      || die "java: the MCP gate $(basename "$mcp_test" .java) of a routed or caller_tid service did not report PASS"
  done < <(find "$output/src/main/java" -type f -name '*McpTest.java' | sort)
  # The record-egress fixture's user-and-listed-service self-test, copied in by
  # install_user_and_listed_service_selftest (which dies if it cannot), so it is
  # present exactly in that fixture's build.
  local uls_test uls_class
  uls_test="$(find "$output/src/main/java" -type f -path '*/chassis/grpcserver/UserAndListedServiceTest.java' -print -quit)"
  if [[ -n "$uls_test" ]]; then
    uls_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$uls_test").$(basename "$uls_test" .java)"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$uls_class" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
  fi
  # The WATCH runtime's per-delivery check self-test (#1303), copied in by
  # install_watch_deliverable_selftest, so it is present exactly in the
  # record-egress fixture's build.
  local wd_test wd_class
  wd_test="$(find "$output/src/main/java" -type f -path '*/chassis/grpcserver/WatchDeliverableTest.java' -print -quit)"
  if [[ -n "$wd_test" ]]; then
    wd_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$wd_test").$(basename "$wd_test" .java)"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$wd_class" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
    grep -q '^WatchDeliverableTest: all checks passed$' "$test_log" \
      || die "record-egress fixture (java): WatchDeliverableTest did not report its checks passed"
  fi
  # The tenant-slice owner's tenant-pinned read self-test (#130), copied in by
  # assert_tenantslice_owner_output, so it is present exactly in that build.
  local tp_test tp_class
  tp_test="$(find "$output/src/main/java" -type f -path '*/chassis/grpcserver/TenantPinnedReadTest.java' -print -quit)"
  if [[ -n "$tp_test" ]]; then
    tp_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$tp_test").$(basename "$tp_test" .java)"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$tp_class" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
    grep -q '^TenantPinnedReadTest: all checks passed$' "$test_log" \
      || die "tenant-slice owner (java): TenantPinnedReadTest did not report its checks passed"
  fi
  # The tenant-slice config owner's tenant-pinned read self-test (#135), copied
  # in by assert_tenantslice_config_owner_output, so it is present exactly in
  # that build.
  local tc_test tc_class
  tc_test="$(find "$output/src/main/java" -type f -path '*/chassis/grpcserver/TenantPinnedConfigReadTest.java' -print -quit)"
  if [[ -n "$tc_test" ]]; then
    tc_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$tc_test").$(basename "$tc_test" .java)"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$tc_class" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
    grep -q '^TenantPinnedConfigReadTest: all checks passed$' "$test_log" \
      || die "tenant-slice config owner (java): TenantPinnedConfigReadTest did not report its checks passed"
  fi
  # The owner-default fixture's self-test, copied in by
  # install_ownerdefault_selftest (which dies if it cannot), so it is present
  # exactly in that fixture's build.
  local od_test od_class
  od_test="$(find "$output/src/main/java" -type f -path '*/chassis/grpcserver/OwnerDefaultTest.java' -print -quit)"
  if [[ -n "$od_test" ]]; then
    od_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$od_test").$(basename "$od_test" .java)"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$od_class" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
    grep -q '^OwnerDefaultTest: all checks passed$' "$test_log" \
      || die "owner-default fixture (java): OwnerDefaultTest did not report its checks passed"
  fi
  # The well-known-type fixture's JSON self-test (tacplus#1060), copied in by
  # install_wkt_selftest (which dies if it cannot), so it is present exactly in
  # that fixture's build.
  local wk_test wk_class
  wk_test="$(find "$output/src/main/java" -type f -path '*/types/wkt/wktprobe/WellKnownJsonTest.java' -print -quit)"
  if [[ -n "$wk_test" ]]; then
    wk_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$wk_test").$(basename "$wk_test" .java)"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$wk_class" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
    grep -q '^WellKnownJsonTest: all checks passed$' "$test_log" \
      || die "well-known-type fixture (java): WellKnownJsonTest did not report its checks passed"
  fi
  # The generated startup-classifier self-test (NEW-21), emitted beside every
  # ServiceManager.java, so present exactly in the service fixtures' builds.
  local id_test id_class
  id_test="$(find "$output/src/main/java" -type f -name 'ServiceManagerIdentityErrorTest.java' -print -quit)"
  if [[ -n "$id_test" ]]; then
    id_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$id_test").$(basename "$id_test" .java)"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$id_class" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
    grep -q '^ServiceManagerIdentityErrorTest: all checks passed$' "$test_log" \
      || die "java: ServiceManagerIdentityErrorTest did not report its checks passed"
  fi
  # The public-roots hand-off self-test (#1300), emitted beside every
  # ServiceManager.java that installs the public roots.
  local pr_test pr_class sm_java
  pr_test="$(find "$output/src/main/java" -type f -name 'PublicRootsTest.java' -print -quit)"
  sm_java="$(grep -rlF --include='ServiceManager.java' 'PublicRoots.install(' "$output/src/main/java" || true)"
  if [[ -n "$sm_java" ]]; then
    [[ -n "$pr_test" ]] || die "java: PublicRootsTest not generated beside ServiceManager.java under $output"
    pr_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$pr_test").$(basename "$pr_test" .java)"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$pr_class" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
    grep -q '^PublicRootsTest: all checks passed$' "$test_log" \
      || die "java: PublicRootsTest did not report its checks passed"
  fi
  # The epoch-load fixture's self-test, copied in by assert_epochload_output, so
  # it is present exactly in that build.
  local el_test el_class
  el_test="$(find "$output/src/main/java" -type f -name 'EpochLoadTest.java' -print -quit)"
  if [[ -n "$el_test" ]]; then
    el_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$el_test").$(basename "$el_test" .java)"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$el_class" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
    grep -q '^EpochLoadTest: all checks passed$' "$test_log" \
      || die "epoch-load fixture (java): EpochLoadTest did not report its checks passed"
  fi
  # The main fixture's extraction self-test, copied in by
  # install_extraction_selftest, so it is present exactly in that build.
  local ex_test ex_class
  ex_test="$(find "$output/src/main/java" -type f -path '*/types/common2/user/ExtractionTest.java' -print -quit)"
  if [[ -n "$ex_test" ]]; then
    ex_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$ex_test").$(basename "$ex_test" .java)"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$ex_class" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
    grep -q '^ExtractionTest: all checks passed$' "$test_log" \
      || die "main fixture (java): ExtractionTest did not report its checks passed"
  fi
  # The main fixture's shared JSON decoding self-test (AP-21), copied in by
  # install_json_decode_selftest, so it is present exactly in that build.
  local jd_test jd_class
  jd_test="$(find "$output/src/main/java" -type f -path '*/types/common2/user/JsonDecodeTest.java' -print -quit)"
  if [[ -n "$jd_test" ]]; then
    jd_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$jd_test").$(basename "$jd_test" .java)"
    "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$jd_class" "$SELFTESTS_SRC/json_decode_cases.json" >>"$test_log" 2>&1 || {
      dump_step_log "$test_log"
      return 1
    }
    grep -q '^JsonDecodeTest: all checks passed$' "$test_log" \
      || die "main fixture (java): JsonDecodeTest did not report its checks passed"
  fi
  # The event-bus backpressure and accounting-sink fixtures' self-tests, copied in by
  # install_backpressure_selftests and install_accounting_sink_selftests, so they are
  # present exactly in those builds.
  local bp_name bp_test bp_class
  for bp_name in SubscribeBackpressureTest W2SBackpressureTest AccountingSinkSpoolTest AccountingSinkDurableTest AccountingOutcomeTest; do
    bp_test="$(find "$output/src/main/java" -type f -name "$bp_name.java" -print -quit)"
    if [[ -n "$bp_test" ]]; then
      bp_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$bp_test").$bp_name"
      "$java_cmd" --sun-misc-unsafe-memory-access=allow --enable-native-access=ALL-UNNAMED -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$cp" "$bp_class" >>"$test_log" 2>&1 || {
        dump_step_log "$test_log"
        return 1
      }
      grep -q "^$bp_name: all checks passed\$" "$test_log" \
        || die "fixture self-test (java): $bp_name did not report its checks passed"
    fi
  done
  assert_clean_log "$test_log"
}

# Issue #186: the generated chassis must not lock a crate with an open RustSec
# advisory on its key handling: `rsa` (RUSTSEC-2023-0071, Marvin, no fixed
# release) at all, nor the elliptic-curve 0.13 line, whose crypto-bigint 0.5 is
# RUSTSEC-2026-0387 (fixed in 0.7.6). Issue #215: nor block-buffer below
# 0.12.1 (GHSA-qwgh-2vcv-g2f7, the digest 0.10 line; a GitHub advisory with no
# RUSTSEC id, so cargo-audit would not report it). Issue #862: nor chrono 0.4
# (unmaintained, RUSTSEC-2026-0543), which prost-wkt-types and the token
# chassis brought, other than through rmcp, the MCP SDK of a service with MCP
# tools, which requires it (to its latest, 3.11) and names it in its API.
# Checked on the lockfile, so it needs neither cargo-audit nor the advisory
# database.
assert_rust_lock_advisory_free() {
  local lock="$1"
  [[ -f "$lock" ]] || die "missing generated Rust Cargo.lock: $lock"
  python3 -I - "$lock" <<'PY' || die "generated Rust workspace locks an advised crate: $lock"
import re, sys

def version(v):
    return tuple(int(p) for p in re.match(r"(\d+)\.(\d+)\.(\d+)", v).groups())

lock = open(sys.argv[1]).read()
# The packages whose dependencies name chrono.
chrono_dependents = set()
for block in lock.split("[[package]]"):
    pkg = re.search(r'^name = "([^"]+)"', block, re.M)
    deps = re.search(r'^dependencies = \[(.*?)\]', block, re.M | re.S)
    if pkg and deps and re.search(r'"chrono[ "]', deps.group(1)):
        chrono_dependents.add(pkg.group(1))
# rmcp requires chrono, and enables schemars' chrono04.
chrono_via = chrono_dependents - {"rmcp", "schemars"}

bad = []
for name, ver in re.findall(r'\[\[package\]\]\nname = "([^"]+)"\nversion = "([^"]+)"', lock):
    if name == "chrono":
        if chrono_via or "rmcp" not in chrono_dependents:
            via = ", ".join(sorted(chrono_via or chrono_dependents)) or "nothing"
            bad.append(f"chrono {ver} through {via} (unmaintained, RUSTSEC-2026-0543)")
    elif name == "rsa":
        bad.append(f"rsa {ver} (RUSTSEC-2023-0071)")
    elif name == "crypto-bigint" and version(ver) < (0, 7, 6):
        bad.append(f"crypto-bigint {ver} (RUSTSEC-2026-0387)")
    # Issue #308: rustls's old PEM-file crate is unmaintained with no fix; the
    # chassis parses PEM with rustls-pki-types. Its name is split so a grep of
    # the tree for it finds nothing.
    elif name == "rustls" "-pemfile":
        bad.append(f"{name} {ver} (unmaintained, RUSTSEC-2025-0134)")
    elif name == "elliptic-curve" and version(ver) < (0, 14, 0):
        bad.append(f"elliptic-curve {ver} (crypto-bigint 0.5, RUSTSEC-2026-0387)")
    elif name == "block-buffer" and version(ver) < (0, 12, 1):
        bad.append(f"block-buffer {ver} (GHSA-qwgh-2vcv-g2f7)")
    elif name == "backoff":
        bad.append(f"backoff {ver} (unmaintained, RUSTSEC-2025-0012)")
    elif name == "instant":
        bad.append(f"instant {ver} (unmaintained, RUSTSEC-2024-0384)")
    # Issue #320: serde_yaml is deprecated and locks unsafe-libyaml, unmaintained
    # with no fixed release; the chassis and model read YAML with serde-saphyr.
    elif name == "unsafe-libyaml":
        bad.append(f"unsafe-libyaml {ver} (RUSTSEC-2024-0449)")
    elif name == "serde_yaml":
        bad.append(f"serde_yaml {ver} (deprecated, locks unsafe-libyaml, RUSTSEC-2024-0449)")
for b in bad:
    print(f"advised crate in the generated lock: {b}", file=sys.stderr)
sys.exit(1 if bad else 0)
PY
}

# The packages run_rust_spiffe_self_tests tests, as cargo -p arguments: the
# generated root package (its unit tests and the self-tests the fixtures install
# in its tests/) and the chassis crates whose tests no other gate runs:
#   key, jwk, token  #186: every key family generated, signed, verified, converted
#   spiffe           the shared SPIFFE vectors (SPIFFE_VECTOR_FIXTURE)
#   httpclient       #36: GET retries, Retry-After against a live local server
#   wkt              #862: the well-known types' proto3 JSON, without chrono
#   service_im       #862: the SigV4 civil date, without chrono; auth recovery
#   x509             SEC-1: verify_service_name, the SPIFFE identity pin
#   servicemanager   SEC-1: SpiffeServerCertVerifier fail-loud, build_root_store
#   grpcconfig       SEC-2: load_config installs the logger; config defaults
#   grpcserver       PC-W-1: the Authorizer's decisions over real Ed25519 JWTs
#   collection       PC-C-2: the page-token codec's cross-language vectors
#   approval         requires_device: the canonicalization vector Go and Java pin
#   diskstore        PC-L-7: compress, path, snapshot, redolog, schedule
#   logger           credential redaction (unit tests only: see below)
#   am               #34: the accounting sink's spool, where the fixture installs it
#   configpush       #927: the owner's receiver of a pushed tenant slice
#   tenantdeletion   #475: a product custodian's OnTenantDeleted runner
rust_self_test_packages() {
  local output="$1" crate root
  root="$(sed -n '/^\[package\]/,/^\[/s/^name *= *"\([^"]*\)".*/\1/p' "$output/Cargo.toml" | head -1)"
  [[ -z "$root" ]] || echo "-p $root"
  for crate in key jwk token spiffe httpclient x509 servicemanager grpcconfig grpcserver collection approval diskstore logger configpush tenantdeletion; do
    [[ -f "$output/chassis/$crate/Cargo.toml" ]] || die "missing generated Rust $crate crate"
    echo "-p $crate"
  done
  # wkt and service_im, where generated: the types crate depends on wkt by
  # path, so a workspace that builds has it.
  for crate in wkt service_im; do
    [[ ! -f "$output/chassis/$crate/Cargo.toml" ]] || echo "-p $crate"
  done
  [[ ! -f "$output/chassis/am/tests/accounting_sink_spool.rs" ]] || echo "-p am"
}

# rust_self_test_calls PACKAGES sets the caller's test_call and doc_call to
# the cargo calls that test PACKAGES (-p NAME lines): an empty array where they
# select nothing.
rust_self_test_calls() {
  local doc_packages
  test_call=()
  doc_call=()
  # shellcheck disable=SC2206 # $1 is -p NAME pairs
  [[ -z "$1" ]] || test_call=(env SPIFFE_VECTOR_FIXTURE="$ROOT_DIR/cross-test/fixtures/spiffe_vectors.json" \
    cargo test --no-fail-fast $1 --lib --bins --tests)
  # The doc tests. Not the logger crate's: six of its doc examples do not
  # compile, because they import a bare `types` crate that has never existed
  # (the real dependency is <crate-base>_types). They have been broken since
  # they were written and were invisible while no gate ran this crate. Fixing
  # them is separate work; this gate deliberately does not pretend to cover them.
  doc_packages="$(grep -vx -- '-p logger' <<<"$1" || true)"
  # shellcheck disable=SC2206 # $doc_packages is -p NAME pairs
  [[ -z "$doc_packages" ]] || doc_call=(cargo test $doc_packages --doc)
}

run_rust_spiffe_self_tests() {
  local output="$1"
  local log_dir="$2"
  local packages run_packages="" reused package
  local -a test_call doc_call
  packages="$(rust_self_test_packages "$output")"
  [[ -n "$packages" ]] || return 1

  # A chassis crate whose rendered source, dependency tree and calls are the
  # same as in a fixture where its tests passed in this gate is not tested
  # again: identical source, toolchain and flags give the identical test
  # (#843). It gets a cargo check instead, and the gate log names the hash it
  # reused. The root package, the fixture's own, always runs.
  rust_self_test_calls "$packages"
  rust_selftest_reused "$output" "$log_dir/rust-selftest-hash.log" "${test_call[@]}" ::: "${doc_call[@]}"
  reused=""
  while read -r package; do
    if [[ -f "$output/chassis/${package#-p }/Cargo.toml" ]] && grep -qxF -- "$package" <<<"$RUST_SELFTEST_REUSED"; then
      reused+="$package"$'\n'
    else
      run_packages+="$package"$'\n'
    fi
  done <<<"$packages"
  rust_self_test_calls "$run_packages"

  # One cargo call for every crate's unit and integration tests. A cargo test
  # of each crate on its own resolved the dependencies' features for that crate
  # alone, so each compiled the generated types crate again: a minute each,
  # thirteen times a fixture, most of current-generation's time (tacplus#812).
  # --no-fail-fast so one crate's failures do not hide the next one's.
  local start=$SECONDS
  if [[ ${#test_call[@]} -gt 0 ]]; then
    (cd "$output" && "${test_call[@]}") >"$log_dir/rust-test.log" 2>&1 || {
        dump_step_log "$log_dir/rust-test.log"
        return 1
      }
    assert_clean_log "$log_dir/rust-test.log"
    echo "    rust: cargo test in $((SECONDS - start))s"
  fi

  # The doc tests, built against what the call above built.
  start=$SECONDS
  if [[ ${#doc_call[@]} -gt 0 ]]; then
    (cd "$output" && "${doc_call[@]}") >"$log_dir/rust-doc-test.log" 2>&1 || {
        dump_step_log "$log_dir/rust-doc-test.log"
        return 1
      }
    assert_clean_log "$log_dir/rust-doc-test.log"
    echo "    rust: doc tests in $((SECONDS - start))s"
  fi

  if [[ -n "$reused" ]]; then
    # shellcheck disable=SC2086 # $reused is -p NAME pairs
    (cd "$output" && cargo check $reused --lib --bins --tests) >"$log_dir/rust-check-reused.log" 2>&1 || {
        dump_step_log "$log_dir/rust-check-reused.log"
        return 1
      }
    assert_clean_log "$log_dir/rust-check-reused.log"
  fi
  [[ ${#test_call[@]} -eq 0 ]] \
    || rust_selftest_record "$output" "$log_dir/rust-selftest-hash.log" "${test_call[@]}" ::: "${doc_call[@]}"

  # NEW-21: the model crate's own unit tests include the generated
  # ServiceManager's startup error classifier (identity_error_tests). Nothing ran
  # them before (cargo check only), so the run must also prove they are there.
  # Only a service build has a ServiceManager (the main fixture is not one).
  if [[ -f "$output/s2sm/mod.rs" ]] && grep -qF 'fn is_permanent_identity_init_error' "$output/s2sm/mod.rs"; then
    grep -qF 'identity_error_tests::missing_token_minter_is_permanent ... ok' "$log_dir/rust-test.log" \
      || die "NEW-21: the generated ServiceManager's identity_error_tests did not run (log: $log_dir/rust-test.log)"
    # #284: a routed c2s reader's and a routed MCP session's tenant self-tests
    # are generated beside them; when they are, they must have run.
    if grep -rqF --include='record_c2s.rs' 'mod record_c2s_tenant_tests' "$output/s2sm"; then
      grep -qF 'record_c2s_tenant_tests::a_tid_shaped_namespace_never_names_the_tenant ... ok' "$log_dir/rust-test.log" \
        || die "#284: the generated c2s reader's tenant self-tests did not run (log: $log_dir/rust-test.log)"
    fi
    if grep -rqF --include='*.rs' 'fn the_mcp_session_tenant_is_the_tid_claim_not_a_tid_shaped_namespace' "$output/s2sm"; then
      grep -qF '_mcp_tests::the_mcp_session_tenant_is_the_tid_claim_not_a_tid_shaped_namespace ... ok' "$log_dir/rust-test.log" \
        || die "#284: the generated MCP session tenant self-tests did not run (log: $log_dir/rust-test.log)"
    fi
  fi
  # The tenant-route fixture's harbor client self-test (#258), copied in by
  # install_tenantroute_client_selftest: the call above runs it as one of the
  # root package's --tests, so when it is there it must have run.
  if [[ -f "$output/tests/tenant_route_client_test.rs" ]]; then
    grep -qF 'test a_tenants_service_never_routes_to_another_tenant ... ok' "$log_dir/rust-test.log" \
      || die "#258: the tenant-route client self-test did not run (log: $log_dir/rust-test.log)"
  fi
  # The product-layer fixture's client self-tests (#475), copied in by
  # install_productlayer_client_selftest: when one is there it must have run.
  if [[ -f "$output/tests/product_layer_billing_client_test.rs" ]]; then
    grep -qF 'test a_product_never_calls_another_product_or_is_called_by_the_platform ... ok' "$log_dir/rust-test.log" \
      || die "#475: the product-layer billing client self-test did not run (log: $log_dir/rust-test.log)"
  fi
  # #475: a tool binding (spec.caller_tid) generates its no-tid refusal
  # self-test beside the MCP gate; when it does, it must have run.
  if grep -rqF --include='*.rs' '_refuses_a_caller_with_no_tid_claim()' "$output/s2sm"; then
    grep -qE '_refuses_a_caller_with_no_tid_claim \.\.\. ok' "$log_dir/rust-test.log" \
      || die "#475: the generated MCP caller_tid self-tests did not run (log: $log_dir/rust-test.log)"
  fi
  if [[ -f "$output/tests/product_layer_hub_client_test.rs" ]]; then
    grep -qF 'test a_product_never_calls_a_tenant ... ok' "$log_dir/rust-test.log" \
      || die "#475: the product-layer hub client self-test did not run (log: $log_dir/rust-test.log)"
  fi
}

# assert_public_roots_installer: the typed HTTP client takes its service branch
# (public roots from the ServiceManager's hand-off) exactly when the build has a
# ServiceManager that installs them (#1300). A service branch without one would
# fail every pub_default_certs client with "not initialised", and still compile
# in Go and Rust; the template data's IsService and the ServiceManager's
# emission come from one predicate, and this holds them together in every
# fixture.
# public_roots_target OUTPUT LANGUAGE sets the caller's branch and installer
# to yes or no: whether the typed HTTP client takes its service branch, and
# whether a ServiceManager installs the public roots.
public_roots_target() {
  local output="$1" language="$2"
  branch=no
  installer=no
  case "$language" in
    go)
      grep -rqF --include='client.go' '/internal/pubroots"' "$output" && branch=yes
      grep -rqF --include='*.go' --exclude='*_test.go' 'pubroots.Install(' "$output" && installer=yes
      ;;
    java)
      grep -rqE --include='TypedClient.java' '^import .*\.PublicRoots;' "$output" && branch=yes
      grep -rqF --include='ServiceManager.java' 'PublicRoots.install(' "$output" && installer=yes
      ;;
    rust)
      grep -rqF --include='lib.rs' 'pub mod pub_roots' "$output" && branch=yes
      grep -rqF --include='*.rs' --exclude-dir=httpclient 'install_by_service_manager(' "$output" && installer=yes
      ;;
  esac
  return 0
}

assert_public_roots_installer() {
  local output="$1" language="$2" branch installer
  case "$language" in go|java|rust) ;; *) return 0 ;; esac
  public_roots_target "$output" "$language"
  # Go's ServiceManager parses the set before it installs it, so a malformed
  # set fails the boot (Java and Rust parse inside the install itself).
  # The check holds every file that installs: the validation's error is
  # returned, and the validation comes before the install.
  if [[ "$language" == go && "$installer" == yes ]]; then
    local sm
    while IFS= read -r sm; do
      awk '
        /if err := httpclient\.ValidatePublicRoots\(cfg\.GetPublicRootCerts\(\)\); err != nil \{/ { validated = 1 }
        /pubroots\.Install\(/ { if (!validated) exit 1; installed = 1 }
        END { if (!installed) exit 1 }
      ' "$sm" || die "go: $sm installs public roots without parsing them first and failing the boot on an error (#1300)"
    done < <(grep -rlF --include='*.go' --exclude='*_test.go' 'pubroots.Install(' "$output")
  fi
  [[ "$branch" == "$installer" ]] \
    || die "$language: the typed HTTP client's service branch is $branch but a ServiceManager installing public roots is $installer under $output (#1300)"
}

# assert_service_target OUTPUT LANGUAGE: a fleet service's build (a ServiceManager
# with a TLS gRPC surface or state, not a c2d daemon) is a service target: its
# typed HTTP client takes the service branch and its ServiceManager installs
# the public roots (#1300). assert_public_roots_installer only holds the two
# together; this catches a classification that makes a fleet service a client
# target, whose pub_default_certs would then read the OS trust store.
assert_service_target() {
  local output="$1" language="$2" branch installer
  case "$language" in go|java|rust) ;; *) return 0 ;; esac
  public_roots_target "$output" "$language"
  [[ "$branch" == yes && "$installer" == yes ]] \
    || die "$language: a fleet service built as a client target (typed HTTP client service branch $branch, public-roots installer $installer) under $output (#1300)"
}

compile_current_output() {
  local output="$1"
  local language="$2"
  local base="${3:-$1}"
  local go_module="${4:-}"
  local log_dir
  log_dir="$(dirname "$base")"
  assert_public_roots_installer "$output" "$language"

  case "$language" in
    go)
      # NEW-22: 53955c71 made the go lib walk unconditional, so the
      # serviceconnection chassis is emitted for every go build. Nothing
      # asserted its PRESENCE — its absence still compiles, so a revert of that
      # change was silent. Java has the equivalent assert (ServiceConnectionTest
      # in run_java_generated_self_tests).
      local go_sc
      go_sc="$(find "$output" -type f -path '*/chassis/serviceconnection/serviceconnection.go' -print -quit)"
      [[ -n "$go_sc" ]] || die "missing generated Go serviceconnection chassis: chassis/serviceconnection/serviceconnection.go"

      write_go_compile_mod "$log_dir/go.mod" "$go_module"
      run_go_fixture_tests "$log_dir" "$log_dir/go-test.log" || {
        dump_step_log "$log_dir/go-test.log"
        return 1
      }
      assert_clean_log "$log_dir/go-test.log"
      ;;
    java)
      command -v mvn >/dev/null || die "mvn is required to compile generated Java output"
      local compile_dir="$log_dir/java-compile"
      rm -rf "$compile_dir"
      mkdir -p "$compile_dir"
      write_java_compile_pom "$compile_dir/pom.xml" "$output"
      if [[ -n "$(find "$output/src/main/java" -type f -name GcsArchiveSink.java -print -quit)" ]]; then
        add_java_gcs_archive_dependency "$compile_dir/pom.xml"
      fi
      local java_env
      java_env="$(java_home_env)"
      if [[ -n "$java_env" ]]; then
        (cd "$compile_dir" && env "$java_env" mvn -q -DskipTests compile) >"$log_dir/maven-compile.log" 2>&1 || {
          dump_step_log "$log_dir/maven-compile.log"
          return 1
        }
      else
        (cd "$compile_dir" && mvn -q -DskipTests compile) >"$log_dir/maven-compile.log" 2>&1 || {
          dump_step_log "$log_dir/maven-compile.log"
          return 1
        }
      fi
      assert_clean_log "$log_dir/maven-compile.log"
      run_java_generated_self_tests "$output" "$compile_dir" "$log_dir"
      ;;
    python)
      if [[ -n "$PYTHON_BIN" ]]; then
        "$PYTHON_BIN" -m compileall -q "$base" >"$log_dir/python-compileall.log" 2>&1 || {
          dump_step_log "$log_dir/python-compileall.log"
          return 1
        }
      else
        python3 -m compileall -q "$base" >"$log_dir/python-compileall.log" 2>&1 || {
          dump_step_log "$log_dir/python-compileall.log"
          return 1
        }
      fi
      assert_clean_log "$log_dir/python-compileall.log"
      ;;
    rust)
      if [[ -f "$output/Cargo.toml" ]]; then
        # Each Rust step's time in the shard's log: what a shard spends, to
        # tune the gate from (tacplus#979).
        local start=$SECONDS
        (cd "$output" && CARGO_TARGET_DIR="$CROSS_TEST_CARGO_TARGET" cargo check) >"$log_dir/cargo-check.log" 2>&1 || {
          dump_step_log "$log_dir/cargo-check.log"
          return 1
        }
        assert_clean_log "$log_dir/cargo-check.log"
        echo "    rust: cargo check in $((SECONDS - start))s"
        assert_rust_lock_advisory_free "$output/Cargo.lock"
        run_rust_spiffe_self_tests "$output" "$log_dir"
      fi
      ;;
    typescript)
      if [[ -f "$output/package.json" ]]; then
        # Only the compile is held to a clean log: npm install warns about the
        # registry's packages (an install script not yet allowed), not the
        # generated code.
        (cd "$output" && npm install) >"$log_dir/npm-install.log" 2>&1 || {
          dump_step_log "$log_dir/npm-install.log"
          return 1
        }
        (cd "$output" && npm run build) >"$log_dir/npm-build.log" 2>&1 || {
          dump_step_log "$log_dir/npm-build.log"
          return 1
        }
        assert_clean_log "$log_dir/npm-build.log"
        run_typescript_latent_httpclient_check "$output" "$log_dir" || return 1
      fi
      ;;
  esac
}

# Once a fixture passed, remove what building it left on disk (tacplus#282):
# its crates in the shared cargo directory, then the fixture directory with its
# Go module and Maven tree. Kept whole under --keep. A failing fixture dies
# before it gets here, so its tree stays for diagnosis. keep_sources keeps the
# generated sources a later check reads (the cross-language parity checks read
# the main fixtures) and drops only the Maven build output.
prune_fixture() {
  local dir="$1"
  local output="$2"
  local keep_sources="${3:-}"
  [[ "$KEEP" == true ]] && return 0
  prune_cargo_workspace "$output"
  if [[ -n "$keep_sources" ]]; then
    rm -rf "$dir/java-compile/target"
  else
    echo "    Removed $(du -sh "$dir" | cut -f1) fixture tree $(basename "$dir")"
    rm -rf "$dir"
  fi
}

resolve_output_root() {
  local base="$1"

  if [[ -f "$base/registry.json" ]]; then
    printf '%s\n' "$base"
    return
  fi

  local found=()
  while IFS= read -r registry; do
    found+=("$(dirname "$registry")")
  done < <(find "$base" -maxdepth 3 -type f -name registry.json | sort)

  if [[ ${#found[@]} -ne 1 ]]; then
    find "$base" -maxdepth 3 -type f -name registry.json | sed 's/^/registry candidate: /' >&2
    die "could not determine generated project root under $base"
  fi
  printf '%s\n' "${found[0]}"
}

assert_current_output() {
	local output="$1"
	local language="$2"
  local base="${3:-$1}"
  local proto_root="$output/proto"

  if [[ ! -f "$proto_root/sys/spec.proto" && -f "$base/proto/sys/spec.proto" ]]; then
    proto_root="$base/proto"
  fi

  [[ -f "$output/registry.json" ]] || die "missing registry.json in $output"
  [[ -f "$proto_root/sys/spec.proto" ]] || die "missing embedded sys/spec.proto in $proto_root"
  [[ -f "$proto_root/services2/inventory.proto" ]] || die "missing migrated inventory proto in $proto_root"
  [[ -f "$proto_root/services2/analytics.proto" ]] || die "missing migrated analytics proto in $proto_root"

  case "$language" in
    go)
      [[ -f "$output/types/services2/inventory/inventory.pb.go" ]] || die "missing Go inventory protobuf output"
      [[ -f "$output/types/services2/analytics/analytics.pb.go" ]] || die "missing Go analytics protobuf output"
      ;;
    java)
      find "$output" -type f -name '*Inventory*.java' -print -quit | grep -q . || die "missing Java inventory output"
      find "$output" -type f -name '*Analytics*.java' -print -quit | grep -q . || die "missing Java analytics output"
      ;;
    python)
      find "$output" -type f -name 'inventory_pb2.py' -print -quit | grep -q . || die "missing Python inventory output"
      find "$output" -type f -name 'analytics_pb2.py' -print -quit | grep -q . || die "missing Python analytics output"
      ;;
    rust)
      find "$output" -type f -name 'inventory.rs' -print -quit | grep -q . || die "missing Rust inventory output"
      find "$output" -type f -name 'analytics.rs' -print -quit | grep -q . || die "missing Rust analytics output"
      # The indenter once carried depth across helpers until helpers.rs held
      # gigabytes of leading spaces (issue #11). No generated line may carry more
      # than 200 of them.
      deep="$(find "$output" -type f -name '*.rs' -exec awk 'match($0, /[^ ]/) > 201 { print FILENAME ":" FNR; exit }' {} +)"
      [[ -z "$deep" ]] || die "Rust output carries more than 200 leading spaces at: $deep"
      ;;
    typescript)
      find "$output" -type f -name 'inventory_pb.ts' -print -quit | grep -q . || die "missing TypeScript inventory output"
      find "$output" -type f -name 'analytics_pb.ts' -print -quit | grep -q . || die "missing TypeScript analytics output"
      ;;
  esac

  assert_no_legacy_fixture_output "$output"
}

# assert_c2sonly_output checks that the C2S-only fixture binds its identity to
# the sys minting contract. Since minter.Minter moved into sys/ it is in every
# run, and a C2S-only service still reports instance health to the state host,
# so it needs an S2S identity like any other service: the NO-token-exchanger
# chassis variants are no longer selected by any proto set. What this fixture
# still guards is that the exchanger variant generates and compiles for a server
# surface with no S2S rpc of its own.
assert_c2sonly_output() {
  local output="$1"
  local language="$2"

  case "$language" in
    go)
      local im="$output/chassis/service_im/service_im.go"
      [[ -f "$im" ]] || die "c2s-only fixture: chassis/service_im/service_im.go not found under $output"
      grep -q '/types/sys/minter"' "$im" \
        || die "c2s-only fixture: $im does not exchange through the sys minter.Minter; a C2S-only service reporting health to the state host has no S2S identity"
      ;;
  esac

  assert_no_legacy_fixture_output "$output"
}

# assert_healthonly_output checks fixture-specific invariants for the health-only
# proto source (HasTlsGrpc=false, HasC2DGrpc=false, HasAutoTls=true).
# For Rust, this verifies that the health-only branch was actually emitted —
# the whole point of the fixture is to guarantee the else-branch in
# service_manager.rs.tmpl is compiled and not just silently skipped.
assert_healthonly_output() {
  local output="$1"
  local language="$2"

  case "$language" in
    rust)
      # The service manager is emitted as s2sm/mod.rs (GetSmPrefix() == "s2sm").
      local sm="$output/s2sm/mod.rs"
      [[ -f "$sm" ]] || die "health-only fixture: s2sm/mod.rs not found under $output"
      grep -q 'health-only gRPC server listening' "$sm" \
        || die "health-only fixture: 'health-only gRPC server listening' not found in $sm (wrong template branch?)"
      ;;
  esac

  assert_no_legacy_fixture_output "$output"
}

# assert_zerorpc_output checks the zero-rpc fixture took the client-only branch
# (no listener) with its auto-TLS items still declared, the shape whose absence
# broke the s2sm build.
assert_zerorpc_output() {
  local output="$1"
  local language="$2"

  case "$language" in
    rust)
      local sm="$output/s2sm/mod.rs"
      [[ -f "$sm" ]] || die "zero-rpc fixture: s2sm/mod.rs not found under $output"
      grep -q 'Client-only (zero rpc) host' "$sm" \
        || die "zero-rpc fixture: 'Client-only (zero rpc) host' not found in $sm (wrong template branch?)"
      if grep -q 'health-only gRPC server listening' "$sm"; then
        die "zero-rpc fixture: an s2s-client zero-rpc build must not bind the health-only listener ($sm)"
      fi
      grep -rq 'fn reloading_tls_incoming' "$output/s2sm" \
        || die "zero-rpc fixture: reloading_tls_incoming is not declared under $output/s2sm"
      grep -rq 'tls_server_certified_key' "$output/s2sm" \
        || die "zero-rpc fixture: tls_server_certified_key is not declared under $output/s2sm"
      ;;
  esac

  assert_no_legacy_fixture_output "$output"
}

# assert_singleton_fetch_defaults_before_validate reads the ONE generated
# singleton Fetch in the requires-device fixture and pins the order of the two
# calls inside it: apply this type's generated defaults, THEN validate. The
# reverse order is what crash-looped scottyagent (Rust) and stratum-2 (Java) on
# 2026-09-23 — a singleton field the seeded state omits because it carries a
# (spec.default_*) arrived zero and failed its own (spec.assert_*), and startup
# burned the whole config_fetch_timeout on a value that should have passed
# (fixed in 526feb6f / bba83f49). The ordering lives in five independent
# per-language templates, so a revert in one language is invisible to the others
# and to any single-language behavioural test; this is the leg that sees it.
#
# $1 file  $2 awk range start regex  $3 awk range end regex  $4 defaults regex  $5 validate regex
assert_singleton_fetch_defaults_before_validate() {
  local file="$1" start_re="$2" end_re="$3" defaults_re="$4" validate_re="$5"
  local body defaults_line validate_line

  body="$(awk "/$start_re/,/$end_re/" "$file")"
  [[ -n "$body" ]] || die "singleton fetch: could not locate the Fetch body in $file (start: $start_re)"

  defaults_line="$(printf '%s\n' "$body" | grep -nE "$defaults_re" | head -1 | cut -d: -f1)"
  validate_line="$(printf '%s\n' "$body" | grep -nE "$validate_re" | head -1 | cut -d: -f1)"

  [[ -n "$defaults_line" ]] \
    || die "singleton fetch: $file does not apply generated defaults in Fetch — this is the exact 2026-09-23 startup crash (526feb6f/bba83f49)"
  [[ -n "$validate_line" ]] \
    || die "singleton fetch: $file does not validate the fetched value in Fetch — defaults must not replace validation"
  [[ "$defaults_line" -lt "$validate_line" ]] \
    || die "singleton fetch: $file validates BEFORE applying defaults (defaults at body line $defaults_line, validate at $validate_line) — reverts 526feb6f/bba83f49"
}

# assert_requiresdevice_singleton_state checks that VaultSettings.lock_settings —
# the only plain (non-repeated, non-topic) singleton boundary anywhere in
# cross-test/ — actually generated its state-singleton Fetch, and generated it
# with defaults applied before validation. Until this fixture carried the field,
# no generate-and-compile gate in the tree emitted a singleton Fetch at all, so
# the whole boundary kind was covered only by template render tests.
assert_requiresdevice_singleton_state() {
  local output="$1"
  local language="$2"
  local state=""

  case "$language" in
    go)
      state="$(find "$output" -type f -path '*/state/services/vault_settings/state.go' -print -quit)"
      ;;
    java)
      state="$(find "$output" -type f -path '*/state/services/*/vaultsettings/StateClient.java' -print -quit)"
      ;;
    rust)
      state="$(find "$output" -type f -path '*/state/services/vault_settings/state.rs' -print -quit)"
      ;;
    *)
      die "requires-device singleton state: unsupported language: $language"
      ;;
  esac

  [[ -n "$state" ]] \
    || die "requires-device fixture ($language): generated VaultSettings state client not found under $output"

  case "$language" in
    go)
      grep -q 'func (w \*LockSettingsWrapper) Fetch(' "$state" \
        || die "requires-device fixture (go): the lock_settings singleton generated no Fetch in $state"
      # Fetch is FetchTraced with no trace (#327): the retry loop lives there.
      assert_singleton_fetch_defaults_before_validate "$state" \
        'func \(w \*LockSettingsWrapper\) FetchTraced\(' '^}' \
        'LockSettingsDefaults\(value\)' 'ValidateLockSettings\(value\)'
      ;;
    rust)
      grep -q 'pub async fn fetch(&self) -> Result<LockSettings' "$state" \
        || die "requires-device fixture (rust): the lock_settings singleton generated no fetch in $state"
      # fetch is fetch_traced with no trace (#327): the retry loop lives there.
      assert_singleton_fetch_defaults_before_validate "$state" \
        'pub async fn fetch_traced\(&self, trace_id: &str\) -> Result<LockSettings' '^    \}' \
        'lock_settings_defaults\(&mut value\)' 'value\.validate\(\)'
      ;;
    java)
      grep -q 'LockSettings fetchLockSettings()' "$state" \
        || die "requires-device fixture (java): the lock_settings singleton generated no fetch in $state"
      assert_singleton_fetch_defaults_before_validate "$state" \
        'public .*LockSettings fetchLockSettings\(String traceId\)' '^    \}' \
        'lockSettingsDefaults\(' 'validateLockSettings\('
      ;;
  esac
}

# install_go_state_singleton_selftest drops the fixture's hand-written Go
# self-test into the generated VaultSettings state package. It has to live IN
# that package: Fetch's retry loop, its defaults call and the stub it calls are
# all package-internal, and nothing outside can reach them. `go test ./...` in
# compile_current_output then runs it as part of the gate.
install_go_state_singleton_selftest() {
  local output="$1"
  local src="$SELFTESTS_SRC/go/requiresdevice_state_singleton_fetch_test.go"
  local pkg_dir

  [[ -f "$src" ]] || die "missing requires-device Go state-singleton self-test: $src"
  pkg_dir="$(dirname "$(find "$output" -type f -path '*/state/services/vault_settings/state.go' -print -quit)")"
  [[ -d "$pkg_dir" ]] || die "requires-device fixture (go): generated vault_settings package not found under $output"
  cp "$src" "$pkg_dir/"
}

# install_user_and_listed_service_selftest pins the user-AND-listed-service rpc
# (EgressVaultApi/CreateVaultNote: entitled users plus auth_services ["notary"]).
# It asserts the generated wrapper authorizes the rpc through the Authorizer and
# registers its auth_services, then drops the hand-written test that drives those
# same two calls into the generated grpcserver chassis, where it can reach the
# fixture's real grant catalog. compile_current_output then runs it as part of the
# gate: `go test ./...` (go), `cargo test -p grpcserver` (rust), and
# run_java_generated_self_tests (java).
install_user_and_listed_service_selftest() {
  local output="$1"
  local language="$2"
  local api dest

  case "$language" in
    go)
      api="$(find "$output" -type f -path '*/servers/services/egressvault/egress_vault_api.go' -print -quit)"
      [[ -n "$api" ]] || die "record-egress fixture (go): generated EgressVaultApi wrapper not found under $output"
      grep -qF 'p.authorize(ctx, "/services"+types.EgressVaultApi_CreateVaultNote_FullMethodName, req)' "$api" \
        || die "record-egress fixture (go): CreateVaultNote is not authorized through the Authorizer in $api"
      grep -qF 'auth.SetMethodAuth("egressvault.EgressVaultApi/CreateVaultNote", []string{"notary"})' "$api" \
        || die "record-egress fixture (go): CreateVaultNote's auth_services were not registered in $api"
      cp "$SELFTESTS_SRC/go/user_and_listed_service_test.go" "$output/chassis/grpcserver/"
      ;;
    java)
      api="$(find "$output" -type f -path '*/servers/services/egressvault/EgressVaultApi.java' -print -quit)"
      [[ -n "$api" ]] || die "record-egress fixture (java): generated EgressVaultApi wrapper not found under $output"
      grep -qF 'callerIdentity = checkAuth("EgressVaultApi/CreateVaultNote", request);' "$api" \
        || die "record-egress fixture (java): CreateVaultNote is not authorized through the Authorizer in $api"
      grep -qF 'authorizer.setMethodAuth("EgressVaultApi/CreateVaultNote", java.util.List.of("notary"));' "$api" \
        || die "record-egress fixture (java): CreateVaultNote's auth_services were not registered in $api"
      dest="$(dirname "$(find "$output/src/main/java" -type f -path '*/chassis/grpcserver/AuthorizerBehaviorTest.java' -print -quit)")"
      [[ -d "$dest" ]] || die "record-egress fixture (java): generated chassis/grpcserver package not found under $output"
      cp "$SELFTESTS_SRC/java/UserAndListedServiceTest.java" "$dest/"
      ;;
    rust)
      api="$(find "$output" -type f -path '*/servers/services/egressvault/egress_vault_api.rs' -print -quit)"
      [[ -n "$api" ]] || die "record-egress fixture (rust): generated EgressVaultApi wrapper not found under $output"
      grep -qF 'self.authorize_method("/services/egressvault.EgressVaultApi/CreateVaultNote", &request)' "$api" \
        || die "record-egress fixture (rust): CreateVaultNote is not authorized through the Authorizer in $api"
      grep -qF 'auth.set_method_auth("egressvault.EgressVaultApi/CreateVaultNote", &["notary"]);' "$api" \
        || die "record-egress fixture (rust): CreateVaultNote's auth_services were not registered in $api"
      mkdir -p "$output/chassis/grpcserver/tests"
      cp "$SELFTESTS_SRC/rust/user_and_listed_service_test.rs" "$output/chassis/grpcserver/tests/"
      ;;
  esac
}

# install_watch_deliverable_selftest drops the WATCH runtime's per-delivery
# check self-test (#1303) into the record-egress fixture, beside its generated
# EgressVaultApi wrapper, whose WatchVaultRows it drives: `go test ./...` (go),
# the root package's `cargo test --tests` (rust), and
# run_java_generated_self_tests (java) run it.
install_watch_deliverable_selftest() {
  local output="$1"
  local language="$2"
  local api dest

  case "$language" in
    go)
      api="$(find "$output" -type f -path '*/servers/services/egressvault/egress_vault_api.go' -print -quit)"
      [[ -n "$api" ]] || die "record-egress fixture (go): generated EgressVaultApi wrapper not found under $output"
      cp "$SELFTESTS_SRC/go/watch_deliverable_test.go" "$(dirname "$api")/"
      ;;
    java)
      dest="$(find "$output/src/main/java" -type f -path '*/chassis/grpcserver/AuthorizerBehaviorTest.java' -print -quit)"
      [[ -n "$dest" ]] || die "record-egress fixture (java): generated chassis/grpcserver package not found under $output"
      cp "$SELFTESTS_SRC/java/WatchDeliverableTest.java" "$(dirname "$dest")/"
      ;;
    rust)
      mkdir -p "$output/tests"
      cp "$SELFTESTS_SRC/rust/watch_deliverable_test.rs" "$output/tests/"
      ;;
  esac
}

# assert_ownerdefault_output checks that the (spec.owner_default) guard was
# GENERATED where it belongs and nowhere else. Absence compiles: before Java's
# port its wrapper ignored the annotation and the fixture still built. So each
# language must carry the refusal on UpdateDesk (a write the owner may not make),
# scoped by the request's (spec.principal) field and the caller's
# (spec.principal_scope), and exactly once: CreateDesk (no prior owner) and
# GetDesk (a read the owner holds) carry none.
assert_ownerdefault_output() {
  local output="$1"
  local language="$2"
  local api cond
  case "$language" in
    go)
      api="$(find "$output" -type f -path '*/servers/services/ownerdesk/desk_service.go' -print -quit)"
      cond='if __scopeIsSelf && req.Owner == __odCaller {'
      ;;
    java)
      api="$(find "$output" -type f -path '*/servers/services/ownerdesk/DeskService.java' -print -quit)"
      cond='if (__scopeIsSelf && request.getOwner().equals(__odCaller)) {'
      ;;
    rust)
      api="$(find "$output" -type f -path '*/servers/services/ownerdesk/desk_service.rs' -print -quit)"
      cond='if __scope_is_self && req.owner == __od_caller {'
      ;;
    *) return 0 ;;
  esac
  [[ -n "$api" ]] || die "owner-default fixture ($language): generated DeskService wrapper not found under $output"
  grep -qF "$cond" "$api" \
    || die "owner-default fixture ($language): UpdateDesk's refusal is not scoped by the owner comparison in $api"
  local n
  n="$(grep -c 'denies the owner this operation' "$api" || true)"
  [[ "$n" == 1 ]] \
    || die "owner-default fixture ($language): want exactly one owner_default refusal (UpdateDesk), found $n in $api"
  grep -qF 'UpdateDesk: (spec.owner_default) on Desk (write) denies the owner this operation' "$api" \
    || die "owner-default fixture ($language): the refusal is not on UpdateDesk in $api"
}

# assert_extraction_output checks that the main fixture's FixtureProbe
# transformation produced its extraction helpers in every language. Absence
# compiles: Java emitted none until 2026-10-15 and the fixture still built.
assert_extraction_output() {
  local output="$1"
  local language="$2"
  local file=""

  case "$language" in
    go)
      file="$(find "$output" -type f -path '*/common2/user/extraction_project_fixture_probe.go' -print -quit)"
      [[ -n "$file" ]] || die "main fixture (go): extraction_project_fixture_probe.go not generated under $output"
      grep -qF 'FixtureProbeRow: ExtractFixtureProbeRowFromFixtureProbe(event),' "$file" \
        || die "main fixture (go): FixtureProbeToProjections does not extract FixtureProbeRow in $file"
      ;;
    java)
      file="$(find "$output" -type f -path '*/common2/user/FixtureProbeProjections.java' -print -quit)"
      [[ -n "$file" ]] || die "main fixture (java): FixtureProbeProjections.java not generated under $output"
      grep -qF 'return new FixtureProbeProjections(extractFixtureProbeRowFromFixtureProbe(event));' "$file" \
        || die "main fixture (java): fixtureProbeToProjections does not extract FixtureProbeRow in $file"
      ;;
    rust)
      file="$(find "$output" -type f -path '*/common2/user/extraction_project_fixture_probe.rs' -print -quit)"
      [[ -n "$file" ]] || die "main fixture (rust): extraction_project_fixture_probe.rs not generated under $output"
      grep -qF 'fixture_probe_row: extract_fixture_probe_row_from_fixture_probe(event),' "$file" \
        || die "main fixture (rust): fixture_probe_to_projections does not extract FixtureProbeRow in $file"
      ;;
  esac
}

# install_json_key_selftest copies the Rust runtime self-tests for
# common2.JsonKeyProbe (its JSON keys, and the model and config YAML of #320)
# and common2.SharedKeyState (#1059) into the generated crate's tests/ directory.
install_json_key_selftest() {
  local output="$1"
  local language="$2"
  [[ "$language" == "rust" ]] || return 0
  [[ -f "$output/Cargo.toml" ]] || die "main fixture (rust): generated crate not found under $output"
  mkdir -p "$output/tests"
  cp "$SELFTESTS_SRC/rust/json_key_test.rs" "$SELFTESTS_SRC/rust/yaml_test.rs" \
    "$SELFTESTS_SRC/rust/shared_enum_type_test.rs" "$output/tests/"
}

# install_json_decode_selftest copies the shared JSON decoding fixture
# (json_decode_cases.json, AP-21 tacplus#1295) and each language's test of
# common2.DecodeProbe against it: Go's beside the generated common2/user package
# (`go test ./...`), Rust's into the crate's tests/ directory (`cargo test
# --tests`). Java's JsonDecodeTest goes beside the generated common2/user
# Helpers; run_java_generated_self_tests runs it with the cases' path.
install_json_decode_selftest() {
  local output="$1"
  local language="$2"
  local pkg dest
  case "$language" in
    go)
      pkg="$(find "$output" -type f -path '*/types/common2/user/user.pb.go' -print -quit)"
      [[ -n "$pkg" ]] || die "main fixture (go): generated common2/user package not found under $output"
      cp "$SELFTESTS_SRC/go/json_decode_test.go" "$SELFTESTS_SRC/json_decode_cases.json" "$(dirname "$pkg")/"
      ;;
    java)
      pkg="$(find "$output/src/main/java" -type f -path '*/types/common2/user/Helpers.java' -print -quit)"
      [[ -n "$pkg" ]] || die "main fixture (java): generated common2/user Helpers not found under $output"
      cp "$SELFTESTS_SRC/java/JsonDecodeTest.java" "$(dirname "$pkg")/"
      ;;
    rust)
      [[ -f "$output/Cargo.toml" ]] || die "main fixture (rust): generated crate not found under $output"
      mkdir -p "$output/tests"
      cp "$SELFTESTS_SRC/rust/json_decode_test.rs" "$SELFTESTS_SRC/json_decode_cases.json" "$output/tests/"
      ;;
  esac
}

# install_signin_selftest drops the sign-in config self-test (tacplus#224) into
# the main fixture's generated sys/signin package: `go test ./...` (go) and the
# root crate's `cargo test --tests` in run_rust_spiffe_self_tests (rust) run it.
install_signin_selftest() {
  local output="$1"
  local language="$2"
  local pkg=""
  case "$language" in
    go)
      pkg="$(find "$output" -type f -path '*/types/sys/signin/signin.pb.go' -print -quit)"
      [[ -n "$pkg" ]] || die "main fixture (go): generated sys/signin package not found under $output"
      cp "$SELFTESTS_SRC/go/signin_validate_test.go" "$(dirname "$pkg")/"
      ;;
    rust)
      [[ -f "$output/Cargo.toml" ]] || die "main fixture (rust): generated crate not found under $output"
      mkdir -p "$output/tests"
      cp "$SELFTESTS_SRC/rust/signin_validate_test.rs" "$output/tests/"
      ;;
  esac
}

# install_backpressure_selftests copies the fixture's self-tests into the
# generated packages they drive. Java: the subscribe test beside the AgentState
# StateClient (its topic iterator), the W2S test beside the AgentUploadApi W2S
# client (its WebSocket listener). Go: the state topic test (#454) beside the
# AgentState state client (its Publish and Subscribe).
install_backpressure_selftests() {
  local output="$1"
  local language="${2:-java}"
  local state_client w2s_client
  if [[ "$language" == go ]]; then
    state_client="$(find "$output" -type f -path '*/s2sm/state/services/agent_state/state.go' -print -quit)"
    [[ -n "$state_client" ]] || die "event-bus backpressure fixture (go): AgentState state client not generated under $output"
    cp "$SELFTESTS_SRC/go/state_topic_test.go" "$(dirname "$state_client")/"
    return 0
  fi
  state_client="$(find "$output/src/main/java" -type f -path '*/s2sm/internal/state/services/agentsensor/agentstate/StateClient.java' -print -quit)"
  [[ -n "$state_client" ]] || die "event-bus backpressure fixture (java): AgentState StateClient not generated under $output"
  cp "$SELFTESTS_SRC/java/SubscribeBackpressureTest.java" "$(dirname "$state_client")/"
  w2s_client="$(find "$output/src/main/java" -type f -path '*/w2sm/internal/grpc_over_rest/services/agentsensor/AgentUploadApiW2SClient.java' -print -quit)"
  [[ -n "$w2s_client" ]] || die "event-bus backpressure fixture (java): AgentUploadApi W2S client not generated under $output"
  cp "$SELFTESTS_SRC/java/W2SBackpressureTest.java" "$(dirname "$w2s_client")/"
}

# assert_accounting_sink_output checks that the generated durable accounting sink
# spools, in every language. The spool-full drop message is the marker: the blocking
# sink it replaced never logs one.
assert_accounting_sink_output() {
  local output="$1"
  local language="$2"
  local sink=""

  case "$language" in
    go) sink="$(find "$output" -type f -path '*/chassis/am/am.go' -print -quit)" ;;
    java) sink="$(find "$output/src/main/java" -type f -path '*/chassis/am/AccountingManager.java' -print -quit)" ;;
    rust) sink="$(find "$output" -type f -path '*/chassis/am/src/am.rs' -print -quit)" ;;
  esac
  [[ -n "$sink" ]] || die "accounting-sink fixture ($language): generated EventBusSink not found under $output"
  grep -qF 'accounting spool full; record dropped' "$sink" \
    || die "accounting-sink fixture ($language): EventBusSink does not spool in $sink"
}

# install_accounting_sink_selftests drops the hand-written self-test for the durable
# accounting sink into the generated chassis/am package. compile_current_output then
# runs it: `go test ./...` (go), run_java_generated_self_tests (java) and
# `cargo test -p am` (rust).
install_accounting_sink_selftests() {
  local output="$1"
  local language="$2"
  local am=""

  case "$language" in
    go)
      am="$(find "$output" -type f -path '*/chassis/am/am.go' -print -quit)"
      [[ -n "$am" ]] || die "accounting-sink fixture (go): generated chassis/am package not found under $output"
      cp "$SELFTESTS_SRC/go/accounting_sink_spool_test.go" "$(dirname "$am")/"
      cp "$SELFTESTS_SRC/go/accounting_sink_durable_test.go" "$(dirname "$am")/"
      # tacplus#273: the outcome, reason and metrics of the real wrapper's record.
      local wrapper
      wrapper="$(find "$output" -type f -path '*/s2sm/grpc/servers/services/agentsensor/agent_api.go' -print -quit)"
      [[ -n "$wrapper" ]] || die "accounting-sink fixture (go): generated AgentApi wrapper not found under $output"
      cp "$SELFTESTS_SRC/go/accounting_outcome_test.go" "$(dirname "$wrapper")/"
      ;;
    java)
      am="$(find "$output/src/main/java" -type f -path '*/chassis/am/AccountingManager.java' -print -quit)"
      [[ -n "$am" ]] || die "accounting-sink fixture (java): generated chassis/am package not found under $output"
      cp "$SELFTESTS_SRC/java/AccountingSinkSpoolTest.java" "$(dirname "$am")/"
      cp "$SELFTESTS_SRC/java/AccountingSinkDurableTest.java" "$(dirname "$am")/"
      # tacplus#273: the outcome, reason and metrics of the real wrapper's record.
      local java_wrapper
      java_wrapper="$(find "$output/src/main/java" -type f -path '*/s2sm/internal/grpc/servers/services/agentsensor/AgentApi.java' -print -quit)"
      [[ -n "$java_wrapper" ]] || die "accounting-sink fixture (java): generated AgentApi wrapper not found under $output"
      cp "$SELFTESTS_SRC/java/AccountingOutcomeTest.java" "$(dirname "$java_wrapper")/"
      ;;
    rust)
      am="$(find "$output" -type f -path '*/chassis/am/Cargo.toml' -print -quit)"
      [[ -n "$am" ]] || die "accounting-sink fixture (rust): generated chassis/am crate not found under $output"
      mkdir -p "$(dirname "$am")/tests"
      cp "$SELFTESTS_SRC/rust/accounting_sink_spool.rs" "$(dirname "$am")/tests/accounting_sink_spool.rs"
      cp "$SELFTESTS_SRC/rust/accounting_sink_durable.rs" "$(dirname "$am")/tests/accounting_sink_durable.rs"
      # tacplus#273: the outcome, reason and metrics of the real wrapper's record.
      # The wrapper lives in the generated model crate, so the test is one of its
      # integration tests (run_rust_spiffe_self_tests' one cargo call runs the
      # root crate's --tests).
      [[ -f "$output/s2sm/internal/grpc/servers/services/agentsensor/agent_api.rs" ]] \
        || die "accounting-sink fixture (rust): generated AgentApi wrapper not found under $output"
      mkdir -p "$output/tests"
      cp "$SELFTESTS_SRC/rust/accounting_outcome.rs" "$output/tests/accounting_outcome.rs"
      ;;
  esac
}

# install_extraction_selftest copies the Java runtime self-test into the
# generated common2/user types package, beside FixtureProbeProjections.
install_extraction_selftest() {
  local output="$1"
  local language="$2"
  [[ "$language" == "java" ]] || return 0
  local dest
  dest="$(dirname "$(find "$output/src/main/java" -type f -path '*/types/common2/user/FixtureProbeProjections.java' -print -quit)")"
  [[ -d "$dest" ]] || die "main fixture (java): generated common2/user types package not found under $output"
  cp "$SELFTESTS_SRC/java/ExtractionTest.java" "$dest/"
}

# assert_quorumwrite_output checks that the (spec.quorum_write) gate was
# GENERATED for quorumvault.CredPair with the strictest declared floor, 3, in
# every language. Absence compiles: before 2026-10-15 only Java emitted it. All
# three host CredPairStoreService, so each roll baseline must also go through the
# LocalRows seam. Rust hosted no synthesized store service until 2026-10-15 (the
# shared own-package filter dropped it), and that compiled too; Rust also runs
# store_roll_test.rs against the hosted store service and its roll scheduler.
assert_quorumwrite_output() {
  local output="$1"
  local language="$2"
  local stores="" sm=""

  case "$language" in
    go)
      stores="$(find "$output" -type f -path '*/s2sm/diskstore/diskstore.go' -print -quit)"
      [[ -n "$stores" ]] || die "quorum-write fixture (go): s2sm/diskstore/diskstore.go not generated under $output"
      grep -qF 'const MinDurableCopiesCredPair = 3' "$stores" \
        || die "quorum-write fixture (go): CredPair's floor is not the strictest declared (3) in $stores"
      grep -qF 'return diskstore.RequireQuorum("cred_pair", durableCopies, MinDurableCopiesCredPair)' "$stores" \
        || die "quorum-write fixture (go): RequireCredPairQuorum does not call the chassis gate in $stores"
      sm="$(find "$output" -type f -path '*/s2sm/s2sm.go' -print -quit)"
      grep -qF 'return diskstore.LocalRecords(store, records)' "$sm" \
        || die "quorum-write fixture (go): the CredPair roll baseline is not narrowed through LocalRows in $sm"
      cp "$SELFTESTS_SRC/go/quorum_write_test.go" "$(dirname "$stores")/"
      ;;
    java)
      stores="$(find "$output" -type f -path '*/chassis/diskstore/stores/DiskStores.java' -print -quit)"
      [[ -n "$stores" ]] || die "quorum-write fixture (java): DiskStores.java not generated under $output"
      grep -qF 'public static final int MIN_DURABLE_COPIES_CRED_PAIR = 3;' "$stores" \
        || die "quorum-write fixture (java): CredPair's floor is not the strictest declared (3) in $stores"
      grep -qF 'QuorumGate.require("cred_pair", durableCopies, MIN_DURABLE_COPIES_CRED_PAIR);' "$stores" \
        || die "quorum-write fixture (java): requireCredPairQuorum does not call the chassis gate in $stores"
      sm="$(find "$output" -type f -path '*/s2sm/ServiceManager.java' -print -quit)"
      grep -qF 'if (store instanceof LocalRows) {' "$sm" \
        || die "quorum-write fixture (java): the CredPair roll baseline is not narrowed through LocalRows in $sm"
      # The fixture pins the GCS SDK and quorumvault is the record store, so the
      # archive sink is emitted and the ServiceManager builds it. No archive is
      # configured at runtime in this fixture.
      [[ -n "$(find "$output" -type f -path '*/chassis/diskstore/GcsArchiveSink.java' -print -quit)" ]] \
        || die "quorum-write fixture (java): GcsArchiveSink.java not generated under $output"
      grep -qF 'return new GcsArchiveSink(bucket);' "$sm" \
        || die "quorum-write fixture (java): the ServiceManager does not construct GcsArchiveSink in $sm"
      ;;
    rust)
      stores="$(find "$output" -type f -path '*/s2sm/diskstore_stores/mod.rs' -print -quit)"
      [[ -n "$stores" ]] || die "quorum-write fixture (rust): s2sm/diskstore_stores/mod.rs not generated under $output"
      grep -qF 'pub const MIN_DURABLE_COPIES_CRED_PAIR: u32 = 3;' "$stores" \
        || die "quorum-write fixture (rust): CredPair's floor is not the strictest declared (3) in $stores"
      grep -qF 'diskstore::require_quorum("cred_pair", durable_copies, MIN_DURABLE_COPIES_CRED_PAIR)' "$stores" \
        || die "quorum-write fixture (rust): require_cred_pair_quorum does not call the chassis gate in $stores"
      sm="$(find "$output" -type f -path '*/s2sm/mod.rs' -print -quit)"
      grep -qF 'fn cred_pair_store_grpc_impl(&self)' "$(dirname "$sm")/handler.rs" \
        || die "quorum-write fixture (rust): the Handler has no CredPairStoreService getter; the store service is not hosted"
      grep -qF 'self.spawn_owned(run_cred_pair_roll_scheduler(' "$sm" \
        || die "quorum-write fixture (rust): the ServiceManager does not spawn the cred_pair roll scheduler in $sm"
      mkdir -p "$output/tests"
      cp "$SELFTESTS_SRC/rust/store_roll_test.rs" "$output/tests/"
      ;;
  esac
}

# assert_tenantslice_output checks that ledger, whose only per-service config is
# its slice of the GENERATED tenant_config.TenantConfig, is subscribed to the
# owner's TenancyConfigState: the generated state client must exist. Its absence
# compiles: until 2026-10-15 the subscription step saw only the TenantConfig stub
# and emitted no subscription in any language.
assert_tenantslice_output() {
  local output="$1"
  local language="$2"
  local client=""

  case "$language" in
    go) client="$(find "$output" -type f -path '*/s2sm/state/services/tenancy_config_state/state.go' -print -quit)" ;;
    java) client="$(find "$output" -type f -path '*/s2sm/internal/state/services/tenancy/tenancyconfigstate/StateClient.java' -print -quit)" ;;
    rust) client="$(find "$output" -type f -path '*/s2sm/internal/state/services/tenancy_config_state/state.rs' -print -quit)" ;;
  esac
  [[ -n "$client" ]] || die "tenant-slice fixture ($language): ledger is not subscribed to TenancyConfigState (no generated state client under $output)"

  # The compiled TenantConfig must be the generated aggregate carrying ledger's
  # slice, not the empty stub (#129: Rust compiled the stub).
  if [[ "$language" == "rust" ]]; then
    local tenant_config
    tenant_config="$(find "$output" -type f -path '*/types/generated/tenant_config/tenant_config.rs' -print -quit)"
    [[ -n "$tenant_config" ]] || die "tenant-slice fixture (rust): no generated tenant_config.rs under $output"
    grep -q 'pub ledger:' "$tenant_config" || die "tenant-slice fixture (rust): compiled TenantConfig has no ledger slice field ($tenant_config)"
  fi

  # Issue #130: ledger's slice is ALSO held by registrar's exported
  # RegistrarState.tenant_configs. ledger must be subscribed to that one
  # collection and to nothing else of the root: its grant is tenant-pinned and
  # field-scoped, so a client that watched RegistrarState.tenants would be
  # refused by the server on every start.
  local pinned="" want="" unwanted=""
  case "$language" in
    go)
      pinned="$(find "$output" -type f -path '*/s2sm/state/services/registrar_state/state.go' -print -quit)"
      want='stateStub.WatchTenantConfigs('; unwanted='stateStub.WatchTenants(' ;;
    java)
      pinned="$(find "$output" -type f -path '*/s2sm/internal/state/services/registrar/registrarstate/StateClient.java' -print -quit)"
      want='.watchTenantConfigs('; unwanted='.watchTenants(' ;;
    rust)
      pinned="$(find "$output" -type f -path '*/s2sm/internal/state/services/registrar_state/state.rs' -print -quit)"
      want='stub.watch_tenant_configs('; unwanted='stub.watch_tenants(' ;;
  esac
  [[ -n "$pinned" ]] || die "tenant-slice fixture ($language): ledger is not subscribed to RegistrarState.tenant_configs (no generated state client under $output)"
  grep -qF "$want" "$pinned" \
    || die "tenant-slice fixture ($language): the RegistrarState client does not watch tenant_configs in $pinned"
  if grep -qF "$unwanted" "$pinned"; then
    die "tenant-slice fixture ($language): the RegistrarState client watches tenants, a boundary ledger holds no grant on, in $pinned"
  fi
}

# assert_tenantslice_owner_output checks that the registrar build — the owner
# hosting RegistrarStateService — renders the tenant-pinned filter on every read
# RPC of tenant_configs, and installs the runtime self-test that drives the real
# wrapper (Go, Java). Rust hosts no state service, so there is no serving-side
# filter to render; its leg is generation and compile only.
assert_tenantslice_owner_output() {
  local output="$1"
  local language="$2"
  local owner="${3:-registrar}"
  local wrapper="" n=""

  if [[ "$owner" == "tenancy" ]]; then
    assert_tenantslice_config_owner_output "$output" "$language"
    return
  fi

  case "$language" in
    go)
      wrapper="$(find "$output" -type f -path '*/s2sm/grpc/servers/services/registrar/state_service.go' -print -quit)"
      [[ -n "$wrapper" ]] || die "tenant-slice owner (go): RegistrarStateService wrapper not generated under $output"
      [[ -f "$(dirname "$wrapper")/state_service_tenant_pin.go" ]] \
        || die "tenant-slice owner (go): no tenant-pinned read helpers beside $wrapper"
      n="$(grep -c 'resolveRegistrarStateServiceTenantPinTenantConfigs(caller)' "$wrapper")"
      [[ "$n" == 8 ]] || die "tenant-slice owner (go): $n of the 8 tenant_configs read RPCs resolve the tenant pin in $wrapper"
      cp "$SELFTESTS_SRC/go/tenant_pinned_read_test.go" "$(dirname "$wrapper")/"
      ;;
    java)
      wrapper="$(find "$output/src/main/java" -type f -path '*/grpc/servers/services/registrar/RegistrarStateService.java' -print -quit)"
      [[ -n "$wrapper" ]] || die "tenant-slice owner (java): RegistrarStateService wrapper not generated under $output"
      n="$(grep -c 'TenantPin.resolveTenantConfigs(Auth.verifiedTokenFromContext())' "$wrapper")"
      [[ "$n" == 8 ]] || die "tenant-slice owner (java): $n of the 8 tenant_configs read RPCs resolve the tenant pin in $wrapper"
      cp "$SELFTESTS_SRC/java/TenantPinnedReadTest.java" \
        "$(dirname "$(find "$output/src/main/java" -type f -path '*/chassis/grpcserver/Authorizer.java' -print -quit)")/"
      ;;
  esac
}

# assert_tenantslice_config_owner_output is the tenancy build (issue #135):
# tenancy hosts TenancyConfigStateService, whose GetConfig and WatchConfig serve
# a ledger caller its own tenant's entry of the Config's tenants map only,
# projected to ledger's slice. ledger must be an allowed caller of exactly those
# two RPCs, and the filter must be rendered on both (Go, Java; Rust hosts no
# state service, so its leg is generation and compile only).
#
# tenancy also owns a PUSHED slice, TenancyTenantSettings (tacplus#927): its
# ServiceManager must serve configpush.ConfigPush with the Handler as the tenant
# registry and carry the slice's typed accessor under tenancy's registered
# tenant_slice_field, 3, in every language. The receiver's rules are the
# configpush chassis self-tests every fixture runs.
assert_tenantslice_config_owner_output() {
  local output="$1"
  local language="$2"
  local wrapper="" n="" signature="" end="" rpc name body
  local refusal="the root holds fleet deployment config"

  assert_tenantslice_pushed_owner_output "$output" "$language"
  case "$language" in
    go)
      wrapper="$(find "$output" -type f -path '*/s2sm/grpc/servers/services/tenancy/config_state_service.go' -print -quit)"
      [[ -n "$wrapper" ]] || die "tenant-slice config owner (go): TenancyConfigStateService wrapper not generated under $output"
      [[ -f "$(dirname "$wrapper")/config_state_service_tenant_pin.go" ]] \
        || die "tenant-slice config owner (go): no tenant-pinned read helpers beside $wrapper"
      n="$(grep -c 'resolveTenancyConfigStateServiceTenantPinConfig(caller)' "$wrapper")"
      [[ "$n" == 2 ]] || die "tenant-slice config owner (go): $n of the 2 Config read RPCs resolve the tenant pin in $wrapper"
      for rpc in GetConfig WatchConfig; do
        grep -qE "SetMethodAuth\(\"tenancy.TenancyConfigStateService/$rpc\", \[\]string\{[^}]*\"ledger\"" "$wrapper" \
          || die "tenant-slice config owner (go): ledger is not an allowed caller of $rpc in $wrapper"
      done
      if grep -qE 'SetMethodAuth\("tenancy.TenancyConfigStateService/SetConfig", \[\]string\{[^}]*"ledger"' "$wrapper"; then
        die "tenant-slice config owner (go): ledger is an allowed caller of SetConfig in $wrapper"
      fi
      signature='^func (p [*]TenancyConfigStateService) '
      end='^}'
      cp "$SELFTESTS_SRC/go/tenant_pinned_config_read_test.go" "$(dirname "$wrapper")/"
      ;;
    java)
      wrapper="$(find "$output/src/main/java" -type f -path '*/grpc/servers/services/tenancy/TenancyConfigStateService.java' -print -quit)"
      [[ -n "$wrapper" ]] || die "tenant-slice config owner (java): TenancyConfigStateService wrapper not generated under $output"
      n="$(grep -c 'TenantPin.resolveConfig(Auth.verifiedTokenFromContext())' "$wrapper")"
      [[ "$n" == 2 ]] || die "tenant-slice config owner (java): $n of the 2 Config read RPCs resolve the tenant pin in $wrapper"
      signature='^    public void '
      end='^    }'
      cp "$SELFTESTS_SRC/java/TenantPinnedConfigReadTest.java" \
        "$(dirname "$(find "$output/src/main/java" -type f -path '*/chassis/grpcserver/Authorizer.java' -print -quit)")/"
      ;;
    *) return ;;
  esac

  for rpc in GetConfig WatchConfig SetConfig; do
    name="$rpc"
    [[ "$language" != java ]] || name="${rpc,}"
    body="$(sed -n "/$signature${name}(/,/$end/p" "$wrapper")"
    [[ -n "$body" ]] || die "tenant-slice config owner ($language): missing $rpc in $wrapper"
    if [[ "$rpc" == SetConfig ]]; then
      grep -qE "(codes.PermissionDenied|Status.PERMISSION_DENIED).*$rpc: $refusal" <<<"$body" \
        || die "tenant-slice config owner ($language): $rpc must refuse network writes in $wrapper"
    elif grep -qF "$refusal" <<<"$body"; then
      die "tenant-slice config owner ($language): $rpc must still serve reads in $wrapper"
    fi
  done
}

# assert_tenantslice_pushed_owner_output asserts tenancy's receiver of its
# pushed slice: see assert_tenantslice_config_owner_output.
assert_tenantslice_pushed_owner_output() {
  local output="$1"
  local language="$2"
  local file="" want=""
  local -a wants=()

  case "$language" in
    go)
      file="$(find "$output" -type f -path '*/s2sm/configpush.go' -print -quit)"
      [[ -n "$file" ]] || die "tenant-slice pushed owner ($language): no receiver of TenancyTenantSettings generated under $output"
      wants=('func (c *ConfigPushSlices) TenancyTenantSettings(tid string)' '{Field: 3, Decode: decodeTenancyTenantSettingsPush}')
      grep -qF 'HoldsTenant(ctx context.Context, tid string) (bool, error)' "$(dirname "$file")/handler.go" \
        || die "tenant-slice pushed owner (go): the Handler does not require HoldsTenant"
      grep -qF 'sm.configPush.SetTenantRegistry(h)' "$(dirname "$file")/s2sm.go" \
        || die "tenant-slice pushed owner (go): the ServiceManager does not serve configpush.ConfigPush"
      ;;
    java)
      file="$(find "$output/src/main/java" -type f -name 'ServiceManager.java' -print -quit)"
      wants=('new ConfigPushReceiver.Slice(3, value -> {' 'configPush.setTenantRegistry(handler::holdsTenant);' 'grpcServerBuilder.addService(configPush);')
      ;;
    rust)
      file="$(find "$output" -type f -path '*/s2sm/config_push.rs' -print -quit)"
      [[ -n "$file" ]] || die "tenant-slice pushed owner ($language): no receiver of TenancyTenantSettings generated under $output"
      wants=('pub fn tenancy_tenant_settings(&self, tid: &str) -> Option<(Arc<TenancyTenantSettings>, i64)>' 'configpush::Slice { field: 3, decode: decode_tenancy_tenant_settings_push }')
      grep -qF 'async fn holds_tenant(&self, tid: &str)' "$(dirname "$file")/handler.rs" \
        || die "tenant-slice pushed owner (rust): the Handler does not require holds_tenant"
      grep -qF 'configpush::ConfigPushServer::new(self.config_push.clone())' "$(dirname "$file")/mod.rs" \
        || die "tenant-slice pushed owner (rust): the ServiceManager does not serve configpush.ConfigPush"
      ;;
    *)
      return
      ;;
  esac
  [[ -n "$file" ]] || die "tenant-slice pushed owner ($language): no receiver of TenancyTenantSettings generated under $output"
  for want in "${wants[@]}"; do
    grep -qF -- "$want" "$file" || die "tenant-slice pushed owner ($language): $file is missing: $want"
  done
}

# assert_epochload_output checks that the (spec.epoch_expiration) value is
# GENERATED into the store's disk loader, which is the path under test. Absence
# compiles: a loader that drops the validator entirely would pass every compile
# leg and still never see the defect.
assert_epochload_output() {
  local output="$1"
  local language="$2"
  local stores=""

  case "$language" in
    go)
      stores="$(find "$output" -type f -path '*/s2sm/diskstore/diskstore.go' -print -quit)"
      [[ -n "$stores" ]] || die "epoch-load fixture (go): s2sm/diskstore/diskstore.go not generated under $output"
      grep -qF 'func LoadLease(base, ns string)' "$stores" \
        || die "epoch-load fixture (go): LoadLease is not generated in $stores"
      grep -qF 'if err := epochload_pb.ValidateLeaseAtRest(msg); err != nil {' "$stores" \
        || die "epoch-load fixture (go): LoadLease does not run the at-rest validator in $stores"
      cp "$SELFTESTS_SRC/go/epoch_load_test.go" "$(dirname "$stores")/"
      ;;
    java)
      stores="$(find "$output" -type f -path '*/chassis/diskstore/stores/DiskStores.java' -print -quit)"
      [[ -n "$stores" ]] || die "epoch-load fixture (java): DiskStores.java not generated under $output"
      grep -qF 'Helpers.validateLeaseAtRest(msg);' "$stores" \
        || die "epoch-load fixture (java): loadLease does not run the at-rest validator in $stores"
      cp "$SELFTESTS_SRC/java/EpochLoadTest.java" "$(dirname "$stores")/"
      ;;
    rust)
      stores="$(find "$output" -type f -path '*/s2sm/diskstore_stores/mod.rs' -print -quit)"
      [[ -n "$stores" ]] || die "epoch-load fixture (rust): s2sm/diskstore_stores/mod.rs not generated under $output"
      grep -qF 'msg.validate_at_rest()' "$stores" \
        || die "epoch-load fixture (rust): load_lease does not run the at-rest validator in $stores"
      mkdir -p "$output/tests"
      cp "$SELFTESTS_SRC/rust/epoch_load_test.rs" "$output/tests/"
      ;;
  esac
}

# install_ownerdefault_selftest copies the Java runtime self-test into the
# generated chassis/grpcserver package (it reads the package-private
# Authorizer.SERVICE_NAME). Go and Rust get the compile leg and the output
# assertion above; their guards are pinned by their own render tests.
install_ownerdefault_selftest() {
  local output="$1"
  local language="$2"
  [[ "$language" == "java" ]] || return 0
  local dest
  dest="$(dirname "$(find "$output/src/main/java" -type f -path '*/chassis/grpcserver/AuthorizerBehaviorTest.java' -print -quit)")"
  [[ -d "$dest" ]] || die "owner-default fixture (java): generated chassis/grpcserver package not found under $output"
  cp "$SELFTESTS_SRC/java/OwnerDefaultTest.java" "$dest/"
}

# install_wkt_selftest copies the Java well-known-type JSON self-test
# (tacplus#1060) into the generated wkt/wktprobe types package, beside the
# Helpers it drives, and Rust's (tacplus#1295) into the crate's tests/
# directory, which the root crate's `cargo test --tests` runs.
install_wkt_selftest() {
  local output="$1"
  local language="$2"
  if [[ "$language" == "rust" ]]; then
    [[ -f "$output/Cargo.toml" ]] || die "well-known-type fixture (rust): generated crate not found under $output"
    mkdir -p "$output/tests"
    cp "$SELFTESTS_SRC/rust/wkt_json_test.rs" "$output/tests/"
    return 0
  fi
  [[ "$language" == "java" ]] || return 0
  local dest
  dest="$(dirname "$(find "$output/src/main/java" -type f -path '*/types/wkt/wktprobe/Helpers.java' -print -quit)")"
  [[ -d "$dest" ]] || die "well-known-type fixture (java): generated wkt/wktprobe types package not found under $output"
  cp "$SELFTESTS_SRC/java/WellKnownJsonTest.java" "$dest/"
}

# assert_statequeue_output checks the state-queue fixture (#456): the state
# client of a state root with a (spec.queue) and a (spec.priority_queue)
# boundary has the queue accessors (offer, consume, peek, size) in Go and Java,
# and the Java one none of a singleton's Get/Watch, whose RPCs the state service
# does not declare. Compiling catches a call to a missing RPC; this catches the
# accessors going missing, which compiles. Rust's state client has no queue
# accessors yet (PROPOSALS.md); its leg only compiles.
assert_statequeue_output() {
  local output="$1"
  local language="$2"
  local client="" want=()

  case "$language" in
    go)
      client="$(find "$output" -type f -path '*/s2sm/state/services/helper_state/state.go' -print -quit)"
      want=(
        "stateStub.OfferToTasks(" "stateStub.ConsumeFromTasks(" "stateStub.PeekTasks(" "stateStub.SizeTasks("
        "stateStub.OfferToAlerts(" "stateStub.ConsumeFromAlerts(" "stateStub.PeekAlerts(" "stateStub.SizeAlerts("
      )
      ;;
    java)
      client="$(find "$output" -type f -path '*/internal/state/services/helper/helperstate/StateClient.java' -print -quit)"
      want=(
        "stateStub.offerToTasks(" "stateStub.consumeFromTasks(" "stateStub.peekTasks(" "stateStub.sizeTasks("
        "stateStub.offerToAlerts(" "stateStub.consumeFromAlerts(" "stateStub.peekAlerts(" "stateStub.sizeAlerts("
      )
      ;;
    rust)
      return 0
      ;;
    *)
      die "state-queue fixture: unsupported language: $language"
      ;;
  esac

  [[ -n "$client" ]] || die "state-queue fixture ($language): generated HelperState state client not found under $output"
  local needle
  for needle in "${want[@]}"; do
    grep -qF "$needle" "$client" || die "state-queue fixture ($language): $client does not call $needle"
  done
  if [[ "$language" == "java" ]] && grep -qE '(get|watch)(Tasks|Alerts)\(' "$client"; then
    die "state-queue fixture (java): $client treats a queue as a singleton (get/watch of Tasks or Alerts)"
  fi
}

# assert_requiresdevice_output checks that the (spec.rpc).requires_device gate was
# actually GENERATED, not merely that a tree with the annotation in it compiled.
# Every one of these has failed at least once during development in at least one
# language, and each failure compiled:
#   - the wrapper hashing the request AFTER consuming it,
#   - the broker call naming the unqualified method,
#   - the caller-side hash helper resolving to a function that was never emitted,
#   - the broker's S2S client not being auto-injected at all.
# The ungated sibling rpc (GetSecret) is here for the same reason: a gate spliced
# onto every unary method instead of the declared one also compiles.
assert_requiresdevice_output() {
  local output="$1"
  local language="$2"
  local wrapper="" client="" sm="" broker_client=""

  case "$language" in
    go)
      wrapper="$(find "$output" -type f -path '*/servers/services/vault/service.go' -print -quit)"
      client="$(find "$output" -type f -path '*/clients/services/ledger/service.go' -print -quit)"
      sm="$(find "$output" -type f -path '*/s2sm/s2sm.go' -print -quit)"
      broker_client="$(find "$output" -type f -path '*/clients/services/devicemint/*.go' -print -quit)"
      ;;
    java)
      wrapper="$(find "$output" -type f -path '*/servers/services/vault/VaultService.java' -print -quit)"
      client="$(find "$output" -type f -name 'LedgerServiceGrpcClient.java' -print -quit)"
      sm="$(find "$output" -type f -path '*/s2sm/ServiceManager.java' -print -quit)"
      broker_client="$(find "$output" -type f -name 'DeviceMintGrpcClient.java' -print -quit)"
      ;;
    rust)
      wrapper="$(find "$output" -type f -path '*/servers/services/vault/service.rs' -print -quit)"
      client="$(find "$output" -type f -path '*/clients/services/ledger/service.rs' -print -quit)"
      sm="$(find "$output" -type f -path '*/s2sm/mod.rs' -print -quit)"
      broker_client="$(find "$output" -type f -path '*/clients/services/devicemint/*.rs' -print -quit)"
      ;;
    *)
      die "requires-device fixture: unsupported language: $language"
      ;;
  esac

  [[ -n "$wrapper" ]] || die "requires-device fixture ($language): generated vault server wrapper not found under $output"
  [[ -n "$client" ]] || die "requires-device fixture ($language): generated ledger client not found under $output"
  [[ -n "$sm" ]] || die "requires-device fixture ($language): generated service manager not found under $output"
  # The broker's S2S client is DERIVED from the annotation — no
  # (spec.grpc_s2s_client) names devicemint anywhere in proto-requiresdevice/.
  [[ -n "$broker_client" ]] || die "requires-device fixture ($language): the approval broker's S2S client was not auto-injected (no generated devicemint client under $output)"

  # The gate is on the declared rpc, keyed by the WIRE-qualified method, and on
  # that rpc only. Match the broker CALL SITE, not the bare method key: the key
  # also appears in the per-method auth table for every rpc, gated or not.
  local gate_re='roker_?[Aa]pproval\(.*vault\.VaultService/'
  local gates
  gates="$(grep -cE "$gate_re" "$wrapper" || true)"
  [[ "$gates" == "2" ]] \
    || die "requires-device fixture ($language): expected exactly two approval gate call sites in $wrapper, found $gates (DeleteSecret's unconditional gate and UpdateSecret's conditional one; more means a gate was spliced onto ungated methods too, fewer means one was not generated)"
  grep -qE "${gate_re}DeleteSecret" "$wrapper" \
    || die "requires-device fixture ($language): the approval gate in $wrapper does not name the wire-qualified vault.VaultService/DeleteSecret"
  grep -qE "${gate_re}UpdateSecret" "$wrapper" \
    || die "requires-device fixture ($language): the requires_device_when gate in $wrapper does not name the wire-qualified vault.VaultService/UpdateSecret"

  # (spec.rpc).requires_device_when: the SAME gate body, reached only when the
  # named field holds the named value. The comparison is by enum NUMBER in every
  # language (go: req.Effect, java: request.getEffectValue(), rust:
  # request.get_ref().effect), resolved from the descriptor at generation time.
  grep -qE '[Ee]ffect(Value\(\))? == 2' "$wrapper" \
    || die "requires-device fixture ($language): UpdateSecret's gate is not wrapped in the declared condition (effect == UPDATE_EFFECT_DELEGATION) in $wrapper"
  local conds
  conds="$(grep -cE '[Ee]ffect(Value\(\))? == 2' "$wrapper" || true)"
  [[ "$conds" == "1" ]] \
    || die "requires-device fixture ($language): expected exactly one conditional gate in $wrapper, found $conds"

  # The service manager reaches the broker over the generated client.
  grep -q 'BrokerPendingApproval\|broker_pending_approval' "$sm" \
    || die "requires-device fixture ($language): the service manager does not call the approval broker ($sm)"

  # The caller-side half: the hash a proposer computes comes from the SAME
  # canonicalization the server gate recomputes.
  grep -qi 'DeleteEntryApprovalHash\|delete_entry_approval_hash' "$client" \
    || die "requires-device fixture ($language): the caller-side request-hash helper is missing from $client"
  grep -qi 'DeleteEntryWithApproval\|delete_entry_with_approval' "$client" \
    || die "requires-device fixture ($language): the caller-side approval-attach helper is missing from $client"

  assert_no_legacy_fixture_output "$output"
}


# assert_recordegress_output checks that the record EGRESS ROW FILTERS were
# actually GENERATED on the seams that carry pinned rows, and NOT on the seam
# that carries none. Until 04a24db3 the Go wrapper rendered none of them and
# refused generation outright wherever one was owed, so this fixture is the only
# place the three languages' filters are generated and COMPILED side by side.
#
# The counts are exact and identical in all three languages, which is the point:
# a language that drops one seam, or splices the filter onto every method instead
# of the row-bearing ones, changes a count. Both failures compile.
#
#   6 / 2 aborts          — the (spec.store_namespace)/(spec.record).private
#                            backstops. On the hand-written api: unary tenant
#                            row, unary private row, the PAGE window, and the
#                            WATCH seam's snapshot_item and delta frames. On the
#                            generated record reader: the namespace backstop on
#                            its two VaultRow seams.
#   0 linked-claim reads — anywhere in the generated output. The `linked` claim
#                            is retired (#171): a row is accepted from the
#                            caller's own namespace only, and no accessor for
#                            the claim is generated in any language.
#   1 / 0 delegated refusals — the private record's act-claim requirement, on the
#                            hand-written unary reader alone. The generated
#                            client-facing reader carries no private type: its
#                            data path is the plane's peer-facing read, which is
#                            not emitted for one (see the plane assertion below).
# assert_recordegress_host_output checks that the hosted VSERVICE half of server
# resolution actually produced SERVERS for the record query plane, and that the
# two seams the plane alone reaches rendered on them: the (spec.store_namespace)
# tenant backstop with its /system runtime gate on the peer half, and the
# (spec.store_principal) predicate pin on the client half.
#
# A language that resolves only own-package services emits the plane's CLIENTS
# and no server, which compiles — so presence of the server file is the whole
# assertion, and the compile step that follows is what proves it is real.
assert_recordegress_host_output() {
  local output="$1"
  local language="$2"
  local s2s="" c2s=""

  case "$language" in
    go)
      s2s="$(find "$output" -type f -path '*/servers/vservices/egressquery/egress_record_map.go' -print -quit)"
      c2s="$(find "$output" -type f -path '*/servers/vservices/egressquery/egress_record_query.go' -print -quit)"
      ;;
    java)
      s2s="$(find "$output" -type f -path '*/servers/vservices/egressquery/EgressRecordMap.java' -print -quit)"
      c2s="$(find "$output" -type f -path '*/servers/vservices/egressquery/EgressRecordQuery.java' -print -quit)"
      ;;
    rust)
      s2s="$(find "$output" -type f -path '*/servers/vservices/egressquery/egress_record_map.rs' -print -quit)"
      c2s="$(find "$output" -type f -path '*/servers/vservices/egressquery/egress_record_query.rs' -print -quit)"
      ;;
    *)
      die "record-egress host fixture: unsupported language: $language"
      ;;
  esac

  [[ -n "$s2s" ]] \
    || die "record-egress host fixture ($language): the record query plane's PEER half was not generated as a server under $output; the host tag half of server resolution is missing, so the plane's rpcs are unroutable from this language"
  [[ -n "$c2s" ]] \
    || die "record-egress host fixture ($language): the record query plane's CLIENT-FACING half was not generated as a server under $output"

  # The (spec.store_namespace) s2s seam with its /system runtime gate. It is
  # reached by no other surface in the fleet, so a language that never hosts the
  # plane never generates it at all.
  grep -q 'FATAL: (spec.store_namespace) backstop fired' "$s2s" \
    || die "record-egress host fixture ($language): the peer half carries no (spec.store_namespace) backstop"
  grep -q '/system' "$s2s" \
    || die "record-egress host fixture ($language): the peer half carries no /system runtime gate, so a fleet-wide peer would be pinned to its own tenant"

  # The (spec.store_principal) predicate pin on the client-facing half: the
  # plane is per-principal and the wrapper, not the handler, pins it.
  # Go and Java only. RUST RENDERS NO PREDICATE PIN AT ALL on this half — it
  # carries the egress row filters and nothing that pins the predicate before
  # the store is asked. That is a Rust gap, not a fixture one; asserting it for
  # Rust would make this leg fail rather than describe it, exactly as the unary
  # filter-ORDER divergence is described and not asserted. See
  # looper/workers/go-hosted-vservice-resolver-questions.md.
  if [[ "$language" != "rust" ]]; then
    grep -q 'the query plane is per-principal and the predicate is not the caller'"'"'s to choose' "$c2s" \
    || die "record-egress host fixture ($language): the client-facing half carries no (spec.store_principal) predicate pin"
  fi

  assert_no_legacy_fixture_output "$output"
}

# install_record_write_guard_selftest drops the record write surface's (#163)
# self-test into the generated HOST output, next to the generated
# EgressRecordMap wrapper it drives in-process (a fake handler behind it, a fake
# authorizer in front): the durability floor, the tenant pin and Apply's per-op
# authorization, lock order and ack checks. It first asserts the guards were
# generated at all, because a wrapper without them compiles.
install_record_write_guard_selftest() {
  local output="$1"
  local language="$2"
  local s2s=""

  case "$language" in
    go)
      s2s="$(find "$output" -type f -path '*/servers/vservices/egressquery/egress_record_map.go' -print -quit)"
      ;;
    java)
      s2s="$(find "$output" -type f -path '*/servers/vservices/egressquery/EgressRecordMap.java' -print -quit)"
      ;;
    rust)
      s2s="$(find "$output" -type f -path '*/servers/vservices/egressquery/egress_record_map.rs' -print -quit)"
      ;;
  esac
  [[ -n "$s2s" ]] || die "record write surface ($language): generated EgressRecordMap wrapper not found under $output"
  local want
  for want in \
    "asks for a durability below the record type's declared floor RECORD_DURABILITY_LOCAL" \
    'acked the write below the durability the request required' \
    'is out of canonical lock order (record type full name, then key, each entry once)' \
    'is not at expected_revision; it changed since the caller read it' \
    'the merged entry is invalid' \
    'names a tenant other than the caller'"'"'s; the tenant boundary is not the caller'"'"'s to choose'; do
    grep -qF "$want" "$s2s" \
      || die "record write surface ($language): the generated EgressRecordMap carries no guard rendering '$want'"
  done

  case "$language" in
    go)
      cp "$SELFTESTS_SRC/go/record_write_guard_test.go" "$SELFTESTS_SRC/go/record_update_test.go" \
        "$SELFTESTS_SRC/record_update_vectors.json" "$(dirname "$s2s")/"
      ;;
    java)
      local dest
      dest="$(dirname "$(find "$output/src/main/java" -type f -path '*/chassis/grpcserver/AuthorizerBehaviorTest.java' -print -quit)")"
      [[ -d "$dest" ]] || die "record write surface (java): generated chassis/grpcserver package not found under $output"
      cp "$SELFTESTS_SRC/java/RecordWriteGuardTest.java" "$SELFTESTS_SRC/record_update_vectors.json" "$dest/"
      ;;
    rust)
      mkdir -p "$output/tests"
      cp "$SELFTESTS_SRC/rust/record_write_guard_test.rs" "$SELFTESTS_SRC/record_update_vectors.json" "$output/tests/"
      ;;
  esac
}

# install_tenant_record_route_selftest drops the tenant-record fixture's (#207)
# self-test into the generated HOST output, next to the generated
# TenantRecordMap wrapper it drives in-process: a call misrouted to tenant
# bbbbbbbb's instance (routed to another tenant, or carrying another tenant's
# entry) is refused, whoever the caller is, and never reaches the handler that
# stands for the store and its redo. It first asserts the route pin was
# generated at all, because a wrapper without it compiles.
install_tenant_record_route_selftest() {
  local output="$1"
  local language="$2"
  local s2s=""

  case "$language" in
    go) s2s="$(find "$output" -type f -path '*/servers/vservices/tquery/tenant_record_map.go' -print -quit)" ;;
    java) s2s="$(find "$output" -type f -path '*/servers/vservices/tquery/TenantRecordMap.java' -print -quit)" ;;
    rust) s2s="$(find "$output" -type f -path '*/servers/vservices/tquery/tenant_record_map.rs' -print -quit)" ;;
  esac
  [[ -n "$s2s" ]] || die "tenant-record fixture ($language): generated TenantRecordMap wrapper not found under $output"
  grep -qF "the tenant this call is routed to; a tenant's instance holds that tenant's entries only" "$s2s" \
    || die "tenant-record fixture ($language): the generated TenantRecordMap carries no route pin"

  case "$language" in
    go)
      cp "$SELFTESTS_SRC/go/tenant_record_route_test.go" "$(dirname "$s2s")/"
      ;;
    java)
      local dest
      dest="$(dirname "$(find "$output/src/main/java" -type f -path '*/chassis/grpcserver/AuthorizerBehaviorTest.java' -print -quit)")"
      [[ -d "$dest" ]] || die "tenant-record fixture (java): generated chassis/grpcserver package not found under $output"
      cp "$SELFTESTS_SRC/java/TenantRecordRouteTest.java" "$dest/"
      ;;
    rust)
      mkdir -p "$output/tests"
      cp "$SELFTESTS_SRC/rust/tenant_record_route_test.rs" "$output/tests/"
      ;;
  esac
}

# install_tenantroute_client_selftest drops the tenant-route fixture's (#170)
# client self-test (#258) into harbor's generated output, next to the generated
# typed CrewPeerService client it drives: S2S never crosses tenants, so a
# tenant's service calling with its own token is refused PERMISSION_DENIED,
# before anything is sent, when the call names another tenant, and a call
# naming none goes to its own tid; a /system service names the tenant it calls.
install_tenantroute_client_selftest() {
  local output="$1"
  local language="$2"
  local client="" routes_by_caller=""

  case "$language" in
    go)
      client="$(find "$output" -type f -path '*/s2sm/grpc/clients/services/crew/peer_service.go' -print -quit)"
      routes_by_caller="serviceconnection.CallerRouteTenant("
      ;;
    java)
      client="$(find "$output/src/main/java" -type f -path '*/s2sm/internal/grpc/clients/services/crew/CrewPeerServiceGrpcClient.java' -print -quit)"
      routes_by_caller="RouteTenant.forCaller("
      ;;
    rust)
      client="$(find "$output" -type f -path '*/s2sm/internal/grpc/clients/services/crew/peer_service.rs' -print -quit)"
      routes_by_caller="tenant_route::caller_route_tenant("
      ;;
    *) return 0 ;;
  esac
  [[ -n "$client" ]] || die "tenant-route fixture ($language): generated CrewPeerService client not found under $output"
  grep -qF "$routes_by_caller" "$client" \
    || die "tenant-route fixture ($language): the generated CrewPeerService client does not route by the caller's own tenant"

  case "$language" in
    go)
      cp "$SELFTESTS_SRC/go/tenant_route_client_test.go" "$(dirname "$client")/"
      ;;
    java)
      cp "$SELFTESTS_SRC/java/TenantRouteClientTest.java" "$(dirname "$client")/"
      ;;
    rust)
      mkdir -p "$output/tests"
      cp "$SELFTESTS_SRC/rust/tenant_route_client_test.rs" "$output/tests/"
      ;;
  esac
}

# install_productlayer_client_selftest drops the product-layer fixture's (#475)
# client self-test into the generated output of its side, next to the
# generated typed client it drives: the edge table of roadmap/PRODUCTS_LAYER.md
# at the client, before anything is sent. billing's drives meter's client
# (product ledger's: its own product and tenants in, another product and the
# platform refused) and hub's (the platform's: every layer in); hub's drives
# crew's (tenant-owned: a product refused, whatever tenant it names).
install_productlayer_client_selftest() {
  local output="$1"
  local language="$2"
  local self="$3"
  local target client="" guard=""

  case "$self" in
    billing) target=meter ;;
    hub) target=crew ;;
    *) return 0 ;;
  esac
  case "$language" in
    go)
      client="$(grep -rlF --include='*.go' "func New${target^}" "$output/s2sm/grpc/clients/services/$target" 2>/dev/null | head -1 || true)"
      guard="serviceconnection.NewLayerGuardConn("
      ;;
    java)
      client="$(find "$output/src/main/java" -type f -path "*/s2sm/internal/grpc/clients/services/$target/*GrpcClient.java" -print -quit)"
      guard="TargetLayer.guard("
      ;;
    rust)
      client="$(grep -rlF --include='*.rs' "${target^}" "$output/s2sm/internal/grpc/clients/services/$target" 2>/dev/null | grep -v '/mod\.rs$' | head -1 || true)"
      guard="target_layer::"
      ;;
    *) return 0 ;;
  esac
  [[ -n "$client" ]] || die "product-layer fixture ($language, $self): generated $target client not found under $output"
  # The client's package: the check may sit in any of its files.
  grep -rqF "$guard" "$(dirname "$client")" \
    || die "product-layer fixture ($language, $self): the generated $target client carries no layer check ($guard)"

  case "$language" in
    go)
      cp "$SELFTESTS_SRC/go/product_layer_${self}_client_test.go" "$(dirname "$client")/"
      ;;
    java)
      cp "$SELFTESTS_SRC/java/ProductLayer${self^}ClientTest.java" "$(dirname "$client")/"
      ;;
    rust)
      mkdir -p "$output/tests"
      cp "$SELFTESTS_SRC/rust/product_layer_${self}_client_test.rs" "$output/tests/"
      ;;
  esac
}

# install_tenant_record_c2s_selftest drops the tenant-record fixture's c2s
# reader self-test (#284) into the generated WRITER output, next to the
# generated client-facing record reader it drives in-process: a read goes to the
# caller's tid claim, never to a tid read off its namespace (which names the
# tenant), and a caller without the claim is refused. It first asserts the
# reader takes the tenant from the claim at all.
install_tenant_record_c2s_selftest() {
  local output="$1"
  local language="$2"
  local c2s=""

  local claim=""
  case "$language" in
    go)
      c2s="$(find "$output" -type f -path '*/s2sm/record_c2s.go' -print -quit)"
      claim='serviceconnection.CallerTenant(caller.Token().GetTid())'
      ;;
    java)
      c2s="$(find "$output/src/main/java" -type f -path '*/s2sm/TmessagingRecordsGeneratedHandler.java' -print -quit)"
      claim='RouteTenant.callerTenant(caller.getTid())'
      ;;
    rust)
      c2s="$(find "$output" -type f -path '*/s2sm/record_c2s.rs' -print -quit)"
      claim='tenant_route::caller_tenant(caller.tid())'
      ;;
  esac
  [[ -n "$c2s" ]] || die "tenant-record fixture ($language): the generated c2s record reader of tmessaging was not found under $output"
  grep -qF "$claim" "$c2s" \
    || die "tenant-record fixture ($language): the generated c2s record reader does not take the caller's tenant from its tid claim"

  case "$language" in
    go)
      cp "$SELFTESTS_SRC/go/tenant_record_c2s_test.go" "$(dirname "$c2s")/"
      ;;
    java)
      cp "$SELFTESTS_SRC/java/TenantRecordC2STest.java" "$(dirname "$c2s")/"
      ;;
    rust)
      # Generated beside the reader (#[cfg(test)] record_c2s_tenant_tests),
      # run by run_rust_spiffe_self_tests' cargo test, which checks they ran.
      grep -qF 'mod record_c2s_tenant_tests' "$c2s" \
        || die "tenant-record fixture (rust): the generated c2s record reader carries no tenant self-test"
      ;;
  esac
}

# assert_tenantrecord_config_push checks that the tenant-record fixture's
# tenant-owned record store (tstratum) holds a config push publisher of every
# owner its registry gives a tenant_slice_field (tmessaging, field 1; #927),
# fed from its own configpush.TenantSliceRecord entries ((spec.record_store)
# .config_push), and that the writer, no record store, holds none.
assert_tenantrecord_config_push() {
  local output="$1"
  local language="$2"
  local self="$3"
  local file="" want owner feed feedfile
  case "$language" in
    java)
      file="$(find "$output" -type f -path '*/s2sm/ServiceManager.java' -print -quit)"
      want='new ConfigPushPublisher(configPushOwners,'
      owner='configPushOwners.put(1, "tmessaging");'
      feed='configPushFeed = new ConfigPushFeed(configPushPublisher, () -> {'
      feedfile="$file"
      ;;
    go)
      file="$(find "$output" -type f -path '*/s2sm/configpush_publisher.go' -print -quit)"
      want='func (sm *ServiceManager) ConfigPushPublisher() *configpush.Publisher'
      owner='1: "tmessaging",'
      feed='plane.WatchTenantSliceRecordChanges(nil,'
      feedfile="$file"
      ;;
    rust)
      file="$(find "$output" -type f -path '*/s2sm/config_push_publisher.rs' -print -quit)"
      want='configpush::Publisher::new(owners(), opener)'
      owner='(1, "tmessaging".to_string()),'
      feed='self.config_push_publisher.feed(watch);'
      feedfile="$(dirname "$file")/mod.rs"
      ;;
    *) return 0 ;;
  esac
  if [[ "$self" == "tstratum" ]]; then
    [[ -n "$file" ]] && grep -qF "$want" "$file" && grep -qF "$owner" "$file" \
      || die "tenant-record fixture ($language): the record store holds no config push publisher of tmessaging's slice 1"
    grep -qF "$feed" "$feedfile" \
      || die "tenant-record fixture ($language): the record store does not feed its publisher from configpush.TenantSliceRecord"
    # A store implemented outside tacplus reads its owners from codegen-config.json.
    if [[ "$language" == "java" ]]; then
      python3 -I -c 'import json, sys; sys.exit(json.load(open(sys.argv[1])).get("configPushOwners") != [{"sliceField": 1, "owner": "tmessaging"}])' \
        "$output/proto-annotated/codegen-config.json" \
        || die "tenant-record fixture (java): codegen-config.json lists no configPushOwners of tmessaging's slice 1"
    fi
  elif [[ -n "$file" ]] && grep -qF "$want" "$file"; then
    die "tenant-record fixture ($language): $self is no record store but holds a config push publisher"
  fi
}

# assert_tenantrecord_client_routed checks that the tenant-record fixture's
# WRITER (tmessaging) pools the record store per tenant: before #207 its plane
# client was one pool over every tenant's instance and sent each call to
# whichever answered first.
assert_tenantrecord_client_routed() {
  local output="$1"
  local language="$2"

  case "$language" in
    go)
      grep -rqF 'NewTenantDynamic("tstratum"' "$output/s2sm" \
        || die "tenant-record fixture (go): tmessaging's record store client is not pooled per tenant"
      ;;
    java)
      grep -rqF 'TenantConnections("tstratum"' "$output/src/main/java" \
        || die "tenant-record fixture (java): tmessaging's record store client is not pooled per tenant"
      ;;
    rust)
      grep -rqF 'let tstratum_sc = Arc::new(ServiceConnection::new_tenant_routed(' "$output/s2sm" \
        || die "tenant-record fixture (rust): tmessaging's record store client is not pooled per tenant"
      ;;
  esac
}

assert_recordegress_output() {
  local output="$1"
  local language="$2"
  local api="" records="" abort_re=""

  case "$language" in
    go)
      api="$(find "$output" -type f -path '*/servers/services/egressvault/egress_vault_api.go' -print -quit)"
      records="$(find "$output" -type f -path '*/servers/services/egressvault/records.go' -print -quit)"
      abort_re='os\.Exit\(1\)'
      ;;
    java)
      api="$(find "$output" -type f -name 'EgressVaultApi.java' -print -quit)"
      records="$(find "$output" -type f -name 'EgressvaultRecords.java' -print -quit)"
      abort_re='Runtime\.getRuntime\(\)\.halt\(1\)'
      ;;
    rust)
      api="$(find "$output" -type f -path '*/servers/services/egressvault/egress_vault_api.rs' -print -quit)"
      records="$(find "$output" -type f -path '*/servers/services/egressvault/records.rs' -print -quit)"
      abort_re='std::process::abort\(\)'
      ;;
    *)
      die "record-egress fixture: unsupported language: $language"
      ;;
  esac

  [[ -n "$api" ]] || die "record-egress fixture ($language): generated EgressVaultApi wrapper not found under $output"
  # The CLIENT-FACING record read plane. It is emitted only because egressvault
  # declares (spec.record_read).c2s, and that declaration was REFUSED for a Go
  # target until the Go egress filters landed — so its presence here is the
  # closed refusal, not decoration. It covers BOTH record types: the tenant-scoped
  # VaultRow, whose read is granted by s2s_read, and the PRIVATE VaultSecretRow,
  # which is forbidden to declare s2s_read and whose c2s read at
  # C2S_SCOPE_PRINCIPAL is therefore the only read it has.
  [[ -n "$records" ]] || die "record-egress fixture ($language): the generated client-facing record reader is missing under $output (the (spec.record_read).c2s plane was not emitted)"

  # THE PRIVATE RECORD HAS NO PEER-FACING READ. This is the assertion the whole
  # private/s2s split rests on, and it is made against the emitted PROTO rather
  # than against any one language's wrapper, because that is where the decision
  # is taken: record_map.go skips a (spec.record).private type when it renders
  # the plane's S2S half, so all three backends agree with no per-language check.
  # The C2S half, which carries the user token the owner pin binds to, must still
  # carry the same type's full lifecycle — the paired control, so a change that
  # suppressed the type everywhere fails here too.
  local plane
  plane="$(find "$output" -type f -name 'egressquery.proto' -print -quit)"
  [[ -n "$plane" ]] || die "record-egress fixture ($language): the generated record query plane proto was not found under $output"
  python3 - "$plane" "$language" <<'PLANE_PY' || die "record-egress fixture ($language): record query plane private/s2s split assertion failed"
import re, sys
path, language = sys.argv[1], sys.argv[2]
text = open(path).read()
bodies = {}
for m in re.finditer(r'^service (\w+) \{(.*?)^\}', text, re.S | re.M):
    bodies[m.group(1)] = m.group(2)
for want in ("EgressRecordMap", "EgressRecordQuery"):
    if want not in bodies:
        sys.exit("record-egress fixture (%s): service %s missing from %s" % (language, want, path))
s2s = re.findall(r'\brpc (\w+)\(', bodies["EgressRecordMap"])
c2s = re.findall(r'\brpc (\w+)\(', bodies["EgressRecordQuery"])
leaked = [r for r in s2s if "VaultSecretRow" in r]
if leaked:
    sys.exit("record-egress fixture (%s): the S2S half (EgressRecordMap) emits %d read rpc(s) for the PRIVATE "
             "record VaultSecretRow (%s); a peer calls that surface with its own service identity, so the owner "
             "pin has no caller principal and every named service could read every principal's rows"
             % (language, len(leaked), ", ".join(leaked)))
if not [r for r in s2s if "VaultRow" in r]:
    sys.exit("record-egress fixture (%s): the S2S half emits no read rpc for the TENANT-SCOPED record VaultRow; "
             "the private skip has over-reached" % language)
# 9: Create/Update/Delete query, Count, Sample, List, Watch, SubscribeCount, and
# Get<T>Rows, the direct read beside the result set.
if len([r for r in c2s if "VaultSecretRow" in r]) != 9:
    sys.exit("record-egress fixture (%s): the C2S half (EgressRecordQuery) must keep the private record's full "
             "9-rpc query lifecycle (it carries a user token for the pin to bind to); found %d"
             % (language, len([r for r in c2s if "VaultSecretRow" in r])))
# THE PRIVATE RECORD'S KEY IS ON ITS FILTER. A record's key is folded into
# <T>Filter when it declares (spec.record).s2s_read - and a private record is
# forbidden to declare one, so the fold is gated on `private` as well. Without
# it the generated point read compiles against a criterion that is never
# emitted, which is the second of the two gaps that made this shape
# unimplementable. Asserted on the emitted proto, like the split above, because
# that is where the decision is taken.
filters = dict((m.group(1), m.group(2)) for m in
               re.finditer(r'^message (\w+Filter) \{(.*?)^\}', text, re.S | re.M))
for msg, key in (("VaultSecretRowFilter", "secret_id"), ("VaultRowFilter", "row_id")):
    if msg not in filters:
        sys.exit("record-egress fixture (%s): %s missing from %s" % (language, msg, path))
    if not re.search(r'\b%s\s*=' % key, filters[msg]):
        sys.exit("record-egress fixture (%s): %s carries no %s criterion, so the generated point read by key "
                 "has no filter field to set" % (language, msg, key))
PLANE_PY

  local n
  # api 6: two pinned seams over the private row (GetVaultSecretMaterial) plus
  # the namespace backstop on each of the four VaultRow seams. records 6: the
  # namespace backstop on each of the four generated seams (GetVaultRow,
  # GetVaultRowPage, GetVaultSecretRow, GetVaultSecretRowPage) plus the
  # private-owner backstop on the two that carry the PRIVATE row. A principal
  # MISMATCH drops the row and proceeds, so it contributes no abort — only the
  # namespace pin and the private-owner pin abort.
  #
  # Rust adds 4 more in the SAME file: EgressVaultApi is a service_c2s service,
  # so its user RPCs are auto-exposed as MCP tools, and Rust emits that tool
  # dispatch into the wrapper file rather than beside it. The tool call serves
  # the row itself, so each dispatch seam carries the same backstop its gRPC
  # twin does — call_get_vault_row_summary (namespace),
  # call_get_vault_secret_material (namespace + private owner) and
  # call_list_vault_rows_paged (namespace, over the page the tool returns).
  # GetVaultStatus is auto-exposed too and adds none, because its response
  # carries no pinned row; WatchVaultRows is not a tool at all (a server-
  # streaming read has no tool-call frame), which is why this is +4 and not +5.
  local api_aborts=6
  if [[ "$language" == "rust" ]]; then
    api_aborts=10
  fi
  for pair in "$api:$api_aborts" "$records:6"; do
    local f="${pair%:*}" want="${pair##*:}"
    n="$(grep -cE "$abort_re" "$f" || true)"
    [[ "$n" == "$want" ]] \
      || die "record-egress fixture ($language): expected $want egress backstop aborts in $f, found $n (fewer means a seam lost its filter; more means it was spliced onto a method whose response carries no pinned row)"
  done

  # The retired `linked` claim (#171): nothing generated reads it — not the
  # namespace backstop on any seam, not a token or caller accessor. A token that
  # still carries one is not widened by it (the record write guard self-tests
  # drive that); this keeps the claim from coming back in one language.
  # linked_claim_readers (cross-test/lib/retired-claims.sh) excludes build
  # output inside $output and descriptor string literals, not the work root.
  local linked_hits
  linked_hits="$(linked_claim_readers "$output")"
  [[ -z "$linked_hits" ]] \
    || die "record-egress fixture ($language): the generated output under $output still reads the retired linked claim (#171):
$linked_hits"

  # The fourth caller shape: a SERVICE identity reading the private record with
  # no delegated (act) claim is refused, rather than pinned against an empty
  # owner that would match a row by accident. It lands on the hand-written c2s
  # rpc AND on the two generated seams over the private row, which is what the
  # private record's own (spec.record_read).c2s buys: the same refusal, emitted
  # rather than written. Rust's +1 on the api is the auto-exposed MCP tool
  # dispatch again: the tool that serves the private record refuses a delegated
  # caller with no act claim exactly as its gRPC twin does, so a tool call cannot
  # reach the row by a path the rpc would have closed.
  local want_act api_act=1
  if [[ "$language" == "rust" ]]; then
    api_act=2
  fi
  for pair in "$api:$api_act" "$records:2"; do
    local f="${pair%:*}"
    want_act="${pair##*:}"
    n="$(grep -c 'reads a private record and requires a delegated caller identity (act claim)' "$f" || true)"
    [[ "$n" == "$want_act" ]] \
      || die "record-egress fixture ($language): expected $want_act delegated-identity refusals in $f, found $n"
  done

  # The matching and mismatched caller shapes, spelled out: the row is kept when
  # the caller's namespace matches and the process aborts when it does not. The
  # operator-facing diagnostic is one contract stated once in three generators —
  # a language that reworded it has drifted on the only surface observable from
  # outside the process.
  grep -q 'FATAL: (spec.store_namespace) backstop fired' "$api" \
    || die "record-egress fixture ($language): the namespace backstop diagnostic is missing from $api"
  grep -q 'FATAL: (spec.record).private backstop fired' "$api" \
    || die "record-egress fixture ($language): the private-owner backstop diagnostic is missing from $api"

  # THE PRIVATE RECORD'S READER DIALS THE OTHER HALF OF THE PLANE. This is the
  # first of the two gaps that made a private record's c2s read unimplementable:
  # the typed reader's client was the plane's S2S half for every record, and
  # record_map.go emits no rpcs there for a private type, so the reader compiled
  # against methods that do not exist. A private record reads the C2S half, which
  # keeps the type's full lifecycle because it carries the user token the owner
  # pin binds to; a tenant-scoped record still reads the S2S half. Asserted in
  # Rust alone because the typed reader is a Rust surface: Go and Java generate
  # the wrapper and the Handler interface for this plane, not its data path.
  # The typed record readers over the two records' stored rows, one per
  # (spec.record_read), each borrowing the plane half its record needs: the
  # S2S half for the tenant-scoped VaultRow, the C2S half for the private
  # VaultSecretRow. Go and Java emit the same readers as Rust (2026-10-14).
  if [[ "$language" == "go" ]]; then
    local go_readers
    go_readers="$(find "$output" -type f -path '*/s2sm/record_readers.go' -print -quit)"
    [[ -n "$go_readers" ]] || die "record-egress fixture (go): the typed record readers file was not generated under $output"
    grep -q 'type VaultRowRecordReader struct {' "$go_readers" && grep -A1 'type VaultRowRecordReader struct {' "$go_readers" | grep -q 'EgressRecordMapClient' \
      || die "record-egress fixture (go): VaultRowRecordReader must read the plane's S2S half (EgressRecordMapClient)"
    grep -A1 'type VaultSecretRowRecordReader struct {' "$go_readers" | grep -q 'EgressRecordQueryClient' \
      || die "record-egress fixture (go): VaultSecretRowRecordReader must read the plane's C2S half (EgressRecordQueryClient)"
  fi
  # The generated handler behind the client-facing plane: the author writes
  # nothing for EgressvaultRecords. Go and Java emit it like Rust (2026-10-14),
  # and their Handler aggregate carries no getter for it.
  if [[ "$language" == "go" ]]; then
    local go_c2s
    go_c2s="$(find "$output" -type f -path '*/s2sm/record_c2s.go' -print -quit)"
    [[ -n "$go_c2s" ]] || die "record-egress fixture (go): the generated record read plane handler was not generated under $output"
    grep -q 'func (g \*EgressvaultRecordsGeneratedHandler) GetVaultSecretRowPage(' "$go_c2s" \
      || die "record-egress fixture (go): the generated plane handler lacks GetVaultSecretRowPage"
    ! grep -q 'EgressvaultRecordsGrpcImpl()' "$(dirname "$go_c2s")/handler.go" \
      || die "record-egress fixture (go): the author's Handler must not carry a getter for the generated record read plane"
  fi
  if [[ "$language" == "java" ]]; then
    local java_c2s
    java_c2s="$(find "$output" -type f -path '*/s2sm/EgressvaultRecordsGeneratedHandler.java' -print -quit)"
    [[ -n "$java_c2s" ]] || die "record-egress fixture (java): EgressvaultRecordsGeneratedHandler.java was not generated under $output"
    ! grep -q 'getEgressvaultRecordsGrpcImpl()' "$(dirname "$java_c2s")/Handler.java" \
      || die "record-egress fixture (java): the author's Handler must not carry a getter for the generated record read plane"
  fi
  if [[ "$language" == "java" ]]; then
    local java_reader
    java_reader="$(find "$output" -type f -path '*/s2sm/VaultRowRecordReader.java' -print -quit)"
    [[ -n "$java_reader" ]] || die "record-egress fixture (java): VaultRowRecordReader.java was not generated under $output"
    grep -q 'EgressRecordMapGrpcClient client;' "$java_reader" \
      || die "record-egress fixture (java): VaultRowRecordReader must read the plane's S2S half (EgressRecordMapGrpcClient)"
    java_reader="$(find "$output" -type f -path '*/s2sm/VaultSecretRowRecordReader.java' -print -quit)"
    [[ -n "$java_reader" ]] || die "record-egress fixture (java): VaultSecretRowRecordReader.java was not generated under $output"
    grep -q 'EgressRecordQueryGrpcClient client;' "$java_reader" \
      || die "record-egress fixture (java): VaultSecretRowRecordReader must read the plane's C2S half (EgressRecordQueryGrpcClient)"
  fi
  if [[ "$language" == "rust" ]]; then
    local readers
    readers="$(find "$output" -type f -path '*/s2sm/record_readers.rs' -print -quit)"
    [[ -n "$readers" ]] || die "record-egress fixture (rust): the typed record readers file was not generated under $output"
    python3 - "$readers" <<'READERS_PY' || die "record-egress fixture (rust): record reader plane-half assertion failed"
import re, sys
path = sys.argv[1]
text = open(path).read()
want = {"VaultRowRecordReader": "EgressRecordMapGrpcClient",
        "VaultSecretRowRecordReader": "EgressRecordQueryGrpcClient"}
for struct, client in want.items():
    m = re.search(r"pub struct %s<'a> \{\s*client: &'a (\w+)," % struct, text)
    if not m:
        sys.exit("record-egress fixture (rust): %s was not generated in %s" % (struct, path))
    if m.group(1) != client:
        sys.exit("record-egress fixture (rust): %s borrows %s, expected %s "
                 "(a private record reads the plane's C2S half; every other record reads its S2S half)"
                 % (struct, m.group(1), client))
for client in set(want.values()):
    if ("::%s;" % client) not in text:
        sys.exit("record-egress fixture (rust): %s is used but never imported in %s" % (client, path))
READERS_PY
  fi

  # PAIRED CONTROL: GetVaultStatus returns no record rows, so it must carry no
  # filter. Asserted structurally by the exact counts above; asserted by name
  # here so the failure says which method went wrong.
  grep -q 'GetVaultStatus\|getVaultStatus\|get_vault_status' "$api" \
    || die "record-egress fixture ($language): the ungated control method is missing from $api"

  assert_no_legacy_fixture_output "$output"
}

# The fixtures are independent builds, and run one after another they took
# 2h26m of a 2h55m gate run (tacplus#812). Unless --jobs is 1, every language of
# every fixture runs as a job of its own, this script with --language and
# --fixture, on a pool of workers bounded by the CPUs; each job's output is
# printed whole, labelled with its language and fixture. The fixture blocks
# below then build nothing in this process, and the parity checks read the
# jobs' main fixtures from the shared work root.
# Shard $3 (LANGUAGE/FIXTURE[/SIDE]): this script on that language, fixture and
# build, its Rust built in the cargo directory $1. separate-cargo-target: cargo
# locks its target directory for a whole build, so shards running at once
# sharing one would build Rust one at a time. A cold one costs a shard about 16
# CPU-minutes more than a warm one. With sccache (cross-test/lib/sccache.sh,
# tacplus#979) the shards share their dependencies through its cache, and no
# directory is copied. Without it only rust/base builds the dependencies: once
# it passed, its directory is copied to the seed $2, and a cargo directory's
# first other Rust shard starts from a copy of that (several GB each, #977).
# Either way the other Rust shards start after rust/base: the chassis crates'
# self-tests it ran are not run again in a fixture that renders them the same
# (rust_selftest_reused), and which shard runs them, and so names their
# failure, must not depend on the order the shards ran in. With $4 true a Rust
# shard waits for rust/base (the pool below runs it beside the others);
# otherwise rust/base has passed (`just gates` runs it first).
current_generation_shard() {
  local cargo_target="$1" cargo_seed="$2" job="$3" wait="$4"
  local language="${job%%/*}" fixture="${job#*/}" side=()
  if [[ "$fixture" == */* ]]; then
    side=(--side "${fixture#*/}")
    fixture="${fixture%%/*}"
  fi
  if [[ "$language" == rust && "$fixture" != base ]]; then
    until [[ -e "$WORK_ROOT/rust-base.passed" ]]; do
      [[ "$wait" == true ]] || { echo "rust/base has not passed: its self-tests are not reused" >&2; return 1; }
      [[ ! -e "$WORK_ROOT/rust-base.failed" ]] || { echo "rust/base failed: its self-tests are not reused" >&2; return 1; }
      sleep 5
    done
    if ! sccache_active && [[ ! -e "$cargo_target/.seeded" ]]; then
      echo "==> Copying the Rust dependencies rust/base built"
      rm -rf "$cargo_target"
      cp -a "$cargo_seed" "$cargo_target"
    fi
  fi
  local keep=()
  [[ "$KEEP" != true ]] || keep=(--keep)
  # Maven's own locks of its local repository are per JVM: shards resolving
  # the same artifact at once need its file locks.
  MAVEN_ARGS="${MAVEN_ARGS:-} -Daether.syncContext.named.factory=file-lock -Daether.syncContext.named.nameMapper=file-gav" \
    TACPLUS_CROSS_TEST_CARGO_TARGET="$cargo_target" bash "$0" --language "$language" --fixture "$fixture" "${side[@]}" \
    --workdir "$WORK_ROOT" --tacplus "$TACPLUS_BIN" "${keep[@]}" \
    || { [[ "$job" != rust/base ]] || : >"$WORK_ROOT/rust-base.failed"; return 1; }
  [[ "$job" == rust/base ]] || return 0
  if ! sccache_active; then
    rm -rf "$cargo_seed"
    cp -a "$cargo_target" "$cargo_seed"
    : >"$cargo_target/.seeded"
    : >"$cargo_seed/.seeded"
  fi
  : >"$WORK_ROOT/rust-base.passed"
}

# A shard of `just gates`, in the cargo directory of its slot.
if [[ -n "$SHARD" && "$SHARD" != checks ]]; then
  current_generation_shard "$CROSS_TEST_CARGO_TARGET" "$WORK_ROOT/cargo-seed" "$SHARD" false
  exit 0
fi

if [[ -z "$FIXTURE_FILTER" && -z "$JOBS" ]]; then
  JOBS="$(parallel_jobs_cpus)"
fi
if [[ -z "$FIXTURE_FILTER" && "$JOBS" -gt 1 ]]; then
  # Worker 1 keeps the shared cargo directory, which the gates after this one
  # reuse; worker N its own, -N.
  cargo_seed="$CROSS_TEST_CARGO_TARGET-seed"
  current_generation_job() {
    local worker="$1" job="$2"
    local cargo_target="$CROSS_TEST_CARGO_TARGET"
    ((worker == 1)) || cargo_target="$CROSS_TEST_CARGO_TARGET-$worker"
    current_generation_shard "$cargo_target" "$cargo_seed" "$job" true
  }
  # rust/base first, the other Rust jobs last: a worker that claims one waits
  # for rust/base, so the workers run Go's and Java's jobs meanwhile.
  fixture_jobs=()
  rust_jobs=()
  while read -r job _; do
    if [[ "$job" == rust/* && "$job" != rust/base ]]; then
      rust_jobs+=("$job")
    else
      fixture_jobs+=("$job")
    fi
  done < <(current_generation_shards)
  ((${#rust_jobs[@]} == 0)) || fixture_jobs+=("${rust_jobs[@]}")
  echo "==> Running ${#fixture_jobs[@]} fixture builds, $JOBS at once"
  rm -f "$WORK_ROOT/rust-base.failed" "$WORK_ROOT/rust-base.passed"
  # In the background and waited for: run as the left side of || its jobs'
  # runner would lose set -e (cross-test/lib/parallel-jobs.sh).
  parallel_jobs_run "$JOBS" "$WORK_ROOT/jobs" current_generation_job "${fixture_jobs[@]}" &
  pool_rc=0
  wait "$!" || pool_rc=$?
  for ((worker = 2; worker <= JOBS; worker++)); do
    rm -rf "$CROSS_TEST_CARGO_TARGET-$worker"
  done
  rm -rf "$cargo_seed"
  ((pool_rc == 0)) || exit "$pool_rc"
  FIXTURES_BUILT=true
fi

for language in $(fixture_languages base); do
  dir="$WORK_ROOT/$language"
  log="$WORK_ROOT/$language.log"
  rm -rf "$dir"
  write_config "$dir" "$language"

  echo "==> Generating $language cross-test fixture"
  if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$PROTO_SRC" >"$log" 2>&1); then
    tail -120 "$log" >&2 || true
    die "$language generation failed; log: $log"
  fi
  output_root="$(resolve_output_root "$dir/tacplus")"
  assert_no_legacy_fixture_output "$dir/tacplus"
  assert_spiffe_soundness "$dir/tacplus"
  assert_current_output "$output_root" "$language" "$dir/tacplus"
  assert_extraction_output "$output_root" "$language"
  install_extraction_selftest "$output_root" "$language"
  install_json_key_selftest "$output_root" "$language"
  install_json_decode_selftest "$output_root" "$language"
  install_signin_selftest "$output_root" "$language"
  echo "==> Compiling $language cross-test fixture"
  compile_current_output "$output_root" "$language" "$dir/tacplus"
  if [[ "$language" == go ]]; then
    assert_go_keepalive_test_passed "$dir/go-test.json"
    for test in TestDecodeProbeSharedJSONCases TestDecodeProbeFromJSONRefusesInvalidUTF8 TestDecodeProbeFromJSONRefusesALongDigitStringQuickly TestDecodeProbeFromJSONRoundsAFloat32NumberOnce TestDecodeProbeFromJSONReadsNaNInFloatWrappers TestDecodeProbeToJSONWritesNamesAndNumbersNotPlaceholders TestDecodeProbeYAMLAndTOMLWriteEnumsAsNames; do
      assert_go_test_passed "$dir/go-test.json" "$test" "main fixture (go)"
    done
  fi
  if [[ "$language" == rust ]]; then
    for test in decode_probe_agrees_with_the_shared_json_cases decode_probe_from_json_refuses_invalid_utf8 decode_probe_from_json_refuses_a_long_digit_string_quickly decode_probe_from_json_rounds_a_float32_number_twice decode_probe_from_json_refuses_nan_in_a_float_wrapper decode_probe_to_json_round_trips_and_refuses_an_undeclared_value; do
      assert_rust_test_passed "$dir/rust-test.log" "$test" "main fixture (rust)"
    done
  fi
  echo "    PASS $language"
  prune_fixture "$dir" "$output_root" keep-sources
done
# The base fixture ran the keepalive test; the rest skip it (#841).
GO_KEEPALIVE_TEST_SKIP=true

# The model languages build the base fixture's model only, here unless the
# run's jobs built it.
if [[ "${FIXTURES_BUILT:-}" == true || ( -n "$FIXTURE_FILTER" && "$FIXTURE_FILTER" != base ) ]]; then
  model_languages=()
fi
for language in "${model_languages[@]}"; do
  command -v npm >/dev/null || die "npm is required for the $language model"
  dir="$WORK_ROOT/$language"
  log="$WORK_ROOT/$language.log"
  rm -rf "$dir"
  write_config "$dir" "$language"

  echo "==> Generating $language cross-test model"
  if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$PROTO_SRC" >"$log" 2>&1); then
    tail -120 "$log" >&2 || true
    die "$language generation failed; log: $log"
  fi
  output_root="$(resolve_output_root "$dir/tacplus")"
  assert_current_output "$output_root" "$language" "$dir/tacplus"
  echo "==> Compiling $language cross-test model"
  compile_current_output "$output_root" "$language" "$dir/tacplus"
  echo "    PASS $language"
  prune_fixture "$dir" "$output_root"
done

# Config-defaults cross-language parity: for every proto message that has
# spec.default_int / spec.default_string / etc. annotations, verify that
# ALL three full-service languages generated the exact same set of DEFAULT_*
# constants. A language that silently omits a default (the health_probe_port
# incident: go defaulted 8444, java/rust did not) is a build-failing gap.
# This check runs only when all three languages were generated.
assert_config_defaults_parity() {
  local work_root="$1"

  echo "==> Checking config defaults parity across go, java, rust"

  # Extract DEFAULT constant names from each language's generated grpcconfig helpers,
  # normalized to UPPER_SNAKE_CASE for comparison.
  extract_go_defaults() {
    local helpers
    helpers="$(find "$work_root/go" -type f -name 'helpers.go' -path '*/grpcconfig/*' -print -quit)"
    [[ -n "$helpers" ]] || die "parity: missing Go grpcconfig helpers.go"
    grep -oE 'Default[A-Za-z]+' "$helpers" | grep -v 'func\|Defaults' | sort -u | while read -r name; do
      # PascalCase -> UPPER_SNAKE_CASE: DefaultHealthProbePort -> DEFAULT_HEALTH_PROBE_PORT
      echo "$name" | sed -E 's/([a-z])([A-Z])/\1_\2/g; s/([A-Z]+)([A-Z][a-z])/\1_\2/g' | tr '[:lower:]' '[:upper:]'
    done | sort -u
  }
  extract_java_defaults() {
    local helpers
    helpers="$(find "$work_root/java" -type f -name 'Helpers.java' -path '*/grpcconfig/*' -print -quit)"
    [[ -n "$helpers" ]] || die "parity: missing Java grpcconfig Helpers.java"
    grep -oE 'DEFAULT_[A-Z_]+' "$helpers" | sort -u
  }
  extract_rust_defaults() {
    local helpers
    helpers="$(find "$work_root/rust" -type f -name 'helpers.rs' -path '*/grpcconfig/*' -print -quit)"
    [[ -n "$helpers" ]] || die "parity: missing Rust grpcconfig helpers.rs"
    grep -oE 'DEFAULT_[A-Z_]+' "$helpers" | sort -u
  }

  local go_defaults java_defaults rust_defaults
  go_defaults="$(extract_go_defaults)"
  java_defaults="$(extract_java_defaults)"
  rust_defaults="$(extract_rust_defaults)"

  local go_file java_file rust_file
  go_file="$(mktemp)"
  java_file="$(mktemp)"
  rust_file="$(mktemp)"
  printf '%s\n' "$go_defaults" > "$go_file"
  printf '%s\n' "$java_defaults" > "$java_file"
  printf '%s\n' "$rust_defaults" > "$rust_file"

  local failed=false

  # Compare go vs java
  local go_only_vs_java java_only_vs_go
  go_only_vs_java="$(comm -23 "$go_file" "$java_file")"
  java_only_vs_go="$(comm -13 "$go_file" "$java_file")"
  if [[ -n "$go_only_vs_java" ]]; then
    echo "PARITY FAILURE: defaults in Go but not Java:" >&2
    echo "$go_only_vs_java" | sed 's/^/  /' >&2
    failed=true
  fi
  if [[ -n "$java_only_vs_go" ]]; then
    echo "PARITY FAILURE: defaults in Java but not Go:" >&2
    echo "$java_only_vs_go" | sed 's/^/  /' >&2
    failed=true
  fi

  # Compare go vs rust
  local go_only_vs_rust rust_only_vs_go
  go_only_vs_rust="$(comm -23 "$go_file" "$rust_file")"
  rust_only_vs_go="$(comm -13 "$go_file" "$rust_file")"
  if [[ -n "$go_only_vs_rust" ]]; then
    echo "PARITY FAILURE: defaults in Go but not Rust:" >&2
    echo "$go_only_vs_rust" | sed 's/^/  /' >&2
    failed=true
  fi
  if [[ -n "$rust_only_vs_go" ]]; then
    echo "PARITY FAILURE: defaults in Rust but not Go:" >&2
    echo "$rust_only_vs_go" | sed 's/^/  /' >&2
    failed=true
  fi

  rm -f "$go_file" "$java_file" "$rust_file"

  if [[ "$failed" == true ]]; then
    die "config defaults parity check failed — a language is missing defaults that another has"
  fi

  echo "    PASS config defaults parity ($(echo "$go_defaults" | wc -l | tr -d ' ') constants matched across go/java/rust)"
}

# Config-defaults BEHAVIORAL parity: verify that each language's generated
# defaults function actually SETS every field that has a DEFAULT_* constant.
# The constant-name parity above catches "constant missing"; this check catches
# "constant generated but defaults function never applies it" — the exact
# dead-code class that left health_probe_port at 0 on the live fleet.
assert_config_defaults_behavioral() {
  local work_root="$1"

  echo "==> Checking config defaults BEHAVIORAL parity across go, java, rust"

  # For each language, extract field names that are SET inside the defaults
  # function (not just declared as constants). This proves the generated code
  # would actually apply the default at runtime.

  # Go: ConfigDefaults function body contains "v.FieldName = ..." or, for a
  # sub-message, "XDefaults(v.FieldName)" (applied in place, possibly cross-package)
  extract_go_defaults_applied() {
    local helpers
    helpers="$(find "$work_root/go" -type f -name 'helpers.go' -path '*/grpcconfig/*' -print -quit)"
    [[ -n "$helpers" ]] || die "behavioral: missing Go grpcconfig helpers.go"
    # Extract field assignments inside ConfigDefaults: "v.SomeName = ..."
    sed -n '/^func ConfigDefaults/,/^func /p' "$helpers" \
      | { grep -oE 'v\.[A-Z][A-Za-z]+ =|Defaults\(v\.[A-Z][A-Za-z]+\)' || true; } \
      | sed -E 's/^v\.//; s/ =$//; s/^.*Defaults\(v\.//; s/\)$//' \
      | sort -u
  }

  # Java: configDefaults function body contains "builder.setSomeName(...)"
  extract_java_defaults_applied() {
    local helpers
    helpers="$(find "$work_root/java" -type f -name 'Helpers.java' -path '*/grpcconfig/*' -print -quit)"
    [[ -n "$helpers" ]] || die "behavioral: missing Java grpcconfig Helpers.java"
    # Extract setter calls inside configDefaults: "builder.setSomeName(...)"
    sed -n '/public static.*configDefaults/,/^[[:space:]]*public static/p' "$helpers" \
      | grep -oE 'builder\.set[A-Z][A-Za-z]+' \
      | sed 's/builder\.set//' \
      | sort -u
  }

  # Rust: config_defaults function body contains "msg.some_name = ..." or, for a
  # sub-message, "if let Some(ref mut v) = msg.some_name { ... }" (applied in place)
  extract_rust_defaults_applied() {
    local helpers
    helpers="$(find "$work_root/rust" -type f -name 'helpers.rs' -path '*/grpcconfig/*' -print -quit)"
    [[ -n "$helpers" ]] || die "behavioral: missing Rust grpcconfig helpers.rs"
    # Extract field assignments inside config_defaults: "msg.some_name = ..."
    sed -n '/pub fn config_defaults/,/^pub fn /p' "$helpers" \
      | { grep -oE 'msg\.[a-z_]+ =|ref mut v\) = msg\.[a-z_]+' || true; } \
      | sed -E 's/^ref mut v\) = //; s/^msg\.//; s/ =$//' \
      | sort -u
  }

  # Normalize field names to UPPER_SNAKE_CASE for cross-language comparison.
  pascal_to_upper_snake() {
    sed -E 's/([a-z])([A-Z])/\1_\2/g; s/([A-Z]+)([A-Z][a-z])/\1_\2/g' | tr '[:lower:]' '[:upper:]'
  }
  snake_to_upper() {
    tr '[:lower:]' '[:upper:]'
  }

  local go_applied java_applied rust_applied
  go_applied="$(extract_go_defaults_applied | pascal_to_upper_snake | sort -u)"
  java_applied="$(extract_java_defaults_applied | pascal_to_upper_snake | sort -u)"
  rust_applied="$(extract_rust_defaults_applied | snake_to_upper | sort -u)"

  local go_file java_file rust_file
  go_file="$(mktemp)"
  java_file="$(mktemp)"
  rust_file="$(mktemp)"
  printf '%s\n' "$go_applied" > "$go_file"
  printf '%s\n' "$java_applied" > "$java_file"
  printf '%s\n' "$rust_applied" > "$rust_file"

  local failed=false

  # Go vs Java behavioral parity
  local go_only java_only
  go_only="$(comm -23 "$go_file" "$java_file")"
  java_only="$(comm -13 "$go_file" "$java_file")"
  if [[ -n "$go_only" ]]; then
    echo "BEHAVIORAL PARITY FAILURE: defaults APPLIED in Go but not Java:" >&2
    echo "$go_only" | sed 's/^/  /' >&2
    failed=true
  fi
  if [[ -n "$java_only" ]]; then
    echo "BEHAVIORAL PARITY FAILURE: defaults APPLIED in Java but not Go:" >&2
    echo "$java_only" | sed 's/^/  /' >&2
    failed=true
  fi

  # Go vs Rust behavioral parity
  go_only="$(comm -23 "$go_file" "$rust_file")"
  local rust_only
  rust_only="$(comm -13 "$go_file" "$rust_file")"
  if [[ -n "$go_only" ]]; then
    echo "BEHAVIORAL PARITY FAILURE: defaults APPLIED in Go but not Rust:" >&2
    echo "$go_only" | sed 's/^/  /' >&2
    failed=true
  fi
  if [[ -n "$rust_only" ]]; then
    echo "BEHAVIORAL PARITY FAILURE: defaults APPLIED in Rust but not Go:" >&2
    echo "$rust_only" | sed 's/^/  /' >&2
    failed=true
  fi

  # Sanity: the behavioral set must be non-empty (the grpcconfig.Config has
  # many defaults) and must include health_probe_port specifically.
  if ! echo "$go_applied" | grep -q 'HEALTH_PROBE_PORT'; then
    echo "BEHAVIORAL PARITY FAILURE: Go ConfigDefaults does not apply HEALTH_PROBE_PORT" >&2
    failed=true
  fi
  if ! echo "$java_applied" | grep -q 'HEALTH_PROBE_PORT'; then
    echo "BEHAVIORAL PARITY FAILURE: Java configDefaults does not apply HEALTH_PROBE_PORT" >&2
    failed=true
  fi
  if ! echo "$rust_applied" | grep -q 'HEALTH_PROBE_PORT'; then
    echo "BEHAVIORAL PARITY FAILURE: Rust config_defaults does not apply HEALTH_PROBE_PORT" >&2
    failed=true
  fi

  rm -f "$go_file" "$java_file" "$rust_file"

  if [[ "$failed" == true ]]; then
    die "config defaults behavioral parity check failed — a defaults function does not apply a default that should be set"
  fi

  echo "    PASS config defaults behavioral parity (go: $(echo "$go_applied" | wc -l | tr -d ' ') fields, java: $(echo "$java_applied" | wc -l | tr -d ' ') fields, rust: $(echo "$rust_applied" | wc -l | tr -d ' ') fields)"
}

# TLS-degrade seam parity (PC-L-1): every full-service language must emit
# the TLS-degrade seam (fields + report method) so that TLS renewal failures
# surface in the health plane. The seam is unconditional in the template.
assert_tls_degrade_parity() {
  local work_root="$1"

  echo "==> Checking TLS-degrade seam parity across go, java, rust"

  local go_sm java_sm rust_sm
  # NOTE: these patterns must match the REAL generated layout, which is s2sm/:
  #   go   -> model/s2sm/s2sm.go
  #   java -> model/s2sm/ServiceManager.java     (path contains /s2sm/, NOT /sm/)
  #   rust -> model/s2sm/mod.rs                  (NOT service_manager.rs)
  # The first version of this gate looked for 'service_manager.rs' and '*/sm/*' and so
  # could never match anything — it reported SKIP on every run. A parity gate that
  # cannot fire is worse than no gate, because it reads as coverage.
  go_sm="$(find "$work_root/go" -type f -name 's2sm.go' -print -quit)"
  java_sm="$(find "$work_root/java" -type f -name 'ServiceManager.java' -path '*s2sm*' -print -quit)"
  rust_sm="$(find "$work_root/rust" -type f -name 'mod.rs' -path '*s2sm*' -print -quit)"

  # Skip if the fixture does not generate SM files (no spec.service in proto).
  if [[ -z "$go_sm" && -z "$java_sm" && -z "$rust_sm" ]]; then
    # Be explicit that this is NOT coverage. The main current-generation fixture has
    # no (spec.service), so no ServiceManager is generated and this gate cannot run.
    # Real coverage for the TLS-degrade seam is the template test
    # pkg/internal/java/types/tls_degrade_template_test.go, which pins the methods AND
    # both call sites. This gate only becomes meaningful if a multi-language fixture
    # with a service is added.
    echo "    SKIP TLS-degrade seam parity — NOT COVERAGE (fixture generates no ServiceManager;"
    echo "         real coverage is pkg/internal/java/types/tls_degrade_template_test.go)"
    return
  fi

  [[ -n "$go_sm" ]] || die "parity: missing Go s2sm.go (java/rust have SM but go does not)"
  [[ -n "$java_sm" ]] || die "parity: missing Java ServiceManager.java (go/rust have SM but java does not)"
  [[ -n "$rust_sm" ]] || die "parity: missing Rust service_manager.rs (go/java have SM but rust does not)"

  local fail=false
  grep -q 'reportTLSDegraded' "$go_sm" || { echo "FAIL: Go SM missing reportTLSDegraded" >&2; fail=true; }
  grep -q 'reportTLSDegraded' "$java_sm" || { echo "FAIL: Java SM missing reportTLSDegraded" >&2; fail=true; }
  grep -q 'report_tls_degraded' "$rust_sm" || { echo "FAIL: Rust SM missing report_tls_degraded" >&2; fail=true; }

  grep -q 'onTLSDegraded' "$go_sm" || { echo "FAIL: Go SM missing onTLSDegraded" >&2; fail=true; }
  grep -q 'onTLSDegraded' "$java_sm" || { echo "FAIL: Java SM missing onTLSDegraded" >&2; fail=true; }
  grep -q 'on_tls_degraded' "$rust_sm" || { echo "FAIL: Rust SM missing on_tls_degraded" >&2; fail=true; }

  if [[ "$fail" == true ]]; then
    die "TLS-degrade seam parity check failed — a language is missing the health-degrade seam"
  fi

  echo "    PASS TLS-degrade seam parity (all three languages)"
}

# Run parity check only when all three full-service languages were generated.
if [[ ${#languages[@]} -eq 3 && ( -z "$FIXTURE_FILTER" || "$FIXTURE_FILTER" == base ) ]]; then
  assert_config_defaults_parity "$WORK_ROOT"
  assert_config_defaults_behavioral "$WORK_ROOT"
  assert_tls_degrade_parity "$WORK_ROOT"
fi

# C2S-only fixture: the whole server surface is non-S2S. It used to select the
# NO-token-exchanger variants of chassis/service_im and chassis/servicemanager
# (inline sources in pkg/internal/go/types/stateclient_gen.go); with the sys
# minter.Minter in every run no proto set selects them any more, and the fixture
# now pins the exchanger variant for a server surface with no S2S rpc (see
# assert_c2sonly_output). Go only, as before.
if [[ -d "$C2SONLY_PROTO_SRC" ]]; then
  for language in $(fixture_languages c2sonly); do
    dir="$WORK_ROOT/c2sonly-$language"
    log="$WORK_ROOT/c2sonly-$language.log"
    rm -rf "$dir"
    write_c2sonly_config "$dir" "$language"

    echo "==> Generating $language c2s-only fixture"
    if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$C2SONLY_PROTO_SRC" >"$log" 2>&1); then
      tail -120 "$log" >&2 || true
      die "$language c2s-only generation failed; log: $log"
    fi
    output_root="$(resolve_output_root "$dir/tacplus")"
    assert_spiffe_soundness "$dir/tacplus"
    assert_c2sonly_output "$output_root" "$language"
    assert_service_target "$output_root" "$language"
    echo "==> Compiling $language c2s-only fixture"
    compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/c2sonly"
    echo "    PASS $language c2s-only"
    prune_fixture "$dir" "$output_root"
  done
fi

# Health-only fixture: exercises the {{else}} server branch in
# service_manager.rs.tmpl (HasTlsGrpc=false, HasC2DGrpc=false).
# The proto-healthonly/ source has a state root (auto_tls=TLS_KEY_TYPE_ED25519)
# but no gRPC services, so the generated service_manager starts a health-only
# TLS listener. pkg uses "healthonly" as SelfPackage so own-states are detected.
# This fixture tests a Rust-specific branch; other generators reject a proto with
# no token_minter, so we only run it for Rust.
if [[ -d "$HEALTHONLY_PROTO_SRC" ]]; then
  for language in $(fixture_languages healthonly); do
    dir="$WORK_ROOT/healthonly-$language"
    log="$WORK_ROOT/healthonly-$language.log"
    rm -rf "$dir"
    write_healthonly_config "$dir" "$language"

    echo "==> Generating $language health-only fixture"
    if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$HEALTHONLY_PROTO_SRC" >"$log" 2>&1); then
      tail -120 "$log" >&2 || true
      die "$language health-only generation failed; log: $log"
    fi
    output_root="$(resolve_output_root "$dir/tacplus")"
    assert_spiffe_soundness "$dir/tacplus"
    assert_healthonly_output "$output_root" "$language"
    assert_service_target "$output_root" "$language"
    echo "==> Compiling $language health-only fixture"
    compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/healthonly"
    echo "    PASS $language health-only"
    prune_fixture "$dir" "$output_root"
  done
fi

# zero-rpc fixture: a service with a state and an s2s client edge, no gRPC
# service, and no auto_tls on any state. Its service manager takes the
# health-only run() branch, which binds a TLS listener and so needs the auto-TLS
# items (HasAutoTls) even though no state declares auto_tls. Before that
# widening the generated s2sm did not compile (E0425/E0609). Rust only: the
# branch is in service_manager.rs.tmpl.
if [[ -d "$ZERORPC_PROTO_SRC" ]]; then
  for language in $(fixture_languages zerorpc); do
    dir="$WORK_ROOT/zerorpc-$language"
    log="$WORK_ROOT/zerorpc-$language.log"
    rm -rf "$dir"
    write_zerorpc_config "$dir" "$language"

    echo "==> Generating $language zero-rpc fixture"
    if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$ZERORPC_PROTO_SRC" >"$log" 2>&1); then
      tail -120 "$log" >&2 || true
      die "$language zero-rpc generation failed; log: $log"
    fi
    output_root="$(resolve_output_root "$dir/tacplus")"
    assert_spiffe_soundness "$dir/tacplus"
    assert_zerorpc_output "$output_root" "$language"
    echo "==> Compiling $language zero-rpc fixture"
    compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/zerorpc"
    echo "    PASS $language zero-rpc"
    prune_fixture "$dir" "$output_root"
  done
fi

# requires-device fixture: the ONLY place (spec.rpc).requires_device is generated
# and compiled by a standing gate. cross-test/proto declares no (spec.service), so
# it is a types-only build and emits none of the three surfaces the gate lands on
# (server wrapper, service manager, S2S clients) — the annotation would generate
# nothing there. This set is a full service build instead: vault is the self
# package and hosts the guarded rpc, devicemint is the (spec.approval_broker)
# in a DIFFERENT package (all three backends refuse a self-hosting broker; the
# minter is the sys minter.Minter), and ledger is a third package vault
# holds a client to, so the caller-side helpers are compiled too. All three
# languages, because all three implement the gate independently.
if [[ -d "$REQUIRESDEVICE_PROTO_SRC" ]]; then
  for language in $(fixture_languages requiresdevice); do
    dir="$WORK_ROOT/requiresdevice-$language"
    log="$WORK_ROOT/requiresdevice-$language.log"
    rm -rf "$dir"
    write_requiresdevice_config "$dir" "$language"

    echo "==> Generating $language requires-device fixture"
    if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$REQUIRESDEVICE_PROTO_SRC" >"$log" 2>&1); then
      tail -120 "$log" >&2 || true
      die "$language requires-device generation failed; log: $log"
    fi
    output_root="$(resolve_output_root "$dir/tacplus")"
    assert_spiffe_soundness "$dir/tacplus"
    assert_requiresdevice_output "$output_root" "$language"
    assert_requiresdevice_singleton_state "$output_root" "$language"
    if [[ "$language" == "go" ]]; then
      install_go_state_singleton_selftest "$output_root"
    fi
    echo "==> Compiling $language requires-device fixture"
    compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/vault"
    echo "    PASS $language requires-device"
    prune_fixture "$dir" "$output_root"
  done
fi

# state-queue fixture (#456): the only standing gate that generates a state
# root with a (spec.queue) and a (spec.priority_queue) boundary, and compiles
# it. The Java StateClient took both for singletons and called Get/Watch RPCs
# the state service does not declare, so the model did not compile.
if [[ -d "$STATEQUEUE_PROTO_SRC" ]]; then
  for language in $(fixture_languages statequeue); do
    dir="$WORK_ROOT/statequeue-$language"
    log="$WORK_ROOT/statequeue-$language.log"
    rm -rf "$dir"
    write_statequeue_config "$dir" "$language"

    echo "==> Generating $language state-queue fixture"
    if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$STATEQUEUE_PROTO_SRC" >"$log" 2>&1); then
      tail -120 "$log" >&2 || true
      die "$language state-queue generation failed; log: $log"
    fi
    output_root="$(resolve_output_root "$dir/tacplus")"
    assert_spiffe_soundness "$dir/tacplus"
    assert_statequeue_output "$output_root" "$language"
    echo "==> Compiling $language state-queue fixture"
    compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/helper"
    echo "    PASS $language state-queue"
    prune_fixture "$dir" "$output_root"
  done
fi


# record-egress fixture: the ONLY place the (spec.store_namespace) /
# (spec.store_principal) / (spec.record).private egress ROW FILTERS are generated
# AND COMPILED by a standing gate. cross-test/proto is types-only, so it emits no
# server wrapper — the one surface the filters land on; cross-test/consumer-
# contract carries records with these annotations but no service that discloses
# them to users, so it never emits a filtered read either. This set is a full
# service build: egressvault owns a tenant-scoped record and a private one and
# reads both on the three c2s seams that have a per-item hook (unary, PAGE,
# WATCH), egressstratum is the (spec.record_store) the trait names as its host,
# and egressquery is the (spec.trait) whose plane makes (spec.record).s2s_read —
# and with it (spec.record_read) — legal at all.
#
# NOT here, deliberately: a pinned row on a Tier-2/Tier-3 SNAPSHOT or a plain
# server stream. goStreamEgressRefusal and its Rust twin refuse those by design
# (no per-item hook to ride), so a fixture that carried one would assert the
# refusal is a bug.
if [[ -d "$RECORDEGRESS_PROTO_SRC" ]]; then
  for language in $(fixture_languages recordegress); do
    dir="$WORK_ROOT/recordegress-$language"
    log="$WORK_ROOT/recordegress-$language.log"
    rm -rf "$dir"
    write_recordegress_config "$dir" "$language"

    echo "==> Generating $language record-egress fixture"
    if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$RECORDEGRESS_PROTO_SRC" >"$log" 2>&1); then
      tail -120 "$log" >&2 || true
      die "$language record-egress generation failed; log: $log"
    fi
    output_root="$(resolve_output_root "$dir/tacplus")"
    assert_spiffe_soundness "$dir/tacplus"
    assert_recordegress_output "$output_root" "$language"
    install_user_and_listed_service_selftest "$output_root" "$language"
    install_watch_deliverable_selftest "$output_root" "$language"
    echo "==> Compiling $language record-egress fixture"
    compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/egressvault"
    echo "    PASS $language record-egress"
    prune_fixture "$dir" "$output_root"
  done

  # The HOST leg: the same protos built as egressstratum, the (spec.record_store)
  # the trait names. The plane's two services are defined in the trait's own
  # package and labeled onto this one, so they are hosted VSERVICES — the half of
  # server resolution Go did not implement. Generating them as SERVERS is the
  # assertion; compiling the result is what proves the wrapper is real, and is
  # how the three latent defects that half had never exercised (a WATCH seam
  # reading from_revision off a handle that declares none, an `optional string`
  # predicate pin assigned a bare string, and a Handle<T> projection dispatch
  # emitted for a source that has none) were found in the first place.
  for language in $(fixture_languages recordegress-host); do
    dir="$WORK_ROOT/recordegress-host-$language"
    log="$WORK_ROOT/recordegress-host-$language.log"
    rm -rf "$dir"
    write_recordegress_host_config "$dir" "$language"

    echo "==> Generating $language record-egress HOST fixture"
    if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$RECORDEGRESS_PROTO_SRC" >"$log" 2>&1); then
      tail -120 "$log" >&2 || true
      die "$language record-egress host generation failed; log: $log"
    fi
    output_root="$(resolve_output_root "$dir/tacplus")"
    assert_spiffe_soundness "$dir/tacplus"
    assert_recordegress_host_output "$output_root" "$language"
    install_record_write_guard_selftest "$output_root" "$language"
    echo "==> Compiling $language record-egress HOST fixture"
    compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/egressstratum"
    echo "    PASS $language record-egress host"
    prune_fixture "$dir" "$output_root"
  done
fi

# event-bus backpressure fixture: the ONLY place a store-hosted state's topic
# (the generated AgentState state client) and a client-streaming W2S WebSocket
# listener are compiled and driven by a standing gate. Java drives the topic
# iterator's and the W2S listener's backpressure; Go drives the state topic's
# Publish and Subscribe (#454: its state client did not compile).
if [[ -d "$EVENTBUS_BACKPRESSURE_PROTO_SRC" ]]; then
  for language in $(fixture_languages eventbus-backpressure); do
    dir="$WORK_ROOT/eventbus-backpressure-$language"
    log="$WORK_ROOT/eventbus-backpressure-$language.log"
    rm -rf "$dir"
    write_eventbus_backpressure_config "$dir" "$language"

    echo "==> Generating $language event-bus backpressure fixture"
    if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$EVENTBUS_BACKPRESSURE_PROTO_SRC" >"$log" 2>&1); then
      tail -120 "$log" >&2 || true
      die "$language event-bus backpressure generation failed; log: $log"
    fi
    output_root="$(resolve_output_root "$dir/tacplus")"
    assert_spiffe_soundness "$dir/tacplus"
    install_backpressure_selftests "$output_root" "$language"
    echo "==> Compiling $language event-bus backpressure fixture"
    compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/agentsensor"
    echo "    PASS $language event-bus backpressure"
    prune_fixture "$dir" "$output_root"
  done
fi

# accounting-sink fixture (issue #34): the only place a platform accounting record is
# declared, so the only place the generated durable accounting sink (EventBusSink) is
# compiled and driven by a standing gate. The self-tests block the event-bus publisher
# and check that an RPC completion never waits on it, that records replay in order
# once it resumes, and that a full spool drops and counts. All three languages.
if [[ -d "$ACCOUNTING_SINK_PROTO_SRC" ]]; then
  for language in $(fixture_languages accountingsink); do
    dir="$WORK_ROOT/accountingsink-$language"
    log="$WORK_ROOT/accountingsink-$language.log"
    rm -rf "$dir"
    write_accounting_sink_config "$dir" "$language"

    echo "==> Generating $language accounting-sink fixture"
    if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$ACCOUNTING_SINK_PROTO_SRC" >"$log" 2>&1); then
      tail -120 "$log" >&2 || true
      die "$language accounting-sink generation failed; log: $log"
    fi
    output_root="$(resolve_output_root "$dir/tacplus")"
    assert_spiffe_soundness "$dir/tacplus"
    assert_accounting_sink_output "$output_root" "$language"
    install_accounting_sink_selftests "$output_root" "$language"
    echo "==> Compiling $language accounting-sink fixture"
    compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/agentsensor"
    echo "    PASS $language accounting sink"
    prune_fixture "$dir" "$output_root"
  done
fi

# well-known-type fixture (tacplus#1060): the only place a message with a
# Timestamp, a Duration and wrappers, singular, repeated, in a oneof and as a
# map value, is generated, and Java's WellKnownJsonTest reads it back from
# Java's, Go's and Rust's JSON. Rust's wkt_json_test reads a null map value of
# each kind as Java does (tacplus#1295). Not Go: its generated helpers do not
# compile a repeated or map-valued well-known type yet (#1155).
if [[ -d "$WKT_PROTO_SRC" ]]; then
  for language in $(fixture_languages wkt); do
    dir="$WORK_ROOT/wkt-$language"
    log="$WORK_ROOT/wkt-$language.log"
    rm -rf "$dir"
    write_wkt_config "$dir" "$language"

    echo "==> Generating $language well-known-type fixture"
    if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$WKT_PROTO_SRC" >"$log" 2>&1); then
      tail -120 "$log" >&2 || true
      die "$language well-known-type generation failed; log: $log"
    fi
    output_root="$(resolve_output_root "$dir/tacplus")"
    assert_spiffe_soundness "$dir/tacplus"
    install_wkt_selftest "$output_root" "$language"
    echo "==> Compiling $language well-known-type fixture"
    compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/wkt"
    if [[ "$language" == rust ]]; then
      assert_rust_test_passed "$dir/rust-test.log" a_null_well_known_type_map_value_fails_unless_it_is_a_value "well-known-type fixture (rust)"
      assert_rust_test_passed "$dir/rust-test.log" integer_wrappers_in_a_list_or_a_map_read_from_a_string "well-known-type fixture (rust)"
      assert_rust_test_passed "$dir/rust-test.log" other_wrappers_in_a_list_a_map_or_a_oneof_read_as_protojson_reads_them "well-known-type fixture (rust)"
    fi
    echo "    PASS $language well-known-type"
    prune_fixture "$dir" "$output_root"
  done
fi

# owner-default fixture: the ONLY place (spec.owner_default) is generated and
# compiled by a standing gate. cross-test/proto is types-only, so it emits no
# server wrapper — the one surface the guard lands on. All three languages,
# because all three render the guard from their own generator; Java's
# OwnerDefaultTest additionally drives the real wrapper over real signed tokens.
if [[ -d "$OWNERDEFAULT_PROTO_SRC" ]]; then
  for language in $(fixture_languages ownerdefault); do
    dir="$WORK_ROOT/ownerdefault-$language"
    log="$WORK_ROOT/ownerdefault-$language.log"
    rm -rf "$dir"
    write_ownerdefault_config "$dir" "$language"

    echo "==> Generating $language owner-default fixture"
    if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$OWNERDEFAULT_PROTO_SRC" >"$log" 2>&1); then
      tail -120 "$log" >&2 || true
      die "$language owner-default generation failed; log: $log"
    fi
    output_root="$(resolve_output_root "$dir/tacplus")"
    assert_spiffe_soundness "$dir/tacplus"
    assert_ownerdefault_output "$output_root" "$language"
    install_ownerdefault_selftest "$output_root" "$language"
    echo "==> Compiling $language owner-default fixture"
    compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/ownerdesk"
    echo "    PASS $language owner-default"
    prune_fixture "$dir" "$output_root"
  done
fi

# quorum-write fixture: the only full service build hosting a keyed
# (spec.service_store), so the only place the generated quorum write gate and the
# disk-store roll scheduler are compiled. Go also runs quorum_write_test.go
# against the generated RequireCredPairQuorum; Rust runs store_roll_test.rs.
if [[ -d "$QUORUMWRITE_PROTO_SRC" ]]; then
  for language in $(fixture_languages quorumwrite); do
    dir="$WORK_ROOT/quorumwrite-$language"
    log="$WORK_ROOT/quorumwrite-$language.log"
    rm -rf "$dir"
    write_quorumwrite_config "$dir" "$language"

    echo "==> Generating $language quorum-write fixture"
    if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$QUORUMWRITE_PROTO_SRC" >"$log" 2>&1); then
      tail -120 "$log" >&2 || true
      die "$language quorum-write generation failed; log: $log"
    fi
    output_root="$(resolve_output_root "$dir/tacplus")"
    assert_spiffe_soundness "$dir/tacplus"
    assert_quorumwrite_output "$output_root" "$language"
    echo "==> Compiling $language quorum-write fixture"
    compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/quorumvault"
    echo "    PASS $language quorum-write"
    prune_fixture "$dir" "$output_root"
  done
fi

# epoch-load fixture: a keyed store whose row carries an (spec.epoch_expiration)
# value. The generated disk loader must accept that row after its exp has
# passed, and must keep rejecting a non-time violation.
if [[ -d "$EPOCHLOAD_PROTO_SRC" ]]; then
  for language in $(fixture_languages epochload); do
    dir="$WORK_ROOT/epochload-$language"
    log="$WORK_ROOT/epochload-$language.log"
    rm -rf "$dir"
    write_epochload_config "$dir" "$language"

    echo "==> Generating $language epoch-load fixture"
    if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$EPOCHLOAD_PROTO_SRC" >"$log" 2>&1); then
      tail -120 "$log" >&2 || true
      die "$language epoch-load generation failed; log: $log"
    fi
    output_root="$(resolve_output_root "$dir/tacplus")"
    assert_spiffe_soundness "$dir/tacplus"
    assert_epochload_output "$output_root" "$language"
    echo "==> Compiling $language epoch-load fixture"
    compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/epochload"
    echo "    PASS $language epoch-load"
    prune_fixture "$dir" "$output_root"
  done
fi

# tenant-route fixture (issue #170): every rpc of the tenant-owned crew names
# its route field; registry.json must carry it, and both builds must compile
# with the route table, the per-tenant S2S client and the server's route check.
if [[ -d "$TENANTROUTE_PROTO_SRC" ]]; then
  for language in $(fixture_languages tenantroute); do
    for self in $(fixture_selves tenantroute); do
      dir="$WORK_ROOT/tenantroute-$self-$language"
      log="$WORK_ROOT/tenantroute-$self-$language.log"
      rm -rf "$dir"
      write_tenantroute_config "$dir" "$language" "$self"

      echo "==> Generating $language tenant-route fixture ($self)"
      if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$TENANTROUTE_PROTO_SRC" >"$log" 2>&1); then
        tail -120 "$log" >&2 || true
        die "$language tenant-route generation failed ($self); log: $log"
      fi
      output_root="$(resolve_output_root "$dir/tacplus")"
      assert_spiffe_soundness "$dir/tacplus"
      grep -Eq '"route_field": *"target_tenant"' "$output_root/registry.json" \
        || die "tenant-route fixture ($language, $self): registry.json does not carry crew's route_field"
      if [[ "$self" == "harbor" ]]; then
        install_tenantroute_client_selftest "$output_root" "$language"
      fi
      echo "==> Compiling $language tenant-route fixture ($self)"
      compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/$self"
      echo "    PASS $language tenant-route ($self)"
      prune_fixture "$dir" "$output_root"
    done
  done
fi

# product-layer fixture (#475, roadmap/PRODUCTS_LAYER.md): billing, product
# ledger's, generates its server behind the product door and its clients of
# the platform and its own product; hub, the platform's, its client of a
# tenant. registry.json carries billing's product, and each side's client
# self-test drives the edge table at the client.
if [[ -d "$PRODUCTLAYER_PROTO_SRC" ]]; then
  for language in $(fixture_languages productlayer); do
    for self in $(fixture_selves productlayer); do
      dir="$WORK_ROOT/productlayer-$self-$language"
      log="$WORK_ROOT/productlayer-$self-$language.log"
      rm -rf "$dir"
      write_productlayer_config "$dir" "$language" "$self"

      echo "==> Generating $language product-layer fixture ($self)"
      if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$PRODUCTLAYER_PROTO_SRC" >"$log" 2>&1); then
        tail -120 "$log" >&2 || true
        die "$language product-layer generation failed ($self); log: $log"
      fi
      output_root="$(resolve_output_root "$dir/tacplus")"
      assert_spiffe_soundness "$dir/tacplus"
      if [[ "$self" == "billing" ]]; then
        grep -Eq '"product": *"ledger"' "$output_root/registry.json" \
          || die "product-layer fixture ($language, $self): registry.json does not carry billing's product"
      fi
      if [[ "$self" == "meter" ]]; then
        # A product's custodian (#475): its Handler deletes a deleted tenant's
        # rows, and its ServiceManager runs that for the fleet's record.
        case "$language" in
          go) td_handler=('handler.go' 'OnTenantDeleted(ctx context.Context, tid string) error')
              td_runner=('s2sm.go' 'tenantdeletion.New(h.OnTenantDeleted)') ;;
          java) td_handler=('Handler.java' 'void onTenantDeleted(String tid) throws Exception;')
                td_runner=('ServiceManager.java' 'new TenantDeletionRunner(handler::onTenantDeleted)') ;;
          rust) td_handler=('handler.rs' 'async fn on_tenant_deleted(&self, tid: &str)')
                td_runner=('mod.rs' 'tenantdeletion::Runner::new(') ;;
        esac
        grep -rqF --include="${td_handler[0]}" "${td_handler[1]}" "$output_root" \
          || die "product-layer fixture ($language, meter): the custodian's Handler has no OnTenantDeleted"
        grep -rqF --include="${td_runner[0]}" "${td_runner[1]}" "$output_root" \
          || die "product-layer fixture ($language, meter): the custodian's ServiceManager does not run OnTenantDeleted"
      fi
      install_productlayer_client_selftest "$output_root" "$language" "$self"
      echo "==> Compiling $language product-layer fixture ($self)"
      compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/$self"
      echo "    PASS $language product-layer ($self)"
      prune_fixture "$dir" "$output_root"
    done
  done
fi

# redo-contract fixture (issue #163 D5): the sys contract redolog.Redo is
# hosted by the /system service redo (#258: stratum -> redo is tenant ->
# /system), so neither side's registry.json routes it by tenant nor opens it to
# any tenant; redo, which hosts it by label, gets its server wrapper (a sys
# contract's wrapper was never written in Go).
if [[ -d "$REDO_PROTO_SRC" ]]; then
  for language in $(fixture_languages redo); do
    for self in $(fixture_selves redo); do
      dir="$WORK_ROOT/redo-$self-$language"
      log="$WORK_ROOT/redo-$self-$language.log"
      rm -rf "$dir"
      write_redo_config "$dir" "$language" "$self"
      side="caller"
      [[ "$self" == "redo" ]] && side="host"

      echo "==> Generating $language redo-contract fixture ($self)"
      if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$REDO_PROTO_SRC/$side" >"$log" 2>&1); then
        tail -120 "$log" >&2 || true
        die "$language redo-contract generation failed ($self); log: $log"
      fi
      output_root="$(resolve_output_root "$dir/tacplus")"
      assert_spiffe_soundness "$dir/tacplus"
      python3 - "$output_root/registry.json" <<'REDO_PY' || die "redo-contract fixture ($language, $self): registry.json routes redolog.Redo by tenant or opens it to any tenant"
import json, sys
want = {"/redolog.Redo/Append", "/redolog.Redo/Replay"}
seen = set()
def walk(o):
    if isinstance(o, dict):
        if o.get("grpc_path") in want and "rpc_verb" in o:  # an rpc entry, not one of its surfaces
            if o.get("route_field") or o.get("any_tenant"):
                sys.exit("%s: route_field=%r any_tenant=%r" % (o["grpc_path"], o.get("route_field"), o.get("any_tenant")))
            seen.add(o["grpc_path"])
        for v in o.values():
            walk(v)
    elif isinstance(o, list):
        for v in o:
            walk(v)
walk(json.load(open(sys.argv[1])))
if seen != want:
    sys.exit("missing rpcs: %s" % sorted(want - seen))
REDO_PY
      if [[ "$self" == "redo" ]]; then
        case "$language" in
          go) wrapper="$(find "$output_root" -type f -path '*/s2sm/grpc/servers/sys/redolog/redo.go' -print -quit)" ;;
          java) wrapper="$(find "$output_root" -type f -path '*/s2sm/internal/grpc/servers/sys/redolog/Redo.java' -print -quit)" ;;
          rust) wrapper="$(find "$output_root" -type f -path '*/s2sm/internal/grpc/servers/sys/redolog/redo.rs' -print -quit)" ;;
        esac
        [[ -n "$wrapper" ]] || die "redo-contract fixture ($language): the host has no server wrapper for redolog.Redo"
      fi
      echo "==> Compiling $language redo-contract fixture ($self)"
      compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/$self"
      echo "    PASS $language redo-contract ($self)"
      prune_fixture "$dir" "$output_root"
    done
  done
fi

# tenant-record fixture (issue #207): the record plane on a TENANT-OWNED record
# store is routed by tenant like every other surface of a tenant-owned service.
# Both builds carry target_tenant as the plane's route field in registry.json;
# the writer's plane client is pooled per tenant; the store's wrapper refuses a
# misrouted call (its self-test, run by compile_current_output).
if [[ -d "$TENANTRECORD_PROTO_SRC" ]]; then
  for language in $(fixture_languages tenantrecord); do
    for self in $(fixture_selves tenantrecord); do
      dir="$WORK_ROOT/tenantrecord-$self-$language"
      log="$WORK_ROOT/tenantrecord-$self-$language.log"
      rm -rf "$dir"
      write_tenantrecord_config "$dir" "$language" "$self"

      echo "==> Generating $language tenant-record fixture ($self)"
      if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$TENANTRECORD_PROTO_SRC" >"$log" 2>&1); then
        tail -120 "$log" >&2 || true
        die "$language tenant-record generation failed ($self); log: $log"
      fi
      output_root="$(resolve_output_root "$dir/tacplus")"
      assert_spiffe_soundness "$dir/tacplus"
      python3 - "$output_root/registry.json" <<'TENANTRECORD_PY' || die "tenant-record fixture ($language, $self): registry.json does not route the record plane by tenant"
import json, sys
want = {"/tquery.TenantRecordMap/PutTMessage", "/tquery.TenantRecordMap/Apply", "/tquery.TenantRecordMap/CreateTMessageQuery",
        "/tquery.TenantRecordMap/WatchTMessageChanges", "/tquery.TenantRecordQuery/ListTMessage"}
seen = set()
def walk(o):
    if isinstance(o, dict):
        if o.get("grpc_path") in want and "input_type" in o:  # an rpc entry, not one of its surfaces
            if o.get("route_field") != "target_tenant":
                sys.exit("%s: route_field=%r" % (o["grpc_path"], o.get("route_field")))
            seen.add(o["grpc_path"])
        for v in o.values():
            walk(v)
    elif isinstance(o, list):
        for v in o:
            walk(v)
walk(json.load(open(sys.argv[1])))
if seen != want:
    sys.exit("missing rpcs: %s" % sorted(want - seen))
TENANTRECORD_PY
      assert_tenantrecord_config_push "$output_root" "$language" "$self"
      if [[ "$self" == "tstratum" ]]; then
        install_tenant_record_route_selftest "$output_root" "$language"
      else
        assert_tenantrecord_client_routed "$output_root" "$language"
        install_tenant_record_c2s_selftest "$output_root" "$language"
      fi
      assert_service_target "$output_root" "$language"
      echo "==> Compiling $language tenant-record fixture ($self)"
      compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/$self"
      echo "    PASS $language tenant-record ($self)"
      prune_fixture "$dir" "$output_root"
    done
  done
fi

# tenant-slice fixture: the only build whose per-service config reaches it
# solely through the generated tenant_config.TenantConfig, so the only place the
# auto-subscription to that slice is asserted and compiled.
if [[ -d "$TENANTSLICE_PROTO_SRC" ]]; then
  for language in $(fixture_languages tenantslice); do
    dir="$WORK_ROOT/tenantslice-$language"
    log="$WORK_ROOT/tenantslice-$language.log"
    rm -rf "$dir"
    write_tenantslice_config "$dir" "$language"

    echo "==> Generating $language tenant-slice fixture"
    if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$TENANTSLICE_PROTO_SRC" >"$log" 2>&1); then
      tail -120 "$log" >&2 || true
      die "$language tenant-slice generation failed; log: $log"
    fi
    output_root="$(resolve_output_root "$dir/tacplus")"
    assert_spiffe_soundness "$dir/tacplus"
    assert_tenantslice_output "$output_root" "$language"
    echo "==> Compiling $language tenant-slice fixture"
    compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/ledger"
    echo "    PASS $language tenant-slice"
    prune_fixture "$dir" "$output_root"
  done
fi

# tenant-slice fixture built as its service_state OWNER (issue #130):
# registrar hosts RegistrarStateService, whose tenant_configs read RPCs serve a
# ledger caller its own tenant's entry only, projected to ledger's slice.
if [[ -d "$TENANTSLICE_PROTO_SRC" ]]; then
  for language in $(fixture_languages tenantslice-owner); do
    dir="$WORK_ROOT/tenantslice-owner-$language"
    log="$WORK_ROOT/tenantslice-owner-$language.log"
    rm -rf "$dir"
    write_tenantslice_owner_config "$dir" "$language"

    echo "==> Generating $language tenant-slice owner fixture"
    if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$TENANTSLICE_PROTO_SRC" >"$log" 2>&1); then
      tail -120 "$log" >&2 || true
      die "$language tenant-slice owner generation failed; log: $log"
    fi
    output_root="$(resolve_output_root "$dir/tacplus")"
    assert_spiffe_soundness "$dir/tacplus"
    assert_tenantslice_owner_output "$output_root" "$language"
    echo "==> Compiling $language tenant-slice owner fixture"
    compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/registrar"
    echo "    PASS $language tenant-slice owner"
    prune_fixture "$dir" "$output_root"
  done
fi

# tenant-slice fixture built as the grpc_config OWNER (issue #135): tenancy hosts
# TenancyConfigStateService, whose Config read RPCs serve a ledger caller its own
# tenant's entry of the tenants map only, projected to ledger's slice.
if [[ -d "$TENANTSLICE_PROTO_SRC" ]]; then
  for language in $(fixture_languages tenantslice-config-owner); do
    dir="$WORK_ROOT/tenantslice-config-owner-$language"
    log="$WORK_ROOT/tenantslice-config-owner-$language.log"
    rm -rf "$dir"
    write_tenantslice_owner_config "$dir" "$language" tenancy

    echo "==> Generating $language tenant-slice config owner fixture"
    if ! (cd "$dir" && TACPLUS_PYTHON="$PYTHON_BIN" "$TACPLUS_BIN" build --config tacplus.yaml --src "$TENANTSLICE_PROTO_SRC" >"$log" 2>&1); then
      tail -120 "$log" >&2 || true
      die "$language tenant-slice config owner generation failed; log: $log"
    fi
    output_root="$(resolve_output_root "$dir/tacplus")"
    assert_spiffe_soundness "$dir/tacplus"
    assert_tenantslice_owner_output "$output_root" "$language" tenancy
    echo "==> Compiling $language tenant-slice config owner fixture"
    compile_current_output "$output_root" "$language" "$dir/tacplus" "gitlab.com/example/dummy/tenancy"
    echo "    PASS $language tenant-slice config owner"
    prune_fixture "$dir" "$output_root"
  done
fi

# A run of one fixture (a job of a parallel run) leaves the work root to its
# caller.
if [[ "$KEEP" != true && -z "$FIXTURE_FILTER" ]]; then
  rm -rf "$WORK_ROOT"
fi

tree_guard_end
echo "==> Current cross-test generation and compile passed"
