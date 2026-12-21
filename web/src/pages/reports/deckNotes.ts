import type {
  ActionListBlockData,
  ChartBlockData,
  ChecklistBlockData,
  RankingBlockData,
  RcaCandidateItem,
  ResolvedBlock,
  TableBlockData,
  TopologyBlockData,
  ValueRankingItem,
  WaterfallBlockData,
} from './types';
import { createReportTranslator, formatDocMetric, type ReportFigure, type ReportSummary, type ReportTable } from './reportDoc';

function normTitle(text: string): string {
  return text.replace(/[。.;；!！\s]+/g, ' ').trim().toLowerCase();
}

// Only a complete, ordered match can replace a short list. A reference,
// instruction or different risk level still needs its own visible source.
export function actionsCoveredBySummary(block: ResolvedBlock, recommendations: ReportSummary['recommendations']): boolean {
  const items = (block.data as ActionListBlockData | undefined)?.items ?? [];
  if (!items.length || items.length > 2 || block.truncated || block.state !== 'ok' || block.refs?.length || block.takeaway) return false;
  let from = 0;
  return items.every(item => {
    if (!item.title?.trim() || item.command || item.path || item.request_id !== undefined || item.refs?.length) return false;
    const match = recommendations.findIndex((rec, i) => i >= from && rec.text === item.title.trim() && rec.risk === item.kind);
    from = match + 1;
    return match >= 0;
  });
}

function pushNote(notes: string[], candidate: string, pageTitle: string, limit = 3) {
  const clean = candidate.replace(/\s+/g, ' ').trim();
  if (!clean || notes.length >= limit) return;
  const norm = normTitle(clean);
  if (norm === normTitle(pageTitle)) return;
  if (notes.some(n => normTitle(n) === norm)) return;
  notes.push(clean);
}

export function deriveFigureNotes(
  fig: ReportFigure,
  sectionLead: string[],
  pageTitle: string,
  t: ReturnType<typeof createReportTranslator>,
): string[] {
  const notes: string[] = [];
  const block = fig.block;
  if (block.state === 'missing' || block.truncated) return notes;
  for (const line of sectionLead) pushNote(notes, line, pageTitle);
  // The reading rail is optional. It may quote this figure, but it never
  // owns a neighbouring text, callout or key/value block.
  if (notes.length < 3 && (block.type === 'chart' || block.type === 'sparkline')) {
    const chart = (block.data ?? {}) as ChartBlockData;
    if (chart.coverage?.partial) return notes;
    if (chart.highlight?.text) {
      pushNote(notes, chart.highlight.text, pageTitle);
    }
    if (chart.threshold && chart.threshold.state === 'ok' && typeof chart.threshold.value === 'number') {
      pushNote(
        notes,
        t.tr('deck.noteThreshold', {
          value: formatDocMetric(chart.threshold.value, chart.threshold.unit || chart.unit, t.isEn, '—', t.isTraditional),
        }),
        pageTitle,
      );
    }
    if (chart.series && chart.series.length > 0) {
      for (const s of chart.series.slice(0, 2)) {
        if (notes.length >= 3) break;
        if (!s.points.length || s.coverage?.partial || (chart.series.length > 1 && !s.label) ||
            !s.points.every(([, v]) => Number.isFinite(v))) continue;
        const peak = s.points.reduce((max, [, v]) => Math.max(max, v!), -Infinity);
        const latest = s.points.at(-1)![1];
        const unit = s.unit || chart.unit;
        const name = s.label || block.subject?.metric || fig.caption;
        pushNote(
          notes,
          t.tr('deck.notePeakLatest', {
            name,
            peak: formatDocMetric(peak, unit, t.isEn, '—', t.isTraditional),
            latest: formatDocMetric(latest, unit, t.isEn, '—', t.isTraditional),
          }),
          pageTitle,
        );
      }
    } else if (chart.categories?.length && chart.categories.every(c => Number.isFinite(c.value)) &&
        new Set(chart.categories.map(c => c.unit || chart.unit)).size === 1) {
      let best = chart.categories[0];
      for (const c of chart.categories) {
        if (c.value > best.value) best = c;
      }
      pushNote(
        notes,
        t.tr('deck.noteTopCategory', {
          name: best.label,
          value: formatDocMetric(best.value, best.unit || chart.unit, t.isEn, '—', t.isTraditional),
          count: chart.categories.length,
        }),
        pageTitle,
      );
    }
  } else if (notes.length < 3 && block.type === 'topology') {
    const topo = (block.data ?? {}) as TopologyBlockData;
    const nodes = topo.nodes ?? [];
    const edges = topo.edges ?? [];
    const abnormal = nodes.filter(n => n.status === 'bad' || n.status === 'warn' || n.highlight);
    if (abnormal.length > 0) {
      pushNote(
        notes,
        t.tr('deck.noteAbnormalNodes', { nodes: abnormal.slice(0, 3).map(n => n.name).join(', ') }),
        pageTitle,
      );
    }
    if (nodes.length > 0) {
      pushNote(
        notes,
        t.tr('deck.noteTopologySummary', { nodes: nodes.length, edges: edges.length }),
        pageTitle,
      );
    }
  }

  return notes;
}

export function deriveTableSummaryNotes(
  table: ReportTable,
  pageTitle: string,
  sectionLead: string[],
  totalRows: number,
  t: ReturnType<typeof createReportTranslator>,
): string[] {
  const notes: string[] = [];
  const block = table.block;

  if (block.takeaway) {
    pushNote(notes, block.takeaway, pageTitle, 3);
  }
  for (const line of sectionLead) {
    pushNote(notes, line, pageTitle, 3);
  }

  if (block.type === 'ranking') {
    const rank = (block.data ?? {}) as RankingBlockData;
    const items = rank.items ?? [];
    if (items.length > 0) {
      const first = items[0];
      if ('object' in first || 'ranks' in first) {
        const adopted = (items as RcaCandidateItem[]).filter(i => i.status === 'adopted');
        if (adopted.length > 0) {
          pushNote(
            notes,
            `${t.tr('ranking.adopted')} · ${adopted[0].object || t.tr('blocks.unknown')}${adopted[0].reason ? ` · ${adopted[0].reason}` : ''}`,
            pageTitle,
            3,
          );
        }
      } else {
        const valItems = items as ValueRankingItem[];
        if (valItems.some(item => !Number.isFinite(item.value) || item.unit !== valItems[0].unit)) return notes;
        const top = valItems.reduce((a, b) => (b.value > a.value ? b : a), valItems[0]);
        pushNote(
          notes,
          t.tr('deck.tableTopItem', {
            name: top.label,
            value: formatDocMetric(top.value, top.unit, t.isEn, '—', t.isTraditional),
          }),
          pageTitle,
          3,
        );
      }
    }
  } else if (block.type === 'waterfall') {
    const wf = (block.data ?? {}) as WaterfallBlockData;
    const rows = wf.rows ?? [];
    if (rows.length > 0) {
      const slow = rows.reduce((a, b) => (b.duration_ms > a.duration_ms ? b : a), rows[0]);
      const name = [slow.service, slow.operation || slow.label].filter(Boolean).join(' · ') || String(slow.id ?? 'span');
      pushNote(
        notes,
        t.tr('deck.tableTopItem', {
          name,
          value: formatDocMetric(slow.duration_ms, 'ms', t.isEn, '—', t.isTraditional),
        }),
        pageTitle,
        3,
      );
      const badCount = rows.filter(r => r.status === 'error' || r.status === 'bad').length;
      if (badCount > 0) {
        pushNote(notes, t.tr('deck.tableAbnormalCount', { count: badCount }), pageTitle, 3);
      }
    }
  } else if (block.type === 'table') {
    const tbl = (block.data ?? {}) as TableBlockData;
    const rows = tbl.rows ?? [];
    const badRows = rows.filter(r => {
      const st = String(r.status ?? r.severity ?? '').toLowerCase();
      return ['degraded', 'down', 'unhealthy', 'fail', 'bad', 'open', 'error', 'critical', 'p1', 'p2'].includes(st);
    }).length;
    // Every row abnormal (a P1/P2 list) restates the row count; only a subset is a finding.
    if (badRows > 0 && badRows < rows.length) {
      pushNote(notes, t.tr('deck.tableAbnormalCount', { count: badRows }), pageTitle, 3);
    }
  } else if (block.type === 'checklist' && block.key !== 'verification') {
    const cl = (block.data ?? {}) as ChecklistBlockData;
    const items = cl.items ?? [];
    const passed = items.filter(i => i.result === 'pass').length;
    const failed = items.filter(i => i.result === 'fail').length;
    pushNote(notes, t.tr('checklist.passedSummary', { passed, total: items.length }), pageTitle, 3);
    if (failed > 0) {
      pushNote(notes, t.tr('deck.tableAbnormalCount', { count: failed }), pageTitle, 3);
    }
  }

  // A row count alone is no summary: without a finding the table takes the full width.
  if (notes.length === 0) return notes;
  if (totalRows > 0) {
    pushNote(notes, t.tr('deck.tableRowsCount', { count: totalRows }), pageTitle, 3);
  }
  return notes;
}
