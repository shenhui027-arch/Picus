import { describe, expect, it } from 'vitest';
import { exploreTabParams, logSourceParams } from './ExploreTabs';
import { exploreLogQuery } from './links';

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
