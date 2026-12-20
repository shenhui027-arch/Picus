import { keepPreviousData, useQuery, type UseQueryResult } from '@tanstack/react-query';
import {
  Activity,
  AlertTriangle,
  ArrowDown,
  ArrowDownRight,
  ArrowUp,
  ArrowUpDown,
  ArrowUpRight,
  BellPlus,
  ChevronRight,
  GitBranch,
} from 'lucide-react';
import { useMemo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate, useSearchParams } from 'react-router';
import { FilterBar, type SortDirection } from '../../../packages/ui/src/data.js';
import { CountFilter, DetailTable, type DetailColumn } from '../../../packages/ui/src/history.js';
import { InstanceHistory } from './InstanceHistory';
import { CheckList, DetailGrid } from '../../../packages/ui/src/detail.js';
import { useTimezone } from '../../lib/session';
import { formatNumber, formatPercent } from '../../lib/format';
import { Badge, BlockError, Button, buttonClass, ChartSkeleton, Drawer, EmptyState, HScrollStrip, InteractiveChartFrame, Panel, QuadrantScatterChart, SankeyFlowChart, SearchBox, Segmented, Table, TBody, Td, Th, THead, Tooltip, Tr, TrendComboChart, useKept, type BubblePoint, type SankeyLink, type SankeyNode, type Tone, type TrendRibbon, type TrendSeries } from '../../ui';
import type { RuleInput } from '../alertrules/api';
import { HomePanel } from '../home/parts';
import { nodeHref } from './HostWorkloads';
import type { AssetRelation, ServiceDetail as Service } from './api';
import { Missing, NodeStatus, Rows, TypeChip } from './blocks';
import {
  fetchApmAlertTemplates,
  fetchApmEdges,
  fetchApmEndpoints,
  fetchApmInstances,
  fetchApmLatency,
  type ApmAlertTemplate,
  type ApmBaselineItem,
  type ApmLatencyResult,
  type ApmRedList,
  type ApmRedRow,
  type ApmServiceSelector,
} from '../telemetry/apmApi';
import { errorMessage, formatDuration, formatTime, type TimeRange } from '../telemetry/common';
import { LatencyHeatmap } from '../telemetry/LatencyHeatmap';
import { observationWindow, tracesHref } from '../telemetry/links';
import { useAssetJump } from './AssetReturn';
import { TimeSeriesChart, type ChartSeries } from '../telemetry/TimeSeriesChart';

function latestPoint(series?: [number, number | null][]): number | null {
  if (!series || series.length === 0) return null;
  for (let i = series.length - 1; i >= 0; i -= 1) {
    const v = series[i]?.[1];
    if (v !== null && v !== undefined && Number.isFinite(v)) return v;
  }
  return null;
}

function DeltaPill({
  baseline,
  inverse = false,
}: {
  baseline?: ApmBaselineItem;
  /** True when lower values are better (latency, error rate). */
  inverse?: boolean;
}) {
  const { t } = useTranslation('devices');
  if (!baseline || baseline.change_ratio === null || !Number.isFinite(baseline.change_ratio)) return null;
  const pct = baseline.change_ratio * 100;
  if (Math.abs(pct) < 1) return null;
  const up = pct > 0;
  const isBad = inverse ? up : false;
  const isGood = inverse ? !up : true;
  const tone = isBad ? 'text-bad-text bg-bad-soft border-bad-line' : isGood ? 'text-ok bg-ok-soft border-ok-line' : 'text-muted bg-panel-2 border-line';
  const Icon = up ? ArrowUpRight : ArrowDownRight;
  const label = `${up ? '+' : ''}${formatPercent(baseline.change_ratio)}`;

  return (
    <Tooltip content={t('service.apm.baselineHint')}>
      <span className={`inline-flex items-center gap-0.5 rounded-full border px-1.5 py-0.5 font-mono text-[10px] leading-none tabular-nums ${tone}`}>
        <Icon size={10} aria-hidden />
        {label}
      </span>
    </Tooltip>
  );
}

/** Windowed APM summary, with current instance count and optional 7-day comparisons. */
export function HeroSummaryStrip({
  selector,
  range,
  currentInstances,
  latencyQuery: sharedLatency,
}: {
  selector: ApmServiceSelector;
  range: TimeRange;
  currentInstances: number | null;
  latencyQuery?: UseQueryResult<ApmLatencyResult>;
}) {
  const { t } = useTranslation(['devices', 'telemetry']);
  const localLatencyQuery = useQuery({
    queryKey: ['telemetry', 'apm', 'latency', 'hero', selector.service, selector.namespace ?? '', selector.environment ?? '', range.start, range.end],
    queryFn: () => fetchApmLatency({ kind: 'service', selector }, range, { summary: true, baseline: true }),
    enabled: !sharedLatency,
    placeholderData: keepPreviousData,
    staleTime: 20_000,
    retry: false,
  });
  const latencyQuery = sharedLatency ?? localLatencyQuery;
  const summary = latencyQuery.data;
  const baselineByMetric = new Map(summary?.baseline?.map(item => [item.metric, item]));
  const series = summary?.series;
  const requests = latestPoint(series?.requests);
  const rps = (sharedLatency ? baselineByMetric.get('rps')?.current : null)
    ?? (summary && requests !== null && summary.step > 0 ? requests / summary.step : null);
  const errorRate = (sharedLatency ? baselineByMetric.get('error_rate')?.current : null) ?? latestPoint(series?.error_rate);
  const p50 = latestPoint(series?.p50_ms);
  const p95 = (sharedLatency ? baselineByMetric.get('p95_ms')?.current : null) ?? latestPoint(series?.p95_ms);
  const p99 = latestPoint(series?.p99_ms);
  const apdex = latestPoint(series?.apdex);
  const threshold = summary?.apdex_threshold_ms;
  const missing = t('service.missing');

  const cards: {
    label: string;
    value: string;
    muted: boolean;
    tone: string;
    delta: ReactNode;
    sub: string | undefined;
  }[] = [
    {
      label: t('service.figures.rps'),
      value: rps === null ? missing : t('service.perSecond', { value: formatNumber(rps, { maximumFractionDigits: rps < 1 ? 2 : 1 }) }),
      muted: rps === null,
      tone: 'text-fg',
      delta: rps !== null && <DeltaPill baseline={baselineByMetric.get('rps')} />,
      sub: undefined,
    },
    {
      label: t('service.figures.errorRate'),
      value: errorRate === null ? missing : formatPercent(errorRate),
      muted: errorRate === null,
      tone: errorRate !== null && errorRate >= 0.05 ? 'text-bad' : errorRate !== null && errorRate >= 0.01 ? 'text-warn' : 'text-fg',
      delta: errorRate !== null && <DeltaPill baseline={baselineByMetric.get('error_rate')} inverse />,
      sub: undefined,
    },
    {
      label: t('service.apm.latencyP95'),
      value: p95 !== null ? formatDuration(p95) : missing,
      muted: p95 === null,
      tone: 'text-fg',
      delta: p95 !== null && <DeltaPill baseline={baselineByMetric.get('p95_ms')} inverse />,
      sub: p50 !== null ? `P50 ${formatDuration(p50)}` : undefined,
    },
    {
      label: t('service.figures.p99'),
      value: p99 !== null ? formatDuration(p99) : missing,
      muted: p99 === null,
      tone: 'text-fg',
      delta: undefined,
      sub: undefined,
    },
    {
      label: t('service.apm.apdex'),
      value: apdex !== null ? apdex.toFixed(2) : missing,
      muted: apdex === null,
      tone: apdex !== null && apdex < 0.7 ? 'text-bad' : apdex !== null && apdex < 0.85 ? 'text-warn' : 'text-ok',
      delta: undefined,
      sub: threshold ? `T=${formatDuration(threshold)}` : undefined,
    },
    {
      label: t('service.figures.instances'),
      value: currentInstances === null ? missing : formatNumber(currentInstances),
      muted: currentInstances === null,
      tone: 'text-fg',
      delta: undefined,
      sub: currentInstances === null ? t('telemetry:services.instancesHint') : t('service.apm.currentStatus'),
    },
  ];

  return (
    <div className="space-y-2">
      <HScrollStrip
        aria-label={t('service.apm.tabs.overview')}
        className="gap-px border-y border-line bg-line @[840px]:grid @[840px]:grid-cols-6 @[840px]:overflow-visible"
      >
        <dl className="contents">
          {cards.map(card => (
            <div key={card.label} className="flex w-[148px] shrink-0 snap-start flex-col bg-bg px-3 py-2 @[560px]:px-4 @[840px]:w-auto @[840px]:min-w-0 @[840px]:shrink">
              <div className="flex flex-wrap items-center justify-between gap-1">
                <dt className="flex min-w-0 items-center gap-1 text-xs font-medium text-muted">
                  <span className="[overflow-wrap:anywhere]">{card.label}</span>
                </dt>
                {card.delta}
              </div>
              <dd className={`mt-1 leading-5 tabular-nums [overflow-wrap:anywhere] ${card.muted ? 'text-[13px] text-muted' : 'text-base font-semibold @[560px]:text-lg ' + card.tone}`}>
                {card.value}
              </dd>
              {card.sub && <p className="mt-0.5 text-xs text-muted tabular-nums [overflow-wrap:anywhere]">{card.sub}</p>}
            </div>
          ))}
        </dl>
      </HScrollStrip>
      {latencyQuery.isError && <BlockError message={summary ? t('stale') : errorMessage(latencyQuery.error)} onRetry={() => void latencyQuery.refetch()} />}
      {summary?.warnings.includes('baseline_unavailable') && (
        <p role="status" className="text-xs text-warn">{t('telemetry:apm.warnings.baseline_unavailable')}</p>
      )}
    </div>
  );
}

export function requestRateSeries(data: ApmLatencyResult | undefined, names: { total: string; ok: string; error: string }): ChartSeries[] {
  if (!data || !(data.step > 0) || latestPoint(data.series.requests) === null) return [];
  const { series, step } = data;
  const requests: ChartSeries['points'] = series.requests.map(([ts, count]) => [ts, count === null ? null : count / step]);
  const rates = new Map(series.error_rate);
  if (!requests.some(([ts, rps]) => rps !== null && Number.isFinite(rates.get(ts)))) {
    return [{ name: names.total, points: requests, colorVar: '--color-muted', showPoints: true }];
  }
  const okPts: ChartSeries['points'] = [];
  const errPts: ChartSeries['points'] = [];
  const unknownPts: ChartSeries['points'] = [];
  for (const [ts, rps] of requests) {
    const observed = rates.get(ts);
    const rate = observed == null || !Number.isFinite(observed) ? null : Math.max(0, Math.min(1, observed));
    okPts.push([ts, rps === null || rate === null ? null : rps * (1 - rate)]);
    errPts.push([ts, rps === null || rate === null ? null : rps * rate]);
    unknownPts.push([ts, rate === null ? rps : null]);
  }
  const result: ChartSeries[] = [
    { name: names.ok, points: okPts, colorVar: '--color-ok', fill: true },
    { name: names.error, points: errPts, colorVar: '--color-bad', fill: true },
  ];
  if (unknownPts.some(([, rps]) => rps !== null)) {
    result.push({ name: names.total, points: unknownPts, colorVar: '--color-muted', showPoints: true });
  }
  return result;
}

// uPlot cannot draw a segment for a sample surrounded by gaps. Preserve those observations as dots.
function visibleSeries(series: ChartSeries[]): ChartSeries[] {
  return series.filter(s => latestPoint(s.points) !== null).map(s => {
    const isolated = s.points.some(([, value], i, points) => Number.isFinite(value) &&
      !Number.isFinite(points[i - 1]?.[1]) && !Number.isFinite(points[i + 1]?.[1]));
    return isolated ? { ...s, showPoints: true } : s;
  });
}

/** 2×2 synchronized APM chart grid (Requests, Latency Percentiles, Heatmap, Error Rate + Apdex). */
export function ServiceLatencyGrid({
  selector,
  range,
  onZoom,
  chartHeight = 165,
  latencyQuery: sharedLatency,
}: {
  selector: ApmServiceSelector;
  range: TimeRange;
  onZoom: (next: TimeRange) => void;
  chartHeight?: number;
  latencyQuery?: UseQueryResult<ApmLatencyResult>;
}) {
  const { t } = useTranslation(['devices', 'telemetry']);
  const timezone = useTimezone();
  const navigate = useNavigate();
  const jump = useAssetJump();
  const localQuery = useQuery({
    queryKey: [
      'telemetry',
      'apm',
      'latency',
      'grid',
      selector.service,
      selector.namespace ?? '',
      selector.environment ?? '',
      selector.endpoint ?? '',
      selector.instance ?? '',
      range.start,
      range.end,
    ],
    queryFn: () => fetchApmLatency({ kind: 'service', selector }, range, { summary: false }),
    enabled: !sharedLatency,
    placeholderData: keepPreviousData,
    staleTime: 20_000,
    retry: false,
  });
  const query = sharedLatency ?? localQuery;

  const subject = [selector.service, selector.namespace, selector.environment, selector.endpoint].filter(Boolean).join(' · ');
  const syncKey = JSON.stringify(['apm-service', selector.service, selector.namespace, selector.environment, selector.endpoint, selector.instance]);

  const throughputSeries = useMemo(() => visibleSeries(requestRateSeries(query.data, {
    total: t('service.figures.rps'),
    ok: t('service.apm.series.okRps'),
    error: t('service.apm.series.errorRps'),
  })), [query.data, t]);

  const percentileSeries = useMemo<ChartSeries[]>(() => {
    const s = query.data?.series;
    if (!s) return [];
    return visibleSeries([
      { name: 'P50', points: s.p50_ms, colorVar: '--color-series-1' },
      { name: 'P95', points: s.p95_ms, colorVar: '--color-warn', fill: true },
      { name: 'P99', points: s.p99_ms, colorVar: '--color-bad', dash: [4, 3] },
    ]);
  }, [query.data]);

  const percentileCombo = useMemo<{ dates: string[]; selectionLabels: string[]; series: TrendSeries[]; ribbons: TrendRibbon[] }>(() => {
    if (!query.data || percentileSeries.length === 0) return { dates: [], selectionLabels: [], series: [], ribbons: [] };
    const s = query.data.series;
    const stamps = new Set<number>();
    for (const p of s.p50_ms ?? []) stamps.add(p[0]);
    for (const p of s.p95_ms ?? []) stamps.add(p[0]);
    for (const p of s.p99_ms ?? []) stamps.add(p[0]);
    const ordered = [...stamps].sort((a, b) => a - b);
    const mapOf = (pts?: [number, number | null][]) => new Map(pts ?? []);
    const p50Map = mapOf(s.p50_ms);
    const p95Map = mapOf(s.p95_ms);
    const p99Map = mapOf(s.p99_ms);
    const p50 = ordered.map(ts => p50Map.get(ts) ?? null);
    const p95 = ordered.map(ts => p95Map.get(ts) ?? null);
    const p99 = ordered.map(ts => p99Map.get(ts) ?? null);
    const has = (arr: (number | null)[]) => arr.some(v => typeof v === 'number' && Number.isFinite(v));
    const has50 = has(p50);
    const has95 = has(p95);
    const has99 = has(p99);
    const lines: TrendSeries[] = [];
    if (has50) lines.push({ name: 'P50', type: 'line', tone: 'info', data: p50, aggregate: 'values', lineWidth: 1.6 });
    if (has95) lines.push({ name: 'P95', type: 'line', tone: 'warn', data: p95, aggregate: 'values', lineWidth: 1.6 });
    if (has99) lines.push({ name: 'P99', type: 'line', tone: 'bad', dashed: true, data: p99, aggregate: 'values', lineWidth: 1.6 });
    const ribbons: TrendRibbon[] = [];
    if (has50 && has95) ribbons.push({ name: 'P50–P95', lower: p50, upper: p95, tone: 'warn', opacity: 0.14 });
    if (has95 && has99) ribbons.push({ name: 'P95–P99', lower: p95, upper: p99, tone: 'bad', opacity: 0.12 });
    else if (has50 && has99) ribbons.push({ name: 'P50–P99', lower: p50, upper: p99, tone: 'bad', opacity: 0.1 });
    const mode = range.end - range.start >= 86400 ? 'date' : query.data.step < 60 ? 'time' : 'minute';
    return {
      dates: ordered.map(ts => formatTime(ts, timezone, mode)),
      selectionLabels: ordered.map(ts => new Date(ts).toISOString()),
      series: lines, ribbons,
    };
  }, [query.data, percentileSeries.length, range.start, range.end, timezone]);

  const qualitySeries = useMemo<ChartSeries[]>(() => {
    const s = query.data?.series;
    if (!s) return [];
    return visibleSeries([
      { name: t('service.figures.errorRate'), points: s.error_rate ?? [], colorVar: '--color-bad', fill: true },
      { name: 'Apdex', points: s.apdex, colorVar: '--color-ok', dash: [4, 3], axis: latestPoint(s.error_rate) === null ? 'y' : 'y2' },
    ]);
  }, [query.data, t]);

  const hasHeatmap = query.data && query.data.step > 0 && query.data.heatmap?.some(bucket =>
    bucket.points?.some(([, v]) => v !== null && Number.isFinite(v) && v >= 0));
  const missingSeries = (series: ChartSeries[], expected: string[]) => {
    const missing = expected.filter(name => !series.some(s => s.name === name));
    return series.length && missing.length
      ? <span className="text-xs text-muted">{missing.join(' / ')} · {t('service.missing')}</span>
      : null;
  };

  if (query.isPending && !query.data) {
    const titles = [
      t('service.apm.charts.requests'),
      t('service.apm.charts.percentiles'),
      t('telemetry:apm.charts.heatmap'),
      t('service.apm.charts.errorAndApdex'),
    ];
    return (
      <div className="@container">
        <div className="grid grid-cols-1 gap-4 @[760px]:grid-cols-2">
          {titles.map(chartTitle => (
            <Panel key={chartTitle} title={chartTitle}>
              <div className="p-4"><ChartSkeleton height={chartHeight + 28} /></div>
            </Panel>
          ))}
        </div>
      </div>
    );
  }

  if (query.isError && !query.data) {
    return (
      <Panel title={t('service.apm.latencyGrid')}>
        <EmptyState tone="bad" title={errorMessage(query.error)} action={<Button size="sm" onClick={() => void query.refetch()}>{t('list.retry')}</Button>} />
      </Panel>
    );
  }

  if (!throughputSeries.length && !percentileSeries.length && !qualitySeries.length && !hasHeatmap) {
    return (
      <Missing className="flex-wrap items-center border-y border-line">
        <strong className="mr-3 font-medium text-fg">{t('service.apm.latencyGrid')}</strong>
        {t('service.apm.noChartData')}
      </Missing>
    );
  }

  return (
    <div className="@container">
      <div className="grid grid-cols-1 gap-4 @[760px]:grid-cols-2">
        <Panel title={t('service.apm.charts.requests')}>
          {throughputSeries.length === 0 ? (
            <div className="flex min-h-[112px] items-center justify-center">
              <Missing>{t('service.apm.noChartData')}</Missing>
            </div>
          ) : (
            <TimeSeriesChart subject={subject} title={t('service.apm.charts.requests')} series={throughputSeries} unit="rps" range={range} height={chartHeight} syncKey={syncKey} onZoom={onZoom} />
          )}
        </Panel>

        <Panel title={t('service.apm.charts.percentiles')} actions={missingSeries(percentileSeries, ['P50', 'P95', 'P99'])}>
          {percentileCombo.series.length === 0 ? (
            <div className="flex min-h-[112px] items-center justify-center">
              <Missing>{t('service.apm.noChartData')}</Missing>
            </div>
          ) : (
            <div className="px-3 pb-2 pt-2">
              <TrendComboChart
                sourceKey={`svc-pct:${syncKey}`}
                ariaLabel={`${subject} · ${t('service.apm.charts.percentiles')} (ms)`}
                dates={percentileCombo.dates}
                selectionLabels={percentileCombo.selectionLabels}
                series={percentileCombo.series}
                ribbons={percentileCombo.ribbons}
                yAxis={[{ formatLabel: v => formatNumber(v >= 1000 ? v / 1000 : v, {
                  style: 'unit', unit: v >= 1000 ? 'second' : 'millisecond', maximumSignificantDigits: 4,
                }) }]}
                areaGradient={false}
                height={chartHeight + 24}
                syncGroup={syncKey}
                showTableToggle={false}
              />
            </div>
          )}
        </Panel>

        <Panel title={t('telemetry:apm.charts.heatmap')}>
          {!hasHeatmap || !query.data ? (
            <div className="flex min-h-[112px] items-center justify-center">
              <Missing>{t('service.apm.noChartData')}</Missing>
            </div>
          ) : (
            <LatencyHeatmap
              subject={subject}
              buckets={query.data.heatmap}
              window={query.data.window}
              stepSec={query.data.step}
              height={chartHeight + 28}
              onZoom={onZoom}
              onSelectCell={cell => {
                if (query.isPlaceholderData) return;
                void navigate(
                  tracesHref(selector.service, undefined, {
                    endpoint: selector.endpoint,
                    namespace: selector.namespace,
                    environment: selector.environment,
                    serviceScope: true,
                    from: cell.start,
                    to: cell.end,
                    minDurationMs: cell.minMs,
                    maxDurationMs: cell.maxMs,
                    scope: 'span',
                  }),
                  { state: jump },
                );
              }}
            />
          )}
        </Panel>

        <Panel title={t('service.apm.charts.errorAndApdex')} actions={missingSeries(qualitySeries, [t('service.figures.errorRate'), 'Apdex'])}>
          {qualitySeries.length === 0 ? (
            <div className="flex min-h-[112px] items-center justify-center">
              <Missing>{t('service.apm.noChartData')}</Missing>
            </div>
          ) : (
            <TimeSeriesChart
              subject={subject}
              title={t('service.apm.charts.errorAndApdex')}
              series={qualitySeries}
              unit={latestPoint(query.data?.series.error_rate) === null ? 'apdex' : 'ratio'}
              y2Unit="apdex"
              range={range}
              height={chartHeight}
              syncKey={syncKey}
              onZoom={onZoom}
            />
          )}
        </Panel>
      </div>
    </div>
  );
}

/** Overview Top 5 Slow & Top 5 Error endpoint mini-panels. */
export function TopEndpointsPair({
  selector,
  range,
  onSelectEndpoint,
  onViewAll,
  endpointsQuery: sharedEndpoints,
}: {
  selector: ApmServiceSelector;
  range: TimeRange;
  onSelectEndpoint: (spanName: string) => void;
  onViewAll: () => void;
  endpointsQuery?: UseQueryResult<ApmRedList>;
}) {
  const { t } = useTranslation('devices');
  const localSlowQuery = useQuery({
    queryKey: ['telemetry', 'apm', 'endpoints', 'top-slow', selector.service, selector.namespace ?? '', selector.environment ?? '', range.start, range.end],
    queryFn: () => fetchApmEndpoints(selector, range, 'p95', 5),
    enabled: !sharedEndpoints,
    placeholderData: keepPreviousData,
    staleTime: 25_000,
    retry: false,
  });
  const localErrQuery = useQuery({
    queryKey: ['telemetry', 'apm', 'endpoints', 'top-err', selector.service, selector.namespace ?? '', selector.environment ?? '', range.start, range.end],
    queryFn: () => fetchApmEndpoints(selector, range, 'error_rate', 5),
    enabled: !sharedEndpoints,
    placeholderData: keepPreviousData,
    staleTime: 25_000,
    retry: false,
  });
  const slowQuery = sharedEndpoints ?? localSlowQuery;
  const errQuery = sharedEndpoints ?? localErrQuery;
  const sharedSlowRows = useMemo(() => {
    if (!sharedEndpoints?.data?.items) return undefined;
    return [...sharedEndpoints.data.items]
      .sort((a, b) => (b.p95_ms ?? -1) - (a.p95_ms ?? -1))
      .slice(0, 5);
  }, [sharedEndpoints?.data?.items]);
  const sharedErrRows = useMemo(() => {
    if (!sharedEndpoints?.data?.items) return undefined;
    return [...sharedEndpoints.data.items]
      .sort((a, b) => (b.error_rate ?? -1) - (a.error_rate ?? -1))
      .slice(0, 5);
  }, [sharedEndpoints?.data?.items]);

  const slowRows = sharedSlowRows ?? slowQuery.data?.items ?? [];
  const errRows = sharedErrRows ?? errQuery.data?.items ?? [];
  const bothEmpty =
    !(slowQuery.isPending && slowRows.length === 0) &&
    !(errQuery.isPending && errRows.length === 0) &&
    !(slowQuery.isError && !slowQuery.data) &&
    !(errQuery.isError && !errQuery.data) &&
    slowRows.length === 0 &&
    errRows.length === 0;

  if (bothEmpty) {
    return (
      <Missing className="flex-wrap items-center border-y border-line">
        <strong className="mr-3 font-medium text-fg">{t('service.apm.topSlow')} / {t('service.apm.topError')}</strong>
        {t('service.apm.noEndpoints')}
      </Missing>
    );
  }

  const renderList = (
    query: typeof slowQuery,
    kind: 'slow' | 'err',
    overrideRows?: ApmRedRow[],
  ) => {
    const rows = overrideRows ?? query.data?.items ?? [];
    if (query.isPending && rows.length === 0) return <Rows count={3} height="h-7" />;
    if (query.isError && !query.data) return <BlockError message={errorMessage(query.error)} onRetry={() => void query.refetch()} />;
    if (rows.length === 0) return <Missing>{t('service.apm.noEndpoints')}</Missing>;
    const maxVal = Math.max(
      ...rows.map(r => {
        const v = kind === 'slow' ? r.p95_ms : r.error_rate;
        return typeof v === 'number' && Number.isFinite(v) ? v : 0;
      }),
      kind === 'slow' ? 1 : 0.001,
    );
    return (
      <ul className="divide-y divide-panel-2">
        {rows.map((row, idx) => {
          const rawName = row.labels.span_name?.trim();
          const ep = rawName || '—';
          const metricVal = kind === 'slow' ? row.p95_ms : row.error_rate;
          const finiteVal = typeof metricVal === 'number' && Number.isFinite(metricVal) ? metricVal : 0;
          const pct = Math.min(100, (finiteVal / maxVal) * 100);
          return (
            <li key={rawName || `__missing_${idx}`}>
              <button
                type="button"
                disabled={!rawName}
                onClick={rawName ? () => onSelectEndpoint(rawName) : undefined}
                className="relative flex w-full items-center justify-between gap-3 px-4 py-2.5 text-left text-xs transition-colors hover:bg-panel-2 disabled:cursor-default disabled:hover:bg-transparent"
              >
                <span
                  aria-hidden
                  className={`pointer-events-none absolute inset-y-0 left-0 ${kind === 'err' ? 'bg-bad-soft/70' : 'bg-accent-soft/50'}`}
                  style={{ width: `${pct}%` }}
                />
                <span className="relative min-w-0 truncate font-mono text-fg" title={ep}>{ep}</span>
                <span className="relative flex shrink-0 items-center gap-3 font-mono tabular-nums">
                  {row.rps !== null && <span className="text-dim">{row.rps.toFixed(row.rps < 1 ? 2 : 1)}/s</span>}
                  {kind === 'slow' ? (
                    <span className="flex flex-wrap justify-end gap-x-2 text-fg">
                      <span>P95 {row.p95_ms == null ? '—' : formatDuration(row.p95_ms)}</span>
                      <span>P99 {row.p99_ms == null ? '—' : formatDuration(row.p99_ms)}</span>
                    </span>
                  ) : (
                    <span className={`font-semibold ${(row.error_rate ?? 0) > 0.01 ? 'text-bad' : 'text-fg'}`}>
                      {row.error_rate == null ? '—' : formatPercent(row.error_rate)}
                    </span>
                  )}
                  <ChevronRight size={13} aria-hidden className="text-dim" />
                </span>
              </button>
            </li>
          );
        })}
      </ul>
    );
  };

  return (
    <div className="grid grid-cols-1 items-start gap-4 lg:grid-cols-2">
      <HomePanel
        title={t('service.apm.topSlow')}
        warning={slowQuery.data && slowQuery.isError ? errorMessage(slowQuery.error) : undefined}
        action={<button type="button" onClick={onViewAll} className="text-xs text-accent-fg hover:underline">{t('service.apm.viewAll')}</button>}
      >
        {renderList(slowQuery, 'slow', sharedSlowRows)}
      </HomePanel>
      <HomePanel
        title={t('service.apm.topError')}
        warning={errQuery.data && errQuery.isError ? errorMessage(errQuery.error) : undefined}
        action={<button type="button" onClick={onViewAll} className="text-xs text-accent-fg hover:underline">{t('service.apm.viewAll')}</button>}
      >
        {renderList(errQuery, 'err', sharedErrRows)}
      </HomePanel>
    </div>
  );
}

type EndpointCol = 'name' | 'requests' | 'rps' | 'error_rate' | 'p50_ms' | 'p95_ms' | 'p99_ms';

/** Full sortable Endpoints table with traffic-share bars and click-to-drilldown drawer. */
export function ServiceEndpointsTab({
  selector,
  range,
  onZoom,
  onOpenTemplates,
  initialEndpoint,
  onClearInitialEndpoint,
  endpointsQuery: sharedEndpoints,
}: {
  selector: ApmServiceSelector;
  range: TimeRange;
  onZoom: (next: TimeRange) => void;
  onOpenTemplates: (endpoint: string) => void;
  initialEndpoint?: string | null;
  onClearInitialEndpoint?: () => void;
  endpointsQuery?: UseQueryResult<ApmRedList>;
}) {
  const { t } = useTranslation(['devices', 'telemetry']);
  const [search, setSearch] = useState('');
  const [sortKey, setSortKey] = useState<EndpointCol>('requests');
  const [desc, setDesc] = useState(true);
  const [params] = useSearchParams();
  const { interval, seconds } = observationWindow(params);
  const jump = useAssetJump();
  const [selectedEndpoint, setSelectedEndpoint] = useState<string | null>(null);
  const activeEndpoint = selectedEndpoint ?? initialEndpoint ?? null;

  const localQuery = useQuery({
    queryKey: ['telemetry', 'apm', 'endpoints', 'full', selector.service, selector.namespace ?? '', selector.environment ?? '', range.start, range.end],
    queryFn: () => fetchApmEndpoints(selector, range, 'requests', 100),
    enabled: !sharedEndpoints,
    placeholderData: keepPreviousData,
    staleTime: 20_000,
    retry: false,
  });
  const query = sharedEndpoints ?? localQuery;

  const rows = useMemo(() => {
    const raw = query.data?.items ?? [];
    const needle = search.trim().toLowerCase();
    const filtered = needle ? raw.filter(r => (r.labels.span_name ?? '').toLowerCase().includes(needle)) : raw;
    return [...filtered].sort((a, b) => {
      let diff = 0;
      if (sortKey === 'name') {
        diff = (a.labels.span_name ?? '').localeCompare(b.labels.span_name ?? '');
      } else {
        const av = a[sortKey] ?? -1;
        const bv = b[sortKey] ?? -1;
        diff = av - bv;
      }
      return desc ? -diff : diff;
    });
  }, [query.data, search, sortKey, desc]);

  const maxReqs = useMemo(
    () => Math.max(...(query.data?.items ?? []).map(r => (typeof r.requests === 'number' && Number.isFinite(r.requests) ? r.requests : 0)), 1),
    [query.data],
  );
  const scatterPoints: BubblePoint[] = useMemo(() => rows
    .filter(r => r.p95_ms !== null && r.error_rate !== null && Boolean(r.labels.span_name))
    .map(r => {
      const ep = r.labels.span_name!;
      const errPct = r.error_rate! * 100;
      const tone: Tone = (r.rps ?? 0) === 0 ? 'neutral' : errPct >= 5 ? 'bad' : errPct >= 1 ? 'warn' : 'ok';
      const rpsText = r.rps !== null ? `${r.rps.toFixed(r.rps < 1 ? 2 : 1)}/s` : '—';
      return {
        key: ep,
        label: ep,
        x: r.p95_ms!,
        y: errPct,
        size: r.rps ?? undefined,
        tone,
        detail: `P95 ${formatDuration(r.p95_ms!)} · ${formatPercent(r.error_rate)} · ${rpsText}`,
      };
    }), [rows]);
  const scatterLogX = useMemo(() => {
    if (scatterPoints.length < 2) return false;
    const xs = scatterPoints.map(p => p.x);
    const minX = Math.min(...xs);
    const maxX = Math.max(...xs);
    return minX > 0 && maxX / minX >= 20;
  }, [scatterPoints]);

  const toggleSort = (col: EndpointCol) => {
    if (sortKey === col) setDesc(d => !d);
    else {
      setSortKey(col);
      setDesc(col !== 'name');
    }
  };

  const sortHeader = (col: EndpointCol, label: string, align: 'left' | 'right' = 'right') => (
    <Th className={align === 'right' ? 'text-right' : ''}>
      <button
        type="button"
        onClick={() => toggleSort(col)}
        className={`inline-flex items-center gap-1 font-medium hover:text-fg ${align === 'right' ? 'justify-end' : ''}`}
      >
        <span>{label}</span>
        {sortKey === col ? (
          desc ? <ArrowDown size={12} aria-hidden /> : <ArrowUp size={12} aria-hidden />
        ) : (
          <ArrowUpDown size={11} aria-hidden className="opacity-45" />
        )}
      </button>
    </Th>
  );

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <SearchBox
          value={search}
          onChange={setSearch}
          label={t('service.apm.searchEndpoint')}
          placeholder={t('service.apm.searchEndpoint')}
          className="w-full max-w-xs"
        />
        {query.data && (
          <span className="text-xs text-dim tabular-nums">
            {t('service.apm.showingCount', { shown: rows.length, total: query.data.total })}
          </span>
        )}
      </div>

      {scatterPoints.length >= 2 && (
        <Panel className="px-4 py-3">
          <InteractiveChartFrame
            collapsible
            showTableToggle={false}
            title={t('service.apm.endpointScatter')}
          >
            <QuadrantScatterChart
              sourceKey={JSON.stringify(['svc-endpoints', selector.service, selector.namespace, selector.environment, query.data?.window])}
              ariaLabel={`${selector.service} · ${t('service.apm.endpointScatter')}`}
              points={scatterPoints}
              xName="P95 (ms)"
              yName={`${t('service.figures.errorRate')} (%)`}
              xFormat={ms => formatNumber(ms, { maximumSignificantDigits: 4 })}
              yFormat={v => formatPercent(v, 'percent')}
              xThreshold={500}
              yThreshold={1}
              xThresholdLabel="500ms"
              yThresholdLabel="1%"
              quadrantLabels={{
                topLeft: t('telemetry:services.stats.quadrant.topLeft'),
                topRight: t('telemetry:services.stats.quadrant.topRight'),
                bottomLeft: t('telemetry:services.stats.quadrant.bottomLeft'),
                bottomRight: t('telemetry:services.stats.quadrant.bottomRight'),
              }}
              quadrantTones={{
                topLeft: 'warn',
                topRight: 'bad',
                bottomLeft: 'ok',
                bottomRight: 'warn',
              }}
              xLog={scatterLogX}
              height={230}
              onPointClick={ep => setSelectedEndpoint(ep)}
            />
          </InteractiveChartFrame>
        </Panel>
      )}

      <Panel className="overflow-hidden">
        {query.isPending && !query.data ? (
          <Rows count={6} />
        ) : query.isError && !query.data ? (
          <EmptyState tone="bad" title={errorMessage(query.error)} action={<Button size="sm" onClick={() => void query.refetch()}>{t('list.retry')}</Button>} />
        ) : rows.length === 0 ? (
          <Missing>{t('service.apm.noEndpoints')}</Missing>
        ) : (
          <div className="ui-scroll max-h-[560px] overflow-auto">
            <Table>
              <THead className="sticky top-0 z-[1] bg-panel">
              <Tr>
                {sortHeader('name', t('service.apm.cols.endpoint'), 'left')}
                {sortHeader('requests', t('service.apm.cols.requests'))}
                {sortHeader('rps', t('service.apm.cols.rps'))}
                {sortHeader('error_rate', t('service.figures.errorRate'))}
                {sortHeader('p50_ms', 'P50')}
                {sortHeader('p95_ms', 'P95')}
                {sortHeader('p99_ms', 'P99')}
                <Th className="w-8" />
              </Tr>
            </THead>
            <TBody>
              {rows.map((row, idx) => {
                const rawName = row.labels.span_name?.trim();
                const ep = rawName || '—';
                const reqs = typeof row.requests === 'number' && Number.isFinite(row.requests) ? row.requests : null;
                const share = reqs !== null ? Math.min(100, (reqs / maxReqs) * 100) : 0;
                const badErr = (row.error_rate ?? 0) >= 0.05;
                const warnErr = (row.error_rate ?? 0) >= 0.01 && !badErr;
                return (
                  <Tr key={rawName || `__missing_${idx}`} onClick={rawName ? () => setSelectedEndpoint(rawName) : undefined} className={rawName ? 'cursor-pointer hover:bg-panel-2/80' : undefined}>
                    <Td className="max-w-[320px] truncate font-mono text-xs text-fg" title={ep}>{ep}</Td>
                    <Td className="text-right font-mono text-xs tabular-nums">
                      <div className="ml-auto flex max-w-[120px] flex-col items-end gap-1">
                        <span>{row.requests !== null ? formatNumber(row.requests, { maximumFractionDigits: 0 }) : '—'}</span>
                        <span aria-hidden className="block h-1 w-full overflow-hidden rounded-full bg-panel-2">
                          <span className="block h-full rounded-full bg-accent-fg/75" style={{ width: `${share}%` }} />
                        </span>
                      </div>
                    </Td>
                    <Td className="text-right font-mono text-xs tabular-nums">{row.rps !== null ? `${row.rps.toFixed(row.rps < 1 ? 2 : 1)}/s` : '—'}</Td>
                    <Td className={`text-right font-mono text-xs tabular-nums ${badErr ? 'font-semibold text-bad' : warnErr ? 'font-semibold text-warn' : ''}`}>
                      {row.error_rate !== null ? formatPercent(row.error_rate) : '—'}
                    </Td>
                    <Td className="text-right font-mono text-xs tabular-nums">{row.p50_ms !== null ? formatDuration(row.p50_ms) : '—'}</Td>
                    <Td className="text-right font-mono text-xs tabular-nums">{row.p95_ms !== null ? formatDuration(row.p95_ms) : '—'}</Td>
                    <Td className="text-right font-mono text-xs tabular-nums">{row.p99_ms !== null ? formatDuration(row.p99_ms) : '—'}</Td>
                    <Td className="text-right text-dim"><ChevronRight size={14} aria-hidden /></Td>
                  </Tr>
                );
              })}
              </TBody>
            </Table>
          </div>
        )}
      </Panel>

      <Drawer
        open={activeEndpoint !== null}
        onClose={() => {
          setSelectedEndpoint(null);
          onClearInitialEndpoint?.();
        }}
        title={<span className="font-mono text-sm">{activeEndpoint}</span>}
        meta={<span className="text-xs text-muted">{selector.service}</span>}
        width="w-[min(860px,100vw)]"
        actions={
          activeEndpoint && (
            <div className="flex items-center gap-1.5">
              <Button size="sm" variant="secondary" onClick={() => onOpenTemplates(activeEndpoint)}>
                <BellPlus size={13} aria-hidden />
                {t('service.apm.alertTemplates')}
              </Button>
              <Link
                state={jump}
                to={tracesHref(selector.service, seconds ?? range.end - range.start, {
                  namespace: selector.namespace, environment: selector.environment, serviceScope: true,
                  endpoint: activeEndpoint, ...interval,
                })}
                className={buttonClass({ size: 'sm' })}
              >
                <GitBranch size={13} aria-hidden />
                {t('service.jump.traces')}
              </Link>
            </div>
          )
        }
      >
        {activeEndpoint && (
          <div className="p-5">
            <ServiceLatencyGrid selector={{ ...selector, endpoint: activeEndpoint }} range={range} onZoom={onZoom} chartHeight={145} />
          </div>
        )}
      </Drawer>
    </div>
  );
}

type InstanceMetric = Exclude<EndpointCol, 'name'>;
type InstanceFilter = 'all' | 'flagged' | 'incomplete';

function assessment(row: ApmRedRow, median: number) {
  const highErrors = (row.error_rate ?? 0) >= 0.01;
  const slow = median > 0 && (row.p99_ms ?? 0) > median * 1.6;
  const incomplete = row.error_rate === null || row.p99_ms === null || !row.requests || !median;
  return { highErrors, slow, incomplete, flagged: highErrors || slow };
}

/** Instances tab: RED breakdown per service instance with abnormal instances pinned at the top. */
export function ServiceInstancesTab({
  selector,
  range,
}: {
  selector: ApmServiceSelector;
  range: TimeRange;
}) {
  const { t } = useTranslation('devices');
  const timezone = useTimezone();
  const query = useQuery({
    queryKey: ['telemetry', 'apm', 'instances', selector.service, selector.namespace ?? '', selector.environment ?? '', range.start, range.end],
    queryFn: () => fetchApmInstances(selector, range, 'error_rate', 100),
    staleTime: 20_000,
    retry: false,
  });

  const [selected, setSelected] = useState<string | null>(null);
  const [search, setSearch] = useState('');
  const [filter, setFilter] = useState<InstanceFilter>('all');
  const [chartMetric, setChartMetric] = useState<'p99_ms' | 'error_rate' | 'rps'>('p99_ms');
  const [sort, setSort] = useState<{ metric: InstanceMetric; direction: SortDirection }>();
  const { rows, medianP99 } = useMemo(() => {
    const items = query.data?.items ?? [];
    const p99s = items.map(r => r.p99_ms).filter((v): v is number => v !== null && v > 0).sort((a, b) => a - b);
    const middle = Math.floor(p99s.length / 2);
    const median = !p99s.length ? 0 : p99s.length % 2 ? p99s[middle] : (p99s[middle - 1] + p99s[middle]) / 2;
    const isAbnormal = (r: ApmRedRow) => assessment(r, median).flagged;
    const sorted = [...items].sort((a, b) => {
      const ab = isAbnormal(a) ? 1 : 0;
      const bb = isAbnormal(b) ? 1 : 0;
      if (ab !== bb) return bb - ab;
      const errDiff = (b.error_rate ?? -1) - (a.error_rate ?? -1);
      if (Math.abs(errDiff) > 0.0001) return errDiff;
      return (b.p99_ms ?? -1) - (a.p99_ms ?? -1);
    });
    return { rows: sorted, medianP99: median };
  }, [query.data]);

  const needle = search.trim().toLowerCase();
  const matched = rows.filter(row => !needle || row.labels.service_instance_id?.toLowerCase().includes(needle));
  const shown = matched.filter(row => filter === 'all' || assessment(row, medianP99)[filter]);
  if (sort) shown.sort((a, b) => {
    const av = a[sort.metric];
    const bv = b[sort.metric];
    if (av === null || bv === null) return Number(av === null) - Number(bv === null);
    return sort.direction === 'ascending' ? av - bv : bv - av;
  });
  const metricColumn = (key: InstanceMetric, label: string, className: string, format: (value: number) => string): DetailColumn<ApmRedRow> => ({
    key, label, align: 'right', className,
    sort: sort?.metric === key ? sort.direction : undefined,
    onSort: direction => setSort({ metric: key, direction }),
    render: row => {
      const value = row[key];
      if (value === null) return null;
      const warned = key === 'error_rate' ? value >= 0.01 : key === 'p99_ms' && assessment(row, medianP99).slow;
      return warned ? <span className={key === 'error_rate' && value >= 0.05 ? 'font-semibold text-bad' : 'font-semibold text-warn'}>{format(value)}</span> : format(value);
    },
  });
  const sampleWindow = query.data?.window;
  const active = rows.find(row => row.labels.service_instance_id === selected);
  const detail = useKept(active);
  const [params] = useSearchParams();
  const { interval, seconds } = observationWindow(params);
  const jump = useAssetJump();
  const traceLink = (id: string) => tracesHref(selector.service, seconds ?? range.end - range.start, {
    namespace: selector.namespace, environment: selector.environment, serviceScope: true,
    instance: id, ...interval,
  });

  const chartRows = shown.filter(r => Boolean(r.labels.service_instance_id)).slice(0, 20);
  const chartDates = chartRows.map(r => {
    const id = r.labels.service_instance_id;
    return id.length > 18 ? `…${id.slice(-16)}` : id;
  });
  const chartSeries: TrendSeries[] = [];
  if (chartRows.length > 0) {
    if (chartMetric === 'p99_ms') {
      chartSeries.push({
        name: 'P99 (ms)',
        type: 'bar',
        tone: 'accent',
        aggregate: 'values',
        data: chartRows.map(r => r.p99_ms),
        ...(medianP99 > 0
          ? { markLineValue: Number(medianP99.toFixed(2)), markLineLabel: t('service.apm.medianLabel', { value: formatDuration(medianP99) }) }
          : {}),
      });
      if (medianP99 > 0) {
        chartSeries.push({
          name: t('service.apm.slowThresholdLabel'),
          type: 'line',
          tone: 'bad',
          dashed: true,
          showSymbol: false,
          lineWidth: 1.5,
          aggregate: 'none',
          data: chartRows.map(() => medianP99 * 1.6),
        });
      }
    } else if (chartMetric === 'error_rate') {
      chartSeries.push({
        name: `${t('service.figures.errorRate')} (%)`,
        type: 'bar',
        tone: 'bad',
        aggregate: 'values',
        data: chartRows.map(r => r.error_rate === null ? null : r.error_rate * 100),
        markLineValue: 1,
        markLineLabel: t('service.apm.errorThresholdLabel'),
      });
    } else {
      chartSeries.push({
        name: t('service.apm.cols.rps'),
        type: 'bar',
        tone: 'info',
        aggregate: 'values',
        data: chartRows.map(r => r.rps),
      });
    }
  }
  const hasChartData = chartSeries.some(s => s.type === 'bar' && s.data.some(v => v !== null));

  return (
    <>
      <Panel title={t('service.apm.tabs.instances')} actions={rows.length > 0 && <span className="text-xs text-muted tabular-nums">{query.data?.truncated ? t('service.apm.showingCount', { shown: rows.length, total: query.data.matched }) : rows.length}</span>}>
        {query.isError && query.data && <BlockError message={t('stale')} onRetry={() => void query.refetch()} />}
        {query.isPending && !query.data ? (
          <Rows count={4} />
        ) : query.isError && !query.data ? (
          <EmptyState tone="bad" title={errorMessage(query.error)} action={<Button size="sm" onClick={() => void query.refetch()}>{t('list.retry')}</Button>} />
        ) : rows.length === 0 ? (
          <Missing>{t('service.apm.noInstances')}</Missing>
        ) : (
          <>
            <FilterBar label={t('service.apm.tabs.instances')} className="border-b border-line px-4 py-2.5">
              <CountFilter<InstanceFilter> label={t('service.apm.assessment')} value={filter} onChange={setFilter} options={[
                { value: 'all', label: t('workloads.all'), count: matched.length },
                { value: 'flagged', label: t('history.flagged'), count: matched.filter(row => assessment(row, medianP99).flagged).length },
                { value: 'incomplete', label: t('history.incomplete'), count: matched.filter(row => assessment(row, medianP99).incomplete).length },
              ]} />
              <SearchBox label={t('history.searchInstance')} placeholder={t('history.searchInstance')}
                value={search} onChange={setSearch} className="ml-auto min-w-0 max-w-xs flex-[1_1_12rem]" />
            </FilterBar>
            {hasChartData && chartRows.length >= 2 && (
              <div className="border-b border-line px-4 py-3">
                <InteractiveChartFrame
                  collapsible
                  showTableToggle={false}
                  title={t('service.apm.instanceChart')}
                  extra={
                    <Segmented<'p99_ms' | 'error_rate' | 'rps'>
                      label={t('service.apm.instanceChart')}
                      value={chartMetric}
                      onChange={setChartMetric}
                      options={[
                        { value: 'p99_ms', label: 'P99' },
                        { value: 'error_rate', label: t('service.figures.errorRate') },
                        { value: 'rps', label: 'RPS' },
                      ]}
                    />
                  }
                >
                  <TrendComboChart
                    sourceKey={JSON.stringify(['svc-instances', selector.service, selector.namespace, selector.environment, sampleWindow, chartMetric])}
                    ariaLabel={`${selector.service} · ${t('service.apm.instanceChart')}`}
                    dates={chartDates}
                    selectionLabels={chartRows.map(row => row.labels.service_instance_id)}
                    series={chartSeries}
                    yAxis={[{ formatLabel: v => chartMetric === 'error_rate'
                      ? formatPercent(v, 'percent')
                      : formatNumber(v, { maximumSignificantDigits: 4 }) }]}
                    height={210}
                    onPointClick={(_date, index) => {
                      const row = chartRows[index];
                      if (row?.labels.service_instance_id) setSelected(row.labels.service_instance_id);
                    }}
                  />
                </InteractiveChartFrame>
              </div>
            )}
            {!!query.data?.warnings?.length && <p className="px-4 pt-2 text-xs text-warn">{t('history.partial')}</p>}
            {!shown.length ? <Missing>{t('history.noMatch')}</Missing> : (
              <div className="ui-scroll max-h-[560px] overflow-auto [&_thead]:sticky [&_thead]:top-0 [&_thead]:z-[1] [&_thead]:bg-panel">
                <DetailTable label={t('service.apm.tabs.instances')} className="[--picus-badge-min-width:4.5em] [&_td]:text-xs"
                rows={shown} rowKey={row => row.labels.service_instance_id} missing="—"
                rowClassName={row => assessment(row, medianP99).flagged ? 'bg-bad-soft/30' : undefined}
                columns={[
                  { key: 'instance', label: t('service.apm.cols.instance'), className: 'max-w-[36cqi] @[640px]:max-w-[260px]',
                    render: row => {
                      const id = row.labels.service_instance_id;
                      return id ? <button type="button" aria-haspopup="dialog" onClick={() => setSelected(id)} title={id}
                        className="motion-fast block max-w-full cursor-pointer truncate rounded-sm text-left font-mono text-xs font-medium text-accent-fg transition-colors hover:text-accent-text hover:underline">{id}</button> : null;
                    } },
                  { key: 'status', label: t('service.apm.assessment'), align: 'center', render: row => {
                    const { highErrors, slow, incomplete, flagged } = assessment(row, medianP99);
                    return <Badge tone={(row.error_rate ?? 0) >= 0.05 ? 'bad' : flagged ? 'warn' : incomplete ? 'neutral' : 'ok'}>
                      {highErrors ? t('service.apm.instanceAbnormal') : slow ? t('service.apm.instanceSlow') : incomplete ? t('service.apm.instanceUnknown') : t('service.apm.instanceOk')}
                    </Badge>;
                  } },
                  metricColumn('requests', t('service.apm.cols.requests'), 'hidden @[660px]:table-cell', value => formatNumber(value, { maximumFractionDigits: 0 })),
                  metricColumn('rps', t('service.apm.cols.rps'), 'hidden @[780px]:table-cell', value => `${value.toFixed(value < 1 ? 2 : 1)}/s`),
                  metricColumn('error_rate', t('service.figures.errorRate'), 'hidden @[460px]:table-cell', formatPercent),
                  metricColumn('p50_ms', 'P50', 'hidden @[1000px]:table-cell', formatDuration),
                  metricColumn('p95_ms', 'P95', 'hidden @[880px]:table-cell', formatDuration),
                  metricColumn('p99_ms', 'P99', 'hidden @[560px]:table-cell', formatDuration),
                  { key: 'traces', label: <span className="sr-only">{t('service.jump.traces')}</span>, align: 'right', className: 'hidden @[380px]:table-cell',
                    render: row => row.labels.service_instance_id ? <Link state={jump} to={traceLink(row.labels.service_instance_id)} className="text-xs text-accent-fg hover:underline">{t('service.jump.traces')}</Link> : null },
                ]} />
              </div>
            )}
          </>
        )}
      </Panel>
      <Drawer open={!!active} onClose={() => setSelected(null)}
        title={<span className="[overflow-wrap:anywhere]">{detail?.labels.service_instance_id}</span>}
        meta={<span className="text-xs text-muted [overflow-wrap:anywhere]">{selector.service}</span>}
        footer={detail && <Link state={jump} className={buttonClass()} to={traceLink(detail.labels.service_instance_id)}>{t('service.jump.traces')}</Link>}>
        {detail && (
          <div className="space-y-4 p-4 sm:p-5">
            <DetailGrid missing={t('values.noData')} fields={[
              { label: t('service.apm.window'), fullWidth: true,
                value: sampleWindow ? `${formatTime(sampleWindow[0], timezone, 'date')} – ${formatTime(sampleWindow[1], timezone, 'date')} ${timezone ?? ''}` : null,
                note: query.data?.source },
              { label: t('service.namespace'), value: selector.namespace || null },
              { label: t('service.environment'), value: selector.environment || null },
              { label: t('service.apm.cols.requests'), value: detail.requests === null ? null : formatNumber(detail.requests, { maximumFractionDigits: 0 }) },
              { label: t('service.apm.cols.rps'), value: detail.rps === null ? null : formatNumber(detail.rps, { maximumFractionDigits: 2 }) },
              { label: 'P50', value: detail.p50_ms === null ? null : formatDuration(detail.p50_ms) },
              { label: 'P95', value: detail.p95_ms === null ? null : formatDuration(detail.p95_ms) },
            ]} />
            {active && <InstanceHistory key={active.labels.service_instance_id} selector={{ ...selector, instance: active.labels.service_instance_id }} range={range} />}
            <CheckList className="border-t border-line" aria-label={t('service.apm.assessment')} items={[
              { key: 'errors', label: t('service.figures.errorRate'),
                status: detail.error_rate === null ? t('values.noData') : formatPercent(detail.error_rate), detail: t('service.apm.errorCheck') },
              { key: 'p99', label: t('service.figures.p99'),
                status: detail.p99_ms === null ? t('values.noData') : formatDuration(detail.p99_ms),
                detail: medianP99 > 0 ? t('service.apm.latencyCheck', { median: formatDuration(medianP99) }) : t('service.apm.noMedian') },
            ]} />
          </div>
        )}
      </Drawer>
    </>
  );
}

/** Dependencies tab merging topology relations with live service-graph edge RED telemetry. */
export function ServiceDependenciesTab({ service, range }: { service: Service; range: TimeRange }) {
  const { t } = useTranslation('devices');
  const navigate = useNavigate();
  const [params] = useSearchParams();
  const downstreamEdges = useQuery({
    queryKey: ['telemetry', 'apm', 'edges', 'out', service.name, range.start, range.end],
    queryFn: () => fetchApmEdges({ client: service.name }, range, 'requests', 50),
    placeholderData: keepPreviousData,
    staleTime: 25_000,
    retry: false,
  });
  const upstreamEdges = useQuery({
    queryKey: ['telemetry', 'apm', 'edges', 'in', service.name, range.start, range.end],
    queryFn: () => fetchApmEdges({ server: service.name }, range, 'requests', 50),
    placeholderData: keepPreviousData,
    staleTime: 25_000,
    retry: false,
  });

  const outMap = useMemo(() => {
    const map = new Map<string, ApmRedRow>();
    for (const row of downstreamEdges.data?.items ?? []) {
      const server = row.labels.server ?? row.labels.virtual_node ?? '';
      if (server && !map.has(server)) map.set(server, row);
    }
    return map;
  }, [downstreamEdges.data]);

  const inMap = useMemo(() => {
    const map = new Map<string, ApmRedRow>();
    for (const row of upstreamEdges.data?.items ?? []) {
      const client = row.labels.client ?? '';
      if (client && !map.has(client)) map.set(client, row);
    }
    return map;
  }, [upstreamEdges.data]);

  const renderGroup = (title: string, relations: AssetRelation[], metricsMap: Map<string, ApmRedRow>, edgeQuery: typeof downstreamEdges) => (
    <HomePanel
      title={title}
      count={relations.length}
      scrollHeight="md"
      scrollAt="max"
      warning={edgeQuery.isError ? errorMessage(edgeQuery.error) : undefined}
    >
      {relations.length === 0 ? (
        <Missing>{t('service.noDependencies')}</Missing>
      ) : (
        <ul className="divide-y divide-panel-2">
          {relations.map(rel => {
            const metric = metricsMap.get(rel.node.name);
            return (
              <li key={`${rel.relation}:${rel.node.id}`}>
                <Link to={nodeHref(rel.node, params)} className="group flex flex-wrap items-center justify-between gap-3 px-4 py-2.5 text-xs transition-colors hover:bg-panel-2">
                  <div className="flex min-w-0 items-center gap-2.5">
                    <TypeChip node={rel.node} />
                    <span className="truncate font-mono font-medium text-fg">{rel.node.name}</span>
                    <NodeStatus status={rel.node.status} />
                  </div>
                  <div className="flex shrink-0 items-center gap-4 font-mono tabular-nums text-muted">
                    <span>{metric?.rps != null ? `${metric.rps.toFixed(metric.rps < 1 ? 2 : 1)}/s` : '—'}</span>
                    <span className={(metric?.error_rate ?? 0) >= 0.05 ? 'text-bad font-semibold' : (metric?.error_rate ?? 0) >= 0.01 ? 'text-warn font-semibold' : ''}>
                      {metric?.error_rate != null ? formatPercent(metric.error_rate) : '—'}
                    </span>
                    <span>{metric?.p95_ms != null ? `P95 ${formatDuration(metric.p95_ms)}` : '—'}</span>
                    <ChevronRight size={14} aria-hidden className="text-dim transition-transform group-hover:translate-x-0.5" />
                  </div>
                </Link>
              </li>
            );
          })}
        </ul>
      )}
    </HomePanel>
  );

  const sankey = useMemo(() => {
    const upstream = service.upstream ?? [];
    const downstream = service.downstream ?? [];
    if (upstream.length === 0 && downstream.length === 0) return null;
    const nodeByKey = new Map<string, AssetRelation['node']>();
    const nodeTone = (status: AssetRelation['node']['status']): Tone =>
      status === 'bad' || status === 'offline' ? 'bad' : status === 'warn' ? 'warn' : status === 'ok' ? 'ok' : 'neutral';
    const centerKey = `svc:${service.id}`;
    const nodes: SankeyNode[] = [{ key: centerKey, name: service.name, tone: nodeTone(service.status) }];
    const links: SankeyLink[] = [];
    const metricDetail = (metric: ApmRedRow | undefined) => {
      if (!metric) return t('values.noData');
      const parts = [
        metric.rps != null ? `${metric.rps.toFixed(metric.rps < 1 ? 2 : 1)}/s` : '—',
        metric.error_rate != null ? formatPercent(metric.error_rate) : null,
        metric.p95_ms != null ? `P95 ${formatDuration(metric.p95_ms)}` : null,
      ].filter(Boolean);
      return parts.join(' · ') || t('values.noData');
    };
    const linkTone = (metric: ApmRedRow | undefined, node: AssetRelation['node']): Tone | undefined => {
      if ((metric?.error_rate ?? 0) >= 0.05 || node.status === 'bad') return 'bad';
      if ((metric?.error_rate ?? 0) >= 0.01 || node.status === 'warn') return 'warn';
      return undefined;
    };
    const seenNodes = new Set<string>([centerKey]);
    for (const rel of upstream) {
      const key = `up:${rel.node.id}`;
      if (seenNodes.has(key)) continue;
      seenNodes.add(key);
      nodeByKey.set(key, rel.node);
      nodes.push({ key, name: rel.node.name, tone: nodeTone(rel.node.status) });
      const metric = inMap.get(rel.node.name);
      const hasFlow = Boolean(metric?.rps && metric.rps > 0);
      links.push({
        source: key,
        target: centerKey,
        value: hasFlow ? Number(metric!.rps!.toFixed(3)) : 0,
        placeholder: !hasFlow,
        tone: linkTone(metric, rel.node),
        detail: metricDetail(metric),
      });
    }
    for (const rel of downstream) {
      const key = `down:${rel.node.id}`;
      if (seenNodes.has(key)) continue;
      seenNodes.add(key);
      nodeByKey.set(key, rel.node);
      nodes.push({ key, name: rel.node.name, tone: nodeTone(rel.node.status) });
      const metric = outMap.get(rel.node.name);
      const hasFlow = Boolean(metric?.rps && metric.rps > 0);
      links.push({
        source: centerKey,
        target: key,
        value: hasFlow ? Number(metric!.rps!.toFixed(3)) : 0,
        placeholder: !hasFlow,
        tone: linkTone(metric, rel.node),
        detail: metricDetail(metric),
      });
    }
    return { nodes, links, nodeByKey };
  }, [service, inMap, outMap, t]);

  return (
    <div className="space-y-4">
      {sankey && (
        <Panel className="px-4 py-3">
          <InteractiveChartFrame
            collapsible
            defaultCollapsed={sankey.links.length <= 1 || sankey.links.every(l => l.placeholder)}
            showTableToggle={false}
            title={t('service.apm.dependencyFlow')}
          >
            <SankeyFlowChart
              sourceKey={`svc-deps:${service.id}`}
              ariaLabel={t('service.apm.dependencyFlow')}
              nodes={sankey.nodes}
              links={sankey.links}
              height={Math.max(200, Math.min(340, Math.max(service.upstream?.length ?? 0, service.downstream?.length ?? 0) * 34 + 60))}
              onNodeClick={key => {
                const target = sankey.nodeByKey.get(key);
                if (target) void navigate(nodeHref(target, params));
              }}
            />
          </InteractiveChartFrame>
        </Panel>
      )}
      <div className="grid grid-cols-1 items-start gap-4 lg:grid-cols-2">
        {renderGroup(t('service.upstream'), service.upstream ?? [], inMap, upstreamEdges)}
        {renderGroup(t('service.downstream'), service.downstream ?? [], outMap, downstreamEdges)}
      </div>
    </div>
  );
}

/**
 * Drawer listing backend-generated APM PromQL alert rule templates for a service or endpoint.
 * Used both from ServiceDetail ("APM Alert Templates") and AlertRulesPage ("Pick APM Template").
 */
export function ApmAlertTemplatesDrawer({
  open,
  onClose,
  selector,
  servicePicker,
  onSelectTemplate,
}: {
  open: boolean;
  onClose: () => void;
  selector: ApmServiceSelector;
  servicePicker?: ReactNode;
  /** Optional override (used on AlertRulesPage to open RuleEditor in-place instead of navigating). */
  onSelectTemplate?: (seed: Partial<RuleInput>) => void;
}) {
  const { t } = useTranslation('devices');
  const navigate = useNavigate();
  const jump = useAssetJump();
  const query = useQuery({
    queryKey: [
      'telemetry',
      'apm',
      'alert-templates',
      selector.service,
      selector.namespace ?? '',
      selector.environment ?? '',
      selector.endpoint ?? '',
    ],
    queryFn: () => fetchApmAlertTemplates(selector),
    enabled: open && Boolean(selector.service),
    staleTime: 60_000,
    retry: false,
  });

  const handleUse = (tpl: ApmAlertTemplate, labels: Record<string, string>) => {
    const seed: Partial<RuleInput> = {
      name: `${selector.service.replace(/[^A-Za-z0-9_]/g, '_')}_${tpl.id}`,
      expr: tpl.expr,
      for: tpl.for || '5m',
      severity: 'warning',
      labels,
      summary: tpl.name,
      description: `${tpl.name} (threshold: ${tpl.threshold} ${tpl.unit})`,
      enabled: true,
    };
    onClose();
    if (onSelectTemplate) {
      onSelectTemplate(seed);
    } else {
      void navigate('/incidents?view=rules', { state: { ...jump, ruleSeed: seed } });
    }
  };

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={t('service.apm.alertTemplatesTitle')}
      meta={selector.service && !servicePicker && (
        <span className="font-mono text-xs text-muted">
          {selector.service}
          {selector.endpoint ? ` · ${selector.endpoint}` : ''}
        </span>
      )}
    >
      <div className="space-y-3 p-5">
        {servicePicker}
        {!selector.service ? null : query.isPending ? (
          <Rows count={4} />
        ) : query.isError ? (
          <EmptyState tone="bad" title={errorMessage(query.error)} action={<Button size="sm" onClick={() => void query.refetch()}>{t('list.retry')}</Button>} />
        ) : !query.data || query.data.items.length === 0 ? (
          <Missing>{t('service.apm.noTemplates')}</Missing>
        ) : (
          query.data.items.map(tpl => (
            <div key={tpl.id} className="rounded-[10px] border border-line bg-panel-2/40 p-3.5">
              <div className="flex flex-wrap items-start justify-between gap-2">
                <div className="min-w-0">
                  <h3 className="flex items-center gap-1.5 text-sm font-semibold text-fg">
                    {tpl.id.includes('error') ? (
                      <AlertTriangle size={14} aria-hidden className="text-bad" />
                    ) : (
                      <Activity size={14} aria-hidden className="text-accent-fg" />
                    )}
                    <span>{tpl.name}</span>
                  </h3>
                  <p className="mt-1 flex flex-wrap items-center gap-2 text-xs text-muted">
                    <span>{t('service.apm.templateFor', { duration: tpl.for })}</span>
                    <span>·</span>
                    <span className="font-mono">{tpl.unit === 'ratio' || tpl.unit === 'percent' ? formatPercent(tpl.threshold, tpl.unit) : `${tpl.threshold} ${tpl.unit}`}</span>
                  </p>
                </div>
                <Button size="sm" variant="secondary" onClick={() => handleUse(tpl, query.data.labels)}>
                  <BellPlus size={13} aria-hidden />
                  {t('service.apm.createAlert')}
                </Button>
              </div>
              <pre className="mt-2.5 overflow-x-auto rounded-md border border-line bg-code-bg px-3 py-2 font-mono text-[11px] leading-relaxed text-code-fg">
                {tpl.expr}
              </pre>
            </div>
          ))
        )}
      </div>
    </Drawer>
  );
}
