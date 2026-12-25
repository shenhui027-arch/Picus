import { formatMetricValue } from './format';
import type { createReportTranslator, ReportTable } from './reportDoc';
import type {
  CompareCardBlockData,
  ResolvedBlock,
  VisualCanvasBlockData,
  WhatIfBlockData,
} from './types';
import {
  buildStyledTable,
  INK_100,
  INK_50,
  INK_70,
  toneHex,
  WARN,
  type DocxFileChild,
  type DocxModule,
  type StyledTableCellInput,
} from './wordStyles';

export type WordTableResult = {
  headers: string[];
  rows: StyledTableCellInput[][];
  rightAlignCols: Set<number>;
  colRatios?: number[];
  note?: string;
};

export type FallbackTableFormatter = (
  tbl: ReportTable,
  t: ReturnType<typeof createReportTranslator>,
  tz: string,
) => WordTableResult | null;

function formatCompareCell(display: unknown, value: unknown, unit?: string): string {
  if (display !== null && display !== undefined && String(display).trim() !== '') return String(display);
  if (value === null || value === undefined || value === '') return '—';
  if (typeof value === 'number') return formatMetricValue(value, unit, '—');
  return String(value);
}

export function formatFrozenGenuiTableForWord(
  tbl: ReportTable,
  t: ReturnType<typeof createReportTranslator>,
  tz: string,
  formatTable: FallbackTableFormatter,
): WordTableResult | null {
  const { block } = tbl;
  const { tr } = t;

  if (block.type === 'visual_canvas') {
    const vc = (block.data ?? {}) as VisualCanvasBlockData;
    if (vc.columns?.length && vc.rows?.length) {
      return formatTable(
        { ...tbl, block: { ...block, type: 'table', data: { columns: vc.columns, rows: vc.rows, total: vc.total } } },
        t,
        tz,
      );
    }
    const notes = vc.summary_notes ?? [];
    if (notes.length > 0) {
      return {
        headers: [tr('table.columns.name'), tr('chart.table.value')],
        rows: notes.map(n => [{ text: n.field, color: INK_70 }, { text: n.value }]),
        rightAlignCols: new Set<number>(),
        colRatios: [30, 70],
        note: vc.caption,
      };
    }
    return null;
  }

  if (block.type === 'compare_card') {
    const cc = (block.data ?? {}) as CompareCardBlockData;
    const items = cc.items ?? [];
    if (items.length > 0) {
      const hasDelta = items.some(it => it.delta !== undefined && it.delta !== null && String(it.delta).trim() !== '');
      const headers = [
        tr('chart.table.metric'),
        cc.left_label || tr('frozenGenui.compareCard.leftDefault'),
        cc.right_label || tr('frozenGenui.compareCard.rightDefault'),
        ...(hasDelta ? [tr('blocks.delta')] : []),
      ];
      const rows: StyledTableCellInput[][] = items.map(it => {
        const left = formatCompareCell(it.left_display, it.left, it.unit);
        const right = formatCompareCell(it.right_display, it.right, it.unit);
        const row: StyledTableCellInput[] = [
          { text: it.label },
          { text: left, color: left === '—' ? INK_50 : INK_70 },
          { text: right, bold: right !== '—', color: right === '—' ? INK_50 : INK_100 },
        ];
        if (hasDelta) {
          const d = it.delta !== null && it.delta !== undefined && String(it.delta).trim() !== '' ? String(it.delta) : '—';
          row.push({ text: d, color: d === '—' ? INK_50 : toneHex(it.tone), bold: d !== '—' });
        }
        return row;
      });
      return {
        headers,
        rows,
        rightAlignCols: new Set(hasDelta ? [1, 2, 3] : [1, 2]),
        colRatios: hasDelta ? [34, 22, 22, 22] : [44, 28, 28],
        note: cc.summary,
      };
    }
    if (cc.columns?.length && cc.rows?.length) {
      return formatTable(
        { ...tbl, block: { ...block, type: 'table', data: { columns: cc.columns, rows: cc.rows, total: cc.total } } },
        t,
        tz,
      );
    }
    return null;
  }

  if (block.type === 'what_if') {
    const wi = (block.data ?? {}) as WhatIfBlockData;
    const isAdjusted = wi.assumption_source === 'user_adjusted';
    const note =
      wi.assumption_note ||
      tr(isAdjusted ? 'frozenGenui.whatIf.userAdjustedBadge' : 'frozenGenui.whatIf.originalReplyBadge');
    if (wi.columns?.length && wi.rows?.length) {
      const parsed = formatTable(
        { ...tbl, block: { ...block, type: 'table', data: { columns: wi.columns, rows: wi.rows, total: wi.total } } },
        t,
        tz,
      );
      if (parsed) {
        return { ...parsed, note: [note, parsed.note].filter(Boolean).join(' · ') };
      }
    }
    const active = isAdjusted ? (wi.adjusted ?? wi.baseline) : (wi.baseline ?? wi.adjusted);
    const rows: StyledTableCellInput[][] = [];
    for (const ctrl of active?.controls ?? []) {
      const val =
        ctrl.display ??
        (ctrl.value === null || ctrl.value === undefined ? '—' : formatMetricValue(ctrl.value, ctrl.unit, '—'));
      const detail = isAdjusted && ctrl.changed && ctrl.baseline_display ? `${ctrl.baseline_display} → ${val}` : val;
      rows.push([
        { text: tr('frozenGenui.whatIf.parameterCol'), color: INK_70 },
        { text: ctrl.label || ctrl.key },
        { text: detail, bold: Boolean(ctrl.changed), color: ctrl.changed ? WARN : INK_100 },
      ]);
    }
    for (const m of active?.metrics ?? []) {
      const val =
        m.display ??
        (m.value === null || m.value === undefined ? '—' : formatMetricValue(m.value, m.unit, '—'));
      rows.push([
        { text: tr('frozenGenui.whatIf.outputsTitle'), color: INK_70 },
        { text: m.label },
        { text: val, bold: val !== '—', color: val === '—' ? INK_50 : INK_100 },
      ]);
    }
    if (rows.length > 0) {
      return {
        headers: [tr('table.columns.category'), tr('chart.table.metric'), tr('chart.table.value')],
        rows,
        rightAlignCols: new Set([2]),
        colRatios: [20, 44, 36],
        note,
      };
    }
    return null;
  }

  return null;
}

export function buildFrozenGenuiWordElements(
  docx: DocxModule,
  block: ResolvedBlock,
  t: ReturnType<typeof createReportTranslator>,
  tz: string,
  contentWidthTwips: number,
  formatTable: FallbackTableFormatter,
): DocxFileChild[] {
  const out: DocxFileChild[] = [];
  const parsed = formatFrozenGenuiTableForWord({ number: 0, caption: block.title || '', block }, t, tz, formatTable);
  if (!parsed) return out;
  if (parsed.note && block.type === 'what_if') {
    const isAdjusted = (block.data as WhatIfBlockData | undefined)?.assumption_source === 'user_adjusted';
    out.push(
      new docx.Paragraph({
        spacing: { before: 20, after: 40 },
        children: [
          new docx.TextRun({
            text: parsed.note,
            bold: true,
            size: 18,
            color: isAdjusted ? WARN : INK_70,
          }),
        ],
      }),
    );
  }
  out.push(
    buildStyledTable(docx, {
      headers: parsed.headers,
      rows: parsed.rows,
      rightAlignCols: parsed.rightAlignCols,
      colRatios: parsed.colRatios,
      contentWidthTwips,
    }),
  );
  if (parsed.note && block.type !== 'what_if') {
    out.push(
      new docx.Paragraph({
        spacing: { before: 30, after: 40 },
        children: [new docx.TextRun({ text: parsed.note, size: 17, color: INK_50 })],
      }),
    );
  }
  return out;
}
