import { afterEach, expect, it, vi } from 'vitest';
import { fetchApmCapabilities, fetchApmEndpoints } from './apmApi';
import { serviceCallsQuery } from './links';

afterEach(() => vi.unstubAllGlobals());

it('preserves explicit empty service scope in APM discovery, endpoint queries and metric links', async () => {
  const metrics = {
    span_requests: 'traces_span_metrics_calls_total', graph_requests: 'service_graph_request_total',
    service_label: 'service_name', status_label: 'otel_status_code', inbound_matcher: 'span_kind="Server"',
  };
  const fetchApi = vi.fn(async (_path: string) => Response.json({ trace_metrics: metrics }));
  vi.stubGlobal('fetch', fetchApi);
  const range = { start: 100, end: 400 };
  const selector = { service: 'worker', namespace: '', environment: 'test' };
  const caps = await fetchApmCapabilities(range, selector);
  await fetchApmEndpoints(selector, range);
  await fetchApmCapabilities(range, selector.service);
  const [scoped, endpoints, unscoped] = fetchApi.mock.calls.map(([path]) => Object.fromEntries(new URL(path, 'http://localhost').searchParams));
  expect(scoped).toMatchObject(selector);
  expect(endpoints).toMatchObject(selector);
  expect(unscoped).toEqual({ start: '100', end: '400', service: 'worker' });
  expect(caps.trace_metrics).toEqual(metrics);
  expect(serviceCallsQuery(metrics, selector.service, selector.namespace, selector.environment)).toBe(
    'sum by (otel_status_code) (rate(traces_span_metrics_calls_total{service_name="worker",service_namespace="",deployment_environment="test",span_kind="Server"}[5m]))',
  );
  expect(serviceCallsQuery(metrics, selector.service)).not.toMatch(/service_namespace|deployment_environment/);
});
