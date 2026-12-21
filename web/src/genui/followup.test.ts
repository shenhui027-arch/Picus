import { expect, it } from 'vitest';
import { editSelections, maxFollowups, type FollowupSelection } from './followup';

const table: FollowupSelection = { label: 'Table', ref: { kind: 'table', message_id: 8, step_id: 2, component_id: 'disk', rows: [1, 4] } };
const text: FollowupSelection = { label: 'Text', ref: { kind: 'message', message_id: 10, quote: 'A' } };

it('keeps references across messages, removes exact matches and handles repeated edits in order', () => {
  const initial = editSelections([table], text)!;
  const duplicate = { label: 'Changed label', ref: { quote: 'A', kind: 'message' as const, message_id: 10 } };
  expect(editSelections(initial, duplicate)).toEqual([table, text]);
  const second = { ...text, ref: { ...text.ref, quote: 'B' } };
  const other = editSelections(initial, second)!;
  const next = { ...table, ref: { ...table.ref, rows: [4] } };
  const updated = editSelections(other, next, table.ref)!;
  expect(updated).toEqual([next, text, second]);
  const removed = editSelections(editSelections(updated, null, duplicate.ref)!, null, next.ref)!;
  expect(removed).toEqual([second]);
  expect(editSelections(removed, null, table.ref)).toEqual(removed);
  expect(editSelections(other, text, second.ref)).toEqual([table, text]);
});

it('rejects the 33rd unique reference but permits edits and removal at capacity', () => {
  const all = Array.from({ length: maxFollowups }, (_, i) => ({ ...text, ref: { ...text.ref, message_id: i + 1 } }));
  expect(editSelections(all, table)).toBeNull();
  expect(editSelections(all, all[0])).toEqual(all);
  expect(editSelections(all, table, all[0].ref)).toHaveLength(32);
  expect(editSelections(all, null, all[0].ref)).toHaveLength(31);
});

it('clears all windows of a gesture atomically without touching other sources', () => {
  const chart: FollowupSelection = { ref: { kind: 'chart', message_id: 8, step_id: 4, component_id: 'cpu', from_ms: 10, to_ms: 20 }, label: 'CPU' };
  const next = { ...chart, ref: { ...chart.ref, from_ms: 40, to_ms: 50 } };
  const draft = [chart, text, next];
  expect(editSelections(draft, null, [chart.ref, next.ref])).toEqual([text]);
  expect(editSelections(draft, null, [chart.ref, table.ref])).toBe(draft);
  expect(editSelections(draft, table, [chart.ref, next.ref])).toEqual([text, table]);
});
