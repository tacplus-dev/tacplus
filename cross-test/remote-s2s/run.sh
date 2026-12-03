#!/usr/bin/env bash
# Remote S2S (tacplus#204) behaviour gate: generated S2S clients to a peer
# service at another site (another cluster of the fleet, or another
# deployment with its own kernel and trust domain).
#
# The fixture (proto/svc/relay.proto) is a service that calls itself at
# another site, as redo calls redo at its second site: it declares
# (spec.grpc_s2s_client) {remote: true} of its own surface and admits only its
# own identity from another site (remote_auth_services). Every leg first
# checks generation: a remote client its peer would not admit, and a
# remote_auth_services entry that is not a service name, fail it.
#
# rust: generate the fixture, assert the ServiceManager reads remote_sites,
# hands the authorizer the remote sites and exposes sm.s2s_remote(), and run
# testdata/rust/s2sm/remote_s2s_test.rs as a test module of s2sm (it reaches
# the manager's private TLS listener and authorizer adapter): two sites in
# process, each with its own fake kernel (signing key, issuer, JWKS) and CA,
# over real TLS; site A's relay reaches site B's through the generated remote
# client, once with B in another trust domain and once in the same trust
# domain with its own keys. The declared peer is admitted; another service, a
# workload, a user, a token for another site or service, an unknown issuer, a
# local token, and (across trust domains) site A's key asserting site B's
# identity are refused; an rpc whose own auth_services names no remote caller
# refuses it; the client refuses a server certificate for another service or
# from another trust domain.
#
# go: the same, sm.Remote(), and testdata/go/s2sm/remote_s2s_test.go in the
# generated s2sm package with -race, beside the remotesite chassis tests.
#
# java: generate the fixture, assert the ServiceManager reads remote_sites,
# hands the authorizer the remote sites and exposes sm.remote(), compile the
# model with the shared pom (cross-test/lib/java-compile.sh, warnings fail),
# and run testdata/java/RemoteS2STest.java in the s2sm package with JUnit: the
# same two sites and cases as the rust leg, over real TLS.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
PROTO_SRC="$ROOT_DIR/cross-test/remote-s2s/proto"
TESTDATA="$ROOT_DIR/cross-test/remote-s2s/testdata"
LANGUAGE="rust"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --language) LANGUAGE="$2"; shift 2 ;;
    *) echo "unknown arg: $1" >&2; exit 2 ;;
  esac
done

die() { echo "remote-s2s check FAILED: $*" >&2; exit 1; }

case "$LANGUAGE" in
  rust|go|java) ;;
  *) die "the remote S2S fixture supports --language rust, go or java" ;;
esac

TACPLUS_BIN="${TACPLUS_BIN:-$ROOT_DIR/target/tacplus-remote-s2s-check}"
if [[ ! -x "$TACPLUS_BIN" || -z "${TACPLUS_BIN_PREBUILT:-}" ]]; then
  echo "==> Building tacplus binary"
  (cd "$ROOT_DIR" && go generate ./pkg/internal/proto/spec/... && go build -o "$TACPLUS_BIN" .)
fi

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
cat > "$WORK/tacplus.yaml" <<EOF
language: "$LANGUAGE"
pkg: "com.example.relay"
src: "$PROTO_SRC"
output-dir: "tacplus"
EOF

generate() { # dir src
  (cd "$1" && TACPLUS_PYTHON="${TACPLUS_PYTHON:-python3}" "$TACPLUS_BIN" build --config tacplus.yaml --src "$2")
}

# refused NAME SED WANT: the fixture with SED applied to relay.proto must fail
# generation, saying WANT.
refused() {
  local name="$1" expr="$2" want="$3" dir="$WORK/refused-$1"
  mkdir -p "$dir"
  cp -R "$PROTO_SRC" "$dir/proto"
  sed -i.bak "$expr" "$dir/proto/svc/relay.proto"
  rm -f "$dir/proto/svc/relay.proto.bak"
  sed "s#src: .*#src: \"$dir/proto\"#" "$WORK/tacplus.yaml" > "$dir/tacplus.yaml"
  local out
  if out="$(generate "$dir" "$dir/proto" 2>&1)"; then
    die "$name was generated"
  fi
  grep -qF "$want" <<<"$out" || die "$name was refused for another reason: $(tail -5 <<<"$out")"
}

echo "==> Generation must refuse what a peer would refuse"
refused undeclared-peer 's/remote_auth_services: \["relay"\]/remote_auth_services: ["other"]/' \
  'whose remote_auth_services does not admit "relay"'
refused any-service 's/remote_auth_services: \["relay"\]/remote_auth_services: ["*"]/' \
  'remote_auth_services entry "*" is not a service name'

echo "==> Generating the remote S2S fixture ($LANGUAGE)"
generate "$WORK" "$PROTO_SRC" || die "generation failed"
OUT="$WORK/tacplus/model"

case "$LANGUAGE" in
  rust)
    command -v cargo >/dev/null || die "cargo is required to test generated Rust output"
    # shellcheck source=../lib/cargo-target.sh
    source "$ROOT_DIR/cross-test/lib/cargo-target.sh"
    SM="$OUT/s2sm/mod.rs"
    [[ -f "$OUT/s2sm/internal/grpc/clients/remote_grpc_clients.rs" ]] || die "the remote client group was not generated"
    grep -q 'pub fn s2s_remote(&self) -> &RemoteGrpcClients' "$SM" || die "the ServiceManager does not expose sm.s2s_remote()"
    grep -q 'authorizer.set_remote_sites(remote_sites.clone());' "$SM" || die "the authorizer is not handed the remote sites"
    grep -q 'remote_site_configs(&cfg)' "$SM" || die "the ServiceManager does not read remote_sites"
    grep -q 'im.token_for_external(&aud)' "$SM" || die "remote tokens do not come from the identity manager's external mint"
    grep -q 'auth.set_method_remote_auth("relay.Relay/Get", &\["relay"\]);' "$OUT"/s2sm/internal/grpc/servers/svc/relay/relay.rs \
      || die "Relay.Get does not admit relay from another site"
    if grep -q 'set_method_remote_auth("relay.Relay/Ping"' "$OUT"/s2sm/internal/grpc/servers/svc/relay/relay.rs; then
      die "Relay.Ping, narrowed to stratum, admits a remote caller"
    fi

    cp "$TESTDATA/rust/s2sm/remote_s2s_test.rs" "$OUT/s2sm/"
    printf '\n#[cfg(test)]\nmod remote_s2s_test;\n' >> "$SM"
    echo "==> Running the remote S2S tests (rust)"
    (cd "$OUT" && cargo test --lib remote_s2s_) >"$WORK/test.log" 2>&1 \
      || { tail -60 "$WORK/test.log" >&2; die "remote S2S tests failed"; }
    for t in remote_s2s_another_trust_domain remote_s2s_same_trust_domain_other_keys \
      remote_s2s_client_refuses_a_wrong_server_certificate remote_s2s_config_reads_sites; do
      grep -q "$t ... ok" "$WORK/test.log" || die "$t did not run"
    done
    prune_cargo_workspace "$OUT"
    ;;
  go)
    command -v go >/dev/null || die "go is required to test generated Go output"
    SM="$OUT/s2sm/s2sm.go"
    [[ -f "$OUT/s2sm/grpc/clients/remote/remote.go" ]] || die "the remote client group was not generated"
    [[ -f "$OUT/chassis/remotesite/remotesite.go" ]] || die "chassis remotesite missing"
    grep -q 'func (sm \*ServiceManager) Remote() \*smremote.Clients' "$SM" || die "the ServiceManager does not expose sm.Remote()"
    grep -q 'sm.auth.SetRemoteSites(sites)' "$SM" || die "the authorizer is not handed the remote sites"
    grep -q 'remotesite.FromConfig(sm.cfg)' "$SM" || die "the ServiceManager does not read remote_sites"
    grep -q 'identity.TokenForExternal(aud)' "$SM" || die "remote tokens do not come from the identity manager's external mint"
    grep -q 'auth.SetMethodRemoteAuth("relay.Relay/Get", \[\]string{"relay"})' "$OUT"/s2sm/grpc/servers/svc/relay/relay.go \
      || die "Relay.Get does not admit relay from another site"
    if grep -q 'SetMethodRemoteAuth("relay.Relay/Ping"' "$OUT"/s2sm/grpc/servers/svc/relay/relay.go; then
      die "Relay.Ping, narrowed to stratum, admits a remote caller"
    fi
    cp "$TESTDATA/go/s2sm/remote_s2s_test.go" "$OUT/s2sm/"
    # The fixture's own dependency pins (proto/dependencies.yaml), not a copy.
    {
      printf 'module example.com/relay/tacplus/model\n\ngo 1.23\n\nrequire (\n'
      awk '/^    go:$/{f=1;next} /^    [a-z]+:$/{f=0} f && /^            [^ ]+: [^ ]+$/{sub(/^ +/,""); sub(/:/,""); gsub(/"/,""); print "\t"$0}' \
        "$PROTO_SRC/dependencies.yaml"
      printf ')\n'
    } > "$OUT/go.mod"
    echo "==> Running the remote S2S tests (go)"
    (cd "$OUT" && go mod tidy && go vet ./chassis/remotesite ./s2sm \
      && go test -race -count=1 ./chassis/remotesite \
      && go test -race -count=1 -timeout 600s ./s2sm -run '^TestRemoteS2S' -v) >"$WORK/test.log" 2>&1 \
      || { tail -60 "$WORK/test.log" >&2; die "remote S2S tests failed"; }
    for t in TestRemoteS2SAnotherTrustDomain TestRemoteS2SSameTrustDomainOtherKeys \
      TestRemoteS2SClientRefusesAWrongServerCertificate TestRemoteS2SConfigReadsSites; do
      grep -q -- "--- PASS: $t " "$WORK/test.log" || die "$t did not run"
    done
    ;;
  java)
    command -v mvn >/dev/null || die "mvn is required to test generated Java output"
    # shellcheck source=../lib/java-compile.sh
    source "$ROOT_DIR/cross-test/lib/java-compile.sh"
    JPKG="$OUT/src/main/java/com/example/relay/model"
    SM="$JPKG/s2sm/ServiceManager.java"
    WRAPPER="$JPKG/s2sm/internal/grpc/servers/svc/relay/Relay.java"
    [[ -f "$JPKG/s2sm/internal/grpc/clients/RemoteGrpcClients.java" ]] || die "the remote client group was not generated"
    [[ -f "$JPKG/chassis/servicemanager/RemoteSites.java" ]] || die "chassis RemoteSites missing"
    grep -q 'public RemoteGrpcClients remote()' "$SM" || die "the ServiceManager does not expose sm.remote()"
    grep -q 'authorizer.setRemoteSites(remoteSites);' "$SM" || die "the authorizer is not handed the remote sites"
    grep -q 'remoteSiteConfigs(config)' "$SM" || die "the ServiceManager does not read remote_sites"
    grep -q 'identity.tokenForExternal(aud)' "$SM" || die "remote tokens do not come from the identity manager's external mint"
    grep -q 'authorizer.setMethodRemoteAuth("Relay/Get", java.util.List.of("relay"));' "$WRAPPER" \
      || die "Relay.Get does not admit relay from another site"
    if grep -q 'setMethodRemoteAuth("Relay/Ping"' "$WRAPPER"; then
      die "Relay.Ping, narrowed to stratum, admits a remote caller"
    fi

    TEST_DIR="$OUT/src/test/java/com/example/relay/model/s2sm"
    mkdir -p "$TEST_DIR" "$OUT/src/test/resources"
    cp "$TESTDATA"/java/*.java "$TEST_DIR/"
    cp "$ROOT_DIR/cross-test/lib/logback-test.xml" "$OUT/src/test/resources/logback-test.xml"
    write_java_compile_pom "$OUT/pom.xml" "$OUT"
    # The shared compile pom, plus the test sources and JUnit to run them.
    python3 - "$OUT/pom.xml" "$OUT" <<'PY'
import sys
pom, src = sys.argv[1:3]
text = open(pom).read()
main = "<sourceDirectory>%s/src/main/java</sourceDirectory>" % src
plugins = "\n    </plugins>\n"
deps = "\n  </dependencies>\n"
for needle in (main, plugins, deps):
    if text.count(needle) != 1:
        sys.exit("expected exactly one %r in %s" % (needle, pom))
text = text.replace(main, main + "\n    <testSourceDirectory>%s/src/test/java</testSourceDirectory>" % src)
text = text.replace(plugins, "\n      <plugin>\n        <groupId>org.apache.maven.plugins</groupId>\n"
    "        <artifactId>maven-surefire-plugin</artifactId>\n        <version>3.5.4</version>\n"
    "        <configuration>\n          <useModulePath>false</useModulePath>\n        </configuration>\n"
    "      </plugin>" + plugins)
text = text.replace(deps, "\n    <dependency>\n      <groupId>org.junit.jupiter</groupId>\n"
    "      <artifactId>junit-jupiter</artifactId>\n      <version>6.0.2</version>\n"
    "      <scope>test</scope>\n    </dependency>" + deps)
open(pom, "w").write(text)
PY

    echo "==> Running the remote S2S tests (java)"
    java_env="$(java_home_env)"
    (cd "$OUT" && env ${java_env:+"$java_env"} mvn -q -Dtest=RemoteS2STest test) >"$WORK/test.log" 2>&1 \
      || { tail -80 "$WORK/test.log" >&2; die "remote S2S tests failed"; }
    report="$OUT/target/surefire-reports/TEST-com.example.relay.model.s2sm.RemoteS2STest.xml"
    [[ -f "$report" ]] || die "no surefire report for RemoteS2STest"
    for t in remoteS2SAnotherTrustDomain remoteS2SSameTrustDomainOtherKeys \
      remoteS2SClientRefusesAWrongServerCertificate remoteS2SConfigReadsSites; do
      grep -q "testcase name=\"$t\"" "$report" || die "$t did not run"
    done
    grep -q 'tests="4"' "$report" || die "RemoteS2STest did not run its 4 tests"
    { grep -q 'failures="0"' "$report" && grep -q 'errors="0"' "$report"; } || die "RemoteS2STest failed"
    ;;
esac

echo "remote-s2s check passed ($LANGUAGE)"
