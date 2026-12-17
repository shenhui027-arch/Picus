import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import { TooltipProvider } from '../../ui';
import { serviceEntriesQuery } from '../devices/api';
import { serviceContext, serviceTopologyHref } from './serviceContext';
import { ServicesRoutes } from './ServicesPage';
import { projectTrend, ServiceTrend, trendIndex, trendPoint } from './ServiceTrend';
import { identityKey, serviceFilters, servicePageQuery, ServiceRangeEnd, type ServiceSummary } from './servicesApi';

vi.mock('../../i18n', async () => {
  const i18n = (await import('i18next')).createInstance();
  const { initReactI18next } = await import('react-i18next');
  const { default: telemetry } = await import('../../locales/en/telemetry.json');
  await i18n.use(initReactI18next).init({ lng: 'en', fallbackLng: false, resources: { en: { telemetry } } });
  return { default: i18n, i18n };
});

it('plots only sampled intervals in the response window, even when the next page requests a different range', () => {
  const window = { start_ms: 1_000_000, end_ms: 1_600_000, step_seconds: 60 };
  const next = { start: 2000, end: 2600 };
  const trend: ServiceSummary['trend'] = [[1_060_000, 0], [1_120_000, 0.1], [1_180_000, NaN], [1_240_000, 0], [1_480_000, 0], [1_540_000, 0.05]];
  for (const compact of [true, false]) {
    const chart = projectTrend(trend, next, window, compact);
    expect(projectTrend([...trend].reverse(), next, window, compact)).toEqual(chart);
    const [first, second, isolated, fourth] = chart.samples.map(sample => trendPoint(chart, sample));
    expect(chart.samples).toHaveLength(5);
    expect(chart.path.match(/[ML]/g)).toEqual(['M', 'L', 'M', 'L']);
    expect(chart.isolated).toEqual([isolated]);
    expect(first.x).toBeGreaterThan(2);
    expect(fourth.x - isolated.x).toBeCloseTo(4 * (second.x - first.x));
    expect(first.y).toBe(chart.height - 2);
    expect(trendIndex(chart, isolated.x)).toBe(2);
    expect(trendIndex(chart, (second.x + isolated.x) / 2)).toBe(-1);
    expect(trendIndex(chart, chart.width)).toBe(-1);
    const complete = projectTrend(Array.from({ length: 11 }, (_, i) => [window.start_ms + i * 60_000, 0]), next, window, compact);
    expect(complete.gaps).toBe(false);
    expect(complete.path.match(/M/g)).toHaveLength(1);
    expect(complete.path.match(/L/g)).toHaveLength(1);
    expect(complete.samples).toHaveLength(11);
    expect(trendIndex(complete, complete.width / 2)).toBe(5);
    expect(trendIndex(complete, complete.width)).toBe(10);
  }
});

it('keeps every dense sample reachable, including ties, repeated times and the edges of a gap', () => {
  const range = { start: 1000, end: 22600 };
  const window = { start_ms: 1_000_000, end_ms: 22_600_000, step_seconds: 60 };
  const samples: ServiceSummary['trend'] = Array.from({ length: 361 }, (_, i) => [window.start_ms + i * 60_000, 0]);
  samples.splice(100, 3);
  samples.splice(180, 0, [...samples[180]]);
  const chart = projectTrend(samples, range, window);
  const xs = samples.map(sample => trendPoint(chart, sample).x);
  for (const x of [...xs, ...xs.map((value, i) => (value + (xs[i + 1] ?? value)) / 2)]) {
    const distances = xs.map(value => Math.abs(x - value));
    const distance = Math.min(...distances);
    const expected = distance > chart.radius ? -1 : distances.lastIndexOf(distance);
    expect(trendIndex(chart, x)).toBe(expected);
  }
});

it('distinguishes a lone zero, unsampled time and legacy point-only data in both service views', () => {
  const range = { start: 1000, end: 1600 };
  const trendWindow = { start_ms: 1_000_000, end_ms: 1_600_000, step_seconds: 60 };
  const service: ServiceSummary = {
    name: 'checkout', namespace: '', environment: '', status: 'unknown', rps: null, error_rate: null,
    p99_seconds: null, instances: null, trend: [[1_300_000, 0]], dependencies: [],
  };
  const render = (compact: boolean, trend: ServiceSummary['trend'], legacy = false) => renderToStaticMarkup(
    <ServiceTrend service={{ ...service, trend }} range={range} compact={compact} trendWindow={legacy ? undefined : trendWindow} />,
  );
  for (const compact of [true, false]) {
    expect(render(compact, [])).toContain('No trend data');
    const single = render(compact, service.trend);
    expect(single).toContain('1 sample · peak 0.00% · Some intervals have no samples');
    expect(single).toContain(`<circle cx="${compact ? 32 : 60}"`);
    expect(single).not.toContain('<path');
    expect(single.includes('type="range"')).toBe(!compact);
    const old = render(compact, [[1_000_000, 0], [1_600_000, 0]], true);
    expect(old).toContain('Unknown sampling interval');
    expect(old).not.toContain('<path');
    expect(old.match(/<circle/g)).toHaveLength(2);
    const sparse = render(compact, [[1_000_000, 0], [1_300_000, 0.05], [1_600_000, 0]]);
    expect(sparse).toContain('3 samples · peak 5.00% · Some intervals have no samples');
    const dots = sparse.match(/<path d="([^"]+)"/)?.[1];
    // Every isolated sample has a visible round cap, with zero distance drawn between samples.
    expect(dots).toBe(compact ? 'M2 18h0M32 2h0M62 18h0' : 'M2 26h0M60 2h0M118 26h0');
    expect(sparse).toContain('stroke-linecap="round"');
  }
});

it('uses the measured error ratio in service reasons and falls back to the supplied percent only when necessary', () => {
  const client = new QueryClient();
  const range = { start: 1000, end: 22600 };
  const filters = serviceFilters(new URLSearchParams('range=21600'));
  const items: ServiceSummary[] = [0.09679835390946503, null].map((error_rate, index) => ({
    name: `api-${index}`, namespace: '', environment: '', status: 'degraded', rps: 1, error_rate,
    reason_code: 'error_rate', reason_params: { percent: '9.7' },
    p99_seconds: null, instances: 1, trend: [], dependencies: [],
  }));
  client.setQueryData(servicePageQuery(range, filters).queryKey, {
    items, service_count: 2, total: 2, page: 1, page_size: 25, namespaces: [], components: [],
    window_seconds: 21600, status_counts: { degraded: 2 }, warnings: [],
    stats: { count: 2, rps: 2, error_rate: 0, p99_seconds: null },
  });
  const html = renderToStaticMarkup(
    <MemoryRouter initialEntries={['/?range=21600']}>
      <QueryClientProvider client={client}>
        <ServiceRangeEnd.Provider value={range.end}>
          <TooltipProvider><ServicesRoutes /></TooltipProvider>
        </ServiceRangeEnd.Provider>
      </QueryClientProvider>
    </MemoryRouter>,
  );
  expect(html).toContain('Error rate 9.68%');
  expect(html).toContain('Error rate 9.70%');
  expect(html).not.toContain('%%');
});

it('keeps each service link scoped to its own identity and time range as asset IDs arrive', async () => {
  const client = new QueryClient();
  const range = { start: 1000, end: 22600 };
  const filters = serviceFilters(new URLSearchParams('range=21600'));
  const items: ServiceSummary[] = ['shop', 'lab'].map(namespace => ({
    name: 'api', namespace, environment: 'prod', status: 'ok', rps: 1, error_rate: 0,
    p99_seconds: null, instances: 1, trend: [], dependencies: [],
  }));
  client.setQueryData(servicePageQuery(range, filters).queryKey, {
    items, service_count: 2, total: 2, page: 1, page_size: 25, namespaces: [], components: [],
    window_seconds: 21600, status_counts: { ok: 2 }, warnings: [],
    stats: { count: 2, rps: 2, error_rate: 0, p99_seconds: null },
  });
  const render = () => renderToStaticMarkup(
    <MemoryRouter initialEntries={['/?range=21600']}>
      <QueryClientProvider client={client}>
        <ServiceRangeEnd.Provider value={range.end}>
          <TooltipProvider><ServicesRoutes /></TooltipProvider>
        </ServiceRangeEnd.Provider>
      </QueryClientProvider>
    </MemoryRouter>,
  );
  const initial = render();
  expect(initial).toContain('namespace=shop');
  expect(initial).toContain('namespace=lab');
  const lookup = serviceEntriesQuery(items.map(identityKey));
  client.setQueryDefaults(lookup.queryKey, { retryOnMount: false });
  await client.prefetchQuery({ ...lookup, retry: false, queryFn: async () => { throw new Error('asset lookup'); } });
  const unavailable = render();
  expect(unavailable).toMatch(/<td[^>]*colSpan="8"[^>]*><div role="status"/i);
  expect(unavailable).toContain('namespace=shop');
  expect(unavailable).toContain('namespace=lab');
  expect(unavailable).not.toContain('data-asset-row=');
  client.setQueryData(lookup.queryKey, { items: [{ ...items[1], id: 42 }] });
  const resolved = render();
  expect(resolved).toContain('data-asset-row="42"');
  expect(resolved).toContain('href="/services/42?range=21600"');
  expect(resolved).toContain('namespace=shop');
  expect(resolved).not.toContain('namespace=lab');

  // Inline identities belong to this response, even if a prior link lookup is still cached.
  client.setQueryData(servicePageQuery(range, filters).queryKey, (page: object | undefined) => ({
    ...page, nodes_resolved: true, items: [{ ...items[0], node_id: 77 }, items[1]],
  }));
  const inline = render();
  expect(inline).toContain('href="/services/77?range=21600"');
  expect(inline).not.toContain('href="/services/42?range=21600"');
  expect(inline).toContain('namespace=lab');
  expect(inline).not.toContain('namespace=shop');
});

it('renders every row and its keyboard trend with the correct rolling window before asset resolution', () => {
  const client = new QueryClient();
  const range = { start: 1000, end: 22600 };
  const filters = serviceFilters(new URLSearchParams('range=21600'));
  const items: ServiceSummary[] = Array.from({ length: filters.page_size }, (_, index) => ({
    name: `api-${index}`, namespace: 'team/web', environment: 'prod', status: 'ok', rps: 0, error_rate: null,
    p99_seconds: null, instances: null, trend: [[1_000_000, 0]], dependencies: [],
  }));
  client.setQueryData(servicePageQuery(range, filters).queryKey, {
    items, service_count: 1000, total: 1000, page: 1, page_size: filters.page_size, namespaces: [], components: [],
    window_seconds: 300, status_counts: { ok: 1000 }, warnings: [],
    stats: { count: 1000, rps: 0, error_rate: null, p99_seconds: null },
  });
  const html = renderToStaticMarkup(
    <MemoryRouter initialEntries={['/?range=21600']}>
      <QueryClientProvider client={client}>
        <ServiceRangeEnd.Provider value={range.end}>
          <TooltipProvider><ServicesRoutes /></TooltipProvider>
        </ServiceRangeEnd.Provider>
      </QueryClientProvider>
    </MemoryRouter>,
  );
  const links = [...html.matchAll(/href="(\/explore\?[^"]+)"/g)].map(match => new URL(match[1].replaceAll('&amp;', '&'), 'http://localhost'));
  expect(links.map(link => link.searchParams.get('service'))).toEqual(items.map(item => item.name));
  expect(Object.fromEntries(links[24].searchParams)).toEqual({
    tab: 'traces', service: 'api-24', namespace: 'team/web', environment: 'prod', service_scope: '1', range: '21600',
  });
  expect(html.match(/type="range"/g)).toHaveLength(25);
});

it('keeps a shared historical service page through detail and flow without leaking route-only parameters', () => {
  const client = new QueryClient();
  const range = { start: 1000, end: 22600 };
  const filters = new URLSearchParams('range=21600&from=1000&to=22600&q=a%26b&namespace=team%2Fweb&status=abnormal&sort=rps&order=asc&page=2');
  const service = {
    name: 'a&b', namespace: 'team/web', environment: 'prod', status: 'down', rps: 1, error_rate: 1,
    p99_seconds: null, instances: 1, trend: [], dependencies: [],
  };
  client.setQueryData(servicePageQuery(range, serviceFilters(filters)).queryKey, {
    items: [service], service_count: 1000, total: 26, page: 2, page_size: 25, namespaces: [], components: [],
    window_seconds: 300, status_counts: { down: 26 }, warnings: [],
    stats: { count: 26, rps: 26, error_rate: 1, p99_seconds: null },
  });
  client.setQueryData(serviceEntriesQuery([identityKey(service)]).queryKey, { items: [{ ...service, id: 42 }] });
  const html = renderToStaticMarkup(
    <MemoryRouter initialEntries={[`/?${filters}&unrelated=1`]}>
      <QueryClientProvider client={client}>
        <TooltipProvider><ServicesRoutes /></TooltipProvider>
      </QueryClientProvider>
    </MemoryRouter>,
  );
  const link = html.match(/href="(\/services\/42\?[^"]+)"/)?.[1];
  expect(link).toBeDefined();
  const detail = new URL(link!.replaceAll('&amp;', '&'), 'http://localhost');
  expect(detail.searchParams.toString()).toBe(filters.toString());
  detail.searchParams.set('tab', 'dependencies');
  const flow = new URL(serviceTopologyHref(42, detail.searchParams), detail);
  expect(flow.pathname).toBe('/topology');
  expect(Object.fromEntries(flow.searchParams)).toEqual({ ...Object.fromEntries(filters), view: 'flow', node: '42' });
  expect(serviceContext(flow.searchParams).toString()).toBe(filters.toString());
});
