import { describe, expect, it, vi } from 'vitest';
import { exploreTabParams } from './ExploreTabs';
import { exploreLogQuery } from './links';

it('builds and carries the detected Loki service label', () => {
  const query = exploreLogQuery(new URLSearchParams({ service: 'checkout', host: 'node-a' }), 'app');
  expect(query).toBe('{app="checkout"} | host_name="node-a"');
  const explicit = new URLSearchParams({ q: query });
  expect(exploreTabParams(explicit, 'logs', 'traces', 'app').get('service')).toBe('checkout');
  expect(exploreLogQuery(explicit, 'job')).toBe(query);
});

vi.mock('../../ui', () => ({}));
vi.mock('./common', () => ({ rangePresets: [] }));

describe('Explore log scope', () => {
  const scoped = '{service_name="checkout"} | host_name="node-a"';

  it('keeps both applied facets and the absolute window through Metrics', () => {
    const start = new URLSearchParams({ tab: 'logs', host: 'stale-node', q: scoped, from: '1700000000', to: '1700000900' });
    const metrics = exploreTabParams(start, 'logs', 'metrics');
    const logs = exploreTabParams(metrics, 'metrics', 'logs');
    expect(Object.fromEntries(logs)).toEqual({ tab: 'logs', from: '1700000000', to: '1700000900', host: 'node-a', service: 'checkout' });
    expect(exploreLogQuery(logs)).toBe(scoped);
  });

  it('applies both deep-link facets and respects one facet or an explicit query', () => {
    expect(exploreLogQuery(new URLSearchParams({ service: 'checkout', host: 'node-a' }))).toBe(scoped);
    expect(exploreLogQuery(new URLSearchParams({ service: 'checkout' }))).toBe('{service_name="checkout"}');
    expect(exploreLogQuery(new URLSearchParams({ host: 'node-a' }))).toBe('{service_name=~".+"} | host_name="node-a"');
    const explicit = '{service_name="other"} |= "error"';
    expect(exploreLogQuery(new URLSearchParams({ service: 'checkout', host: 'node-a', q: explicit }))).toBe(explicit);
  });
});
