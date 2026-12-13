import { estimateBodyHeight, isRcaRanking, packDashboardBlocks, textLines } from './blocks/dashLayout';
import { DECK_LAYOUT, isCompactChartBlock } from './layoutTokens';
import type { ReportFigure, ReportTable } from './reportDoc';
import type { LogExcerptBlockData, RankingBlockData, RcaCandidateItem, ResolvedBlock, TableBlockData, TimelineBlockData, WaterfallBlockData } from './types';

/**
 * Board slides: several small blocks share one 16:9 content field instead of each taking a
 * near-empty slide. The canvas packer (`packDashboardBlocks`) lays the blocks into 12-column rows
 * from the template widths and content estimates, so a slide and the web page arrange the same
 * blocks the same way; rows are then cut into slides by the 464px content height.
 */

/** One block on a board slide. `row`/`col`/`span`/`rowSpan` are 1-based grid placement. */
export interface DeckBoardCell {
  block: ResolvedBlock;
  title: string;
  figure?: ReportFigure;
  table?: ReportTable;
  source?: string;
  row: number;
  col: number;
  span: number;
  rowSpan: number;
}

/** What a near-empty slide contributes to a board. */
export interface BoardItem {
  block: ResolvedBlock;
  title: string;
  figure?: ReportFigure;
  table?: ReportTable;
  source?: string;
}

/** Caption line plus panel padding around a cell body. */
export const BOARD_CELL_CHROME = 80;
/** A slide whose body is estimated at or under this height is a board candidate. */
export const BOARD_SMALL_BODY = 220;
/** Body heights on a slide run larger than the canvas estimates (15px text, roomier rows). */
const DECK_TEXT_SCALE = 1.3;
const TABLE_HEAD = 52;
const TABLE_ROW = 48;
const LOG_LINE = 24;
const LOG_MAX_LINES = 6;
/** Plot height of a compact chart (pie, donut, short bar) in a board cell. */
export const BOARD_CHART_HEIGHT = 200;
const TIMELINE_EVENT = 52;
const TIMELINE_MAX_EVENTS = 5;

const BOARD_TYPES = new Set([
  'table',
  'ranking',
  'waterfall',
  'comparison',
  'checklist',
  'kv',
  'stats',
  'callout',
  'scorecard',
  'log_excerpt',
  'chart',
  'sparkline',
  'timeline',
]);

/** Estimated body height of a block on a slide at a column span, or null when it should keep its own slide. */
export function deckBodyHeight(block: ResolvedBlock, span: number): number | null {
  if (!BOARD_TYPES.has(block.type)) return null;
  const data = block.data ?? {};
  // Slides render a three-column table, without the interactive ranking's expanded evidence.
  if (block.type === 'ranking' && isRcaRanking(data as RankingBlockData)) {
    const rows = ((data as RankingBlockData).items ?? []) as RcaCandidateItem[];
    const reasonWidth = boardCellWidth(span) - 220 - 140 - 80;
    return rows.reduce((height, item) => {
      const lines = Math.max(textLines(item.object, 180), textLines(item.reason, reasonWidth));
      return height + TABLE_ROW + (lines - 1) * 24;
    }, TABLE_HEAD);
  }
  switch (block.type) {
    case 'table':
      return TABLE_HEAD + ((data as TableBlockData).rows?.length ?? 0) * TABLE_ROW;
    case 'waterfall':
      return TABLE_HEAD + ((data as WaterfallBlockData).rows?.length ?? 0) * TABLE_ROW;
    case 'log_excerpt': {
      const lines = (data as LogExcerptBlockData).lines?.length ?? 0;
      return lines > LOG_MAX_LINES ? null : lines * LOG_LINE + 16;
    }
    case 'timeline': {
      const events = (data as TimelineBlockData).events?.length ?? 0;
      // Header row and the date line above it, then one row per event.
      return events === 0 || events > TIMELINE_MAX_EVENTS ? null : 64 + events * TIMELINE_EVENT;
    }
    case 'scorecard':
      return 180;
    case 'callout':
      return 72;
    case 'chart':
      return isCompactChartBlock(block) ? BOARD_CHART_HEIGHT : null;
    default: {
      const estimate = estimateBodyHeight(block, span, DECK_LAYOUT.contentWidth);
      return estimate === null ? null : Math.round(estimate * DECK_TEXT_SCALE);
    }
  }
}

/** Whether a full-width block still reads at half a slide: small, and not a table with more than three columns. */
function halvable(block: ResolvedBlock): boolean {
  if (block.type === 'table' && ((block.data as TableBlockData | undefined)?.columns?.length ?? 0) > 3) return false;
  return (deckBodyHeight(block, 6) ?? Infinity) <= BOARD_SMALL_BODY;
}

/** Packs board items into board slides (cell lists); a slide that would hold a single item returns that item instead. */
export function packBoards(items: BoardItem[]): (DeckBoardCell[] | BoardItem)[] {
  if (items.length < 2) return items;
  const byKey = new Map(items.map(item => [item.block.key, item]));
  // A slide is wide and short: a small full-width block would leave a thin stripe, so it takes half a row.
  const packed = packDashboardBlocks(
    items.map(item =>
      item.block.width === 'full' && halvable(item.block)
        ? { ...item.block, width: 'half' as const }
        : item.block,
    ),
    undefined,
    { width: DECK_LAYOUT.contentWidth },
  );

  // Group grid rows into units that cannot be split (a card spanning two rows ties them together).
  const rowHeights = new Map<number, number>();
  const tiedTo = new Map<number, number>();
  for (const cell of packed) {
    const body = deckBodyHeight(cell.block, cell.span) ?? BOARD_SMALL_BODY;
    const h = (body + BOARD_CELL_CHROME) / cell.rowSpan;
    for (let r = cell.row; r < cell.row + cell.rowSpan; r += 1) {
      rowHeights.set(r, Math.max(rowHeights.get(r) ?? 0, h));
      if (r > cell.row) tiedTo.set(r, cell.row);
    }
  }
  const rows = [...rowHeights.keys()].sort((a, b) => a - b);
  const units: number[][] = [];
  for (const r of rows) {
    if (tiedTo.has(r) && units.length > 0) units[units.length - 1].push(r);
    else units.push([r]);
  }

  const gap = DECK_LAYOUT.gutter;
  const limit = DECK_LAYOUT.bodyHeight;
  const slides: number[][] = [];
  let current: number[] = [];
  let used = 0;
  for (const unit of units) {
    const h = unit.reduce((sum, r) => sum + (rowHeights.get(r) ?? 0), 0) + gap * (unit.length - 1);
    if (current.length > 0 && used + gap + h > limit) {
      slides.push(current);
      current = [];
    }
    used = current.length === 0 ? h : used + gap + h;
    current.push(...unit);
  }
  if (current.length > 0) slides.push(current);

  const out: (DeckBoardCell[] | BoardItem)[] = [];
  for (const slideRows of slides) {
    const first = slideRows[0];
    const cells = packed
      .filter(cell => slideRows.includes(cell.row))
      .map(cell => {
        const item = byKey.get(cell.block.key)!;
        return { ...item, row: cell.row - first + 1, col: cell.col, span: cell.span, rowSpan: cell.rowSpan };
      });
    if (cells.length === 1) {
      const { block, title, figure, table, source } = cells[0];
      out.push({ block, title, ...(figure ? { figure } : {}), ...(table ? { table } : {}), ...(source ? { source } : {}) });
    } else {
      out.push(cells);
    }
  }
  return out;
}

/** Column width in px of a cell spanning `span` of 12 columns on a slide. */
export function boardCellWidth(span: number): number {
  const col = (DECK_LAYOUT.contentWidth - DECK_LAYOUT.gutter * 11) / 12;
  return Math.round(col * span + DECK_LAYOUT.gutter * (span - 1));
}
