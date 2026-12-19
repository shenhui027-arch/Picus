import enInvestigate from '../../locales/en/investigate.json';
import enReports from '../../locales/en/reports.json';
import enToolsets from '../../locales/en/toolsets.json';
import zhInvestigate from '../../locales/zh-CN/investigate.json';
import zhReports from '../../locales/zh-CN/reports.json';
import zhToolsets from '../../locales/zh-CN/toolsets.json';
import zhTwInvestigate from '../../locales/zh-TW/investigate.json';
import zhTwReports from '../../locales/zh-TW/reports.json';
import zhTwToolsets from '../../locales/zh-TW/toolsets.json';
import { chartWindow, dateParts, formatMetricValue, formatPercentLiteral, evidenceBreakdown, formatAbsDateTime, referenceTopologyLabel, resolveExportTimezone } from './format';
import { cleanReportConclusion, extractEvidenceRefText, formatReportLabelParams, investigationVerdictKey } from './labels';
import { POSTMORTEM_TIMING_PICKS } from './blocks/postmortemTables';
import type {
  ActionListBlockData,
  CalloutBlockData,
  ChartBlockData,
  ChecklistBlockData,
  EvidenceBlockData,
  EvidenceRowData,
  KvBlockData,
  PageSnapshot,
  RankingBlockData,
  ResolvedBlock,
  ResolvedField,
  ResolvedHeader,
  SnapshotSource,
  StatsBlockData,
  TopologyBlockData,
  VersionExport,
} from './types';

/**
 * The report document model (docs/设计/报告体系重设计.md §4.1): a pure projection of a page
 * snapshot into the cover, executive summary, numbered sections and appendices
 * shared by the A4 document and offline HTML.
 */

export interface ReportDoc {
  cover: ReportCover;
  summary: ReportSummary;
  sections: ReportSection[];
  appendices: ReportAppendix[];
  meta: ReportMeta;
}

export interface ReportCover {
  kind: string; // report type label, e.g. 事件报告 / 健康日报
  title: string; // the conclusion, compressed (≤ 30 chars)
  object: string; // what the report is about
  period?: { start: string; end: string };
  reportNo: string;
  version: string;
  timestamp: { kind: 'generated' | 'published'; value: string }; // with timezone
  generatedBy: string;
  confirmedBy?: string;
  confirmedAt?: string;
  review?: 'draft' | 'confirmed';
  reviewLabel?: string;
  status: string; // translated, never a raw enum
  classification: string;
}

export function reportConfirmation(cover: ReportCover): string {
  return [cover.review === 'confirmed' && cover.reviewLabel, cover.confirmedBy, cover.confirmedAt].filter(Boolean).join(' · ');
}

export interface ReportSummary {
  conclusion: string; // one sentence, ≤ 60 chars (zh)
  points: ReportPoint[]; // 2–3, each "assertion + number + (figure/table/evidence ref)"
  impact: string; // "scope · degree · duration"; unknown parts written as "—（…）"
  evidenceReview?: string;
  openGap?: string;
  recommendations: {
    text: string;
    risk: 'read_only' | 'approval' | 'ticket' | 'immediate' | 'follow_up' | 'prevent' | 'manual';
    owner?: string;
    due?: string;
  }[];
  kpis: ReportKpi[]; // 3–4, each with a comparison
}

export interface ReportPoint {
  text: string;
  refs?: string[]; // Evidence IDs, or the localized figure label for a generated point.
  figureNumber?: number;
}

export interface ReportKpi {
  label: string;
  value: string; // formatted with unit
  compare: string; // "阈值 2 s" / "较上期 −3" — required
  tone: 'ok' | 'warn' | 'bad' | 'neutral';
}

export type ReportSectionItem =
  | { kind: 'figure'; figure: ReportFigure }
  | { kind: 'table'; table: ReportTable }
  | { kind: 'block'; block: ResolvedBlock };

export interface ReportSection {
  number: string; // "1", "1.1"
  title: string; // an assertion, not a noun
  lead: string[]; // ≤ 3 sentences
  figures: ReportFigure[];
  tables: ReportTable[];
  blocks: ResolvedBlock[]; // other blocks rendered as is (text, lists, evidence rows)
  items?: ReportSectionItem[];
}

export interface ReportFigure {
  number: number; // 图 N, numbered across the document
  caption: string; // assertive takeaway
  subcaption?: string; // object · metric · window
  source: string; // "来源：Prometheus · 查询见附录 A-3"
  block: ResolvedBlock; // the chart block to render
}

export interface ReportTable {
  number: number; // 表 N
  caption: string;
  source?: string;
  block: ResolvedBlock;
}

export interface ReportAppendix {
  letter: 'A' | 'B' | 'C' | 'D';
  title: string; // A 数据来源与口径 · B 证据清单 · C 局限与未确认项 · D 调查过程/修订记录
  items: { id: string; title: string; body: string; query?: string; window?: string; refs?: string[] }[]; // id: "A-1"
}

export interface ReportMeta {
  header: string;
  footer: string;
  aiUnconfirmed: boolean;
  footerNotice?: string;
  timezone?: string;
  figures: { number: number; caption: string }[];
  tables: { number: number; caption: string }[];
}

export interface DocTimelineRow {
  at: number;
  iso: string;
  kind: string;
  time: string;
  label: string;
  count: number;
  ref?: string;
}

/** Section mapping of one template: which block goes to which numbered section, and the section's title pattern. */
export interface SectionSpec {
  number: string;
  titleKey: string; // i18n key of the fallback (noun) title; an assertive title from takeaways wins
  blockKeys: string[];
}

/** Section mappings per template key (§4.1, §5). Front-end constants until PR-E moves them into templates. */
export const TEMPLATE_SECTIONS: Record<string, SectionSpec[]> = {
  'incident-postmortem': [
    { number: '1', titleKey: 'doc.sections.impact', blockKeys: ['summary', 'metrics', 'metric-1', 'metric-2', 'metric-3', 'impact'] },
    { number: '2', titleKey: 'doc.sections.timeline', blockKeys: ['timeline'] },
    { number: '3', titleKey: 'doc.sections.rootCause', blockKeys: ['root_cause', 'topology', 'evidence'] },
    { number: '4', titleKey: 'doc.sections.ruledOut', blockKeys: ['candidates', 'verification'] },
    { number: '5', titleKey: 'doc.sections.disposal', blockKeys: ['disposal'] },
    { number: '6', titleKey: 'doc.sections.improvements', blockKeys: ['action_items'] },
    { number: '7', titleKey: 'doc.sections.lessons', blockKeys: ['lessons'] },
  ],
  'rca-investigation': [
    { number: '1', titleKey: 'doc.sections.phenomenon', blockKeys: ['metric-1', 'metric-2', 'metric-3', 'timeline', 'impact'] },
    { number: '2', titleKey: 'doc.sections.investigationEvidence', blockKeys: ['topology', 'context'] },
    { number: '3', titleKey: 'doc.sections.ruledOut', blockKeys: ['candidates', 'verification'] },
    { number: '4', titleKey: 'doc.sections.actions', blockKeys: ['actions'] },
  ],
  'service-health': [
    { number: '1', titleKey: 'doc.sections.requestsErrorsLatency', blockKeys: ['quantiles', 'qps', 'signals', 'error_rate'] },
    { number: '2', titleKey: 'doc.sections.errorDistribution', blockKeys: ['error_groups'] },
    { number: '3', titleKey: 'doc.sections.latencyHotspots', blockKeys: ['hotspots', 'topology', 'trace', 'actions'] },
    { number: '4', titleKey: 'doc.sections.latencyDistribution', blockKeys: ['distribution'] },
    { number: '5', titleKey: 'doc.sections.logEvidence', blockKeys: ['logs'] },
  ],
  'service-error-spike': [
    { number: '1', titleKey: 'doc.sections.errorSignals', blockKeys: ['error_rate'] },
    { number: '2', titleKey: 'doc.sections.errorDistribution', blockKeys: ['error_groups'] },
    { number: '3', titleKey: 'doc.sections.traceAndTopology', blockKeys: ['topology', 'trace'] },
    { number: '4', titleKey: 'doc.sections.logEvidence', blockKeys: ['logs'] },
  ],
  'latency-degradation': [
    { number: '1', titleKey: 'doc.sections.latencyDistribution', blockKeys: ['distribution'] },
    { number: '2', titleKey: 'doc.sections.latencyHotspots', blockKeys: ['hotspots', 'trace'] },
    { number: '3', titleKey: 'doc.sections.actions', blockKeys: ['actions'] },
  ],
  'error-latency-dual-axis': [
    { number: '1', titleKey: 'doc.sections.errorSignals', blockKeys: ['signals'] },
  ],
  'pod-oom-restart': [
    { number: '1', titleKey: 'doc.sections.memoryTrend', blockKeys: ['memory', 'timeline'] },
    { number: '2', titleKey: 'doc.sections.workloadIdentity', blockKeys: ['identity'] },
    { number: '3', titleKey: 'doc.sections.actions', blockKeys: ['actions'] },
  ],
  'log-surge-analysis': [
    { number: '1', titleKey: 'doc.sections.logSurgeTrend', blockKeys: ['levels', 'changes'] },
    { number: '2', titleKey: 'doc.sections.logPatterns', blockKeys: ['patterns'] },
    { number: '3', titleKey: 'doc.sections.logEvidence', blockKeys: ['samples'] },
  ],
  'post-release-verify': [
    { number: '1', titleKey: 'doc.sections.beforeAfter', blockKeys: ['comparison'] },
    { number: '2', titleKey: 'doc.sections.seriesEvidence', blockKeys: ['error_rate', 'p99'] },
    { number: '3', titleKey: 'doc.sections.logEvidence', blockKeys: ['errors'] },
    { number: '4', titleKey: 'doc.sections.verification', blockKeys: ['probes'] },
  ],
  'before-after': [
    { number: '1', titleKey: 'doc.sections.beforeAfter', blockKeys: ['comparison'] },
  ],
  'daily-health-brief': [
    { number: '1', titleKey: 'doc.sections.incidentTrend', blockKeys: ['incidents'] },
    { number: '2', titleKey: 'doc.sections.resourceWaterline', blockKeys: ['waterline'] },
    { number: '3', titleKey: 'doc.sections.serviceHealth', blockKeys: ['services'] },
  ],
  'monthly-ops-review': [
    { number: '1', titleKey: 'doc.sections.monthlyTrend', blockKeys: ['trend'] },
    { number: '2', titleKey: 'doc.sections.monthlyHotspots', blockKeys: ['services', 'rules'] },
    { number: '3', titleKey: 'doc.sections.majorIncidents', blockKeys: ['major'] },
    { number: '4', titleKey: 'doc.sections.improvementTracking', blockKeys: ['actions'] },
  ],
  'scheduled-inspection': [
    { number: '1', titleKey: 'doc.sections.inspectionChanges', blockKeys: ['changes'] },
    { number: '2', titleKey: 'doc.sections.inspectionSummary', blockKeys: ['score', 'distribution'] },
    { number: '3', titleKey: 'doc.sections.inspectionChecks', blockKeys: ['checks'] },
  ],
  'k8s-cluster-audit': [
    { number: '1', titleKey: 'doc.sections.clusterNodes', blockKeys: ['nodes'] },
    { number: '2', titleKey: 'doc.sections.clusterWorkloads', blockKeys: ['workloads', 'events'] },
    { number: '3', titleKey: 'doc.sections.clusterSystem', blockKeys: ['system'] },
  ],
  'capacity-forecast': [
    { number: '1', titleKey: 'doc.sections.capacityRisks', blockKeys: ['top', 'forecast'] },
    { number: '2', titleKey: 'doc.sections.capacityTrends', blockKeys: ['hosts', 'services'] },
  ],
  'capacity-waterline': [
    { number: '1', titleKey: 'doc.sections.resourceWaterline', blockKeys: ['waterline', 'trend'] },
  ],
  'middleware-health': [
    { number: '1', titleKey: 'doc.sections.middlewareOverview', blockKeys: ['instance', 'connections', 'series'] },
    { number: '2', titleKey: 'doc.sections.middlewareDetails', blockKeys: ['details'] },
  ],
  'security-posture': [
    { number: '1', titleKey: 'doc.sections.securityProgress', blockKeys: ['progress'] },
    { number: '2', titleKey: 'doc.sections.securityFindings', blockKeys: ['findings'] },
  ],
  'cert-and-dep-expiry': [
    { number: '1', titleKey: 'doc.sections.certExpiry', blockKeys: ['expiry', 'dependencies'] },
    { number: '2', titleKey: 'doc.sections.actions', blockKeys: ['actions'] },
  ],
  'trace-bottleneck-diagnosis': [
    { number: '1', titleKey: 'doc.sections.traceAndTopology', blockKeys: ['trace', 'topology'] },
    { number: '2', titleKey: 'doc.sections.latencyHotspots', blockKeys: ['hotspots', 'latency'] },
    { number: '3', titleKey: 'doc.sections.logEvidence', blockKeys: ['logs'] },
    { number: '4', titleKey: 'doc.sections.actions', blockKeys: ['actions'] },
  ],
  'host-saturation-diagnosis': [
    { number: '1', titleKey: 'doc.sections.resourceWaterline', blockKeys: ['cpu', 'memory', 'disk', 'io_net'] },
    { number: '2', titleKey: 'doc.sections.restartRecords', blockKeys: ['host', 'restarts'] },
    { number: '3', titleKey: 'doc.sections.logEvidence', blockKeys: ['logs'] },
    { number: '4', titleKey: 'doc.sections.actions', blockKeys: ['actions'] },
  ],
  'general-analysis': [
    { number: '1', titleKey: 'doc.sections.keyFindings', blockKeys: ['main'] },
  ],
  'trend-comparison': [
    { number: '1', titleKey: 'doc.sections.keyFindings', blockKeys: ['trend'] },
  ],
  'top-n-ranking': [
    { number: '1', titleKey: 'doc.sections.keyFindings', blockKeys: ['ranking'] },
  ],
  'distribution-heatmap': [
    { number: '1', titleKey: 'doc.sections.latencyDistribution', blockKeys: ['heatmap'] },
  ],
};

/** Export callers add these fields to the snapshot header. */
type ResolvedHeaderExt = ResolvedHeader & {
  headline?: string;
  status?: string;
  object?: string;
  version?: number;
};

type PageSnapshotExt = PageSnapshot & {
  header: ResolvedHeaderExt;
};

/* ---------- Pure i18n & formatting helpers ---------- */

const MINUS = '\u2212';
const KNOWN_TEMPLATE_KEYS = new Set(Object.keys(TEMPLATE_SECTIONS));

function getNested(obj: unknown, path: string): string | undefined {
  let cur: unknown = obj;
  for (const part of path.split('.')) {
    if (!cur || typeof cur !== 'object') return undefined;
    cur = (cur as Record<string, unknown>)[part];
  }
  return typeof cur === 'string' ? cur : undefined;
}

function interpolateTemplate(tpl: string, params?: Record<string, unknown>): string {
  if (!params) return tpl;
  return tpl.replace(/\{\{\s*(\w+)\s*\}\}/g, (_, key: string) => {
    const val = params[key];
    return val === undefined || val === null ? '' : String(val);
  });
}

function lookupCounted(dict: unknown, key: string, isEn: boolean, params?: Record<string, unknown>): string | undefined {
  const count = typeof params?.count === 'number' ? params.count : undefined;
  if (count !== undefined) {
    const form = isEn && count === 1 ? `${key}_one` : `${key}_other`;
    const hit = getNested(dict, form);
    if (hit !== undefined) return hit;
  }
  return getNested(dict, key);
}

export function createReportTranslator(language: string) {
  const locale = language.trim();
  const isEn = /^en\b/i.test(locale);
  const isTraditional = /^zh-TW\b/i.test(locale);
  const reportsDict = isEn ? enReports : isTraditional ? zhTwReports : zhReports;
  const lookup = (key: string, params?: Record<string, unknown>) => lookupCounted(reportsDict, key, isEn, params);

  const tr = (key: string, params?: Record<string, unknown>, fallback?: string): string => {
    const tpl = lookup(key, params);
    if (tpl !== undefined) return interpolateTemplate(tpl, params);
    if (fallback !== undefined) return interpolateTemplate(fallback, params);
    return key;
  };

  return { isEn, isTraditional, tr, lookup };
}

function createTranslator(language: string, timezone: string) {
  const locale = language.trim();
  const { isEn, isTraditional, tr, lookup } = createReportTranslator(locale);
  const toolsetsDict = isEn ? enToolsets : isTraditional ? zhTwToolsets : zhToolsets;
  const invDict = isEn ? enInvestigate : isTraditional ? zhTwInvestigate : zhInvestigate;

  const resolveLabel = (key?: string, fallback?: string, params?: Record<string, unknown>): string => {
    if (!key) return fallback ?? '';
    const safeFallback = fallback && fallback !== key && !KNOWN_TEMPLATE_KEYS.has(fallback.trim()) ? fallback : '';
    if (key.startsWith('investigate.systemGaps.')) {
      const code = key.slice('investigate.systemGaps.'.length);
      const p = params ?? {};
      const clues = Array.isArray(p.clues) ? p.clues.join('; ') : p.clues;
      const hit = lookupCounted(invDict, `systemGaps.${code}`, isEn, p);
      if (hit !== undefined) return interpolateTemplate(hit, { ...p, clues });
      return safeFallback;
    }
    if (key.startsWith('investigate.')) {
      const sub = key.slice('investigate.'.length);
      const hit = lookupCounted(invDict, sub, isEn, params);
      if (hit !== undefined) return interpolateTemplate(hit, params);
    }
    const formattedParams = formatReportLabelParams(key, params, timezone);
    const hit = lookup(key, formattedParams);
    if (hit !== undefined) return interpolateTemplate(hit, formattedParams);
    return safeFallback;
  };

  const toolLabel = (tool: string): string => {
    const key = (tool ?? '').trim();
    if (!key) return tr('table.values.unknown');
    return (
      lookup(`evidence.tools.${key}`) ??
      getNested(toolsetsDict, `tools.${key}.name`) ??
      tr('table.values.unknown')
    );
  };

  const evidenceStateLabel = (raw: string | undefined, hasFinding: boolean): string => {
    const lower = (raw ?? '').trim().toLowerCase();
    if (!lower || lower === 'unknown') {
      return hasFinding ? tr('evidence.state.unclassified') : tr('evidence.state.unknown');
    }
    return (
      lookup(`evidence.state.${lower}`) ??
      lookup(`table.values.${lower}`) ??
      tr('evidence.state.unknown')
    );
  };

  const statusLabel = (raw?: string): string => {
    if (!raw) return tr('doc.statuses.published');
    const lower = raw.trim().toLowerCase();
    return (
      lookup(`table.values.${lower}`) ??
      lookup(`doc.statuses.${lower}`) ??
      lookup(`verdict.${lower}`) ??
      tr('table.values.unknown')
    );
  };

  const classificationLabel = (raw?: string): string => {
    if (!raw) return tr('doc.cover.classificationDefault');
    const lower = raw.trim().toLowerCase();
    return lookup(`doc.classifications.${lower}`) ?? tr('table.values.unknown');
  };

  return { isEn, isTraditional, tr, resolveLabel, toolLabel, evidenceStateLabel, statusLabel, classificationLabel };
}

function formatNum(value: number, isEn: boolean, opts?: Intl.NumberFormatOptions, isTraditional = false): string {
  const abs = Math.abs(value);
  const formatted = new Intl.NumberFormat(isEn ? 'en-US' : isTraditional ? 'zh-TW' : 'zh-CN', {
    useGrouping: abs >= 10_000,
    ...opts,
  }).format(abs);
  return value < 0 ? `${MINUS}${formatted}` : formatted;
}

function formatDurationSec(seconds: number, isEn: boolean, isTraditional = false): string {
  const abs = Math.abs(seconds);
  const sign = seconds < 0 ? MINUS : '';
  if (abs === 0) return '0 s';
  if (abs < 1) {
    const ms = abs * 1000;
    const digits = ms < 10 ? 1 : 0;
    return `${sign}${formatNum(ms, isEn, { maximumFractionDigits: digits }, isTraditional)} ms`;
  }
  if (abs < 60) {
    const digits = abs < 10 ? 2 : 1;
    return `${sign}${formatNum(abs, isEn, { maximumFractionDigits: digits }, isTraditional)} s`;
  }
  const rounded = Math.round(abs);
  const mins = Math.floor(rounded / 60);
  const secs = rounded % 60;
  if (mins < 60) {
    if (isEn) return secs > 0 ? `${sign}${mins} min ${secs} s` : `${sign}${mins} min`;
    return secs > 0 ? `${sign}${mins} 分 ${secs} 秒` : `${sign}${mins} ${isTraditional ? '分鐘' : '分钟'}`;
  }
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  if (isEn) return remMins > 0 ? `${sign}${hours} h ${remMins} min` : `${sign}${hours} h`;
  const hour = isTraditional ? '小時' : '小时';
  return remMins > 0 ? `${sign}${hours} ${hour} ${remMins} 分` : `${sign}${hours} ${hour}`;
}

export function formatDocMetric(value: unknown, unit: string | undefined, isEn: boolean, empty = '—', isTraditional = false): string {
  if (value === null || value === undefined || value === '') return empty;
  if (typeof value === 'string') return formatPercentLiteral(value);
  if (typeof value === 'boolean') return isEn ? (value ? 'Yes' : 'No') : value ? '是' : '否';
  if (typeof value !== 'number' || Number.isNaN(value)) return empty;

  const u = (unit ?? '').trim();
  if (u === 'ms') return formatDurationSec(value / 1000, isEn, isTraditional);
  if (u === 's') return formatDurationSec(value, isEn, isTraditional);
  if (u === 'min') {
    const abs = Math.abs(value);
    if (abs >= 60) return formatDurationSec(value * 60, isEn, isTraditional);
    const num = formatNum(value, isEn, { maximumFractionDigits: 1 }, isTraditional);
    return isEn ? `${num} min` : `${num} ${isTraditional ? '分鐘' : '分钟'}`;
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
    const num = formatNum(signed, isEn, { maximumFractionDigits: idx === 0 ? 0 : 1 }, isTraditional);
    const suffix = u.endsWith('/s') ? `${units[idx]}/s` : units[idx];
    return `${num} ${suffix}`;
  }
  if (u === 'ratio' || u === '%' || u === 'percent' || u === 'pct') return formatMetricValue(value, u);
  if (u === 'pp') {
    const abs = Math.abs(value);
    const num = formatNum(value, isEn, { maximumFractionDigits: abs > 0 && abs < 10 ? 2 : 1 }, isTraditional);
    return isEn ? `${num} pp` : `${num} ${isTraditional ? '個百分點' : '个百分点'}`;
  }
  if (u === 'count') {
    return formatNum(value, isEn, { maximumFractionDigits: 0 }, isTraditional);
  }
  const abs = Math.abs(value);
  const digits = abs >= 100 ? 0 : abs >= 10 ? 1 : 2;
  const num = formatNum(value, isEn, { maximumFractionDigits: digits }, isTraditional);
  return u ? `${num} ${u}` : num;
}

function formatPeriodPair(startRaw: string | undefined, endRaw: string | undefined, tz: string): { start: string; end: string } | undefined {
  if (!startRaw && !endRaw) return undefined;
  if (startRaw && endRaw) {
    const s = dateParts(startRaw, tz);
    const e = dateParts(endRaw, tz);
    if (!s || !e) return undefined;
    const sameDay = s.date === e.date;
    return {
      start: `${s.date} ${s.time}`,
      end: `${sameDay ? e.time : `${e.date} ${e.time}`} (${tz})`,
    };
  }
  const single = formatAbsDateTime(startRaw ?? endRaw, tz);
  return single ? { start: single, end: `(${tz})` } : undefined;
}

/**
 * Formats document timeline timestamps (HH:mm when all events share one day, MM-DD HH:mm when
 * spanning multiple days) and merges consecutive identical entries occurring in the same minute.
 */
export function prepareDocTimelineEvents(
  events: { at: number; kind: string; label: string; ref?: string }[],
  timezone: string,
): { sameDay: boolean; date?: string; rows: DocTimelineRow[] } {
  const tz = resolveExportTimezone(timezone);
  const parsed = events.map(ev => ({
    ev,
    parts: dateParts(ev.at, tz),
  }));
  const distinctDates = new Set<string>();
  for (const item of parsed) {
    if (item.parts) distinctDates.add(item.parts.date);
  }
  const sameDay = distinctDates.size <= 1;
  const date = distinctDates.size === 1 ? [...distinctDates][0] : undefined;

  const rows: DocTimelineRow[] = [];
  let prevMinuteKey: string | undefined;
  for (const { ev, parts } of parsed) {
    const label = ev.label.trim();
    const minuteKey = parts ? `${parts.date} ${parts.time}` : String(ev.at);
    const displayTime = parts ? (sameDay ? parts.time : `${parts.date.slice(5)} ${parts.time}`) : '—';
    const prev = rows[rows.length - 1];
    if (prev && prevMinuteKey === minuteKey && prev.label === label) {
      prev.count += 1;
      continue;
    }
    prevMinuteKey = minuteKey;
    rows.push({
      at: ev.at,
      iso: Number.isFinite(ev.at) ? new Date(ev.at).toISOString() : '',
      kind: ev.kind,
      time: displayTime,
      label,
      count: 1,
      ...(ev.ref ? { ref: ev.ref } : {}),
    });
  }
  return { sameDay, date, rows };
}

/* ---------- Pure block localization ---------- */

const legacyPanelKeys: Record<string, string> = {
  'main:指标趋势': 'pages.panels.metricTrend',
  'signals:错误率与延迟': 'templates.titles.error-latency-dual-axis',
  'trend:趋势对比': 'templates.titles.trend-comparison',
  'ranking:TopN 排行': 'templates.titles.top-n-ranking',
  'heatmap:分布热力图': 'templates.titles.distribution-heatmap',
  'waterline:当前水位': 'pages.panels.waterline',
  'trend:容量趋势': 'pages.panels.capacityTrend',
  'comparison:变更前后': 'templates.titles.before-after',
  'evidence:前后依据': 'pages.panels.comparisonEvidence',
  'evidence:依据': 'blocks.defaultTitle.evidence',
  'chart-evidence:依据': 'blocks.defaultTitle.evidence',
  'conclusion:结论': 'blocks.defaultTitle.callout',
  'metrics:关键指标': 'blocks.defaultTitle.stats',
  'incidents:近 7 日事件': 'pages.panels.recentIncidents',
  'waterline:主机磁盘水位 Top 10': 'pages.panels.hostDiskTop',
  'services:服务健康': 'pages.panels.serviceHealth',
  'hosts:主机磁盘水位趋势': 'pages.panels.hostDiskTrend',
  'services:服务内存水位趋势': 'pages.panels.serviceMemoryTrend',
  'top:当前水位 Top 10': 'pages.panels.currentWaterlineTop',
  'forecast:14 日后预计水位 Top 10': 'pages.panels.forecastWaterlineTop',
  'progress:高危发现处置进度': 'pages.panels.remediationProgress',
  'findings:严重和高危发现': 'pages.panels.highRiskFindings',
};

const legacySlotLabelKeys: Record<string, string> = {
  活跃告警: 'pages.slots.alerts',
  未解决事件: 'pages.slots.active_incidents',
  待审批: 'pages.slots.approvals',
  未处理严重发现: 'pages.slots.critical',
  未处理高危发现: 'pages.slots.high',
  本周已修复高危发现: 'pages.slots.fixed',
  本周已扫描主机: 'pages.slots.scanned',
};

function localizeBlocksPure(
  blocks: ResolvedBlock[],
  snapshot: PageSnapshotExt,
  t: ReturnType<typeof createTranslator>,
): ResolvedBlock[] {
  return blocks.map(({ title_key, title_params, ...block }) => {
    const legacyKey = legacyPanelKeys[`${block.key}:${block.title}`];
    const fallback = t.tr(`blocks.defaultTitle.${block.type}`, undefined, t.tr('doc.sections.additionalContext'));
    const resolvedTitle = t.resolveLabel(title_key ?? legacyKey, block.title, title_params);
    const title = resolvedTitle && !KNOWN_TEMPLATE_KEYS.has(resolvedTitle.trim()) ? resolvedTitle : fallback;

    let data = block.data;
    if (block.type === 'callout' && data) {
      const callout = data as CalloutBlockData;
      const pts = callout.points?.map(pt => cleanReportConclusion(pt, snapshot.warnings)).filter(Boolean);
      data = { ...callout, points: pts };
    } else if (block.type === 'stats' && data) {
      const stats = data as StatsBlockData;
      if (stats.items) {
        data = {
          ...stats,
          items: stats.items.map(item => {
            const mappedKey =
              item.label_key ??
              (item.label ? legacySlotLabelKeys[item.label] : undefined);
            const label = mappedKey ? t.resolveLabel(mappedKey, item.label, item.label_params) : item.label;
            return { ...item, label_key: mappedKey, label };
          }),
        };
      }
    } else if (block.type === 'kv' && block.key === 'impact' && data) {
      const kv = data as KvBlockData;
      data = { ...kv, pairs: kv.pairs?.map(pair => {
        const field = pair.field;
        if (!field || !['episode_number', 'episode_count', 'incident_span_seconds'].includes(field.pick)) return pair;
        const key = t.resolveLabel(pair.label_key, pair.key);
        const localized = field.pick === 'incident_span_seconds' && typeof field.value === 'number'
          ? { ...field, value: formatDurationSec(field.value, t.isEn, t.isTraditional) }
          : field;
        return { ...pair, key, label_key: undefined, field: localized };
      }) };
    } else if ((block.type === 'chart' || block.type === 'sparkline') && data) {
      const chart = data as ChartBlockData;
      if (chart.series?.some(s => s.label_key)) {
        data = {
          ...chart,
          series: chart.series.map(s => ({
            ...s,
            label: s.label_key ? t.resolveLabel(s.label_key, s.label, s.label_params) : s.label,
          })),
        };
      }
    }

    return {
      ...block,
      fold: false,
      title: cleanReportConclusion(title, snapshot.warnings),
      takeaway: block.takeaway ? cleanReportConclusion(block.takeaway, snapshot.warnings) : undefined,
      data,
    };
  });
}

/* ---------- Template inference & helper utilities ---------- */

function inferTemplateKey(snapshot: PageSnapshotExt, explicitKey: string): string {
  if (explicitKey && TEMPLATE_SECTIONS[explicitKey]) return explicitKey;
  const keys = new Set(snapshot.blocks.map(b => b.key));
  if (
    keys.has('disposal') ||
    keys.has('action_items') ||
    keys.has('lessons') ||
    keys.has('root_cause') ||
    (snapshot.header.review !== undefined && !snapshot.header.verdict)
  ) {
    return 'incident-postmortem';
  }
  if (keys.has('candidates') || keys.has('verification') || snapshot.header.verdict !== undefined) {
    return 'rca-investigation';
  }
  // service-error-spike, latency-degradation and the dual-axis card were merged into service-health.
  if (keys.has('signals') || keys.has('quantiles') || keys.has('qps')) return 'service-health';
  if (keys.has('error_groups') || (keys.has('error_rate') && keys.has('trace'))) return 'service-error-spike';
  if (keys.has('quantiles') || keys.has('distribution')) return 'latency-degradation';
  if (keys.has('signals')) return 'error-latency-dual-axis';
  if (keys.has('comparison') && keys.has('p99')) return 'post-release-verify';
  if (keys.has('comparison')) return 'before-after';
  if (keys.has('memory') && keys.has('identity')) return 'pod-oom-restart';
  if (keys.has('levels') && keys.has('patterns')) return 'log-surge-analysis';
  if (keys.has('incidents') && keys.has('waterline')) return 'daily-health-brief';
  if (keys.has('trend') && (keys.has('rules') || keys.has('major'))) return 'monthly-ops-review';
  if (keys.has('score') && keys.has('checks')) return 'scheduled-inspection';
  if (keys.has('hosts') && keys.has('forecast')) return 'capacity-forecast';
  if (keys.has('waterline') && keys.has('trend')) return 'capacity-waterline';
  if (keys.has('progress') && keys.has('findings')) return 'security-posture';
  if (keys.has('workloads') && keys.has('nodes')) return 'k8s-cluster-audit';
  if (keys.has('instance') && keys.has('connections')) return 'middleware-health';
  if (keys.has('expiry') && keys.has('dependencies')) return 'cert-and-dep-expiry';
  if (keys.has('trend') && snapshot.blocks.length <= 2) return 'trend-comparison';
  if (keys.has('ranking') && snapshot.blocks.length <= 2) return 'top-n-ranking';
  if (keys.has('heatmap') && snapshot.blocks.length <= 2) return 'distribution-heatmap';
  return 'general-analysis';
}

function stripTrailingPunct(text: string): string {
  return text.replace(/[。.;；!！]+$/g, '').trim();
}

function compressTitle(raw: string, maxChars: number): string {
  const clean = raw.replace(/\s+/g, ' ').trim();
  if (clean.length <= maxChars) return clean;
  const limit = Math.min(clean.length - 1, maxChars);
  const isDigit = (ch: string) => ch >= '0' && ch <= '9';
  let bestSentence = -1;
  let bestClause = -1;
  for (let i = 8; i <= limit; i += 1) {
    const ch = clean[i];
    if (ch === '。' || ch === '；' || ch === ';') {
      bestSentence = i;
    } else if (ch === '，' || ch === '：') {
      bestClause = i;
    } else if ((ch === ',' || ch === ':') && !(isDigit(clean[i - 1] ?? '') && isDigit(clean[i + 1] ?? ''))) {
      bestClause = i;
    }
  }
  if (bestSentence >= 8) return clean.slice(0, bestSentence).trim();
  if (bestClause >= 8) return clean.slice(0, bestClause).trim();
  return `${clean.slice(0, maxChars - 1).trim()}…`;
}

function isFigureBlock(block: ResolvedBlock): boolean {
  return block.type === 'chart' || block.type === 'sparkline' || block.type === 'topology';
}

function isTableBlock(block: ResolvedBlock): boolean {
  if (block.type === 'table' || block.type === 'comparison') return true;
  if (block.type === 'ranking') {
    const items = ((block.data ?? {}) as RankingBlockData).items ?? [];
    return items.length > 0;
  }
  return false;
}

function deriveFigureCaption(
  block: ResolvedBlock,
  t: ReturnType<typeof createTranslator>,
  tz: string,
): string {
  if (block.takeaway) return stripTrailingPunct(block.takeaway);

  if (block.type === 'topology') {
    const topo = (block.data ?? {}) as TopologyBlockData;
    const count = topo.nodes?.length ?? 0;
    if (count > 0) return t.tr('doc.figure.topologyCaption', { count });
  }

  if (block.type === 'chart' || block.type === 'sparkline') {
    const chart = (block.data ?? {}) as ChartBlockData;
    if (chart.field && chart.field.state !== 'missing' && typeof chart.field.value === 'number') {
      return t.tr('doc.figure.gaugeCaption', {
        value: formatDocMetric(chart.field.value, chart.field.unit || chart.unit, t.isEn, '—', t.isTraditional),
      });
    }
    if (chart.categories && chart.categories.length > 0) {
      let best = chart.categories[0];
      for (const c of chart.categories) {
        if (c.value > best.value) best = c;
      }
      return t.tr('doc.figure.topCategoryCaption', {
        name: best.label,
        value: formatDocMetric(best.value, best.unit || chart.unit, t.isEn, '—', t.isTraditional),
      });
    }
    if (chart.series && chart.series.length > 0) {
      const s0 = chart.series.find(series => series.points.some(([, value]) => Number.isFinite(value)));
      if (!s0) return block.title || t.tr('blocks.missingData');
      const valid = s0.points.filter(
        (pt): pt is [number, number] => typeof pt[0] === 'number' && typeof pt[1] === 'number' && Number.isFinite(pt[1]),
      );
      const name = s0.label || block.subject?.metric || block.title || t.tr('doc.figure.defaultCaption');
      const unit = s0.unit || chart.unit;
      if (valid.length > 0) {
        let minPt = valid[0];
        let maxPt = valid[0];
        for (const pt of valid) {
          if (pt[1] < minPt[1]) minPt = pt;
          if (pt[1] > maxPt[1]) maxPt = pt;
        }
        if (valid.every(([, v]) => v === 0)) {
          return t.tr('doc.figure.zeroCaption', { name });
        }
        const denom = Math.max(Math.abs(maxPt[1]), Math.abs(minPt[1]));
        if (denom > 0 && (maxPt[1] - minPt[1]) / denom < 0.05) {
          const range = `${formatDocMetric(minPt[1], unit, t.isEn, '—', t.isTraditional)}–${formatDocMetric(maxPt[1], unit, t.isEn, '—', t.isTraditional)}`;
          return t.tr('doc.figure.flatCaption', { name, range });
        }
        const valText = formatDocMetric(maxPt[1], unit, t.isEn, '—', t.isTraditional);
        const timeText = formatAbsDateTime(maxPt[0], tz);
        return timeText
          ? t.tr('doc.figure.peakAtCaption', { name, value: valText, time: timeText })
          : t.tr('doc.figure.peakCaption', { name, value: valText });
      }
    }
  }

  return block.title || t.tr('doc.figure.defaultCaption');
}

function buildFigureSubcaption(block: ResolvedBlock, tz: string): string | undefined {
  const parts: string[] = [];
  if (block.subject) {
    if (block.subject.metric) parts.push(block.subject.metric);
    if (block.subject.object) parts.push(block.subject.object);
    const [start, end] = block.subject.window?.split(' – ') ?? [];
    const window = formatPeriodPair(start, end, tz);
    if (window) parts.push(`${window.start}–${window.end}`);
  } else if (block.type === 'chart' || block.type === 'sparkline') {
    const window = chartWindow((block.data as ChartBlockData | undefined)?.window);
    if (window) {
      const p = formatPeriodPair(new Date(window[0]).toISOString(), new Date(window[1]).toISOString(), tz);
      if (p) parts.push(`${p.start}–${p.end}`);
    }
  }
  return parts.length > 0 ? parts.join(' · ') : undefined;
}

function datasourceDisplayName(src: SnapshotSource, t: ReturnType<typeof createTranslator>): string {
  const ds = src.meta?.datasource?.toLowerCase();
  if (ds === 'prometheus') return t.tr('doc.appendix.datasources.prometheus');
  if (ds === 'loki') return t.tr('doc.appendix.datasources.loki');
  if (ds === 'tempo') return t.tr('doc.appendix.datasources.tempo');
  if (ds === 'edge') return t.tr('doc.appendix.datasources.edge');
  if (ds === 'platform') return t.tr('doc.appendix.datasources.platform');
  if (src.meta?.datasource) return src.meta.datasource;
  if (src.kind === 'query_promql') return t.tr('doc.appendix.datasources.prometheus');
  if (src.kind.includes('log')) return t.tr('doc.appendix.datasources.loki');
  if (src.kind.includes('trace')) return t.tr('doc.appendix.datasources.tempo');
  if (src.kind === 'get_restarts') return t.tr('doc.appendix.datasources.edge');
  return t.toolLabel(src.kind);
}

function buildSourceLine(
  refs: string[] | undefined,
  sourceMap: Map<string, { id: string; src: SnapshotSource }>,
  t: ReturnType<typeof createTranslator>,
  tz: string,
): string {
  const seenDs: string[] = [];
  const appendixIds: string[] = [];
  let stepSec: number | undefined;
  for (const ref of refs ?? []) {
    const entry = sourceMap.get(ref);
    if (!entry) continue;
    const ds = datasourceDisplayName(entry.src, t);
    if (ds && !seenDs.includes(ds)) seenDs.push(ds);
    if (!appendixIds.includes(entry.id)) appendixIds.push(entry.id);
    if (!stepSec && entry.src.meta?.step_seconds) stepSec = entry.src.meta.step_seconds;
  }
  const sourceLabel = seenDs.length > 0 ? seenDs.join(' · ') : t.tr('table.values.unknown');
  const parts: string[] = [t.tr('doc.figure.sourcePrefix', { source: sourceLabel })];
  if (stepSec && stepSec > 0) {
    parts.push(t.tr('doc.figure.stepNote', { step: formatDurationSec(stepSec, t.isEn) }));
  }
  parts.push(t.tr('doc.figure.timezoneNote', { tz }));
  if (appendixIds.length > 0) {
    parts.push(t.tr('doc.figure.appendixRef', { id: appendixIds.join(', ') }));
  }
  return parts.join(' · ');
}

function deriveReportNo(snapshot: PageSnapshotExt, resolvedKey: string, generatedIso: string | undefined, tz: string): string {
  if (snapshot.header.report_no) return snapshot.header.report_no;
  const prefix =
    resolvedKey === 'incident-postmortem'
      ? 'PM'
      : resolvedKey === 'rca-investigation'
        ? 'INC'
      : resolvedKey === 'daily-health-brief'
        ? 'DLY'
        : resolvedKey === 'monthly-ops-review'
          ? 'MTH'
          : resolvedKey === 'scheduled-inspection'
          ? 'INS'
          : resolvedKey === 'capacity-forecast' || resolvedKey === 'capacity-waterline'
            ? 'CAP'
            : resolvedKey === 'security-posture'
              ? 'SEC'
              : 'RPT';
  for (const src of snapshot.sources) {
    if (src.source_id && src.source_id > 0) {
      return `${prefix}-${src.source_id}`;
    }
  }
  if (generatedIso) {
    const p = dateParts(generatedIso, tz);
    if (p) return `${prefix}-${p.compactDate}`;
  }
  return `${prefix}-0001`;
}

function kpiToneFromField(item: ResolvedField): ReportKpi['tone'] {
  if (item.state === 'missing' || item.value === null || item.value === undefined) return 'neutral';
  if (item.pick === 'gap_count' || item.pick === 'gaps') {
    return typeof item.value === 'number' && item.value > 0 ? 'warn' : 'ok';
  }
  if (item.pick === 'series.delta' && typeof item.value === 'number') {
    if (item.value === 0) return 'neutral';
    if (item.polarity === 'lower_better') return item.value > 0 ? 'bad' : 'ok';
    if (item.polarity === 'higher_better') return item.value > 0 ? 'ok' : 'bad';
  }
  return 'neutral';
}

function buildKpis(
  kpiBlocks: ResolvedBlock[],
  t: ReturnType<typeof createTranslator>,
): ReportKpi[] {
  const kpis: ReportKpi[] = [];
  for (const block of kpiBlocks) {
    const items = ((block.data ?? {}) as StatsBlockData).items ?? [];
    if (items.length === 0) continue;

    // Single-series rollup stats block -> collapse into one KPI with peak & avg comparison.
    const last = items.find(i => i.pick === 'series.last');
    const rollup = items.some(i => i.pick === 'series.max' || i.pick === 'series.avg' || i.pick === 'series.delta');
    if (last && rollup && !items.some(i => i.compare)) {
      const peak = items.find(i => i.pick === 'series.max');
      const avg = items.find(i => i.pick === 'series.avg');
      const delta = items.find(i => i.pick === 'series.delta');
      // The series is the subject; "latest" is only which point of it the number is.
      const label = block.title || last.label || t.tr('blocks.defaultTitle.stats');
      const missing = last.state === 'missing' || last.value === null || last.value === undefined;
      const value = missing ? '—' : formatDocMetric(last.value, last.unit, t.isEn, '—', t.isTraditional);
      let compare = t.tr('doc.kpi.compareNone');
      if (missing) {
        compare = t.tr('doc.kpi.compareMissing');
      } else if (peak && avg && typeof peak.value === 'number' && typeof avg.value === 'number') {
        compare = t.tr('doc.kpi.comparePeakAvg', {
          peak: formatDocMetric(peak.value, peak.unit || last.unit, t.isEn, '—', t.isTraditional),
          avg: formatDocMetric(avg.value, avg.unit || last.unit, t.isEn, '—', t.isTraditional),
        });
      } else if (delta && typeof delta.value === 'number') {
        const sign = delta.value > 0 ? '+' : delta.value < 0 ? '' : '';
        compare = t.tr('doc.kpi.compareChange', {
          value: `${sign}${formatDocMetric(delta.value, delta.unit || last.unit, t.isEn, '—', t.isTraditional)}`,
        });
      }
      kpis.push({ label, value, compare, tone: kpiToneFromField(delta ?? last) });
      continue;
    }

    for (const item of items) {
      if (kpis.length >= 4) break;
      if (item.pick === 'metric_threshold' && items.some(i => (
        i.pick === 'metric_peak' && i.compare?.kind === 'threshold' && i.compare.ref === item.ref &&
        i.state !== 'missing' && i.value != null
      ))) continue;
      const missing = item.state === 'missing' || item.value === null || item.value === undefined;
      const label = item.label || block.title || t.tr('blocks.defaultTitle.stats');
      const value = missing ? '—' : POSTMORTEM_TIMING_PICKS.has(item.pick) && typeof item.value === 'number'
        ? formatDurationSec(item.value, t.isEn, t.isTraditional)
        : formatDocMetric(item.value, item.unit, t.isEn, '—', t.isTraditional);
      let compare = t.tr('doc.kpi.compareNone');
      let tone = kpiToneFromField(item);
      if (missing) {
        compare = POSTMORTEM_TIMING_PICKS.has(item.pick)
          ? t.tr('pages.postmortem.noReliableTime')
          : t.tr('doc.kpi.compareMissing');
      } else if (item.compare) {
        if (item.compare.kind === 'threshold') {
          compare = t.tr('doc.kpi.compareThreshold', {
            value: formatDocMetric(item.compare.value, item.compare.unit || item.unit, t.isEn, '—', t.isTraditional),
          });
        } else {
          const cmpLabel = t.tr(
            item.compare.label_key || `kpiCompare.${item.compare.kind}`,
            undefined,
            item.compare.kind,
          );
          compare = `${cmpLabel} ${formatDocMetric(item.compare.value, item.compare.unit || item.unit, t.isEn, '—', t.isTraditional)}`;
        }
        const resolvedTone = item.compare.tone;
        if (
          resolvedTone === 'ok' &&
          item.polarity === 'lower_better' &&
          typeof item.value === 'number' &&
          item.value > 0 &&
          item.compare.kind !== 'threshold' &&
          item.compare.kind !== 'target'
        ) {
          tone = 'neutral';
        } else {
          tone = resolvedTone === 'bad' || resolvedTone === 'ok' || resolvedTone === 'warn' ? resolvedTone : 'neutral';
        }
      } else if (item.pick === 'detect_seconds') {
        compare = t.tr('pages.postmortem.detectHint');
      } else if (item.pick === 'recover_seconds') {
        compare = t.tr('pages.postmortem.recoverHint');
      } else if (item.pick === 'duration_seconds') {
        compare =
          item.label_key === 'pages.postmortem.durationFromDetect'
            ? t.tr('pages.postmortem.durationFrom.detected')
            : t.tr('pages.postmortem.durationFrom.onset');
      } else if (item.pick === 'incident_duration_seconds') {
        compare = t.tr('doc.kpi.comparePeriod');
      }
      kpis.push({ label, value, compare, tone });
    }
    if (kpis.length >= 4) break;
  }
  return kpis.slice(0, 4);
}

type RecommendationRisk = ReportSummary['recommendations'][number]['risk'];

function mapRecommendationRisk(rawKind?: string): RecommendationRisk {
  switch ((rawKind ?? '').trim().toLowerCase()) {
    case 'read_only':
    case 'readonly':
      return 'read_only';
    case 'approval':
      return 'approval';
    case 'ticket':
      return 'ticket';
    case 'immediate':
      return 'immediate';
    case 'follow_up':
      return 'follow_up';
    case 'prevent':
      return 'prevent';
    case 'manual':
      return 'manual';
    default:
      return 'follow_up';
  }
}

function buildRecommendations(
  snapshot: PageSnapshotExt,
  allBlocks: ResolvedBlock[],
): ReportSummary['recommendations'] {
  const recs: ReportSummary['recommendations'] = [];
  for (const r of snapshot.header.recommendations ?? []) {
    if (!r.text?.trim()) continue;
    recs.push({
      text: r.text.trim(),
      risk: mapRecommendationRisk(r.kind),
      ...(r.owner ? { owner: r.owner } : {}),
      ...(r.due ? { due: r.due } : {}),
    });
    if (recs.length >= 3) return recs;
  }
  for (const b of allBlocks) {
    if (b.type !== 'action_list' || !b.data) continue;
    const items = (b.data as ActionListBlockData).items ?? [];
    for (const item of items) {
      const text = item.title?.trim();
      if (!text || recs.some(rec => rec.text === text)) continue;
      recs.push({ text, risk: mapRecommendationRisk(item.kind) });
      if (recs.length >= 3) return recs;
    }
  }
  return recs;
}

function formatEvidenceFindingPure(
  row: EvidenceRowData,
  t: ReturnType<typeof createTranslator>,
): string {
  if (row.finding_key) {
    const finding = t.resolveLabel(row.finding_key, row.finding, row.finding_params);
    if (finding) return finding;
  } else if (row.finding) {
    return row.finding;
  }
  if (row.observation) {
    const { label_key, label, label_params, value, unit, pick } = row.observation;
    return t.tr(pick === 'series.last' ? 'evidence.latest' : 'evidence.observation', {
      label: t.resolveLabel(label_key, label, label_params),
      value: formatDocMetric(value, unit, t.isEn, '—', t.isTraditional),
    });
  }
  if (row.observed_counts) {
    const parts: string[] = [];
    for (const key of ['series', 'logLines', 'errorLines', 'traces', 'errorTraces', 'restarts']) {
      const val = row.observed_counts[key];
      if (val !== undefined) {
        parts.push(t.tr(`evidence.counts.${key}`, { count: val, value: formatDocMetric(val, 'count', t.isEn, '—', t.isTraditional) }));
      }
    }
    if (parts.length > 0) return parts.join(' · ');
  }
  return row.summary || t.tr(row.state === 'empty' ? 'blocks.missingData' : 'evidence.noFinding');
}

/* ---------- Main pure builder ---------- */

export function buildVersionExportDoc(
  data: VersionExport,
  language: string,
  templateKey?: string,
  siteTimezone?: string,
): ReportDoc {
  const { snapshot, id, status, object, version } = data;
  const resolvedKey = inferTemplateKey(snapshot, templateKey || data.template_key || '');
  const prefix =
    resolvedKey === 'incident-postmortem' ? 'PM' : resolvedKey === 'rca-investigation' ? 'INC' : 'RPT';
  const enrichedSnapshot: PageSnapshotExt = {
    ...snapshot,
    header: {
      ...snapshot.header,
      report_no: snapshot.header.report_no || (id > 0 ? `${prefix}-${id}` : undefined),
      status,
      object,
      version,
    },
  };
  return buildReportDoc(
    enrichedSnapshot,
    resolvedKey,
    language,
    resolveExportTimezone(data.timezone, snapshot.timezone, siteTimezone),
    data.published_at,
  );
}

/** Builds the document from a snapshot. Pure; language picks labels; timezone formats times. */
export function buildReportDoc(
  snapshot: PageSnapshot,
  templateKey: string,
  language: string,
  timezone: string,
  publishedAt?: string,
): ReportDoc {
  const snap = snapshot as PageSnapshotExt;
  const tz = resolveExportTimezone(timezone, snap.timezone);
  const t = createTranslator(language, tz);
  const resolvedKey = inferTemplateKey(snap, templateKey);

  const localizedBlocks = localizeBlocksPure(snap.blocks ?? [], snap, t);

  // 1. Appendix A: 1:1 with snapshot.sources (built first so figures/tables can cite A-N).
  const sourceRefToEntry = new Map<string, { id: string; src: SnapshotSource }>();
  const appendixAItems: ReportAppendix['items'] = (snap.sources ?? []).map((src, idx) => {
    const id = `A-${idx + 1}`;
    sourceRefToEntry.set(src.ref, { id, src });
    const ds = datasourceDisplayName(src, t);
    const meta = src.meta;
    const title = meta?.title && meta.title !== src.kind ? `${ds} · ${meta.title}` : `${ds} · ${t.toolLabel(src.kind)}`;
    const period = formatPeriodPair(meta?.window_start, meta?.window_end, tz);
    const windowStr = period ? `${period.start}–${period.end}` : undefined;
    const bodyParts: string[] = [t.toolLabel(src.kind)];
    if (meta?.step_seconds && meta.step_seconds > 0) {
      bodyParts.push(t.tr('doc.appendix.stepLabel', { step: formatDurationSec(meta.step_seconds, t.isEn) }));
    }
    if (meta?.samples !== undefined && meta.samples >= 0) {
      bodyParts.push(t.tr('doc.appendix.samplesLabel', { count: meta.samples }));
    }
    if (meta?.fetched_at) {
      const fetched = formatAbsDateTime(meta.fetched_at, tz);
      if (fetched) bodyParts.push(t.tr('doc.appendix.fetchedLabel', { time: `${fetched} (${tz})` }));
    }
    return {
      id,
      title: /^(?:m\d+:)?E\d+$/.test(src.ref) ? [src.ref, title].join(' · ') : title,
      body: bodyParts.join(' · '),
      query: meta?.query || undefined,
      window: windowStr,
      refs: [src.ref],
    };
  });

  // 2. Partition blocks into summary KPIs, appendices (B/C/D), and body candidates.
  // The template's catalog blurb ("what this report covers") is not a finding: it never stands in for a conclusion.
  const catalogSummary = t.tr(`templates.summaries.${resolvedKey}`, undefined, '');
  const headerSummary = cleanReportConclusion(
    t.resolveLabel(snap.header.summary_key, snap.header.summary),
    snap.warnings,
  ).trim();
  const rawSummary = headerSummary && headerSummary !== catalogSummary ? headerSummary : '';
  const kpiBlocks: ResolvedBlock[] = [];
  const evidenceBlocks: ResolvedBlock[] = [];
  const gapBlocks: ResolvedBlock[] = [];
  const processBlocks: ResolvedBlock[] = [];
  const bodyBlocks: ResolvedBlock[] = [];

  let skippedPrimaryCallout = false;
  let acceptLeadingStats = true;
  for (const block of localizedBlocks) {
    if (block.type === 'evidence') {
      evidenceBlocks.push(block);
      acceptLeadingStats = false;
      continue;
    }
    if (block.key === 'gaps') {
      gapBlocks.push(block);
      acceptLeadingStats = false;
      continue;
    }
    if (block.key === 'process') {
      processBlocks.push(block);
      acceptLeadingStats = false;
      continue;
    }
    if (
      !skippedPrimaryCallout &&
      block.type === 'callout' &&
      (block.key === 'conclusion' || block.key === 'summary' || block.key === 'urgency' || rawSummary.length > 0)
    ) {
      skippedPrimaryCallout = true;
      continue;
    }
    const isPrimaryStatsKey =
      block.type === 'stats' &&
      (block.key === 'metrics' ||
        block.key === 'counts' ||
        block.key === 'quantiles' ||
        block.key === 'severity' ||
        /-metrics-\d+$/.test(block.key));
    if (block.type === 'stats' && (acceptLeadingStats || isPrimaryStatsKey)) {
      kpiBlocks.push(block);
      continue;
    }
    acceptLeadingStats = false;
    bodyBlocks.push(block);
  }

  // 3. Build numbered sections with continuous Figure N and Table N numbering.
  const specs = TEMPLATE_SECTIONS[resolvedKey] ?? TEMPLATE_SECTIONS['general-analysis'];
  const blockByKey = new Map<string, ResolvedBlock>();
  for (const b of bodyBlocks) {
    blockByKey.set(b.key, b);
  }

  const usedKeys = new Set<string>();
  const sectionGroups: { spec: SectionSpec; blocks: ResolvedBlock[] }[] = [];
  for (const spec of specs) {
    const matched: ResolvedBlock[] = [];
    for (const k of spec.blockKeys) {
      const b = blockByKey.get(k);
      if (b && !usedKeys.has(b.key)) {
        usedKeys.add(b.key);
        matched.push(b);
      }
    }
    if (matched.length > 0) {
      sectionGroups.push({ spec, blocks: matched });
    }
  }

  const leftover = bodyBlocks.filter(b => !usedKeys.has(b.key));
  if (leftover.length > 0) {
    sectionGroups.push({
      spec: {
        number: String(sectionGroups.length + 1),
        titleKey: sectionGroups.length === 0 ? 'doc.sections.keyFindings' : 'doc.sections.additionalContext',
        blockKeys: leftover.map(b => b.key),
      },
      blocks: leftover,
    });
  }

  let figSeq = 0;
  let tblSeq = 0;
  const metaFigures: ReportMeta['figures'] = [];
  const metaTables: ReportMeta['tables'] = [];

  const sections: ReportSection[] = sectionGroups.map((group, idx) => {
    const number = String(idx + 1);
    const figures: ReportFigure[] = [];
    const tables: ReportTable[] = [];
    const otherBlocks: ResolvedBlock[] = [];
    const items: ReportSectionItem[] = [];
    const lead: string[] = [];

    for (const block of group.blocks) {
      if (isFigureBlock(block)) {
        figSeq += 1;
        const reference = referenceTopologyLabel(block, ref => sourceRefToEntry.get(ref)?.src.meta, t.tr, tz);
        const caption = reference?.title ?? deriveFigureCaption(block, t, tz);
        const subcaption = reference?.note ?? buildFigureSubcaption(block, tz);
        const source = buildSourceLine(block.refs, sourceRefToEntry, t, tz);
        const figure: ReportFigure = { number: figSeq, caption, subcaption, source, block };
        figures.push(figure);
        items.push({ kind: 'figure', figure });
        metaFigures.push({ number: figSeq, caption });
      } else if (isTableBlock(block)) {
        tblSeq += 1;
        const caption = block.takeaway
          ? stripTrailingPunct(block.takeaway)
          : block.title || t.tr('doc.table.defaultCaption');
        const source = (block.refs?.length ?? 0) > 0 ? buildSourceLine(block.refs, sourceRefToEntry, t, tz) : undefined;
        const table: ReportTable = { number: tblSeq, caption, source, block };
        tables.push(table);
        items.push({ kind: 'table', table });
        metaTables.push({ number: tblSeq, caption });
      } else {
        otherBlocks.push(block);
        items.push({ kind: 'block', block });
      }
    }

    const takeawayTitle = group.blocks.find(b => b.takeaway)?.takeaway;
    const title = takeawayTitle
      ? stripTrailingPunct(takeawayTitle)
      : t.tr(group.spec.titleKey);

    if (figures.length > 0 && figures[0].subcaption) {
      // Keep lead concise (<= 3 sentences) when section contains narrative or multi-block context.
      if (group.blocks.some(b => b.type === 'timeline') && figures.length > 0) {
        lead.push(figures[0].caption);
      }
    }

    return {
      number,
      title,
      lead: lead.slice(0, 3),
      figures,
      tables,
      blocks: otherBlocks,
      items,
    };
  });

  // 4. Cover fields.
  const kind = t.tr(`doc.kinds.${resolvedKey}`, undefined, t.tr(`templates.titles.${resolvedKey}`, undefined, t.tr('doc.kinds.default')));
  const investigation = resolvedKey === 'rca-investigation' || (resolvedKey !== 'incident-postmortem' && Boolean(snap.header.verdict));
  const lowerStatus = snap.header.status?.trim().toLowerCase() ?? '';
  const isInconclusive = lowerStatus === 'inconclusive' || snap.header.verdict === 'inconclusive';

  const firstCallout = localizedBlocks.find(b => b.type === 'callout');
  const calloutPts = ((firstCallout?.data as CalloutBlockData | undefined)?.points ?? []);
  const rawCalloutTitle = firstCallout?.title?.trim() ?? '';
  const meaningfulCalloutTitle =
    rawCalloutTitle &&
    rawCalloutTitle !== t.tr('blocks.defaultTitle.callout') &&
    rawCalloutTitle !== t.tr('pages.conclusion.title')
      ? rawCalloutTitle
      : '';
  const calloutConclusion =
    isInconclusive && meaningfulCalloutTitle === t.tr('pages.conclusion.insufficient_evidence')
      ? t.tr('doc.cover.inconclusiveTitle')
      : meaningfulCalloutTitle;

  const genericTitleKeys = new Set(['pages.report.title', 'pages.inspection.title', 'pages.postmortem.summary']);
  const genericTitleTexts = new Set([
    kind,
    t.tr('pages.report.title'),
    t.tr('pages.inspection.title'),
    t.tr('pages.postmortem.summary'),
    t.tr('kinds.investigation'),
    t.tr('kinds.postmortem'),
    t.tr('kinds.inspection'),
    t.tr('kinds.brief'),
    t.tr('kinds.conversation'),
    t.tr(`templates.titles.${resolvedKey}`),
    t.tr('doc.kinds.default'),
  ]);
  const rawHeaderTitle =
    !snap.header.title?.trim() && snap.header.title_key && genericTitleKeys.has(snap.header.title_key)
      ? ''
      : cleanReportConclusion(t.resolveLabel(snap.header.title_key, snap.header.title), snap.warnings).trim();
  const meaningfulHeaderTitle =
    rawHeaderTitle && !KNOWN_TEMPLATE_KEYS.has(rawHeaderTitle) && !genericTitleTexts.has(rawHeaderTitle)
      ? rawHeaderTitle
      : '';
  const rawHeadline = cleanReportConclusion(snap.header.headline ?? '', snap.warnings).trim();

  // The cover names the report; conclusions belong on the summary page, not in the title.
  const coverTitle = compressTitle(meaningfulHeaderTitle || kind, t.isEn ? 72 : 30);

  const impactKv = bodyBlocks.find(b => b.key === 'impact' && b.type === 'kv');
  const kvObject = ((impactKv?.data as KvBlockData | undefined)?.pairs ?? []).find(
    p => p.field?.pick === 'object',
  )?.field?.value;
  const subjectObject = localizedBlocks.find(b => b.subject?.object)?.subject?.object;
  const coverObject =
    snap.header.object?.trim() ||
    (typeof kvObject === 'string' && kvObject.trim()) ||
    subjectObject ||
    '—';

  // Period: explicit header.period -> min/max source windows -> chart windows.
  let periodStart = snap.header.period?.start;
  let periodEnd = snap.header.period?.end;
  if (!periodStart || !periodEnd) {
    let minMs = Infinity;
    let maxMs = -Infinity;
    for (const src of snap.sources ?? []) {
      const a = src.meta?.window_start ? Date.parse(src.meta.window_start) : NaN;
      const b = src.meta?.window_end ? Date.parse(src.meta.window_end) : NaN;
      if (Number.isFinite(a)) minMs = Math.min(minMs, a);
      if (Number.isFinite(b)) maxMs = Math.max(maxMs, b);
    }
    if (!Number.isFinite(minMs) || !Number.isFinite(maxMs)) {
      for (const b of localizedBlocks) {
        if ((b.type === 'chart' || b.type === 'sparkline') && b.data) {
          const cd = b.data as ChartBlockData;
          const window = chartWindow(cd.window);
          if (window) {
            minMs = Math.min(minMs, window[0]);
            maxMs = Math.max(maxMs, window[1]);
          } else if (cd.coverage?.observed) {
            minMs = Math.min(minMs, cd.coverage.observed[0]);
            maxMs = Math.max(maxMs, cd.coverage.observed[1]);
          }
        }
      }
    }
    if (Number.isFinite(minMs) && Number.isFinite(maxMs) && minMs <= maxMs) {
      periodStart = new Date(minMs).toISOString();
      periodEnd = new Date(maxMs).toISOString();
    }
  }
  const period = formatPeriodPair(periodStart, periodEnd, tz);

  const generatedIso = snap.header.generated_at;
  const generatedStamp = formatAbsDateTime(generatedIso, tz);
  const publishedStamp = generatedStamp ? '' : formatAbsDateTime(publishedAt, tz);
  const timestamp: ReportCover['timestamp'] = {
    kind: publishedStamp ? 'published' : 'generated',
    value: `${generatedStamp || publishedStamp || t.tr('table.values.unknown')} (${tz})`,
  };

  const reportNo = deriveReportNo(snap, resolvedKey, generatedIso, tz);
  const version = `v${snap.header.version ?? 1}`;
  // Postmortems carry their own review. A finished run and an adopted candidate
  // say nothing about the review of the frozen investigation version.
  const review: ReportCover['review'] = !investigation && (snap.header.review === 'draft' || snap.header.review === 'confirmed')
    ? snap.header.review : undefined;
  const reviewLabel = review ? t.tr(`doc.cover.review.${review}`) : undefined;
  const confirmed = review ? review === 'confirmed' : lowerStatus === 'confirmed' && !isInconclusive;
  const confirmedBy = confirmed ? snap.header.confirmed_by?.trim() || undefined : undefined;
  const confirmedStamp = confirmed ? formatAbsDateTime(snap.header.confirmed_at, tz) : '';
  const confirmedAt = confirmedStamp ? `${confirmedStamp} (${tz})` : undefined;
  const generatedBy = snap.header.generated_by?.trim() || t.tr('doc.cover.generatedByDefault');
  const classification = t.classificationLabel(snap.header.classification);
  const verdictKey = investigation && investigationVerdictKey(snap.header.verdict, lowerStatus);
  const completed = investigation && (lowerStatus === 'done' || lowerStatus === 'completed');
  const effectiveStatus = reviewLabel ?? (completed
    ? t.tr('detail.investigationComplete')
    : verdictKey ? t.tr(verdictKey) : t.statusLabel(lowerStatus || (investigation ? 'unknown' : undefined)));

  let footerNotice: string | undefined;
  if (review === 'draft') {
    footerNotice = t.tr(snap.header.footer_key || 'doc.cover.postmortemDraft', undefined, t.tr('doc.cover.postmortemDraft'));
  } else if (!confirmed && investigation && (lowerStatus === 'rejected' || isInconclusive)) {
    footerNotice = verdictKey ? t.tr(verdictKey) : t.statusLabel(lowerStatus);
  } else if (!confirmed && lowerStatus === 'awaiting_review') {
    footerNotice = t.tr('doc.cover.aiUnconfirmed');
  } else if (!confirmed && investigation) {
    footerNotice = t.tr('doc.cover.unreviewed');
    if (completed && verdictKey) footerNotice = `${t.tr(verdictKey)} · ${footerNotice}`;
  }

  const cover: ReportCover = {
    kind,
    title: coverTitle,
    object: coverObject,
    ...(period ? { period } : {}),
    reportNo,
    version,
    timestamp,
    generatedBy,
    ...(confirmedBy ? { confirmedBy } : {}),
    ...(confirmedAt ? { confirmedAt } : {}),
    ...(review ? { review, reviewLabel } : {}),
    status: effectiveStatus,
    classification,
  };

  // 5. Executive Summary.
  const conclusionText =
    rawSummary ||
    rawHeadline ||
    calloutPts[0] ||
    calloutConclusion ||
    coverTitle;

  const points: ReportPoint[] = [];
  for (const rawPt of snap.header.points ?? []) {
    const cleaned = cleanReportConclusion(rawPt, snap.warnings).trim();
    const point = extractEvidenceRefText(cleaned);
    if (point.text) points.push(point);
    if (points.length >= 3) break;
  }
  if (points.length === 0) {
    for (const fig of sections.flatMap(section => section.figures)) {
      if (points.length >= 3) break;
      if (fig.block.state === 'missing') continue;
      const figRef = t.tr('doc.figure.prefix', { number: fig.number });
      points.push({ text: fig.caption, refs: [figRef], figureNumber: fig.number });
    }
  }

  if (investigation && points.length === 0) {
    for (const block of evidenceBlocks) {
      const rows = (block.data as EvidenceBlockData | undefined)?.rows ?? [];
      for (const row of rows) {
        if (points.length >= 2) break;
        if (row.state !== 'abnormal' || !(row.finding?.trim() || row.finding_key || row.observation)) continue;
        const text = formatEvidenceFindingPure(row, t);
        if (text !== conclusionText && !points.some(point => point.text === text)) {
          points.push({ text, refs: [row.ref] });
        }
      }
    }
  }

  const kpis = buildKpis(kpiBlocks, t);
  let impact = snap.header.impact?.trim() || '';
  if (!impact && investigation) impact = t.tr('doc.summary.impactUnknown');
  if (!impact) {
    const parts: string[] = [];
    if (coverObject && coverObject !== '—') parts.push(coverObject);
    for (const kpi of kpis.slice(0, 2)) {
      if (kpi.value !== '—') parts.push(`${kpi.label} ${kpi.value}`);
    }
    impact = parts.length > 0 ? parts.join(' · ') : t.tr('doc.summary.impactUnknown');
  }

  const recommendations = buildRecommendations(snap, localizedBlocks);

  // Keep limitations visible on the cover even when the findings are grouped in the appendix.
  const evidenceReview: string[] = [];
  let openGap: string | undefined;
  if (investigation) {
    const evidence = evidenceBlocks.find(block => block.key === 'evidence') ?? evidenceBlocks[0];
    const data = evidence?.data as EvidenceBlockData | undefined;
    for (const { state, count } of evidenceBreakdown(data)) {
      evidenceReview.push(`${t.tr(`evidence.state.${state}`)} ${count}`);
    }
    if (!data?.rows?.length) evidenceReview.push(t.tr('detail.noEvidenceRows'));
    const open = gapBlocks.flatMap(block => (block.data as ChecklistBlockData | undefined)?.items ?? [])
      .filter(item => item.result !== 'pass');
    const count = Math.max(open.length, snap.header.gap_count ?? 0);
    if (count) evidenceReview.push(t.tr('detail.gapBadge', { count }));
    if (isInconclusive) {
      for (const item of open) {
        const text = item.label_key ? t.resolveLabel(item.label_key, item.text, item.label_params) : item.text;
        if (text?.trim()) {
          openGap = text.trim();
          break;
        }
      }
    }
  }

  const summary: ReportSummary = {
    conclusion: conclusionText,
    points,
    impact,
    ...(evidenceReview.length ? { evidenceReview: evidenceReview.join(' · ') } : {}),
    ...(openGap && { openGap }),
    recommendations,
    kpis,
  };

  // 6. Appendices B, C, D.
  const appendices: ReportAppendix[] = [];
  if (appendixAItems.length > 0) {
    appendices.push({ letter: 'A', title: t.tr('doc.appendix.A'), items: appendixAItems });
  }

  const appendixBItems: ReportAppendix['items'] = [];
  let normalCount = 0;
  let emptyCount = 0;
  const normalRefs: string[] = [];
  const emptyRefs: string[] = [];
  for (const evBlock of evidenceBlocks) {
    const rows = ((evBlock.data ?? {}) as EvidenceBlockData).rows ?? [];
    for (const row of rows) {
      const refs = [...new Set([row.ref, ...(row.refs ?? [])].filter(Boolean))];
      const count = row.count ?? (refs.length || 1);
      const normState = (row.state ?? '').trim().toLowerCase();
      if (normState === 'normal') {
        normalCount += count;
        normalRefs.push(...refs);
        continue;
      }
      if (normState === 'empty' || normState === 'no_data' || normState === 'nodata') {
        emptyCount += count;
        emptyRefs.push(...refs);
        continue;
      }
      const hasFinding = Boolean(
        row.finding_key ||
          row.finding?.trim() ||
          row.observation ||
          row.observed_counts ||
          row.summary?.trim(),
      );
      const stateLabel = t.evidenceStateLabel(row.state, hasFinding);
      appendixBItems.push({
        id: row.ref || `B-${appendixBItems.length + 1}`,
        title: `${t.toolLabel(row.tool)} · ${stateLabel}`,
        body: formatEvidenceFindingPure(row, t),
        refs,
      });
    }
  }
  if (normalCount > 0) {
    appendixBItems.push({
      id: `B-${appendixBItems.length + 1}`,
      title: t.tr('evidence.state.normal'),
      body: [t.tr('doc.appendix.normalFolded', { count: normalCount }), normalRefs.join(', ')].filter(Boolean).join(' · '),
      refs: normalRefs,
    });
  }
  if (emptyCount > 0) {
    appendixBItems.push({
      id: `B-${appendixBItems.length + 1}`,
      title: t.tr('evidence.state.empty'),
      body: [t.tr('doc.appendix.emptyFolded', { count: emptyCount }), emptyRefs.join(', ')].filter(Boolean).join(' · '),
      refs: emptyRefs,
    });
  }
  if (appendixBItems.length > 0) {
    appendices.push({ letter: 'B', title: t.tr('doc.appendix.B'), items: appendixBItems });
  }

  const appendixCItems: ReportAppendix['items'] = [];
  if (footerNotice) {
    appendixCItems.push({
      id: `C-${appendixCItems.length + 1}`,
      title: t.tr('doc.appendix.unconfirmedTitle'),
      body: lowerStatus === 'awaiting_review' && !review && !isInconclusive ? t.tr('doc.appendix.unconfirmedNote') : footerNotice,
    });
  }
  for (const gapBlock of gapBlocks) {
    const items = ((gapBlock.data ?? {}) as ChecklistBlockData).items ?? [];
    for (const item of items) {
      const text = item.label_key
        ? t.resolveLabel(item.label_key, item.text, item.label_params)
        : item.text || '';
      if (!text.trim()) continue;
      appendixCItems.push({
        id: `C-${appendixCItems.length + 1}`,
        title: t.tr('doc.appendix.gapTitle'),
        body: text.trim(),
      });
    }
  }
  const seenWarnings = new Set<string>();
  for (const w of snap.warnings ?? []) {
    if (!w.code || seenWarnings.has(w.code)) continue;
    seenWarnings.add(w.code);
    const msg = t.tr(`warnings.${w.code}`, undefined, t.tr('warnings.generic'));
    appendixCItems.push({
      id: `C-${appendixCItems.length + 1}`,
      title: t.tr('doc.appendix.warningTitle'),
      body: msg,
    });
  }
  for (const b of localizedBlocks) {
    if (b.truncated) {
      appendixCItems.push({
        id: `C-${appendixCItems.length + 1}`,
        title: t.tr('doc.appendix.truncatedTitle'),
        body: t.tr('doc.appendix.truncatedNote', { title: b.title || t.tr(`blocks.defaultTitle.${b.type}`) }),
      });
    }
  }
  if (appendixCItems.length > 0) {
    appendices.push({ letter: 'C', title: t.tr('doc.appendix.C'), items: appendixCItems });
  }

  const appendixDItems: ReportAppendix['items'] = [];
  for (const proc of processBlocks) {
    const items = ((proc.data ?? {}) as StatsBlockData).items ?? [];
    for (const item of items) {
      const label = t.resolveLabel(item.label_key, item.label, item.label_params) || proc.title || t.tr('doc.appendix.D');
      const unit = item.pick === 'duration_ms' ? 'ms' : item.unit || 'count';
      const val =
        item.state === 'missing' || item.value === null || item.value === undefined
          ? '—'
          : formatDocMetric(item.value, unit, t.isEn, '—', t.isTraditional);
      appendixDItems.push({
        id: `D-${appendixDItems.length + 1}`,
        title: label,
        body: val,
      });
    }
  }
  if (appendixDItems.length > 0) {
    appendices.push({ letter: 'D', title: t.tr('doc.appendix.D'), items: appendixDItems });
  }

  // 7. Running header / footer metadata.
  const shortHeaderTitle = compressTitle(coverTitle, t.isEn ? 48 : 22);
  const footerTimeKey = timestamp.kind === 'published' ? 'doc.meta.publishedFooter' : 'doc.meta.generatedFooter';
  const footerParts = [
    'Picus',
    reportNo,
    version,
    t.tr(footerTimeKey, { time: timestamp.value }),
    ...(footerNotice ? [footerNotice] : []),
  ];

  const meta: ReportMeta = {
    header: `${shortHeaderTitle} · ${classification} · ${effectiveStatus}`,
    footer: footerParts.join(' · '),
    aiUnconfirmed: Boolean(footerNotice),
    ...(footerNotice ? { footerNotice } : {}),
    timezone: tz,
    figures: metaFigures,
    tables: metaTables,
  };

  return { cover, summary, sections, appendices, meta };
}

function sanitizePart(raw: string, maxLen: number): string {
  return raw
    .replace(/[\\/:*?"<>|\u0000-\u001f]+/g, '-')
    .replace(/\s+/g, '-')
    .replace(/-+/g, '-')
    .replace(/^-|-$/g, '')
    .slice(0, maxLen);
}

/** Formats export filename as `报告类型-对象-日期` (with version suffix). */
export function formatExportFileName(doc: ReportDoc, ext = 'html'): string {
  const kind = sanitizePart(doc.cover.kind, 32) || 'report';
  const rawObj = doc.cover.object && doc.cover.object !== '—' ? sanitizePart(doc.cover.object, 32) : '';
  const datePattern = /(\d{4})-(\d{2})-(\d{2})/;
  const dateMatch = doc.cover.period?.end.match(datePattern)
    ?? doc.cover.period?.start.match(datePattern)
    ?? doc.cover.timestamp.value.match(datePattern);
  const dateStr = dateMatch ? `${dateMatch[1]}${dateMatch[2]}${dateMatch[3]}` : '';
  const ver = sanitizePart(doc.cover.version, 12);
  const parts = [kind, rawObj, dateStr, ver].filter(Boolean);
  return `${parts.join('-')}.${ext}`;
}
