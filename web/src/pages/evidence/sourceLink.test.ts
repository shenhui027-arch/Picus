import { describe, expect, it } from 'vitest';
import { evidenceRecord } from '../investigate/reportEvidence';
import { extractRecordRefs, recordRefExploreHref, recordedLogs, recordedTraces, sourceLinkFor, supportingLines } from './sourceLink';

const AT = '2026-11-25T10:00:00Z';

it('keeps the archived trace search distinct from its finding and only projects intact hits', () => {
  const step = { id: 3, ref: 'E3', name: 'query_traces', arguments: { service: 'payment' },
    duration_ms: 15, status: 'ok', truncated: false, summary: 'one error', result: 'one error' };
  const row = { trace_id: '0123456789abcdef0123456789abcdef', root_service: 'checkout', root_operation: 'POST /checkout',
    start: AT, duration_ms: 12.345, span_count: 4, error_spans: 2 };
  const raw = JSON.stringify({ returned: 1, traces: [row] });
  const item = evidenceRecord('E3', { ...step, concluded: true, full_result: raw });
  expect(item.result).toBe(raw);
  expect(recordedTraces(item.tool, item.result!)?.rows).toEqual([{
    id: row.trace_id, service: 'checkout', operation: 'POST /checkout', start: AT, duration: 12.345, spans: 4, errors: 2,
  }]);
  expect(evidenceRecord('E3', step)).toMatchObject({ summaryOnly: true, result: undefined });
  expect(evidenceRecord('E3', { ...step, result: raw }).result).toBe(raw);
  expect(recordedTraces(item.tool, '{"returned":0,"traces":[]}')?.rows).toEqual([]);
  expect(recordedTraces(item.tool, raw.slice(0, -1))).toBeNull();
  expect(recordedTraces(item.tool, JSON.stringify({ returned: 1, traces: [{ ...row, duration_ms: null }] }))).toBeNull();
  expect(recordedTraces('get_trace', raw)).toBeNull();
});

describe('sourceLinkFor', () => {
  it('maps metrics tools with explicit window to Explore metrics tab', () => {
    const link = sourceLinkFor({
      tool: 'query_promql',
      args: {
        query: 'rate(http_requests_total{status=~"5.."}[5m])',
        start: '2026-11-25T09:00:00Z',
        end: '2026-11-25T10:00:00Z',
      },
      at: AT,
    });
    expect(link).not.toBeNull();
    expect(link?.labelKey).toBe('metrics');
    const url = new URL(link!.href, 'http://localhost');
    expect(url.pathname).toBe('/explore');
    expect(url.searchParams.get('tab')).toBe('metrics');
    expect(url.searchParams.get('query')).toBe('rate(http_requests_total{status=~"5.."}[5m])');
    expect(url.searchParams.get('from')).toBe(String(Math.floor(Date.parse('2026-11-25T09:00:00Z') / 1000)));
    expect(url.searchParams.get('to')).toBe(String(Math.ceil(Date.parse('2026-11-25T10:00:00Z') / 1000)));
  });

  it('falls back to 15 minutes before `at` when metric args carry no window', () => {
    const link = sourceLinkFor({
      tool: 'get_metric_series',
      args: { expr: 'up{job="api"}' },
      at: AT,
    });
    expect(link).not.toBeNull();
    expect(link?.labelKey).toBe('metrics');
    const url = new URL(link!.href, 'http://localhost');
    expect(url.searchParams.get('tab')).toBe('metrics');
    expect(url.searchParams.get('query')).toBe('up{job="api"}');
    const to = Math.ceil(Date.parse(AT) / 1000);
    expect(url.searchParams.get('from')).toBe(String(to - 900));
    expect(url.searchParams.get('to')).toBe(String(to));
  });

  it.each([
    ['query_promql', { query: 'up' }, 60],
    ['query_logql', { query: '{service_name="api"}' }, 60],
    ['log_stats', { service: 'api' }, 60],
    ['log_overview', { services: ['api'] }, 30],
  ] as const)('%s uses its backend default window of %i minutes', (tool, args, minutes) => {
    const link = sourceLinkFor({ tool, args, at: AT });
    const { searchParams } = new URL(link!.href, 'http://localhost');
    expect(Number(searchParams.get('to'))).toBe(Date.parse(AT) / 1000);
    expect(Number(searchParams.get('from'))).toBe(Date.parse(AT) / 1000 - minutes * 60);
  });

  it('maps log tools to Explore logs tab with q and time window', () => {
    const direct = sourceLinkFor({
      tool: 'query_logql',
      args: { query: '{service_name="checkout"} |= "timeout"', lookback_minutes: 30 },
      at: AT,
    });
    expect(direct?.labelKey).toBe('logs');
    const directUrl = new URL(direct!.href, 'http://localhost');
    expect(directUrl.pathname).toBe('/explore');
    expect(directUrl.searchParams.get('tab')).toBe('logs');
    expect(directUrl.searchParams.get('q')).toBe('{service_name="checkout"} |= "timeout"');
    const to = Math.ceil(Date.parse(AT) / 1000);
    expect(directUrl.searchParams.get('from')).toBe(String(to - 1800));
    expect(directUrl.searchParams.get('to')).toBe(String(to));

    const overview = sourceLinkFor({
      tool: 'log_overview',
      args: { service: 'orders' },
      at: AT,
    });
    expect(overview?.labelKey).toBe('logs');
    const overviewUrl = new URL(overview!.href, 'http://localhost');
    expect(overviewUrl.searchParams.get('q')).toBe('{service_name="orders"}');

    const samples = sourceLinkFor({
      tool: 'log_samples',
      args: { ref: 'S0123456789abcdef:T-000001', logql: '{service_name="orders"} |= "deadlock"' },
      at: AT,
    });
    expect(samples?.labelKey).toBe('logs');
    const { searchParams } = new URL(samples!.href, 'http://localhost');
    expect(searchParams.get('q')).toBe('{service_name="orders"} |= "deadlock"');
    expect(searchParams.has('from')).toBe(false);
    expect(samples?.dropped).toEqual(['ref', 'window']);
  });

  it('uses the detected Loki label only for generated queries', () => {
    const query = (args: object) => {
      const link = sourceLinkFor({ tool: 'log_overview', args, at: AT }, 'app');
      return new URL(link!.href, 'http://localhost').searchParams.get('q');
    };
    expect(query({ service: 'orders' })).toBe('{app="orders"}');
    expect(query({ all: true })).toBe('{app=~".+"}');
    expect(query({ host: 'node-a' })).toBe('{app=~".+"} | host_name="node-a"');
    expect(query({ services: ['orders', 'billing'] })).toBe('{app=~"orders|billing"}');
    expect(query({ selector: '{job="original"}' })).toBe('{job="original"}');
  });

  it('replays only a generated Loki host filter with host compatibility enabled', () => {
    const host = 'node-a';
    const query = '{app=~".+"} | host_name="node-a"';
    for (const args of [{ host }, { host, query }]) {
      const link = sourceLinkFor({ tool: 'log_overview', args, at: AT }, 'app');
      const params = new URL(link!.href, 'http://localhost').searchParams;
      expect(params.get('q')).toBe(query);
      expect(params.get('loki_host_scope')).toBe(args.query ? null : '1');
    }
  });

  it('maps trace tools to Explore traces tab', () => {
    const single = sourceLinkFor({
      tool: 'get_trace',
      args: { trace_id: 'abc123def456' },
      at: AT,
    });
    expect(single).toEqual({
      href: '/explore?tab=traces&trace=abc123def456',
      labelKey: 'traces',
      approximate: false,
      dropped: [],
    });

    const search = sourceLinkFor({
      tool: 'query_traces',
      args: { service: 'payment', endpoint: 'POST /charge', min_duration_ms: 500 },
      at: AT,
    });
    expect(search?.labelKey).toBe('traces');
    const url = new URL(search!.href, 'http://localhost');
    expect(url.pathname).toBe('/explore');
    expect(url.searchParams.get('tab')).toBe('traces');
    expect(url.searchParams.get('service')).toBe('payment');
    expect(url.searchParams.get('endpoint')).toBe('POST /charge');
    expect(url.searchParams.get('min')).toBe('500');
    expect(url.searchParams.get('from')).not.toBeNull();
    expect(url.searchParams.get('to')).not.toBeNull();
  });

  it('reports filters the trace search page cannot reproduce', () => {
    const link = sourceLinkFor({
      tool: 'query_traces',
      args: {
        root_name: 'GET /checkout',
        duration_scope: 'trace',
        min_duration_ms: 200,
        tags: ['span.http.status_code:int=500'],
      },
      at: AT,
    });
    expect(link).toMatchObject({ approximate: true, dropped: ['root_name', 'duration_scope', 'min_duration_ms'] });
    const { searchParams } = new URL(link!.href, 'http://localhost');
    expect(searchParams.get('tag')).toBe('span.http.status_code:int=500');
    expect(searchParams.has('min')).toBe(false);
  });

  it('retains a status-only search and anchors the default window to an explicit end', () => {
    const link = sourceLinkFor({
      tool: 'query_traces',
      args: { status: 'error', end: '2026-11-25T09:00:00.500Z' },
      at: AT,
    });
    const { searchParams } = new URL(link!.href, 'http://localhost');
    expect(searchParams.get('status')).toBe('error');
    expect(Number(searchParams.get('from'))).toBe(Date.parse('2026-11-25T08:00:00Z') / 1000);
    expect(Number(searchParams.get('to'))).toBe(Date.parse('2026-11-25T09:00:00Z') / 1000);
    expect(link).toMatchObject({ approximate: false, dropped: [] });
  });

  it('maps calls with a device id to the host detail page', () => {
    expect(
      sourceLinkFor({
        tool: 'query_devices',
        args: { id: 42 },
        at: AT,
      }),
    ).toEqual({
      href: '/devices/hosts/42',
      labelKey: 'device',
      approximate: false,
      dropped: [],
    });

    expect(
      sourceLinkFor({
        tool: 'propose_action',
        args: { action: 'restart_service', device_id: 7, reason: 'stuck' },
        at: AT,
      }),
    ).toEqual({
      href: '/devices/hosts/7',
      labelKey: 'device',
      approximate: false,
      dropped: [],
    });

    expect(
      sourceLinkFor({
        tool: 'run_skill_tool',
        args: { skill: 'linux', tool: 'df', host: 'device:9' },
        at: AT,
      }),
    ).toEqual({
      href: '/devices/hosts/9',
      labelKey: 'device',
      approximate: false,
      dropped: [],
    });
  });

  it('maps knowledge search and document read tools to knowledge pages', () => {
    const readByRef = sourceLinkFor({
      tool: 'read_knowledge',
      args: { ref: 'K12:3@a1b2c3d4e5f6.1' },
      at: AT,
    });
    expect(readByRef).toEqual({
      href: '/knowledge/documents/12?version=a1b2c3d4e5f6.1&ordinal=3',
      labelKey: 'knowledge',
      approximate: false,
      dropped: [],
    });

    const search = sourceLinkFor({
      tool: 'search_knowledge',
      args: { query: 'disk full', type: 'runbook' },
      at: AT,
    });
    expect(search).toEqual({
      href: '/knowledge?tab=search&q=disk+full&type=runbook',
      labelKey: 'knowledge',
      approximate: false,
      dropped: [],
    });
  });

  it('returns null for unknown tools or missing arguments', () => {
    expect(sourceLinkFor({ tool: 'unknown_tool', args: { foo: 'bar' }, at: AT })).toBeNull();
    expect(sourceLinkFor({ tool: 'query_promql', args: {}, at: AT })).toBeNull();
    expect(sourceLinkFor({ tool: 'query_logql', args: { query: '   ' }, at: AT })).toBeNull();
    expect(sourceLinkFor({ tool: 'log_overview', args: {}, at: AT })).toBeNull();
    expect(sourceLinkFor({ tool: 'log_samples', args: { ref: 'S0123456789abcdef:T-000001' }, at: AT })).toBeNull();
    expect(sourceLinkFor({ tool: 'get_trace', args: {}, at: AT })).toBeNull();
    expect(sourceLinkFor({ tool: 'read_knowledge', args: {}, at: AT })).toBeNull();
    expect(sourceLinkFor({ tool: 'search_knowledge', args: {}, at: AT })).toBeNull();
    expect(sourceLinkFor({ tool: 'query_devices', args: { name: 'web-01' }, at: AT })).toBeNull();
    expect(sourceLinkFor({ tool: 'query_promql', args: null, at: AT })).toBeNull();
    expect(sourceLinkFor({ tool: 'query_promql', args: undefined, at: AT })).toBeNull();
  });

  it('maps ES/OpenSearch record_ref and structured log queries directly to Explore logs view', () => {
    const recordLink = sourceLinkFor({
      tool: 'get_log_record',
      args: {
        record_ref: {
          source: 'elasticsearch',
          index: 'logs-prod-2026.12.25',
          doc_id: 'abc-123',
          environment: 'prod',
          timestamp: '2026-12-25T10:00:00.123456789Z',
        },
      },
      at: AT,
    });
    expect(recordLink?.labelKey).toBe('logs');
    const url = new URL(recordLink!.href, 'http://localhost');
    expect(url.pathname).toBe('/explore');
    expect(url.searchParams.get('tab')).toBe('logs');
    expect(url.searchParams.get('source')).toBe('elasticsearch');
    expect(url.searchParams.get('record_source')).toBe('elasticsearch');
    expect(url.searchParams.get('record_index')).toBe('logs-prod-2026.12.25');
    expect(url.searchParams.get('record_doc_id')).toBe('abc-123');
    expect(url.searchParams.get('environment')).toBe('prod');

    const searchLink = sourceLinkFor({
      tool: 'query_logs',
      args: {
        source: 'opensearch',
        service: 'billing',
        level: 'error',
        environment: 'staging',
        keyword: 'deadlock',
        indices: ['logs-billing-*'],
      },
      at: AT,
    });
    expect(searchLink?.labelKey).toBe('logs');
    const searchUrl = new URL(searchLink!.href, 'http://localhost');
    expect(searchUrl.searchParams.get('source')).toBe('opensearch');
    expect(searchUrl.searchParams.get('service')).toBe('billing');
    expect(searchUrl.searchParams.get('level')).toBe('error');
    expect(searchUrl.searchParams.get('q')).toBe('deadlock');
    expect(searchUrl.searchParams.get('indices')).toBe('logs-billing-*');
  });

  it('replays the archived engine, escaped exact filters, original indices and actual window together', () => {
    const service = 'pay, "east"|a\\b';
    const query = `{service_name=${JSON.stringify(service)}, env="prod", host_name="node-a"} | detected_level="warn" | trace_id="0123456789abcdef"`;
    const window = { start: '2026-11-24T16:30:00Z', end: '2026-11-24T16:35:00Z' };
    const logs = recordedLogs('query_logql', JSON.stringify({
      source: 'Production logs', source_kind: 'elasticsearch', query, window, lines: [{ line: 'timeout' }],
    }), { query, indices: ['api-*', 'billing-*'], lookback_minutes: 60 });
    expect(logs?.text).toBe('timeout');
    const link = sourceLinkFor({ tool: 'query_logql', args: logs?.args, at: AT });
    expect(link?.approximate).toBe(false);
    expect(Object.fromEntries(new URL(link!.href, 'http://localhost').searchParams)).toEqual({
      tab: 'logs', source: 'elasticsearch', service, environment: 'prod', host: 'node-a', level: 'warn',
      trace_id: '0123456789abcdef', indices: 'api-*,billing-*',
      from: String(Date.parse(window.start) / 1000), to: String(Date.parse(window.end) / 1000),
    });

    const overview = recordedLogs('log_overview', JSON.stringify({
      source_kind: 'opensearch', scope: { selector: '{app="api"}' }, fault_window: window, baseline_windows: [window],
    }), { service: 'api' });
    const fault = sourceLinkFor({ tool: 'log_overview', args: overview?.args, at: AT });
    expect(fault).toMatchObject({ approximate: true, dropped: ['baseline_windows'] });
    expect(Object.fromEntries(new URL(fault!.href, 'http://localhost').searchParams)).toMatchObject({
      source: 'opensearch', service: 'api', from: String(Date.parse(window.start) / 1000), to: String(Date.parse(window.end) / 1000),
    });
  });

  it('keeps plain phrases and Loki filters distinct and never replays part of a structured query', () => {
    const replay = (args: object) => sourceLinkFor({ tool: 'query_logql', args: { source: 'opensearch', ...args }, at: AT });
    for (const query of [
      '{app="api"} |= "error"', '{app="api"} != "debug"', '{app="api"} | level="error" |= "timeout"',
      '{app="api",unknown="x"}', '{app="api",job="other"}', '{app=~".+"}', '{app="api"} | json',
      '{app="a\\x2fb"}', '{app="api"} trailing', '{app="api",level="error,fatal"}', '{app="[REDACTED]"}',
    ]) {
      expect(replay({ query, host: 'host-a' }), query).toBeNull();
    }
    expect(replay({ logql: '{app="api"} != "debug"' })).toBeNull();
    expect(replay({ selector: '{app="api"}', service: 'other' })).toBeNull();
    const phrase = replay({ query: 'connection refused' });
    expect(new URL(phrase!.href, 'http://localhost').searchParams.get('q')).toBe('connection refused');

    const query = '{app="api"} |= "timeout"';
    const window = { start: '2026-11-25T09:00:00Z', end: AT };
    const archived = { query, window, lines: [{ line: 'timeout' }] };
    const loki = recordedLogs('query_logql', JSON.stringify(archived));
    const link = sourceLinkFor({ tool: 'query_logql', args: loki?.args, at: AT });
    expect(new URL(link!.href, 'http://localhost').searchParams.get('q')).toBe(query);
    const structured = { ...archived, source_kind: 'opensearch', query: '{app="api"}' };
    const raw = JSON.stringify(structured);
    expect(recordedLogs('query_logql', raw, { source: 'elasticsearch' })?.args).toBeNull();
    expect(recordedLogs('query_logql', raw, { query })?.args).toBeNull();
    expect(recordedLogs('query_logql', JSON.stringify({ ...structured, window: null }))?.args).toBeNull();
    expect(sourceLinkFor({ tool: 'query_logql', args: { source_kind: 'unknown', query }, at: AT })).toBeNull();
    expect(sourceLinkFor({ tool: 'log_samples', args: recordedLogs('log_samples', raw)?.args, at: AT })).toBeNull();
    const samples = recordedLogs('log_samples', JSON.stringify({
      ...archived, source_kind: 'opensearch', windows: [window, window],
    }), { ref: 'S0123456789abcdef:T-000001' });
    expect(samples?.args).toBeNull();
    expect(samples?.text).toBe('timeout');
  });

  it('keeps partial raw logs and safe records available when a structured query cannot be replayed', () => {
    const ref = { source: 'opensearch', index: 'logs-prod', doc_id: 'doc/1', environment: 'prod' };
    const query = '{app="shop"} |= "timeout"';
    const archive = JSON.stringify({
      source_kind: ref.source, query, coverage: { complete: false },
      window: { start: '2026-11-25T09:00:00Z', end: AT },
      lines: [
        { line: 'timeout', record_ref: ref },
        { line: '[REDACTED]', record_ref: { ...ref, doc_id: '[REDACTED]' } },
      ],
    });
    const logs = recordedLogs('query_logql', archive, { query });
    expect(logs).toMatchObject({ partial: true, text: 'timeout\n[REDACTED]' });
    expect(sourceLinkFor({ tool: 'query_logql', args: logs?.args, at: AT })).toBeNull();
    expect(extractRecordRefs({}, archive)).toEqual([ref]);
    for (const conditions of [
      { indices: [null] }, { indices: ['api-*'], index: 'other-*' }, { services: 'shop' },
      { q: 'timeout', keyword: 'denied' }, { host: ['machine'] },
    ]) {
      expect(sourceLinkFor({ tool: 'query_logs', args: { source: ref.source, ...conditions }, at: AT })).toBeNull();
    }
  });

  it('extracts deduplicated ES/OpenSearch record_ref entries from evidence results', () => {
    const refs = extractRecordRefs(
      { source: 'elasticsearch', service: 'checkout' },
      JSON.stringify({
        items: [
          { line: 'err 1', record_ref: { source: 'elasticsearch', index: 'logs-a', doc_id: '1', environment: 'prod' } },
          { line: 'err 1 dup', record_ref: { source: 'elasticsearch', index: 'logs-a', doc_id: '1', environment: 'prod' } },
          { line: 'err 2', record_ref: { source: 'opensearch', index: 'logs-b', doc_id: '2' } },
        ],
      }),
    );
    expect(refs).toHaveLength(2);
    expect(refs[0]).toEqual({ source: 'elasticsearch', index: 'logs-a', doc_id: '1', environment: 'prod' });
    expect(refs[1]).toEqual({ source: 'opensearch', index: 'logs-b', doc_id: '2' });
    expect(recordRefExploreHref(refs[0])).toContain('record_doc_id=1');
  });
});

describe('supportingLines', () => {
  it('highlights lines matching 2+ digit or decimal numbers without partial digit collisions', () => {
    const result = [
      'line 0: worker count 5 ok',
      'line 1: upstream returned status 502 after 1250ms',
      'line 2: error ratio 0.85 exceeded threshold',
      'line 3: response code 5000 unrelated',
      'line 4: cpu usage 98.55% peak',
      'line 5: cpu usage 98.5% average',
    ].join('\n');

    const cited = '重试 5 次后仍报 502（耗时 1250ms），错误率 0.85，均值 98.5% [E12]';
    const hits = supportingLines(result, cited);

    expect(hits.has(0)).toBe(false); // single-digit "5" and citation "[E12]" ignored
    expect(hits.has(1)).toBe(true); // matches 502 and 1250
    expect(hits.has(2)).toBe(true); // matches 0.85
    expect(hits.has(3)).toBe(false); // 5000 should not match 502
    expect(hits.has(4)).toBe(false); // 98.55 should not match 98.5
    expect(hits.has(5)).toBe(true); // matches 98.5
  });

  it('highlights lines matching quoted tokens across double, single, backtick, and CJK quotes', () => {
    const result = [
      'INFO starting server on :8080',
      'ERROR connection refused by redis-primary',
      'WARN table `orders_shard_2` lock wait exceeded',
      'INFO status changed to "Degraded"',
      'ERROR 磁盘空间不足 /var/lib/pgsql',
    ].join('\n');

    const cited = '日志出现 "connection refused"、「磁盘空间不足」以及 `orders_shard_2` 状态变为 “degraded”';
    const hits = supportingLines(result, cited);

    expect(hits.has(0)).toBe(false);
    expect(hits.has(1)).toBe(true);
    expect(hits.has(2)).toBe(true);
    expect(hits.has(3)).toBe(true);
    expect(hits.has(4)).toBe(true);
  });

  it('returns an empty set when inputs are empty or nothing matches', () => {
    expect(supportingLines('', 'error 502')).toEqual(new Set());
    expect(supportingLines('status 502', '')).toEqual(new Set());
    expect(supportingLines('all healthy', 'everything fine [E1]')).toEqual(new Set());
  });
});
