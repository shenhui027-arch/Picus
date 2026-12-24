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
import type { HomeIncidents } from './api';
import { partitionIncidentMarks } from './Dashboard';
import { HomePage } from './HomePage';
import { situation } from './situation';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));
vi.mock('../telemetry/Traffic', () => ({
  useTraffic: () => ({ rps: null, errorRate: null, p99: null }),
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

function render({ admin = false, configured = true, missing = '', data = empty, path = '/?view=watch' } = {}) {
  const client = new QueryClient();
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
