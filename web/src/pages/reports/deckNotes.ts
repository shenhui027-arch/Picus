import type {
  ActionListBlockData,
  CalloutBlockData,
  ChartBlockData,
  ChecklistBlockData,
  KvBlockData,
  RankingBlockData,
  RcaCandidateItem,
  ResolvedBlock,
  TableBlockData,
  TextBlockData,
  TopologyBlockData,
  ValueRankingItem,
  WaterfallBlockData,
} from './types';
import { formatPercentLiteral } from './format';
import { createReportTranslator, formatDocMetric, type ReportFigure, type ReportTable } from './reportDoc';

function normTitle(text: string): string {
  return text.replace(/[。.;；!！\s]+/g, ' ').trim().toLowerCase();
}

export function actionsCoveredBySummary(block: ResolvedBlock, recommendations: string[]): boolean {
  const items = ((block.data ?? {}) as ActionListBlockData).items ?? [];
  if (items.length === 0 || items.some(item => item.command)) return false;
  const recs = recommendations.map(normTitle);
  return items.every(item => {
    const title = normTitle(item.title ?? '');
    return title !== '' && recs.some(rec => rec.includes(title));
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
  leadUsed: boolean,
  sectionBlocks: ResolvedBlock[],
  consumedBlockKeys: Set<string>,
  pageTitle: string,
  t: ReturnType<typeof createReportTranslator>,
): { notes: string[]; usedLead: boolean } {
  const notes: string[] = [];
  let usedLead = leadUsed;

  if (!usedLead && sectionLead.length > 0) {
    for (const line of sectionLead) {
      pushNote(notes, line, pageTitle);
    }
    usedLead = true;
  }

  // Fold small contextual blocks (kv <= 4, short text, callout) into the figure's reading notes.
  for (const b of sectionBlocks) {
    if (notes.length >= 3) break;
    if (consumedBlockKeys.has(b.key) || (b.state === 'missing' && !b.data)) continue;
    if (b.type === 'kv') {
      const pairs = ((b.data ?? {}) as KvBlockData).pairs ?? [];
      if (pairs.length > 0 && pairs.length <= 4 && !pairs.some(pair => pair.field?.pick === 'episode_count')) {
        for (const pair of pairs) {
          if (notes.length >= 3) break;
          const label = (pair.label_key ? t.tr(pair.label_key, undefined, pair.key) : pair.key) || '';
          const val = pair.field
            ? formatDocMetric(pair.field.value, pair.field.unit, t.isEn, '—', t.isTraditional)
            : formatPercentLiteral(pair.text || '—');
          if (label) {
            pushNote(notes, t.isEn ? `${label}: ${val}` : `${label}：${val}`, pageTitle);
          }
        }
        consumedBlockKeys.add(b.key);
      }
    } else if (b.type === 'callout') {
      const pts = ((b.data ?? {}) as CalloutBlockData).points ?? [];
      if (pts.length > 0) {
        for (const pt of pts) pushNote(notes, pt, pageTitle);
        consumedBlockKeys.add(b.key);
      } else if (b.title) {
        pushNote(notes, b.title, pageTitle);
        consumedBlockKeys.add(b.key);
      }
    } else if (b.type === 'text') {
      const body = (((b.data ?? {}) as TextBlockData).body ?? '').trim();
      if (body && body.length <= 180) {
        for (const line of body.split('\n')) {
          if (notes.length >= 3) break;
          pushNote(notes, line, pageTitle);
        }
        consumedBlockKeys.add(b.key);
      }
    }
  }

  // Derive concise quantitative notes from the figure itself when < 3 notes.
  const block = fig.block;
  if (notes.length < 3 && (block.type === 'chart' || block.type === 'sparkline')) {
    const chart = (block.data ?? {}) as ChartBlockData;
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
        const vals = s.points
          .map(([, v]) => v)
          .filter((v): v is number => typeof v === 'number' && Number.isFinite(v));
        if (vals.length === 0) continue;
        const peak = Math.max(...vals);
        const latest = vals[vals.length - 1];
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
    } else if (chart.categories && chart.categories.length > 0) {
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

  return { notes: notes.slice(0, 3), usedLead };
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
