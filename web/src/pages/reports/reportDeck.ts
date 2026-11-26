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
  TopologyBlockData,
  ValueRankingItem,
  WaterfallBlockData,
} from './types';
import type { ReportAppendix, ReportCover, ReportDoc, ReportFigure, ReportKpi, ReportPoint, ReportTable } from './reportDoc';
import { createReportTranslator, formatAbsDateTime } from './reportDoc';
import { hasPhaseTimeline, resolveEventSourceKey, resolvePhaseEventLabel } from './blocks/phaseModel';
import { isActionItemOverdue, isPostmortemActionItemsTable, isPostmortemDisposalTable } from './blocks/postmortemTables';

/**
 * The 16:9 deck (docs/设计/报告体系重设计.md §6.3): pages cut from the ReportDoc, section by
 * section, one argument per page. Fixed layouts: cover, summary, agenda, figure, table, appendix.
 * Page titles are assertions (section title or figure takeaway); never two block names joined.
 * At most two content blocks on a page: a short block (a few key-values, a callout) sits beside
 * the section's main block instead of taking a page to itself. Tables ≤ 8 rows (the rest goes to
 * the appendix, not to further pages); short appendices share a page; an agenda page after the
 * summary when the deck has ≥ 8 pages. KPIs without a value stay off the summary page.
 * Page: 1280 × 720 logical pixels.
 */

export const DECK_WIDTH = 1280;
export const DECK_HEIGHT = 720;
export const DECK_TABLE_ROWS = 8;

export type DeckPage =
  | { kind: 'cover'; cover: ReportCover }
  | { kind: 'summary'; conclusion: string; points: ReportPoint[]; impact: string; recommendations: string[]; kpis: ReportKpi[] }
  | { kind: 'agenda'; items: { number: string; title: string; page: number }[] }
  | {
      kind: 'figure';
      title: string; // assertion
      section: string; // "1 影响", small, top right
      figures: ReportFigure[]; // one, or two side by side (6 + 6 columns)
      notes: string[]; // ≤ 3 reading notes beside a single figure (8 + 4 columns)
    }
  | {
      kind: 'table';
      title: string;
      section: string;
      table: ReportTable;
      shownRows: number;
      totalRows: number;
      appendixRef?: string;
      /** A short companion block from the same section, set beside the main one (8 + 4 columns). */
      aside?: { title: string; block: ResolvedBlock };
    }
  | {
      kind: 'appendix';
      appendix: ReportAppendix;
      items: ReportAppendix['items']; // split across pages when long
      /** Short appendices that follow and fit on the same page. */
      more?: { appendix: ReportAppendix; items: ReportAppendix['items'] }[];
    };

export interface Deck {
  pages: DeckPage[];
  /** Footer: report number, unconfirmed notice when draft/unconfirmed; page numbers are positional. */
  footer: { reportNo: string; unconfirmed: boolean; notice?: string };
}

const MINUS = '\u2212';

function formatDeckNum(value: number, isEn: boolean, opts?: Intl.NumberFormatOptions): string {
  const abs = Math.abs(value);
  const formatted = new Intl.NumberFormat(isEn ? 'en-US' : 'zh-CN', {
    useGrouping: abs >= 10_000,
    ...opts,
  }).format(abs);
  return value < 0 ? `${MINUS}${formatted}` : formatted;
}

function formatDeckDuration(seconds: number, isEn: boolean): string {
  const abs = Math.abs(seconds);
  const sign = seconds < 0 ? MINUS : '';
  if (abs === 0) return '0 s';
  if (abs < 1) {
    const ms = abs * 1000;
    return `${sign}${formatDeckNum(ms, isEn, { maximumFractionDigits: ms < 10 ? 1 : 0 })} ms`;
  }
  if (abs < 60) {
    return `${sign}${formatDeckNum(abs, isEn, { maximumFractionDigits: abs < 10 ? 2 : 1 })} s`;
  }
  const rounded = Math.round(abs);
  const mins = Math.floor(rounded / 60);
  const secs = rounded % 60;
  if (mins < 60) {
    if (isEn) return secs > 0 ? `${sign}${mins} min ${secs} s` : `${sign}${mins} min`;
    return secs > 0 ? `${sign}${mins} 分 ${secs} 秒` : `${sign}${mins} 分钟`;
  }
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  if (isEn) return remMins > 0 ? `${sign}${hours} h ${remMins} min` : `${sign}${hours} h`;
  return remMins > 0 ? `${sign}${hours} 小时 ${remMins} 分` : `${sign}${hours} 小时`;
}

function formatDeckMetric(value: unknown, unit: string | undefined, isEn: boolean, empty = '—'): string {
  if (value === null || value === undefined || value === '') return empty;
  if (typeof value === 'string') return value;
  if (typeof value === 'boolean') return isEn ? (value ? 'Yes' : 'No') : value ? '是' : '否';
  if (typeof value !== 'number' || Number.isNaN(value)) return empty;

  const u = (unit ?? '').trim();
  if (u === 'ms') return formatDeckDuration(value / 1000, isEn);
  if (u === 's') return formatDeckDuration(value, isEn);
  if (u === 'min') {
    if (Math.abs(value) >= 60) return formatDeckDuration(value * 60, isEn);
    const num = formatDeckNum(value, isEn, { maximumFractionDigits: 1 });
    return isEn ? `${num} min` : `${num} 分钟`;
  }
  if (u === 'bytes' || u === 'B' || u === 'bytes/s' || u === 'B/s') {
    const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
    let idx = 0;
    let v = Math.abs(value);
    while (v >= 1024 && idx < units.length - 1) {
      v /= 1024;
      idx += 1;
    }
    const signed = value < 0 ? -v : v;
    const num = formatDeckNum(signed, isEn, { maximumFractionDigits: idx === 0 ? 0 : 1 });
    const suffix = u.endsWith('/s') ? `${units[idx]}/s` : units[idx];
    return `${num} ${suffix}`;
  }
  if (u === 'ratio' || u === '%') {
    const pct = u === 'ratio' ? value * 100 : value;
    if (Math.abs(pct) < 1e-12) return '0%';
    const abs = Math.abs(pct);
    const opts: Intl.NumberFormatOptions =
      abs >= 10
        ? { maximumFractionDigits: 1 }
        : abs >= 1
          ? { maximumFractionDigits: 2 }
          : { maximumSignificantDigits: 2 };
    return `${formatDeckNum(pct, isEn, opts)}%`;
  }
  if (u === 'pp') {
    const abs = Math.abs(value);
    const num = formatDeckNum(value, isEn, { maximumFractionDigits: abs > 0 && abs < 10 ? 2 : 1 });
    return isEn ? `${num} pp` : `${num} 个百分点`;
  }
  if (u === 'count') {
    return formatDeckNum(value, isEn, { maximumFractionDigits: 0 });
  }
  const abs = Math.abs(value);
  const digits = abs >= 100 ? 0 : abs >= 10 ? 1 : 2;
  const num = formatDeckNum(value, isEn, { maximumFractionDigits: digits });
  return u ? `${num} ${u}` : num;
}

function normTitle(text: string): string {
  return text.replace(/[。.;；!！\s]+/g, ' ').trim().toLowerCase();
}

function pushNote(notes: string[], candidate: string, pageTitle: string) {
  const clean = candidate.replace(/\s+/g, ' ').trim();
  if (!clean || notes.length >= 3) return;
  const norm = normTitle(clean);
  if (norm === normTitle(pageTitle)) return;
  if (notes.some(n => normTitle(n) === norm)) return;
  notes.push(clean);
}

function deriveFigureNotes(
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
            ? formatDeckMetric(pair.field.value, pair.field.unit, t.isEn)
            : pair.text || '—';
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
          value: formatDeckMetric(chart.threshold.value, chart.threshold.unit || chart.unit, t.isEn),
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
            peak: formatDeckMetric(peak, unit, t.isEn),
            latest: formatDeckMetric(latest, unit, t.isEn),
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
          value: formatDeckMetric(best.value, best.unit || chart.unit, t.isEn),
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

interface SlicedBlockResult {
  block: ResolvedBlock;
  shownRows: number;
  totalRows: number;
  allRowSummaries: { title: string; body: string }[];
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
    if (colKey === 'error_rate') return formatDeckMetric(val, val > 1 ? '%' : 'ratio', t.isEn);
    if (colKey === 'p99_seconds') return formatDeckMetric(val, 's', t.isEn);
    return formatDeckMetric(val, undefined, t.isEn);
  }
  if (typeof val === 'boolean') return t.tr(val ? 'table.yes' : 'table.no');
  const raw = String(val);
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
): SlicedBlockResult {
  const data = block.data ?? {};

  if (block.type === 'table') {
    const tbl = data as TableBlockData;
    const cols = tbl.columns ?? [];
    const rows = tbl.rows ?? [];
    const isActionItems = isPostmortemActionItemsTable(block.key, cols);
    const isDisposal = isPostmortemDisposalTable(block.key, cols);
    const shownRows = Math.min(rows.length, maxRows);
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
        data: { ...tbl, rows: rows.slice(0, maxRows), total: undefined },
      },
      shownRows,
      totalRows,
      allRowSummaries,
    };
  }

  if (block.type === 'ranking') {
    const rank = data as RankingBlockData;
    const items = rank.items ?? [];
    const shownRows = Math.min(items.length, maxRows);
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
        body: formatDeckMetric(valItem.value, valItem.unit, t.isEn),
      };
    });
    return {
      block: {
        ...block,
        truncated: false,
        data: { ...rank, items: items.slice(0, maxRows), total: undefined },
      },
      shownRows,
      totalRows,
      allRowSummaries,
    };
  }

  if (block.type === 'comparison') {
    const cmp = data as ComparisonBlockData;
    const items = cmp.items ?? [];
    const shownRows = Math.min(items.length, maxRows);
    const totalRows = items.length;
    const allRowSummaries = items.map(item => ({
      title: (item.label_key ? t.tr(item.label_key, undefined, item.label) : item.label) || '—',
      body: `${formatDeckMetric(item.before?.value, item.before?.unit, t.isEn)} → ${formatDeckMetric(item.after?.value, item.after?.unit, t.isEn)}`,
    }));
    return {
      block: { ...block, truncated: false, data: { ...cmp, items: items.slice(0, maxRows) } },
      shownRows,
      totalRows,
      allRowSummaries,
    };
  }

  if (block.type === 'timeline') {
    const tl = data as TimelineBlockData;
    const events = tl.events ?? [];
    const phased = hasPhaseTimeline(events);
    const shownRows = Math.min(events.length, maxRows);
    const totalRows = Math.max(events.length + (tl.omitted ?? 0), typeof tl.total === 'number' ? tl.total : 0);
    const allRowSummaries = events.map(ev => {
      const rawLabel = ev.label_key ? t.tr(ev.label_key, ev.label_params, ev.label) : ev.label;
      if (phased) {
        const timeStr = formatAbsDateTime(ev.at, tz) || '—';
        const src = t.tr(resolveEventSourceKey(ev.source));
        return {
          title: `${timeStr} · ${src}`,
          body: resolvePhaseEventLabel(ev, rawLabel, key => t.tr(key)),
        };
      }
      return {
        title: t.tr(`timeline.kinds.${ev.kind}`, undefined, ev.kind),
        body: rawLabel || ev.kind,
      };
    });
    return {
      block: {
        ...block,
        truncated: false,
        // Keep all phased events so PhaseTimeline calculates accurate 6-phase spans while capping table rows.
        data: phased
          ? { ...tl, total: undefined }
          : { ...tl, events: events.slice(0, maxRows), omitted: undefined, total: undefined },
      },
      shownRows,
      totalRows,
      allRowSummaries,
    };
  }

  if (block.type === 'checklist') {
    const cl = data as ChecklistBlockData;
    const items = cl.items ?? [];
    const shownRows = Math.min(items.length, maxRows);
    const totalRows = items.length;
    const allRowSummaries = items.map(item => {
      const res = item.result === 'pass' || item.result === 'fail' ? item.result : 'unknown';
      return {
        title: t.tr(`checklist.${res}`),
        body: (item.label_key ? t.tr(item.label_key, item.label_params, item.text) : item.text) || '—',
      };
    });
    return {
      block: { ...block, truncated: false, data: { ...cl, items: items.slice(0, maxRows) } },
      shownRows,
      totalRows,
      allRowSummaries,
    };
  }

  if (block.type === 'action_list') {
    const al = data as ActionListBlockData;
    const items = al.items ?? [];
    const shownRows = Math.min(items.length, maxRows);
    const totalRows = items.length;
    const allRowSummaries = items.map(item => {
      const kind = item.kind === 'read_only' || item.kind === 'approval' ? item.kind : 'manual';
      return {
        title: t.tr(`actions.kind.${kind}`),
        body: item.command ? `${item.title} (${item.command})` : item.title,
      };
    });
    return {
      block: { ...block, truncated: false, data: { ...al, items: items.slice(0, maxRows) } },
      shownRows,
      totalRows,
      allRowSummaries,
    };
  }

  if (block.type === 'kv') {
    const kv = data as KvBlockData;
    const pairs = kv.pairs ?? [];
    const shownRows = Math.min(pairs.length, maxRows);
    const totalRows = pairs.length;
    const allRowSummaries = pairs.map(pair => ({
      title: (pair.label_key ? t.tr(pair.label_key, undefined, pair.key) : pair.key) || '—',
      body: pair.field ? formatDeckMetric(pair.field.value, pair.field.unit, t.isEn) : pair.text || '—',
    }));
    return {
      block: { ...block, truncated: false, data: { ...kv, pairs: pairs.slice(0, maxRows) } },
      shownRows,
      totalRows,
      allRowSummaries,
    };
  }

  if (block.type === 'waterfall') {
    const wf = data as WaterfallBlockData;
    const rows = wf.rows ?? [];
    const shownRows = Math.min(rows.length, maxRows);
    const totalRows = Math.max(rows.length, typeof wf.total === 'number' ? wf.total : 0);
    const allRowSummaries = rows.map(row => ({
      title: [row.service, row.operation || row.label].filter(Boolean).join(' · ') || String(row.id ?? 'span'),
      body: formatDeckMetric(row.duration_ms, 'ms', t.isEn),
    }));
    return {
      block: {
        ...block,
        truncated: false,
        data: { ...wf, rows: rows.slice(0, maxRows), total: undefined },
      },
      shownRows,
      totalRows,
      allRowSummaries,
    };
  }

  if (block.type === 'log_excerpt') {
    const log = data as LogExcerptBlockData;
    const lines = log.lines ?? [];
    const shownRows = Math.min(lines.length, maxRows);
    const totalRows = Math.max(lines.length, typeof log.total === 'number' ? log.total : 0);
    const allRowSummaries = lines.map(entry => ({
      title: [entry.level, entry.service || entry.host].filter(Boolean).join(' · ') || `#${entry.index}`,
      body: entry.line || '—',
    }));
    return {
      block: {
        ...block,
        truncated: false,
        data: { ...log, lines: lines.slice(0, maxRows), total: undefined },
      },
      shownRows,
      totalRows,
      allRowSummaries,
    };
  }

  if (block.type === 'stats') {
    const st = data as StatsBlockData;
    const items = st.items ?? [];
    const shownRows = Math.min(items.length, maxRows);
    const totalRows = items.length;
    const allRowSummaries = items.map(item => ({
      title: (item.label_key ? t.tr(item.label_key, item.label_params, item.label) : item.label) || item.pick,
      body: formatDeckMetric(item.value, item.unit, t.isEn),
    }));
    return {
      block: { ...block, truncated: false, data: { ...st, items: items.slice(0, maxRows) } },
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

  // scorecard or other single-panel block
  return { block: { ...block, truncated: false }, shownRows: 1, totalRows: 1, allRowSummaries: [] };
}

const ASIDE_TYPES = new Set(['kv', 'stats', 'callout']);
const ASIDE_HOST_TYPES = new Set(['timeline', 'ranking', 'checklist', 'action_list', 'text', 'log_excerpt', 'waterfall']);
const ASIDE_MAX_ROWS = 5;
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

/** Cuts the document into pages. Pure. */
export function buildDeck(doc: ReportDoc, language: string, timezone = 'UTC'): Deck {
  const t = createReportTranslator(language);

  const footer: Deck['footer'] = {
    reportNo: doc.cover.reportNo,
    unconfirmed: doc.meta.aiUnconfirmed,
    ...(doc.meta.footerNotice ? { notice: doc.meta.footerNotice } : {}),
  };

  // 1. Cover: title + metadata only (no KPIs, no conclusion card).
  const coverPage: DeckPage = {
    kind: 'cover',
    cover: doc.cover,
  };

  // 2. Executive Summary: conclusion + <=3 points + impact + <=3 recommendations + <=4 KPIs.
  const recommendations = doc.summary.recommendations.slice(0, 3).map(rec => {
    const riskLabel = t.tr(`doc.summary.risk.${rec.risk}`, undefined, rec.risk);
    const base = t.isEn ? `${rec.text} (${riskLabel})` : `${rec.text}（${riskLabel}）`;
    const metaParts = [rec.owner, rec.due].filter(Boolean);
    return metaParts.length > 0 ? `${base} · ${metaParts.join(' · ')}` : base;
  });

  const noReliableTime = t.tr('pages.postmortem.noReliableTime');
  const summaryPage: DeckPage = {
    kind: 'summary',
    conclusion: doc.summary.conclusion,
    points: doc.summary.points.slice(0, 3),
    impact: doc.summary.impact,
    recommendations,
    kpis: doc.summary.kpis.filter(kpi => kpi.value !== '—' || kpi.compare === noReliableTime).slice(0, 4),
  };

  // Determine overflow appendix letter for tables with > 8 rows.
  const hasAppB = doc.appendices.some(a => a.letter === 'B');
  const hasAppD = doc.appendices.some(a => a.letter === 'D');
  const overflowLetter: ReportAppendix['letter'] = !hasAppB ? 'B' : !hasAppD ? 'D' : 'B';
  const createNewOverflowAppendix = !hasAppB || !hasAppD;
  const overflowAppendixRef = t.tr('doc.appendix.prefix', { letter: overflowLetter });
  const overflowTableItems: ReportAppendix['items'] = [];
  let overflowSeq = 0;

  // 3. Content slides: section by section, one argument per page, <= 2 blocks per page.
  const contentPages: DeckPage[] = [];
  const sectionStarts: { number: string; title: string; contentIndex: number }[] = [];

  const existingTableAppendixRef = (): string | undefined => {
    const appC = doc.appendices.find(a => a.letter === 'C');
    if (appC) return t.tr('doc.appendix.prefix', { letter: 'C' });
    const appB = doc.appendices.find(a => a.letter === 'B');
    if (appB) return t.tr('doc.appendix.prefix', { letter: 'B' });
    return undefined;
  };

  for (const section of doc.sections) {
    const sectionLabel = `${section.number} ${section.title}`;
    const startIdx = contentPages.length;
    let leadUsed = false;
    const consumedBlockKeys = new Set<string>();

    // a) Figures: pair adjacent narrow figures (6+6, 0 notes) or render 1 figure + <=3 notes.
    for (let i = 0; i < section.figures.length; i += 1) {
      const cur = section.figures[i];
      const next = section.figures[i + 1];
      const isNarrow = (fig: ReportFigure) => fig.block.width === 'half' || fig.block.width === 'one-third';

      if (next && isNarrow(cur) && isNarrow(next)) {
        const title = section.title || cur.caption;
        contentPages.push({
          kind: 'figure',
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
        contentPages.push({
          kind: 'figure',
          title,
          section: sectionLabel,
          figures: [cur],
          notes: derived.notes,
        });
      }
    }

    // b) Tables: <= 8 rows on slide; full list goes to appendix (never split across multiple table slides).
    for (const tbl of section.tables) {
      const sliced = sliceBlockForDeck(tbl.block, DECK_TABLE_ROWS, t, timezone);
      if (sliced.shownRows === 0) continue;

      let appendixRef: string | undefined;
      if (sliced.allRowSummaries.length > DECK_TABLE_ROWS) {
        overflowSeq += 1;
        const prefix = tbl.number > 0 ? `T${tbl.number}` : `T${overflowSeq}`;
        sliced.allRowSummaries.forEach((row, idx) => {
          overflowTableItems.push({
            id: `${prefix}-${idx + 1}`,
            title: row.title,
            body: row.body,
          });
        });
        appendixRef = overflowAppendixRef;
      } else if (sliced.totalRows > sliced.shownRows) {
        appendixRef = existingTableAppendixRef();
      }

      const title = tbl.block.takeaway
        ? tbl.caption
        : section.figures.length === 0 && section.tables.length === 1
          ? section.title
          : tbl.caption || section.title;

      contentPages.push({
        kind: 'table',
        title,
        section: sectionLabel,
        table: { ...tbl, block: sliced.block },
        shownRows: sliced.shownRows,
        totalRows: sliced.totalRows,
        ...(appendixRef ? { appendixRef } : {}),
      });
    }

    // c) Remaining non-consumed blocks (timeline, checklist, action_list, kv, waterfall, log_excerpt, text, etc.).
    const remainingBlocks = section.blocks.filter(
      b => !consumedBlockKeys.has(b.key) && !(b.state === 'missing' && !b.data),
    );
    for (const block of remainingBlocks) {
      const sliced = sliceBlockForDeck(block, DECK_TABLE_ROWS, t, timezone);
      if (sliced.shownRows === 0) continue;

      let appendixRef: string | undefined;
      if (sliced.allRowSummaries.length > DECK_TABLE_ROWS) {
        overflowSeq += 1;
        const prefix = `T${overflowSeq}`;
        sliced.allRowSummaries.forEach((row, idx) => {
          overflowTableItems.push({
            id: `${prefix}-${idx + 1}`,
            title: row.title,
            body: row.body,
          });
        });
        appendixRef = overflowAppendixRef;
      } else if (sliced.totalRows > sliced.shownRows) {
        appendixRef = existingTableAppendixRef();
      }

      const caption = block.takeaway || block.title || section.title;
      const title = block.takeaway
        ? block.takeaway
        : contentPages.length === startIdx && remainingBlocks.length === 1
          ? section.title
          : block.title || section.title;

      contentPages.push({
        kind: 'table',
        title,
        section: sectionLabel,
        table: {
          number: 0,
          caption,
          block: sliced.block,
        },
        shownRows: sliced.shownRows,
        totalRows: sliced.totalRows,
        ...(appendixRef ? { appendixRef } : {}),
      });
    }

    // d) A short block right after a list-like page joins it as an aside instead of standing alone.
    for (let i = contentPages.length - 1; i > startIdx; i -= 1) {
      const small = contentPages[i];
      const host = contentPages[i - 1];
      if (small.kind !== 'table' || host.kind !== 'table' || host.aside || small.aside) continue;
      if (!ASIDE_TYPES.has(small.table.block.type) || small.totalRows > ASIDE_MAX_ROWS) continue;
      if (!ASIDE_HOST_TYPES.has(host.table.block.type)) continue;
      host.aside = { title: small.table.block.title || small.title, block: small.table.block };
      contentPages.splice(i, 1);
    }

    if (contentPages.length > startIdx) {
      sectionStarts.push({
        number: section.number,
        title: section.title,
        contentIndex: startIdx,
      });
    }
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

  const appendixPages: DeckPage[] = [];
  const appendixStarts: { letter: string; title: string; appendixPageIndex: number }[] = [];

  for (const app of appendices) {
    if (app.items.length === 0) continue;
    const chunkSize = app.letter === 'A' && app.items.some(item => Boolean(item.query)) ? 5 : DECK_TABLE_ROWS;
    appendixStarts.push({
      letter: app.letter,
      title: app.title,
      appendixPageIndex: appendixPages.length,
    });
    // A short appendix moves onto the previous appendix page while the page's estimated text
    // lines stay within what a slide body holds.
    const prev = appendixPages[appendixPages.length - 1];
    if (prev && prev.kind === 'appendix' && chunkSize === DECK_TABLE_ROWS && app.items.length < DECK_TABLE_ROWS) {
      const prevCompact = !(prev.appendix.letter === 'A' && prev.items.some(item => Boolean(item.query)));
      const used =
        appendixLines(prev.items) +
        (prev.more ?? []).reduce((sum, part) => sum + appendixLines(part.items) + APPENDIX_HEADING_LINES, 0);
      if (prevCompact && used + appendixLines(app.items) + APPENDIX_HEADING_LINES <= APPENDIX_PAGE_LINES) {
        prev.more = [...(prev.more ?? []), { appendix: app, items: app.items }];
        appendixStarts[appendixStarts.length - 1].appendixPageIndex = appendixPages.length - 1;
        continue;
      }
    }
    for (let i = 0; i < app.items.length; i += chunkSize) {
      appendixPages.push({
        kind: 'appendix',
        appendix: app,
        items: app.items.slice(i, i + chunkSize),
      });
    }
  }

  // 5. Insert Agenda after summary when total pages >= 8.
  const withoutAgenda: DeckPage[] = [coverPage, summaryPage, ...contentPages, ...appendixPages];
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
      pages: [coverPage, summaryPage, { kind: 'agenda', items: agendaItems }, ...contentPages, ...appendixPages],
      footer,
    };
  }

  return {
    pages: withoutAgenda,
    footer,
  };
}
