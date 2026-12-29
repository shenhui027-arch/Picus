import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import { i18n } from '../../i18n';
import devices from '../../locales/en/devices.json';
import topology from '../../locales/en/topology.json';
import { TooltipProvider } from '../../ui';
import { ResourceTrends } from './ResourceTrends';

vi.mock('../../i18n', async () => {
  const instance = (await import('i18next')).createInstance();
  return { default: instance, i18n: instance };
});
vi.mock('../telemetry/Traffic', () => ({
  MetricPlot: ({ points }: { points: [number, number | null][] }) => <output>{JSON.stringify(points)}</output>,
}));

it('breaks the trend on reported gaps and keeps a historical zero out of an empty current reading', async () => {
  await i18n.init({ lng: 'en', resources: { en: { devices, topology } } });
  const client = new QueryClient();
  client.setQueryData(['system-info'], { site: { timezone: 'UTC' } });
  const first = '2026-12-01T08:00:30Z';
  const gap = '2026-12-01T08:01:00Z';
  const last = '2026-12-01T08:02:15Z';
  const history = {
    source: 'edge', storage: 'memory', window_buckets: 60, fresh_for_ms: 180_000,
    first_at: first, last_at: last, gaps: [gap], missed_latest: 0,
    process: { capacity_drops: 4, out_of_order_drops: 2, invalid_drops: 1, expired_series: 1, restarted_series: 0 },
  };
  const points = [{ at: first, cpu_cores: 1, memory_bytes: null }, { at: last, cpu_cores: 0, memory_bytes: null }];
  function render(extra: Partial<typeof history>) {
    client.setQueryData(['topology', 'node', 1, 'resources'], {
      total: 1, covered: 1, interval_ms: 60_000, points, history: { ...history, ...extra },
    });
    return renderToStaticMarkup(
      <I18nextProvider i18n={i18n}><QueryClientProvider client={client}>
        <TooltipProvider><ResourceTrends nodeId={1} /></TooltipProvider>
      </QueryClientProvider></I18nextProvider>,
    );
  }
  const resumed = render({});
  const expected = [[Date.parse(first), 1], [Date.parse(gap), null], [Date.parse(last), 0]];
  expect(resumed).toContain(JSON.stringify(expected));
  expect(resumed).toContain('Samples 08:00:30 – 08:02:15');
  expect(resumed).toContain('1 interval without samples');
  expect(resumed).toContain('All containers since server start');
  expect(resumed).toContain('capacity 4');
  expect(resumed).toContain('>0</span>');

  const missed = render({ missed_latest: 1 });
  expect(missed).toContain('1 instance had no sample');
  expect(missed).toContain(JSON.stringify(expected));
  expect(missed).not.toContain('>0</span>');

  const trailing = '2026-12-01T08:03:00Z';
  const disconnected = render({ gaps: [gap, trailing] });
  expect(disconnected).toContain(JSON.stringify([...expected, [Date.parse(trailing), null]]));
  expect(disconnected).toContain('2 intervals without samples');
  expect(disconnected).not.toContain('>0</span>');
});
