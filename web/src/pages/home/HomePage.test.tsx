import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import { ApiError } from '../../lib/api';
import home from '../../locales/en/home.json';
import { TooltipProvider } from '../../ui';
import { isHomeOrigin } from '../incidents/origin';
import { serviceFilters, servicePageQuery } from '../telemetry/servicesApi';
import type { HomeIncidents } from './api';
import { partitionIncidentMarks } from './Dashboard';
import { HomePage } from './HomePage';
import { overviewRefresh, reading } from './readings';
import { situation } from './situation';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));
vi.mock('../telemetry/Traffic', async importOriginal => ({
  ...await importOriginal<typeof import('../telemetry/Traffic')>(),
  TrafficChart: () => null,
  TrafficSpark: () => null,
}));

const i18n = createInstance();
await i18n.init({ lng: 'en', resources: { en: { home } } });
const empty: HomeIncidents = {
  state: 'ok', total: 0, by_severity: {}, items: [], active_alerts: [], unmerged_alerts: [],
  active_alert_total: 0, firing_alerts: 0, findings_state: 'ok',
};
const sources = ['Alertmanager', 'Loki', 'Tempo', 'Prometheus'].map(name => ({ name, status: 'ok' as const, role: name, detail: '' }));

function render({ admin = false, configured = true, missing = '', data = empty, path = '/?view=watch', client = new QueryClient() } = {}) {
  client.setQueryData(['me'], { role: admin ? 'admin' : 'viewer' });
  client.setQueryData(['system-info'], { site: { timezone: 'UTC' } });
  client.setQueryData(['home', 'incidents'], data);
  client.setQueryData(['incidents', 'ingest'], { configured });
  client.setQueryData(['system-components'], sources.map(item => item.name === missing ? { ...item, status: 'not_configured' } : item));
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={[path]}><TooltipProvider><HomePage /></TooltipProvider></MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

const counts = [
  { label: home.dashboard.approvals, key: ['home', 'todo'], snapshot: (count: number) => ({
    sources: [{ name: 'approvals', state: 'ok', total: count }], items: [], actionable_total: count, notification_total: 0,
  }) },
  { label: home.dashboard.restarts, key: ['restarts', 'summary', 24], snapshot: (count: number) => ({
    objects: Array.from({ length: count }, () => ({ abnormal: 1 })),
  }) },
  { label: home.dashboard.securityHigh, key: ['host-security', 'overview'], snapshot: (count: number) => ({
    enabled: true, open: { critical: 0, high: count },
  }) },
];

function dashboardClient() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, retryOnMount: false, refetchOnMount: false } } });
  const end = Math.floor(Date.now() / 30_000) * 30;
  const filters = { ...serviceFilters(new URLSearchParams()), page_size: 5 };
  client.setQueryData(servicePageQuery({ start: end - 3600, end }, filters).queryKey, { items: [], warnings: [] });
  client.setQueryData(['telemetry', 'config'], {});
  client.setQueryData(['home', 'changes', 'summary', 7, 'UTC'], { daily: [] });
  client.setQueryData(['home', 'changes'], { items: [], sources: [] });
  client.setQueryData(['home', 'assets'], { items: [] });
  client.setQueryData(['incidents', 'summary', 7], { by_investigation_status: {}, daily: [] });
  return client;
}

function countRow(html: string, label: string) {
  return html.split(`>${label}</span>`)[1].split('</a>')[0];
}

it.each(counts)('marks only $label stale for two failed polls and restores it on success', async ({ label, key, snapshot }) => {
  const start = Date.parse('2026-12-24T10:00:00Z');
  const clock = vi.spyOn(Date, 'now').mockReturnValue(start);
  try {
    const client = dashboardClient();
    const view = () => render({ admin: true, path: '/', client });
    const others = counts.filter(item => item.label !== label);
    client.setQueryData(key, snapshot(0));
    for (const round of [1, 2]) {
      clock.mockReturnValue(start + round * 10_000);
      for (const item of others) client.setQueryData(item.key, item.snapshot(round));
      await client.prefetchQuery({ queryKey: key, queryFn: () => Promise.reject(new ApiError(503, 'Unavailable')) });
      const html = view();
      const stale = countRow(html, label);
      expect(html).toContain(home.refresh.failed);
      expect(html).toContain(`aria-label="Retry ${label}"`);
      expect(stale).toContain(home.refresh.stale);
      expect(stale).toContain('10:00:00');
      expect(stale).toContain('>0</span>');
      for (const item of others) {
        const fresh = countRow(html, item.label);
        expect(fresh).toContain(`>${round}</span>`);
        expect(fresh).toContain(`10:00:${round}0`);
        expect(fresh).not.toContain(home.refresh.stale);
      }
    }
    client.setQueryData(key, snapshot(3));
    const recovered = view();
    expect(recovered).not.toContain(home.refresh.failed);
    expect(countRow(recovered, label)).toContain('>3</span>');
    expect(countRow(recovered, label)).not.toContain(home.refresh.stale);
    expect(recovered).not.toContain(`aria-label="Retry ${label}"`);
  } finally {
    clock.mockRestore();
  }
});

it('distinguishes missing counts, blocked access and disabled to-do reads from an observed zero', async () => {
  const client = dashboardClient();
  for (const item of counts) {
    await client.prefetchQuery({ queryKey: item.key, queryFn: () => Promise.reject(new ApiError(503, 'Unavailable')) });
  }
  const missing = render({ admin: true, path: '/', client });
  for (const item of counts) {
    const row = countRow(missing, item.label);
    expect(row).toContain(home.refresh.missing);
    expect(row).toContain('>—</span>');
    expect(row).not.toContain('>0</span>');
  }
  const [todo, ...others] = counts;
  for (const item of others) client.setQueryData(item.key, item.snapshot(0));
  client.setQueryData(todo.key, todo.snapshot(19));
  await client.prefetchQuery({ queryKey: todo.key, queryFn: () => Promise.reject(new ApiError(403, 'Forbidden')) });
  const blocked = countRow(render({ admin: true, path: '/', client }), todo.label);
  expect(blocked).toContain(home.refresh.denied);
  expect(blocked).not.toContain('>19</span>');
  expect(render({ admin: true, client })).not.toContain('id="home-todo"');
  const viewer = render({ path: '/', client });
  expect(viewer).not.toContain(todo.label);
  expect(viewer).not.toContain(home.refresh.failed);
});

it('retains the last approval count through partial 200 responses without replacing current to-do sources', async () => {
  const client = dashboardClient();
  const [todo, ...others] = counts;
  for (const item of others) client.setQueryData(item.key, item.snapshot(0));
  client.setQueryData(todo.key, todo.snapshot(7));
  const first = client.getQueryState(todo.key)?.dataUpdatedAt;
  const view = () => render({ admin: true, path: '/', client });
  view();
  const read = vi.fn();
  vi.stubGlobal('fetch', read);
  try {
    for (const round of [1, 2]) {
      const sources = [{ name: 'approvals', state: 'error', total: 0 }, { name: 'incidents', state: 'ok', total: round }];
      read.mockResolvedValueOnce(Response.json({ sources, items: [], actionable_total: round }));
      await client.refetchQueries({ queryKey: todo.key });
      expect(client.getQueryData(todo.key)).toMatchObject({ sources, actionable_total: round, previousApprovals: { total: 7, at: first } });
      const row = countRow(view(), todo.label);
      expect(row).toContain(home.refresh.stale);
      expect(row).toContain('>7</span>');
    }
    read.mockResolvedValueOnce(Response.json(todo.snapshot(0)));
    await client.refetchQueries({ queryKey: todo.key });
    expect(view()).not.toContain(home.refresh.failed);
    expect(countRow(view(), todo.label)).toContain('>0</span>');
  } finally {
    vi.unstubAllGlobals();
  }
});

it('keeps the host count and flags a failed restart read independently on the shift overview', async () => {
  const client = new QueryClient({ defaultOptions: { queries: { refetchOnMount: false } } });
  const restart = counts[1];
  client.setQueryData(['home', 'assets'], { items: [
    { kind: 'hosts', state: 'ok', total: 8, ok: 8, warn: 0, bad: 0, unknown: 0, idle: 0, issues: [] },
  ] });
  client.setQueryData(restart.key, restart.snapshot(0));
  await client.prefetchQuery({ queryKey: restart.key, queryFn: () => Promise.reject(new ApiError(503, 'Unavailable')) });
  const shift = render({ client });
  expect(shift).toContain(home.refresh.failed);
  expect(shift).toContain(home.refresh.restartFailed);
  expect(shift).toContain('href="/devices"');
  client.setQueryData(restart.key, restart.snapshot(1));
  expect(render({ client })).not.toContain(home.refresh.restartFailed);
});

it('refreshes all enabled sources once, isolates retries and never dates a previous time window as current', () => {
  const query = () => ({ dataUpdatedAt: 100, isFetching: false, isPlaceholderData: false, isError: false, error: null, refetch: vi.fn() });
  const [todo, restarts, security, disabled, services, metric] = Array.from({ length: 6 }, query);
  const fixed = [reading(todo), reading(restarts), reading(security), reading({ ...disabled, isError: true }, { enabled: false })];
  const rolling = [reading(services), reading(metric)];
  const advance = vi.fn();
  const clock = vi.spyOn(Date, 'now').mockReturnValue(30_000);
  try {
    const all = overviewRefresh(fixed, rolling, 30, advance);
    expect(all.failed).toBe(false);
    all.refresh();
    for (const item of [todo, restarts, security, services, metric]) expect(item.refetch).toHaveBeenCalledTimes(1);
    expect(disabled.refetch).not.toHaveBeenCalled();
    expect(advance).not.toHaveBeenCalled();
    fixed[0].refresh();
    expect(todo.refetch).toHaveBeenCalledTimes(2);
    expect(restarts.refetch).toHaveBeenCalledTimes(1);
    clock.mockReturnValue(31_000);
    all.refresh();
    expect(advance).toHaveBeenCalledTimes(1);
    expect(services.refetch).toHaveBeenCalledTimes(1);
    expect(metric.refetch).toHaveBeenCalledTimes(1);
    const placeholder = reading({ ...services, isFetching: true, isPlaceholderData: true });
    expect(placeholder).toMatchObject({ state: 'refreshing', updatedAt: 0 });
    expect(overviewRefresh(fixed, [placeholder], 31, advance).loading).toBe(true);
  } finally {
    clock.mockRestore();
  }
});

it('opens the overview at the root and keeps shift anchors and missing coverage distinct', () => {
  const dashboard = render({ path: '/' });
  expect(dashboard).toContain('href="/?view=watch"');
  expect(dashboard).toContain('href="/services?range=3600"');
  expect(dashboard).toContain('href="/assets"');
  expect(dashboard).toContain(home.coverage.empty);
  expect(render({ path: '/', configured: false })).toContain(home.coverage.disconnected);
  for (const path of ['/#home-components', '/#home-todo']) expect(render({ path })).toContain('class="watch-metrics"');
});

it('separates webhook intake, server probes and read-only access from a verified empty snapshot', () => {
  const viewer = render({ configured: false });
  expect(viewer).toContain(home.coverage.disconnected);
  expect(viewer).toContain(home.coverage.askAdmin);
  expect(viewer).not.toContain('/settings/datasources');
  expect(viewer).not.toContain(home.coverage.empty);
  expect(viewer).not.toContain(home.tiles.todo);
  expect(render({ missing: 'Alertmanager', admin: true })).toContain('href="/settings/datasources"');
  expect(render({ missing: 'Loki' })).toContain(home.coverage.partial);
  expect(render()).toContain(home.coverage.empty);
});

it('keeps the summary focused on counts without hiding stale readings', () => {
  const data = { ...empty, total: 1, by_severity: { P2: 1 } };
  const summary = (stale: boolean) => render({ data: { ...data, stale }, configured: false })
    .split('class="watch-metrics"')[1].split('<section')[0];
  const current = summary(false);
  expect(current).toContain('href="/incidents"');
  expect(current).toContain('href="/incidents?view=alerts"');
  expect(current).not.toContain('1 P2');
  expect(current).not.toContain(home.notes.recorded);
  expect(summary(true)).toContain(home.notes.previous);
});

it('keeps known faults and follows the selected incident when logs are missing', () => {
  const items: HomeIncidents['items'] = [1, 2].map(id => ({
    group_key: '', group_id: id, description: '', status: 'firing', assignee_name: '', alert_count: 1, last_seen_at: '2026-01-02T10:05:00Z',
    resolved_at: null, closed_at: null, rule: '', object_kind: '', object: 'pod-' + id, finding: null,
    id, severity: 'P1', title: 'Checkout ' + id, service: 'checkout', started_at: '2026-01-02T10:00:00Z',
    labels: { namespace: 'payments-' + id }, firing_count: 1, assignee: id === 2 ? 'ops' : '',
  }));
  const data = { ...empty, total: 2, items, by_severity: { P1: 2 }, active_alert_total: 2 };
  const html = render({ missing: 'Loki', data, path: '/?incident=2' });
  expect(html).toContain('Not configured · ' + home.components.role.Loki);
  expect(html).toContain('Checkout 1');
  expect(html).toContain('Check P1 #1 first · pod-1');
  expect(html).toContain('pod-2 · checkout');
  expect(render({ data: { ...data, stale: true } })).not.toContain('Check P1');
  expect(html).toContain('payments-2');
  expect(html).not.toContain('payments-1');
  expect(html).toContain('href="/incidents/2"');
  const overview = render({ path: '/', data: { ...data, items: [
    { ...items[0], finding: { status: 'awaiting_review', root_cause: 'network' } }, items[1],
  ] } });
  expect(overview).toContain('href="/incidents/1#investigation"');
  expect(overview).toContain('href="/incidents/2"');
});

it('keeps the original time on a stale response and suppresses cached counts after access is revoked', () => {
  const data = { ...empty, stale: true, lastSuccessAt: Date.parse('2026-01-02T10:35:00Z') };
  const html = render({ data });
  expect(html).toContain('10:35');
  expect(html).toContain(home.retry);
  expect(html).not.toContain(home.coverage.empty);
  const probe = { data: sources, error: null };
  const ingest = { data: { configured: true }, error: null };
  expect(situation({ data, error: new ApiError(403, '') }, probe, ingest)).toMatchObject({ state: 'denied', active: undefined });
  expect(situation({ data: undefined, error: new Error() }, probe, ingest).state).toBe('failed');
  expect(situation({ data: empty, error: null }, { data: sources, error: new Error() }, ingest).state).toBe('partial');
});

it('accepts only exact home addresses and positive, safe selection IDs for the detail return link', () => {
  for (const path of ['/', '/?incident=1']) expect(isHomeOrigin(path)).toBe(true);
  for (const path of ['//example.org', '/?incident=0', '/?incident=1x', '/?incident=1&next=/admin', '/?incident=9999999999999999']) {
    expect(isHomeOrigin(path)).toBe(false);
  }
});

it('renders long-running incident windows as top accent bars instead of full-width markArea wash', () => {
  const base = Date.parse('2026-12-24T10:00:00Z');
  const series: [number, number | null][] = Array.from({ length: 11 }, (_, i) => [base + i * 60_000, 12 + i]);
  const fullSpan = partitionIncidentMarks(
    series,
    [{ id: 1, severity: 'P1', started_at: '2026-12-24T09:00:00Z', service: 'checkout', object: 'pod-1' }],
    'Incident',
  );
  expect(fullSpan.areas).toHaveLength(0);
  expect(fullSpan.faults).toEqual([{ id: 1, label: 'Incident P1', tone: 'bad', startRatio: 0, clippedLeft: true }]);
  expect(fullSpan.faultPoints).toHaveLength(0);

  const partial = partitionIncidentMarks(
    series,
    [
      { id: 2, severity: 'P2', started_at: '2026-12-24T10:02:00Z', service: 'pay', object: '' },
      { id: 3, severity: 'P3', started_at: '2026-12-24T10:08:00Z', service: 'cart', object: '' },
    ],
    'Incident',
  );
  // 80% span -> top accent bar + start point, no markArea tint.
  expect(partial.faults).toEqual([{ id: 2, label: 'Incident P2', tone: 'bad', startRatio: 0.2, clippedLeft: false }]);
  expect(partial.faultPoints).toHaveLength(1);
  expect(partial.faultPoints[0].index).toBe(2);
  // 20% span -> compact localized markArea.
  expect(partial.areas).toEqual([{ fromIndex: 8, toIndex: 10, label: 'Incident P3', tone: 'warn' }]);
});
