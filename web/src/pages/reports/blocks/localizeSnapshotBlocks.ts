import { displayTakeaway } from '../format';
import { cleanReportConclusion, legacySignalLabel, type usePageLabels } from '../labels';
import type {
  CalloutBlockData,
  ChartBlockData,
  EvidenceBlockData,
  PageSnapshot,
  ResolvedBlock,
  ResolvedField,
  SnapshotWarning,
  StatsBlockData,
} from '../types';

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
const legacyMetricKeys: Record<string, string> = {
  最新值: 'pages.metrics.latest', 峰值: 'pages.metrics.peak', 平均值: 'pages.metrics.average',
  较首点变化: 'pages.metrics.change', 当前值: 'pages.metrics.current', 显示项数: 'pages.metrics.shownItems',
  显示单元数: 'pages.metrics.shownCells', 显示点数: 'pages.metrics.shownPoints', 最大值: 'pages.metrics.maximum',
};
const legacySlotLabelKeys: Record<string, string> = {
  活跃告警: 'pages.briefSlots.alerts',
  未解决事件: 'pages.briefSlots.activeIncidents',
  待审批: 'pages.briefSlots.approvals',
  未处理严重发现: 'pages.slots.critical',
  未处理高危发现: 'pages.slots.high',
  本周已修复高危发现: 'pages.slots.fixed',
  本周已扫描主机: 'pages.slots.scanned',
};
const rollupSuffix = /-metrics-\d+$/;

// Before excerpts had a title key, appendExcerpts paired each generated block
// (possibly suffixed on a template key collision) with its sole message ref.
function legacyExcerptTitle(block: ResolvedBlock) {
  if (block.type !== 'text' || block.title || block.refs?.length !== 1) return;
  const id = /^excerpt-(\d+)(?:-\d+)?$/.exec(block.key)?.[1];
  if (id && block.refs[0] === `conversation_message:${id}`) return 'blocks.originalReplyExcerpt';
}

/**
 * Localizes block titles, metric rollup labels, chart series labels, and legacy evidence rows.
 * Used by the page, version diff and document exports before layout-specific formatting.
 */
export function localizeSnapshotBlocks(
  raw: ResolvedBlock[],
  warnings: SnapshotWarning[] | undefined,
  resolveLabel: ReturnType<typeof usePageLabels>['resolveLabel'],
  t: (key: string) => string,
  snapshot?: PageSnapshot,
): ResolvedBlock[] {
  // A single-panel export still needs its sibling rollup to identify legacy series labels.
  const legacyCharts = new Set<string>();
  for (const card of snapshot?.blocks ?? raw) {
    if (card.type !== 'stats' || card.hidden || card.state === 'hidden' || card.state === 'missing' || !rollupSuffix.test(card.key)) continue;
    const stats = card.data as StatsBlockData | undefined;
    if (stats?.items?.some(item => item.label && !item.label_key && Object.hasOwn(legacyMetricKeys, item.label))) {
      legacyCharts.add(card.key.replace(rollupSuffix, ''));
    }
  }
  const rolls = new Map<string, { title?: string; value: ResolvedField }>();
  const localized = raw.map(block => {
    const legacyKey = legacyPanelKeys[`${block.key}:${block.title}`];
    const rollup = block.type === 'stats' && rollupSuffix.test(block.key);
    const titleKey = block.title_key || legacyKey || legacyExcerptTitle(block);
    const title = titleKey
      ? resolveLabel(titleKey, block.title, block.title_params)
      : rollup && block.title
        ? block.title === '关键指标' ? t('blocks.defaultTitle.stats') : legacySignalLabel(block.title, resolveLabel)
        : block.title;
    let data = block.data;
    if (block.type === 'callout') {
      const callout = (data ?? {}) as CalloutBlockData;
      const points = callout.points?.map(point => cleanReportConclusion(point, warnings));
      if (points?.some((point, index) => point !== callout.points?.[index])) {
        return { ...block, title, data: { ...callout, points: points.filter(Boolean) }, interpolations: undefined };
      }
    }
    if (block.type === 'stats' && data) {
      const stats = data as StatsBlockData;
      const keys = rollup ? legacyMetricKeys : legacySlotLabelKeys;
      const items = stats.items?.map(item => {
        if (item.label_key || !item.label || !Object.hasOwn(keys, item.label)) return item;
        return { ...item, label_key: keys[item.label] };
      });
      data = { ...stats, items };
      const latest = rollup && items?.find(item => item.pick === 'series.last' && item.state === 'ok');
      if (latest && !block.hidden && block.state !== 'hidden' && block.state !== 'missing') rolls.set(latest.ref, { title, value: latest });
    }
    if ((block.type === 'chart' || block.type === 'sparkline') && data) {
      const chart = data as ChartBlockData;
      const legacyChart = legacyKey || legacyCharts.has(block.key);
      if (chart.series?.some(series => series.label_key || legacyChart)) {
        data = {
          ...chart,
          series: chart.series.map(series => ({
            ...series,
            label: series.label_key
              ? resolveLabel(series.label_key, series.label, series.label_params)
              : legacyChart ? legacySignalLabel(series.label, resolveLabel) : series.label,
          })),
        };
      }
    }
    return { ...block, title, data, takeaway: displayTakeaway(block, snapshot) };
  });
  return localized.map(block => {
    if (block.type !== 'evidence' || !block.data) return block;
    const data = block.data as EvidenceBlockData;
    const rows = data.rows?.map(row => {
      const roll = rolls.get(row.ref);
      if (row.finding || row.observation || row.tool !== 'query_promql' || !/^1 条序列，最新值 /.test(row.summary ?? '') || !roll) return row;
      return { ...row, observation: { ...roll.value, label: roll.title, label_key: undefined } };
    });
    return { ...block, data: { ...data, rows } };
  });
}
