import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import { navCountsKey, recordHostSnapshot, recordMiddlewareSnapshot, useNavCounts, type NavCountEntry } from '../../app/navApi';
import * as Pages from '../../app/pages';
import { canAnimateRouteChange, usePreloadHandlers } from '../../app/routeNavigation';
import devices from '../../locales/en/devices.json';
import { ResourcesHeader } from './ResourcesHeader';

vi.mock('../../i18n', () => ({ default: { language: 'en' } }));

it('keeps tabs and navigation on the newest successful reading for each source', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', fallbackLng: false, resources: { en: { devices } } });
  const client = new QueryClient();
  client.setQueryData(['system-info'], { site: { timezone: 'UTC' } });
  const before = '2026-12-12T08:00:00Z';
  const after = '2026-12-12T08:00:06Z';
  const later = '2026-12-12T08:00:12Z';
  function Navigation() {
    const item = useNavCounts(false).data?.items.devices;
    return <output>{item?.state === 'ok' ? item.counts?.total : item?.state}</output>;
  }
  function render(entry: NavCountEntry) {
    client.setQueryData(navCountsKey, { items: { devices: entry } });
    return renderToStaticMarkup(
      <I18nextProvider i18n={i18n}><QueryClientProvider client={client}>
        <MemoryRouter initialEntries={['/devices/middleware']}>
          <Navigation /><ResourcesHeader now={after} />
        </MemoryRouter>
      </QueryClientProvider></I18nextProvider>,
    );
  }
  const original = { state: 'ok', counts: { total: 36, hosts: 3, middleware: 33 } } as const;
  // A legacy filtered response has no global middleware total. It cannot replace the full count.
  recordMiddlewareSnapshot(client, { now: after });
  expect(render(original)).toContain('<output>36</output>');
  recordMiddlewareSnapshot(client, { now: after, middleware_total: 31 });
  recordMiddlewareSnapshot(client, { now: before, middleware_total: 33 });
  recordHostSnapshot(client, { now: before, total: 2 });
  const updated = render({ ...original, now: before, hosts_now: after });
  expect(updated).toContain('<output>34</output>');
  expect(updated).toContain('>31</span>');
  expect(updated).toContain('>3</span>');
  expect(updated).toContain('08:00:06 UTC');
  recordHostSnapshot(client, { now: later, total: 4 });
  recordMiddlewareSnapshot(client, { now: later, middleware_total: 0 });
  const empty = render({ ...original, now: after, hosts_now: after });
  expect(empty).toContain('<output>4</output>');
  expect(empty).toContain('>0</span>');
  const failed = render({ state: 'error' });
  expect(failed).toContain('<output>error</output>');
  expect(failed).not.toContain('>0</span>');
});

it('allows horizontal tab scrolling without vertical overflow or a negative tab margin', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', fallbackLng: false, resources: { en: { devices } } });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter initialEntries={['/devices']}>
          <ResourcesHeader />
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );

  const tabs = html.match(/<nav\b[^>]*>.*?<\/nav>/)?.[0] ?? '';
  const classes = tabs.match(/<nav\b[^>]* class="([^"]+)"/)?.[1].split(' ');
  expect(classes).toEqual(expect.arrayContaining(['overflow-x-auto', 'overflow-y-hidden']));
  expect(tabs).not.toContain('-mb-px');
  expect(tabs).toContain('href="/assets"');
  expect(tabs).toContain('href="/devices/middleware"');
  expect(tabs).toContain('href="/kube"');
  expect(tabs).toMatch(/<a\b(?=[^>]*\bhref="\/devices")(?=[^>]*\baria-current="page")(?=[^>]*\bborder-accent-fg\b)/);
});

it('guards View Transitions on reduced motion, active path, browser support, and preloaded chunks', () => {
  const originalDocument = globalThis.document;
  const preloaded = vi.spyOn(Pages, 'isRoutePreloaded').mockReturnValue(true);
  try {
    // SSR / no startViewTransition
    expect(canAnimateRouteChange('/devices/middleware', '/assets', false)).toBe(false);

    Object.defineProperty(globalThis, 'document', {
      configurable: true,
      value: { startViewTransition: vi.fn() },
    });
    expect(canAnimateRouteChange('/devices/middleware', '/assets', false)).toBe(true);
    expect(canAnimateRouteChange('/devices/middleware', '/assets', true)).toBe(false);
    expect(canAnimateRouteChange('/assets', '/assets', false)).toBe(false);

    preloaded.mockReturnValue(false);
    expect(canAnimateRouteChange('/devices/middleware', '/assets', false)).toBe(false);
  } finally {
    preloaded.mockRestore();
    Object.defineProperty(globalThis, 'document', { configurable: true, value: originalDocument });
  }
});

it('cancels a passing hover and fetches immediately on keyboard or pointer intent', () => {
  const client = new QueryClient();
  let handlers!: ReturnType<typeof usePreloadHandlers>;
  function LinkProbe() {
    handlers = usePreloadHandlers('/devices');
    return null;
  }
  renderToStaticMarkup(<QueryClientProvider client={client}><LinkProbe /></QueryClientProvider>);
  const load = vi.spyOn(Pages, 'preloadRoute').mockImplementation(() => {});
  const prefetch = vi.spyOn(Pages, 'prefetchRouteData').mockImplementation(() => {});
  vi.useFakeTimers();
  vi.stubGlobal('window', { setTimeout, clearTimeout });
  try {
    handlers.onMouseEnter();
    expect(load).toHaveBeenCalledWith('/devices');
    vi.advanceTimersByTime(79);
    handlers.onMouseLeave();
    vi.advanceTimersByTime(1);
    expect(prefetch).not.toHaveBeenCalled();

    handlers.onMouseEnter();
    vi.advanceTimersByTime(80);
    expect(prefetch).toHaveBeenCalledExactlyOnceWith(client, '/devices');
    for (const activate of [handlers.onFocus, handlers.onPointerDown]) {
      prefetch.mockClear();
      handlers.onMouseEnter();
      activate();
      expect(prefetch).toHaveBeenCalledExactlyOnceWith(client, '/devices');
      vi.advanceTimersByTime(80);
      expect(prefetch).toHaveBeenCalledOnce();
    }
  } finally {
    vi.unstubAllGlobals();
    vi.useRealTimers();
    prefetch.mockRestore();
    load.mockRestore();
  }
});
