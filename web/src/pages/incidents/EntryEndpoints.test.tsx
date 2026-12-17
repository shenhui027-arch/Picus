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
  const tied = [read, sample('GET /orders', 500, 0)];
  expect(compareEndpoints([], tied)).toEqual(compareEndpoints([], [...tied].reverse()));
  expect(rows).toEqual([
    { name: 'POST /pay', before: old, after: pay, baseline: 2, failures: 25,
      reason: null, change: { failures: 23, requests: -115, points: 19 } },
    { name: 'GET /pay', before: undefined, after: read, baseline: null, failures: 0, reason: 'noBaseline', change: null },
    { name: 'GET /health', before: undefined, after: unmeasured, baseline: null, failures: null, reason: 'noBaseline', change: null },
    { name: 'GET /orders', before: gone, after: undefined, baseline: 4, failures: null, reason: 'noCurrent', change: null },
  ]);
});

it('keeps volume and error rate separate and withholds changes for sparse or incomplete windows', () => {
  const sample = (requests: number, error_rate: number | null) => ({ labels: { span_name: '/api' }, requests, error_rate });
  const compare = (before: ReturnType<typeof sample>, after: ReturnType<typeof sample>) =>
    compareEndpoints([before], [after])[0];
  expect(compare(sample(100, 0.1), sample(200, 0.1)).change).toEqual({ failures: 10, requests: 100, points: 0 });
  expect(compare(sample(100, 0.1), sample(100, 0)).change).toEqual({ failures: -10, requests: 0, points: -10 });
  expect(compare(sample(100, 0), sample(100, 0)).change).toEqual({ failures: 0, requests: 0, points: 0 });
  expect(compare(sample(99, 0), sample(200, 1))).toMatchObject({ failures: 200, change: null, reason: 'low' });
  expect(compare(sample(100, 1), sample(0, 0))).toMatchObject({ failures: 0, change: null, reason: 'low' });
  expect(compare(sample(100, null), sample(100, 1))).toMatchObject({ baseline: null, change: null, reason: 'noBaseline' });
  expect(compare(sample(100, 0), sample(100, null))).toMatchObject({ failures: null, change: null, reason: 'noCurrent' });
});

it('only reports a zero entry error count when matching traces were inspected', () => {
  expect(traceCounts({})).toBeNull();
  expect(traceCounts({ matched_traces: 0, error_traces: 0 })).toBeNull();
  expect(traceCounts({ matched_traces: 3 })).toBeNull();
  expect(traceCounts({ matched_traces: 3, error_traces: 0 })).toEqual({ matched: 3, errors: 0 });
  expect(traceCounts({ matched_traces: 3, error_traces: 1 })).toEqual({ matched: 3, errors: 1 });
});
