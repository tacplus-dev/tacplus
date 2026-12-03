// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// The typescript leg of the trace-id gate (issue #265): sets every value of
// cross-test/fixtures/trace_id_vectors.json on a generated TraceIdRequest's
// trace_id (field 200) and runs the GENERATED validation. expect ok passes; any
// other expect is refused with an error naming trace_id and the reason, never
// containing the value. run.sh copies this file beside the built model.

import { readFileSync } from 'node:fs';

import { create } from '@bufbuild/protobuf';

import { validateTraceIdRequest } from '../model/dist/types/traceid/traceid/helpers.js';
import { TraceIdRequestSchema } from '../model/dist/types/traceid/traceid/traceid_pb.js';

const { cases } = JSON.parse(readFileSync(process.argv[2], 'utf8'));

const errors = [];
let accepted = 0;
for (const c of cases) {
  const m = create(TraceIdRequestSchema, { name: 'n', traceId: c.value });
  let err = null;
  try {
    validateTraceIdRequest(m);
  } catch (e) {
    err = e instanceof Error ? e.message : String(e);
  }
  if (c.expect === 'ok') {
    if (err !== null) {
      errors.push(`${c.name}: expected ok, got ${JSON.stringify(err)}`);
    } else {
      accepted += 1;
    }
  } else if (err === null) {
    errors.push(`${c.name}: expected "${c.expect}", but validation passed`);
  } else if (!err.includes('trace_id') || !err.includes(c.expect)) {
    errors.push(`${c.name}: expected trace_id and "${c.expect}", got ${JSON.stringify(err)}`);
  } else if (c.value !== '' && err.includes(c.value)) {
    errors.push(`${c.name}: the refusal echoes the value`);
  }
}

for (const message of errors) {
  console.error(`FAIL: ${message}`);
}
console.log(`trace-id typescript: ${cases.length} cases, ${accepted} accepted`);
process.exit(errors.length === 0 ? 0 : 1);
