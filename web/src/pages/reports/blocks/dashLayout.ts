import { compileChartOption, labelVisualLength } from '../../../ui/chart/buildOption';
import { reportSvgTheme } from '../../../ui/chart/reportChartTheme';
import { hasPhaseTimeline } from './phaseModel';
import type {
  ActionListBlockData,
  BlockWidth,
  ChartBlockData,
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
 * Content-aware, responsive dashboard layout.
 *
 * A template only says how wide each block would like to be; how much a block actually holds is
 * known once it is drawn. The page measures every card (see `useDashMetrics` in PageView) and this
 * module packs rows from those heights: cards of matching height share a row and stretch to it, two
 * short cards stack beside a tall one, a card with nothing to pair with takes the full width, and
 * folded detail is collected at the end. Where nothing can be measured (static export, thumbnails,
 * the first paint) the same packing runs on estimates.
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
  /** Explicit grid placement (1-based); a stacked card sits under its neighbour beside a card spanning both rows. */
  row: number;
  col: number;
  rowSpan: number;
}

/** Container width from which the 12-column grid applies; below it every card is a full-width row. */
export const DASH_GRID_MIN_PX = 720;
/** Container width from which thirds are offered; between the two the grid works in halves only. */
export const DASH_WIDE_MIN_PX = 1000;

export type DashTier = 'narrow' | 'medium' | 'wide';

export function dashTier(width: number): DashTier {
  if (width < DASH_GRID_MIN_PX) return 'narrow';
  return width < DASH_WIDE_MIN_PX ? 'medium' : 'wide';
}

export interface DashMetrics {
  /** Width of the dashboard container in px. */
  width: number;
  /** Natural height of a card as last drawn at a span, when that arrangement has been on screen. */
  measured?: (key: string, span: number) => number | undefined;
}

/* ---------- Topology shape (shared with the topology block renderer) ---------- */

const TOPOLOGY_COL_W = 148;
const TOPOLOGY_PAD_Y = 14;

type TopologyBox = { x: number; y: number; w: number; h: number; rank: number };

/** Route in the direction of the ranks, transposing coordinates for a narrow, top-down graph. */
export function topologyLinkPath(from: TopologyBox, to: TopologyBox, vertical: boolean, crossSize: number): string {
  const point = (a: number, b: number) => vertical ? `${b} ${a}` : `${a} ${b}`;
  const port = (box: TopologyBox, after: boolean) => vertical
    ? [box.y + (after ? box.h : 0), box.x + box.w / 2]
    : [box.x + (after ? box.w : 0), box.y + box.h / 2];
  const jump = to.rank - from.rank;
  const [x, y] = port(from, jump >= 0);
  const [u, v] = port(to, jump <= 0);
  const start = `M${point(x, y)}`;
  const end = point(u, v);
  if (Math.abs(jump) === 1) {
    const mid = (x + u) / 2;
    return `${start} C${point(mid, y)}, ${point(mid, v)}, ${end}`;
  }
  // Each gap is at least 24px. Stay in its near half, and bypass skipped ranks in the outer padding.
  if (!jump) return `${start} L${point(x + 8, y)} L${point(u + 8, v)} L${end}`;
  const offset = Math.sign(jump) * 8;
  const lane = y + v <= crossSize ? 6 : crossSize - 6;
  return `${start} L${point(x + offset, y)} L${point(x + offset, lane)} L${point(u - offset, lane)} L${point(u - offset, v)} L${end}`;
}

export function topologyFocus(data: TopologyBlockData) {
  const center = data.center;
  if (center == null || center === '') return;
  const nodes = data.nodes ?? [];
  const exact = nodes.find(n => String(n.id) === String(center));
  if (exact) return exact;
  const named = nodes.filter(n => n.name === center);
  return named.length === 1 ? named[0] : undefined;
}

export function topologyStatus(status?: string): 'ok' | 'warn' | 'bad' | 'unknown' {
  switch (typeof status === 'string' ? status.toLowerCase() : '') {
    case 'ok': case 'healthy': case 'normal': case 'up': return 'ok';
    case 'warn': case 'warning': case 'degraded': case 'affected': return 'warn';
    case 'bad': case 'down': case 'offline': case 'unhealthy': case 'error': case 'critical': return 'bad';
    default: return 'unknown';
  }
}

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
  if (nodes.length > 0) {
    const centerNode = topologyFocus(data) ?? nodes[0];
    column.set(String(centerNode.id), 0);
  }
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

/* ---------- Timeline (shared with the timeline block renderer) ---------- */

/** Only short, uncited timelines fit a horizontal rail without hiding source controls. */
export function canUseTimelineRail(events: NonNullable<TimelineBlockData['events']>): boolean {
  return events.length <= 6 && !events.some(event => event.ref);
}

/** Rows shown before "show more" in the interactive view. */
export const TIMELINE_VERTICAL_CAP = 12;

/* ---------- Heights ---------- */

// Stands in for the container width until the page has been measured.
const DEFAULT_WIDTH = 1080;
const GRID_GAP = 16;
const CARD_PADDING_X = 32;
/** Card header plus body padding, added to a body estimate to compare it with measured cards. */
const CARD_CHROME = 73;

function bodyWidthAt(span: number, width: number): number {
  const col = (width - 11 * GRID_GAP) / 12;
  return col * span + (span - 1) * GRID_GAP - CARD_PADDING_X;
}

/** Wrapped line count of a 13px label; CJK glyphs take a full em, the rest about half. */
export function textLines(text: string | undefined, width: number): number {
  if (!text) return 1;
  let px = 0;
  for (const ch of text) px += ch.charCodeAt(0) > 0x2e7f ? 13 : 7;
  return Math.max(1, Math.ceil(px / Math.max(120, width)));
}

export function isRcaRanking(data: RankingBlockData): boolean {
  return data.verdict !== undefined || (data.items ?? []).some(item => 'ranks' in item || 'object' in item);
}

const degradedTheme = reportSvgTheme();

const degradedOpts = { narrow: false, resolveSliceLabel: (key?: string, fallback?: string) => fallback ?? key ?? '' };

/** True when a chart block degrades to a compact single-line summary (empty, zero, or flat). */
export function isChartBlockDegraded(block: ResolvedBlock): boolean {
  if (block.type !== 'chart' || !block.data) return false;
  const compiled = compileChartOption(block.data as ChartBlockData, degradedTheme, degradedOpts);
  const shape = compiled?.degraded?.shape;
  return shape === 'empty' || shape === 'zero' || shape === 'flat';
}

function estimateChartBodyHeight(chart: ChartBlockData): number {
  const compiled = compileChartOption(chart, degradedTheme, degradedOpts);
  const shape = compiled?.degraded?.shape;
  if (shape === 'empty' || shape === 'zero') return 48;
  if (shape === 'flat') return 56;
  const kind = chart.kind ?? 'line';
  switch (kind) {
    case 'gauge':
    case 'progress':
      return 96;
    case 'pie':
    case 'donut': {
      const slices = chart.slices ?? [];
      const positive = slices.filter(s => s.value > 0).length;
      const count = positive > 0 ? positive : slices.length;
      // Up to four slices render as one 100% proportion bar with direct labels.
      if (count <= 4) return 100;
      return Math.max(176, Math.min(5, count) * 32 + 24);
    }
    case 'bar':
    case 'stacked_bar': {
      const cats = chart.categories ?? [];
      const labels = [...new Set(cats.map(c => c.label))];
      const rows = labels.length;
      const isStacked = kind === 'stacked_bar' || Boolean(chart.stack);
      const hasLongLabels = labels.some(l => labelVisualLength(l) > 12);
      const horizontal =
        chart.orientation === 'horizontal' ||
        (chart.orientation !== 'vertical' && !isStacked && (chart.palette === 'rank' || rows > 8 || hasLongLabels));
      if (horizontal) {
        return Math.max(108, Math.min(380, rows * 30 + 36));
      }
      return 220;
    }
    case 'heatmap': {
      const ys = new Set((chart.points ?? []).map(p => String(p.y)));
      return Math.max(200, Math.min(360, ys.size * 28 + 72));
    }
    case 'line':
    case 'area': {
      const series = chart.series ?? [];
      const isDualAxis = Boolean(
        chart.axis_units && series.some(s => s.axis === 1) && series.some(s => (s.axis ?? 0) === 0),
      );
      return isDualAxis ? 300 : 220;
    }
    case 'scatter':
      return 220;
    case 'sankey':
      return Math.max(200, Math.min(380, (chart.nodes?.length ?? chart.links?.length ?? 5) * 24 + 40));
    default:
      return 220;
  }
}

/** Approximate body height in px at a column span, or null when the block's height is not modelled. */
export function estimateBodyHeight(block: ResolvedBlock, span: number, containerWidth = DEFAULT_WIDTH): number | null {
  const width = bodyWidthAt(span, containerWidth);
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
      if (canUseTimelineRail(events) && width >= (events.length >= 5 ? 560 : 460)) return 76;
      const shown = events.slice(0, TIMELINE_VERTICAL_CAP);
      return shown.reduce((height, event, i) => {
        const newMinute = i > 0 && Math.floor(event.at / 60000) !== Math.floor(shown[i - 1].at / 60000);
        const lines = textLines(event.label, width - (event.ref ? 140 : 72));
        return height + lines * 24 + (newMinute ? 13 : 0);
      }, events.length > shown.length ? 24 : 0);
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
      return estimateChartBodyHeight(data as ChartBlockData);
    case 'sparkline':
      return 96;
    default:
      return null;
  }
}

const spanSteps = [4, 6, 8, 12];

/**
 * Card height at a span: the measured one when that span has been drawn, otherwise the estimate
 * scaled by how far off it was at a span that has been, otherwise the bare estimate.
 */
function cardHeight(block: ResolvedBlock, span: number, metrics: DashMetrics): number | null {
  const real = metrics.measured?.(block.key, span);
  if (real !== undefined) return real;
  const estimate = estimateBodyHeight(block, span, metrics.width);
  if (estimate === null) return null;
  if (metrics.measured) {
    for (const drawn of spanSteps) {
      const seen = metrics.measured(block.key, drawn);
      const guess = estimateBodyHeight(block, drawn, metrics.width);
      if (seen !== undefined && guess) {
        return Math.max(0, seen - CARD_CHROME) * (estimate / guess) + CARD_CHROME;
      }
    }
  }
  return estimate + CARD_CHROME;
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

/** Narrowest span at which a block still reads well. */
function minSpan(block: ResolvedBlock, width: number): number {
  switch (block.type) {
    case 'topology': {
      const shape = topologyShape((block.data ?? {}) as TopologyBlockData);
      // Node names stay legible down to roughly three quarters of the natural size.
      return spanSteps.find(span => bodyWidthAt(span, width) - 16 >= shape.width * 0.75) ?? 12;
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
function widthPenalty(block: ResolvedBlock, span: number, width: number): number {
  let natural = 6;
  let perStep = 16;
  if (block.type === 'kv' || block.type === 'stats') {
    // Label and value drift apart in a wide card.
    natural = 4;
    perStep = 24;
  } else if (block.type === 'topology') {
    const shape = topologyShape((block.data ?? {}) as TopologyBlockData);
    natural = spanSteps.find(step => bodyWidthAt(step, width) - 16 >= shape.width) ?? 12;
  }
  return Math.max(0, spanSteps.indexOf(span) - spanSteps.indexOf(natural)) * perStep;
}

/** Slack a stretched card may carry before the row counts as hollow. */
function slackAllowed(rowHeight: number): number {
  return Math.max(56, rowHeight * 0.3);
}

/** A row is balanced when no adjustable or measured card would be stretched far past its own content. */
function isBalanced(row: ResolvedBlock[], spans: number[], metrics: DashMetrics): boolean {
  const heights = row.map((block, idx) => cardHeight(block, spans[idx] ?? 12, metrics));
  const known = heights.filter((h): h is number => h !== null);
  if (known.length < 2) return true;
  const tallest = Math.max(...known);
  return row.every((block, idx) => {
    const h = heights[idx];
    if (h === null) return true;
    const span = spans[idx] ?? 12;
    const hasMeasured = metrics.measured?.(block.key, span) !== undefined;
    if (!hasMeasured && !flexibleTypes.has(block.type) && !isChartBlockDegraded(block)) return true;
    return tallest - h <= slackAllowed(tallest);
  });
}

function fitRowSpans(cols: number[]): number[] {
  if (cols.length === 1) return [12];
  const sum = cols.reduce((acc, n) => acc + n, 0);
  if (sum === 12) return cols;
  if (cols.length === 2 && sum < 12) {
    if (cols[0] === cols[1]) return [6, 6];
    return cols[0] > cols[1] ? [8, 4] : [4, 8];
  }
  if (cols.length === 3 && sum < 12) return [4, 4, 4];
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
/** A plain pair wins over a stack that fits no better. */
const STACK_PENALTY_PX = 12;
const wideSplits: [number, number][] = [
  [6, 6],
  [8, 4],
  [4, 8],
];
const halfSplits: [number, number][] = [[6, 6]];

type RowPlan =
  | { kind: 'pair'; partner: number; spans: [number, number]; cost: number }
  /** `tall` is the side holding the single card; the other side stacks two. */
  | { kind: 'stack'; spans: [number, number]; tall: 'left' | 'right'; cost: number };

/**
 * Packs blocks into 12-column rows from their content. Reading order is kept except that folded
 * blocks move to the end and a pair may close over one block (or an empty one-line notice), which
 * then follows the pair. With measured heights it also stacks two short cards beside a tall one.
 */
export function packDashboardBlocks(
  blocks: ResolvedBlock[],
  emptyBlockKeys?: ReadonlySet<string>,
  metrics: DashMetrics = { width: DEFAULT_WIDTH },
): PackedBlock[] {
  const { width } = metrics;
  const halves = dashTier(width) === 'medium';
  const splits = halves ? halfSplits : wideSplits;
  // Between the two breakpoints a third is too narrow to read, so template thirds become halves.
  const templateCols = (block: ResolvedBlock) => {
    const cols = widthCols[block.width] ?? 12;
    return halves ? (cols <= 6 ? 6 : 12) : cols;
  };
  const isEmpty = (block: ResolvedBlock) => Boolean(emptyBlockKeys?.has(block.key));
  const open = blocks.filter(block => !block.fold);
  const folded = blocks.filter(block => block.fold);
  const packed: PackedBlock[] = [];
  const used = new Set<number>();
  let gridRow = 1;
  const height = (block: ResolvedBlock, span: number) => cardHeight(block, span, metrics);
  const emitRow = (row: ResolvedBlock[], spans: number[]) => {
    // Only stretch cards when they stay height-balanced; otherwise let each keep its natural height.
    const canStretch = row.length > 1 && isBalanced(row, spans, metrics);
    let col = 1;
    row.forEach((block, idx) => {
      const span = spans[idx] ?? 12;
      packed.push({ block, span, stretch: canStretch, row: gridRow, col, rowSpan: 1 });
      col += span;
    });
    gridRow += 1;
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
        const run = open.slice(i, end);
        let cursor = 0;
        let fallbackStart = 0;
        const flushFallback = (upTo: number) => {
          const count = upTo - fallbackStart;
          if (count <= 0) return;
          for (const spans of chartRunRows(count)) {
            const slice = run.slice(fallbackStart, fallbackStart + spans.length);
            if (slice.length > 1 && !isBalanced(slice, spans, metrics)) {
              for (const item of slice) emitRow([item], [12]);
            } else {
              emitRow(slice, spans);
            }
            fallbackStart += spans.length;
          }
        };
        while (cursor < run.length) {
          const curCols = templateCols(run[cursor]);
          if (curCols === 12) {
            flushFallback(cursor);
            emitRow([run[cursor]], [12]);
            cursor += 1;
            fallbackStart = cursor;
            continue;
          }
          if (cursor + 1 < run.length) {
            const nxtCols = templateCols(run[cursor + 1]);
            if (curCols + nxtCols === 12) {
              flushFallback(cursor);
              if (isBalanced([run[cursor], run[cursor + 1]], [curCols, nxtCols], metrics)) {
                emitRow([run[cursor], run[cursor + 1]], [curCols, nxtCols]);
                cursor += 2;
              } else {
                emitRow([run[cursor]], [12]);
                cursor += 1;
              }
              fallbackStart = cursor;
              continue;
            }
          }
          cursor += 1;
        }
        flushFallback(run.length);
        for (let k = i; k < end; k += 1) used.add(k);
        continue;
      }
    }

    // The row the template laid out, kept whenever its cards come out about the same height.
    const templateRow: number[] = [];
    let sum = 0;
    for (let k = i; k < open.length; k += 1) {
      if (used.has(k) || isEmpty(open[k])) break;
      const cols = templateCols(open[k]);
      if (sum + cols > 12) break;
      templateRow.push(k);
      sum += cols;
      if (sum === 12) break;
    }
    if (templateRow.length >= 2) {
      const row = templateRow.map(k => open[k]);
      const spans = fitRowSpans(row.map(templateCols));
      // With measured cards a template pair is only one of the candidates below: a stack may fit tighter.
      const contested =
        Boolean(metrics.measured) && row.length === 2 && row.every(member => flexibleTypes.has(member.type));
      if (!contested && isBalanced(row, spans, metrics)) {
        emitRow(row, spans);
        templateRow.forEach(k => used.add(k));
        continue;
      }
    }

    if (flexibleTypes.has(block.type)) {
      const plans: RowPlan[] = [];

      // Look a short way ahead for a block that fills the row without leaving either card hollow.
      // The neighbour is preferred; reaching one block further only wins on a clearly better fit.
      let skipped = 0;
      for (let k = i + 1; k < open.length && skipped < PAIR_LOOKAHEAD; k += 1) {
        if (used.has(k) || isEmpty(open[k])) continue;
        const other = open[k];
        if (!flexibleTypes.has(other.type)) break;
        for (const spans of splits) {
          if (spans[0] < minSpan(block, width) || spans[1] < minSpan(other, width)) continue;
          const a = height(block, spans[0]);
          const b = height(other, spans[1]);
          if (a === null || b === null || !isBalanced([block, other], spans, metrics)) continue;
          plans.push({
            kind: 'pair',
            partner: k,
            spans,
            cost:
              Math.abs(a - b) +
              skipped * SKIP_PENALTY_PX +
              widthPenalty(block, spans[0], width) +
              widthPenalty(other, spans[1], width),
          });
        }
        // Written findings are read in sequence; a pair never reaches past one.
        if (narrativeTypes.has(other.type)) break;
        skipped += 1;
      }

      // Two short cards stacked beside a tall one. Only the next two blocks qualify, so nothing is
      // reordered, and only once the cards have been measured: a stack built on a guess can be worse
      // than the gap it was meant to close.
      const second = open[i + 1];
      const third = open[i + 2];
      const stackable =
        Boolean(metrics.measured) &&
        second !== undefined &&
        third !== undefined &&
        !used.has(i + 1) &&
        !used.has(i + 2) &&
        !isEmpty(second) &&
        !isEmpty(third) &&
        flexibleTypes.has(second.type) &&
        flexibleTypes.has(third.type);
      if (stackable) {
        for (const spans of splits) {
          const tries: { tall: 'left' | 'right'; single: ResolvedBlock; pair: [ResolvedBlock, ResolvedBlock] }[] = [
            { tall: 'left', single: block, pair: [second, third] },
            { tall: 'right', single: third, pair: [block, second] },
          ];
          for (const { tall, single, pair } of tries) {
            const singleSpan = tall === 'left' ? spans[0] : spans[1];
            const pairSpan = tall === 'left' ? spans[1] : spans[0];
            if (singleSpan < minSpan(single, width) || pair.some(member => pairSpan < minSpan(member, width))) continue;
            const one = height(single, singleSpan);
            const top = height(pair[0], pairSpan);
            const bottom = height(pair[1], pairSpan);
            if (one === null || top === null || bottom === null) continue;
            const stacked = top + bottom + GRID_GAP;
            const slack = Math.abs(one - stacked);
            if (slack > slackAllowed(Math.max(one, stacked)) / 2) continue;
            plans.push({
              kind: 'stack',
              spans,
              tall,
              cost:
                slack +
                STACK_PENALTY_PX +
                widthPenalty(single, singleSpan, width) +
                pair.reduce((acc, member) => acc + widthPenalty(member, pairSpan, width), 0),
            });
          }
        }
      }

      const plan = plans.reduce<RowPlan | null>((best, next) => (!best || next.cost < best.cost ? next : best), null);
      if (plan?.kind === 'pair') {
        emitRow([block, open[plan.partner]], plan.spans);
        used.add(i);
        used.add(plan.partner);
        continue;
      }
      if (plan?.kind === 'stack') {
        const [left, right] = plan.spans;
        const place = (member: ResolvedBlock, span: number, col: number, row: number, rowSpan: number) =>
          packed.push({ block: member, span, stretch: true, row, col, rowSpan });
        if (plan.tall === 'left') {
          place(block, left, 1, gridRow, 2);
          place(second, right, 1 + left, gridRow, 1);
          place(third, right, 1 + left, gridRow + 1, 1);
        } else {
          place(block, left, 1, gridRow, 1);
          place(second, left, 1, gridRow + 1, 1);
          place(third, right, 1 + left, gridRow, 2);
        }
        gridRow += 2;
        used.add(i);
        used.add(i + 1);
        used.add(i + 2);
        continue;
      }
    }

    emitRow([block], [12]);
  }

  for (const block of folded) emitRow([block], [12]);
  return packed;
}
