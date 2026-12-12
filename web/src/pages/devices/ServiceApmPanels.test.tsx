import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import i18n from '../../i18n';
import type { ApmLatencyResult, ApmRedList, ApmRedRow } from '../telemetry/apmApi';
import { EdgePanel } from '../topology/EdgePanel';
import { sampleGraph } from '../topology/testdata';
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
  const instance = createInstance();
  await instance.init({ lng: 'en', fallbackLng: false, resources: { en: { devices, telemetry } } });
  return { default: instance };
});

it('shows the slow endpoint P95 and P99 independently', () => {
  const queryClient = new QueryClient();
  const selector = { service: 'checkout' };
  const range = { start: 100, end: 200 };
  queryClient.setQueryData(['telemetry', 'apm', 'endpoints', 'top-slow', 'checkout', '', '', 100, 200], {
    items: [{
      labels: { span_name: 'GET /checkout' }, requests: 10, rps: 1,
      p50_ms: null, p95_ms: null, p99_ms: 480, error_rate: null,
    }],
  });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <TopEndpointsPair selector={selector} range={range} onSelectEndpoint={vi.fn()} onViewAll={vi.fn()} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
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

it('requests time series for both the service and call-edge charts', async () => {
  const queryClient = new QueryClient();
  const { edges, nodes } = sampleGraph();
  const edge = edges.find(item => item.relation === 'calls')!;
  const nodeById = new Map(nodes.map(node => [node.id, node]));
  const sourceLabel = nodeById.get(edge.from)!.name;
  const targetLabel = nodeById.get(edge.to)!.name;

  renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <ServiceLatencyGrid selector={{ service: 'checkout' }} range={{ start: 100, end: 400 }} onZoom={vi.fn()} />
          <EdgePanel
            target={{ drawnId: edge.id, edgeIds: [edge.id], sourceLabel, targetLabel }}
            edgeById={new Map([[edge.id, edge]])}
            nodeById={nodeById}
            onClose={vi.fn()}
          />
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
