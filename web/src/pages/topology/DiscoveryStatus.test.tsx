import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import { i18n } from '../../i18n';
import topology from '../../locales/en/topology.json';
import { TooltipProvider } from '../../ui';
import type { Discovery } from './api';
import { DiscoveryStatus, DiscoverySummary } from './DiscoveryStatus';

vi.mock('../../i18n', async () => {
  const instance = (await import('i18next')).createInstance();
  return { default: instance, i18n: instance };
});

it('distinguishes deferred Edge sampling and incomplete inventory from device outages and complete reads', async () => {
  await i18n.init({ lng: 'en', resources: { en: { topology } } });
  const now = '2026-12-01T04:09:00Z';
  const before = '2026-12-01T04:00:00Z';
  const run = { scope: '1', label: 'east', started_at: now, finished_at: now, nodes: 4, edges: 2, notes: [] };
  const discovery: Discovery = {
    now, running: false,
    sources: [
      { source: 'edge', interval_seconds: 120, runs: [{ ...run, ok: false, error: { code: 'edge_not_scheduled', detail: '' } }],
        quality: { status: 'partial', backlog: 1, not_scheduled: 1, timed_out: 0, never_succeeded: 0,
          oldest_success_at: before, oldest_unsuccessful_at: before, worst_sample_age_seconds: 540 } },
      { source: 'kube', interval_seconds: 120, runs: [{
        ...run, ok: true, error: null, collection_state: 'partial',
        resources: { deployments: { state: 'partial' }, pods: { state: 'complete' } },
      }] },
    ],
  };
  for (const View of [DiscoveryStatus, DiscoverySummary]) {
    const html = renderToStaticMarkup(<I18nextProvider i18n={i18n}><TooltipProvider>
      <View discovery={discovery} timezone="UTC" />
    </TooltipProvider></I18nextProvider>);
    expect(html).toContain(topology.discovery.coverage.partial);
    expect(html).toContain('deployments');
    expect(html).not.toContain('pods');
    expect(html).toContain('Unscheduled 1');
    expect(html).toContain('9 min');
    expect(html).not.toMatch(/failed|offline|successful/i);
  }
});
