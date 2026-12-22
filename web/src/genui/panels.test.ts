import { describe, expect, it } from 'vitest';
import { fullCatalog } from './basicCatalog';
import { projectPanels, projectViews } from './panels';
import { prepareSurface } from './surface';
import { readSnapshot } from './evidence';
import { barRows } from './figures';
import { chartData } from '../app/genui/ChartView';
import type { UiArgs } from './format';

const bar = { component: 'Chart', id: 'root', kind: 'bar', title: 'CPU', items: [{ label: 'a', value: 0 }] };
const line = { component: 'Chart', id: 'root', kind: 'line', query: 'up' };
const step = (id: number, args: UiArgs, seq = id) => ({ id, seq, arguments: args });
const snapshot = {
  source: 'Prometheus', start: 1000, end: 4600, query: 'up',
  items: [{ labels: { host: 'a' }, points: [[1000000, 0], [4600000, 3]] }],
};
const query = (evidence = snapshot): UiArgs => ({
  components: [line], presentation: { version: 1, snapshots: { root: evidence } },
});

describe('reply panels', () => {
  it('uses execution order, keeps immutable replay idempotent and revises only explicit slots', () => {
    const args = { panel_id: 'cpu', components: [bar] };
    const old = step(7, args, 1);
    const updated = step(8, { ...args, components: [{ ...bar, title: 'Last' }] }, 3);
    const original = [updated, old, step(6, { ...args, panel_id: 'compare' }, 2), old];
    const panels = projectPanels(original, fullCatalog);
    expect(panels.map(p => p.id)).toEqual([8, 6]);
    expect(original[1].arguments.components[0].title).toBe('CPU');
  });

  it('retains views for the same named component but keeps new evidence and other slots separate', () => {
    const chart = (panel_id: string, id = 'cpu-1') => ({
      panel_id, components: [{ id: 'root', component: 'Column', children: [id] }, { ...bar, id }],
    });
    const first = projectPanels([step(1, chart('cpu'))], fullCatalog);
    const previous = projectViews(first, new Map());
    previous.byPanel.get(first[0].key)!.get('cpu-1')!.set('table', true);
    const revised = projectPanels([
      step(1, chart('cpu')), step(2, chart('other')), step(3, chart('cpu')),
      step(4, { panel_id: 'cpu', components: [{ ...bar, items: [] }] }),
    ], fullCatalog);
    const { byPanel, next } = projectViews(revised, previous.next);
    expect(revised[0]).toMatchObject({ key: first[0].key, id: 3 });
    expect(new Set(revised.map(p => p.key)).size).toBe(3);
    expect(byPanel.get(revised[0].key)?.get('cpu-1')?.get('table')).toBe(true);
    expect(byPanel.get(revised[1].key)?.get('cpu-1')?.size).toBe(0);
    const changed = projectPanels([step(5, chart('cpu', 'cpu-2'))], fullCatalog);
    expect(projectViews(changed, next).byPanel.get(first[0].key)?.get('cpu-2')?.size).toBe(0);
  });

  it('folds only identical standalone figures, including a transparent wrapper', () => {
    const wrapped = { components: [{ id: 'root', component: 'Row', children: ['plot'] }, { ...bar, id: 'plot' }] };
    const button = { components: [{ id: 'root', component: 'Button', child: 'plot', action: { event: { name: 'inspect' } } }, { ...bar, id: 'plot' }] };
    const panels = projectPanels([
      step(1, { components: [bar] }), step(2, wrapped), step(3, { components: [{ ...bar, title: 'Yesterday' }] }),
      step(4, button), step(5, button), step(6, { ...wrapped, data: { different: true } }),
    ], fullCatalog);
    expect(panels.map(p => p.id)).toEqual([1, 3, 4, 5, 6]);
  });

  it('keeps different windows, different values and unproven historical results separate', () => {
    const other = query({ ...snapshot, start: 900, end: 4500, items: [{ labels: { host: 'a' }, points: [[1000000, 0]] }] });
    const changed = query({ ...snapshot, items: [{ labels: { host: 'a' }, points: [[1000000, 0]] }] });
    const old = { components: [line] };
    const panels = projectPanels([query(), query(), other, changed, old, old].map((args, i) => step(i, args)), fullCatalog);
    expect(panels.map(p => p.id)).toEqual([0, 2, 3, 4, 5]);
  });
});

describe('historical surfaces', () => {
  it('keeps valid siblings once and ignores unreachable, unsafe or invalid definitions', () => {
    const components = [
      { id: 'root', component: 'Column', children: ['ok', 'bad', 'again', 'image', 'notDefined'] },
      { ...bar, id: 'ok' }, { ...line, id: 'bad', items: bar.items },
      { id: 'again', component: 'Row', children: ['ok', 'root'] },
      { id: 'image', component: 'Image', url: '//external.invalid' },
      { id: 'unused', component: 'Unknown' },
    ];
    const result = prepareSurface({ components }, fullCatalog)!;
    expect(result.partial).toBe(true);
    expect(result.args.components).toEqual([{ ...components[0], children: ['ok'] }, components[1]]);
  });

  it('does not run nested function calls or bind forbidden paths from old steps', () => {
    const button = { id: 'root', component: 'Button', child: 'label' };
    const label = { id: 'label', component: 'Text', text: 'Inspect' };
    for (const field of [{ '@call': 'openUrl' }, { '@path': '/__proto__/x' }]) {
      const action = { event: { name: 'inspect', context: { field } } };
      expect(prepareSurface({ components: [{ ...button, action }, label] }, fullCatalog)).toBeNull();
    }
  });

  it('bounds nested templates by actual expanded rows, with the root counting once', () => {
    const components = [
      { id: 'root', component: 'List', children: { componentId: 'group', path: '/groups///' } },
      { id: 'group', component: 'List', children: { componentId: 'row', path: 'rows' } },
      { id: 'row', component: 'Text', text: { '@path': 'label' } },
    ];
    const groups = [{ rows: Array(38).fill({}) }, { rows: Array(39).fill({}) }];
    expect(prepareSurface({ components, data: { groups } }, fullCatalog)?.partial).toBe(false);
    groups[1].rows.push({});
    expect(prepareSurface({ components, data: { groups } }, fullCatalog)).toBeNull();
  });
});

describe('metric evidence', () => {
  it('requires matching query, time unit, bounds and cardinality', () => {
    expect(readSnapshot(query(), line)?.items[0].points[0]).toEqual([1000000, 0]);
    expect(readSnapshot(query(), { ...line, query: 'other' })).toBeUndefined();
    expect(readSnapshot(query(), { ...line, range: '15m' })).toBeUndefined();
    const seconds = query({ ...snapshot, items: [{ labels: { host: 'a' }, points: [[1000, 1]] }] });
    expect(readSnapshot(seconds, line)).toBeUndefined();
    const many = query({ ...snapshot, items: [...snapshot.items, ...snapshot.items] });
    expect(readSnapshot(many, { ...line, kind: 'gauge' })).toBeUndefined();
  });

  it('uses one observation time for categorical readings and keeps genuine trend gaps', () => {
    const items = [{ labels: { host: 'a' }, points: [[1000000, 1], [4600000, 2]] },
      { labels: { host: 'b' }, points: [[1000000, 3]] }];
    const partial = query({ ...snapshot, items });
    expect(readSnapshot(partial, line)?.items).toHaveLength(2);
    expect(readSnapshot(partial, { ...line, legend: 'same' })).toBeUndefined();
    for (const kind of ['bar', 'stacked_bar', 'donut', 'pie']) {
      expect(readSnapshot(partial, { ...line, kind })).toBeUndefined();
    }
    expect(readSnapshot(partial, { ...line, component: 'BarList' })).toBeUndefined();
    expect(readSnapshot(query({ ...snapshot, items: items.slice(1) }), { ...line, kind: 'gauge' })).toBeUndefined();
  });

  it('avoids silently summing ambiguous categories or overlaying duplicate cells', () => {
    const item = { label: 'a', value: 1 };
    const point = { x: 1, y: 'a', value: 2 };
    for (const bad of [
      { ...bar, items: [item, { ...item, series: 'value' }] },
      { id: 'root', component: 'BarList', items: [item, item] },
      { id: 'root', component: 'Chart', kind: 'heatmap', points: [point, { ...point, x: '1' }] },
    ]) expect(prepareSurface({ components: [bad] }, fullCatalog)).toBeNull();
  });

  it('keeps all bars and ranks the complete input before taking top N', () => {
    const series = Array.from({ length: 9 }, (_, i) => ({ labels: { host: String(i) }, points: [[1000000, i === 8 ? 999 : i]] as [number, number][] }));
    for (const order of [series, [...series].reverse()]) {
      const bars = chartData({ kind: 'bar', query: 'up' }, order)?.categories;
      expect(bars).toHaveLength(9);
      expect(bars?.map(b => b.value)).toContain(999);
      expect(barRows({ query: 'up', limit: 1 }, order).map(b => b.value)).toEqual([999]);
    }
  });
});
