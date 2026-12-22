import enInvestigate from '../../locales/en/investigate.json';
import enReports from '../../locales/en/reports.json';
import enToolsets from '../../locales/en/toolsets.json';
import zhInvestigate from '../../locales/zh-CN/investigate.json';
import zhReports from '../../locales/zh-CN/reports.json';
import zhToolsets from '../../locales/zh-CN/toolsets.json';
import zhTwInvestigate from '../../locales/zh-TW/investigate.json';
import zhTwReports from '../../locales/zh-TW/reports.json';
import zhTwToolsets from '../../locales/zh-TW/toolsets.json';
import {
  dateParts,
  displayTakeaway,
  formatMetricValue,
  formatPercentLiteral,
  formatExportInstant,
  resolveExportTimezone,
} from './format';
import { cleanReportConclusion, formatReportLabelParams } from './labels';
import type {
  CalloutBlockData,
  ChartBlockData,
  KvBlockData,
  PageSnapshot,
  ResolvedBlock,
  ResolvedHeader,
  StatsBlockData,
} from './types';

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

export type PageSnapshotExt = PageSnapshot & {
  header: ResolvedHeaderExt;
};

/* ---------- Pure i18n & formatting helpers ---------- */

const MINUS = '\u2212';
export const KNOWN_TEMPLATE_KEYS = new Set(Object.keys(TEMPLATE_SECTIONS));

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

export function createTranslator(language: string, timezone: string) {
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

export function formatDurationSec(seconds: number, isEn: boolean, isTraditional = false): string {
  const abs = Math.abs(seconds);
  const sign = seconds < 0 ? MINUS : '';
  if (abs === 0) return '0 s';
  if (abs < 1) {
    const ms = abs * 1000;
    return `${sign}${formatNum(ms, isEn, { maximumSignificantDigits: 15 }, isTraditional)} ms`;
  }
  if (abs < 60 || !Number.isInteger(abs)) {
    return `${sign}${formatNum(abs, isEn, { maximumSignificantDigits: 15 }, isTraditional)} s`;
  }
  const mins = Math.floor(abs / 60);
  const secs = abs % 60;
  if (mins < 60) {
    if (isEn) return secs > 0 ? `${sign}${mins} min ${secs} s` : `${sign}${mins} min`;
    return secs > 0 ? `${sign}${mins} 分 ${secs} 秒` : `${sign}${mins} ${isTraditional ? '分鐘' : '分钟'}`;
  }
  if (secs) return sign + formatNum(abs, isEn, undefined, isTraditional) + ' s';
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
  if (typeof value !== 'number' || !Number.isFinite(value)) return empty;

  const u = (unit ?? '').trim();
  if (u === 'ms' && Math.abs(value) < 1000) return formatNum(value, isEn, { maximumSignificantDigits: 15 }, isTraditional) + ' ms';
  if (u === 'ms') return formatDurationSec(value / 1000, isEn, isTraditional);
  if (u === 's') return formatDurationSec(value, isEn, isTraditional);
  if (u === 'min') {
    const abs = Math.abs(value);
    if (abs >= 60 || (abs > 0 && abs < 0.1)) return formatDurationSec(value * 60, isEn, isTraditional);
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
    const num = formatNum(signed, isEn, v > 0 && v < 1 ? { maximumSignificantDigits: 4 } : { maximumFractionDigits: idx === 0 ? 0 : 1 }, isTraditional);
    const suffix = u.endsWith('/s') ? `${units[idx]}/s` : units[idx];
    return `${num} ${suffix}`;
  }
  if (u === 'ratio' || u === '%' || u === 'percent' || u === 'pct') {
    const points = u === 'ratio' ? value * 100 : value;
    if (points !== 0 && Math.abs(points) < 0.005) {
      return formatNum(points, isEn, { maximumSignificantDigits: 4 }, isTraditional) + '%';
    }
    return formatMetricValue(value, u);
  }
  if (u === 'pp') {
    const abs = Math.abs(value);
    const num = formatNum(value, isEn, abs > 0 && abs < 0.005 ? { maximumSignificantDigits: 4 } : { maximumFractionDigits: abs > 0 && abs < 10 ? 2 : 1 }, isTraditional);
    return isEn ? `${num} pp` : `${num} ${isTraditional ? '個百分點' : '个百分点'}`;
  }
  if (u === 'count') {
    return formatNum(value, isEn, { maximumSignificantDigits: 15 }, isTraditional);
  }
  const num = formatNum(value, isEn, { maximumSignificantDigits: 15 }, isTraditional);
  return u ? `${num} ${u}` : num;
}

export function formatPeriodPair(startRaw: string | undefined, endRaw: string | undefined, tz: string): { start: string; end: string } | undefined {
  if (!startRaw && !endRaw) return undefined;
  if (startRaw && endRaw) {
    const s = formatExportInstant(startRaw, tz);
    const e = formatExportInstant(endRaw, tz);
    if (!s || !e) return undefined;
    const sameDay = s.slice(0, 10) === e.slice(0, 10);
    return { start: s, end: (sameDay ? e.slice(11) : e) + ' (' + tz + ')' };
  }
  const single = formatExportInstant(startRaw ?? endRaw, tz);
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

export function localizeBlocksPure(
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

    const takeaway = displayTakeaway(block, snapshot);
    return {
      ...block,
      fold: false,
      title: cleanReportConclusion(title, snapshot.warnings),
      takeaway: takeaway ? cleanReportConclusion(takeaway, snapshot.warnings) : undefined,
      data,
    };
  });
}

/* ---------- Template inference & helper utilities ---------- */

export function inferTemplateKey(snapshot: PageSnapshotExt, explicitKey: string): string {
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
