import { readFileSync } from 'node:fs';
import { expect, it } from 'vitest';
import { fullCatalog } from './basicCatalog';
import type { Json, UiArgs } from './format';
import { projectPanels, revisedSelections } from './panels';
import { groupReadings, readPanel } from './reading';
import { replyUpdates } from './ShownUi';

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
