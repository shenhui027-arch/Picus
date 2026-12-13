import { expect, it } from 'vitest';
import { exploreLogQuery, logServiceScope, metricsHref, scopedLogsHref, serviceSamplesQuery, tracesHref, traceServiceScope } from './links';

it('carries the selected service identity and absolute time into logs and traces', () => {
  const identity = { namespace: 'shop', environment: 'prod', from: 1800000000, to: 1800000300 };
  const logs = new URLSearchParams(scopedLogsHref({ service: 'checkout', ...identity }).split('?')[1]);
  const traces = new URLSearchParams(tracesHref('checkout', undefined, { ...identity, serviceScope: true, instance: 'checkout-1' }).split('?')[1]);
  const metrics = new URLSearchParams(metricsHref('up', 900, { service: 'checkout', ...identity }).split('?')[1]);
  expect(metrics.get('query')).toBe('up');
  for (const params of [logs, traces, metrics]) {
    expect(Object.fromEntries(params)).toMatchObject({
      service: 'checkout', namespace: 'shop', environment: 'prod', from: '1800000000', to: '1800000300',
    });
    expect(params.has('range')).toBe(false);
  }
  expect(traces.get('service_scope')).toBe('1');
  expect(traces.get('instance')).toBe('checkout-1');
  const labels = { service_namespace: ['shop'], deployment_environment: ['test', 'prod'], deployment_environment_name: [] };
  expect(exploreLogQuery(logs, 'service_name', logServiceScope(logs, labels))).toBe(
    '{service_name="checkout",service_namespace="shop",deployment_environment="prod"}',
  );
  expect(exploreLogQuery(logs, 'service_name', logServiceScope(logs, { ...labels, service_namespace: [] }))).toBe(
    '{service_name="checkout",deployment_environment="prod"}',
  );
  expect(traceServiceScope('shop', 'prod', { items: ['resource.deployment.environment.name'], truncated: false })).toEqual({
    namespace: '', environment: 'prod',
  });
  expect(traceServiceScope('shop', 'prod', { items: [], truncated: true })).toEqual({ namespace: 'shop', environment: 'prod' });
});

it('checks all span kinds without mixing services that share a name or requiring a rate', () => {
  const metrics = { span_requests: 'calls_total', service_label: 'service_name', graph_requests: '', status_label: '', inbound_matcher: '' };
  const query = serviceSamplesQuery(metrics, 'api"v2', '', 'prod');
  expect(query).toBe(String.raw`count by (span_kind) (calls_total{service_name="api\"v2",service_namespace="",deployment_environment="prod"})`);
});
