import type { ChartItem, useChartPick } from '../../../../packages/ui/src/chartSelection';
import type { A2uiReply } from '../../../genui/context';
import type { FollowupField, FollowupSelection } from '../../../genui/followup';

// Keep renderer-local choices inside this adapter. Only immutable report
// coordinates ever leave it, never a conversation ID or a copied measurement.
export function frozenFigureSelection(origin: NonNullable<ChartItem['origin']>, label: string,
  nodeCount: number, pick: ReturnType<typeof useChartPick>, describe: (count: number) => string): A2uiReply {
  const base = { message_id: origin.id, step_id: origin.version, component_id: origin.key, kind: 'component' as const };
  const rows = [...new Set(pick.items.flatMap(item => item.slice?.rows ?? []))];
  const selections: FollowupSelection[] = [];
  function group(field: FollowupField, indices: number[]) {
    if (indices.length) selections.push({ label, ref: { ...base, field, rows: indices } });
  }
  if (pick.items.some(item => !item.slice)) selections.push({ label, ref: base });
  if (nodeCount) {
    group('nodes', rows.filter(i => i < nodeCount));
    group('edges', rows.filter(i => i >= nodeCount).map(i => i - nodeCount));
  } else group('items', rows);
  return {
    historical: true, messageId: origin.id, selections,
    onSelect(selected, replace) {
      if (selected && !selected.ref.field) {
        pick.select({ origin, key: 'whole', label, detail: selected.detail ?? '' });
        return;
      }
      const field = selected?.ref.field ?? (!Array.isArray(replace) ? replace?.field : undefined);
      if (!field) return pick.clear();
      const others = field === 'edges' ? rows.filter(i => i < nodeCount)
        : field === 'nodes' ? rows.filter(i => i >= nodeCount) : [];
      const next = [...others, ...(selected?.ref.rows ?? []).map(i => field === 'edges' ? i + nodeCount : i)].sort((a, b) => a - b);
      if (!next.length) return pick.clear();
      pick.select({
        origin, key: 'rows:' + next.join(','), label, slice: { field: 'rows', rows: next },
        detail: !others.length && selected?.detail ? selected.detail : describe(next.length),
      });
    },
  };
}
