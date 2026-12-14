import { expect, it } from 'vitest';
import { compareEndpoints, traceCounts } from './EntryEndpoints';

it('pairs exact span names once, ranks estimated failures, and distinguishes absent data from zero', () => {
  const sample = (span_name: string, requests: number | null, error_rate: number | null) =>
    ({ labels: { span_name }, requests, error_rate });
  const pay = sample('POST /pay', 125.4, 0.2);
  const read = sample('GET /pay', 500, 0);
  const old = sample('POST /pay', 240, 0.01);
  const gone = sample('GET /orders', 5, 0.8);
  const unmeasured = sample('GET /health', 12, null);
  const rows = compareEndpoints([old, gone], [read, pay, pay, unmeasured, sample('', 1, 1)]);
  expect(rows).toEqual([
    { name: 'POST /pay', before: old, after: pay, failures: 25 },
    { name: 'GET /pay', before: undefined, after: read, failures: 0 },
    { name: 'GET /health', before: undefined, after: unmeasured, failures: null },
    { name: 'GET /orders', before: gone, after: undefined, failures: null },
  ]);
});

it('only reports a zero entry error count when matching traces were inspected', () => {
  expect(traceCounts({})).toBeNull();
  expect(traceCounts({ matched_traces: 0, error_traces: 0 })).toBeNull();
  expect(traceCounts({ matched_traces: 3 })).toBeNull();
  expect(traceCounts({ matched_traces: 3, error_traces: 0 })).toEqual({ matched: 3, errors: 0 });
  expect(traceCounts({ matched_traces: 3, error_traces: 1 })).toEqual({ matched: 3, errors: 1 });
});
