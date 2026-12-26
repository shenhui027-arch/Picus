import { stringify } from 'lossless-json';
import { expect, it, vi } from 'vitest';
import { extractRecordRefs, recordRefExploreHref } from '../evidence/logReplay';
import { clearLogRecord, resolveLogExplore } from './logExplore';

vi.mock('../../i18n', () => ({ default: { exists: () => false, t: (key: string) => key } }));

const { fetchLogRecord, logAnalysisPath, logContextPath, logLabelPath, logRecordPath, structuredLogsPath } = await import('./logsApi');
const { toLogBuckets } = await import('./logBuckets');
const { logServiceSelector } = await import('./links');

it('keeps exact numeric tokens in the indexed document shown and copied from the drawer', async () => {
  const ref = { source: 'opensearch' as const, index: 'events', doc_id: 'alpha', revision: 'v1.a' };
  const raw = '{"id":9007199254740993,"span":[1.230000000000000001,1e+400],"label":"23","__proto__":99}';
  const body = `{"available":true,"record_ref":${JSON.stringify(ref)},"document":${raw},"item":{"time":1700000001000.0}}`;
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(body)));
  try {
    const result = await fetchLogRecord(ref);
    expect(result.item?.time).toBe(1700000001000);
    expect(stringify(result.document)).toBe(raw);
  } finally {
    vi.unstubAllGlobals();
  }
});

it('probes identity labels only within the streams of the one service', () => {
  const path = logLabelPath('service_namespace', { start: 100, end: 400 }, logServiceSelector('service_name', 'check"out'));
  const params = new URL(path, 'http://x').searchParams;
  expect(params.get('label')).toBe('service_namespace');
  expect(params.get('query')).toBe('{service_name="check\\"out"}');
  expect(new URL(logLabelPath('service_namespace', { start: 100, end: 400 }), 'http://x').searchParams.has('query')).toBe(false);
});

it('scopes each aggregation to the structured search, keeping pagination and sort on the detail request', () => {
  const range = { start: 101, end: 120 };
  for (const source of ['elasticsearch', 'opensearch'] as const) {
    const filter = {
      source, service: 'shop', environment: 'prod', level: 'error,fatal', host: 'node-1',
      keyword: 'gateway & timeout', trace_id: '0123456789abcdef', indices: ['shop-*', 'payments-*'], order: 'asc' as const,
    };
    const details = new URL(structuredLogsPath(filter, range, { limit: 50, cursor: 'page-2' }), 'http://x').searchParams;
    for (const key of ['limit', 'cursor', 'order']) details.delete(key);
    for (const kind of ['volume', 'stats', 'facets'] as const) {
      const url = new URL(logAnalysisPath(kind, filter, range), 'http://x');
      expect(url.pathname).toBe(`/telemetry/logs/${kind}`);
      expect(Object.fromEntries(url.searchParams)).toEqual(Object.fromEntries(details));
    }
    const buckets = toLogBuckets({
      source_kind: source, step: 10, count: 9, total: 3,
      items: [{ level: 'error', points: [[100000, 2]] }, { level: 'WARNING', points: [[110000, 3]] }, { level: 'unknown', points: [[120000, 4]] }],
    }, range);
    expect(buckets.map(b => [b.error, b.warn, b.other])).toEqual([[2, 0, 0], [0, 3, 0], [0, 0, 4]]);
    expect(buckets.map(b => [b.labelTime, b.time])).toEqual([[101000, 110000], [110000, 120000], [120000, 130000]]);
  }
  const query = '{app="shop"}';
  expect(new URL(logAnalysisPath('volume', query, range), 'http://x').searchParams.get('query')).toBe(query);
  expect(toLogBuckets({ step: 10, count: 5, total: 1, items: [{ level: 'warn', points: [[111000, 2], [121000, 3]] }] }, range)
    .map(b => b.warn)).toEqual([2, 3]);
});

it('builds structured ES/OpenSearch log, record, and context paths without raw DSL', () => {
  const search = structuredLogsPath(
    {
      source: 'elasticsearch',
      service: 'checkout',
      environment: 'prod',
      level: 'error',
      trace_id: '0123456789abcdef0123456789abcdef',
      host: 'node-1',
      indices: ['logs-app-*'],
      keyword: 'connection refused',
      order: 'asc',
    },
    { start: 1000, end: 2000 },
    { cursor: 'pit-cursor-1', limit: 100 },
  );
  const searchParams = new URL(search, 'http://x').searchParams;
  expect(search.startsWith('/telemetry/logs?')).toBe(true);
  expect(searchParams.get('source')).toBe('elasticsearch');
  expect(searchParams.get('service')).toBe('checkout');
  expect(searchParams.get('environment')).toBe('prod');
  expect(searchParams.get('level')).toBe('error');
  expect(searchParams.get('trace_id')).toBe('0123456789abcdef0123456789abcdef');
  expect(searchParams.get('host')).toBe('node-1');
  expect(searchParams.get('indices')).toBe('logs-app-*');
  expect(searchParams.get('q')).toBe('connection refused');
  expect(searchParams.get('order')).toBe('asc');
  expect(searchParams.get('cursor')).toBe('pit-cursor-1');
  expect(searchParams.get('limit')).toBe('100');

  const record = logRecordPath({
    source: 'opensearch',
    index: 'logs-prod-2026.12',
    doc_id: 'doc-42',
    environment: 'prod',
  });
  const recordParams = new URL(record, 'http://x').searchParams;
  expect(record.startsWith('/telemetry/logs/record?')).toBe(true);
  expect(recordParams.get('source')).toBe('opensearch');
  expect(recordParams.get('index')).toBe('logs-prod-2026.12');
  expect(recordParams.get('doc_id')).toBe('doc-42');
  expect(recordParams.get('environment')).toBe('prod');

  const ctx = logContextPath(
    { source: 'elasticsearch', index: 'logs-prod-2026.12', doc_id: 'doc-42', environment: 'prod' },
    { before: 15, after: 15, windowSeconds: 120 },
  );
  const ctxParams = new URL(ctx, 'http://x').searchParams;
  expect(ctx.startsWith('/telemetry/logs/context?')).toBe(true);
  expect(ctxParams.get('before')).toBe('15');
  expect(ctxParams.get('after')).toBe('15');
  expect(ctxParams.get('window_seconds')).toBe('120');
});

it('keeps each archived revision through template samples, Explore and both original-record requests', () => {
  const legacy = { source: 'opensearch' as const, index: 'logs-a', doc_id: 'doc-1', environment: 'prod', timestamp: '2026-12-24T10:00:00Z' };
  const first = { ...legacy, revision: 'v1.first' };
  const second = { ...legacy, revision: 'v1.second' };
  const refs = extractRecordRefs({ record_ref: first }, JSON.stringify({
    lines: [{ record_ref: first }, { record_ref: { ...legacy, revision: 'v1.[REDACTED]' } }],
    templates: [{ samples: [{ record_ref: second }, { record_ref: first }] }],
  }));
  expect(refs).toEqual([first, second]);
  for (const ref of [...refs, legacy]) {
    const params = new URL(recordRefExploreHref(ref), 'http://x').searchParams;
    const record = resolveLogExplore(params).record!;
    expect(record).toEqual(ref);
    for (const path of [logRecordPath(record), logContextPath(record)]) {
      expect(new URL(path, 'http://x').searchParams.get('revision')).toBe(params.get('record_revision'));
    }
    clearLogRecord(params);
    expect(params.has('record_revision')).toBe(false);
  }
});

it('keeps Loki step ends and counts ERR as an error without changing the number of buckets', () => {
  const buckets = toLogBuckets({
    step: 10, count: 4, total: 2,
    items: [{ level: 'ERR', points: [[111000, 3]] }, { level: 'info', points: [[121000, 1]] }],
  }, { start: 101, end: 120 });
  expect(buckets.map(b => [b.labelTime, b.time, b.error, b.other])).toEqual([[111000, 111000, 3, 0], [121000, 121000, 0, 1]]);
});
