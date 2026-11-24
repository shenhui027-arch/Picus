import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import i18n from '../../i18n';
import type { ApmRedList, ApmRedRow } from '../telemetry/apmApi';
import { EdgePanel } from '../topology/EdgePanel';
import { sampleGraph } from '../topology/testdata';
import { ServiceEndpointsTab, ServiceInstancesTab, ServiceLatencyGrid } from './ServiceApmPanels';

vi.mock('../../i18n', async () => {
  const { createInstance } = await import('i18next');
  const { default: devices } = await import('../../locales/en/devices.json');
  const instance = createInstance();
  await instance.init({ lng: 'en', fallbackLng: false, resources: { en: { devices } } });
  return { default: instance };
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
    predicate: query => query.queryKey.includes('latency') || query.queryKey.includes('edge-latency'),
  });
  const fetchApi = vi.fn(async (_path: string) => Response.json({}));
  vi.stubGlobal('fetch', fetchApi);
  try {
    await Promise.all(queries.map(query => query.fetch()));
  } finally {
    vi.unstubAllGlobals();
  }
  const urls = fetchApi.mock.calls.map(([path]) => new URL(path, 'http://localhost'));
  expect(urls.map(url => url.pathname)).toEqual(Array(2).fill('/api/v1/telemetry/apm/latency'));
  expect(urls.map(({ searchParams }) => [searchParams.get('service'), searchParams.get('client'), searchParams.get('server'), searchParams.get('summary')])).toEqual([
    ['checkout', null, null, '0'],
    [null, sourceLabel, targetLabel, '0'],
  ]);
});
