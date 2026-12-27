import { slots } from './deckTemplates';
import { tableParts } from './pptxLayout';
import { labelVisualLength } from '../../ui/chart/buildOption';
import { blockSheet, type Translator } from './pptxContent';
import { frozenWhatIf } from './format';
import type { ReportKpi, ReportTable } from './reportDoc';
import type { LogExcerptBlockData, ResolvedBlock, WhatIfBlockData } from './types';

export const DECK_TABLE_ROWS = 8;
export const DECK_LOG_LINES = 17;

// These are editorial preview limits, independent of physical pagination.
// The compositor measures actual cells and applies the chosen template once.
const previews = {
  table: ['rows', 5], ranking: ['items', 5], waterfall: ['rows', 6],
  comparison: ['items', DECK_TABLE_ROWS], stats: ['items', DECK_TABLE_ROWS],
  checklist: ['items', 7], action_list: ['items', 4], kv: ['pairs', 7],
  compare_card: ['items', DECK_TABLE_ROWS], visual_canvas: ['rows', 5], what_if: ['rows', 6],
} as const;

type Rows = Partial<Record<'rows' | 'items' | 'pairs' | 'events' | 'points', unknown[]>> & {
  total?: number; omitted?: number; partial?: boolean;
};

export function previewRows(table: ReportTable, t: Translator, zone: string) {
  const { block } = table;
  const missing = block.state === 'missing';
  const data = (missing ? {} : block.data ?? {}) as Rows;
  if (block.type === 'what_if') {
    const { count } = frozenWhatIf(data as WhatIfBlockData);
    // Keep parameters and results together. Physical pagination belongs to
    // the compositor; sampling the fallback rows would duplicate the scenario.
    if (count) return {
      table, shownRows: count, totalRows: count, received: count, truncated: !!block.truncated,
      incomplete: !!block.truncated || !!data.partial || block.state === 'partial', completeDetails: false,
    };
  }
  const preview = previews[block.type as keyof typeof previews];
  // Narrative points and timeline events are paginated in the body, never sampled.
  const rows = preview ? data[preview[0]] : block.type === 'timeline' ? data.events
    : block.type === 'callout' ? data.points : undefined;
  const received = missing ? 0 : rows?.length ?? (preview || block.type === 'timeline' ? 0 : 1);
  // A whole table that fits a standard sheet needs no second copy in the appendix.
  const candidate = block.type === 'table' && received > previews.table[1] && received <= DECK_TABLE_ROWS
    ? blockSheet(table, t, zone) : null;
  const showTable = candidate && tableParts(candidate, slots.table.full, []).length === 1;
  const shownRows = preview && !showTable ? Math.min(received, preview[1]) : received;
  const totalRows = Math.max(received + (data.omitted ?? 0), data.total ?? 0, received);
  const truncated = !!block.truncated || totalRows > received;
  const hasDetails = shownRows < received;
  const incomplete = missing || truncated || !!data.partial || block.state === 'partial';
  let body = block;
  if (missing) body = { ...block, data: undefined, takeaway: undefined };
  else if (hasDetails && rows) {
    // Only the original table knows the source total. The preview carries
    // an explicit truncation flag on the page, avoiding "5 of 5" captions.
    body = { ...block, truncated: false, data: { ...data, [preview[0]]: rows.slice(0, shownRows), total: undefined } };
  }
  return {
    table: body === block ? table : { ...table, block: body }, shownRows, totalRows, truncated,
    received, incomplete, completeDetails: hasDetails && !incomplete,
  };
}

// Short attributes can use the same values as their native table. Keep
// comparisons intact so their before, after and delta columns stay together.
export function heroKpis(table: ReportTable, t: Translator, zone: string): ReportKpi[] | undefined {
  if (table.block.type !== 'kv') return;
  const rows = blockSheet(table, t, zone)?.rows;
  if (!rows?.length || rows.length > 4 || rows.some(([, value]) => labelVisualLength(value.text) > 16)) return;
  return rows.map(([key, value]) => ({ label: key.text, value: value.text, compare: '', tone: 'neutral' }));
}

// Keep a log entry intact, and balance continuation counts. A wrapped entry
// may still take multiple physical lines in the selected template.
export function logChunks(block: ResolvedBlock): ResolvedBlock[] {
  const data = (block.data ?? {}) as LogExcerptBlockData;
  const lines = data.lines ?? [];
  const truncated = !!block.truncated || (data.total ?? 0) > lines.length;
  if (lines.length <= DECK_LOG_LINES) return [truncated ? { ...block, truncated } : block];
  const count = Math.ceil(lines.length / DECK_LOG_LINES);
  return Array.from({ length: count }, (_, i) => ({
    ...block, truncated, data: { ...data, total: undefined,
      lines: lines.slice(Math.floor(i * lines.length / count), Math.floor((i + 1) * lines.length / count)) },
  }));
}
