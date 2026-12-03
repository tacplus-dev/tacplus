#!/usr/bin/env bash
# Copyright (c) 2026 Jody Scott
# SPDX-License-Identifier: Apache-2.0
#
# Budget lanes (#1228): a service declares its spending lanes, their daily
# limits on its Config and the S2S rpcs whose spend they meter
# ((spec.budget_lanes), (spec.budget_lane_limit)), and tacplus generates the
# meter. Generates cross-test/proto-lanes (laned, which spends through a model
# service named llmproxy) in the language given, then:
#
#   - builds a core that meters its llmproxy calls by passing the generated S2S
#     client's method to the generated meter (built, not run);
#   - runs a test of the generated meter: a call is charged the cost its
#     response reports, on the caller's trace_id, until its lane has spent its
#     limit, and then refused before the call (RESOURCE_EXHAUSTED); the spend
#     resets at UTC midnight; a closed lane (limit 0), no lane, a failed call
#     and a missing Config; the balances.
#
# Usage: run.sh --language go|java|rust
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
GATE_DIR="$ROOT_DIR/cross-test/budget-lanes"
PROTO_SRC="$ROOT_DIR/cross-test/proto-lanes"
WORK_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/budget-lanes.XXXXXX")"
LANGUAGE=""

cleanup() {
  rm -rf "$WORK_ROOT"
}
trap cleanup EXIT

die() {
  echo "ERROR: $*" >&2
  exit 1
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --language) LANGUAGE="${2:-}"; shift 2 ;;
    *) die "unknown argument: $1 (usage: run.sh --language go|java|rust)" ;;
  esac
done
case "$LANGUAGE" in
  go|java|rust) ;;
  *) die "--language go|java|rust is required" ;;
esac

TACPLUS_BIN="${TACPLUS_BIN:-$WORK_ROOT/tacplus-local}"
if [[ ! -x "$TACPLUS_BIN" ]]; then
  echo "==> Building local tacplus binary"
  (cd "$ROOT_DIR" && go build -o "$TACPLUS_BIN" .)
fi

PROJECT="$WORK_ROOT/laned-$LANGUAGE"
mkdir -p "$PROJECT"
cat > "$PROJECT/tacplus.yaml" <<YAML
language: "$LANGUAGE"
kind: service
pkg: "com.gitlab.example.dummy.laned"
src: "$PROTO_SRC"
output-dir: "model"
depends:
  - llmproxy
YAML
echo "==> $LANGUAGE: generating the model of proto-lanes"
(cd "$PROJECT" && "$TACPLUS_BIN" build --config tacplus.yaml --src "$PROTO_SRC" --tag latest) >"$PROJECT/generate.log" 2>&1 || {
  cat "$PROJECT/generate.log" >&2
  die "$LANGUAGE generation failed"
}
MODEL="$PROJECT/model"

case "$LANGUAGE" in
go)
  [[ -f "$MODEL/budgetlanes/budgetlanes.go" ]] || die "go generation wrote no meter (model/budgetlanes/budgetlanes.go)"
  # shellcheck source=../lib/go-compile.sh
  source "$ROOT_DIR/cross-test/lib/go-compile.sh"
  write_go_compile_mod "$PROJECT/go.mod" "gitlab.com/example/dummy/laned"
  cp -r "$GATE_DIR/testdata/go/core" "$PROJECT/"
  cp "$GATE_DIR/testdata/go/budgetlanes_test.go" "$MODEL/budgetlanes/"
  (cd "$PROJECT" && go mod tidy) >"$WORK_ROOT/go-tidy.log" 2>&1 || {
    cat "$WORK_ROOT/go-tidy.log" >&2
    die "go mod tidy failed"
  }
  echo "==> go: the core builds over the generated client, the meter's test passes"
  (cd "$PROJECT" && go build ./... && go vet ./core ./model/budgetlanes && go test -count=1 -v ./model/budgetlanes) >"$WORK_ROOT/go.log" 2>&1 || {
    cat "$WORK_ROOT/go.log" >&2
    die "the go meter did not pass"
  }
  grep -E '^(--- |ok)' "$WORK_ROOT/go.log"
  ;;
rust)
  [[ -f "$MODEL/budget_lanes.rs" ]] || die "rust generation wrote no meter (model/budget_lanes.rs)"
  grep -qx 'pub mod budget_lanes;' "$MODEL/lib.rs" || die "rust generation did not declare budget_lanes in lib.rs"
  # shellcheck source=../lib/cargo-target.sh
  source "$ROOT_DIR/cross-test/lib/cargo-target.sh"
  mkdir -p "$MODEL/tests"
  cp "$GATE_DIR/testdata/rust/budget_lanes_test.rs" "$MODEL/tests/"
  echo "==> rust: the core builds over the generated client, the meter's test passes"
  (cd "$MODEL" && CARGO_TARGET_DIR="$CROSS_TEST_CARGO_TARGET" cargo test --test budget_lanes_test) >"$WORK_ROOT/rust.log" 2>&1 || {
    cat "$WORK_ROOT/rust.log" >&2
    die "the rust meter did not pass"
  }
  grep -E '^(test |test result)' "$WORK_ROOT/rust.log"
  prune_cargo_workspace "$MODEL"
  ;;
java)
  J="com/gitlab/example/dummy/laned"
  JP="com.gitlab.example.dummy.laned"
  [[ -f "$MODEL/src/main/java/$J/model/budgetlanes/Meter.java" ]] || die "java generation wrote no meter ($J/model/budgetlanes/Meter.java)"
  # shellcheck source=../lib/java-compile.sh
  source "$ROOT_DIR/cross-test/lib/java-compile.sh"
  mkdir -p "$PROJECT/src/main/java/$J" "$PROJECT/src/test/java/$J" "$PROJECT/src/test/resources"
  cp "$GATE_DIR/testdata/java/Core.java" "$PROJECT/src/main/java/$J/"
  cp "$GATE_DIR/testdata/java/BudgetLanesTest.java" "$PROJECT/src/test/java/$J/"
  cp "$ROOT_DIR/cross-test/lib/logback-test.xml" "$PROJECT/src/test/resources/logback-test.xml"
  write_java_compile_pom "$PROJECT/pom.xml" "$MODEL"
  # One Maven module with two source roots, the generated tree's and the
  # service's own (the core and the test), and JUnit.
  python3 - "$PROJECT/pom.xml" "$MODEL" "$PROJECT" <<'PY'
import sys
pom, generated, project = sys.argv[1:4]
text = open(pom).read()
def once(old, new):
    global text
    if text.count(old) != 1:
        sys.exit("expected exactly one %r in %s" % (old, pom))
    text = text.replace(old, new)
def roots(kind):
    return "".join("\n                <root>%s/src/%s/java</root>" % (d, kind) for d in (generated, project))
once("""        </configuration>
      </plugin>
    </plugins>""", """        </configuration>
        <executions>
          <execution>
            <id>default-compile</id>
            <configuration>
              <compileSourceRoots>%s
              </compileSourceRoots>
            </configuration>
          </execution>
          <execution>
            <id>default-testCompile</id>
            <configuration>
              <compileSourceRoots>%s
              </compileSourceRoots>
            </configuration>
          </execution>
        </executions>
      </plugin>
      <plugin>
        <groupId>org.apache.maven.plugins</groupId>
        <artifactId>maven-surefire-plugin</artifactId>
        <version>3.5.4</version>
        <configuration>
          <useModulePath>false</useModulePath>
        </configuration>
      </plugin>
    </plugins>""" % (roots("main"), roots("test")))
once("\n  </dependencies>\n", """
    <dependency>
      <groupId>org.junit.jupiter</groupId>
      <artifactId>junit-jupiter</artifactId>
      <version>6.0.2</version>
      <scope>test</scope>
    </dependency>
  </dependencies>
""")
open(pom, "w").write(text)
PY
  java_env="$(java_home_env)"
  echo "==> java: the core builds over the generated client, the meter's test passes"
  (cd "$PROJECT" && env ${java_env:+"$java_env"} mvn -q -Dtest=BudgetLanesTest -Dsurefire.failIfNoSpecifiedTests=false test) >"$WORK_ROOT/java.log" 2>&1 || {
    cat "$WORK_ROOT/java.log" >&2
    die "the java meter did not pass"
  }
  report="$PROJECT/target/surefire-reports/$JP.BudgetLanesTest.txt"
  grep -q "Tests run: 5, Failures: 0, Errors: 0, Skipped: 0" "$report" || {
    cat "$report" >&2 || true
    die "the java meter's test did not run its 5 tests"
  }
  cat "$report"
  ;;
esac
echo "==> budget-lanes: $LANGUAGE passes"
