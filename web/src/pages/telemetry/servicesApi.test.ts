import { QueryClient, QueryObserver } from '@tanstack/react-query';
import { afterEach, expect, it, vi } from 'vitest';
import { serviceEntriesQuery } from '../devices/api';
import { fetchServiceNames, fetchServices, identityKey, preloadServicePage, serviceFilters, servicePageQuery, serviceStatusKey } from './servicesApi';

afterEach(() => vi.unstubAllGlobals());

it('sends normalized filters and paging together, leaving existing dashboard calls unpaged', async () => {
  const fetchApi = vi.fn(async (_path: string) => Response.json({ items: [], service_names: ['checkout'] }));
  vi.stubGlobal('fetch', fetchApi);
  const range = { start: 100, end: 200 };
  const params = new URLSearchParams({ page: '2', q: '  a&b  ', namespace: 'shop/a', status: 'abnormal', sort: 'rps', order: 'asc' });
  await new QueryClient().fetchQuery(servicePageQuery(range, serviceFilters(params)));
  await fetchServices(range);
  expect(await fetchServiceNames(range)).toEqual(['checkout']);
  const [page, dashboard, names] = fetchApi.mock.calls.map(([path]) => Object.fromEntries(new URL(path, 'http://localhost').searchParams));
  expect(page).toEqual({
    start: '100', end: '200', page: '2', page_size: '25', q: 'a&b', namespace: 'shop/a', status: 'down,degraded', sort: 'rps', order: 'asc', include_nodes: '1',
  });
  expect(dashboard).toEqual({ start: '100', end: '200' });
  expect(names).toMatchObject({ page_size: '1', include_names: '1' });
  expect(serviceFilters(new URLSearchParams('page=-2&sort=bad&status=idle,bad,trafficUnknown,idle'))).toMatchObject({
    page: 1, sort: 'status', order: 'desc', statuses: ['idle', 'trafficUnknown'],
  });
});

it('reuses the first page and its visible links when the route chunk arrives', async () => {
  const client = new QueryClient();
  const service = { name: 'api&a', namespace: 'shop', environment: 'prod' };
  const fetchApi = vi.fn(async (path: string) => Response.json({
    items: path.includes('/assets/') ? [{ ...service, id: 42 }] : [service],
  }));
  vi.stubGlobal('fetch', fetchApi);
  vi.stubGlobal('document', { hidden: false });
  const search = '?range=900&page=3&q=api&namespace=shop&status=abnormal&sort=name&order=asc';
  preloadServicePage(client, search, 2000);
  const query = servicePageQuery({ start: 1100, end: 2000 }, serviceFilters(new URLSearchParams(search)));
  const page = await client.fetchQuery(query);
  expect(fetchApi).toHaveBeenCalledTimes(2);
  const links = await client.fetchQuery(serviceEntriesQuery(page.items.map(identityKey)));
  expect(links.items?.[0].id).toBe(42);
  expect(fetchApi).toHaveBeenCalledTimes(2);
  const url = new URL(fetchApi.mock.calls[1][0], 'http://localhost');
  expect(url.pathname).toBe('/api/v1/assets/services');
  expect([...url.searchParams]).toEqual([['identity', '["prod","shop","api&a"]'], ['fields', 'identity']]);
});

it('uses inline service links from the first response and the next refresh without extra requests', async () => {
  const client = new QueryClient();
  const service = { name: 'api', namespace: 'shop', environment: 'prod' };
  const fetchApi = vi.fn(async (_path: string) => Response.json({ nodes_resolved: true, items: [{ ...service, node_id: 42 }] }));
  vi.stubGlobal('fetch', fetchApi);
  vi.stubGlobal('document', { hidden: false });
  preloadServicePage(client, '', 5000);
  const query = (end: number) => servicePageQuery({ start: end - 3600, end }, serviceFilters(new URLSearchParams()));
  const observer = new QueryObserver(client, query(5000));
  const unsubscribe = observer.subscribe(() => {});
  expect((await client.fetchQuery(query(5000))).items[0].node_id).toBe(42);
  observer.setOptions(query(5030));
  await client.fetchQuery(query(5030));
  unsubscribe();
  expect(fetchApi.mock.calls.map(([path]) => new URL(path, 'http://localhost').pathname)).toEqual([
    '/api/v1/telemetry/services', '/api/v1/telemetry/services',
  ]);
});

it('starts visible identity lookups before notifying the table on page changes and skips obsolete responses', async () => {
  const client = new QueryClient();
  const service = { name: 'checkout', namespace: 'orders', environment: 'lab' };
  const fetchApi = vi.fn(async (path: string) => {
    if (path.includes('/assets/')) return Response.json({ items: [{ ...service, id: 42 }] });
    const page = new URL(path, 'http://localhost').searchParams.get('page');
    return Response.json({ items: [page === '2' ? { ...service, name: 'obsolete' } : service] });
  });
  vi.stubGlobal('fetch', fetchApi);
  const page = (n: number) => servicePageQuery({ start: 100, end: 200 }, serviceFilters(new URLSearchParams({ page: String(n) })));
  const observer = new QueryObserver(client, page(2));
  const requestsAtRender: number[] = [];
  const unsubscribe = observer.subscribe(result => {
    if (result.isSuccess) requestsAtRender.push(fetchApi.mock.calls.length);
  });
  observer.setOptions(page(3));
  await client.fetchQuery(page(3));
  expect(requestsAtRender).toEqual([3]);
  const identities = new URL(fetchApi.mock.calls[2][0], 'http://localhost');
  expect(identities.pathname).toBe('/api/v1/assets/services');
  expect(identities.searchParams.getAll('identity')).toEqual([identityKey(service)]);
  expect((await client.fetchQuery(serviceEntriesQuery([identityKey(service)]))).items?.[0].id).toBe(42);
  expect(fetchApi).toHaveBeenCalledTimes(3);
  unsubscribe();
});

it('does not resolve service links after leaving or silently repeat a failed first query on mount', async () => {
  const client = new QueryClient();
  const fetchApi = vi.fn().mockResolvedValueOnce(Response.json({ items: [{ name: 'old' }] }))
    .mockResolvedValueOnce(Response.json({ error: 'unavailable' }, { status: 503 }));
  vi.stubGlobal('fetch', fetchApi);
  vi.stubGlobal('document', { hidden: false });
  const leave = preloadServicePage(client, '', 5000);
  leave();
  const filters = serviceFilters(new URLSearchParams());
  await client.fetchQuery(servicePageQuery({ start: 1400, end: 5000 }, filters));
  preloadServicePage(client, '', 5001);
  const query = servicePageQuery({ start: 1401, end: 5001 }, filters);
  await expect(client.fetchQuery(query)).rejects.toMatchObject({ status: 503 });
  const observer = new QueryObserver(client, query);
  const unsubscribe = observer.subscribe(() => {});
  expect(observer.getCurrentResult().isError).toBe(true);
  expect(fetchApi).toHaveBeenCalledTimes(2);
  unsubscribe();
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

it('preloads a fixed service window using its original end even when opening the link later', async () => {
  const client = new QueryClient();
  const fetchApi = vi.fn(async (_path: string) => Response.json({ items: [] }));
  vi.stubGlobal('fetch', fetchApi);
  vi.stubGlobal('document', { hidden: false });
  const search = '?range=21600&from=1000&to=1300&q=checkout';
  preloadServicePage(client, search, 50000);
  await client.fetchQuery(servicePageQuery({ start: 1000, end: 1300 }, serviceFilters(new URLSearchParams(search))));
  expect(fetchApi).toHaveBeenCalledOnce();
  const params = new URL(fetchApi.mock.calls[0][0], 'http://localhost').searchParams;
  expect(Object.fromEntries(params)).toMatchObject({ start: '1000', end: '1300', q: 'checkout' });
});
