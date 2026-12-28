import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import { navCountsKey, type NavCountEntry } from '../../app/navApi';
import common from '../../locales/en/common.json';
import devices from '../../locales/en/devices.json';
import home from '../../locales/en/home.json';
import { TooltipProvider } from '../../ui';
import { serviceEntriesQuery } from '../devices/api';
import { identityKey, servicePageQuery } from '../telemetry/servicesApi';
import type { HomeIncidents } from '../home/api';
import type { Run } from '../inspections/api';
import { inspectionRunTone } from './AutomationDashboard';
import { GroupOverviewPage } from './GroupOverviewPage';
import { observeServiceFilters } from './ObserveDashboard';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));

const i18n = createInstance();
await i18n.init({ lng: 'en', defaultNS: 'common', resources: { en: { common, devices, home } } });

function render(
  group: 'observe' | 'assets' | 'automation',
  items: Record<string, NavCountEntry>,
  role = 'viewer',
  seed?: (client: QueryClient) => void,
) {
  const client = new QueryClient();
  client.setQueryData(['me'], { role });
  client.setQueryData(['system-info'], { site: { timezone: 'UTC' } });
  client.setQueryData(navCountsKey, { items });
  seed?.(client);
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <TooltipProvider><GroupOverviewPage group={group} /></TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

it('keeps setup and privileged navigation scoped to the active role', () => {
  const explore = { state: 'absent' } as const;
  expect(render('observe', { explore })).toContain('href="/explore"');
  expect(render('observe', { explore }, 'admin')).toContain('href="/settings/datasources"');
  expect(render('assets', {})).not.toContain('href="/terminal"');
  expect(render('assets', {}, 'operator')).toContain('href="/terminal"');
  expect(render('automation', {}, 'operator')).not.toContain('href="/mcp"');
  expect(render('automation', {}, 'admin')).toContain('href="/mcp"');
});

it('keeps a failed incident read distinct from an empty list and offers a way out', () => {
  const failed = render('observe', {}, 'viewer', client => client.setQueryData(['home', 'incidents'], { state: 'error' }));
  expect(failed).toContain('role="alert"');
  expect(failed).toContain('href="/incidents"');
  const empty = render('observe', {}, 'viewer', client => client.setQueryData(['home', 'incidents'], { state: 'ok', items: [], total: 0 }));
  expect(empty).not.toContain('role="alert"');
  expect(empty).toContain('role="status"');
});

it('uses server severity counts while limiting the incident preview to four drilldowns', () => {
  const items: HomeIncidents['items'] = [1, 2, 3, 4, 5].map(id => ({
    group_key: '', group_id: id, description: '', status: 'firing', assignee_name: '', alert_count: 1,
    last_seen_at: '2026-01-02T10:05:00Z', resolved_at: null, closed_at: null, rule: '', object_kind: '', object: '', finding: null,
    id, severity: 'P1', title: 'Service ' + id, service: 'checkout', started_at: '2026-01-02T10:00:00Z',
    labels: {}, firing_count: 1, assignee: '',
  }));
  const html = render('observe', {}, 'viewer', client => client.setQueryData(['home', 'incidents'], {
    state: 'ok', items, total: 13, by_severity: { P1: 13 },
  }));
  expect(html.replace(/<[^>]+>/g, ' ')).toMatch(/P1\s+13\b/);
  expect(html.match(/href="\/incidents\/\d+"/g)).toHaveLength(4);
  expect(html).toContain(i18n.t('overview.dashboard.listTruncated', { shown: 4, total: 13 }));
});

it('retains asset navigation when a previously counted host is absent from the inventory', () => {
  const devicesEntry = { state: 'ok', counts: { hosts: 1, total: 1 } } as const;
  const html = render('assets', { devices: devicesEntry }, 'viewer', client => client.setQueryData(['devices'], { items: [], total: 0 }));
  expect(html).toContain('role="status"');
  expect(html).toContain('href="/assets"');
  expect(html).toContain('href="/devices/middleware"');
  expect(html).toContain('href="/kube"');
  expect(html.match(/href="\/devices"/g)).toHaveLength(3);
});

it('counts live connections separately from health and averages only fresh host readings', () => {
  const entry = { state: 'ok', counts: { hosts: 3, total: 3 } } as const;
  const now = '2026-11-25T00:00:00Z';
  const base = { status: 'online', health: 'unknown', last_seen_at: now, facts: {}, warning_codes: [] };
  const items = [
    { ...base, id: 1, name: 'sample-expired', metrics_status: 'stale', metrics: { at: '2026-11-24T22:00:00Z', cpu_percent: 99 } },
    { ...base, id: 2, name: 'edge-disconnected', status: 'offline', health: 'offline', metrics_status: 'missing', metrics: null },
    { ...base, id: 3, name: 'high-cpu', health: 'warn', metrics_status: 'fresh', warning_codes: ['cpu'],
      metrics: { at: now, cpu_percent: 90, memory_percent: null, disk_percent: 0 } },
  ];
  const html = render('assets', { devices: entry }, 'viewer', client => client.setQueryData(['devices'], { items, total: 3, now }));
  expect(html).toContain(i18n.t('overview.dashboard.hostsSummaryPartial', { online: 2, total: 3, abnormal: 3 }));
  expect(html).toContain(i18n.t('overview.dashboard.avgUsage', { cpu: '90.00%', mem: '—', disk: '0.00%' }));
  expect(html).toContain(devices.status.metricsStale);
  expect(html).not.toContain('99.00%');
  expect(html.indexOf('high-cpu')).toBeLessThan(html.indexOf('edge-disconnected'));
  expect(html.indexOf('edge-disconnected')).toBeLessThan(html.indexOf('sample-expired'));
});

it('does not report an inspection without samples as healthy', () => {
  const run: Run = {
    id: 1, task_id: 2, trigger: 'schedule', triggered_by: '', status: 'done',
    created_at: '2026-01-01T00:00:00Z', started_at: null, finished_at: null,
    counts: { pass: 0, fail: 0, warn: 0, nodata: 1 },
  };
  expect(inspectionRunTone(run)).toBe('neutral');
  expect(inspectionRunTone({ ...run, counts: { ...run.counts, fail: 1 } })).toBe('bad');
});

it('ranks all services before resolving the visible links, including a low-traffic failure outside the first 30', () => {
  const end = 1790003580;
  const clock = vi.spyOn(Date, 'now').mockReturnValue(end * 1000);
  try {
    const items = Array.from({ length: 31 }, (_, index) => ({
      name: `api-${index}`, namespace: 'shop', environment: 'prod', status: 'degraded',
      error_rate: index === 30 ? 0.99 : 0.01, rps: 31 - index, p99_seconds: null, trend: [],
    }));
    const visible = [items[30], ...items.slice(0, 29)];
    const html = render('observe', { services: { state: 'ok', counts: { total: 31 } } }, 'viewer', client => {
      client.setQueryData(servicePageQuery({ start: end - 3600, end }, observeServiceFilters).queryKey, { items, total: items.length, warnings: [] });
      client.setQueryData(serviceEntriesQuery(visible.map(identityKey)).queryKey, { items: [{ ...items[30], id: 701 }] });
    });
    expect(html).toContain('href="/services/701"');
    expect(html).toContain('href="/services?q=api-0&amp;namespace=shop&amp;status=abnormal"');
    expect(html.indexOf('api-30')).toBeLessThan(html.indexOf('api-0'));
    expect(html).not.toContain('api-29');
  } finally {
    clock.mockRestore();
  }
});
