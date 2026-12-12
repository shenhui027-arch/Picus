import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter, Route, Routes } from 'react-router';
import { expect, it, vi } from 'vitest';
import common from '../../locales/en/common.json';
import devices from '../../locales/en/devices.json';
import { TooltipProvider } from '../../ui';
import type { Device, HostContainers } from './api';
import { ContainersPanel } from './ContainersPanel';
import { DevicesPage } from './DevicesPage';
import { formatAt } from './format';
import { UsageSection } from './HostSections';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));

const now = '2026-11-25T00:00:00Z';
const host: Device = {
  id: 27, name: 'hadoop102', edge_runtime: 'host', edge_version: '0.1.1',
  status: 'online', health: 'ok', warning_codes: [], primary_ip: '',
  enrolled_at: now, last_seen_at: null, metrics: null, edge_runtimes: ['host'], agents: [], machine_conflict: false,
  facts: {
    hostname: 'hadoop102', os: 'linux', platform: '', platform_version: '',
    kernel_version: '', arch: '', cpu_model: '', cpu_cores: 0, memory_bytes: 0,
    boot_time: '', disks: null, interfaces: null,
  },
};

it('shows the correct ID and Edge runtime in each row for hosts with the same name', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', fallbackLng: false, resources: { en: { common, devices } } });
  const client = new QueryClient();
  const k8s: Device = { ...host, id: 42, edge_runtime: 'k8s', edge_version: '0.1.2' };
  client.setQueryData(['devices'], { items: [host, k8s], total: 2, now });

  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={['/devices']}>
          <Routes><Route path="/devices/*" element={<DevicesPage />} /></Routes>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  const body = html.match(/<tbody\b[^>]*>([\s\S]*?)<\/tbody>/)?.[1] ?? '';
  const names = [...body.matchAll(/<tr\b[^>]*>\s*<td\b[^>]*>([\s\S]*?)<\/td>/g)]
    .map(([, cell]) => cell.replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ').trim());
  expect(names).toEqual(['hadoop102 #27 Host Edge 0.1.1', 'hadoop102 #42 Kubernetes Edge 0.1.2']);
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
    ...host, status: 'offline', health: 'offline', last_seen_at: '2026-11-25T13:21:54Z',
    metrics: { at: '2026-11-25T12:13:49Z', cpu_percent: 97, memory_percent: 0, disk_percent: null, disk_mountpoint: '' },
  });
  expect(offline).toContain(devices.detail.offline);
  expect([...offline.matchAll(/<dd>(.*?)<\/dd>/g)].map(match => match[1])).toEqual([
    formatAt('2026-11-25T13:21:54Z', 'UTC'), formatAt('2026-11-25T12:13:49Z', 'UTC'),
  ]);
  expect(offline).not.toContain('97%');
});

it('counts recorded container states beyond the preview and marks retained rows as historical', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { devices } } });
  const client = new QueryClient();
  const items = Array.from({ length: 14 }, (_, id) => ({
    id, container_id: String(id), name: `worker-${id}`, image: '', runtime: 'docker',
    state: id < 12 ? 'running' : id === 12 ? 'exited' : 'paused',
    started_at: null, ports: null, pod: '', namespace: '',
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
  for (const history of [render('unknown', false), render('collected', true)]) {
    expect(history).toContain(i18n.t('devices:containers.history', { count: 14 }));
    expect(history).toContain(i18n.t('devices:containers.wasRunning', { count: 12 }));
    expect(history).not.toContain(devices.containers.unknown);
  }
});
