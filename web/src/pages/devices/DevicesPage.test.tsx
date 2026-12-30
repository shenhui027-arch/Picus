import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter, Route, Routes } from 'react-router';
import { expect, it, vi } from 'vitest';
import common from '../../locales/en/common.json';
import devices from '../../locales/en/devices.json';
import telemetry from '../../locales/en/telemetry.json';
import topology from '../../locales/en/topology.json';
import ui from '../../locales/en/ui.json';
import { TooltipProvider } from '../../ui';
import type { Device, HostContainers, MiddlewareInstance } from './api';
import { ContainersPanel } from './ContainersPanel';
import { DevicesPage } from './DevicesPage';
import { formatAt } from './format';
import { ResourceSnapshot } from './HostMetrics';
import { hostSummary, InterfacesSection, UsageSection } from './HostSections';

vi.mock('../../i18n', async () => {
  const i18n = (await import('i18next')).createInstance();
  await i18n.init({ lng: 'en', resources: { en: { topology: (await import('../../locales/en/topology.json')).default } } });
  return { default: i18n, i18n };
});

const now = '2026-11-25T00:00:00Z';
const host: Device = {
  id: 27, name: 'hadoop102', edge_runtime: 'host', edge_version: '0.1.1',
  status: 'online', health: 'unknown', metrics_status: 'missing', warning_codes: [], primary_ip: '',
  enrolled_at: now, last_seen_at: null, metrics: null, edge_runtimes: ['host'], agents: [], machine_conflict: false,
  facts: {
    hostname: 'hadoop102', os: 'linux', platform: '', platform_version: '',
    kernel_version: '', arch: '', cpu_model: '', cpu_cores: 0, memory_bytes: 0,
    boot_time: '', disks: null, interfaces: null,
  },
};

async function renderList(url: string, client: QueryClient) {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', fallbackLng: false, resources: { en: { common, devices, topology, ui } } });
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={[url]}>
          <TooltipProvider>
            <Routes><Route path="/devices/*" element={<DevicesPage />} /></Routes>
          </TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

function renderHosts(items: Device[], search = '') {
  const client = new QueryClient();
  client.setQueryData(['devices'], { items, total: items.length, now });
  return renderList(`/devices${search}`, client);
}

it('shows the correct ID and Edge runtime in each row for hosts with the same name', async () => {
  const k8s: Device = { ...host, id: 42, edge_runtime: 'k8s', edge_version: '0.1.2' };
  const html = await renderHosts([host, k8s]);
  const body = html.match(/<tbody\b[^>]*>([\s\S]*?)<\/tbody>/)?.[1] ?? '';
  const names = [...body.matchAll(/<tr\b[^>]*>\s*<td\b[^>]*>([\s\S]*?)<\/td>/g)]
    .map(([, cell]) => cell.replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ').trim());
  expect(names).toEqual(['hadoop102 #27 Host Edge 0.1.1', 'hadoop102 #42 Kubernetes Edge 0.1.2']);
});

it('counts matches across pages and applies the abnormal filter inside the search result', async () => {
  const nodes = Array.from({ length: 51 }, (_, index): Device => ({
    ...host, id: index + 1, name: `node-${index + 1}`, health: 'offline', status: 'offline',
  }));
  const healthy: Device = {
    ...host, name: 'NODE-online', id: 52, health: 'ok', metrics_status: 'fresh', last_seen_at: now,
    metrics: { at: now, cpu_percent: 10, memory_percent: 30, disk_percent: 50, disk_mountpoint: '/' },
  };
  const items = [...nodes, healthy, { ...nodes[0], name: 'other', id: 53 }];
  const last = await renderHosts(items, '?q=NODE&health=abnormal&page=2');
  expect(last.match(/data-asset-row="\d+"/g)).toEqual(['data-asset-row="51"']);
  expect(last).toContain('Matches 51');
  expect(last).toContain(devices.filters.onlyAbnormal.replace('{{count}}', '51'));
  expect(last).toContain('>53</span>');
  const first = await renderHosts(items, '?q=node&health=abnormal');
  expect(first.match(/data-asset-row=/g)).toHaveLength(50);
  const exact = await renderHosts(items, '?q=%235');
  expect(exact.match(/data-asset-row="\d+"/g)).toEqual(['data-asset-row="5"']);
});

it('keeps an offline sample out of current usage and distinguishes waiting, absent readings and real zero', async () => {
  const metrics = { at: '2026-11-24T23:00:00Z', cpu_percent: 97, memory_percent: 0, disk_percent: null, disk_mountpoint: '' };
  const offline: Device = { ...host, status: 'offline', health: 'offline', metrics_status: 'stale', last_seen_at: '2026-11-24T23:30:00Z', metrics };
  const waiting: Device = { ...offline, id: 28, last_seen_at: null, metrics_status: 'missing', metrics: null };
  const warning: Device = { ...host, id: 29, health: 'warn', metrics_status: 'fresh', warning_codes: ['cpu'], last_seen_at: now, metrics: { ...metrics, at: now, cpu_percent: 90.126789 } };
  const html = await renderHosts([offline, waiting, warning, { ...host, id: 30, last_seen_at: now }]);
  expect(html).toContain(devices.status.offline);
  expect(html).toContain(devices.status.awaiting);
  expect(html).toContain(devices.status.warning);
  expect(html).toContain(devices.detail.noMetrics);
  expect(html).toContain('Last sample');
  expect(html).not.toContain('97.00%');
  expect(html).toContain('>90.13%</span>');
  expect(html).toContain('>0.00%</span>');
  expect(html).toContain(devices.values.noData);
});

it('keeps online hosts with missing, stale and partial samples visible without reporting healthy or offline', async () => {
  const missing = { ...host, last_seen_at: now };
  const stale: Device = {
    ...missing, id: 28, metrics_status: 'stale',
    metrics: { at: '2026-11-24T23:00:00Z', cpu_percent: 99, memory_percent: 87, disk_percent: 56, disk_mountpoint: '/' },
  };
  const partial: Device = {
    ...missing, id: 29, metrics_status: 'fresh',
    metrics: { at: now, cpu_percent: 13, memory_percent: null, disk_percent: null, disk_mountpoint: '' },
  };
  const html = await renderHosts([missing, stale, partial], '?health=abnormal');
  expect(html.match(/data-asset-row=/g)).toHaveLength(3);
  expect(html).toContain('3 / 3 online');
  for (const text of [devices.status.online, devices.status.healthUnknown, devices.status.metricsMissing,
    devices.status.metricsStale, devices.status.metricsPartial]) expect(html).toContain(text);
  expect(html).not.toContain(devices.status.offline);
  expect(html).not.toContain(devices.status.healthy);
  expect(html).toContain('>13.00%</span>');
  expect(html).toContain('>13.00%</b>');
  expect(html).not.toMatch(/(?:99|87|56|0)\.00%/);
});

it('keeps the global middleware count during a search and presents unknown listening state separately from stale discovery', async () => {
  const item: MiddlewareInstance = {
    id: 12, kind: 'middleware', name: 'cache-a', subtype: 'redis', status: 'unknown', stale: true, reason: null,
    host: null, address: '', protocol: '', port: 0, process: '', dependents: null, liveness: 'unknown',
    liveness_reason: 'no_host', sources: null, last_seen_at: null, environment: '', peer_endpoints: null, joined: null,
  };
  const client = new QueryClient();
  const key = ['assets', 'middleware', 'list', 'cache', 1];
  client.setQueryData(key, { now, items: [item], total: 1, middleware_total: 65 });
  const html = await renderList('/devices/middleware?q=cache', client);
  expect(html).toContain('>65</span>');
  expect(html).toContain('Matches 1');
  expect(html).toContain('href="/devices/middleware/12"');
  expect(html).toContain(devices.middleware.liveness.unknown);
  expect(html).toContain(devices.middleware.stale);
  expect(html).toContain(devices.middleware.unknownPort);
  expect(html).toContain(devices.middleware.noTraces);
  expect(html).not.toContain(devices.middleware.manual);
  client.setQueryData(key, { now, items: [], total: 0, middleware_total: 65 });
  const none = await renderList('/devices/middleware?q=cache', client);
  expect(none).toContain(devices.middleware.noMatch);
  expect(none).not.toContain(devices.middleware.empty);
  client.setQueryData(['assets', 'middleware', 'list', 'cache', 2], { now, items: [], total: 1, middleware_total: 65 });
  expect(await renderList('/devices/middleware?q=cache&page=2', client)).toContain(devices.middleware.pastEnd);
});

it('distinguishes missing metrics from a disconnected host and keeps the two report times separate', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { devices } } });
  const render = (device: Device) => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}><UsageSection device={device} timezone="UTC" /></I18nextProvider>,
  );
  const online = render({ ...host, last_seen_at: now });
  expect(online).toContain(devices.detail.noMetrics);
  expect(online).not.toContain(devices.status.waiting);
  const offline = render({
    ...host, status: 'offline', health: 'offline', metrics_status: 'stale', last_seen_at: '2026-11-25T13:21:54Z',
    metrics: { at: '2026-11-25T12:13:49Z', cpu_percent: 97, memory_percent: 0, disk_percent: null, disk_mountpoint: '' },
  });
  expect(offline).toContain(devices.detail.offline);
  expect([...offline.matchAll(/<dd>(.*?)<\/dd>/g)].map(match => match[1])).toEqual([
    formatAt('2026-11-25T13:21:54Z', 'UTC'), formatAt('2026-11-25T12:13:49Z', 'UTC'),
  ]);
  expect(offline).not.toContain('97.00%');
});

it('counts recorded container states beyond the preview and marks retained rows as historical', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { devices } } });
  const client = new QueryClient();
  const items = Array.from({ length: 14 }, (_, id) => ({
    id, container_id: String(id), name: `worker-${id}`, image: '', runtime: 'docker',
    state: id < 12 ? 'running' : id === 12 ? 'exited' : 'paused',
    started_at: null, ports: id === 1 ? [] : null, pod: '', namespace: '',
  }));
  const render = (state: HostContainers['state'], stale: boolean) => {
    client.setQueryData<HostContainers>(['devices', 27, 'containers'], {
      state, stale, items, total: items.length, observed_at: null, dropped: 2, reason: '', detail: '',
    });
    return renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <TooltipProvider><ContainersPanel deviceId={27} timezone="UTC" /></TooltipProvider>
        </QueryClientProvider>
      </I18nextProvider>,
    );
  };
  const current = render('collected', false);
  expect(current).toContain(i18n.t('devices:containers.running', { count: 12 }));
  expect(current).toContain(i18n.t('devices:containers.exited', { count: 1 }));
  expect(current).toContain(i18n.t('devices:containers.other', { count: 1 }));
  expect(current).not.toContain('worker-13');
  expect(current).toContain(devices.containers.portsUnknown);
  expect(current).toContain(devices.containers.noPorts);
  for (const history of [render('unknown', false), render('collected', true)]) {
    expect(history).toContain(i18n.t('devices:containers.history', { count: 14 }));
    expect(history).toContain(i18n.t('devices:containers.wasRunning', { count: 12 }));
    expect(history).not.toContain(devices.containers.unknown);
  }
});

it('keeps host snapshots separate from historical readings and matches the exact mount point', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { common, devices, telemetry } } });
  const client = new QueryClient();
  const device: Device = { ...host, health: 'ok', metrics_status: 'fresh', metrics: { at: now, cpu_percent: 10, memory_percent: 0, disk_percent: 40, disk_mountpoint: '/data' } };
  const render = (state: 'bound' | 'ambiguous') => {
    client.setQueryData(['telemetry', 'capabilities'], {
      objects: [{ object: 'host', status: 'available' }],
      hosts: [{ device_id: 27, state, schema: 'node_exporter', label: 'instance', value: 'hadoop102' }],
    });
    return renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <MemoryRouter><TooltipProvider>
            <ResourceSnapshot device={device} now={now} picker={null} range={{ start: 100, end: 200 }} />
          </TooltipProvider></MemoryRouter>
        </QueryClientProvider>
      </I18nextProvider>,
    );
  };
  client.setQueryData(['telemetry', 'metrics', 'panels', 'host', 'node_exporter'], {
    items: [{ id: 'disk_usage', query: 'disk{$sel}', title: 'Disk', unit: 'percent' }],
  });
  client.setQueryData(['telemetry', 'metrics', 'range', 'disk{instance="hadoop102"}', 100, 200], {
    step: 50, items: [
      { labels: { mountpoint: '/' }, points: [[100_000, 91]] },
      { labels: { mountpoint: '/data' }, points: [[100_000, 78], [200_000, 25]] },
    ],
  });
  const html = render('bound');
  expect(html).toContain('40.00%');
  expect(html).toContain('25.00%');
  expect(html).not.toContain('91.00%');
  expect(html).toContain(devices.history.gap);
  const ambiguous = render('ambiguous');
  expect(ambiguous).toContain(devices.metrics.unshown.ambiguous);
  expect(ambiguous).not.toContain('25.00%');
});

it('folds virtual network interfaces by default and keeps host overview and summary strings separate', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', fallbackLng: false, resources: { en: { common, devices, topology, ui } } });
  const withNics: Device = {
    ...host,
    primary_ip: '192.168.10.101',
    facts: {
      ...host.facts,
      cpu_cores: 4,
      memory_bytes: 8 * 1024 * 1024 * 1024,
      interfaces: [
        { name: 'docker0', mac: '02:42:4d:da:18:66', addrs: ['172.17.0.1/16'], up: true },
        { name: 'br-5d2b1119c61c', mac: '02:42:2d:10:67:5a', addrs: ['172.21.0.1/16'], up: true },
        { name: 'veth123', mac: 'ea:66:c5:a0:33:8d', addrs: ['fe80::e866/64'], up: true },
        { name: 'ens33', mac: '00:0c:29:03:62:b6', addrs: ['192.168.10.101/24'], up: true },
      ],
    },
  };
  const nicHtml = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <InterfacesSection device={withNics} />
    </I18nextProvider>,
  );
  expect(nicHtml).toContain('ens33');
  expect(nicHtml).toContain('>4</span>');
  expect(nicHtml).toContain('Show 3 virtual interfaces');
  expect(nicHtml).not.toContain('veth123');
  expect(nicHtml).not.toContain('docker0');

  const pageHtml = await renderHosts([withNics]);
  expect(pageHtml).toContain('1 / 1 online');
  expect(pageHtml).not.toContain('overview.hostsOnline');
  expect(hostSummary(withNics, i18n.getFixedT('en', 'devices'))).toContain('4 cores');
});
