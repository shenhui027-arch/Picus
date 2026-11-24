import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import i18n from '../../i18n';
import type { ApmRedList, ApmRedRow } from '../telemetry/apmApi';
import { ServiceEndpointsTab } from './ServiceApmPanels';

vi.mock('../../i18n', async () => {
  const { createInstance } = await import('i18next');
  const { default: devices } = await import('../../locales/en/devices.json');
  const instance = createInstance();
  await instance.init({ lng: 'en', fallbackLng: false, resources: { en: { devices } } });
  return { default: instance };
});

it('lists the busiest endpoint first and distinguishes zero metrics from missing metrics', () => {
  const queryClient = new QueryClient();
  const selector = { service: 'checkout', namespace: 'shop', environment: 'prod' };
  const range = { start: 100, end: 200 };
  const endpoint = (name: string, requests: number, rps: number | null, p95_ms: number): ApmRedRow =>
    ({ labels: { span_name: name }, requests, rps, p95_ms, error_rate: null, p50_ms: null, p99_ms: null });
  queryClient.setQueryData<ApmRedList>(
    ['telemetry', 'apm', 'endpoints', 'full', 'checkout', 'shop', 'prod', 100, 200],
    {
      items: [endpoint('GET /slow', 1, null, 320), endpoint('POST /orders', 10, 0, 45)],
      total: 2, matched: 2, truncated: false, sort: 'requests', window: [100_000, 200_000], source: 'Prometheus', warnings: [],
    },
  );

  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <ServiceEndpointsTab selector={selector} range={range} onZoom={vi.fn()} onOpenTemplates={vi.fn()} />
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
});
