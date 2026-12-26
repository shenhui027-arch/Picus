import { describe, expect, it } from 'vitest';
import { exploreTabParams, logSourceParams } from './ExploreTabs';
import { exploreLogQuery } from './links';
import { resolveLogExplore, structuredExploreParams, traceLogsHref } from './logExplore';

it('builds and carries the detected Loki service label', () => {
  const query = exploreLogQuery(new URLSearchParams({ service: 'checkout', host: 'node-a' }), 'app');
  expect(query).toBe('{app="checkout"} | host_name="node-a"');
  const explicit = new URLSearchParams({ q: query });
  expect(exploreTabParams(explicit, 'logs', 'traces', 'app').get('service')).toBe('checkout');
  expect(exploreLogQuery(explicit, 'job')).toBe(query);
});

describe('Explore log scope', () => {
  const scoped = '{service_name="checkout"} | host_name="node-a"';

  it('switches log sources with exact scope and time, without reusing raw queries, stale records or index names', () => {
    const loki = new URLSearchParams({
      tab: 'logs', source: 'loki', from: '100', to: '400', service: 'old', environment: 'dev',
      q: '{app="api",deployment_environment="prod",host_name="node-a"} |= "timeout"',
    });
    const es = logSourceParams(loki, 'loki', 'elasticsearch', 'app');
    expect(Object.fromEntries(es)).toEqual({
      tab: 'logs', source: 'elasticsearch', from: '100', to: '400', service: 'api', environment: 'prod', host: 'node-a',
    });
    es.set('indices', 'logs-prod-*');
    es.set('record_doc_id', 'doc1');
    es.set('q', 'timeout');
    const os = logSourceParams(es, 'elasticsearch', 'opensearch', 'app');
    expect(os.get('q')).toBe('timeout');
    expect(os.has('record_doc_id') || os.has('indices')).toBe(false);
    expect(exploreTabParams(os, 'logs', 'traces', 'app').get('service')).toBe('api');
    const back = logSourceParams(os, 'opensearch', 'loki', 'app');
    expect(exploreLogQuery(back, 'app')).toBe('{app="api",deployment_environment_name="prod"} | host_name="node-a"');
    back.delete('service');
    expect(exploreLogQuery(back, 'app')).toContain('deployment_environment_name="prod"');
    expect(logSourceParams(back, 'loki', 'elasticsearch', 'app', 'qa').get('environment')).toBe('qa');
  });

  it('keeps both applied facets and the absolute window through Metrics', () => {
    const start = new URLSearchParams({ tab: 'logs', host: 'stale-node', q: scoped, from: '1700000000', to: '1700000900' });
    const metrics = exploreTabParams(start, 'logs', 'metrics');
    const logs = exploreTabParams(metrics, 'metrics', 'logs');
    expect(Object.fromEntries(logs)).toEqual({ tab: 'logs', from: '1700000000', to: '1700000900', host: 'node-a', service: 'checkout' });
    expect(exploreLogQuery(logs)).toBe(scoped);
  });

  it('round-trips the applied service identity, ignoring stale URL fields and non-exact matchers', () => {
    const params = new URLSearchParams({
      tab: 'logs', service: 'old', namespace: 'old', environment: 'old', range: '900',
      q: '{app="checkout",service_namespace="shop",deployment_environment="prod",host_name="node-a"} |= "warn"',
    });
    const metrics = exploreTabParams(params, 'logs', 'metrics', 'app');
    const traces = exploreTabParams(metrics, 'metrics', 'traces');
    expect(Object.fromEntries(traces)).toEqual({
      tab: 'traces', service: 'checkout', namespace: 'shop', environment: 'prod', host: 'node-a', range: '900', service_scope: '1',
    });
    const logs = exploreTabParams(traces, 'traces', 'logs');
    expect(exploreLogQuery(logs, 'app')).toBe('{app="checkout",service_namespace="shop",deployment_environment_name="prod"} | host_name="node-a"');
    params.set('q', '{app=~".+",service_namespace="shop"}');
    expect(Object.fromEntries(exploreTabParams(params, 'logs', 'traces', 'app'))).toEqual({ tab: 'traces', range: '900' });
  });

  it('applies both deep-link facets and respects one facet or an explicit query', () => {
    expect(exploreLogQuery(new URLSearchParams({ service: 'checkout', host: 'node-a' }))).toBe(scoped);
    expect(exploreLogQuery(new URLSearchParams({ service: 'checkout' }))).toBe('{service_name="checkout"}');
    expect(exploreLogQuery(new URLSearchParams({ host: 'node-a' }))).toBe('{service_name=~".+"} | host_name="node-a"');
    const explicit = '{service_name="other"} |= "error"';
    expect(exploreLogQuery(new URLSearchParams({ service: 'checkout', host: 'node-a', q: explicit }))).toBe(explicit);
  });
});

it('preserves legacy q links and keeps structured phrases, logical labels and record identity scoped to their source', () => {
  const config = { default_log_source: 'opensearch' as const, loki_service_label: 'job' };
  const params = new URLSearchParams({ q: 'timeout & retry', from: '100', to: '400' });
  expect(resolveLogExplore(params, config)).toMatchObject({ kind: 'loki', filter: null, serviceLabel: 'job' });
  expect(exploreLogQuery(params, 'job')).toBe('timeout & retry');
  for (const source of ['elasticsearch', 'opensearch'] as const) {
    const filter = {
      source, keyword: '{literal} & retry', service: 'shop', indices: ['api-*', 'billing-*'],
      trace_id: '0123456789abcdef', level: 'warn', order: 'asc' as const,
    };
    const next = structuredExploreParams(params, filter, 'prod');
    const resolved = resolveLogExplore(next, config);
    expect(resolved).toMatchObject({ kind: source, serviceLabel: 'service_name', levelLabel: 'detected_level',
      filter: { ...filter, environment: 'prod' } });
    expect([next.get('from'), next.get('to')]).toEqual(['100', '400']);
    next.set('record_source', 'loki');
    next.set('record_index', 'logs-1');
    next.set('record_doc_id', 'opaque');
    expect(resolveLogExplore(next, config).record).toBeNull();
  }
});

it('keeps the actual source, environment and absolute span window when navigating from a trace', () => {
  const trace = { trace_id: '0123456789abcdef', environment: 'fallback' };
  for (const source of ['loki', 'elasticsearch', 'opensearch']) {
    const link = traceLogsHref(trace, { start: 100, end: 400 }, 'a & b', { source_kind: source, environment: 'prod' });
    expect(Object.fromEntries(new URL(link, 'http://localhost').searchParams)).toEqual({
      tab: 'logs', source, service: 'a & b', trace_id: trace.trace_id, environment: 'prod', from: '100', to: '400',
    });
  }
});
