import { topologyFocus, topologyStatus } from './blocks/dashLayout';
import type { Sheet } from './pptxLayout';
import type { Translator } from './pptxContent';
import type { TopologyBlockData, TopologyNodeCard } from './types';
import { INK_70, toneHex } from './wordStyles';

const relations = new Set(['calls', 'reads', 'writes', 'talks_to', 'runs_on']);

export function topologyRelation(relation: string | undefined, t: Translator): string {
  const name = typeof relation === 'string' ? relation.trim() : '';
  return relations.has(name) ? t.tr('deck.relations.' + name) : name;
}

function endpoint(value: unknown) {
  if (typeof value === 'string' && value.trim()) return value;
  if (typeof value === 'number' && Number.isSafeInteger(value)) return String(value);
  return '';
}

/** Use opaque IDs only to resolve links. Public numbers refer to visible
 * nodes in snapshot order, even if the first edge starts at a later node. */
export function topologyDirectory(data: TopologyBlockData, t: Translator): Sheet | undefined {
  const { tr } = t;
  const nodes: TopologyNodeCard[] = [];
  const index = new Map<string, number | undefined>();
  for (const node of Array.isArray(data.nodes) ? data.nodes : []) {
    if (!node) continue;
    const visible = typeof node.name === 'string' && !!node.name.trim();
    const id = endpoint(node.id);
    // A collision, including numeric and string forms of the same ID,
    // invalidates the endpoint. It must never silently select the last row.
    if (id) index.set(id, visible && !index.has(id) ? nodes.length : undefined);
    if (visible) nodes.push(node);
  }
  if (!nodes.length) return;
  const center = endpoint(data.center);
  const focus = index.has(center) && index.get(center) === undefined ? undefined : topologyFocus({ center, nodes });
  const status = {
    ok: tr('deck.topologyLegendNormal'), warn: tr('deck.topologyLegendWarn'),
    bad: tr('deck.topologyLegendBad'), unknown: tr('table.values.unknown'),
  };
  const linked = new Set<number>();
  function nodeCell(i: number) {
    const node = nodes[i];
    const mark = node === focus && !linked.has(i);
    linked.add(i);
    const label = ['N' + (i + 1), node.name, status[topologyStatus(node.status)]];
    if (mark) label.push(tr('deck.topologyLegendCenter'));
    return { text: label.join(' · '), bold: mark };
  }

  const rows: Sheet['rows'] = [];
  for (const edge of Array.isArray(data.edges) ? data.edges : []) {
    const from = index.get(endpoint(edge?.from)), to = index.get(endpoint(edge?.to));
    if (from === undefined || to === undefined) continue;
    const state = topologyStatus(edge.state);
    rows.push([
      nodeCell(from), { text: topologyRelation(edge.relation, t) || '—' },
      nodeCell(to), { text: status[state], color: state === 'unknown' ? INK_70 : toneHex(state) },
    ]);
  }
  nodes.forEach((_, i) => {
    if (!linked.has(i)) rows.push([nodeCell(i), { text: '—' }, { text: '—' }, { text: '—' }]);
  });
  return {
    headers: [tr('deck.topologyFrom'), tr('deck.topologyRelation'), tr('deck.topologyTo'), tr('deck.topologyRelationStatus')],
    colRatios: [33, 16, 33, 18], rows,
  };
}
