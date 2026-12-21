import { estimateBodyHeight, isRcaRanking, packDashboardBlocks, textLines } from './blocks/dashLayout';
import { DECK_LAYOUT, isCompactChartBlock } from './layoutTokens';
import type { ReportFigure, ReportTable } from './reportDoc';
import type { DeckPage } from './reportDeck';
import type { CalloutBlockData, LogExcerptBlockData, RankingBlockData, RcaCandidateItem, ResolvedBlock, TableBlockData, TimelineBlockData, WaterfallBlockData } from './types';

/**
 * Board slides: several small blocks share one 16:9 content field instead of each taking a
 * near-empty slide. The canvas packer (`packDashboardBlocks`) lays the blocks into 12-column rows
 * from the template widths and content estimates, so a slide and the web page arrange the same
 * blocks the same way; rows are then cut into slides by the 464px content height.
 */

/** One block on a board slide. `row`/`col`/`span`/`rowSpan` are 1-based grid placement. */
export interface DeckBoardCell extends BoardItem {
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
const BOARD_CELL_CHROME = 80;
/** A slide whose body is estimated at or under this height is a board candidate. */
const BOARD_SMALL_BODY = 220;
/** Body heights on a slide run larger than the canvas estimates (15px text, roomier rows). */
const DECK_TEXT_SCALE = 1.3;
const TABLE_HEAD = 52;
const TABLE_ROW = 48;
const LOG_LINE = 24;
const LOG_MAX_LINES = 6;
/** Plot height of a compact chart (pie, donut, short bar) in a board cell. */
const BOARD_CHART_HEIGHT = 200;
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
  if (block.truncated || block.state === 'missing' || !BOARD_TYPES.has(block.type)) return null;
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
    case 'callout': {
      const points = (data as CalloutBlockData).points ?? [];
      return 24 + points.reduce((h, point) => h + 28 * textLines(point, boardCellWidth(span) - 40), 0);
    }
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
  // The dashboard may look ahead to fill a gap. A fixed report must keep its
  // reading order, even when blocks are folded or share an evidence key.
  const blocks = items.map(({ block }) => ({
    ...block, fold: false, width: block.width === 'full' && halvable(block) ? 'half' as const : block.width,
  }));
  const packed = packDashboardBlocks(blocks, undefined, { width: DECK_LAYOUT.contentWidth });
  if (packed.some((cell, i) => cell.block !== blocks[i])) {
    if (items.length === 2) return items;
    const ordered: (DeckBoardCell[] | BoardItem)[] = [];
    for (let i = 0; i < items.length; i += 2) ordered.push(...packBoards(items.slice(i, i + 2)));
    return ordered;
  }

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
  let index = 0;
  for (const slideRows of slides) {
    const first = slideRows[0];
    const cells: DeckBoardCell[] = [];
    const start = index;
    while (index < packed.length && packed[index].row <= slideRows.at(-1)!) {
      const { row, col, span, rowSpan } = packed[index];
      cells.push({ ...items[index++], row: row - first + 1, col, span, rowSpan });
    }
    out.push(cells.length === 1 ? items[start] : cells);
  }
  return out;
}

/** Column width in px of a cell spanning `span` of 12 columns on a slide. */
export function boardCellWidth(span: number): number {
  const col = (DECK_LAYOUT.contentWidth - DECK_LAYOUT.gutter * 11) / 12;
  return Math.round(col * span + DECK_LAYOUT.gutter * (span - 1));
}

function boardItems(page: DeckPage): BoardItem[] {
  if (page.kind === 'board') return page.cells;
  if (page.kind === 'table' && !page.appendixRef && !page.truncated && page.shownRows === page.totalRows) {
    const { table } = page;
    // These subjects have their own quantitative scales. A dashboard cell
    // would strip the comparison markers and turn them into plain rows.
    if (['comparison', 'scorecard'].includes(table.block.type)) return [];
    if ((deckBodyHeight(table.block, 12) ?? Infinity) <= BOARD_SMALL_BODY) {
      return [{ block: table.block, title: table.caption || page.title, table, source: table.source }];
    }
  }
  if (page.kind === 'log' && !page.part && (deckBodyHeight(page.block, 12) ?? Infinity) <= BOARD_SMALL_BODY) {
    return [{ block: page.block, title: page.title, source: page.source }];
  }
  if (page.kind === 'figure' && page.figures.length === 1) {
    const [figure] = page.figures;
    if (isCompactChartBlock(figure.block)) return [{ block: figure.block, title: figure.caption, figure, source: figure.source }];
  }
  return [];
}

export function consolidateBoards(pages: DeckPage[], title: string, section: string): DeckPage[] {
  const out: DeckPage[] = [];
  const run = new Map<BoardItem, DeckPage>();
  function flush() {
    for (const packed of packBoards([...run.keys()])) {
      out.push(Array.isArray(packed) ? { kind: 'board', rhythm: 'dense', title, section, cells: packed } : run.get(packed)!);
    }
    run.clear();
  }
  for (const page of pages) {
    const items = boardItems(page);
    if (items.length === 1) run.set(items[0], page);
    else { flush(); out.push(page); }
  }
  flush();
  return out;
}

// A folded section retains its own agenda entry pointing at the shared page.
export function mergeShortSections(sections: { title: string; pages: DeckPage[] }[]) {
  for (let i = 1; i < sections.length; i++) {
    const prev = sections[i - 1], current = sections[i];
    const last = prev.pages.at(-1);
    if (!last || current.pages.length !== 1 || !('section' in last)) continue;
    const before = boardItems(last), after = boardItems(current.pages[0]);
    if (!before.length || !after.length) continue;
    const packed = packBoards([...before, ...after]);
    if (packed.length !== 1 || !Array.isArray(packed[0])) continue;
    prev.pages[prev.pages.length - 1] = {
      kind: 'board', rhythm: 'dense', title: last.title + ' · ' + current.title,
      section: last.section, cells: packed[0],
    };
    current.pages = [];
  }
}
