import { describe, expect, it } from 'vitest';
import { exploreTabParams } from './ExploreTabs';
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
