import { readFileSync } from 'node:fs';
import { createInstance } from 'i18next';
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it } from 'vitest';
import { fullCatalog } from './basicCatalog';
import { LayoutContext } from './context';
import { SourceNote } from './evidence';
import { Sparkline } from './figures';
import type { Json, UiArgs } from './format';
import { ReadingFlow } from './layout';
import { projectPanels, revisedSelections } from './panels';
import { groupReadings, readPanel } from './reading';
import { StatView } from './ScalarViews';
import { replyUpdates } from './ShownUi';
import { SourceContext } from './source';
import { rendererSurface } from './surface';

const fixture = JSON.parse(readFileSync(new URL('../../../server/internal/assistant/testdata/reading.json', import.meta.url), 'utf8'));
const saved = fixture.display as UiArgs;
const step = (id: number, args: UiArgs, status = 'ok') => ({ id, seq: id, name: 'show_ui', kind: 'tool', status, arguments: args });
const plan = (...inputs: UiArgs[]) => projectPanels(inputs.map((v, i) => step(i + 1, v)), fullCatalog).map(readPanel);
function one(id: 'bars' | 'table'): UiArgs {
  const p = saved.presentation!;
  return {
    components: [{ ...saved.components.find(node => node.id === id), id: 'root' }],
    presentation: { version: 1, snapshots: {}, bindings: { root: p.bindings![id] } },
  };
}
const groups = (...args: UiArgs[]) => groupReadings(plan(...args).map(p => p.whole));

it('keeps immutable rows and folds only an equivalent reading, inside a section and between panels', () => {
  const original = JSON.stringify(saved);
  const [panel] = plan(saved);
  expect(panel.refs).toEqual(['E2']);
  const expected = [{ main: 0, more: [{ index: 1, duplicate: false, rows: 2 }] }];
  expect(groupReadings(['bars', 'table'].map(id => panel.readings.get(id)))).toEqual(expected);
  expect(groups(one('bars'), one('table'))).toEqual(expected);
  const renamed = one('table');
  renamed.components[0].title = 'Renamed';
  expect(groups(one('table'), renamed)[0].more[0].duplicate).toBe(true);
  expect(groups(saved, saved)[0].more[0].duplicate).toBe(true);
  const bars = one('bars');
  bars.components[0].limit = 1;
  expect(groups(bars, one('table'))).toEqual(expected);
  const titled = structuredClone(saved);
  titled.components[1].title = titled.components[0].title;
  expect(plan(titled)[0].readings.get('bars')?.titleCovered).toBe(true);
  titled.components[1].title = 'Distinct title';
  expect(plan(titled)[0].readings.get('bars')?.titleCovered).toBeUndefined();
  expect(JSON.stringify(saved)).toBe(original);
});

it('preserves different scopes, incomplete warnings, changed cells, explicit comparisons and control boundaries', () => {
  const original = one('bars');
  for (const patch of [
    { ref: 'E3' }, { end: 1797493318 }, { start: 1797493018 }, { unit: 'ratio' }, { metric: 'rps' },
    { filter: { environment: 'dev' } }, { filter: { namespace: 'orders' } }, { denominator: 91 },
    { aggregate: 'max' }, { inputs: 3 }, { row_keys: ['b', 'a'] }, { origin: 'derived' }, { datasource_id: 'other' },
  ]) {
    const table = one('table');
    table.presentation!.bindings!.root = { ...table.presentation!.bindings!.root as Json, ...patch };
    expect(groups(original, table), JSON.stringify(patch)).toHaveLength(2);
  }
  for (const patch of [{ failures: { root: 'timeout' } }, { scope_conflicts: ['root'] }, { ranking_conflicts: ['root'] }]) {
    const table = one('table');
    Object.assign(table.presentation!, patch);
    expect(groups(original, table)).toHaveLength(2);
  }
  const table = structuredClone(one('table'));
  (table.components[0].rows as string[][])[0][3] = '32.08%';
  expect(groups(original, table)).toHaveLength(2);
  expect(groups(original, { components: table.components })).toHaveLength(2);
  expect(groups({ ...original, panel_id: 'one' }, { ...original, panel_id: 'two' })).toHaveLength(2);
  const form = { components: [{ id: 'root', component: 'Button', child: 'child', action: { event: { name: 'confirm' } } },
    { ...original.components[0], id: 'child' }] };
  expect(groups(original, form, one('table'))).toHaveLength(3);
});

it('keeps the same legacy windows as the server even without a binding', () => {
  const { figure, endTimes, visible } = fixture.legacy;
  const steps = endTimes.map((end: number, i: number) => step(i + 1, {
    components: [figure], presentation: { version: 1, snapshots: {}, service_rankings: {
      root: { ref: 'E2', end, seconds: 300, rows: [{ service_label: 'cart', status: 'ok', rps: 1, error_rate: 0.02 }] },
    } },
  }));
  expect(projectPanels(steps, fullCatalog).map(p => p.id)).toEqual(visible);
});

it('keeps the last successful slot, then rebases unchanged selections or clears only the changed row source', () => {
  const a = { ...one('table'), panel_id: 'rank' };
  const first = step(1, a);
  const failed = step(4, a, 'error');
  const pending = step(5, a, 'running');
  const { shown, failed: warnings } = replyUpdates([pending, failed, first]);
  expect(shown).toEqual([first]);
  expect([...warnings]).toEqual(['rank']);
  const ref = { message_id: 42, kind: 'table' as const, step_id: 1, component_id: 'root', rows: [1] };
  const selection = { ref, label: 'Table' };
  const refresh = (args: UiArgs) => {
    const r = replyUpdates([step(6, args), failed, first]);
    expect(r.failed.size).toBe(0);
    return revisedSelections(r.shown, projectPanels(r.shown, fullCatalog), [
      selection, { ...selection, ref: { ...ref, message_id: 55 } }, { ...selection, ref: { ...ref, step_id: 12 } },
    ], 42);
  };
  expect(refresh(a)).toEqual([{ ref, next: { ...selection, ref: { ...ref, step_id: 6 } } }]);
  const changed = structuredClone(a);
  (changed.components[0].rows as string[][]).reverse();
  expect(refresh(changed)).toEqual([{ ref, next: null }]);
});

it('keeps readings active alongside interactive and visual components without collapsing panels as duplicates', () => {
  const verifiedBinding = saved.presentation!.bindings!.bars;
  const richPanel: UiArgs = {
    components: [
      { id: 'root', component: 'Summary', title: 'order-api incident', children: ['kpi', 'topo', 'diag', 'vs', 'wi', 'canvas', 'bar', 'verified'] },
      { id: 'kpi', component: 'Grid', columns: 2, children: ['s1', 's2'] },
      { id: 's1', component: 'Stat', label: 'P99 Latency', value: '1420', unit: 'ms', tone: 'bad' },
      { id: 's2', component: 'Stat', label: 'Error Rate', value: '18.4', unit: '%', tone: 'bad' },
      { id: 'topo', component: 'Topology', focus: 'order-api', depth: 2 },
      { id: 'diag', component: 'Diagram', nodes: [{ id: 'a', label: 'order-api' }, { id: 'b', label: 'mysql' }], edges: [{ from: 'a', to: 'b' }] },
      { id: 'vs', component: 'ViewSwitch', options: [{ label: 'Before/After', value: 'cmp', child: 'cmp' }, { label: 'Notes', value: 'txt', child: 'txt' }] },
      { id: 'cmp', component: 'CompareCard', title: 'Latency', leftLabel: 'Baseline', rightLabel: 'Incident', items: [{ label: 'P99', left: '120ms', right: '1420ms', delta: '+1083%' }] },
      { id: 'txt', component: 'Text', text: 'DB pool exhausted' },
      { id: 'wi', component: 'WhatIf', title: 'Pool Sizing', controls: [{ key: 'pool', label: 'Pool', min: 10, max: 100, value: 20 }], metrics: [{ label: 'Wait', expr: '1000 / pool', unit: 'ms' }] },
      { id: 'canvas', component: 'VisualCanvas', title: 'Queue Flow', html: '<div class="canvas-card">Pool</div>' },
      { id: 'bar', component: 'ActionBar', items: [{ label: 'Check DB', action: { event: { name: 'check_db' } } }] },
      { ...saved.components.find(node => node.id === 'bars')!, id: 'verified' },
    ],
    presentation: { version: 1, snapshots: {}, bindings: { verified: verifiedBinding } },
  };
  const [first, second] = plan(richPanel, richPanel);
  expect(first.refs).toEqual(['E2']);
  expect(first.readings.get('verified')?.note).toBeTruthy();
  expect(first.readings.get('s1')?.note).toBe('model');
  expect(first.readings.get('s2')?.note).toBe('model');
  expect(first.whole).toBeUndefined();
  expect(groupReadings([first.whole, second.whole])).toHaveLength(2);
});

it('groups 3 side-by-side illustrative Stat and Sparkline cards under a single provenance note without dropping cards', async () => {
  const args: UiArgs = {
    components: [
      { id: 'root', component: 'Grid', columns: 3, children: ['s1', 's2', 's3'] },
      { id: 's1', component: 'Stat', label: 'P99 Latency', value: '1420', unit: 'ms', tone: 'bad' },
      { id: 's2', component: 'Stat', label: 'P99 Latency', value: '1420', unit: 'ms', tone: 'bad' },
      { id: 's3', component: 'Sparkline', label: 'DB Pool', values: [70, 88, 99, 100], unit: '%', tone: 'warn' },
    ],
  };
  const [panel] = projectPanels([step(1, args)], fullCatalog);
  const { readings, whole } = readPanel(panel);
  const proof = ['s1', 's2', 's3'].map(id => readings.get(id));
  expect(proof.map(r => r?.note)).toEqual(['model', 'model', 'model']);
  expect(new Set(proof.map(r => r?.same)).size).toBe(3);
  expect(groupReadings(proof)).toEqual([
    { main: 0, more: [] },
    { main: 1, more: [] },
    { main: 2, more: [] },
  ]);
  expect(whole).toBeUndefined();

  // Invalid bindings and query-backed sparklines without snapshots must not be grouped as model illustrations.
  const mixedArgs: UiArgs = {
    components: [
      { id: 'root', component: 'Grid', columns: 2, children: ['badBind', 'missingSnap'] },
      { id: 'badBind', component: 'Stat', label: 'Broken', value: '1' },
      { id: 'missingSnap', component: 'Sparkline', label: 'No snap', query: 'up' },
    ],
    presentation: { version: 1, snapshots: {}, bindings: { badBind: { ref: 'invalid' } } },
  };
  const [mixed] = plan(mixedArgs);
  expect(mixed.readings.get('badBind')).toBeUndefined();
  expect(mixed.readings.get('missingSnap')).toBeUndefined();

  const { modes, lanes, originals } = rendererSurface(panel.args, panel.evidence);
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: { a2ui: {
    trend: 'Trend',
    provenance: { model: 'AI illustration' },
  } } } } });
  const html = renderToStaticMarkup(
    createElement(I18nextProvider, { i18n },
      createElement(LayoutContext.Provider, { value: { modes, lanes, readings } },
        createElement(SourceContext.Provider, { value: { stepId: 1, originals } },
          createElement(ReadingFlow, {
            componentId: 'root',
            definitions: ['s1', 's2', 's3'],
            grid: true,
            columns: 3,
            kids: [
              createElement(StatView, { key: 's1', componentId: 's1', label: 'P99 Latency', value: '1420', unit: 'ms', source: createElement(SourceNote, { componentId: 's1' }) }),
              createElement(StatView, { key: 's2', componentId: 's2', label: 'Error Rate', value: '18.4', unit: '%', source: createElement(SourceNote, { componentId: 's2' }) }),
              createElement(Sparkline, { key: 's3', componentId: 's3', label: 'DB Pool', values: [70, 88, 99, 100], unit: '%' }),
            ],
          }),
        ),
      ),
    ),
  );
  expect(html).toContain('P99 Latency');
  expect(html).toContain('Error Rate');
  expect(html).toContain('DB Pool');
  expect(html.match(/data-provenance="model"/g)).toHaveLength(1);
});
