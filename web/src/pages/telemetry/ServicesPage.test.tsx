import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import { TooltipProvider } from '../../ui';
import { serviceEntriesQuery } from '../devices/api';
import { ServicesRoutes } from './ServicesPage';
import { projectTrend, ServiceTrend, trendIndex } from './ServiceTrend';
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
    const [first, second, isolated, fourth] = chart.points;
    expect(chart.points).toHaveLength(5);
    expect(chart.path.match(/[ML]/g)).toEqual(['M', 'L', 'M', 'L']);
    expect(isolated.isolated).toBe(true);
    expect(first.x).toBeGreaterThan(2);
    expect(fourth.x - isolated.x).toBeCloseTo(4 * (second.x - first.x));
    expect(first.y).toBe(chart.height - 2);
    expect(trendIndex(chart, isolated.x)).toBe(2);
    expect(trendIndex(chart, (second.x + isolated.x) / 2)).toBe(-1);
    expect(trendIndex(chart, chart.width)).toBe(-1);
    const complete = projectTrend(Array.from({ length: 11 }, (_, i) => [window.start_ms + i * 60_000, 0]), next, window, compact);
    expect(complete.gaps).toBe(false);
    expect(complete.path.match(/M/g)).toHaveLength(1);
    expect(trendIndex(complete, complete.width)).toBe(10);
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
    expect(single).toContain('1 sample · peak 0% · Some intervals have no samples');
    expect(single).toContain(`<circle cx="${compact ? 32 : 60}"`);
    expect(single).not.toContain('<path');
    expect(single.includes('type="range"')).toBe(!compact);
    const old = render(compact, [[1_000_000, 0], [1_600_000, 0]], true);
    expect(old).toContain('Unknown sampling interval');
    expect(old).not.toContain('<path');
    expect(old.match(/<circle/g)).toHaveLength(2);
  }
});

it('keeps each service link scoped to its own identity and time range as asset IDs arrive', () => {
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
  client.setQueryData(serviceEntriesQuery(items.map(identityKey)).queryKey, { items: [{ ...items[1], id: 42 }] });
  const resolved = render();
  expect(resolved).toContain('data-asset-row="42"');
  expect(resolved).toContain('href="/services/42?range=21600"');
  expect(resolved).toContain('namespace=shop');
  expect(resolved).not.toContain('namespace=lab');
});
