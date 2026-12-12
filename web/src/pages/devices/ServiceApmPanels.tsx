import { keepPreviousData, useQuery } from '@tanstack/react-query';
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
import { Link, useNavigate } from 'react-router';
import { CheckList, DetailGrid } from '../../../packages/ui/src/detail.js';
import { useTimezone } from '../../lib/session';
import { formatNumber } from '../../lib/format';
import { Badge, BlockError, Button, buttonClass, ChartSkeleton, Drawer, EmptyState, Panel, SearchBox, Table, TBody, Td, Th, THead, Tooltip, Tr, useKept } from '../../ui';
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
  type ApmRedRow,
  type ApmServiceSelector,
} from '../telemetry/apmApi';
import { errorMessage, formatDuration, formatPercent, formatTime, type TimeRange } from '../telemetry/common';
import { LatencyHeatmap } from '../telemetry/LatencyHeatmap';
import { tracesHref } from '../telemetry/links';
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
  const label = `${up ? '+' : ''}${pct.toFixed(Math.abs(pct) >= 10 ? 0 : 1)}%`;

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
}: {
  selector: ApmServiceSelector;
  range: TimeRange;
  currentInstances: number | null;
}) {
  const { t } = useTranslation(['devices', 'telemetry']);
  const latencyQuery = useQuery({
    queryKey: ['telemetry', 'apm', 'latency', 'hero', selector.service, selector.namespace ?? '', selector.environment ?? '', range.start, range.end],
    queryFn: () => fetchApmLatency({ kind: 'service', selector }, range, { summary: true, baseline: true }),
    placeholderData: keepPreviousData,
    staleTime: 20_000,
    retry: false,
  });
  const summary = latencyQuery.data;
  const baselineByMetric = new Map(summary?.baseline?.map(item => [item.metric, item]));
  const series = summary?.series;
  const requests = latestPoint(series?.requests);
  const rps = summary && requests !== null ? requests / summary.step : null;
  const errorRate = latestPoint(series?.error_rate);
  const p50 = latestPoint(series?.p50_ms);
  const p95 = latestPoint(series?.p95_ms);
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
      sub: t('service.apm.currentStatus'),
    },
  ];

  return (
    <div className="space-y-2">
      <dl className="grid grid-cols-2 gap-px overflow-hidden rounded-[var(--radius-panel)] border border-line bg-line sm:grid-cols-3 xl:grid-cols-6">
        {cards.map(card => (
          <div key={card.label} className="flex min-w-0 flex-col bg-panel px-3 py-3 sm:px-4">
            <div className="flex flex-wrap items-center justify-between gap-1">
              <dt className="flex min-w-0 items-center gap-1 text-xs font-medium text-muted">
                <span className="truncate">{card.label}</span>
              </dt>
              {card.delta}
            </div>
            <dd className={`mt-1.5 text-base font-semibold leading-6 tabular-nums [overflow-wrap:anywhere] sm:text-xl ${card.muted ? 'text-dim' : card.tone}`}>
              {card.value}
            </dd>
            {card.sub && <p className="mt-0.5 text-xs text-muted tabular-nums">{card.sub}</p>}
          </div>
        ))}
      </dl>
      {summary?.warnings.includes('baseline_unavailable') && (
        <p role="status" className="text-xs text-warn">{t('telemetry:apm.warnings.baseline_unavailable')}</p>
      )}
    </div>
  );
}

export function requestRateSeries(data: ApmLatencyResult | undefined, names: { total: string; ok: string; error: string }): ChartSeries[] {
  if (!data?.series.requests.length) return [];
  const { series, step } = data;
  const requests: ChartSeries['points'] = series.requests.map(([ts, count]) => [ts, count === null ? null : count / step]);
  const rates = new Map(series.error_rate);
  if (!requests.some(([ts, rps]) => rps !== null && rates.get(ts) != null)) {
    return [{ name: names.total, points: requests, colorVar: '--color-muted', showPoints: true }];
  }
  const okPts: ChartSeries['points'] = [];
  const errPts: ChartSeries['points'] = [];
  const unknownPts: ChartSeries['points'] = [];
  for (const [ts, rps] of requests) {
    const observed = rates.get(ts);
    const rate = observed == null ? null : Math.max(0, Math.min(1, observed));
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

/** 2×2 synchronized APM chart grid (Requests, Latency Percentiles, Heatmap, Error Rate + Apdex). */
export function ServiceLatencyGrid({
  selector,
  range,
  onZoom,
  chartHeight = 165,
}: {
  selector: ApmServiceSelector;
  range: TimeRange;
  onZoom: (next: TimeRange) => void;
  chartHeight?: number;
}) {
  const { t } = useTranslation(['devices', 'telemetry']);
  const navigate = useNavigate();
  const query = useQuery({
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
    placeholderData: keepPreviousData,
    staleTime: 20_000,
    retry: false,
  });

  const syncKey = `apm-service-${selector.service}-${selector.endpoint ?? ''}`;

  const throughputSeries = useMemo(() => requestRateSeries(query.data, {
    total: t('service.figures.rps'),
    ok: t('service.apm.series.okRps'),
    error: t('service.apm.series.errorRps'),
  }), [query.data, t]);

  const percentileSeries = useMemo<ChartSeries[]>(() => {
    const s = query.data?.series;
    if (!s) return [];
    const out: ChartSeries[] = [];
    if (s.p50_ms.length > 0) out.push({ name: 'P50', points: s.p50_ms, colorVar: '--color-series-1' });
    if (s.p95_ms.length > 0) out.push({ name: 'P95', points: s.p95_ms, colorVar: '--color-warn', fill: true });
    if (s.p99_ms.length > 0) out.push({ name: 'P99', points: s.p99_ms, colorVar: '--color-bad', dash: [4, 3] });
    return out;
  }, [query.data]);

  const qualitySeries = useMemo<ChartSeries[]>(() => {
    const s = query.data?.series;
    if (!s) return [];
    const out: ChartSeries[] = [];
    if (s.error_rate?.length) out.push({ name: t('service.figures.errorRate'), points: s.error_rate, colorVar: '--color-bad', fill: true, axis: 'y' });
    if (s.apdex.length > 0) out.push({ name: 'Apdex', points: s.apdex, colorVar: '--color-ok', dash: [4, 3], axis: 'y2' });
    return out;
  }, [query.data, t]);


  if (query.isPending && !query.data) {
    const titles = [
      t('service.apm.charts.requests'),
      t('service.apm.charts.percentiles'),
      t('telemetry:apm.charts.heatmap'),
      t('service.apm.charts.errorAndApdex'),
    ];
    return (
      <div className="grid grid-cols-1 gap-4 xl:grid-cols-2">
        {titles.map(chartTitle => (
          <Panel key={chartTitle} title={chartTitle}>
            <div className="p-4"><ChartSkeleton height={chartHeight + 28} /></div>
          </Panel>
        ))}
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

  return (
    <div className="grid grid-cols-1 gap-4 xl:grid-cols-2">
      <Panel title={t('service.apm.charts.requests')}>
        {throughputSeries.length === 0 ? (
          <div className="flex items-center justify-center" style={{ minHeight: chartHeight + 48 }}>
            <Missing>{t('service.apm.noChartData')}</Missing>
          </div>
        ) : (
          <TimeSeriesChart title={t('service.apm.charts.requests')} series={throughputSeries} unit="rps" range={range} height={chartHeight} syncKey={syncKey} onZoom={onZoom} />
        )}
      </Panel>

      <Panel title={t('service.apm.charts.percentiles')}>
        {percentileSeries.length === 0 ? (
          <div className="flex items-center justify-center" style={{ minHeight: chartHeight + 48 }}>
            <Missing>{t('service.apm.noChartData')}</Missing>
          </div>
        ) : (
          <TimeSeriesChart title={t('service.apm.charts.percentiles')} series={percentileSeries} unit="ms" range={range} height={chartHeight} syncKey={syncKey} onZoom={onZoom} />
        )}
      </Panel>

      <Panel title={t('telemetry:apm.charts.heatmap')}>
        {!query.data?.heatmap.length ? (
          <div className="flex items-center justify-center" style={{ minHeight: chartHeight + 48 }}>
            <Missing>{t('service.apm.noChartData')}</Missing>
          </div>
        ) : (
          <LatencyHeatmap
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
              );
            }}
          />
        )}
      </Panel>

      <Panel title={t('service.apm.charts.errorAndApdex')}>
        {qualitySeries.length === 0 ? (
          <div className="flex items-center justify-center" style={{ minHeight: chartHeight + 48 }}>
            <Missing>{t('service.apm.noChartData')}</Missing>
          </div>
        ) : (
          <TimeSeriesChart
            title={t('service.apm.charts.errorAndApdex')}
            series={qualitySeries}
            unit="ratio"
            y2Unit="apdex"
            y2RangeBounds={[0, 1]}
            range={range}
            height={chartHeight}
            syncKey={syncKey}
            onZoom={onZoom}
          />
        )}
      </Panel>
    </div>
  );
}

/** Overview Top 5 Slow & Top 5 Error endpoint mini-panels. */
export function TopEndpointsPair({
  selector,
  range,
  onSelectEndpoint,
  onViewAll,
}: {
  selector: ApmServiceSelector;
  range: TimeRange;
  onSelectEndpoint: (spanName: string) => void;
  onViewAll: () => void;
}) {
  const { t } = useTranslation('devices');
  const slowQuery = useQuery({
    queryKey: ['telemetry', 'apm', 'endpoints', 'top-slow', selector.service, selector.namespace ?? '', selector.environment ?? '', range.start, range.end],
    queryFn: () => fetchApmEndpoints(selector, range, 'p95', 5),
    placeholderData: keepPreviousData,
    staleTime: 25_000,
    retry: false,
  });
  const errQuery = useQuery({
    queryKey: ['telemetry', 'apm', 'endpoints', 'top-err', selector.service, selector.namespace ?? '', selector.environment ?? '', range.start, range.end],
    queryFn: () => fetchApmEndpoints(selector, range, 'error_rate', 5),
    placeholderData: keepPreviousData,
    staleTime: 25_000,
    retry: false,
  });

  const renderList = (
    query: typeof slowQuery,
    kind: 'slow' | 'err',
  ) => {
    const rows = query.data?.items ?? [];
    if (query.isPending && rows.length === 0) return <Rows count={3} height="h-7" />;
    if (query.isError && !query.data) return <BlockError message={errorMessage(query.error)} onRetry={() => void query.refetch()} />;
    if (rows.length === 0) return <Missing className="flex-1 items-center">{t('service.apm.noEndpoints')}</Missing>;
    const maxVal = Math.max(
      ...rows.map(r => (kind === 'slow' ? r.p95_ms : r.error_rate) ?? 0),
      kind === 'slow' ? 1 : 0.001,
    );
    return (
      <ul className="divide-y divide-panel-2">
        {rows.map(row => {
          const ep = row.labels.span_name ?? '—';
          const metricVal = kind === 'slow' ? row.p95_ms : row.error_rate;
          const pct = Math.min(100, ((metricVal ?? 0) / maxVal) * 100);
          return (
            <li key={ep}>
              <button
                type="button"
                onClick={() => onSelectEndpoint(ep)}
                className="relative flex w-full items-center justify-between gap-3 px-4 py-2.5 text-left text-xs transition-colors hover:bg-panel-2"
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
    <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
      <HomePanel
        title={t('service.apm.topSlow')}
        scrollHeight="sm"
        scrollAt="lg"
        warning={slowQuery.data && slowQuery.isError ? errorMessage(slowQuery.error) : undefined}
        action={<button type="button" onClick={onViewAll} className="text-xs text-accent-fg hover:underline">{t('service.apm.viewAll')}</button>}
      >
        {renderList(slowQuery, 'slow')}
      </HomePanel>
      <HomePanel
        title={t('service.apm.topError')}
        scrollHeight="sm"
        scrollAt="lg"
        warning={errQuery.data && errQuery.isError ? errorMessage(errQuery.error) : undefined}
        action={<button type="button" onClick={onViewAll} className="text-xs text-accent-fg hover:underline">{t('service.apm.viewAll')}</button>}
      >
        {renderList(errQuery, 'err')}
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
}: {
  selector: ApmServiceSelector;
  range: TimeRange;
  onZoom: (next: TimeRange) => void;
  onOpenTemplates: (endpoint: string) => void;
  initialEndpoint?: string | null;
  onClearInitialEndpoint?: () => void;
}) {
  const { t } = useTranslation('devices');
  const [search, setSearch] = useState('');
  const [sortKey, setSortKey] = useState<EndpointCol>('requests');
  const [desc, setDesc] = useState(true);
  const [selectedEndpoint, setSelectedEndpoint] = useState<string | null>(null);
  const activeEndpoint = selectedEndpoint ?? initialEndpoint ?? null;

  const query = useQuery({
    queryKey: ['telemetry', 'apm', 'endpoints', 'full', selector.service, selector.namespace ?? '', selector.environment ?? '', range.start, range.end],
    queryFn: () => fetchApmEndpoints(selector, range, 'requests', 100),
    placeholderData: keepPreviousData,
    staleTime: 20_000,
    retry: false,
  });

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

  const maxReqs = useMemo(() => Math.max(...(query.data?.items ?? []).map(r => r.requests ?? 0), 1), [query.data]);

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

      <Panel className="overflow-x-auto">
        {query.isPending && !query.data ? (
          <Rows count={6} />
        ) : query.isError && !query.data ? (
          <EmptyState tone="bad" title={errorMessage(query.error)} action={<Button size="sm" onClick={() => void query.refetch()}>{t('list.retry')}</Button>} />
        ) : rows.length === 0 ? (
          <Missing>{t('service.apm.noEndpoints')}</Missing>
        ) : (
          <Table>
            <THead>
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
              {rows.map(row => {
                const ep = row.labels.span_name ?? '—';
                const share = row.requests !== null ? Math.min(100, (row.requests / maxReqs) * 100) : 0;
                const badErr = (row.error_rate ?? 0) >= 0.05;
                const warnErr = (row.error_rate ?? 0) >= 0.01 && !badErr;
                return (
                  <Tr key={ep} onClick={() => setSelectedEndpoint(ep)} className="cursor-pointer hover:bg-panel-2/80">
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
                to={tracesHref(selector.service, undefined, {
                  namespace: selector.namespace, environment: selector.environment, serviceScope: true,
                  endpoint: activeEndpoint, from: range.start, to: range.end,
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
  const { rows, medianP99 } = useMemo(() => {
    const items = query.data?.items ?? [];
    const p99s = items.map(r => r.p99_ms).filter((v): v is number => v !== null && v > 0).sort((a, b) => a - b);
    const middle = Math.floor(p99s.length / 2);
    const median = !p99s.length ? 0 : p99s.length % 2 ? p99s[middle] : (p99s[middle - 1] + p99s[middle]) / 2;
    const isAbnormal = (r: ApmRedRow) => (r.error_rate ?? 0) >= 0.01 || (median > 0 && (r.p99_ms ?? 0) > median * 1.6);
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

  const sampleWindow = query.data?.window;
  const active = rows.find(row => row.labels.service_instance_id === selected);
  const detail = useKept(active);
  const traceLink = (id: string) => tracesHref(selector.service, undefined, {
    namespace: selector.namespace, environment: selector.environment, serviceScope: true,
    instance: id, from: range.start, to: range.end,
  });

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
          <div className="@container overflow-x-auto">
            <Table aria-label={t('service.apm.tabs.instances')} className="[--picus-badge-min-width:4.5em]">
              <THead>
                <Tr>
                  <Th>{t('service.apm.cols.instance')}</Th>
                  <Th align="center">{t('service.apm.assessment')}</Th>
                  <Th className="hidden @[640px]:table-cell text-right">{t('service.apm.cols.requests')}</Th>
                  <Th className="hidden @[740px]:table-cell text-right">{t('service.apm.cols.rps')}</Th>
                  <Th className="hidden @[440px]:table-cell text-right">{t('service.figures.errorRate')}</Th>
                  <Th className="hidden @[900px]:table-cell text-right">P50</Th>
                  <Th className="hidden @[800px]:table-cell text-right">P95</Th>
                  <Th className="hidden @[540px]:table-cell text-right">P99</Th>
                  <Th className="hidden text-right @[380px]:table-cell"><span className="sr-only">{t('service.jump.traces')}</span></Th>
                </Tr>
              </THead>
              <TBody>
                {rows.map(row => {
                  const id = row.labels.service_instance_id ?? '—';
                  const highErr = (row.error_rate ?? 0) >= 0.05;
                  const warnErr = (row.error_rate ?? 0) >= 0.01;
                  const highLat = medianP99 > 0 && (row.p99_ms ?? 0) > medianP99 * 1.6;
                  const bad = warnErr || highLat;
                  const incomplete = row.error_rate === null || row.p99_ms === null || row.requests === null || row.requests === 0 || !medianP99;
                  return (
                    <Tr key={id} className={bad ? 'bg-bad-soft/30' : undefined}>
                      <Td className="max-w-[36cqi] @[640px]:max-w-[260px]">
                        <button type="button" aria-haspopup="dialog" onClick={() => setSelected(id)} title={id}
                          className="motion-fast block max-w-full cursor-pointer truncate rounded-sm text-left font-mono text-xs font-medium text-accent-fg transition-colors hover:text-accent-text hover:underline">{id}</button>
                      </Td>
                      <Td align="center">
                        <Badge tone={highErr ? 'bad' : bad ? 'warn' : incomplete ? 'neutral' : 'ok'}>
                          {warnErr ? t('service.apm.instanceAbnormal') : highLat ? t('service.apm.instanceSlow') : incomplete ? t('service.apm.instanceUnknown') : t('service.apm.instanceOk')}
                        </Badge>
                      </Td>
                      <Td className="hidden @[640px]:table-cell text-right font-mono text-xs tabular-nums">{row.requests !== null ? formatNumber(row.requests, { maximumFractionDigits: 0 }) : '—'}</Td>
                      <Td className="hidden @[740px]:table-cell text-right font-mono text-xs tabular-nums">{row.rps !== null ? `${row.rps.toFixed(row.rps < 1 ? 2 : 1)}/s` : '—'}</Td>
                      <Td className={`hidden @[440px]:table-cell text-right font-mono text-xs tabular-nums ${highErr ? 'font-semibold text-bad' : warnErr ? 'font-semibold text-warn' : ''}`}>
                        {row.error_rate !== null ? formatPercent(row.error_rate) : '—'}
                      </Td>
                      <Td className="hidden @[900px]:table-cell text-right font-mono text-xs tabular-nums">{row.p50_ms !== null ? formatDuration(row.p50_ms) : '—'}</Td>
                      <Td className="hidden @[800px]:table-cell text-right font-mono text-xs tabular-nums">{row.p95_ms !== null ? formatDuration(row.p95_ms) : '—'}</Td>
                      <Td className={`hidden @[540px]:table-cell text-right font-mono text-xs tabular-nums ${highLat ? 'font-semibold text-warn' : ''}`}>
                        {row.p99_ms !== null ? formatDuration(row.p99_ms) : '—'}
                      </Td>
                      <Td className="hidden text-right @[380px]:table-cell">
                        <Link
                          to={traceLink(id)}
                          className="text-xs text-accent-fg hover:underline"
                        >
                          {t('service.jump.traces')}
                        </Link>
                      </Td>
                    </Tr>
                  );
                })}
              </TBody>
            </Table>
          </div>
        )}
      </Panel>
      <Drawer open={!!active} onClose={() => setSelected(null)}
        title={<span className="[overflow-wrap:anywhere]">{detail?.labels.service_instance_id}</span>}
        meta={<span className="text-xs text-muted [overflow-wrap:anywhere]">{selector.service}</span>}
        footer={detail && <Link className={buttonClass()} to={traceLink(detail.labels.service_instance_id)}>{t('service.jump.traces')}</Link>}>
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
      scrollAt="lg"
      warning={edgeQuery.isError ? errorMessage(edgeQuery.error) : undefined}
    >
      {relations.length === 0 ? (
        <Missing className="flex-1 items-center">{t('service.noDependencies')}</Missing>
      ) : (
        <ul className="divide-y divide-panel-2">
          {relations.map(rel => {
            const metric = metricsMap.get(rel.node.name);
            return (
              <li key={`${rel.relation}:${rel.node.id}`}>
                <Link to={nodeHref(rel.node)} className="group flex flex-wrap items-center justify-between gap-3 px-4 py-2.5 text-xs transition-colors hover:bg-panel-2">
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

  return (
    <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
      {renderGroup(t('service.upstream'), service.upstream ?? [], inMap, upstreamEdges)}
      {renderGroup(t('service.downstream'), service.downstream ?? [], outMap, downstreamEdges)}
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
      void navigate('/incidents?view=rules', { state: { ruleSeed: seed } });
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
                    <span className="font-mono">{tpl.threshold} {tpl.unit}</span>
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
