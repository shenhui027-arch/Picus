import type {
  ActionListBlockData,
  CalloutBlockData,
  ChartBlockData,
  ChecklistBlockData,
  ComparisonBlockData,
  KvBlockData,
  LogExcerptBlockData,
  RankingBlockData,
  RcaCandidateItem,
  ResolvedBlock,
  StatsBlockData,
  TableBlockData,
  TextBlockData,
  TimelineBlockData,
  ValueRankingItem,
  WaterfallBlockData,
} from './types';
import {
  createReportTranslator,
  formatDocMetric,
  type ReportAppendix,
  type ReportCover,
  type ReportDoc,
  type ReportFigure,
  type ReportKpi,
  type ReportPoint,
  type ReportSummary,
  type ReportTable,
} from './reportDoc';
import { formatAbsDateTime, formatPercentLiteral, formatRelativePercent, resolveExportTimezone } from './format';
import { labelVisualLength } from '../../ui/chart/buildOption';
import { isActionItemOverdue, isPostmortemActionItemsTable, isPostmortemDisposalTable } from './blocks/postmortemTables';
import { DECK_LAYOUT, DECK_SLOTS, isCompactChartBlock } from './layoutTokens';
import { BOARD_SMALL_BODY, deckBodyHeight, packBoards, type BoardItem, type DeckBoardCell } from './deckBoard';
import { actionsCoveredBySummary, deriveFigureNotes, deriveTableSummaryNotes } from './deckNotes';

export { actionsCoveredBySummary } from './deckNotes';

/**
 * The 16:9 deck (1280 × 720, based on report_core grid):
 * - Anchor slides (dark ink, no running header/footer): cover, section, closing; agenda (light, hairline rows).
 * - Dense content slides: fixed shell (header y=64, title y=88..144, body y=176..640, footer y=664..720).
 * - Automatic layout adaptation:
 *   - figure: 2 narrow -> pair (576+576); <= 2 notes -> bottom-strip (1184×376 + 1184×72); >= 3 notes -> split (800+360); 0 notes -> full (1184×464).
 *   - table/ranking/waterfall/checklist/action_list: merges short adjacent blocks (paired 576+576 or aside 856+304),
 *     or pairs standalone tables with a 304px summary panel (856+304); timeline/text/scorecard use full 1184×464.
 *   - log_excerpt: splits into <= 18-line continuation slides (kind: 'log').
 */

export const DECK_WIDTH = DECK_LAYOUT.width;
export const DECK_HEIGHT = DECK_LAYOUT.height;
export const DECK_TABLE_ROWS = 8;
export const DECK_LOG_LINES = DECK_SLOTS.log.maxLinesPerSlide;

export type DeckRhythm = 'anchor' | 'dense';
export type DeckFigureLayout = 'full' | 'split' | 'bottom-strip' | 'pair';
export type DeckTableLayout = 'summary' | 'full';

export type DeckPage =
  | { kind: 'cover'; rhythm: 'anchor'; cover: ReportCover }
  | {
      kind: 'summary';
      rhythm: 'dense';
      conclusion: string;
      points: ReportPoint[];
      impact: string;
      recommendations: string[];
      hasClosingActions?: boolean;
      kpis: ReportKpi[];
      leadFigure?: ReportFigure;
    }
  | { kind: 'agenda'; rhythm: 'anchor'; items: { number: string; title: string; page: number }[] }
  | {
      kind: 'section';
      rhythm: 'anchor';
      number: string;
      title: string;
      description?: string;
    }
  | {
      kind: 'figure';
      rhythm: 'dense';
      layout: DeckFigureLayout;
      title: string;
      section: string;
      figures: ReportFigure[];
      notes: string[];
    }
  | {
      kind: 'table';
      rhythm: 'dense';
      layout: DeckTableLayout;
      title: string;
      section: string;
      table: ReportTable;
      shownRows: number;
      totalRows: number;
      /** Height the rows were budgeted against; short tables stretch their rows to fill it. */
      rowSpace?: number;
      /** A few short facts or before/after pairs, shown as large cards instead of a near-empty table. */
      kpis?: ReportKpi[];
      appendixRef?: string;
      completeDetails?: boolean;
      truncated?: boolean;
      summaryNotes?: string[];
    }
  | {
      /** Several small blocks of one section packed onto one slide (see deckBoard.ts). */
      kind: 'board';
      rhythm: 'dense';
      title: string;
      section: string;
      cells: DeckBoardCell[];
    }
  | {
      kind: 'log';
      rhythm: 'dense';
      title: string;
      section: string;
      block: ResolvedBlock;
      source?: string;
      part?: { index: number; total: number };
    }
  | {
      kind: 'actions';
      rhythm: 'dense';
      title: string;
      items: ReportSummary['recommendations'];
    }
  | {
      kind: 'appendix';
      rhythm: 'dense';
      appendix: ReportAppendix;
      items: ReportAppendix['items'];
      more?: { appendix: ReportAppendix; items: ReportAppendix['items'] }[];
    }
  | {
      kind: 'closing';
      rhythm: 'anchor';
      title: string;
      nextStep?: string;
      nextStepKind?: 'recommendation' | 'impact';
      meta: string;
      notice?: string;
    };

export interface Deck {
  doc: ReportDoc;
  details: Map<ReportAppendix['items'][number], ReportTable>;
  language: string;
  pages: DeckPage[];
  /** Footer: report number, unconfirmed notice when draft/unconfirmed; page numbers are positional. */
  footer: { reportNo: string; unconfirmed: boolean; notice?: string };
  timezone?: string;
}

function estimateSlideRowLimit(rowHeightsPx: number[], maxRows: number, budgetPx = 384): number {
  const cap = Math.min(maxRows, rowHeightsPx.length);
  if (cap <= 0) return 0;
  let used = 0;
  let count = 0;
  for (let i = 0; i < cap; i += 1) {
    const h = rowHeightsPx[i];
    if (count >= 2 && used + h > budgetPx) break;
    used += h;
    count += 1;
  }
  return count;
}

/** Usable height of a table slide's body: the 464px field less panel padding and the overflow note. */
const DECK_TABLE_BODY_PX = 384;
/** Height left for rows under the column header, and under a numbered caption when there is one. */
function deckRowBudget(hasHeader: boolean, captioned: boolean): number {
  return DECK_TABLE_BODY_PX - (hasHeader ? DECK_SLOTS.tableSummary.headH : 0) - (captioned ? 36 : 0);
}
const HEADED_DECK_TYPES = new Set(['table', 'ranking', 'timeline', 'action_list', 'waterfall']);

/** Row height available to a block on a table slide, after its header, caption, phase strip or advisory note. */
function deckRowSpace(block: ResolvedBlock, captioned: boolean): number {
  let space = deckRowBudget(HEADED_DECK_TYPES.has(block.type), captioned);
  if (block.type === 'action_list') space -= 28;
  return space;
}

/** One rendered table line at the slide's 15px text, in visual-length units (CJK counts 2). */
const DECK_PX_PER_CHAR = 8;
const DECK_ROW_MIN_PX = 50;
/** Table cells pad 20px each side; header labels measure about 14px per visual unit. */
const DECK_CELL_PAD_PX = 40;
const DECK_HEADER_PX_PER_UNIT = 14;

function wrappedLines(text: string, widthPx: number): number {
  const perLine = Math.max(6, Math.floor((widthPx - 24) / DECK_PX_PER_CHAR));
  return Math.max(1, Math.ceil(labelVisualLength(text) / perLine));
}

/**
 * Rows wrap where the browser narrows a column: short cells keep their natural width and the long
 * ones share what is left in proportion to their length.
 */
function estimateTableRowHeightPx(
  row: Record<string, unknown>,
  cols: { key: string }[],
  formatCell: (val: unknown, colKey: string) => string,
  headerLengths: number[] = [],
): number {
  const lengths = cols.map(col => labelVisualLength(formatCell(row[col.key], col.key)));
  // A column is at least as wide as its header, which does not wrap and sets Latin wider per unit.
  const natural = lengths.map(
    (len, i) => Math.max(len * DECK_PX_PER_CHAR, (headerLengths[i] ?? 0) * DECK_HEADER_PX_PER_UNIT, 64) + DECK_CELL_PAD_PX,
  );
  const usable = DECK_SLOTS.tableSummary.tableW - 44;
  if (natural.reduce((a, b) => a + b, 0) <= usable) return DECK_ROW_MIN_PX;
  const isLong = lengths.map(len => len > 14);
  const fixed = natural.reduce((sum, w, i) => (isLong[i] ? sum : sum + w), 0);
  const longTotal = lengths.reduce((sum, len, i) => (isLong[i] ? sum + len : sum), 0) || 1;
  const rest = Math.max(120, usable - fixed);
  let maxLines = 1;
  lengths.forEach((len, i) => {
    if (!isLong[i]) return;
    maxLines = Math.max(maxLines, Math.ceil((len * DECK_PX_PER_CHAR) / Math.max(48, (rest * len) / longTotal - DECK_CELL_PAD_PX)));
  });
  return Math.max(DECK_ROW_MIN_PX, 20 + maxLines * 24);
}

function splitTextForDeck(rawBody: string, maxLines = 14, charsPerLine = 54): string[] {
  const body = rawBody.trim();
  if (!body) return [];
  const rawParagraphs = body.split(/\n+/).map(p => p.trim()).filter(Boolean);
  const paragraphs: string[] = [];
  for (const para of rawParagraphs) {
    const est = Math.ceil(labelVisualLength(para) / charsPerLine);
    if (est <= maxLines) {
      paragraphs.push(para);
      continue;
    }
    const sentences = para.split(/(?<=[。；;！？.!?])\s*/).filter(Boolean);
    let buf = '';
    for (const sent of sentences) {
      const candidate = buf ? `${buf} ${sent}` : sent;
      if (buf && Math.ceil(labelVisualLength(candidate) / charsPerLine) > maxLines) {
        paragraphs.push(buf);
        buf = sent;
      } else {
        buf = candidate;
      }
    }
    if (buf) paragraphs.push(buf);
  }

  const chunks: string[] = [];
  let cur: string[] = [];
  let curLines = 0;
  for (const para of paragraphs) {
    const lines = Math.max(1, Math.ceil(labelVisualLength(para) / charsPerLine));
    if (cur.length > 0 && curLines + lines + 0.5 > maxLines) {
      chunks.push(cur.join('\n\n'));
      cur = [para];
      curLines = lines;
    } else {
      cur.push(para);
      curLines += lines + (cur.length > 1 ? 0.5 : 0);
    }
  }
  if (cur.length > 0) chunks.push(cur.join('\n\n'));
  return chunks;
}

function splitLogExcerptForDeck(
  block: ResolvedBlock,
  maxVisualLines = DECK_LOG_LINES,
): ResolvedBlock[] {
  const log = (block.data ?? {}) as LogExcerptBlockData;
  const lines = log.lines ?? [];
  if (lines.length === 0) return [];

  const chunks: LogExcerptBlockData['lines'][] = [];
  let cur: NonNullable<LogExcerptBlockData['lines']> = [];
  let usedLines = 0;

  const estLinesOf = (entry: NonNullable<LogExcerptBlockData['lines']>[number]): number => {
    const prefixLen =
      (entry.at !== undefined ? 18 : 0) +
      (entry.level ? 8 : 0) +
      (entry.service || entry.host ? labelVisualLength(entry.service || entry.host || '') + 2 : 0);
    const bodyChars = Math.max(40, 108 - prefixLen);
    return Math.max(1, Math.ceil(labelVisualLength(entry.line ?? '') / bodyChars));
  };
  for (const entry of lines) {
    const estLines = estLinesOf(entry);

    if (cur.length > 0 && usedLines + estLines > maxVisualLines) {
      chunks.push(cur);
      cur = [entry];
      usedLines = estLines;
    } else {
      cur.push(entry);
      usedLines += estLines;
    }
  }
  if (cur.length > 0) chunks.push(cur);

  // Even the chunks out so a continuation slide is not a near-empty tail.
  if (chunks.length > 1) {
    const total = chunks.reduce((sum, c) => sum + (c ?? []).reduce((n, e) => n + estLinesOf(e), 0), 0);
    const target = Math.ceil(total / chunks.length);
    const even: LogExcerptBlockData['lines'][] = [];
    let part: NonNullable<LogExcerptBlockData['lines']> = [];
    let used = 0;
    for (const entry of lines) {
      const est = estLinesOf(entry);
      if (part.length > 0 && used + est > target && even.length < chunks.length - 1) {
        even.push(part);
        part = [];
        used = 0;
      }
      part.push(entry);
      used += est;
    }
    if (part.length > 0) even.push(part);
    if (even.length === chunks.length && even.every(c => (c ?? []).reduce((n, e) => n + estLinesOf(e), 0) <= maxVisualLines)) {
      chunks.splice(0, chunks.length, ...even);
    }
  }

  return chunks.map(chunkLines => ({
    ...block,
    truncated: false,
    data: { ...log, lines: chunkLines, total: undefined },
  }));
}

/** Divider pages only pay off when there are several chapters averaging at least three pages each. */
export function shouldUseSectionDividers(pagesPerSection: number[]): boolean {
  if (pagesPerSection.length < 2) return false;
  const total = pagesPerSection.reduce((sum, n) => sum + n, 0);
  return total / pagesPerSection.length >= SECTION_DIVIDER_MIN_AVG_PAGES;
}

interface SlicedBlockResult {
  block: ResolvedBlock;
  /** Height the rows were budgeted against (see deckRowSpace). */
  rowSpace?: number;
  shownRows: number;
  totalRows: number;
  allRowSummaries: { title: string; body: string }[];
}

const DECK_COMPARISON_CARDS = 9;
const HERO_MAX_ITEMS = 4;
const HERO_MAX_VALUE_LENGTH = 16;

/**
 * A slide holding only a few short key-value facts or before/after pairs reads as an empty table;
 * as large cards it fills the slide the way a KPI row does.
 */
function heroKpisFor(block: ResolvedBlock, t: ReturnType<typeof createReportTranslator>): ReportKpi[] | undefined {
  if (block.type === 'comparison') {
    const items = ((block.data ?? {}) as ComparisonBlockData).items ?? [];
    if (items.length === 0 || items.length > HERO_MAX_ITEMS) return undefined;
    return items.map(item => {
      const before = formatDocMetric(item.before?.value, item.before?.unit, t.isEn, '—', t.isTraditional);
      const tone = item.tone === 'ok' || item.tone === 'bad' ? item.tone : 'neutral';
      return {
        label: (item.label_key ? t.tr(item.label_key, undefined, item.label) : item.label) || '—',
        value: formatDocMetric(item.after?.value, item.after?.unit, t.isEn, '—', t.isTraditional),
        compare: [`${t.tr('doc.table.before')} ${before}`, item.change !== undefined ? formatRelativePercent(item.change) : '']
          .filter(Boolean)
          .join(' · '),
        tone,
      };
    });
  }
  if (block.type === 'kv') {
    const pairs = ((block.data ?? {}) as KvBlockData).pairs ?? [];
    if (pairs.length === 0 || pairs.length > HERO_MAX_ITEMS) return undefined;
    const kpis = pairs.map(pair => ({
      label: (pair.label_key ? t.tr(pair.label_key, undefined, pair.key) : pair.key) || '—',
      value: pair.field ? formatDocMetric(pair.field.value, pair.field.unit, t.isEn, '—', t.isTraditional) : formatPercentLiteral(pair.text || '—'),
      compare: '',
      tone: 'neutral' as const,
    }));
    return kpis.every(kpi => labelVisualLength(kpi.value) <= HERO_MAX_VALUE_LENGTH) ? kpis : undefined;
  }
  return undefined;
}

function formatCellSummary(
  val: unknown,
  colKey: string,
  row: Record<string, unknown>,
  t: ReturnType<typeof createReportTranslator>,
  tz: string,
  opts: { isActionItems?: boolean; isDisposal?: boolean } = {},
): string {
  if (opts.isActionItems && colKey === 'type' && (val === null || val === undefined || val === '')) {
    return t.tr('pages.postmortem.noActionType');
  }
  if (val === null || val === undefined || val === '') return '—';
  if ((colKey === 'at' || (opts.isDisposal && colKey === 'finished_at')) && (typeof val === 'number' || typeof val === 'string')) {
    return formatAbsDateTime(val, tz) || '—';
  }
  if (typeof val === 'number') {
    if (colKey === 'error_rate') return formatDocMetric(val, val > 1 ? '%' : 'ratio', t.isEn, '—', t.isTraditional);
    if (colKey === 'p99_seconds') return formatDocMetric(val, 's', t.isEn, '—', t.isTraditional);
    return formatDocMetric(val, undefined, t.isEn, '—', t.isTraditional);
  }
  if (typeof val === 'boolean') return t.tr(val ? 'table.yes' : 'table.no');
  const raw = formatPercentLiteral(String(val));
  const lower = raw.toLowerCase();
  if (opts.isActionItems && colKey === 'type') {
    return t.lookup(`pages.postmortem.actionTypes.${lower}`) ?? raw;
  }
  if (opts.isActionItems && colKey === 'due') {
    return isActionItemOverdue(raw, row.status, tz)
      ? `${raw} (${t.tr('pages.postmortem.overdue')})`
      : raw;
  }
  if (opts.isDisposal && colKey === 'kind') {
    return t.lookup(`pages.postmortem.disposalKinds.${lower}`) ?? raw;
  }
  if (colKey === 'status' || colKey === 'previous_status' || colKey === 'change' || colKey === 'severity') {
    const mapped =
      t.lookup(`table.values.${lower}`) ??
      t.lookup(`doc.statuses.${lower}`) ??
      t.lookup(`evidence.state.${lower}`);
    return mapped ?? raw;
  }
  return raw;
}

function sliceBlockForDeck(
  block: ResolvedBlock,
  maxRows: number,
  t: ReturnType<typeof createReportTranslator>,
  tz: string,
  captioned = false,
): SlicedBlockResult {
  const sliced = sliceRowsForDeck(block, maxRows, t, tz, deckRowSpace(block, captioned));
  return { ...sliced, rowSpace: deckRowSpace(block, captioned) };
}

function sliceRowsForDeck(
  block: ResolvedBlock,
  maxRows: number,
  t: ReturnType<typeof createReportTranslator>,
  tz: string,
  rowSpace: number,
): SlicedBlockResult {
  const data = block.data ?? {};

  if (block.type === 'table') {
    const tbl = data as TableBlockData;
    const cols = tbl.columns ?? [];
    const rows = tbl.rows ?? [];
    const isActionItems = isPostmortemActionItemsTable(block.key, cols);
    const isDisposal = isPostmortemDisposalTable(block.key, cols);
    const headerLengths = cols.map(col =>
      labelVisualLength(col.label || t.tr(`table.columns.${col.key}`, undefined, col.key)),
    );
    const rowHeights = rows.slice(0, maxRows).map(row =>
      estimateTableRowHeightPx(
        row,
        cols,
        (val, colKey) => formatCellSummary(val, colKey, row, t, tz, { isActionItems, isDisposal }),
        headerLengths,
      ),
    );
    const shownRows = estimateSlideRowLimit(rowHeights, maxRows, rowSpace);
    const totalRows = Math.max(rows.length, typeof tbl.total === 'number' ? tbl.total : 0);
    const allRowSummaries = rows.map((row, idx) => {
      const firstKey = cols[0]?.key;
      const title = firstKey
        ? formatCellSummary(row[firstKey], firstKey, row, t, tz, { isActionItems, isDisposal })
        : `#${idx + 1}`;
      const bodyParts = cols.slice(1).map(col => {
        const pmLabel = isActionItems || isDisposal ? t.lookup(`pages.postmortem.columns.${col.key}`) : undefined;
        const label = pmLabel || col.label || t.tr(`table.columns.${col.key}`, undefined, col.key);
        return `${label}: ${formatCellSummary(row[col.key], col.key, row, t, tz, { isActionItems, isDisposal })}`;
      });
      return { title, body: bodyParts.join(' · ') || title };
    });
    return {
      block: {
        ...block,
        truncated: false,
        data: { ...tbl, rows: rows.slice(0, shownRows), total: undefined },
      },
      shownRows,
      totalRows,
      allRowSummaries,
    };
  }

  if (block.type === 'ranking') {
    const rank = data as RankingBlockData;
    const items = rank.items ?? [];
    const rowHeights = items.slice(0, maxRows).map(item => {
      if ('object' in item || 'ranks' in item) {
        const cand = item as RcaCandidateItem;
        // Object, status and reason columns split the table roughly 1 : 1 : 2.
        const lines = Math.max(wrappedLines(cand.object ?? '', 216), wrappedLines(cand.reason ?? '', 400));
        return Math.max(DECK_ROW_MIN_PX, 20 + lines * 24);
      }
      return Math.max(DECK_ROW_MIN_PX, 20 + wrappedLines((item as ValueRankingItem).label ?? '', 560) * 24);
    });
    const shownRows = estimateSlideRowLimit(rowHeights, maxRows, rowSpace);
    const totalRows = Math.max(items.length, typeof rank.total === 'number' ? rank.total : 0);
    const allRowSummaries = items.map(item => {
      if ('object' in item || 'ranks' in item) {
        const cand = item as RcaCandidateItem;
        const stKey = cand.status === 'adopted' ? 'ranking.adopted' : cand.status === 'excluded' ? 'ranking.excluded' : 'ranking.undecided';
        const stLabel = t.tr(stKey);
        return {
          title: cand.object || t.tr('blocks.unknown'),
          body: cand.reason ? `${stLabel} · ${cand.reason}` : stLabel,
        };
      }
      const valItem = item as ValueRankingItem;
      return {
        title: valItem.label,
        body: formatDocMetric(valItem.value, valItem.unit, t.isEn, '—', t.isTraditional),
      };
    });
    return {
      block: {
        ...block,
        truncated: false,
        data: { ...rank, items: items.slice(0, shownRows), total: undefined },
      },
      shownRows,
      totalRows,
      allRowSummaries,
    };
  }

  if (block.type === 'comparison') {
    const cmp = data as ComparisonBlockData;
    const items = cmp.items ?? [];
    // Comparison cards sit three to a row on a slide: three rows fit under a caption.
    const shownRows = Math.min(items.length, DECK_COMPARISON_CARDS);
    const totalRows = items.length;
    const allRowSummaries = items.map(item => ({
      title: (item.label_key ? t.tr(item.label_key, undefined, item.label) : item.label) || '—',
      body: `${formatDocMetric(item.before?.value, item.before?.unit, t.isEn, '—', t.isTraditional)} → ${formatDocMetric(item.after?.value, item.after?.unit, t.isEn, '—', t.isTraditional)}`,
    }));
    return {
      block: { ...block, truncated: false, data: { ...cmp, items: items.slice(0, shownRows) } },
      shownRows,
      totalRows,
      allRowSummaries,
    };
  }

  if (block.type === 'timeline') {
    const tl = data as TimelineBlockData;
    const events = tl.events ?? [];
    // Timeline events use their own paginated canvas, including their provenance.
    const totalRows = Math.max(events.length + (tl.omitted ?? 0), tl.total ?? 0);
    return { block, shownRows: events.length, totalRows, allRowSummaries: [] };
  }

  if (block.type === 'checklist') {
    const cl = data as ChecklistBlockData;
    const items = cl.items ?? [];
    const rowHeights = items.slice(0, maxRows).map(item => {
      const txt = (item.label_key ? t.tr(item.label_key, item.label_params, item.text) : item.text) ?? '';
      return Math.max(DECK_ROW_MIN_PX, 20 + wrappedLines(txt, 760) * 24);
    });
    const shownRows = estimateSlideRowLimit(rowHeights, maxRows, rowSpace);
    const totalRows = items.length;
    const allRowSummaries = items.map(item => {
      const res = item.result === 'pass' || item.result === 'fail' ? item.result : 'unknown';
      return {
        title: t.tr(`${block.key === 'verification' ? 'refutation' : 'checklist'}.${res}`),
        body: (item.label_key ? t.tr(item.label_key, item.label_params, item.text) : item.text) || '—',
      };
    });
    return {
      block: { ...block, truncated: false, data: { ...cl, items: items.slice(0, shownRows) } },
      shownRows,
      totalRows,
      allRowSummaries,
    };
  }

  if (block.type === 'action_list') {
    const al = data as ActionListBlockData;
    const items = al.items ?? [];
    const rowHeights = items.slice(0, maxRows).map(item => {
      return Math.max(64, 40 + wrappedLines(item.title ?? '', 760) * 24);
    });
    const shownRows = estimateSlideRowLimit(rowHeights, maxRows, rowSpace);
    const totalRows = items.length;
    const allRowSummaries = items.map(item => {
      const kind = item.kind === 'read_only' || item.kind === 'approval' ? item.kind : 'manual';
      return {
        title: t.tr(`actions.kind.${kind}`),
        body: item.title,
      };
    });
    return {
      block: { ...block, truncated: false, data: { ...al, items: items.slice(0, shownRows) } },
      shownRows,
      totalRows,
      allRowSummaries,
    };
  }

  if (block.type === 'kv') {
    const kv = data as KvBlockData;
    const pairs = kv.pairs ?? [];
    const rowHeights = pairs.slice(0, maxRows).map(pair => {
      const valText = pair.field ? formatDocMetric(pair.field.value, pair.field.unit, t.isEn, '—', t.isTraditional) : pair.text || '';
      return Math.max(DECK_ROW_MIN_PX, 24 + wrappedLines(valText, 880) * 24);
    });
    const shownRows = estimateSlideRowLimit(rowHeights, maxRows, rowSpace);
    const totalRows = pairs.length;
    const allRowSummaries = pairs.map(pair => ({
      title: (pair.label_key ? t.tr(pair.label_key, undefined, pair.key) : pair.key) || '—',
      body: pair.field ? formatDocMetric(pair.field.value, pair.field.unit, t.isEn, '—', t.isTraditional) : formatPercentLiteral(pair.text || '—'),
    }));
    return {
      block: { ...block, truncated: false, data: { ...kv, pairs: pairs.slice(0, shownRows) } },
      shownRows,
      totalRows,
      allRowSummaries,
    };
  }

  if (block.type === 'waterfall') {
    const wf = data as WaterfallBlockData;
    const rows = wf.rows ?? [];
    const rowHeights = rows.slice(0, maxRows).map(row => {
      const name = [row.service, row.operation || row.label].filter(Boolean).join(' · ');
      return Math.max(DECK_ROW_MIN_PX, 20 + wrappedLines(name, 540) * 24);
    });
    const shownRows = estimateSlideRowLimit(rowHeights, maxRows, rowSpace);
    const totalRows = Math.max(rows.length, typeof wf.total === 'number' ? wf.total : 0);
    const allRowSummaries = rows.map(row => ({
      title: [row.service, row.operation || row.label].filter(Boolean).join(' · ') || String(row.id ?? 'span'),
      body: formatDocMetric(row.duration_ms, 'ms', t.isEn, '—', t.isTraditional),
    }));
    return {
      block: {
        ...block,
        truncated: false,
        data: { ...wf, rows: rows.slice(0, shownRows), total: undefined },
      },
      shownRows,
      totalRows,
      allRowSummaries,
    };
  }

  if (block.type === 'log_excerpt') {
    const log = data as LogExcerptBlockData;
    const lines = log.lines ?? [];
    const shownRows = Math.min(lines.length, DECK_LOG_LINES);
    const totalRows = Math.max(lines.length, typeof log.total === 'number' ? log.total : 0);
    return {
      block: {
        ...block,
        truncated: false,
        data: { ...log, lines: lines.slice(0, shownRows), total: undefined },
      },
      shownRows,
      totalRows,
      allRowSummaries: [],
    };
  }

  if (block.type === 'stats') {
    const st = data as StatsBlockData;
    const items = st.items ?? [];
    const shownRows = Math.min(items.length, maxRows);
    const totalRows = items.length;
    const allRowSummaries = items.map(item => ({
      title: (item.label_key ? t.tr(item.label_key, item.label_params, item.label) : item.label) || item.pick,
      body: formatDocMetric(item.value, item.unit, t.isEn, '—', t.isTraditional),
    }));
    return {
      block: { ...block, truncated: false, data: { ...st, items: items.slice(0, shownRows) } },
      shownRows,
      totalRows,
      allRowSummaries,
    };
  }

  if (block.type === 'callout') {
    const callout = data as CalloutBlockData;
    const pts = callout.points ?? [];
    const hasContent = Boolean(block.title?.trim() || pts.length > 0);
    const shownRows = hasContent ? Math.max(1, Math.min(pts.length, maxRows)) : 0;
    const totalRows = hasContent ? Math.max(1, pts.length) : 0;
    return {
      block: { ...block, truncated: false, data: { ...callout, points: pts.slice(0, maxRows) } },
      shownRows,
      totalRows,
      allRowSummaries: [],
    };
  }

  if (block.type === 'text') {
    const txt = ((data as TextBlockData).body ?? '').trim();
    const count = txt ? 1 : 0;
    return { block: { ...block, truncated: false }, shownRows: count, totalRows: count, allRowSummaries: [] };
  }

  return { block: { ...block, truncated: false }, shownRows: 1, totalRows: 1, allRowSummaries: [] };
}

export function selectSummaryLeadFigure(doc: ReportDoc): ReportFigure | undefined {
  for (const sec of doc.sections) {
    for (const fig of sec.figures) {
      if (fig.block.type === 'chart' && fig.block.data) {
        const ch = fig.block.data as ChartBlockData;
        const kind = ch.kind ?? 'line';
        if ((kind === 'line' || kind === 'area') && (ch.series?.length ?? 0) > 0) {
          return fig;
        }
      }
    }
  }
  for (const sec of doc.sections) {
    for (const fig of sec.figures) {
      if (fig.block.type === 'sparkline') return fig;
    }
  }
  return undefined;
}

const FULL_ONLY_TABLE_TYPES = new Set(['timeline', 'text', 'scorecard']);
const SECTION_DIVIDER_MIN_AVG_PAGES = 3;

/** Text lines an appendix page holds at 13px, and what a second appendix's heading and table head cost. */
const APPENDIX_PAGE_LINES = 20;
const APPENDIX_HEADING_LINES = 3;
const APPENDIX_CHARS_PER_LINE = 56;

function appendixLines(items: ReportAppendix['items']): number {
  return items.reduce(
    (sum, item) => sum + Math.max(1, Math.ceil((item.body ?? '').length / APPENDIX_CHARS_PER_LINE)) + 0.5,
    0,
  );
}

/** Computes chart SSR render dimensions for every chart in a Deck (single source of truth for print & HTML export). */
/** The blocks a slide would contribute to a board, or null when the slide keeps its own page. */
function boardItemsOf(page: DeckPage): BoardItem[] | null {
  const small = (block: ResolvedBlock) => {
    const h = deckBodyHeight(block, 12);
    return h !== null && h <= BOARD_SMALL_BODY;
  };
  if (page.kind === 'board') {
    return page.cells.map(({ block, title, figure, table, source }) => ({
      block,
      title,
      ...(figure ? { figure } : {}),
      ...(table ? { table } : {}),
      ...(source ? { source } : {}),
    }));
  }
  if (page.kind === 'table') {
    if (page.appendixRef || page.shownRows < page.totalRows || !small(page.table.block)) return null;
    return [
      {
        block: page.table.block,
        title: page.table.caption || page.title,
        ...(page.table.number > 0 ? { table: page.table } : {}),
        ...(page.table.source ? { source: page.table.source } : {}),
      },
    ];
  }
  if (page.kind === 'figure') {
    if (page.figures.length !== 1 || !isCompactChartBlock(page.figures[0].block)) return null;
    const fig = page.figures[0];
    return [{ block: fig.block, title: fig.caption || page.title, figure: fig, source: fig.source }];
  }
  if (page.kind === 'log') {
    if (page.part || !small(page.block)) return null;
    return [{ block: page.block, title: page.title, ...(page.source ? { source: page.source } : {}) }];
  }
  return null;
}

/** Replaces runs of near-empty slides with board slides; slides that cannot share keep their own page. */
function consolidateBoards(pages: DeckPage[], title: string, section: string): DeckPage[] {
  const out: DeckPage[] = [];
  let run: { page: DeckPage; items: BoardItem[] }[] = [];
  const flush = () => {
    if (run.length < 2) {
      out.push(...run.map(entry => entry.page));
      run = [];
      return;
    }
    const owner = new Map<string, DeckPage>();
    for (const entry of run) for (const item of entry.items) owner.set(item.block.key, entry.page);
    for (const result of packBoards(run.flatMap(entry => entry.items))) {
      if (Array.isArray(result)) {
        out.push({ kind: 'board', rhythm: 'dense', title, section, cells: result });
      } else {
        out.push(owner.get(result.block.key)!);
      }
    }
    run = [];
  };
  for (const page of pages) {
    const items = boardItemsOf(page);
    if (items) run.push({ page, items });
    else {
      flush();
      out.push(page);
    }
  }
  flush();
  return out;
}

/**
 * Folds a section that is a single small slide into the previous section's last slide when the two fit
 * on one board; the folded section keeps its agenda entry (pointing at the shared slide) and no pages.
 */
function mergeShortSections(sections: { title: string; pages: DeckPage[] }[]): void {
  const folded = new Set<DeckPage>();
  for (let i = 1; i < sections.length; i += 1) {
    const sec = sections[i];
    if (sec.pages.length !== 1) continue;
    let prevIdx = i - 1;
    while (prevIdx >= 0 && sections[prevIdx].pages.length === 0) prevIdx -= 1;
    if (prevIdx < 0) continue;
    const prev = sections[prevIdx];
    const last = prev.pages[prev.pages.length - 1];
    if (folded.has(last)) continue;
    const lastItems = boardItemsOf(last);
    const ownItems = boardItemsOf(sec.pages[0]);
    if (!lastItems || !ownItems) continue;
    const packed = packBoards([...lastItems, ...ownItems]);
    if (packed.length !== 1 || !Array.isArray(packed[0])) continue;
    const lastTitle = last.kind === 'board' || last.kind === 'table' || last.kind === 'figure' || last.kind === 'log' ? last.title : prev.title;
    const lastSection = last.kind === 'board' || last.kind === 'table' || last.kind === 'figure' || last.kind === 'log' ? last.section : prev.title;
    const board: DeckPage = {
      kind: 'board',
      rhythm: 'dense',
      title: `${lastTitle} · ${sec.title}`,
      section: lastSection,
      cells: packed[0],
    };
    folded.add(board);
    prev.pages[prev.pages.length - 1] = board;
    sec.pages = [];
  }
}

/** Cuts the document into pages. Pure. */
export function buildDeck(doc: ReportDoc, language: string, timezone?: string): Deck {
  const tz = resolveExportTimezone(doc.meta.timezone, timezone);
  const t = createReportTranslator(language);

  const footer: Deck['footer'] = {
    reportNo: doc.cover.reportNo,
    unconfirmed: doc.meta.aiUnconfirmed,
    ...(doc.meta.footerNotice ? { notice: doc.meta.footerNotice } : {}),
  };

  // 1. Cover (anchor: dark, title + metadata only).
  const coverPage: DeckPage = {
    kind: 'cover',
    rhythm: 'anchor',
    cover: doc.cover,
  };

  // 2. Executive Summary / KPI Row (4 KPIs 278×120 + 1184×320 evidence panel with lead trend figure).
  const hasExtraActions = doc.summary.recommendations.length > 2;
  const recommendations = hasExtraActions
    ? []
    : doc.summary.recommendations.map(rec => {
        const riskLabel = t.tr(`doc.summary.risk.${rec.risk}`, undefined, rec.risk);
        const base = t.isEn ? `${rec.text} (${riskLabel})` : `${rec.text}（${riskLabel}）`;
        const metaParts = [rec.owner, rec.due].filter(Boolean);
        return metaParts.length > 0 ? `${base} · ${metaParts.join(' · ')}` : base;
      });

  const noReliableTime = t.tr('pages.postmortem.noReliableTime');
  const leadFigure = selectSummaryLeadFigure(doc);
  const summaryPage: DeckPage = {
    kind: 'summary',
    rhythm: 'dense',
    // A conclusion that only repeats the report name adds nothing once points or KPIs carry the summary.
    conclusion:
      doc.summary.conclusion.trim() === doc.cover.title.trim() &&
      (doc.summary.points.length > 0 || doc.summary.kpis.length > 0)
        ? ''
        : doc.summary.conclusion,
    points: doc.summary.points.slice(0, 2),
    impact: doc.summary.impact,
    recommendations,
    ...(hasExtraActions ? { hasClosingActions: true } : {}),
    kpis: doc.summary.kpis.filter(kpi => kpi.value !== '—' || kpi.compare === noReliableTime).slice(0, 4),
    ...(leadFigure ? { leadFigure } : {}),
  };

  // Determine overflow appendix letter for tables with > 8 rows.
  const hasAppB = doc.appendices.some(a => a.letter === 'B');
  const hasAppD = doc.appendices.some(a => a.letter === 'D');
  const overflowLetter: ReportAppendix['letter'] = !hasAppB ? 'B' : !hasAppD ? 'D' : 'B';
  const createNewOverflowAppendix = !hasAppB || !hasAppD;
  const overflowAppendixRef = t.tr('doc.appendix.prefix', { letter: overflowLetter });
  const overflowTableItems: ReportAppendix['items'] = [];
  const details: Deck['details'] = new Map();
  function detailRows(table: ReportTable, rows: SlicedBlockResult['allRowSummaries']) {
    const prefix = 'T' + (table.number || details.size + 1);
    for (const [i, row] of rows.entries()) {
      const item = { id: prefix + '-' + (i + 1), title: row.title, body: row.body };
      details.set(item, table);
      overflowTableItems.push(item);
    }
  }

  const existingTableAppendixRef = (): string | undefined => {
    const appC = doc.appendices.find(a => a.letter === 'C');
    if (appC) return t.tr('doc.appendix.prefix', { letter: 'C' });
    const appB = doc.appendices.find(a => a.letter === 'B');
    if (appB) return t.tr('doc.appendix.prefix', { letter: 'B' });
    return undefined;
  };

  // 3. Build content slides per section first, then prepend section dividers when >= 2 non-empty sections.
  interface SectionBuild {
    number: string;
    title: string;
    description?: string;
    pages: DeckPage[];
  }
  const builtSections: SectionBuild[] = [];

  for (const section of doc.sections) {
    const sectionLabel = `${section.number} ${section.title}`;
    const secPages: DeckPage[] = [];
    let leadUsed = false;
    const consumedBlockKeys = new Set<string>();

    // a) Figures: pair adjacent narrow figures (576+576, 0 notes); single figure chooses full / bottom-strip / split.
    for (let i = 0; i < section.figures.length; i += 1) {
      const cur = section.figures[i];
      const next = section.figures[i + 1];
      const isNarrow = (fig: ReportFigure) => fig.block.width === 'half' || fig.block.width === 'one-third';

      const following = section.items?.[section.items.findIndex(item => item.kind === 'figure' && item.figure === cur) + 1];
      if (next && isNarrow(cur) && isNarrow(next) && (!section.items || (following?.kind === 'figure' && following.figure === next))) {
        const title = section.title || cur.caption;
        secPages.push({
          kind: 'figure',
          rhythm: 'dense',
          layout: 'pair',
          title,
          section: sectionLabel,
          figures: [cur, next],
          notes: [],
        });
        i += 1;
      } else {
        const title = cur.caption || section.title;
        const derived = deriveFigureNotes(
          cur,
          section.lead,
          leadUsed,
          section.blocks,
          consumedBlockKeys,
          title,
          t,
        );
        leadUsed = derived.usedLead;
        const layout: DeckFigureLayout =
          derived.notes.length === 0
            ? 'full'
            : derived.notes.length <= 2
              ? 'bottom-strip'
              : 'split';
        secPages.push({
          kind: 'figure',
          rhythm: 'dense',
          layout,
          title,
          section: sectionLabel,
          figures: [cur],
          notes: derived.notes,
        });
      }
    }

    // b) Tables: capped by estimated wrapped rows (max 8); full list goes to appendix.
    for (const tbl of section.tables) {
      const sliced = sliceBlockForDeck(tbl.block, DECK_TABLE_ROWS, t, tz, tbl.number > 0);
      if (sliced.shownRows === 0) continue;

      let appendixRef: string | undefined;
      if (sliced.allRowSummaries.length > sliced.shownRows) {
        detailRows(tbl, sliced.allRowSummaries);
        appendixRef = overflowAppendixRef;
      } else if (sliced.totalRows > sliced.shownRows) {
        appendixRef = existingTableAppendixRef();
      }

      const title = tbl.block.takeaway
        ? tbl.caption
        : section.figures.length === 0 && section.tables.length === 1
          ? section.title
          : tbl.caption || section.title;

      const slicedTable: ReportTable = { ...tbl, block: sliced.block };
      const heroKpis = heroKpisFor(sliced.block, t);
      const tableNotes = heroKpis ? [] : deriveTableSummaryNotes(slicedTable, title, section.lead, sliced.totalRows, t);
      secPages.push({
        kind: 'table',
        rhythm: 'dense',
        layout: tableNotes.length > 0 ? 'summary' : 'full',
        ...(heroKpis ? { kpis: heroKpis } : {}),
        title,
        section: sectionLabel,
        table: slicedTable,
        shownRows: sliced.shownRows,
        totalRows: sliced.totalRows,
        rowSpace: sliced.rowSpace,
        ...(tableNotes.length > 0 ? { summaryNotes: tableNotes } : {}),
        truncated: !!tbl.block.truncated,
        completeDetails: !tbl.block.truncated && sliced.allRowSummaries.length === sliced.totalRows,
        ...(appendixRef && { appendixRef }),
      });
    }

    // c) Remaining non-consumed blocks (timeline, checklist, action_list, kv, waterfall, log_excerpt, text, etc.).
    const remainingBlocks = section.blocks.filter(
      b => !consumedBlockKeys.has(b.key) && !(b.state === 'missing' && !b.data),
    );
    for (const block of remainingBlocks) {
      if (block.type === 'text') {
        const chunks = splitTextForDeck(((block.data ?? {}) as TextBlockData).body ?? '');
        if (chunks.length === 0) continue;
        const caption = block.takeaway || block.title || section.title;
        const baseTitle = block.takeaway
          ? block.takeaway
          : secPages.length === 0 && remainingBlocks.length === 1
            ? section.title
            : block.title || section.title;
        chunks.forEach((chunk, cIdx) => {
          const title = chunks.length > 1 ? `${baseTitle} (${cIdx + 1}/${chunks.length})` : baseTitle;
          secPages.push({
            kind: 'table',
            rhythm: 'dense',
            layout: 'full',
            title,
            section: sectionLabel,
            table: {
              number: 0,
              caption,
              block: { ...block, truncated: false, data: { ...(block.data ?? {}), body: chunk } },
            },
            shownRows: 1,
            totalRows: 1,
          });
        });
        continue;
      }

      if (block.type === 'log_excerpt') {
        const logChunks = splitLogExcerptForDeck(block, DECK_LOG_LINES);
        if (logChunks.length === 0) continue;
        const baseTitle = block.takeaway || block.title || section.title;
        const totalParts = logChunks.length;
        logChunks.forEach((chunkBlock, idx) => {
          const partIndex = idx + 1;
          const title = idx > 0 ? `${baseTitle}${t.tr('deck.continuedSuffix')}` : baseTitle;
          secPages.push({
            kind: 'log',
            rhythm: 'dense',
            title,
            section: sectionLabel,
            block: chunkBlock,
            ...(totalParts > 1 ? { part: { index: partIndex, total: totalParts } } : {}),
          });
        });
        continue;
      }

      // Action items the summary and closing pages already state in full would only repeat on a near-empty page.
      if (block.type === 'action_list' && !hasExtraActions && actionsCoveredBySummary(block, doc.summary.recommendations.map(rec => rec.text))) {
        continue;
      }

      const sliced = sliceBlockForDeck(block, DECK_TABLE_ROWS, t, tz);
      if (sliced.shownRows === 0) continue;

      let appendixRef: string | undefined;
      if (sliced.allRowSummaries.length > sliced.shownRows) {
        detailRows({ block, number: 0, caption: block.takeaway || block.title || section.title }, sliced.allRowSummaries);
        appendixRef = overflowAppendixRef;
      } else if (sliced.totalRows > sliced.shownRows) {
        appendixRef = existingTableAppendixRef();
      }

      const caption = block.takeaway || block.title || section.title;
      const title = block.takeaway
        ? block.takeaway
        : secPages.length === 0 && remainingBlocks.length === 1
          ? section.title
          : block.title || section.title;

      const slicedTable: ReportTable = { number: 0, caption, block: sliced.block };
      const heroKpis = heroKpisFor(sliced.block, t);
      const blockNotes = FULL_ONLY_TABLE_TYPES.has(block.type) || heroKpis
        ? []
        : deriveTableSummaryNotes(slicedTable, title, section.lead, sliced.totalRows, t);
      const layout: DeckTableLayout = blockNotes.length > 0 ? 'summary' : 'full';

      secPages.push({
        kind: 'table',
        rhythm: 'dense',
        layout,
        ...(heroKpis ? { kpis: heroKpis } : {}),
        title,
        section: sectionLabel,
        table: slicedTable,
        shownRows: sliced.shownRows,
        totalRows: sliced.totalRows,
        rowSpace: sliced.rowSpace,
        ...(layout === 'summary' ? { summaryNotes: blockNotes } : {}),
        truncated: !!block.truncated,
        completeDetails: !block.truncated && sliced.allRowSummaries.length === sliced.totalRows,
        ...(appendixRef && { appendixRef }),
      });
    }

    // The original reading order is part of the snapshot. Never join plots
    // across an intervening table or reorder a narrative relative to a figure.
    if (section.items) {
      const order = new Map(section.items.map((item, index) => [
        item.kind === 'figure' ? item.figure : item.kind === 'table' ? item.table.block.key : item.block.key, index,
      ]));
      const slot = (p: DeckPage) => p.kind === 'figure' ? order.get(p.figures[0]) : p.kind === 'table'
        ? order.get(p.table.block.key) : p.kind === 'log' ? order.get(p.block.key) : undefined;
      secPages.sort((a, b) => (slot(a) ?? Infinity) - (slot(b) ?? Infinity));
    }

    // d) Small blocks that would each leave a near-empty slide share board slides.
    const consolidated = consolidateBoards(secPages, section.title || sectionLabel, sectionLabel);
    secPages.splice(0, secPages.length, ...consolidated);

    if (secPages.length > 0) {
      builtSections.push({
        number: section.number,
        title: section.title,
        description: section.lead[0],
        pages: secPages,
      });
    }
  }

  const contentPages: DeckPage[] = [];
  const sectionStarts: { number: string; title: string; contentIndex: number }[] = [];
  // Divider pages only pay off when chapters are long; short chapters rely on the agenda and running header.
  const useSectionDividers = shouldUseSectionDividers(builtSections.map(sec => sec.pages.length));

  // Without dividers, a one-slide section whose content is small shares a board with the previous slide.
  if (!useSectionDividers) mergeShortSections(builtSections);

  for (const sec of builtSections) {
    if (sec.pages.length === 0) {
      sectionStarts.push({ number: sec.number, title: sec.title, contentIndex: Math.max(0, contentPages.length - 1) });
      continue;
    }
    const startIdx = contentPages.length;
    if (useSectionDividers) {
      contentPages.push({
        kind: 'section',
        rhythm: 'anchor',
        number: sec.number,
        title: sec.title,
        ...(sec.description ? { description: sec.description } : {}),
      });
    }
    contentPages.push(...sec.pages);
    sectionStarts.push({
      number: sec.number,
      title: sec.title,
      contentIndex: startIdx,
    });
  }

  if (hasExtraActions) {
    const actionsIdx = contentPages.length;
    const actionsTitle = t.tr('deck.actionsTitle');
    contentPages.push({
      kind: 'actions',
      rhythm: 'dense',
      title: actionsTitle,
      items: doc.summary.recommendations,
    });
    sectionStarts.push({
      number: String(doc.sections.length + 1),
      title: actionsTitle,
      contentIndex: actionsIdx,
    });
  }

  // 4. Appendices (split across pages when long; full overflow tables appended here).
  const appendices: ReportAppendix[] = doc.appendices.map(app => ({
    ...app,
    items: [...app.items],
  }));
  if (overflowTableItems.length > 0) {
    if (createNewOverflowAppendix) {
      appendices.push({
        letter: overflowLetter,
        title: t.tr('deck.appendixFullTables'),
        items: overflowTableItems,
      });
    } else {
      const target = appendices.find(a => a.letter === overflowLetter);
      if (target) {
        target.items.push(...overflowTableItems);
      } else {
        appendices.push({
          letter: overflowLetter,
          title: t.tr('deck.appendixFullTables'),
          items: overflowTableItems,
        });
      }
    }
  }

  appendices.sort((a, b) => a.letter.localeCompare(b.letter));
  const appendixPages: DeckPage[] = [];
  const appendixStarts: { letter: string; title: string; appendixPageIndex: number }[] = [];

  for (const app of appendices) {
    if (app.items.length === 0) continue;
    const chunkSize = DECK_TABLE_ROWS;
    appendixStarts.push({
      letter: app.letter,
      title: app.title,
      appendixPageIndex: appendixPages.length,
    });
    const prev = appendixPages[appendixPages.length - 1];
    if (prev && prev.kind === 'appendix' && app.items.length < DECK_TABLE_ROWS) {
      const used =
        appendixLines(prev.items) +
        (prev.more ?? []).reduce((sum, part) => sum + appendixLines(part.items) + APPENDIX_HEADING_LINES, 0);
      if (used + appendixLines(app.items) + APPENDIX_HEADING_LINES <= APPENDIX_PAGE_LINES) {
        prev.more = [...(prev.more ?? []), { appendix: app, items: app.items }];
        appendixStarts[appendixStarts.length - 1].appendixPageIndex = appendixPages.length - 1;
        continue;
      }
    }
    for (let i = 0; i < app.items.length; i += chunkSize) {
      appendixPages.push({
        kind: 'appendix',
        rhythm: 'dense',
        appendix: app,
        items: app.items.slice(i, i + chunkSize),
      });
    }
  }

  // 5. Closing slide (anchor: dark, substantive conclusion + next step).
  const firstRec = doc.summary.recommendations[0];
  const closingNextStep = firstRec
    ? `${firstRec.text}${firstRec.owner ? ` · ${firstRec.owner}` : ''}${firstRec.due ? ` · ${firstRec.due}` : ''}`
    : doc.summary.impact;
  const closingPage: DeckPage = {
    kind: 'closing',
    rhythm: 'anchor',
    title: doc.summary.conclusion || doc.cover.title,
    ...(closingNextStep ? { nextStep: closingNextStep, nextStepKind: firstRec ? 'recommendation' : 'impact' } : {}),
    meta: `${doc.cover.reportNo} · ${doc.cover.version} · ${doc.cover.timestamp.value}`,
    ...(footer.notice ? { notice: footer.notice } : {}),
  };

  // 6. Insert Agenda after summary when total pages >= 8.
  const withoutAgenda: DeckPage[] = [coverPage, summaryPage, ...contentPages, ...appendixPages, closingPage];
  if (withoutAgenda.length >= 8) {
    const contentOffset = 4; // 1=cover, 2=summary, 3=agenda, 4=first content page
    const agendaItems: { number: string; title: string; page: number }[] = sectionStarts.map(sec => ({
      number: sec.number,
      title: sec.title,
      page: contentOffset + sec.contentIndex,
    }));

    if (appendixStarts.length > 0) {
      if (agendaItems.length + appendixStarts.length <= 8) {
        for (const app of appendixStarts) {
          agendaItems.push({
            number: app.letter,
            title: app.title,
            page: contentOffset + contentPages.length + app.appendixPageIndex,
          });
        }
      } else {
        agendaItems.push({
          number: t.tr('deck.appendixShort'),
          title: appendixStarts.map(a => a.title).join(' · '),
          page: contentOffset + contentPages.length,
        });
      }
    }

    return {
      pages: [coverPage, summaryPage, { kind: 'agenda', rhythm: 'anchor', items: agendaItems }, ...contentPages, ...appendixPages, closingPage],
      footer,
      timezone: tz, doc, details, language,
    };
  }

  return {
    doc, details, language, pages: withoutAgenda,
    footer,
    timezone: tz,
  };
}
