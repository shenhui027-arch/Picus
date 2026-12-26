import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter, Route, Routes } from 'react-router';
import { expect, it, vi } from 'vitest';
import i18n from '../../i18n';
import { fetchApmBaseline, fetchApmLatency, type ApmLatencyResult, type ApmRedList, type ApmRedRow } from '../telemetry/apmApi';
import { TooltipProvider } from '../../ui';
import { instanceChanges, InstanceHistory } from './InstanceHistory';
import { ServiceDetail } from './ServiceDetail';
import { HeroSummaryStrip, requestRateSeries, ServiceEndpointsTab, ServiceInstancesTab, ServiceLatencyGrid, TopEndpointsPair } from './ServiceApmPanels';

const historicalSummary: ApmLatencyResult = {
  window: [100_000, 160_000], step: 60, source: 'Prometheus', apdex_threshold_ms: 250, heatmap: [], warnings: [],
  series: { requests: [[160_000, 600]], p50_ms: [], p95_ms: [], p99_ms: [[160_000, 250]], apdex: [] },
};

it('shows a neutral total when error rate is unknown and keeps holes in observed splits', () => {
  const names = { total: 'Total', ok: 'OK', error: 'Errors' };
  expect(requestRateSeries(historicalSummary, names)).toEqual([
    { name: 'Total', colorVar: '--color-muted', points: [[160_000, 10]], showPoints: true },
  ]);
  const mixed: ApmLatencyResult = {
    ...historicalSummary,
    series: { ...historicalSummary.series, requests: [[160_000, 600], [220_000, 600]], error_rate: [[160_000, 0]] },
  };
  const series = requestRateSeries(mixed, names);
  expect(series.map(item => item.points)).toEqual([
    [[160_000, 10], [220_000, null]],
    [[160_000, 0], [220_000, null]],
    [[160_000, null], [220_000, 10]],
  ]);
  expect(series[2]).toMatchObject({ name: 'Total', colorVar: '--color-muted', showPoints: true });
});

it('shows P99 under its own label and gets history and baseline in one scoped summary request', async () => {
  const queryClient = new QueryClient();
  const selector = { service: 'checkout', namespace: 'shop', environment: 'prod' };
  const range = { start: 100, end: 160 };
  const key = ['telemetry', 'apm', 'latency', 'hero', 'checkout', 'shop', 'prod', 100, 160];
  queryClient.setQueryData(key, { ...historicalSummary, warnings: ['baseline_unavailable'] });
  const render = (client: QueryClient) => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <HeroSummaryStrip selector={selector} range={range} currentInstances={4} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  const html = render(queryClient);
  const textContent = (markup = '') => markup.replace(/<[^>]+>/g, '').replace(/\s+/g, ' ').trim();
  const definitions = html.match(/<dl\b[^>]*>([\s\S]*?)<\/dl>/)?.[1] ?? '';
  const cards = new Map(Array.from(definitions.matchAll(/<dt\b[^>]*>([\s\S]*?)<\/dt>([\s\S]*?)(?=<dt\b|$)/g), ([, term, body]) => [
    textContent(term),
    {
      value: textContent(body.match(/<dd\b[^>]*>([\s\S]*?)<\/dd>/)?.[1]),
      note: textContent(body.match(/<p\b[^>]*>([\s\S]*?)<\/p>/)?.[1]),
    },
  ] as const));
  expect(Object.fromEntries([...cards].map(([label, { value }]) => [label, value]))).toEqual({
    Requests: '10/s',
    'Error rate': 'Missing',
    'P95 latency': 'Missing',
    'P99 latency': '250 ms',
    Apdex: 'Missing',
    Instances: '4',
  });
  expect(cards.get('Instances')?.note).toBe('Current status');
  const warning = html.match(/<p\b[^>]*\srole="status"[^>]*>([\s\S]*?)<\/p>/)?.[1];
  expect(textContent(warning)).toBe('Historical baseline is unavailable.');

  const freshClient = new QueryClient();
  render(freshClient);
  const queries = freshClient.getQueryCache().getAll();
  expect(queries.map(query => query.queryKey)).toEqual([key]);
  const fetchApi = vi.fn(async (_path: string) => Response.json(historicalSummary));
  vi.stubGlobal('fetch', fetchApi);
  try {
    await queries[0].fetch();
  } finally {
    vi.unstubAllGlobals();
  }
  const target = new URL(fetchApi.mock.calls[0][0], 'http://localhost');
  expect(target.pathname).toBe('/api/v1/telemetry/apm/latency');
  expect(Object.fromEntries(target.searchParams)).toEqual({
    service: 'checkout', namespace: 'shop', environment: 'prod', start: '100', end: '160', summary: '1', baseline: '1',
  });
});

vi.mock('../../i18n', async () => {
  const { createInstance } = await import('i18next');
  const { default: devices } = await import('../../locales/en/devices.json');
  const { default: telemetry } = await import('../../locales/en/telemetry.json');
  const { default: topology } = await import('../../locales/en/topology.json');
  const instance = createInstance();
  await instance.init({ lng: 'en', fallbackLng: false, resources: { en: { devices, telemetry, topology } } });
  return { default: instance, i18n: instance };
});

it('keeps every service headline percentile on the same window even when the last bucket was fast', () => {
  const client = new QueryClient();
  client.setQueryData(['assets', 'service', 7], {
    service: { id: 7, name: 'checkout', kind: 'service', status: 'ok' }, now: '2026-12-26T00:00:00Z',
  });
  const shared = {
    ...historicalSummary, window: [100_000, 400_000],
    baseline: [{ metric: 'p95_ms', current: 153, baseline: null, change_ratio: null, history: [], samples: 0 }],
  };
  client.setQueryData(['telemetry', 'apm', 'latency', 'grid', 'checkout', '', '', '', '', 100, 400], {
    ...shared,
    series: { ...shared.series, p50_ms: [[400_000, 7]], p95_ms: [[400_000, 30]], p99_ms: [[400_000, 32]] },
  });
  const render = (p99: number | null) => {
    client.setQueryData(['telemetry', 'apm', 'latency', 'hero', 'checkout', '', '', 100, 400], {
      ...shared, step: 300,
      series: { ...shared.series, p50_ms: [[400_000, 25]], p95_ms: [[400_000, 153]], p99_ms: [[400_000, p99]] },
    });
    const html = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <TooltipProvider>
            <MemoryRouter initialEntries={['/services/7?from=100&to=400&tab=instances']}>
              <Routes><Route path="/services/:id" element={<ServiceDetail />} /></Routes>
            </MemoryRouter>
          </TooltipProvider>
        </QueryClientProvider>
      </I18nextProvider>,
    );
    return html.replace(/<[^>]+>/g, '');
  };
  expect(render(280)).toContain('P95 latency153 msP50 25 msP99 latency280 ms');
  expect(render(null)).toContain('P95 latency153 msP50 25 msP99 latencyMissing');
});

it('preserves independent endpoint ranks and percentiles when the request leaderboard is truncated', () => {
  const queryClient = new QueryClient();
  const selector = { service: 'checkout' };
  const range = { start: 100, end: 200 };
  queryClient.setQueryData(['telemetry', 'apm', 'endpoints', 'top-slow', 'checkout', '', '', 100, 200], {
    items: [{
      labels: { span_name: 'GET /checkout' }, requests: 10, rps: 1,
      p50_ms: null, p95_ms: null, p99_ms: 480, error_rate: null,
    }],
  });
  queryClient.setQueryData(['telemetry', 'apm', 'endpoints', 'top-err', 'checkout', '', '', 100, 200], {
    items: [{ labels: { span_name: 'GET /failed' }, requests: 1, rps: 0.01, error_rate: 1 }],
  });
  function Leaderboards() {
    const endpoints = useQuery<ApmRedList>({
      queryKey: ['requests'],
      enabled: false,
      initialData: {
        items: [{ labels: { span_name: 'GET /popular' }, requests: 900, rps: 9, p50_ms: 5, p95_ms: 10, p99_ms: 15, error_rate: 0 }],
        total: 1, matched: 3, truncated: true, sort: 'requests', window: [100_000, 200_000], source: 'Prometheus', warnings: [],
      },
    });
    return <TopEndpointsPair selector={selector} range={range} endpointsQuery={endpoints} onSelectEndpoint={vi.fn()} onViewAll={vi.fn()} />;
  }
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <Leaderboards />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  expect(html).toContain('GET /failed');
  expect(html).not.toContain('GET /popular');
  expect(html).toContain('P95 —');
  expect(html).toContain('P99 480 ms');
});

it('shows distinct request count and rate columns with rounded counts in both tables', () => {
  const queryClient = new QueryClient();
  const selector = { service: 'checkout', namespace: 'shop', environment: 'prod' };
  const range = { start: 100, end: 200 };
  const endpoint = (name: string, requests: number, rps: number | null, p95_ms: number): ApmRedRow =>
    ({ labels: { span_name: name }, requests, rps, p95_ms, error_rate: null, p50_ms: null, p99_ms: null });
  const data: ApmRedList = {
    items: [endpoint('GET /slow', 1, null, 320), endpoint('POST /orders', 910.521, 0, 45)],
    total: 2, matched: 2, truncated: false, sort: 'requests', window: [100_000, 200_000], source: 'Prometheus', warnings: [],
  };
  queryClient.setQueryData(['telemetry', 'apm', 'endpoints', 'full', 'checkout', 'shop', 'prod', 100, 200], data);
  queryClient.setQueryData(['telemetry', 'apm', 'instances', 'checkout', 'shop', 'prod', 100, 200], {
    ...data, items: [{ ...data.items[1], labels: { service_instance_id: 'checkout-1' } }], total: 1,
  });

  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <ServiceEndpointsTab selector={selector} range={range} onZoom={vi.fn()} onOpenTemplates={vi.fn()} />
          <ServiceInstancesTab selector={selector} range={range} />
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  const body = html.match(/<tbody[^>]*>([\s\S]*?)<\/tbody>/)?.[1] ?? '';
  const rows = [...body.matchAll(/<tr\b[^>]*>([\s\S]*?)<\/tr>/g)].map(match =>
    [...match[1].matchAll(/<td\b[^>]*>([\s\S]*?)<\/td>/g)].map(cell => cell[1]),
  );
  expect(rows.map(cells => [cells[0], cells[2], cells[5]])).toEqual([
    ['POST /orders', '0.00/s', '45 ms'],
    ['GET /slow', '—', '320 ms'],
  ]);
  const tables = html.match(/<table\b[\s\S]*?<\/table>/g) ?? [];
  expect(tables).toHaveLength(2);
  expect(tables[1]).toContain(i18n.t('devices:service.apm.instanceUnknown'));
  expect(tables[1]).not.toContain(i18n.t('devices:service.apm.instanceOk'));
  for (const table of tables) {
    expect(table).toContain('>Requests<');
    expect(table).toContain('>Requests/sec<');
    expect(table).toContain('>911<');
    expect(table).not.toContain('910.521');
  }
});

it('keeps the service instance identity and the selected time mode when exploring traces', () => {
  const selector = { service: 'checkout', namespace: 'shop', environment: 'prod' };
  const range = { start: 1000, end: 22600 };
  const client = new QueryClient();
  client.setQueryData(['telemetry', 'apm', 'instances', 'checkout', 'shop', 'prod', 1000, 22600], {
    items: [{ labels: { service_instance_id: 'node&2' }, requests: 1, rps: 1, error_rate: 0, p50_ms: null, p95_ms: null, p99_ms: null }],
    total: 1, matched: 1, window: [1_000_000, 22_600_000], warnings: [],
  });
  for (const time of [{ range: '21600' }, { from: '1000', to: '22600' }]) {
    const html = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <MemoryRouter initialEntries={[`/services/7?tab=instances&q=list-only&${new URLSearchParams(Object.entries(time))}`]}>
            <ServiceInstancesTab selector={selector} range={range} />
          </MemoryRouter>
        </QueryClientProvider>
      </I18nextProvider>,
    );
    const href = html.match(/href="(\/explore\?[^"]+)"/)?.[1];
    expect(href).toBeDefined();
    const target = new URL(href!.replaceAll('&amp;', '&'), 'http://localhost');
    expect(Object.fromEntries(target.searchParams)).toEqual({
      ...selector, tab: 'traces', service_scope: '1', instance: 'node&2', ...time,
    });
  }
});

function EdgeLatencyProbe({ client, server }: { client: string; server: string }) {
  const selector = { client, server };
  const range = { start: 100, end: 400 };
  useQuery({
    queryKey: ['topology', 'edge-latency', selector, range.start, range.end],
    queryFn: () => fetchApmLatency({ kind: 'edge', selector }, range, { summary: false }),
  });
  useQuery({
    queryKey: ['topology', 'edge-baseline', selector],
    queryFn: () => fetchApmBaseline({ kind: 'edge', selector }, range),
  });
  return null;
}

it('requests time series for both the service and call-edge charts', async () => {
  const queryClient = new QueryClient();
  const sourceLabel = 'gateway';
  const targetLabel = 'checkout';

  renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <ServiceLatencyGrid selector={{ service: 'checkout' }} range={{ start: 100, end: 400 }} onZoom={vi.fn()} />
          <EdgeLatencyProbe client={sourceLabel} server={targetLabel} />
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  const queries = queryClient.getQueryCache().findAll({
    predicate: query => query.queryKey.includes('latency') || query.queryKey.includes('edge-latency') || query.queryKey.includes('edge-baseline'),
  });
  const fetchApi = vi.fn(async (_path: string) => Response.json({}));
  vi.stubGlobal('fetch', fetchApi);
  try {
    await Promise.all(queries.map(query => query.fetch()));
  } finally {
    vi.unstubAllGlobals();
  }
  const requested = fetchApi.mock.calls.map(([path]) => new URL(path, 'http://localhost'));
  const baseline = requested.find(url => url.pathname === '/api/v1/telemetry/apm/baseline');
  expect(Object.fromEntries(baseline?.searchParams ?? [])).toMatchObject({ client: sourceLabel, server: targetLabel });
  const urls = requested.filter(url => url !== baseline);
  expect(urls.map(url => url.pathname)).toEqual(Array(2).fill('/api/v1/telemetry/apm/latency'));
  expect(urls.map(({ searchParams }) => [searchParams.get('service'), searchParams.get('client'), searchParams.get('server'), searchParams.get('summary')])).toEqual([
    ['checkout', null, null, '0'],
    [null, sourceLabel, targetLabel, '0'],
  ]);
});

it('separates missing buckets, idle traffic and observed error changes without extending a previous state', () => {
  const result = instanceChanges({
    ...historicalSummary, window: [10_000, 435_000], step: 60,
    series: {
      ...historicalSummary.series,
      requests: [[75_000, 12], [135_000, 21], [255_000, 0], [315_000, 10], [375_000, 30], [435_000, 14]],
      error_rate: [[75_000, 0], [135_000, 0], [255_000, null], [375_000, 0.01], [435_000, 0.05]],
    },
  });
  expect(result.first).toBe(75_000);
  expect(result.changes.map(({ at, band, rate }) => [at, band, rate])).toEqual([
    [435_000, 'high', 0.05], [375_000, 'elevated', 0.01], [315_000, 'noRate', null],
    [255_000, 'noTraffic', null], [195_000, 'noSamples', null], [75_000, 'low', 0],
  ]);
});

it('loads history only for the exact service identity and instance in the requested range', async () => {
  const client = new QueryClient();
  const selector = { service: 'worker', environment: 'prod', namespace: 'orders', instance: 'worker:2' };
  renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <InstanceHistory selector={selector} range={{ start: 100, end: 400 }} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  const fetchApi = vi.fn(async (_path: string) => Response.json(historicalSummary));
  vi.stubGlobal('fetch', fetchApi);
  try {
    await client.getQueryCache().getAll().find(q => q.queryKey.includes('instance'))!.fetch();
  } finally {
    vi.unstubAllGlobals();
  }
  const target = new URL(fetchApi.mock.calls[0][0], 'http://localhost');
  expect(Object.fromEntries(target.searchParams)).toEqual({ ...selector, start: '100', end: '400', summary: '0' });
});

it('keeps a partial instance response readable and never iterates a zero-length bucket', () => {
  const client = new QueryClient();
  const render = (step: number) => {
    client.setQueryData(['telemetry', 'apm', 'latency', 'instance', 'worker', '', '', 'worker:2', 100, 160], {
      ...historicalSummary, step, series: { requests: null, error_rate: [[160_000, 0.08]] },
    });
    return renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <TooltipProvider><InstanceHistory selector={{ service: 'worker', instance: 'worker:2' }} range={{ start: 100, end: 160 }} /></TooltipProvider>
        </QueryClientProvider>
      </I18nextProvider>,
    );
  };
  expect(render(60)).toContain('8.00%');
  expect(render(0)).toContain(i18n.t('devices:service.apm.noChartData'));
  expect(instanceChanges({ ...historicalSummary, step: 0 }).changes).toEqual([]);
});
