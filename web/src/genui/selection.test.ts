import { expect, it } from 'vitest';
import { createSelection } from '../../packages/ui/src/chartSelection';
import { chartAttachment, exceedsSelectionBudget, maxFollowups, pageAttachment, type PageSelectionRef } from './selection';

it('freezes subject, measurements and the time range at selection, supporting undo and clear', () => {
  let id = 'host-01';
  const store = createSelection(maxFollowups, () => ({ captured_ms: 42, subject: { kind: 'device', id, name: id } }));
  const samples = [{ at: 1000.25, value: 0, series: 'latency' }];
  store.select('chart', { key: 'span', label: 'Latency', detail: 'p95', axis: 'time', range: [1000, 2000], unit: 'ms', samples });
  samples[0].value = 50;
  id = 'host-02';
  store.select('chart', { key: 'second', label: 'Other', detail: 'p99' });
  store.undo();
  const { page } = pageAttachment('/hosts', store.snapshot()[0]);
  expect(page).toMatchObject({ scope: '/hosts', source: 'chart', captured_ms: 42, subject: { id: 'host-01' },
    samples: [{ at: 1000, value: 0, series: 'latency' }], from_ms: 1000, to_ms: 2000, unit: 'ms' });
  store.clear();
  store.undo();
  expect(store.snapshot()).toEqual([]);
});

it('keeps category keys distinct from time and rejects oversized batches without truncating', () => {
  const { page } = pageAttachment('assets', {
    source: 'rank', item: { key: 'range', axis: 'category', range: [1, 2], pointKeys: ['B', 'C'], label: 'Rank', detail: '2 items' },
  });
  expect(page.from_ms).toBeUndefined();
  expect(page.to_ms).toBeUndefined();
  expect(page.point_keys).toEqual(['B', 'C']);
  const ref: PageSelectionRef = { kind: 'page', page };
  expect(exceedsSelectionBudget([ref])).toBe(false);
  expect(exceedsSelectionBudget(Array(maxFollowups + 1).fill(ref))).toBe(true);
  expect(exceedsSelectionBudget([{ ...ref, page: { ...page, point_keys: Array(257).fill('k') } }])).toBe(true);
  expect(exceedsSelectionBudget(Array(4).fill({ ...ref, page: { ...page, detail: 'a'.repeat(13000) } }))).toBe(true);
});

it('pins report slices without trusting client samples or confusing a dated heatmap with a line', () => {
  const origin = { id: 12, version: 3, key: 'latency' };
  const item = { origin, key: 'any', label: 'P99', detail: 'one', samples: [{ series: 'latency', value: 999 }], range: [100, 200] as const };
  const ref = (field: 'rows' | 'marks' | 'series') => chartAttachment('test', {
    source: 'plot', item: { ...item, slice: { field, rows: [7] } },
  });
  expect(ref('series')).toMatchObject({ report: origin, rows: [7], from_ms: 100, to_ms: 200 });
  for (const field of ['rows', 'marks'] as const) {
    expect(ref(field)).toMatchObject({ report: origin, field, rows: [7] });
    expect(ref(field)).not.toHaveProperty('from_ms');
    expect(ref(field)).not.toHaveProperty('samples');
    expect(ref(field)).not.toHaveProperty('page');
  }
});
