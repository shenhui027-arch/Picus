import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import i18n from '../../i18n';
import { TooltipProvider } from '../../ui';
import { TracesPage } from '../telemetry/TracesPage';
import { sourceLinkFor } from './sourceLink';

vi.mock('../../i18n', async () => {
  const { createInstance } = await import('i18next');
  const { default: telemetry } = await import('../../locales/en/telemetry.json');
  const instance = createInstance();
  await instance.init({ lng: 'en', resources: { en: { telemetry } } });
  return { default: instance };
});

it('sends the cited environment, namespace and 60-minute window in the trace search request', async () => {
  const at = '2026-11-25T10:00:00Z';
  const link = sourceLinkFor({
    tool: 'query_traces',
    args: {
      service: 'api',
      endpoint: 'GET /checkout',
      environment: 'drill-blue',
      namespace: 'shop',
      instance: 'api-1',
      status: 'error',
      min_duration_ms: 100,
      max_duration_ms: 500,
      tags: ['span.http.status_code:int=500', 'span.http.route=/checkout'],
    },
    at,
  });
  expect(link).toMatchObject({ approximate: true, dropped: ['environment'] });

  const queryClient = new QueryClient();
  renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <MemoryRouter initialEntries={[link!.href]}>
          <TooltipProvider>
            <TracesPage />
          </TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );

  const fetchApi = vi.fn(async (_path: string) => Response.json({ items: [] }));
  vi.stubGlobal('fetch', fetchApi);
  try {
    const search = queryClient.getQueryCache().find({ queryKey: ['telemetry', 'trace-search'], exact: false });
    expect(search).toBeDefined();
    await search!.fetch();
  } finally {
    vi.unstubAllGlobals();
    queryClient.clear();
  }

  expect(fetchApi).toHaveBeenCalledTimes(1);
  const url = new URL(fetchApi.mock.calls[0][0], 'http://localhost');
  expect(url.pathname).toBe('/api/v1/telemetry/traces/search');
  expect(Object.fromEntries(url.searchParams)).toMatchObject({
    start: String(Date.parse('2026-11-25T09:00:00Z') / 1000),
    end: String(Date.parse(at) / 1000),
    service: 'api',
    endpoint: 'GET /checkout',
    status: 'error',
    min_duration_ms: '100',
    max_duration_ms: '500',
    duration_scope: 'span',
  });
  expect(url.searchParams.getAll('tag')).toEqual([
    'resource.deployment.environment=drill-blue',
    'resource.service.namespace=shop',
    'resource.service.instance.id=api-1',
    'span.http.status_code:int=500',
    'span.http.route=/checkout',
  ]);
});

it('names each trace tag removal button with its own tag value', () => {
  const path = '/observe/explore?tab=traces&tag=http.method%3DGET&tag=http.method%3DPOST';
  const page = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter initialEntries={[path]}>
          <TooltipProvider><TracesPage /></TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  expect(page).toContain('aria-label="Remove tag http.method=GET"');
  expect(page).toContain('aria-label="Remove tag http.method=POST"');
  // IconButton's own text-dim would win over a plain text-accent-text, so the tag color is forced.
  expect(page).toMatch(/aria-label="Remove tag http\.method=GET"[^>]*class="[^"]*!text-accent-text/);
});
