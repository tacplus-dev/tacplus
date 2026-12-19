#!/usr/bin/env bash
# Copyright (c) 2026 Jody Scott
# SPDX-License-Identifier: Apache-2.0
#
# Behavioral check of the generated standalone C2D host in Go, Java and Rust.
#
# The fixture is a daemon whose whole server surface is one service_c2d
# service and that needs no cluster, the shape of a local client daemon. For
# that shape the generated ServiceManager emits a standalone host entry (Go
# sm.ServeC2DStandalone, Java ServiceManager.serveC2DStandalone, Rust
# ServiceManager::serve_c2d_standalone) that hosts the generated wrappers on
# the declared socket_path through the same mount Run uses, with no config,
# identity, state store or TLS server (docs/API.md, C2D standalone host). This
# gate generates it, compiles the WHOLE generated model, then starts the
# daemon through that entry from code OUTSIDE the generated packages, exactly
# as a cluster-less daemon's main would, and calls it over the real Unix
# socket through the generated c2dm client: a tokenless valid call,
# server-side request and response validation, server streaming, the 0600
# socket mode, stale-socket removal, and on stop: drain, socket cleanup and
# one Handler shutdown call.
#
# The swift leg is the client side (issue #494): the generated Swift lite
# package's C2DClient(), with no argument, dials the generated Go daemon served
# on its declared socket_path, a unary call and a server stream, then 300 unary
# calls on one connection: a server PINGing per request has swift-nio-http2
# drop the connection past 200 (issue #958).
#
# Usage: run.sh [--language go|java|rust|swift]   (default: all four)
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# shellcheck source=../lib/cargo-target.sh
source "$ROOT_DIR/cross-test/lib/cargo-target.sh"
PROTO_SRC="$ROOT_DIR/cross-test/c2d-server/proto"
TESTDATA="$ROOT_DIR/cross-test/c2d-server/testdata"
# shellcheck source=../lib/java-compile.sh
source "$ROOT_DIR/cross-test/lib/java-compile.sh"

die() { echo "c2d-server check FAILED: $*" >&2; exit 1; }

# Each Java self-test JVM runs under a deadline, so a hung run fails this leg
# within minutes instead of holding the gate until its own timeout (#778).
# On the deadline the JVM gets SIGQUIT first, which writes its thread dump to
# the log, then SIGKILL. Usage: run_java_selftest <log> <java command...>;
# returns the JVM's status, 124 or 137 on the deadline.
JAVA_SELFTEST_TIMEOUT="${C2D_JAVA_SELFTEST_TIMEOUT:-600}"
run_java_selftest() {
  local log="$1" rc=0
  shift
  timeout --signal=QUIT --kill-after=20 "$JAVA_SELFTEST_TIMEOUT" "$@" >"$log" 2>&1 || rc=$?
  if [[ $rc -eq 124 || $rc -eq 137 ]]; then
    echo "the self-test JVM did not exit within ${JAVA_SELFTEST_TIMEOUT}s; its last lines and thread dump:" >&2
    grep -v -E "^\s*$" "$log" | grep -B20 -m1 "^Full thread dump" >&2 || tail -40 "$log" >&2
    sed -n '/^Full thread dump/,/^JNI global refs/p' "$log" | head -300 >&2
  fi
  return "$rc"
}

LANGUAGES="go java rust swift"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --language) LANGUAGES="$2"; shift 2 ;;
    *) die "unknown argument: $1" ;;
  esac
done

TACPLUS_BIN="${TACPLUS_BIN:-$ROOT_DIR/target/tacplus-c2d-server-check}"
if [[ ! -x "$TACPLUS_BIN" || -z "${TACPLUS_BIN_PREBUILT:-}" ]]; then
  echo "==> Building tacplus binary"
  (cd "$ROOT_DIR" && go generate ./pkg/internal/proto/spec/... && go build -o "$TACPLUS_BIN" .)
fi

WORK="$(mktemp -d)"
# The go, java and rust self-tests serve on a socket of this run's own, not on
# the declared socket_path: the gates run this script's legs at once, and on
# the one shared path a leg's daemon took another's socket (#778). They still
# check the generated constant is the declared path. Under /tmp, as a Unix
# socket path is short. The swift leg dials the declared path, which only it
# serves.
SOCK_DIR="$(mktemp -d /tmp/tacplus-c2d.XXXXXX)"
export C2D_SELFTEST_SOCKET="$SOCK_DIR/daemon.sock"
trap 'rm -rf "$WORK" "$SOCK_DIR"' EXIT

generate() {
  local language="$1"
  local dir="$WORK/${2:-$language}"
  mkdir -p "$dir"
  cat > "$dir/tacplus.yaml" <<EOF2
language: "$language"
pkg: "com.example.c2dserver"
src: "$PROTO_SRC"
output-dir: "model"
EOF2
  echo "==> Generating C2D server fixture ($language)"
  (cd "$dir" && "$TACPLUS_BIN" build --config tacplus.yaml --src "$PROTO_SRC") >"$dir/generate.log" 2>&1 \
    || { tail -40 "$dir/generate.log"; die "generation failed ($language)"; }
}

run_go() {
  # The Go import root is the pkg's reverse-DNS domain + the output dir
  # (example.com/c2dserver/model), which the test imports.
  generate go
  local OUT="$WORK/go/model"
  [[ -d "$OUT/s2sm" ]] || die "no generated s2sm package at $OUT/s2sm (c2d-only daemon got no ServiceManager)"

  echo "==> Asserting generated Go C2D server seams"
  grep -q "^func NewC2DServer(" "$OUT/chassis/grpcserver/c2d.go" || die "chassis C2DServer missing"
  grep -q "^func newC2DServer(" "$OUT/s2sm/s2sm.go"              || die "ServiceManager c2d mount missing"
  grep -q "c2dSrv := newC2DServer(C2DSocketPath," "$OUT/s2sm/s2sm.go" || die "Run does not mount the c2d server on the declared socket"
  grep -q "c2dSrv.Serve(taskCtx)" "$OUT/s2sm/s2sm.go"            || die "Run does not serve the c2d server"
  grep -q "^func ServeC2DStandalone(ctx context.Context, socketPath string, h Handler) error" "$OUT/s2sm/s2sm.go" \
    || die "standalone c2d host entry missing (c2d-only, cluster-free daemon)"

  cp "$TESTDATA/c2d_server_test.go" "$OUT/s2sm/"
  printf 'module example.com/c2dserver\n\ngo 1.23\n' > "$WORK/go/go.mod"

  echo "==> Compiling the whole generated Go model"
  (cd "$WORK/go" && go mod tidy && go vet ./model/...) || die "generated Go model does not compile"

  echo "==> Running generated Go standalone C2D host test"
  (cd "$WORK/go" && go test -count=1 -v -run TestGeneratedC2DStandaloneHostOverSocket ./model/s2sm/) >"$WORK/go/test.log" 2>&1 \
    || { tail -40 "$WORK/go/test.log"; die "generated Go standalone C2D host test failed"; }
  # A filter that matched nothing would pass vacuously.
  grep -q -- "--- PASS: TestGeneratedC2DStandaloneHostOverSocket" "$WORK/go/test.log" \
    || { cat "$WORK/go/test.log"; die "Go standalone C2D host test did not run"; }

  # A c2d daemon is a client target (D7's c2d daemon amendment, #1300): its
  # ServiceManager installs no public roots, and the typed HTTP client's
  # load_pub_default_certs loads the OS trust store. The generated trust tests
  # prove it in this build: the client-target test reads the system pool
  # through SSL_CERT_FILE.
  echo "==> Asserting the Go c2d daemon's typed HTTP client is a client target"
  [[ ! -e "$OUT/internal/pubroots" ]] || die "a c2d daemon got the public-roots hand-off (internal/pubroots)"
  # Whole-tree greps: a missing directory would make grep exit 2, which ! turns
  # into a pass.
  ! grep -rqF --include='*.go' 'pubroots' "$OUT" || die "a c2d daemon's generated Go refers to pubroots"
  (cd "$WORK/go" && go test -count=1 -v -run '^TestTrust' ./model/chassis/httpclient/) >"$WORK/go/trust.log" 2>&1 \
    || { tail -40 "$WORK/go/trust.log"; die "the c2d daemon's typed HTTP client trust tests failed"; }
  grep -q -- "--- PASS: TestTrustPubDefaultCertsTrustsTheSystemPool" "$WORK/go/trust.log" \
    || { cat "$WORK/go/trust.log"; die "the c2d daemon's pub_default_certs did not read the OS trust store"; }

  echo "==> c2d-server check PASSED (go)"
}

run_java() {
  command -v mvn >/dev/null || die "mvn is required to compile the generated Java model"
  generate java
  local OUT="$WORK/java/model"
  local SM
  SM="$(find "$OUT/src/main/java" -type f -path '*/s2sm/ServiceManager.java' -print -quit)"
  [[ -n "$SM" ]] || die "no generated s2sm ServiceManager.java under $OUT (c2d-only daemon got no ServiceManager)"
  local C2D
  C2D="$(find "$OUT/src/main/java" -type f -path '*/chassis/grpcserver/C2DServer.java' -print -quit)"

  echo "==> Asserting generated Java C2D server seams"
  [[ -n "$C2D" ]] || die "chassis C2DServer.java missing"
  grep -q "static C2DServer newC2DServer(" "$SM" || die "ServiceManager c2d mount missing"
  grep -q "C2DServer c2dSrv = newC2DServer(C2D_SOCKET_PATH," "$SM" || die "run() does not mount the c2d server on the declared socket"
  grep -q "c2dSrv.start();" "$SM"                || die "run() does not start the c2d server"
  grep -q "public static void serveC2DStandalone(String socketPath, Handler handler, java.util.concurrent.Future<?> stop) throws Exception" "$SM" \
    || die "standalone c2d host entry missing (c2d-only, cluster-free daemon)"

  # The self-test is a daemon main OUTSIDE the generated packages: it reaches
  # the host only through the public serveC2DStandalone. It compiles under the
  # same pom as the model.
  mkdir -p "$OUT/src/main/java/com/example/c2dserver/daemon"
  cp "$TESTDATA/C2DStandaloneSelfTest.java" "$OUT/src/main/java/com/example/c2dserver/daemon/"
  local compile_dir="$WORK/java/compile"
  mkdir -p "$compile_dir"
  write_java_compile_pom "$compile_dir/pom.xml" "$OUT"
  local java_env
  java_env="$(java_home_env)"
  echo "==> Compiling the whole generated Java model"
  (cd "$compile_dir" && env ${java_env:+"$java_env"} mvn -q -DskipTests compile) >"$WORK/java/maven-compile.log" 2>&1 \
    || { cat "$WORK/java/maven-compile.log"; die "generated Java model did not compile"; }
  (cd "$compile_dir" && env ${java_env:+"$java_env"} mvn -q dependency:build-classpath -Dmdep.outputFile="$compile_dir/classpath") >"$WORK/java/maven-classpath.log" 2>&1 \
    || { cat "$WORK/java/maven-classpath.log"; die "could not resolve the generated Java model's classpath"; }
  local java_cmd="java"
  if [[ -n "$java_env" && -x "${java_env#JAVA_HOME=}/bin/java" ]]; then
    java_cmd="${java_env#JAVA_HOME=}/bin/java"
  fi

  echo "==> Running generated Java standalone C2D host self-test"
  # grpc-netty logs every frame at DEBUG; keep it in a log and show the
  # self-test's own verdict.
  if ! run_java_selftest "$WORK/java/selftest.log" "$java_cmd" --sun-misc-unsafe-memory-access=allow -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$compile_dir/target/classes:$(cat "$compile_dir/classpath")" \
      com.example.c2dserver.daemon.C2DStandaloneSelfTest; then
    grep -E "FAIL|Exception|check\(s\) failed" "$WORK/java/selftest.log" | head -40
    die "generated Java standalone C2D host self-test failed"
  fi
  grep "C2D standalone host self-test passed" "$WORK/java/selftest.log" || die "self-test exited 0 without its pass line"

  # A c2d daemon is a client target (D7's c2d daemon amendment, #1300): no
  # PublicRoots hand-off, and the generated TypedClientTrustTest, rendered for
  # a client target, checks loadPubDefaultCerts reads the JVM's default trust
  # store.
  echo "==> Asserting the Java c2d daemon's typed HTTP client is a client target"
  [[ -z "$(find "$OUT/src/main/java" -name 'PublicRoots*.java' -print -quit)" ]] || die "a c2d daemon got the PublicRoots hand-off"
  ! grep -rqF --include='*.java' 'PublicRoots' "$OUT/src/main/java" || die "a c2d daemon's generated Java refers to PublicRoots"
  local tt_test tt_class
  tt_test="$(find "$OUT/src/main/java" -type f -path '*/chassis/httpclient/TypedClientTrustTest.java' -print -quit)"
  [[ -n "$tt_test" ]] || die "TypedClientTrustTest not generated under $OUT"
  grep -qF 'pubDefaultCertsTrustsTheDefaultTrustStore();' "$tt_test" || die "TypedClientTrustTest was not rendered for a client target"
  tt_class="$(awk '/^package /{gsub(";","",$2); print $2; exit}' "$tt_test").TypedClientTrustTest"
  if ! run_java_selftest "$WORK/java/trust.log" "$java_cmd" --sun-misc-unsafe-memory-access=allow -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" -cp "$compile_dir/target/classes:$(cat "$compile_dir/classpath")" \
      "$tt_class"; then
    grep -E "FAIL|Exception" "$WORK/java/trust.log" | head -40
    die "the c2d daemon's TypedClientTrustTest failed"
  fi
  grep -q '^TypedClientTrustTest: all checks passed$' "$WORK/java/trust.log" || die "TypedClientTrustTest exited 0 without its pass line"

  # The self-test against two mutants of the generated chassis C2DServer,
  # compiled ahead of it on the classpath (#778). A host slow to bind, as on a
  # loaded runner, must still pass; a host that binds and never restricts its
  # socket must fail, naming the socket's mode.
  local javac_cmd="javac"
  if [[ -n "$java_env" && -x "${java_env#JAVA_HOME=}/bin/javac" ]]; then
    javac_cmd="${java_env#JAVA_HOME=}/bin/javac"
  fi
  local chmod_line='Files.setPosixFilePermissions(socketPath, PosixFilePermissions.fromString("rw-------"));'
  local bind_line='server = builder.build().start();'
  grep -qF "$chmod_line" "$C2D" || die "C2DServer.java no longer restricts the socket with: $chmod_line"
  grep -qF "$bind_line" "$C2D" || die "C2DServer.java no longer binds with: $bind_line"
  local mutant
  for mutant in slow-bind no-chmod; do
    local mdir="$WORK/java/mutant-$mutant"
    mkdir -p "$mdir/src" "$mdir/classes"
    case "$mutant" in
      slow-bind) sed "s|$bind_line|Thread.sleep(15_000); $bind_line|" "$C2D" >"$mdir/src/C2DServer.java" ;;
      no-chmod) sed "s|$chmod_line|// chmod stubbed away|" "$C2D" >"$mdir/src/C2DServer.java" ;;
    esac
    "$javac_cmd" -nowarn -d "$mdir/classes" -cp "$compile_dir/target/classes:$(cat "$compile_dir/classpath")" \
      "$mdir/src/C2DServer.java" >"$mdir/javac.log" 2>&1 \
      || { cat "$mdir/javac.log"; die "the $mutant C2DServer mutant did not compile"; }
    echo "==> Running the Java self-test against a $mutant C2DServer"
    local rc=0
    run_java_selftest "$mdir/selftest.log" "$java_cmd" --sun-misc-unsafe-memory-access=allow -Dlogback.configurationFile="$ROOT_DIR/cross-test/lib/logback-test.xml" \
      -cp "$mdir/classes:$compile_dir/target/classes:$(cat "$compile_dir/classpath")" \
      com.example.c2dserver.daemon.C2DStandaloneSelfTest || rc=$?
    case "$mutant" in
      slow-bind)
        [[ $rc -eq 0 ]] && grep -q "C2D standalone host self-test passed" "$mdir/selftest.log" \
          || { grep -E "FAIL|Exception|check\(s\) failed" "$mdir/selftest.log" | head -40; die "the self-test failed a host that binds after 15s"; } ;;
      no-chmod)
        [[ $rc -ne 0 ]] && grep -q "FAIL: no owner-only (rw-------) c2d socket at .* (mode [-rwx]\{9\})" "$mdir/selftest.log" \
          || { grep -E "FAIL|Exception|passed" "$mdir/selftest.log" | head -40; die "the self-test did not fail, with the socket's mode, a host that never restricts its socket"; } ;;
    esac
  done

  echo "==> c2d-server check PASSED (java)"
}

run_rust() {
  command -v cargo >/dev/null || die "cargo is required to compile the generated Rust model"
  generate rust
  local OUT="$WORK/rust/model"
  [[ -f "$OUT/s2sm/mod.rs" ]] || die "no generated s2sm module at $OUT/s2sm (c2d-only daemon got no ServiceManager)"

  echo "==> Asserting generated Rust C2D server seams"
  grep -q "^fn new_c2d_server(" "$OUT/s2sm/mod.rs"                  || die "ServiceManager c2d mount missing"
  grep -A1 "let c2d_server = new_c2d_server(" "$OUT/s2sm/mod.rs" | grep -q "C2D_SOCKET_PATH," \
    || die "run() does not mount the c2d server on the declared socket"
  grep -q "pub async fn serve_c2d_standalone<F>(" "$OUT/s2sm/mod.rs" \
    || die "standalone c2d host entry missing (c2d-only, cluster-free daemon)"

  # An integration test is its own crate: it reaches the host only through the
  # public serve_c2d_standalone.
  mkdir -p "$OUT/tests"
  cp "$TESTDATA/c2d_standalone_test.rs" "$OUT/tests/"

  echo "==> Running generated Rust standalone C2D host test"
  (cd "$OUT" && CARGO_TARGET_DIR="$CROSS_TEST_CARGO_TARGET" cargo test --test c2d_standalone_test) >"$WORK/rust/test.log" 2>&1 \
    || { tail -60 "$WORK/rust/test.log"; die "generated Rust standalone C2D host test failed"; }
  grep -q "test generated_c2d_standalone_host_over_socket ... ok" "$WORK/rust/test.log" \
    || { tail -40 "$WORK/rust/test.log"; die "Rust standalone C2D host test did not run"; }

  # A c2d daemon is a client target (D7's c2d daemon amendment, #1300): no
  # pub_roots hand-off, and the httpclient crate's client-target trust test
  # reads the OS trust store through SSL_CERT_FILE.
  echo "==> Asserting the Rust c2d daemon's typed HTTP client is a client target"
  [[ -f "$OUT/chassis/httpclient/src/lib.rs" ]] || die "the httpclient crate's lib.rs is missing"
  ! grep -qF 'pub mod pub_roots' "$OUT/chassis/httpclient/src/lib.rs" || die "a c2d daemon got the pub_roots hand-off"
  ! grep -rqF --include='*.rs' --exclude-dir=httpclient 'install_by_service_manager(' "$OUT" || die "a c2d daemon's ServiceManager installs public roots"
  (cd "$OUT" && CARGO_TARGET_DIR="$CROSS_TEST_CARGO_TARGET" cargo test -p httpclient --lib trust) >"$WORK/rust/trust.log" 2>&1 \
    || { tail -60 "$WORK/rust/trust.log"; die "the c2d daemon's typed HTTP client trust tests failed"; }
  grep -q "test_trust_pub_default_certs_reads_the_os_trust_store ... ok" "$WORK/rust/trust.log" \
    || { tail -40 "$WORK/rust/trust.log"; die "the c2d daemon's load_pub_default_certs did not read the OS trust store"; }
  prune_cargo_workspace "$OUT"

  echo "==> c2d-server check PASSED (rust)"
}

run_swift() {
  command -v swift >/dev/null || die "swift is required to build the generated Swift package"
  # The daemon: the generated Go model, served by a daemon main outside it on
  # sm.C2DSocketPath, the declared socket_path.
  generate go swift-daemon
  local DAEMON="$WORK/swift-daemon"
  mkdir -p "$DAEMON/cmd/daemon"
  cp "$TESTDATA/swift-daemon/main.go" "$DAEMON/cmd/daemon/"
  printf 'module example.com/c2dserver\n\ngo 1.23\n' > "$DAEMON/go.mod"
  echo "==> Building the generated Go daemon"
  (cd "$DAEMON" && go mod tidy && go build -o "$DAEMON/daemon" ./cmd/daemon) >"$DAEMON/build.log" 2>&1 \
    || { tail -40 "$DAEMON/build.log"; die "generated Go daemon does not build"; }

  # The client: the generated Swift package, and a consumer of it.
  generate swift
  local OUT="$WORK/swift/model"
  local CLIENT
  CLIENT="$(find "$OUT/Sources" -type f -name C2DClient.swift -print -quit)"
  [[ -n "$CLIENT" ]] || die "no generated Swift C2DClient.swift under $OUT"
  grep -qF '"/tmp/tacplus-c2d-server-check/daemon.sock"' "$CLIENT" \
    || die "Swift C2DClient's default socket is not the declared socket_path"
  cp -R "$TESTDATA/swift-default-dial" "$WORK/swift/consumer"
  echo "==> Building the Swift consumer of the generated package"
  (cd "$WORK/swift/consumer" && swift build) >"$WORK/swift/build.log" 2>&1 \
    || { tail -60 "$WORK/swift/build.log"; die "Swift consumer of the generated package does not build"; }

  local socket="/tmp/tacplus-c2d-server-check/daemon.sock"
  rm -f "$socket"
  "$DAEMON/daemon" >"$DAEMON/daemon.log" 2>&1 &
  local daemon_pid=$!
  # The bound only guards a hung daemon: on a loaded runner its start can take
  # well past 10s (#778).
  local tries=0
  until [[ -S "$socket" ]]; do
    kill -0 "$daemon_pid" 2>/dev/null || { cat "$DAEMON/daemon.log"; die "Go daemon exited before listening"; }
    (( ++tries < 3000 )) || { kill "$daemon_pid"; die "no c2d socket at $socket"; }
    sleep 0.04
  done

  # The consumer cycles the client (create, call, tear down) this many times
  # for each of its two calls: issue #803's abort, "freed pointer was not the
  # last allocation" in the teardown, struck one run in three at 100
  # iterations and two in three at 1000 on Swift 6.1.3, so one dial would
  # pass by luck. 2000 take some twenty seconds.
  local iterations=2000
  echo "==> Dialing the Go daemon with the Swift C2DClient's default socket ($iterations times)"
  local rc=0
  # SWIFT_BACKTRACE gets a stack out of a Swift-level trap (a precondition,
  # a fatalError). The runtime's own aborts, #803's among them, print their
  # one line and nothing more, so a failure also shows the daemon's log and
  # the grpc-swift versions the consumer resolved, which Package.swift floats.
  # A deadline, as the Java self-tests' (#778): a call that never completes
  # fails this leg with its log instead of holding the gate (124 or 137).
  (cd "$WORK/swift/consumer" && SWIFT_BACKTRACE=enable=yes,interactive=no timeout --kill-after=20 "${C2D_SWIFT_DIAL_TIMEOUT:-600}" swift run --skip-build C2DDefaultDial "$iterations") >"$WORK/swift/dial.log" 2>&1 || rc=$?
  kill "$daemon_pid"
  wait "$daemon_pid" || true
  cat "$WORK/swift/dial.log"
  if [[ $rc -ne 0 ]]; then
    echo "--- Swift consumer exit status $rc; daemon log:"
    cat "$DAEMON/daemon.log"
    echo "--- grpc-swift versions the consumer resolved:"
    grep -A6 '"identity" : "grpc-swift' "$WORK/swift/consumer/Package.resolved" | grep -E '"identity"|"version"' || true
    die "Swift C2DClient() did not reach the daemon"
  fi
  grep -q "swift default C2D dial passed" "$WORK/swift/dial.log" || die "Swift dial exited 0 without its pass line"

  echo "==> c2d-server check PASSED (swift)"
}

for language in $LANGUAGES; do
  case "$language" in
    go) run_go ;;
    java) run_java ;;
    rust) run_rust ;;
    swift) run_swift ;;
    *) die "unsupported language: $language" ;;
  esac
done
