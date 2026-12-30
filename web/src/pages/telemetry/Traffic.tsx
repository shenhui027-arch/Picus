import { useQuery } from '@tanstack/react-query';
import { useId, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatPercent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Button, ChartSkeleton } from '../../ui';
import { areaLinearGradient, baseTooltipOption, buildTooltipHtml } from '../../ui/chart/chartUtils';
import { RangePick } from '../../ui/chart/RangePick';
import { EChart } from '../../ui/chart/EChart';
import { readChartTheme } from '../../ui/chart/theme';
import { usePaletteKey } from '../../ui/useColorMode';
import { formatTime, formatUnit, useAutoRefresh, useTimeRange, type TimeRange, type TraceMetricNames } from './common';
import { summarizeTrend, TrendScope, useTrendBrush } from './TrendScope';
import { rangeQuery } from './metricsApi';
import { failureRates, samples, trafficQueries, type Metric, type Scope } from './trafficSeries';

export type MetricMarkArea = {
  fromIndex: number;
  toIndex: number;
  label?: string;
  tone?: 'bad' | 'warn' | 'info' | 'neutral';
};

export type MetricMarkPoint = {
  index: number;
  label: string;
  detail?: string;
  tone?: 'bad' | 'warn' | 'info' | 'accent';
};

function useSeries(query: string, range: TimeRange) {
  const result = useQuery({
    ...rangeQuery(query, range), enabled: !!query, gcTime: 60_000,
    // Preserve only a rolling refresh of the same window size, never a different period.
    placeholderData: (data, previous) => {
      const key = previous?.queryKey;
      if (key && key[3] === query && Number(key[5]) - Number(key[4]) === range.end - range.start) return data;
    },
  });
  const points = useMemo(() => {
    const data = result.data;
    if (result.isPlaceholderData) {
      if (!data || data.warnings?.length || data.items?.length !== 1) return [];
      const raw = data.items?.[0]?.points ?? [];
      if (!(data.step > 0) || raw.length === 0) return raw;
      return raw.map(([at, v]) => [at, v != null && Number.isFinite(v) ? v : null] as [number, number | null]);
    }
    return samples(range, data);
  }, [result.data, result.isPlaceholderData, range]);
  return { points, query: result, loading: result.isLoading, failed: result.isError,
    refetch: result.refetch, partial: !!result.data?.warnings?.length, enabled: !!query };
}

export function useTraffic(range: TimeRange, metrics?: TraceMetricNames | null, scope?: Scope) {
  const q = trafficQueries(metrics, scope);
  const requests = useSeries(q.rps, range);
  const errors = useSeries(q.errorRate, range);
  const latency = useSeries(q.p99, range);
  const byMetric = { rps: requests, errorRate: errors, p99: latency };
  const sources = Object.values(byMetric);
  const series = useMemo(() => {
    // Never pair different time windows by array index, including during rolling refreshes.
    return {
      rps: requests.points,
      errorRate: errors.points,
      p99: latency.points,
      failures: failureRates(requests.points, errors.points),
    };
  }, [requests.points, errors.points, latency.points]);
  return { series, byMetric, rps: series.rps.at(-1)?.[1] ?? null, errorRate: series.errorRate.at(-1)?.[1] ?? null,
    p99: series.p99.at(-1)?.[1] ?? null, loading: sources.some(s => s.loading), failed: sources.some(s => s.failed),
    partial: sources.some(s => s.partial), retry: () => { for (const s of sources) if (s.enabled) void s.refetch(); } };
}

type Traffic = ReturnType<typeof useTraffic>;
const units = { rps: 'rps', errorRate: 'ratio', p99: 'ms' };

/** Physical floors prevent tiny normal ripples (e.g. 2ms jitter) from stretching to full height. */
function sparkBounds(metric: Metric, values: number[]): { min: number; span: number } {
  const maxVal = Math.max(...values);
  if (metric === 'errorRate') return { min: 0, span: Math.max(maxVal, 0.05) };
  if (metric === 'p99') return { min: 0, span: Math.max(maxVal * 1.15, 50) };
  return { min: 0, span: Math.max(maxVal * 1.1, 1) };
}

export function TrafficSpark({ traffic, metric }: { traffic: Traffic; metric: Metric }) {
  const id = useId();
  const { t } = useTranslation('telemetry');
  const timeZone = useTimezone();
  const data = traffic.series?.[metric] ?? [];
  const values = data.flatMap(([, v]) => v == null ? [] : [v]);
  if (values.length < 2) return null;
  const { min, span } = sparkBounds(metric, values);
  const lines: string[][] = [];
  data.forEach(([, v], i) => {
    if (v == null) return;
    if (data[i - 1]?.[1] == null) lines.push([]);
    const ratio = Math.max(0, Math.min(1, (v - min) / span));
    lines.at(-1)!.push(`${100 * i / (data.length - 1)},${33 - ratio * 29}`);
  });
  return <div className="relative size-full cursor-crosshair">
    <svg className={`size-full ${{ rps: 'text-accent-fg', errorRate: 'text-bad', p99: 'text-warn' }[metric]}`}
    viewBox="0 0 100 36" preserveAspectRatio="none" aria-hidden>
    <defs><linearGradient id={id} x2="0" y2="1"><stop stopColor="currentColor" stopOpacity=".24" /><stop offset="1" stopColor="currentColor" stopOpacity="0" /></linearGradient></defs>
    {lines.map((line, i) => <g key={i}>
      <polygon fill={`url(#${id})`} points={`${line[0].split(',')[0]},36 ${line.join(' ')} ${line.at(-1)!.split(',')[0]},36`} />
      <polyline points={line.join(' ')} stroke="currentColor" fill="none" strokeWidth="1.5" strokeLinejoin="round" vectorEffect="non-scaling-stroke" />
    </g>)}
    </svg>
    <RangePick source={'overview:' + metric} title={t(`traffic.${metric}`)} timeZone={timeZone}
      start={data[0][0]} end={data[data.length - 1][0]} style={{ inset: 0 }} unit={units[metric]}
      samples={(from, to) => data.filter(([ms]) => ms >= from && ms <= to).map(([at, value]) => ({ at, value, series: metric }))}
      summarize={(from, to) => {
        if (!data.some(([time, value]) => time >= from && time <= to && value != null)) return '';
        return summarizeTrend(data, from, to, v => formatUnit(v, units[metric]), t);
      }} />
  </div>;
}

type Point = [number, number | null];
type MetricPlotProps = {
  metric: string;
  name: string;
  points: Point[];
  formatValue: (v: number) => string;
  tone?: 'accent' | 'warn' | 'danger';
  failures?: Point[];
  unit?: string;
  /** Convert plotted values back to the source unit before attaching a selection. */
  sampleScale?: number;
  syncGroup?: string;
  markAreas?: MetricMarkArea[];
  markPoints?: MetricMarkPoint[];
};

/**
 * The request and resource panels use the same axes, units, tooltip and missing-value handling.
 * Keep total throughput and failures on the same baseline.
 */
export function MetricPlot({ metric, name, points, formatValue, unit, sampleScale, tone = 'accent', failures, syncGroup, markAreas, markPoints }: MetricPlotProps) {
  const { t } = useTranslation('telemetry');
  const zone = useTimezone();
  const palette = usePaletteKey();
  const brush = useTrendBrush(metric, name, points, formatValue, failures, unit, sampleScale);
  const option = useMemo(() => {
    const theme = readChartTheme();
    const color = theme[tone];
    const hasFailureData = Boolean(failures && failures.some(([, v]) => v != null && Number.isFinite(v)));
    const isolatedMain = points.some(([, v], i) => v != null && points[i - 1]?.[1] == null && points[i + 1]?.[1] == null);

    const markToneColor = (mTone?: 'bad' | 'warn' | 'info' | 'accent' | 'neutral') => {
      if (mTone === 'bad') return theme.danger;
      if (mTone === 'warn') return theme.warn;
      if (mTone === 'info') return theme.info ?? theme.accent;
      if (mTone === 'neutral') return theme.dim;
      return theme.accent;
    };

    const areaSpec = markAreas?.length
      ? {
          markArea: {
            silent: true,
            itemStyle: { opacity: 0.14 },
            label: { show: true, position: 'insideTop', color: theme.muted, fontSize: 10 },
            data: markAreas
              .filter(a => a.fromIndex >= 0 && a.toIndex >= a.fromIndex && a.fromIndex < points.length)
              .map(a => {
                const startX = String(points[Math.max(0, Math.min(points.length - 1, a.fromIndex))][0]);
                const endX = String(points[Math.max(0, Math.min(points.length - 1, a.toIndex))][0]);
                const c = markToneColor(a.tone ?? 'bad');
                return [
                  {
                    name: a.label ?? '',
                    xAxis: startX,
                    itemStyle: { color: c, opacity: 0.12 },
                  },
                  { xAxis: endX },
                ];
              }),
          },
        }
      : {};

    const pointSpec = markPoints?.length
      ? {
          markPoint: {
            symbol: 'pin',
            symbolSize: 24,
            label: { show: false },
            data: markPoints
              .filter(p => p.index >= 0 && p.index < points.length)
              .map(p => {
                const idx = Math.max(0, Math.min(points.length - 1, p.index));
                const rawY = points[idx]?.[1] ?? 0;
                return {
                  name: p.label,
                  coord: [String(points[idx][0]), rawY],
                  value: p.detail ?? p.label,
                  itemStyle: { color: markToneColor(p.tone ?? 'warn'), borderColor: theme.panel, borderWidth: 1.5 },
                };
              }),
          },
        }
      : {};

    const axis = {
      type: 'value',
      splitNumber: !hasFailureData ? 2 : 4,
      min: 0,
      axisLabel: { color: theme.dim, fontSize: 11, formatter: formatValue },
      splitLine: { lineStyle: { color: theme.gridLine ?? theme.line, type: 'dashed' } },
    };

    const tooltip = baseTooltipOption(theme, {
      trigger: 'axis',
      axisPointer: {
        type: 'line',
        lineStyle: { color: theme.lineStrong, type: 'dashed', width: 1 },
        label: {
          backgroundColor: theme.panel2,
          color: theme.text,
          formatter: ({ value }: { value: string }) => formatTime(Number(value), zone),
        },
      },
      formatter: (params: unknown) => {
        const list = Array.isArray(params) ? params : [];
        const first = list[0] as { dataIndex?: number } | undefined;
        const idx = first?.dataIndex ?? -1;
        const stamp = points[idx]?.[0];
        if (stamp == null) return '';
        const heading = formatTime(stamp, zone, 'date');
        const rows: { color?: string; label: string; value: string; muted?: boolean }[] = [];
        if (hasFailureData && failures) {
          const total = points[idx]?.[1];
          const fail = failures[idx]?.[1];
          rows.push({
            color: theme.accent,
            label: t('traffic.total'),
            value: total == null ? '—' : formatValue(total),
            muted: total == null,
          });
          if (total != null && fail != null && fail >= 0 && fail <= total) {
            rows.push({
              label: t('traffic.ok'),
              value: formatValue(Math.max(0, total - fail)),
            });
            rows.push({
              color: theme.danger,
              label: t('traffic.failures'),
              value: formatUnit(fail, 'rps'),
            });
            rows.push({
              label: t('traffic.errorRate'),
              value: total > 0 ? formatPercent(fail / total) : '—',
              muted: total <= 0,
            });
          } else {
            rows.push({
              color: theme.danger,
              label: t('traffic.failures'),
              value: fail == null ? '—' : formatUnit(fail, 'rps'),
              muted: fail == null,
            });
          }
        } else {
          const val = points[idx]?.[1];
          rows.push({
            color,
            label: name,
            value: val == null ? '—' : formatValue(val),
            muted: val == null,
          });
        }
        return buildTooltipHtml(theme, heading, rows);
      },
    });

    const seriesList = [
      {
        type: 'line',
        name: hasFailureData ? t('traffic.total') : name,
        data: points.map(([, v]) => v),
        showSymbol: isolatedMain,
        symbol: 'circle',
        symbolSize: 5,
        lineStyle: { width: 1.8, color },
        itemStyle: { color },
        areaStyle: { color: areaLinearGradient(color, 0.22, 0.02) },
        ...areaSpec,
        ...pointSpec,
      },
      ...(hasFailureData && failures ? [{
        type: 'bar',
        name: t('traffic.failures'),
        data: failures.map(([, v]) => v),
        itemStyle: { color: theme.danger, borderRadius: [2, 2, 0, 0] },
        barMaxWidth: 9,
        z: 3,
      }] : []),
    ];

    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      grid: { top: markPoints?.length ? 26 : 16, left: 12, right: 14, bottom: 12, containLabel: true },
      tooltip,
      xAxis: {
        type: 'category',
        boundaryGap: hasFailureData,
        data: points.map(([at]) => String(at)),
        axisTick: { show: false },
        axisLine: { lineStyle: { color: theme.lineStrong } },
        axisLabel: {
          color: theme.dim,
          fontSize: 11,
          hideOverlap: true,
          interval: Math.max(0, Math.ceil(points.length / (!hasFailureData ? 4 : 7)) - 1),
          formatter: (stamp: string) => formatTime(Number(stamp), zone, 'minute'),
        },
      },
      yAxis: [axis],
      series: seriesList,
    };
  }, [points, palette, t, zone, name, tone, failures, formatValue, markAreas, markPoints]);
  return <EChart timeSelection={brush} option={option} ariaLabel={name} syncGroup={syncGroup} skeletonVariant="line" className="h-full!" />;
}

function Plot({
  traffic,
  metric,
  syncGroup,
  markAreas,
  markPoints,
}: {
  traffic: Traffic;
  metric?: Metric;
  syncGroup?: string;
  markAreas?: MetricMarkArea[];
  markPoints?: MetricMarkPoint[];
}) {
  const { t } = useTranslation('telemetry');
  const { series } = traffic;
  const { loading, failed, partial } = metric ? traffic.byMetric[metric] : traffic;
  const key = metric ?? 'rps';
  const formatValue = useMemo(() => (value: number) => formatUnit(value, units[key]), [key]);
  if (!series[key].some(([, v]) => v != null)) {
    if (loading && !metric) {
      return <div className="h-full w-full p-2"><ChartSkeleton height={180} variant="line" className="!h-full min-h-[84px]" /></div>;
    }
    return (
      <div role="status" className={`flex items-center justify-center gap-2 text-xs text-muted ${metric ? 'min-h-7 px-2 pb-2' : 'h-full'}`}>
        {t(loading ? 'traffic.loading' : failed || partial ? 'traffic.failed' : 'traffic.empty')}
        {(failed || partial) && <Button size="sm" variant="ghost" onClick={traffic.retry}>{t('common.retry')}</Button>}
      </div>
    );
  }
  const plot = <MetricPlot metric={metric ?? 'traffic'} unit={units[key]} name={t(`traffic.${key}`)} points={series[key]} formatValue={formatValue}
    tone={key === 'errorRate' ? 'danger' : key === 'p99' ? 'warn' : 'accent'} failures={metric ? undefined : series.failures}
    syncGroup={syncGroup} markAreas={markAreas} markPoints={markPoints} />;
  return metric ? <div className="page-enter h-32">{plot}</div> : plot;
}

export function TrafficChart({
  traffic,
  title,
  syncGroup,
  markAreas,
  markPoints,
}: {
  traffic: Traffic;
  title: string;
  syncGroup?: string;
  markAreas?: MetricMarkArea[];
  markPoints?: MetricMarkPoint[];
}) {
  const { t } = useTranslation('telemetry');
  const hasFailures = Boolean(traffic.series?.failures?.some(([, v]) => v != null && Number.isFinite(v)));
  return <TrendScope title={title}><div className="flex h-full min-h-0 flex-1 flex-col">
    <header className="flex min-h-[clamp(45px,5.9vh,57px)] flex-wrap items-center justify-between gap-x-3 gap-y-1 border-b border-line px-4 py-2">
      <h2 className="text-sm font-semibold">{title}</h2>
      <div className="flex items-center gap-4 text-xs text-muted" title={t('traffic.window')}>
        <span className="flex items-center gap-2"><i className="h-0.5 w-4 bg-accent-fg" />{t(hasFailures ? 'traffic.total' : 'traffic.requests')}</span>
        {hasFailures && <span className="flex items-center gap-2"><i className="size-2 rounded-xs bg-bad" />{t('traffic.failures')}</span>}
      </div>
    </header>
    <div className="min-h-0 flex-1 pt-1"><Plot traffic={traffic} syncGroup={syncGroup} markAreas={markAreas} markPoints={markPoints} /></div>
  </div></TrendScope>;
}

type Tone = 'neutral' | 'warn' | 'bad';
export function MetricButton({ label, value, active, onSelect, tone }: {
  label: string; value: string; active: boolean; onSelect: () => void; tone?: Tone;
}) {
  return <button type="button" aria-pressed={active} onClick={onSelect}
    className="motion-fast rounded-md px-2 py-1.5 text-left transition-colors hover:bg-panel-2 aria-pressed:bg-selected">
    <span className="block text-xs text-muted">{label}</span>
    <span className={`font-semibold tabular-nums ${tone === 'bad' ? 'text-bad' : tone === 'warn' ? 'text-warn' : ''}`}>
      {value}
    </span>
  </button>;
}

type Snapshot = Partial<Record<Metric, number | null>> & { errorTone?: Tone; p99Tone?: Tone };

export function ServiceTraffic({ service, namespace, environment, metrics, seconds, interval, snapshot }: Scope & {
  metrics?: TraceMetricNames | null; seconds?: number; interval?: { from: number; to: number }; snapshot?: Snapshot;
}) {
  const { t } = useTranslation('telemetry');
  const { range, refresh } = useTimeRange(seconds, interval && { start: interval.from, end: interval.to });
  useAutoRefresh(refresh, interval ? 0 : 60);
  const traffic = useTraffic(range, metrics, { service, namespace, environment });
  const [metric, select] = useState<Metric>('rps');
  const keys = ['rps', 'errorRate', 'p99'] as const;
  // No snapshot and no series means there is nothing to switch between. Zero is a real observation.
  if (keys.every(key => snapshot?.[key] == null && !traffic.series[key].some(([, value]) => value != null))) {
    const failed = traffic.failed || traffic.partial;
    return <div role="status" className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1 border-t border-line pt-2 text-xs text-muted">
      <span>{keys.map(key => t(`traffic.${key}`)).join(' · ')}</span>
      <span className="inline-flex items-center gap-1">
        {t(traffic.loading ? 'traffic.loading' : failed ? 'traffic.failed' : 'traffic.empty')}
        {!traffic.loading && failed && <Button size="sm" variant="ghost" onClick={traffic.retry}>{t('common.retry')}</Button>}
      </span>
    </div>;
  }
  return <div className="rounded-lg border border-line bg-bg/40">
    <div className="grid grid-cols-3 gap-1 p-1">
      {keys.map(key => {
        const tone = key === 'p99' ? snapshot?.p99Tone : key === 'errorRate' ? snapshot?.errorTone : undefined;
        const value = snapshot?.[key] ?? traffic[key];
        return <MetricButton key={key} active={metric === key} onSelect={() => select(key)} label={t(`traffic.${key}`)}
          value={value == null ? '—' : formatUnit(value, units[key])} tone={tone} />;
      })}
    </div>
    <Plot key={metric} traffic={traffic} metric={metric} />
  </div>;
}
