#!/usr/bin/env bash
# Copyright (c) 2026 Jody Scott
# SPDX-License-Identifier: Apache-2.0
#
# Config push wire gate (#927): a tenant's record store pushes its config
# slice to the slice's owner over configpush.ConfigPush, the two generated
# apart from one fleet (cross-test/proto-configpush) and meeting only on the
# wire.
#
# The Go fixture generates the tenant client, tenant store and slice owner in
# separate modules. The race-enabled tests call the store over TCP and check
# its generated push against the owner's typed accessor, including deletion,
# reconnects and refusals. Each generation has only its side's proto inputs.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
GATE_DIR="$ROOT_DIR/cross-test/config-push"
PROTO_SRC="$ROOT_DIR/cross-test/proto-configpush"
TESTDATA="$GATE_DIR/testdata"
LANGUAGE="go"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --language) LANGUAGE="$2"; shift 2 ;;
    *) echo "unknown arg: $1" >&2; exit 2 ;;
  esac
done

die() { echo "config-push check FAILED: $*" >&2; exit 1; }

[[ "$LANGUAGE" == "go" ]] || die "no $LANGUAGE leg (go only)"
command -v go >/dev/null || die "go is required"

WORK_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/config-push.XXXXXX")"
cleanup() { rm -rf "$WORK_ROOT"; }
trap cleanup EXIT

TACPLUS_BIN="${TACPLUS_BIN:-$WORK_ROOT/tacplus-local}"
if [[ ! -x "$TACPLUS_BIN" ]]; then
  echo "==> Building local tacplus binary"
  (cd "$ROOT_DIR" && go build -o "$TACPLUS_BIN" .)
fi

# generate SELF SIDE: one side of the fleet, built from its own proto tree
# (cross-test/proto-configpush/SIDE), the fleet's registry beside it.
generate() {
  local self="$1"
  local side="$2"
  local dir="$WORK_ROOT/$self" src="$PROTO_SRC/$side"
  mkdir -p "$dir"
  if [[ "$self" == tenantclient ]]; then
    cp -R "$src" "$dir/proto"
    src="$dir/proto"
    mkdir -p "$src/clients"
    cp "$TESTDATA/tenantclient.proto" "$src/clients/"
  fi
  cat > "$dir/tacplus.yaml" <<EOF
language: "go"
pkg: "com.gitlab.example.dummy.$self"
src: "$src"
output-dir: "tacplus"
EOF
  [[ "$self" == "stratum" ]] && echo 'records: "all"' >> "$dir/tacplus.yaml"
  if [[ "$self" == tenantclient ]]; then
    cat >> "$dir/tacplus.yaml" <<EOF
kind: client
depends: ["stratum"]
EOF
  fi
  echo "==> Generating go $self"
  (cd "$dir" && "$TACPLUS_BIN" build --config tacplus.yaml --src "$src") >"$dir/generate.log" 2>&1 || {
    cat "$dir/generate.log" >&2
    die "go generation failed ($self)"
  }
}

# write_go_mod FILE MODULE [REQUIRE...]: the pins of the consumer-contract go
# compile module (as cross-test/trace-carry's); the generation's tacplus/ is the
# module root, model/ a package tree inside it; each REQUIRE is a sibling
# side's module, replaced by its directory.
write_go_mod() {
  local file="$1" module="$2"
  shift 2
  cat > "$file" <<EOF
module $module

go 1.23

require (
	github.com/caddyserver/certmagic v0.25.1
	github.com/dsnet/compress v0.0.2-0.20230904184137-39efe44ab707
	github.com/gin-contrib/cors v1.7.6
	github.com/gin-contrib/zap v1.1.6
	github.com/gin-gonic/gin v1.11.0
	github.com/golang-jwt/jwt/v5 v5.3.1
	github.com/hashicorp/go-multierror v1.1.1
	github.com/jinzhu/copier v0.4.0
	github.com/modelcontextprotocol/go-sdk v1.8.0
	github.com/open-policy-agent/opa v1.13.1
	github.com/pelletier/go-toml/v2 v2.2.4
	github.com/soheilhy/cmux v0.1.5
	go.uber.org/zap v1.27.1
	golang.org/x/crypto v0.58.1-0.20261009181718-2f1f834330b2
	golang.org/x/net v0.64.0
	golang.org/x/sync v0.19.0
	google.golang.org/genproto/googleapis/rpc v0.0.0-20260526163538-3dc84a4a5aaa
	google.golang.org/grpc v1.83.2
	google.golang.org/protobuf v1.36.11
	gopkg.in/yaml.v3 v3.0.1
)
EOF
  local side
  for side in "$@"; do
    printf 'require gitlab.com/example/dummy/%s/tacplus v0.0.0\nreplace gitlab.com/example/dummy/%s/tacplus => ../../%s/tacplus\n' \
      "$side" "$side" "$side" >> "$file"
  done
}

generate stratum store
generate tenancy owner
generate tenantclient store

store="$WORK_ROOT/stratum/tacplus"
owner="$WORK_ROOT/tenancy/tacplus"
# The store's run never holds the owner's proto: it knows tenancy only from
# the registry.
[[ -f "$store/model/s2sm/configpush_publisher.go" ]] || die "stratum holds no config push publisher"
grep -qF '1: "tenancy",' "$store/model/s2sm/configpush_publisher.go" || die "stratum's owners table does not give tenancy field 1"
! grep -rqs 'TenancyTenantSettings' "$store/model" || die "stratum's run holds tenancy's slice message"
[[ -f "$owner/model/s2sm/configpush.go" ]] || die "tenancy serves no config push receiver"

write_go_mod "$WORK_ROOT/tenantclient/tacplus/go.mod" "gitlab.com/example/dummy/tenantclient/tacplus"
write_go_mod "$owner/go.mod" "gitlab.com/example/dummy/tenancy/tacplus"
write_go_mod "$store/go.mod" "gitlab.com/example/dummy/stratum/tacplus" tenancy tenantclient
cp "$TESTDATA/go/store/"*_test.go "$store/model/chassis/grpcserver/"
cp "$TESTDATA/go/store/configpush_wire.go" "$store/model/s2sm/"
cp "$TESTDATA/go/owner/configpush_wire.go" "$owner/model/s2sm/"
cp "$TESTDATA/go/owner/configpush_wire_test.go" "$store/model/chassis/grpcserver/"

echo "==> Running the tenant client, store writer and publisher, and owner's receiver over TCP"
# The separately generated modules register the same sys protos in one test binary.
(cd "$store" && go mod tidy && GOLANG_PROTOBUF_REGISTRATION_CONFLICT=warn go test -count=1 -race -v -run '^(TestAuthorizerTenantExplicitGrant$|TestConfigPush(NamedWriter$|WriterUndefinedDurabilityRefused$|SettingsWriteGrant$|Wire))' ./model/chassis/grpcserver) >"$WORK_ROOT/test.log" 2>&1 || {
  cat "$WORK_ROOT/test.log" >&2
  die "go wire test"
}
for test in TestConfigPushNamedWriter TestConfigPushWriterUndefinedDurabilityRefused TestConfigPushSettingsWriteGrant TestConfigPushWireTenantClientWritesAndClears; do
  grep -qE "^--- PASS: $test \\(" "$WORK_ROOT/test.log" || die "$test did not pass"
done
grep -E '^(=== RUN|--- |ok|PASS)' "$WORK_ROOT/test.log"
echo "config-push go: PASS"
