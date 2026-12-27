import { onlineManager, QueryClient, QueryObserver } from '@tanstack/react-query';
import { expect, it } from 'vitest';
import type { CatalogEntry } from '../../../lib/catalog';
import { coverageQuery, type Coverage } from '../metricsApi';
import { dialectNavigation, type Dialect } from './api';

// The catalog also returns span dialects, outside the objects that have metric panels.
function entry(key: string, object: Dialect['object'] | 'span', priority = 10): CatalogEntry<Dialect> {
  return {
    key, source: 'builtin', layers: { builtin: null, file: [], ui: null },
    effective: { dialect: key, display: key, object: object as Dialect['object'], priority, series: [] },
    effective_yaml: '', ui_value: null, below_value: null, version: 1, apply_mode: 'hot',
  };
}

it('waits for the complete catalog and probe before choosing the first detected navigation row', () => {
  const span = entry('tempo_spanmetrics', 'span');
  const container = entry('cadvisor', 'container');
  const otel = entry('otel_hostmetrics', 'host', 20);
  const node = entry('node_exporter', 'host');
  const catalog = { items: [span, container, otel, node], pending: false, refreshing: false, error: null };
  const data: Coverage = {
    hosts: [],
    objects: [
      { object: 'container', status: 'available', series: [{ name: 'cpu', schema: container.key, present: true }] },
      { object: 'host', status: 'available', series: [{ name: 'cpu', schema: otel.key, present: true }] },
    ],
  };
  const probe = { data, status: 'success', fetchStatus: 'idle', isStale: false } as const;

  for (const items of [catalog.items, [...catalog.items].reverse()]) {
    for (let n = 1; n < items.length; n++) {
      expect(dialectNavigation({ ...catalog, items: items.slice(0, n), pending: true }, probe, '').defaultKey).toBeUndefined();
    }
    const view = dialectNavigation({ ...catalog, items }, probe, '');
    expect(view.groups.map(group => group.rows.map(row => row.entry.key))).toEqual([[node.key, otel.key], [container.key]]);
    expect(view.defaultKey).toBe(otel.key);
  }
  expect(dialectNavigation({ ...catalog, items: [span] }, probe, '').defaultKey).toBeUndefined();
  expect(dialectNavigation({ ...catalog, items: [container], error: new Error('detail') }, probe, '').defaultKey).toBeUndefined();
  expect(dialectNavigation({ ...catalog, refreshing: true }, probe, '').defaultKey).toBeUndefined();
  expect(dialectNavigation(catalog, { ...probe, status: 'pending', data: undefined }, '').defaultKey).toBeUndefined();
  expect(dialectNavigation(catalog, { ...probe, status: 'error', data: undefined }, '').defaultKey).toBeUndefined();
  expect(dialectNavigation(catalog, { ...probe, data: { ...data, error_code: 'failed' } }, '').defaultKey).toBeUndefined();
  const absent: Coverage = { hosts: [], objects: [{ object: 'host', status: 'absent' }, { object: 'container', status: 'absent' }] };
  expect(dialectNavigation(catalog, { ...probe, data: absent }, '').defaultKey).toBe(node.key);
  expect(dialectNavigation(catalog, { ...probe, data: { hosts: [], objects: [{ object: 'host', status: 'failed' }] } }, '').defaultKey).toBeUndefined();
  for (const chosen of [container, span]) {
    const view = dialectNavigation(catalog, probe, chosen.key);
    expect(view.current).toBe(chosen);
    expect(view.defaultKey).toBeUndefined();
  }
});

it('keeps cached rows browsable without pinning a stale, failed or paused probe on re-entry', async () => {
  const old = entry('old', 'host');
  const latest = entry('latest', 'host', 20);
  const catalog = { items: [old, latest], pending: false, refreshing: false, error: null };
  const detected = (schema: string): Coverage => ({
    hosts: [], objects: [{ object: 'host', status: 'available', series: [{ name: 'cpu', schema, present: true }] }],
  });

  for (const scenario of ['fresh', 'refetch', 'failure', 'offline']) {
    const client = new QueryClient();
    const online = onlineManager.isOnline();
    client.setQueryData(coverageQuery.queryKey, detected(old.key), {
      updatedAt: Date.now() - (scenario === 'fresh' ? 0 : coverageQuery.staleTime + 1000),
    });
    onlineManager.setOnline(scenario !== 'offline');
    const observer = new QueryObserver(client, {
      ...coverageQuery,
      queryFn: async () => {
        if (scenario === 'failure') throw new Error('probe failed');
        return detected(latest.key);
      },
    });
    const unsubscribe = observer.subscribe(() => {});
    const view = (selected = '') => dialectNavigation(catalog, observer.getCurrentResult(), selected);
    try {
      expect(view().groups[0].rows[0].state).toBe('detected');
      expect(observer.getCurrentResult().fetchStatus).toBe(scenario === 'offline' ? 'paused' : scenario === 'fresh' ? 'idle' : 'fetching');
      expect(view().defaultKey).toBe(scenario === 'fresh' ? old.key : undefined);
      expect(view(latest.key).current).toBe(latest);
      if (scenario === 'fresh' || scenario === 'offline') continue;
      await observer.refetch({ cancelRefetch: false });
      expect(observer.getCurrentResult().status).toBe(scenario === 'failure' ? 'error' : 'success');
      expect(view().defaultKey).toBe(scenario === 'failure' ? undefined : latest.key);
      expect(view(old.key).current).toBe(old);
      expect(view(old.key).defaultKey).toBeUndefined();
    } finally {
      unsubscribe();
      client.clear();
      onlineManager.setOnline(online);
    }
  }
});
