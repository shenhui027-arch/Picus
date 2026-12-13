import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import { TooltipProvider } from '../../ui';
import { serviceEntriesQuery } from '../devices/api';
import { ServicesRoutes } from './ServicesPage';
import { identityKey, serviceFilters, servicePageQuery, ServiceRangeEnd, type ServiceSummary } from './servicesApi';

vi.mock('../../i18n', async () => {
  const i18n = (await import('i18next')).createInstance();
  const { initReactI18next } = await import('react-i18next');
  await i18n.use(initReactI18next).init({ lng: 'en', fallbackLng: false });
  return { default: i18n, i18n };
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
