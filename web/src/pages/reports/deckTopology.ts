import { topologyShape } from './blocks/dashLayout';
import type { Context } from './deckFrames';
import { brand } from './deckTemplates';
import { box, checkPages, measure, newPage, rule, text, type Box, type Page } from './pptxLayout';
import type { TopologyBlockData, TopologyEdgeLink } from './types';
import { toneHex } from './wordStyles';

export function topologyStatus(status?: string): 'ok' | 'warn' | 'bad' | 'unknown' {
  switch (typeof status === 'string' ? status.toLowerCase() : '') {
    case 'ok': case 'healthy': case 'normal': case 'up': return 'ok';
    case 'warn': case 'warning': case 'degraded': case 'affected': return 'warn';
    case 'bad': case 'down': case 'offline': case 'unhealthy': case 'error': case 'critical': return 'bad';
    default: return 'unknown';
  }
}

type Port = { rank: number; x: number; y: number; w: number };
const ink = (status: ReturnType<typeof topologyStatus>) => status === 'unknown' ? brand.muted : toneHex(status);

// One gutter can branch or converge. A shared neutral trunk keeps each
// arrow and its relation on a separate lane, with no ambiguous crossings.
function links(page: Page, edges: TopologyEdgeLink[], ports: Map<string, Port>) {
  const merge = new Set(edges.map(e => e.to)).size < edges.length;
  const groups = new Map<Port, TopologyEdgeLink[]>();
  for (const edge of edges) {
    const root = ports.get(merge ? edge.to : edge.from)!;
    if (!groups.has(root)) groups.set(root, []);
    groups.get(root)!.push(edge);
  }
  let bottom = -Infinity;
  for (const [root, branches] of [...groups].sort(([a], [b]) => a.y - b.y)) {
    const ys = branches.map(e => ports.get(merge ? e.from : e.to)!.y);
    const low = Math.min(root.y, ...ys), high = Math.max(root.y, ...ys);
    if (low <= bottom || new Set(ys).size !== ys.length) return false;
    bottom = high;
    const trunk = merge ? root.x - 18 : root.x + root.w + 18;
    rule(page, box(merge ? trunk : trunk - 18, root.y - 1, 18, 2), brand.line);
    if (high > low) rule(page, box(trunk - 1, low - 1, 2, high - low + 2), brand.line);
    branches.forEach((edge, i) => {
      const from = ports.get(edge.from)!;
      const start = merge ? from.x + from.w : trunk;
      const end = merge ? trunk : ports.get(edge.to)!.x;
      const y = ys[i], color = ink(topologyStatus(edge.state));
      rule(page, box(start, y - 1, end - start - 30, 2), brand.line);
      text(page, '→', box(end - 30, y - 16, 30, 32), 22, { color, align: 'center', bold: true });
      if (edge.relation) text(page, edge.relation, box(start + 4, y - 26, end - start - 38, 22), 15, { color, align: 'center' });
    });
  }
  return true;
}

/** Use a temporary page so every rejected graph leaves the existing slide untouched. */
export function placeTopology(page: Page, data: TopologyBlockData, area: Box, ctx: Context): boolean {
  const { nodes = [], edges = [], center } = data;
  if (nodes.length < 2 || nodes.length > 8 || !edges.length || nodes.some(n => !n.name?.trim() || n.name.trim() !== n.name)) return false;
  const ids = new Set(nodes.map(n => String(n.id)));
  if (ids.size !== nodes.length || edges.some(e => !ids.has(e.from) || !ids.has(e.to))) return false;
  const focus = nodes.find(n => String(n.id) === center) ?? nodes.find(n => n.name === center);
  if (center && (!focus || !ids.has(center) && nodes.filter(n => n.name === center).length > 1)) return false;
  const { hops, byHop, maxRows } = topologyShape(data);
  const columns = hops.map(h => byHop.get(h)!);
  const pitch = Math.min(100, (area.h - 44) / maxRows);
  const gap = Math.ceil(Math.max(hops.length === 2 && area.w >= 900 ? 140 : 80,
    ...edges.map(e => measure(e.relation || '', 15) + 62)));
  if (hops.length < 2 || pitch < 72 || gap > 200) return false;

  const room = area.w - gap * (columns.length - 1);
  const widthsAt = (size: number) => columns.map(col =>
    Math.ceil(Math.max(124, ...col.map(n => measure(n.name, size, { bold: true }) + 32))));
  const size = [20, 18, 16].find(s => {
    const widths = widthsAt(s);
    return Math.max(...widths) <= 320 && widths.reduce((a, b) => a + b, 0) <= room;
  });
  if (!size) return false;
  const widths = widthsAt(size);
  const left = room - widths.reduce((a, b) => a + b, 0);
  const grow = Math.min(hops.length === 2 ? 132 : 80, left / columns.length);
  let x = area.x + (left - grow * columns.length) / 2;
  const mid = area.y + (area.h - 44) / 2;
  const draft = newPage(page.master);
  const ports = new Map<string, Port>();
  const { tr } = ctx.t;
  const labels = { ok: tr('deck.topologyLegendNormal'), warn: tr('deck.topologyLegendWarn'),
    bad: tr('deck.topologyLegendBad'), unknown: tr('table.values.unknown'), focus: tr('deck.topologyLegendCenter') };
  const states = new Set([...nodes.map(n => topologyStatus(n.status)), ...edges.map(e => topologyStatus(e.state))]);
  const legend = (['ok', 'warn', 'bad', 'unknown', 'focus'] as const).filter(s => s === 'focus' ? !!focus : states.has(s));
  const legendWidths = legend.map(s => Math.ceil(measure(labels[s], 15)) + 28);
  const total = legendWidths.reduce((a, b) => a + b, 0) + (legend.length - 1) * 24;
  if (total > area.w) return false;

  columns.forEach((col, rank) => {
    const w = widths[rank] + grow;
    col.forEach((node, i) => {
      const y = mid + (i - (col.length - 1) / 2) * pitch;
      ports.set(String(node.id), { rank, x, y, w });
      const selected = node === focus;
      const state = topologyStatus(node.status), color = ink(state);
      rule(draft, box(x, y - 30, w, 60), selected ? brand.cobalt : brand.line);
      const pad = selected ? 3 : 1;
      rule(draft, box(x + pad, y - 30 + pad, w - 2 * pad, 60 - 2 * pad), brand.surface);
      text(draft, node.name, box(x + 12, y - 26, w - 24, 28), size,
        { align: 'center', bold: selected || node.highlight, color: selected ? brand.cobalt : brand.ink });
      const labelW = Math.ceil(measure(labels[state], 14)) + 4;
      const dotX = x + (w - labelW - 18) / 2;
      draft.items.push({ kind: 'event', pos: box(dotX, y + 8, 10, 10), color });
      text(draft, labels[state], box(dotX + 18, y + 3, labelW, 20), 14, { color });
    });
    x += w + gap;
  });

  const gutters = columns.slice(1).map(() => [] as TopologyEdgeLink[]);
  for (const edge of edges) {
    const a = ports.get(edge.from)!.rank, b = ports.get(edge.to)!.rank;
    if (b !== a + 1 || hops[b] !== hops[a] + 1) return false;
    gutters[a].push(edge);
  }
  if (!gutters.every(group => group.length && links(draft, group, ports))) return false;

  x = area.x + (area.w - total) / 2;
  const y = area.y + area.h - 22;
  legend.forEach((s, i) => {
    const pos = box(x, y - 6, 12, 12);
    if (s === 'focus') {
      rule(draft, pos, brand.cobalt);
      rule(draft, box(x + 2, y - 4, 8, 8), brand.surface);
    } else draft.items.push({ kind: 'event', pos, color: ink(s) });
    text(draft, labels[s], box(x + 20, y - 12, legendWidths[i] - 20, 24), 15, { color: brand.muted });
    x += legendWidths[i] + 24;
  });
  try {
    checkPages([{ ...page, items: [...page.items, ...draft.items], overflow: draft.overflow }]);
  } catch {
    return false;
  }
  page.items.push(...draft.items);
  return true;
}
