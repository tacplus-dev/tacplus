// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pyRedoLogTornDriver drives the rendered Python RedoLog (AP-17, tacplus#1295).
const pyRedoLogTornDriver = `
import os, sys, tempfile
sys.path.insert(0, sys.argv[1])
from stub.diskstore.compress import Codec
from stub.diskstore.path import store_path
from stub.diskstore.redolog import Inserter, Record, RedoLog

TORN = b'{"key":"z","deleted":fa'

def line(key, v):
    return ('{"key":"%s","deleted":false,"payload":{"v":%d}}\n' % (key, v)).encode()

class Collect(Inserter):
    def __init__(self):
        self.recs = []
    def insert(self, rec):
        self.recs.append(rec)

def restore_all(base):
    log = RedoLog.open(base, "/drpepper", "verifying_keys", 0, Codec.NONE)
    try:
        c = Collect()
        log.restore(c)
        return log, c.recs
    except BaseException:
        log.close()
        raise

def values(recs):
    return {r.key: r.payload["v"] for r in recs}

SURVIVORS = {
    "active": {"a": 1, "b": 1},
    "temp": {"a": 1, "b": 2, "c": 3},
    "building": {"a": 1, "b": 1, "c": 3},
}
fails = []
for stage in ("active", "temp", "building"):
    base = tempfile.mkdtemp(dir=sys.argv[1])
    active = store_path(base, "/drpepper", "verifying_keys", ".log")
    os.makedirs(os.path.dirname(active), exist_ok=True)
    data = line("a", 1) + line("b", 1)
    if stage == "active":
        data += TORN
    elif stage == "temp":
        with open(active + ".temp", "wb") as f:
            f.write(line("b", 2) + line("c", 3) + TORN)
    else:
        with open(active + ".building", "wb") as f:
            f.write(line("a", 1) + line("b", 1) + line("c", 3) + TORN)
    with open(active, "wb") as f:
        f.write(data)
    try:
        log, recs = restore_all(base)
        if len(recs) != len(SURVIVORS[stage]) or values(recs) != SURVIVORS[stage]:
            fails.append(stage + ": restored %r, want %r" % (values(recs), SURVIVORS[stage]))
        log.append(Record(key="d", payload={"v": 4}))
        log.close()
        log, recs = restore_all(base)
        log.close()
        if values(recs) != dict(SURVIVORS[stage], d=4):
            fails.append(stage + ": after the next append restored %r" % values(recs))
    except Exception as e:
        fails.append(stage + ": restore with a torn last line failed: %r" % e)

# Only an unterminated last line is forgiven: a corrupt complete line fails closed.
base = tempfile.mkdtemp(dir=sys.argv[1])
active = store_path(base, "/drpepper", "verifying_keys", ".log")
os.makedirs(os.path.dirname(active), exist_ok=True)
with open(active, "wb") as f:
    f.write(line("a", 1) + b"not-json\n" + line("b", 1) + TORN)
try:
    log, recs = restore_all(base)
    log.close()
    fails.append("restored a log with a corrupt complete line: %r" % recs)
except Exception:
    pass

print("\n".join(fails) if fails else "ok")
`

// TestPythonRedoLogRestoreDropsTornLastLines renders the Python diskstore
// chassis and drives its RedoLog under python3 (AP-17, tacplus#1295): a crash
// mid-append leaves an unterminated last line in the active log or the temp
// log, and a crash while the temp log is folded in leaves one in the baseline.
// None was acknowledged, so restore drops each and the next append starts on a
// line of its own. A complete line that does not decode still fails closed.
func TestPythonRedoLogRestoreDropsTornLastLines(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		if os.Getenv("TACPLUS_CONTAINER") != "" || os.Getenv("CI") != "" {
			t.Fatal("python3 is required in the gate image: the Python RedoLog torn-tail check cannot run")
		}
		t.Skip("no python3; skipping the Python RedoLog torn-tail check")
	}
	files := map[string]string{"stub/__init__.py": "", "driver.py": pyRedoLogTornDriver}
	for _, name := range []string{"__init__", "compress", "error", "fsutil", "path", "redolog", "schedule", "snapshot"} {
		files["stub/diskstore/"+name+".py"] = renderPyTemplate(t, "python/chassis/diskstore", name+".py.tmpl", nil)
	}
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, py, "-I", filepath.Join(dir, "driver.py"), dir).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("driver failed: %v\n%s", err, out)
	}
}
