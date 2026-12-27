import { expect, it } from 'vitest';
import type { CatalogEntry } from '../../../lib/catalog';
import type { Coverage } from '../metricsApi';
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
  const catalog = { items: [span, container, otel, node], pending: false, error: null };
  const data: Coverage = {
    hosts: [],
    objects: [
      { object: 'container', status: 'available', series: [{ name: 'cpu', schema: container.key, present: true }] },
      { object: 'host', status: 'available', series: [{ name: 'cpu', schema: otel.key, present: true }] },
    ],
  };
  const probe = { data, isPending: false };

  for (const items of [catalog.items, [...catalog.items].reverse()]) {
    for (let n = 1; n < items.length; n++) {
      expect(dialectNavigation({ items: items.slice(0, n), pending: true, error: null }, probe, '').defaultKey).toBeUndefined();
    }
    const view = dialectNavigation({ ...catalog, items }, probe, '');
    expect(view.groups.map(group => group.rows.map(row => row.entry.key))).toEqual([[node.key, otel.key], [container.key]]);
    expect(view.defaultKey).toBe(otel.key);
  }
  expect(dialectNavigation({ ...catalog, items: [span] }, probe, '').defaultKey).toBeUndefined();
  expect(dialectNavigation({ ...catalog, items: [container], error: new Error('detail') }, probe, '').defaultKey).toBeUndefined();
  expect(dialectNavigation(catalog, { isPending: true }, '').defaultKey).toBeUndefined();
  expect(dialectNavigation(catalog, { isPending: false }, '').defaultKey).toBe(node.key);
  for (const chosen of [container, span]) {
    const view = dialectNavigation(catalog, probe, chosen.key);
    expect(view.current).toBe(chosen);
    expect(view.defaultKey).toBeUndefined();
  }
});
