import { expect, it, vi } from 'vitest';

vi.mock('../../i18n', () => ({ default: { exists: () => false, t: (key: string) => key } }));

const { logContextPath, logLabelPath, logRecordPath, structuredLogsPath } = await import('./logsApi');
const { logServiceSelector } = await import('./links');

it('probes identity labels only within the streams of the one service', () => {
  const path = logLabelPath('service_namespace', { start: 100, end: 400 }, logServiceSelector('service_name', 'check"out'));
  const params = new URL(path, 'http://x').searchParams;
  expect(params.get('label')).toBe('service_namespace');
  expect(params.get('query')).toBe('{service_name="check\\"out"}');
  expect(new URL(logLabelPath('service_namespace', { start: 100, end: 400 }), 'http://x').searchParams.has('query')).toBe(false);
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
