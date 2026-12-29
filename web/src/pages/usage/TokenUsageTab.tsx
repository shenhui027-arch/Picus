import { ExternalLink, Settings2 } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatNumber } from '../../lib/format';
import {
  Badge, buttonClass, Button, ChartSkeleton, EmptyState, HorizontalBarChart, HScrollStrip, InfoTip,
  KpiSparkCard, MatrixHeatmapChart, Pagination, Panel, QuadrantScatterChart, SankeyFlowChart,
  Segmented, SkeletonRows, Table, TableScroll, TBody, Td, Th, THead, Tr, TrendComboChart,
  type BubblePoint, type HorizontalBarItem, type HorizontalBarSeries, type MatrixHeatmapCell,
  type SankeyLink, type SankeyNode, type TrendAxisOption, type TrendSeries,
} from '../../ui';
import {
  computeDeltaRatio, formatCompactTokens, formatCoverage, formatCurrencyCost, formatCurrencyList,
  formatMs, formatPct, formatSavingsList, medianOf, reportedTokens, shortDateLabel,
  useUsageDashboard, useUsageHeatmap, useUsageRuns,
  type DashboardByModel, type DashboardByUser, type UsageCoverage, type UsageKind, type UsageMetric,
  type UsageQueryParams, type UsageRunItem, type UsageSort,
} from './api';

type OverlayMetric = 'cacheHit' | 'p95' | 'errors';
type ScatterMode = 'models' | 'users';
type HeatmapMetric = 'tokens' | 'calls' | 'cacheHit';
type LeaderSort = 'tokens' | 'runs' | 'cacheHit';

const RUNS_PAGE_SIZE = 20;

type UsageRow = DashboardByModel | DashboardByUser | UsageRunItem;

function pricedAmount(row: UsageRow) {
  if ('key' in row) return formatCurrencyList(row.costs_by_currency);
  if ('model' in row) {
    return formatCurrencyList(row.costs_by_currency)
      ?? (row.cost?.total_cost != null ? formatCurrencyCost(row.cost.total_cost, row.cost.currency) : null);
  }
  return row.cost != null ? formatCurrencyCost(row.cost, row.currency) : null;
}

export function TokenUsageTab({
  params,
  metric,
  isAdmin,
  selectedDate,
  sort,
  onSelectDate,
  onSelectModel,
  onSelectUser,
  onSelectKind,
  onChangeSort,
}: {
  params: UsageQueryParams;
  metric: UsageMetric;
  isAdmin: boolean;
  selectedDate: string;
  sort: UsageSort;
  onSelectDate: (date: string) => void;
  onSelectModel: (model: string) => void;
  onSelectUser: (user: string) => void;
  onSelectKind: (kind: UsageKind) => void;
  onChangeSort: (sort: UsageSort) => void;
}) {
  const { t } = useTranslation(['usage', 'ui']);
  const [overlay, setOverlay] = useState<OverlayMetric>('cacheHit');
  const [scatterMode, setScatterMode] = useState<ScatterMode>('models');
  const [heatmapMetric, setHeatmapMetric] = useState<HeatmapMetric>('tokens');
  const [leaderSort, setLeaderSort] = useState<LeaderSort>('tokens');
  const [leaderView, setLeaderView] = useState<'chart' | 'table'>('chart');
  const [runsOffset, setRunsOffset] = useState(0);
  const sourceScope = JSON.stringify([params.days, params.tz, params.kind, params.model, params.user, params.includeSystem]);
  const runsResetKey = `${sourceScope}|${selectedDate}|${sort}`;
  const [prevRunsResetKey, setPrevRunsResetKey] = useState(runsResetKey);
  if (prevRunsResetKey !== runsResetKey) {
    setPrevRunsResetKey(runsResetKey);
    if (runsOffset !== 0) setRunsOffset(0);
  }

  const dashboard = useUsageDashboard(params);
  const heatmap = useUsageHeatmap(params);
  const runs = useUsageRuns({
    ...params,
    date: selectedDate,
    sort,
    limit: RUNS_PAGE_SIZE,
    offset: runsOffset,
  });

  const data = dashboard.data;
  const totals = data?.totals;
  const prevTotals = data?.prev_totals;
  const coverage = totals?.usage_coverage;
  const prevCoverage = prevTotals?.usage_coverage;
  const totalTokens = totals ? reportedTokens(totals.total_tokens, coverage) : null;
  const noReportedUsage = !!coverage?.missing_calls && totalTokens === null;

  const actorLabel = (actorType: string, username: string) => {
    if (actorType !== 'human') return t(`actors.${actorType}`, { defaultValue: username });
    return username;
  };

  const coverageNote = (c?: UsageCoverage) => c?.missing_calls
    ? t('reporting.rate', { pct: formatCoverage(c.reported_ratio) })
    : undefined;

  const tokenCell = (row: UsageRow) => (
    <>
      {formatCompactTokens(reportedTokens(row.total_tokens, row.usage_coverage))}
      {!!row.usage_coverage?.missing_calls && (
        <div className="whitespace-nowrap font-normal text-warn">{coverageNote(row.usage_coverage)}</div>
      )}
    </>
  );

  const costCell = (row: UsageRow) => {
    if (reportedTokens(row.total_tokens, row.usage_coverage) === null) return '—';
    const amount = pricedAmount(row);
    if (amount === null) return 'model' in row ? t(`pricingStatus.${row.pricing_status}`) : '—';
    return row.usage_coverage?.missing_calls || ('pricing_status' in row && row.pricing_status === 'partial')
      ? <span className="inline-flex flex-wrap items-center justify-end gap-1.5">{amount}<Badge tone="warn">{t('pricingStatus.partial')}</Badge></span>
      : amount;
  };

  const kindLabel = (kind: string) => t(`kinds.${kind}`, { defaultValue: kind });

  const tokenSegmentLabel = (seg: string) => t(`tokens.${seg}`, { defaultValue: seg });

  if (runs.data && runsOffset > 0 && runsOffset >= runs.data.total) {
    setRunsOffset(Math.max(0, Math.ceil(runs.data.total / RUNS_PAGE_SIZE) - 1) * RUNS_PAGE_SIZE);
  }

  const dates = useMemo(() => (data?.daily ?? []).map(p => shortDateLabel(p.date)), [data]);
  const fullDates = useMemo(() => (data?.daily ?? []).map(p => p.date), [data]);
  const dailyNotes = useMemo(() => data?.daily.map(p => coverageNote(p.usage_coverage)), [data, t]);
  const hasCacheWrite = useMemo(() => (data?.daily ?? []).some(p => p.cache_write > 0), [data]);
  const hasThinking = useMemo(() => (data?.daily ?? []).some(p => p.thinking > 0), [data]);
  const hasPricedCost = !noReportedUsage && (data?.costs_by_currency.length ?? 0) > 0;
  const zeroUsage = totals !== undefined && (totals.total_tokens ?? 0) === 0;
  const costSummary = formatCurrencyList(data?.costs_by_currency);
  const savingsSummary = formatSavingsList(data?.costs_by_currency);

  const trendSeries = useMemo<TrendSeries[]>(() => {
    const daily = data?.daily ?? [];
    if (metric === 'cost') {
      const currencies = (data?.costs_by_currency ?? []).map(c => c.currency);
      return currencies.map((cur, idx) => ({
        name: `${cur}`,
        type: 'bar', aggregate: 'sum',
        tone: idx === 0 ? 'accent' : idx === 1 ? 'info' : 'ok',
        data: daily.map(p => {
          if (reportedTokens(p.total_tokens, p.usage_coverage) === null) return null;
          const entry = p.costs_by_currency.find(c => c.currency === cur);
          return entry?.total_cost ?? null;
        }),
      }));
    }
    const segment = (key: 'input' | 'cache_read' | 'cache_write' | 'output' | 'thinking') =>
      daily.map(p => reportedTokens(p[key], p.usage_coverage));
    const base: TrendSeries[] = [
      { name: t('tokens.uncached_input'), type: 'bar', aggregate: 'sum', stack: 'tokens', tone: 'info', data: segment('input') },
      { name: t('tokens.cache_read'), type: 'bar', aggregate: 'sum', stack: 'tokens', tone: 'ok', data: segment('cache_read') },
    ];
    if (hasCacheWrite) {
      base.push({ name: t('tokens.cache_write'), type: 'bar', aggregate: 'sum', stack: 'tokens', tone: 'warn', data: segment('cache_write') });
    }
    base.push({ name: t('tokens.output'), type: 'bar', aggregate: 'sum', stack: 'tokens', tone: 'accent', data: segment('output') });
    if (hasThinking) {
      base.push({ name: t('tokens.thinking'), type: 'bar', aggregate: 'sum', stack: 'tokens', tone: 'neutral', data: segment('thinking') });
    }
    if (overlay === 'cacheHit') {
      base.push({
        name: `${t('metrics.cacheHit')} (%)`,
        type: 'line', aggregate: 'values',
        yAxisIndex: 1,
        tone: 'accent',
        showSymbol: true,
        symbolSize: 4,
        data: daily.map(p => (p.cache_hit_ratio === null ? null : Math.round(p.cache_hit_ratio * 1000) / 10)),
      });
    } else if (overlay === 'p95') {
      base.push({
        name: `${t('metrics.p95')} (ms)`,
        type: 'line', aggregate: 'values',
        yAxisIndex: 1,
        tone: 'warn',
        data: daily.map(p => (p.p95_ms === null ? null : Math.round(p.p95_ms))),
      });
    } else {
      base.push(
        { name: t('metrics.errors'), type: 'line', aggregate: 'sum', yAxisIndex: 1, tone: 'bad', data: daily.map(p => p.errors) },
        { name: t('metrics.retries'), type: 'line', aggregate: 'sum', yAxisIndex: 1, tone: 'warn', dashed: true, data: daily.map(p => p.retries) },
        { name: t('metrics.limitHits'), type: 'line', aggregate: 'sum', yAxisIndex: 1, tone: 'neutral', dashed: true, data: daily.map(p => p.limit_hits) },
      );
    }
    return base;
  }, [data, hasCacheWrite, hasThinking, metric, overlay, t]);

  const trendYAxis = useMemo<[TrendAxisOption] | [TrendAxisOption, TrendAxisOption]>(() => {
    if (metric === 'cost') {
      return [{ name: t('metrics.costAxis'), minInterval: 0, formatLabel: v => (v < 0.01 ? v.toFixed(4) : v.toFixed(2)) }];
    }
    const left: TrendAxisOption = { name: 'Tokens', minInterval: 1, formatLabel: formatCompactTokens };
    if (overlay === 'cacheHit') {
      return [left, { name: '%', minInterval: 1, max: 100, formatLabel: v => `${v}%` }];
    }
    if (overlay === 'p95') {
      return [left, { name: 'ms', minInterval: 1, formatLabel: v => formatMs(v) }];
    }
    return [left, { name: t('metrics.countAxis'), minInterval: 1 }];
  }, [metric, overlay, t]);

  const stackedSeries = useMemo<HorizontalBarSeries[]>(() => {
    const s: HorizontalBarSeries[] = [
      { name: t('tokens.uncached_input'), tone: 'info' },
      { name: t('tokens.cache_read'), tone: 'ok' },
    ];
    if (hasCacheWrite) s.push({ name: t('tokens.cache_write'), tone: 'warn' });
    s.push({ name: t('tokens.output'), tone: 'accent' });
    if (hasThinking) s.push({ name: t('tokens.thinking'), tone: 'neutral' });
    return s;
  }, [hasCacheWrite, hasThinking, t]);

  const showUsersView = isAdmin && data?.scope === 'all';
  const sortedLeaders = useMemo(() => {
    if (showUsersView) {
      const list = [...(data?.by_user ?? [])];
      list.sort((a, b) => {
        if (leaderSort === 'runs') return b.runs - a.runs || b.total_tokens - a.total_tokens;
        if (leaderSort === 'cacheHit') return (b.cache_hit_ratio ?? -1) - (a.cache_hit_ratio ?? -1);
        return b.total_tokens - a.total_tokens;
      });
      return list;
    }
    return [];
  }, [data, leaderSort, showUsersView]);

  const sortedModels = useMemo(() => {
    const list = [...(data?.by_model ?? [])];
    list.sort((a, b) => {
      if (leaderSort === 'runs') return b.runs - a.runs || b.total_tokens - a.total_tokens;
      if (leaderSort === 'cacheHit') return (b.cache_hit_ratio ?? -1) - (a.cache_hit_ratio ?? -1);
      return b.total_tokens - a.total_tokens;
    });
    return list;
  }, [data, leaderSort]);

  const leaderBarItems = useMemo<HorizontalBarItem[]>(() => {
    const valuesOf = (row: DashboardByModel | DashboardByUser) => {
      const vals = [row.input, row.cache_read];
      if (hasCacheWrite) vals.push(row.cache_write);
      vals.push(row.output);
      if (hasThinking) vals.push(row.thinking);
      return vals.map(value => reportedTokens(value, row.usage_coverage));
    };
    const rows = showUsersView ? sortedLeaders : sortedModels;
    return rows.slice(0, 10).flatMap<HorizontalBarItem>(row => {
      const key = 'model' in row ? row.model : row.key;
      const label = 'model' in row ? row.model : actorLabel(row.actor_type, row.username);
      const tokens = reportedTokens(row.total_tokens, row.usage_coverage);
      let detail = `${tokens === null ? '—' : formatNumber(tokens)} Token · ${formatNumber(row.runs)} ${t('units.runs')} · ${t('metrics.cacheHit')} ${formatPct(row.cache_hit_ratio)}`;
      if (row.usage_coverage?.missing_calls) detail += ` · ${coverageNote(row.usage_coverage)}`;
      if ('model' in row && tokens !== null) {
        const amount = pricedAmount(row);
        if (amount !== null) detail += ` · ${amount}`;
        if (amount !== null && (row.pricing_status === 'partial' || row.usage_coverage?.missing_calls)) detail += ` (${t('pricingStatus.partial')})`;
      }
      if (leaderSort === 'cacheHit') {
        if (row.cache_hit_ratio === null) return [];
        return [{ key, label, detail, value: Math.round(row.cache_hit_ratio * 1000) / 10 }];
      }
      return [leaderSort === 'runs'
        ? { key, label, detail, value: row.runs }
        : { key, label, detail, values: valuesOf(row) }];
    });
  }, [hasCacheWrite, hasThinking, leaderSort, showUsersView, sortedLeaders, sortedModels, t]);

  const effectiveScatterMode: ScatterMode = showUsersView ? scatterMode : 'models';
  const scatterData = useMemo(() => {
    const pts: BubblePoint[] = effectiveScatterMode === 'users'
      ? (data?.scatter_users ?? [])
          .filter(u => u.cache_hit_ratio !== null)
          .map(u => ({
            key: u.key,
            label: actorLabel(u.actor_type, u.label),
            x: Math.round(u.avg_tokens_per_run),
            y: Math.round((u.cache_hit_ratio ?? 0) * 1000) / 10,
            size: u.total_tokens,
            tone: u.actor_type === 'human' ? 'accent' : 'info',
            detail: `${formatCompactTokens(u.total_tokens)} · ${formatNumber(u.runs)} ${t('units.runs')}`,
          }))
      : (data?.scatter_models ?? [])
          .filter(m => m.cache_hit_ratio !== null)
          .map(m => ({
            key: m.key,
            label: m.label,
            x: Math.round(m.avg_tokens_per_run),
            y: Math.round((m.cache_hit_ratio ?? 0) * 1000) / 10,
            size: m.total_tokens,
            tone: m.errors > 0 ? 'warn' : 'ok',
            detail: `${formatCompactTokens(m.total_tokens)} · P95 ${formatMs(m.p95_ms)}`,
          }));
    const xThreshold = pts.length >= 2 ? medianOf(pts.map(p => p.x)) : pts.length === 1 ? Math.round(pts[0].x * 1.2) : 0;
    const yThreshold = pts.length >= 2 ? medianOf(pts.map(p => p.y)) : 60;
    return { pts, xThreshold, yThreshold };
  }, [data, effectiveScatterMode, t]);

  const sankeyData = useMemo<{ nodes: SankeyNode[]; links: SankeyLink[] }>(() => {
    const raw = data?.sankey;
    if (!raw || raw.nodes.length === 0) return { nodes: [], links: [] };
    const nodes: SankeyNode[] = raw.nodes.map(n => ({
      key: n.key,
      name: n.category === 'kind' ? kindLabel(n.name) : n.category === 'token' ? tokenSegmentLabel(n.name) : n.name,
      tone: n.category === 'kind' ? 'info' : n.category === 'model' ? 'accent' : n.name === 'cache_read' ? 'ok' : n.name === 'cache_write' ? 'warn' : n.name === 'thinking' ? 'neutral' : 'info',
    }));
    const links: SankeyLink[] = raw.links.map(l => ({ source: l.source, target: l.target, value: l.value }));
    return { nodes, links };
  }, [data, t]);

  const heatmapCells = useMemo<MatrixHeatmapCell[]>(() => {
    const raw = heatmap.data?.cells ?? [];
    return raw.map(c => {
      const tokens = reportedTokens(c.tokens, c.usage_coverage);
      const note = coverageNote(c.usage_coverage);
      const suffix = note ? ` · ${note}` : '';
      if (heatmapMetric === 'cacheHit') {
        return {
          x: c.hour,
          y: c.dow,
          value: c.cache_hit_ratio === null ? null : Math.round(c.cache_hit_ratio * 1000) / 10,
          detail: `${formatNumber(c.calls)} ${t('units.modelSteps')} · ${formatCompactTokens(tokens)}${suffix}`,
        };
      }
      if (heatmapMetric === 'calls') {
        return {
          x: c.hour,
          y: c.dow,
          value: c.calls,
          detail: `${formatCompactTokens(tokens)} · ${formatNumber(c.errors)} ${t('metrics.errors')}${suffix}`,
        };
      }
      return {
        x: c.hour,
        y: c.dow,
        value: tokens,
        detail: `${formatNumber(c.calls)} ${t('units.modelSteps')} · ${formatPct(c.cache_hit_ratio)}${suffix}`,
      };
    });
  }, [heatmap.data, heatmapMetric, t]);

  const hourLabels = useMemo(() => Array.from({ length: 24 }, (_, h) => String(h).padStart(2, '0')), []);
  const dowLabels = useMemo(() => ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'].map(d => t(`dow.${d}`)), [t]);

  if (dashboard.isError && !data) {
    const missingApi = dashboard.error instanceof ApiError && dashboard.error.status === 404;
    return (
      <Panel>
        <EmptyState
          tone={missingApi ? undefined : 'bad'}
          title={missingApi ? t('apiUnavailableTitle') : t('failed')}
          action={<Button size="sm" onClick={() => void dashboard.refetch()}>{t('retry')}</Button>}
        >
          {missingApi ? t('apiUnavailableBody') : dashboard.error.message}
        </EmptyState>
      </Panel>
    );
  }

  const daily = data?.daily ?? [];
  const totalSpark = daily.map(p => reportedTokens(p.total_tokens, p.usage_coverage));
  const callsSpark = daily.map(p => p.calls);
  const cacheSpark = daily.map(p => p.cache_hit_ratio);
  const errorsSpark = daily.map(p => p.errors);

  const errorRateLabel = totals
    ? totals.error_code_reported === 0 && totals.errors > 0
      ? t('kpi.rateLimitLegacy')
      : t('kpi.rateLimitCount', { count: totals.rate_limited })
    : '—';

  const kpiCards = (
    <>
      <KpiSparkCard
        loading={dashboard.isPending}
        label={coverage?.missing_calls ? t('reporting.tokens') : t('kpi.totalTokens')}
        value={totalTokens}
        formatValue={formatCompactTokens}
        delta={{
          ratio: coverage?.missing_calls || prevCoverage?.missing_calls ? null : computeDeltaRatio(totalTokens, prevTotals?.total_tokens),
          polarity: 'neutral',
          label: t('kpi.vsPrev', { days: params.days }),
        }}
        visual={{ kind: 'spark', data: totalSpark, tone: 'accent' }}
        footnote={totals ? (
          <span className="flex flex-col gap-1">
            <span>{t('tokens.totalIn')} {formatCompactTokens(reportedTokens(totals.total_input, coverage))} · {t('tokens.totalOut')} {formatCompactTokens(reportedTokens(totals.total_output, coverage))}</span>
            {coverage?.reported_ratio != null && !coverage.missing_calls && (
              <span className="inline-flex items-center">{t('reporting.rate', { pct: formatCoverage(coverage.reported_ratio) })}<InfoTip>{t('reporting.method')}</InfoTip></span>
            )}
            {!!prevCoverage?.missing_calls && <span className="text-warn">{t('reporting.previous', { pct: formatCoverage(prevCoverage.reported_ratio) })}</span>}
          </span>
        ) : undefined}
      />
      <KpiSparkCard
        loading={dashboard.isPending}
        className="[&_.tabular-nums]:whitespace-normal [&_.tabular-nums]:break-words"
        label={coverage?.missing_calls ? t('reporting.cost') : t('kpi.estimatedCost')}
        value={hasPricedCost && costSummary ? costSummary : zeroUsage ? '—' : t('kpi.unpriced')}
        footnote={hasPricedCost ? (
          <span className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
            {savingsSummary ? <span>{t('kpi.cacheSavings', { value: savingsSummary })}</span> : null}
            {data?.pricing_coverage.priced_ratio != null && (
              <span>{t('kpi.coverage', { pct: formatCoverage(data.pricing_coverage.priced_ratio) })}</span>
            )}
          </span>
        ) : zeroUsage || !isAdmin ? undefined : (
          <Link to="/settings/models" className="inline-flex items-center gap-1 font-medium text-accent-fg hover:underline">
            <Settings2 size={12} aria-hidden />
            <span>{t('kpi.configurePrice')}</span>
          </Link>
        )}
      />
      <KpiSparkCard
        loading={dashboard.isPending}
        label={t('kpi.cacheHit')}
        value={totals?.cache_hit_ratio != null ? totals.cache_hit_ratio * 100 : null}
        unit="%"
        formatValue={v => v.toFixed(1).replace(/\.0$/, '')}
        visual={{ kind: 'spark', data: cacheSpark, tone: 'ok' }}
        footnote={totals?.cache_reported_ratio != null ? t('kpi.cacheReported', { pct: formatPct(totals.cache_reported_ratio, 0) }) : t('kpi.noCacheReport')}
      />
      <KpiSparkCard
        loading={dashboard.isPending}
        label={t('kpi.callsLatency')}
        value={totals?.calls ?? null}
        formatValue={v => formatNumber(v)}
        delta={{
          ratio: computeDeltaRatio(totals?.calls, prevTotals?.calls),
          polarity: 'neutral',
          label: t('kpi.vsPrev', { days: params.days }),
        }}
        visual={{ kind: 'spark', data: callsSpark, tone: 'info' }}
        footnote={totals ? `P50 ${formatMs(totals.p50_ms)} · P95 ${formatMs(totals.p95_ms)}` : undefined}
      />
      <KpiSparkCard
        loading={dashboard.isPending}
        label={t('kpi.avgPerRun')}
        value={coverage?.missing_calls ? null : totals?.avg_tokens_per_run ?? null}
        formatValue={formatCompactTokens}
        footnote={totals ? (
          <span className="flex flex-col gap-1">
            {totals.model_runs != null && <span>{t('kpi.modelRuns', { count: totals.model_runs })}</span>}
            {!coverage?.missing_calls && totals.avg_tokens_per_chat !== null && <span>{t('kinds.chat')} {formatCompactTokens(totals.avg_tokens_per_chat)}</span>}
            {!coverage?.missing_calls && totals.avg_tokens_per_investigation !== null && <span>{t('kinds.investigation')} {formatCompactTokens(totals.avg_tokens_per_investigation)}</span>}
          </span>
        ) : undefined}
      />
      <KpiSparkCard
        loading={dashboard.isPending}
        label={t('kpi.reliability')}
        value={totals ? totals.errors : null}
        formatValue={v => formatNumber(v)}
        visual={{ kind: 'spark', data: errorsSpark, tone: (totals?.errors ?? 0) > 0 ? 'bad' : 'neutral' }}
        footnote={totals ? (
          <span className="flex flex-wrap gap-x-2">
            <span className={totals.limit_hits > 0 ? 'font-medium text-warn' : undefined}>{t('metrics.limitHits')} {formatNumber(totals.limit_hits)}</span>
            <span>{t('metrics.retries')} {formatNumber(totals.retries)}</span>
            <span>{errorRateLabel}</span>
          </span>
        ) : undefined}
      />
    </>
  );

  if (!dashboard.isPending && zeroUsage && !totals?.calls && coverage?.reported_ratio == null && (data?.by_model.length ?? 0) === 0 && (data?.by_user.length ?? 0) === 0) {
    return (
      <Panel>
        <EmptyState title={t('empty')} />
      </Panel>
    );
  }

  return (
    <div className="@container/usage flex min-w-0 flex-col gap-4">
      {!!coverage?.missing_calls && (
        <div role="status" className="flex flex-wrap items-baseline gap-x-3 gap-y-1 px-1 text-xs leading-5 text-muted">
          <span className="inline-flex items-center font-medium tabular-nums text-warn">
            {t('reporting.summary', {
              pct: formatCoverage(coverage.reported_ratio),
              reported: formatNumber(coverage.reported_calls),
              missing: formatNumber(coverage.missing_calls),
            })}
            <InfoTip>{t('reporting.method')}</InfoTip>
          </span>
          <span>{t('reporting.scope')}</span>
          {coverage.estimated_input_tokens > 0 && (
            <span>{t('reporting.budget', { tokens: formatNumber(coverage.estimated_input_tokens) })}</span>
          )}
        </div>
      )}
      <HScrollStrip aria-label={t('kpi.stripLabel')} className="pb-1 [&>*]:min-w-[205px] [&>*]:shrink-0 [&>*]:snap-start [&>*>div:last-child]:whitespace-normal @min-[640px]/usage:[&>*]:min-w-0 @min-[640px]/usage:grid @min-[640px]/usage:grid-cols-3 @min-[640px]/usage:gap-3 @min-[640px]/usage:overflow-visible @min-[640px]/usage:pb-0 @min-[980px]/usage:grid-cols-6">
        {kpiCards}
      </HScrollStrip>

      {/* Main full-width trend */}
      <Panel
        title={metric === 'cost' ? t('trend.costTitle') : t('trend.tokenTitle')}
        actions={metric === 'tokens' ? (
          <Segmented
            size="sm"
            label={t('trend.overlayLabel')}
            value={overlay}
            onChange={v => setOverlay(v as OverlayMetric)}
            options={[
              { value: 'cacheHit', label: t('overlay.cacheHit') },
              { value: 'p95', label: t('overlay.p95') },
              { value: 'errors', label: t('overlay.errors') },
            ]}
          />
        ) : undefined}
      >
        <div className="px-[var(--panel-gutter)] py-4">
          {dashboard.isPending ? (
            <ChartSkeleton variant="bar" height={270} />
          ) : noReportedUsage && (metric === 'cost' || overlay === 'cacheHit') ? (
            <EmptyState compact title={metric === 'cost' ? t('reporting.missingCost') : t('reporting.missing')} />
          ) : metric === 'cost' && !hasPricedCost && zeroUsage ? (
            <EmptyState compact title={t('empty')} />
          ) : metric === 'cost' && !hasPricedCost ? (
            <EmptyState
              compact
              title={t('trend.unpricedTitle')}
              action={isAdmin && (
                <Link to="/settings/models" className={buttonClass({ size: 'sm', variant: 'primary' })}>
                  <Settings2 size={14} aria-hidden />
                  <span>{t('kpi.configurePrice')}</span>
                </Link>
              )}
            >
              {t('trend.unpricedBody')}
            </EmptyState>
          ) : (
            <TrendComboChart
              sourceKey={`usage-trend-${sourceScope}-${metric}-${overlay}`}
              dates={dates}
              selectionLabels={fullDates}
              pointNotes={dailyNotes}
              series={trendSeries}
              yAxis={trendYAxis}
              areaGradient
              height={270}
              ariaLabel={metric === 'cost' ? t('trend.costTitle') : t('trend.tokenTitle')}
              hint={t('trend.clickHint')}
              emptyText={t('empty')}
              onPointClick={(_label, idx) => {
                const full = fullDates[idx];
                if (!full) return;
                setRunsOffset(0);
                onSelectDate(selectedDate === full ? '' : full);
              }}
            />
          )}
        </div>
      </Panel>

      {/* Dual-column breakdown (1.1 : 1) */}
      <div className="grid gap-4 @min-[980px]/usage:grid-cols-[minmax(0,1.1fr)_minmax(0,1fr)]">
        <Panel
          className="flex flex-col"
          title={showUsersView ? t('users.title') : t('models.title')}
          actions={(
            <div className="flex flex-wrap items-center gap-2">
              <Segmented
                size="sm"
                label={t('ui:chart.toggleView')}
                value={leaderView}
                onChange={v => setLeaderView(v as 'chart' | 'table')}
                options={[
                  { value: 'chart', label: t('ui:chart.chartView') },
                  { value: 'table', label: t('ui:chart.tableView') },
                ]}
              />
              <Segmented
                size="sm"
                label={t('users.sortLabel')}
                value={leaderSort}
                onChange={v => setLeaderSort(v as LeaderSort)}
                options={[
                  { value: 'tokens', label: t('sort.tokens') },
                  { value: 'runs', label: t('sort.runs') },
                  { value: 'cacheHit', label: t('sort.cacheHit') },
                ]}
              />
            </div>
          )}
        >
          <div className="flex flex-1 flex-col gap-3 px-[var(--panel-gutter)] py-4">
            {dashboard.isPending ? (
              <ChartSkeleton variant="bar" height={280} />
            ) : leaderView === 'chart' ? (
              <HorizontalBarChart
                sourceKey={`usage-leader-${showUsersView ? 'user' : 'model'}-${sourceScope}-${leaderSort}`}
                items={leaderBarItems}
                stackedSeries={leaderSort === 'tokens' ? stackedSeries : undefined}
                unit={leaderSort === 'cacheHit' ? '%' : leaderSort === 'runs' ? t('units.runs') : 'Token'}
                height={280}
                hint={t('users.topHint')}
                showTableToggle={false}
                ariaLabel={showUsersView ? t('users.title') : t('models.title')}
                emptyText={noReportedUsage ? t('reporting.missing') : t('empty')}
                onItemClick={key => {
                  setRunsOffset(0);
                  if (showUsersView) onSelectUser(params.user === key ? '' : key);
                  else onSelectModel(params.model === key ? '' : key);
                }}
              />
            ) : (showUsersView ? sortedLeaders.length === 0 : sortedModels.length === 0) ? (
              <div className="flex min-h-[280px] items-center justify-center">
                <EmptyState compact title={t('empty')} />
              </div>
            ) : (
              <div className="max-h-[280px] overflow-auto">
                <Table aria-label={showUsersView ? t('users.tableLabel') : t('models.tableLabel')} className="text-xs">
                  <THead className="sticky top-0 z-10 bg-panel">
                    <tr>
                      <Th>{showUsersView ? t('users.colName') : t('models.colName')}</Th>
                      <Th align="right">{t('sort.runs')}</Th>
                      <Th align="right">{t('sort.tokens')}</Th>
                      <Th align="right">{t('metrics.cacheHit')}</Th>
                      <Th align="right">{t('kpi.estimatedCost')}</Th>
                    </tr>
                  </THead>
                  <TBody>
                    {showUsersView ? sortedLeaders.map(u => (
                      <Tr
                        key={u.key}
                        onClick={() => { setRunsOffset(0); onSelectUser(params.user === u.key ? '' : u.key); }}
                        className="cursor-pointer"
                      >
                        <Td className="max-w-[180px] truncate">
                          <span className="inline-flex items-center gap-1.5">
                            <span>{actorLabel(u.actor_type, u.username)}</span>
                            {u.actor_type !== 'human' && <Badge tone="info">{t('actors.systemBadge')}</Badge>}
                          </span>
                        </Td>
                        <Td align="right" className="tabular-nums">{formatNumber(u.runs)}</Td>
                        <Td align="right" className="tabular-nums">{tokenCell(u)}</Td>
                        <Td align="right" className="tabular-nums">{formatPct(u.cache_hit_ratio)}</Td>
                        <Td align="right" className="tabular-nums">{costCell(u)}</Td>
                      </Tr>
                    )) : sortedModels.map(m => (
                      <Tr
                        key={m.model}
                        onClick={() => { setRunsOffset(0); onSelectModel(params.model === m.model ? '' : m.model); }}
                        className="cursor-pointer"
                      >
                        <Td className="max-w-[180px] truncate font-mono">{m.model}</Td>
                        <Td align="right" className="tabular-nums">{formatNumber(m.runs)}</Td>
                        <Td align="right" className="tabular-nums">{tokenCell(m)}</Td>
                        <Td align="right" className="tabular-nums">{formatPct(m.cache_hit_ratio)}</Td>
                        <Td align="right" className="tabular-nums">
                          {costCell(m)}
                        </Td>
                      </Tr>
                    ))}
                  </TBody>
                </Table>
              </div>
            )}
          </div>
        </Panel>

        <Panel
          title={t('scatter.title')}
          actions={showUsersView ? (
            <Segmented
              size="sm"
              label={t('scatter.modeLabel')}
              value={scatterMode}
              onChange={v => setScatterMode(v as ScatterMode)}
              options={[
                { value: 'models', label: t('scatter.models') },
                { value: 'users', label: t('scatter.users') },
              ]}
            />
          ) : undefined}
        >
          <div className="px-[var(--panel-gutter)] py-4">
            {dashboard.isPending ? (
              <ChartSkeleton variant="radar" height={280} />
            ) : (
              <QuadrantScatterChart
                sourceKey={`usage-scatter-${effectiveScatterMode}-${sourceScope}`}
                points={scatterData.pts}
                xName={t('scatter.xAvgTokens')}
                yName={t('scatter.yCacheHit')}
                xThreshold={scatterData.xThreshold}
                yThreshold={scatterData.yThreshold}
                xFormat={formatCompactTokens}
                yFormat={v => `${v}%`}
                yMax={100}
                quadrantLabels={{
                  topLeft: t('scatter.qTopLeft'),
                  topRight: t('scatter.qTopRight'),
                  bottomLeft: t('scatter.qBottomLeft'),
                  bottomRight: t('scatter.qBottomRight'),
                }}
                quadrantTones={{ topLeft: 'ok', topRight: 'info', bottomLeft: 'neutral', bottomRight: 'warn' }}
                height={280}
                ariaLabel={t('scatter.title')}
                emptyText={t('scatter.empty')}
                onPointClick={key => {
                  setRunsOffset(0);
                  if (effectiveScatterMode === 'users') onSelectUser(params.user === key ? '' : key);
                  else onSelectModel(params.model === key ? '' : key);
                }}
              />
            )}
          </div>
        </Panel>
      </div>

      {/* Equal-height Sankey token flow + 7x24 heatmap */}
      <div className="grid gap-4 @min-[980px]/usage:grid-cols-2">
        <Panel title={t('sankey.title')}>
          <div className="px-[var(--panel-gutter)] py-4">
            {dashboard.isPending ? (
              <ChartSkeleton variant="treemap" height={260} />
            ) : sankeyData.nodes.length === 0 ? (
              <div className="flex min-h-[260px] items-center justify-center">
                <EmptyState compact title={noReportedUsage ? t('reporting.missing') : t('empty')} />
              </div>
            ) : (
              <SankeyFlowChart
                sourceKey={`usage-sankey-${sourceScope}`}
                nodes={sankeyData.nodes}
                links={sankeyData.links}
                height={260}
                formatValue={formatCompactTokens}
                ariaLabel={t('sankey.title')}
                onNodeClick={nodeKey => {
                  setRunsOffset(0);
                  if (nodeKey.startsWith('kind:')) {
                    const k = nodeKey.slice('kind:'.length) as UsageKind;
                    onSelectKind(params.kind === k ? '' : k);
                  } else if (nodeKey.startsWith('model:')) {
                    const m = nodeKey.slice('model:'.length);
                    onSelectModel(params.model === m ? '' : m);
                  }
                }}
              />
            )}
          </div>
        </Panel>

        <Panel
          title={t('heatmap.title')}
          actions={(
            <Segmented
              size="sm"
              label={t('heatmap.metricLabel')}
              value={heatmapMetric}
              onChange={v => setHeatmapMetric(v as HeatmapMetric)}
              options={[
                { value: 'tokens', label: t('sort.tokens') },
                { value: 'calls', label: t('units.modelSteps') },
                { value: 'cacheHit', label: t('overlay.cacheHit') },
              ]}
            />
          )}
        >
          <div className="px-[var(--panel-gutter)] py-4">
            {heatmap.isPending ? (
              <ChartSkeleton variant="heatmap" height={260} />
            ) : heatmap.isError && !heatmap.data ? (
              <EmptyState compact tone="bad" title={t('heatmap.failed')}>{heatmap.error.message}</EmptyState>
            ) : params.kind === 'compaction' && heatmapMetric !== 'tokens' ? (
              <EmptyState compact title={t('heatmap.stepsOnly')} />
            ) : (
              <MatrixHeatmapChart
                sourceKey={`usage-heatmap-${sourceScope}-${heatmapMetric}`}
                xLabels={hourLabels}
                yLabels={dowLabels}
                cells={heatmapCells}
                mode="continuous"
                valueUnit={heatmapMetric === 'cacheHit' ? '%' : ''}
                formatValue={heatmapMetric === 'tokens' ? formatCompactTokens : heatmapMetric === 'cacheHit' ? v => `${v.toFixed(1)}%` : v => formatNumber(v)}
                height={260}
                ariaLabel={t('heatmap.title')}
              />
            )}
            {!params.kind && <p className="mt-1 text-xs text-dim">{t('heatmap.stepsOnly')}</p>}
          </div>
        </Panel>
      </div>

      {/* Full-width Top Runs table */}
      <Panel
        title={(
          <span className="inline-flex flex-wrap items-center gap-2">
            <span>{t('runs.title')}</span>
            {selectedDate && <Badge tone="accent">{selectedDate}</Badge>}
          </span>
        )}
        actions={(
          <Segmented
            size="sm"
            label={t('runs.sortLabel')}
            value={sort}
            onChange={v => { setRunsOffset(0); onChangeSort(v as UsageSort); }}
            options={[
              { value: 'tokens', label: t('sort.tokens') },
              { value: 'cost', label: t('sort.cost') },
              { value: 'duration', label: t('sort.duration') },
              { value: 'steps', label: t('sort.steps') },
              { value: 'cache_hit', label: t('sort.cacheHit') },
            ]}
          />
        )}
        footer={runs.data && runs.data.total > RUNS_PAGE_SIZE ? (
          <div className="border-t border-line px-[var(--panel-gutter)] py-2">
            <Pagination
              page={Math.floor(runsOffset / RUNS_PAGE_SIZE) + 1}
              pageSize={RUNS_PAGE_SIZE}
              total={runs.data.total}
              onPage={p => setRunsOffset((p - 1) * RUNS_PAGE_SIZE)}
            />
          </div>
        ) : undefined}
      >
        <div>
          {(selectedDate || sort === 'cost') && (
            <div className="flex flex-wrap gap-x-4 px-[var(--panel-gutter)] py-2 text-xs text-muted">
              {selectedDate && <span>{t('runs.dateScope', { tz: params.tz })}</span>}
              {sort === 'cost' && <span>{t('runs.costScope')}</span>}
            </div>
          )}
          {runs.isPending ? (
            <div className="px-[var(--panel-gutter)] py-4"><SkeletonRows rows={6} /></div>
          ) : runs.isError && !runs.data ? (
            <EmptyState compact tone="bad" title={t('runs.failed')}>{runs.error.message}</EmptyState>
          ) : (runs.data?.items.length ?? 0) === 0 ? (
            <EmptyState compact title={t('empty')} />
          ) : (
            <TableScroll>
              <Table aria-label={t('runs.title')} className="text-xs">
                <THead>
                  <tr>
                    <Th>{t('runs.colTarget')}</Th>
                    <Th>{t('runs.colKind')}</Th>
                    <Th>{t('runs.colModel')}</Th>
                    <Th align="right">{t('sort.tokens')}</Th>
                    <Th align="right">{t('metrics.cacheHit')}</Th>
                    <Th align="right">{t('sort.cost')}</Th>
                    <Th align="right">{t('sort.duration')}</Th>
                    <Th align="right">{t('sort.steps')}</Th>
                  </tr>
                </THead>
                <TBody>
                  {(runs.data?.items ?? []).map(item => (
                    <Tr key={`${item.kind}:${item.id}`}>
                      <Td className="max-w-[320px]" title={item.title}>
                        {item.drill_url ? (
                          <Link to={item.drill_url} className="inline-flex max-w-full items-center gap-1 font-medium text-accent-fg hover:underline">
                            <span className="truncate">{item.title || `#${item.id}`}</span>
                            <ExternalLink size={12} aria-hidden className="shrink-0" />
                          </Link>
                        ) : (
                          <span className="block truncate text-muted">{item.title || `#${item.id}`}</span>
                        )}
                        <div className="truncate text-[11px] text-dim">{actorLabel(item.actor_type, item.username)}</div>
                      </Td>
                      <Td>
                        <Badge tone={item.kind === 'investigation' ? 'info' : item.kind === 'workflow' ? 'warn' : 'neutral'}>
                          {kindLabel(item.kind)}
                        </Badge>
                      </Td>
                      <Td className="max-w-[140px] truncate font-mono text-muted" title={item.model_name}>{item.model_name}</Td>
                      <Td align="right" className="tabular-nums font-medium">{tokenCell(item)}</Td>
                      <Td align="right" className="tabular-nums">{formatPct(item.cache_hit_ratio)}</Td>
                      <Td align="right" className="tabular-nums">
                        {costCell(item)}
                      </Td>
                      <Td align="right" className="tabular-nums">{item.kind === 'compaction' ? '—' : formatMs(item.duration_ms)}</Td>
                      <Td align="right" className="tabular-nums">{item.kind === 'compaction' ? '—' : formatNumber(item.steps)}</Td>
                    </Tr>
                  ))}
                </TBody>
              </Table>
            </TableScroll>
          )}
        </div>
      </Panel>

      {/* Honest scope & exclusion footnote */}
      <footer className="px-1 text-xs leading-5 text-dim">
        {t('scopeFootnote', { tz: data?.tz ?? params.tz })}
      </footer>
    </div>
  );
}
