import { hasPhaseTimeline } from './phaseModel';
import type {
  ActionListBlockData,
  BlockWidth,
  ChecklistBlockData,
  KvBlockData,
  RankingBlockData,
  RcaCandidateItem,
  ResolvedBlock,
  StatsBlockData,
  TimelineBlockData,
  TopologyBlockData,
  TopologyNodeCard,
} from '../types';

/**
 * Content-aware dashboard layout.
 *
 * A template only says how wide each block would like to be; how much a block actually holds is
 * known once the data is resolved. Rows are therefore packed from the content: blocks whose
 * estimated heights match share a row and stretch to the same height, a block with nothing to
 * pair with takes the full width in its compact form, and folded detail is collected at the end.
 */

export const widthCols: Record<BlockWidth, number> = {
  full: 12,
  'two-thirds': 8,
  half: 6,
  'one-third': 4,
};

export interface PackedBlock {
  block: ResolvedBlock;
  span: number;
  stretch: boolean;
}

/* ---------- Topology shape (shared with the topology block renderer) ---------- */

const TOPOLOGY_COL_W = 148;
const TOPOLOGY_PAD_Y = 14;

export interface TopologyShape {
  /** Hop offsets relative to the centre, ascending (callers on the left, dependencies on the right). */
  hops: number[];
  byHop: Map<number, TopologyNodeCard[]>;
  maxRows: number;
  /** Natural drawing size in px. */
  width: number;
  height: number;
  /** Vertical pitch of the node cards; a crowded column is packed tighter. */
  rowHeight: number;
  /** How far the renderer may enlarge the drawing: a sparse graph may grow a little, a crowded one never. */
  maxScale: number;
}

/**
 * Columns follow the direction of the calls: what depends on the centre sits to its left, what the
 * centre depends on to its right, so the graph reads as the path a failure travels.
 */
export function topologyShape(data: TopologyBlockData): TopologyShape {
  const nodes = data.nodes ?? [];
  const edges = data.edges ?? [];
  const column = new Map<string, number>();
  if (nodes.length > 0) column.set(String(data.center ?? nodes[0].id), 0);
  for (let pass = 0; pass < nodes.length; pass += 1) {
    let placed = false;
    for (const edge of edges) {
      const from = column.get(edge.from);
      const to = column.get(edge.to);
      if (from !== undefined && to === undefined) {
        column.set(edge.to, from + 1);
        placed = true;
      } else if (to !== undefined && from === undefined) {
        column.set(edge.from, to - 1);
        placed = true;
      }
    }
    if (!placed) break;
  }
  const byHop = new Map<number, TopologyNodeCard[]>();
  for (const node of nodes) {
    const hop = column.get(String(node.id)) ?? node.hops ?? 0;
    const list = byHop.get(hop) ?? [];
    list.push(node);
    byHop.set(hop, list);
  }
  const hops = [...byHop.keys()].sort((a, b) => a - b);
  const maxRows = Math.max(1, ...hops.map(h => byHop.get(h)!.length));
  const rowHeight = maxRows >= 5 ? 38 : 44;
  return {
    hops,
    byHop,
    maxRows,
    rowHeight,
    maxScale: maxRows <= 3 ? 1.2 : 1,
    // Wide enough that a name is not clipped to a stub when the path runs four or five columns.
    width: Math.max(2 * TOPOLOGY_COL_W, hops.length * TOPOLOGY_COL_W),
    height: TOPOLOGY_PAD_Y * 2 + maxRows * rowHeight,
  };
}

/* ---------- Timeline columns (shared with the timeline block renderer) ---------- */

/** Up to this many events fit a horizontal rail; beyond it the list runs in newspaper columns. */
export const TIMELINE_RAIL_MAX = 6;
export const TIMELINE_TWO_COL_PX = 640;
export const TIMELINE_THREE_COL_PX = 980;
/** Rows shown before "show more" in the interactive view. */
export const TIMELINE_VERTICAL_CAP = 12;

function timelineColumns(count: number, bodyWidth: number): number {
  if (count <= TIMELINE_RAIL_MAX) return 1;
  if (bodyWidth >= TIMELINE_THREE_COL_PX) return 3;
  if (bodyWidth >= TIMELINE_TWO_COL_PX) return 2;
  return 1;
}

/* ---------- Height estimates ---------- */

// Estimates only have to be right relative to each other, so one reference width is enough.
const REFERENCE_WIDTH = 1080;
const GRID_GAP = 16;
const CARD_PADDING_X = 32;

function bodyWidthAt(span: number): number {
  const col = (REFERENCE_WIDTH - 11 * GRID_GAP) / 12;
  return col * span + (span - 1) * GRID_GAP - CARD_PADDING_X;
}

/** Wrapped line count of a 13px label; CJK glyphs take a full em, the rest about half. */
function textLines(text: string | undefined, width: number): number {
  if (!text) return 1;
  let px = 0;
  for (const ch of text) px += ch.charCodeAt(0) > 0x2e7f ? 13 : 7;
  return Math.max(1, Math.ceil(px / Math.max(120, width)));
}

function isRcaRanking(data: RankingBlockData): boolean {
  return data.verdict !== undefined || (data.items ?? []).some(item => 'ranks' in item || 'object' in item);
}

/** Approximate body height in px at a column span, or null when the block's height is not modelled. */
export function estimateBodyHeight(block: ResolvedBlock, span: number): number | null {
  const width = bodyWidthAt(span);
  const data = block.data ?? {};
  switch (block.type) {
    case 'topology': {
      const topo = data as TopologyBlockData;
      if (!topo.nodes?.length) return null;
      const shape = topologyShape(topo);
      const scale = Math.min(shape.maxScale, (width - 16) / shape.width);
      return shape.height * scale + 16 + (topo.path ? 26 : 0);
    }
    case 'timeline': {
      const events = (data as TimelineBlockData).events ?? [];
      if (events.length === 0 || hasPhaseTimeline(events)) return null;
      if (events.length <= TIMELINE_RAIL_MAX && width >= (events.length >= 5 ? 560 : 460)) return 76;
      const cols = timelineColumns(events.length, width);
      const shown = Math.min(events.length, TIMELINE_VERTICAL_CAP);
      return Math.ceil(shown / cols) * 26 + (events.length > shown ? 24 : 0);
    }
    case 'ranking': {
      const rank = data as RankingBlockData;
      const count = rank.items?.length ?? 0;
      if (isRcaRanking(rank)) {
        const notices = (rank.verdict === 'insufficient_baseline' ? 1 : 0) + (rank.ambiguous_scope?.length ? 1 : 0);
        // The adopted candidate opens with its supporting and opposing signals listed.
        const detail = ((rank.items ?? []) as RcaCandidateItem[]).reduce(
          (sum, item) =>
            item.status === 'adopted' ? sum + 64 + ((item.supports?.length ?? 0) + (item.against?.length ?? 0)) * 24 : sum,
          0,
        );
        return count * 56 + notices * 26 + detail;
      }
      return count * 38;
    }
    case 'kv': {
      const count = (data as KvBlockData).pairs?.length ?? 0;
      return (count >= 4 && width >= 480 ? Math.ceil(count / 2) : count) * 30;
    }
    case 'checklist': {
      const items = (data as ChecklistBlockData).items ?? [];
      return items.reduce((sum, item) => sum + textLines(item.text, width - 28) * 20 + 8, 0);
    }
    case 'action_list': {
      const items = (data as ActionListBlockData).items ?? [];
      return items.reduce((sum, item) => sum + textLines(item.title, width - 96) * 20 + (item.command ? 30 : 0) + 14, 0);
    }
    case 'stats':
      return ((data as StatsBlockData).items?.length ?? 0) * 37;
    case 'chart':
      return 300;
    case 'sparkline':
      return 96;
    default:
      return null;
  }
}

/* ---------- Packing ---------- */

/** Blocks whose width the layout may change; the rest keep what the template asked for. */
const flexibleTypes = new Set<ResolvedBlock['type']>([
  'topology',
  'timeline',
  'ranking',
  'kv',
  'checklist',
  'action_list',
  'stats',
  'sparkline',
]);

const narrativeTypes = new Set<ResolvedBlock['type']>(['checklist', 'action_list']);

const spanSteps = [4, 6, 8, 12];

/** Narrowest span at which a block still reads well. */
function minSpan(block: ResolvedBlock): number {
  switch (block.type) {
    case 'topology': {
      const shape = topologyShape((block.data ?? {}) as TopologyBlockData);
      // Node names stay legible down to roughly three quarters of the natural size.
      return spanSteps.find(span => bodyWidthAt(span) - 16 >= shape.width * 0.75) ?? 12;
    }
    case 'ranking': {
      const rank = (block.data ?? {}) as RankingBlockData;
      if (!isRcaRanking(rank)) return 4;
      // An opened candidate lists full sentences and needs the wider column.
      return ((rank.items ?? []) as RcaCandidateItem[]).some(item => item.status === 'adopted') ? 8 : 6;
    }
    case 'checklist':
    case 'action_list':
      return 6;
    default:
      return 4;
  }
}

/** Extra px of cost per span step above the width a block is naturally drawn at. */
function widthPenalty(block: ResolvedBlock, span: number): number {
  let natural = 6;
  let perStep = 16;
  if (block.type === 'kv' || block.type === 'stats') {
    // Label and value drift apart in a wide card.
    natural = 4;
    perStep = 24;
  } else if (block.type === 'topology') {
    const shape = topologyShape((block.data ?? {}) as TopologyBlockData);
    natural = spanSteps.find(step => bodyWidthAt(step) - 16 >= shape.width) ?? 12;
  }
  return Math.max(0, spanSteps.indexOf(span) - spanSteps.indexOf(natural)) * perStep;
}

/** A row is balanced when no adjustable card would be stretched far past its own content. */
function isBalanced(row: ResolvedBlock[], spans: number[]): boolean {
  const heights = row.map((block, idx) => estimateBodyHeight(block, spans[idx] ?? 12));
  const known = heights.filter((h): h is number => h !== null);
  if (known.length < 2) return true;
  const tallest = Math.max(...known);
  return row.every((block, idx) => {
    const h = heights[idx];
    if (h === null || !flexibleTypes.has(block.type)) return true;
    return h >= tallest * 0.6 || tallest - h <= 56;
  });
}

function fitRowSpans(row: ResolvedBlock[]): number[] {
  if (row.length === 1) return [12];
  const cols = row.map(b => widthCols[b.width] ?? 12);
  const sum = cols.reduce((acc, n) => acc + n, 0);
  if (sum === 12) return cols;
  if (row.length === 2 && sum < 12) {
    if (cols[0] === cols[1]) return [6, 6];
    return cols[0] > cols[1] ? [8, 4] : [4, 8];
  }
  if (row.length === 3 && sum < 12) return [4, 4, 4];
  return cols;
}

const isChart = (block: ResolvedBlock) => block.type === 'chart';

/** One chart takes the row, two split it, three read as one large and two small. */
function chartRunRows(count: number): number[][] {
  const rows: number[][] = [];
  let left = count;
  if (left % 2 === 1) {
    rows.push([12]);
    left -= 1;
  }
  for (; left > 0; left -= 2) rows.push([6, 6]);
  return rows;
}

const PAIR_LOOKAHEAD = 2;
const SKIP_PENALTY_PX = 40;
const pairSplits: [number, number][] = [
  [6, 6],
  [8, 4],
  [4, 8],
];

/**
 * Packs blocks into 12-column rows from their content. Order is kept except that folded blocks
 * move to the end and a pair may close over one block (or an empty one-line notice), which then
 * follows the pair.
 */
export function packDashboardBlocks(
  blocks: ResolvedBlock[],
  emptyBlockKeys?: ReadonlySet<string>,
): PackedBlock[] {
  const isEmpty = (block: ResolvedBlock) => Boolean(emptyBlockKeys?.has(block.key));
  const open = blocks.filter(block => !block.fold);
  const folded = blocks.filter(block => block.fold);
  const packed: PackedBlock[] = [];
  const used = new Set<number>();
  const emitRow = (row: ResolvedBlock[], spans: number[]) => {
    row.forEach((block, idx) => packed.push({ block, span: spans[idx] ?? 12, stretch: row.length > 1 }));
  };

  for (let i = 0; i < open.length; i += 1) {
    if (used.has(i)) continue;
    const block = open[i];
    if (isEmpty(block)) {
      emitRow([block], [12]);
      continue;
    }

    if (isChart(block)) {
      let end = i;
      while (end < open.length && !used.has(end) && isChart(open[end]) && !isEmpty(open[end])) end += 1;
      if (end - i >= 2) {
        let cursor = i;
        for (const spans of chartRunRows(end - i)) {
          emitRow(open.slice(cursor, cursor + spans.length), spans);
          cursor += spans.length;
        }
        for (let k = i; k < end; k += 1) used.add(k);
        continue;
      }
    }

    // The row the template laid out, kept whenever its cards come out about the same height.
    const templateRow: number[] = [];
    let sum = 0;
    for (let k = i; k < open.length; k += 1) {
      if (used.has(k) || isEmpty(open[k])) break;
      const cols = widthCols[open[k].width] ?? 12;
      if (sum + cols > 12) break;
      templateRow.push(k);
      sum += cols;
      if (sum === 12) break;
    }
    if (templateRow.length >= 2) {
      const row = templateRow.map(k => open[k]);
      const spans = fitRowSpans(row);
      if (isBalanced(row, spans)) {
        emitRow(row, spans);
        templateRow.forEach(k => used.add(k));
        continue;
      }
    }

    // Otherwise look a short way ahead for a block that fills the row without leaving either card
    // hollow. The neighbour is preferred; reaching one block further only wins on a clearly better fit.
    if (flexibleTypes.has(block.type)) {
      let best: { partner: number; spans: [number, number]; cost: number } | null = null;
      let skipped = 0;
      for (let k = i + 1; k < open.length && skipped < PAIR_LOOKAHEAD; k += 1) {
        if (used.has(k) || isEmpty(open[k])) continue;
        const other = open[k];
        if (!flexibleTypes.has(other.type)) break;
        for (const spans of pairSplits) {
          if (spans[0] < minSpan(block) || spans[1] < minSpan(other)) continue;
          const a = estimateBodyHeight(block, spans[0]);
          const b = estimateBodyHeight(other, spans[1]);
          if (a === null || b === null || !isBalanced([block, other], spans)) continue;
          const cost =
            Math.abs(a - b) + skipped * SKIP_PENALTY_PX + widthPenalty(block, spans[0]) + widthPenalty(other, spans[1]);
          if (!best || cost < best.cost) best = { partner: k, spans, cost };
        }
        // Written findings are read in sequence; a pair never reaches past one.
        if (narrativeTypes.has(other.type)) break;
        skipped += 1;
      }
      if (best) {
        emitRow([block, open[best.partner]], best.spans);
        used.add(i);
        used.add(best.partner);
        continue;
      }
    }

    emitRow([block], [12]);
  }

  for (const block of folded) emitRow([block], [12]);
  return packed;
}
