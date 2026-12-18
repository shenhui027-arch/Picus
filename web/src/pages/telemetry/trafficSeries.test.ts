import { expect, it } from 'vitest';
import { failureRates, samples, trafficQueries } from './trafficSeries';

const metrics = {
  span_requests: 'calls_total', span_duration: 'duration_bucket', duration_unit: 's' as const,
  status_label: 'status', service_label: 'svc', graph_requests: 'edges',
  error_matcher: 'status="error"', inbound_matcher: 'kind="server"',
};

it('keeps an unscoped namesake separate and derives a single quantile from matching buckets', () => {
  const single = trafficQueries(metrics, { service: 'cart', namespace: '', environment: 'test' });
  for (const q of Object.values(single)) expect(q).toContain('svc="cart",service_namespace="",deployment_environment="test"');
  expect(single.errorRate).toContain('unless sum(rate(calls_total{kind="server",svc="cart",service_namespace="",deployment_environment="test",status=""}');
  expect(single.p99).toContain('histogram_quantile(0.99, sum by (le)');
  expect(single.p99).toMatch(/\* 1000$/);
  const all = trafficQueries({ ...metrics, duration_unit: 'ms' });
  expect(all.rps).not.toContain('svc=');
  expect(all.p99).not.toContain('* 1000');
  expect(trafficQueries(undefined).rps).toBe('');
});

it('matches by timestamp, preserves zero and leaves missing and partial samples blank', () => {
  const window = { start: 10, end: 40 };
  const calls = samples(window, { step: 10, warnings: [], items: [{ labels: {}, points: [[10000, 80], [20000, 10], [30000, 20]] }] });
  expect(failureRates(calls, [[20000, 0], [10000, 0.125], [40000, 0.3]])).toEqual([
    [10000, 10], [20000, 0], [30000, null], [40000, null],
  ]);
  expect(samples(window, { step: 10, warnings: ['partial'], items: [{ labels: {}, points: [[40000, 0]] }] })).toEqual([]);
});
