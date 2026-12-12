import { afterEach, expect, it, vi } from 'vitest';
import { fetchServiceNames, fetchServicePage, fetchServices, serviceFilters, serviceStatusKey } from './servicesApi';

afterEach(() => vi.unstubAllGlobals());

it('sends normalized filters and paging together, leaving existing dashboard calls unpaged', async () => {
  const fetchApi = vi.fn(async (_path: string) => Response.json({ items: [], service_names: ['checkout'] }));
  vi.stubGlobal('fetch', fetchApi);
  const range = { start: 100, end: 200 };
  const params = new URLSearchParams({ page: '2', q: '  a&b  ', namespace: 'shop/a', status: 'abnormal', sort: 'rps', order: 'asc' });
  await fetchServicePage(range, serviceFilters(params));
  await fetchServices(range);
  expect(await fetchServiceNames(range)).toEqual(['checkout']);
  const [page, dashboard, names] = fetchApi.mock.calls.map(([path]) => Object.fromEntries(new URL(path, 'http://localhost').searchParams));
  expect(page).toEqual({
    start: '100', end: '200', page: '2', page_size: '25', q: 'a&b', namespace: 'shop/a', status: 'down,degraded', sort: 'rps', order: 'asc',
  });
  expect(dashboard).toEqual({ start: '100', end: '200' });
  expect(names).toMatchObject({ page_size: '1', include_names: '1' });
  expect(serviceFilters(new URLSearchParams('page=-2&sort=bad&status=idle,bad,trafficUnknown,idle'))).toMatchObject({
    page: 1, sort: 'status', order: 'desc', statuses: ['idle', 'trafficUnknown'],
  });
});

it('distinguishes zero inbound traffic from unobserved traffic and unavailable metrics', () => {
  expect(serviceStatusKey({ status: 'idle', reason_code: 'no_requests' })).toBe('idle');
  for (const reason_code of ['no_recent_samples', 'no_inbound_requests']) {
    expect(serviceStatusKey({ status: 'idle', reason_code })).toBe('trafficUnknown');
  }
  for (const reason_code of ['metrics_stale', 'request_rate_unavailable', 'error_rate_unavailable', 'error_rate_missing']) {
    expect(serviceStatusKey({ status: 'unknown', reason_code })).toBe('unknown');
  }
  expect(serviceStatusKey({ status: 'down', reason_code: 'service_offline' })).toBe('down');
});
