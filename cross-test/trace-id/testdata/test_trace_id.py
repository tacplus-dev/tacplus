# Copyright (c) 2026 Jody Scott
# SPDX-License-Identifier: Apache-2.0

"""The python leg of the trace-id gate (issue #265).

Sets every value of cross-test/fixtures/trace_id_vectors.json on a generated
TraceIdRequest's trace_id (field 200) and runs the GENERATED validation:
expect ok passes; any other expect is refused with an error naming trace_id
and the reason, never containing the value.

    python3 test_trace_id.py <fixture> <package>
"""

import importlib
import json
import sys


def main() -> int:
    if len(sys.argv) != 3:
        print("usage: test_trace_id.py <fixture> <package>")
        return 2
    fixture, package = sys.argv[1], sys.argv[2]

    module = f"{package}.types.traceid.traceidclient"
    pb2 = importlib.import_module(f"{module}.traceid_pb2")
    helpers = importlib.import_module(f"{module}.helpers")

    with open(fixture, encoding="utf-8") as f:
        cases = json.load(f)["cases"]

    failures = []
    accepted = 0
    for c in cases:
        value, expect = c["value"], c["expect"]
        msg = pb2.TraceIdRequest(name="n", trace_id=value)
        try:
            helpers.validate_trace_id_request(msg)
            err = None
        except Exception as e:  # noqa: BLE001 - every refusal counts
            err = str(e)
        if expect == "ok":
            if err is not None:
                failures.append(f"{c['name']}: expected ok, got {err!r}")
            else:
                accepted += 1
        elif err is None:
            failures.append(f"{c['name']}: expected {expect!r}, but validation passed")
        elif "trace_id" not in err or expect not in err:
            failures.append(f"{c['name']}: expected trace_id and {expect!r}, got {err!r}")
        elif value and value in err:
            failures.append(f"{c['name']}: the refusal echoes the value")

    for f in failures:
        print(f"MISMATCH {f}")
    print(f"trace-id python: {len(cases)} cases, {accepted} accepted")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
