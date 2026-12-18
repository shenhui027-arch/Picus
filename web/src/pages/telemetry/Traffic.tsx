import { useQuery } from '@tanstack/react-query';
import { useId, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { RangePick } from '../../ui/chart/RangePick';
import { EChart } from '../../ui/chart/EChart';
import { readChartTheme } from '../../ui/chart/theme';
import { usePaletteKey } from '../../ui/useColorMode';
import { formatTime, formatUnit, useAutoRefresh, useTimeRange, type TimeRange, type TraceMetricNames } from './common';
import { summarizeTrend, TrendScope, useTrendBrush } from './TrendScope';
import { rangeQuery } from './metricsApi';
import { failureRates, samples, trafficQueries, type Metric, type Scope } from './trafficSeries';

function useSeries(query: string, range: TimeRange) {
  const result = useQuery({
    ...rangeQuery(query, range), enabled: !!query, gcTime: 60_000,
    // Only keep a completed frame during a rolling refresh of the same scope.
    placeholderData: (data, previous) => {
      const key = previous?.queryKey;
      if (key && key[3] === query && Number(key[5]) - Number(key[4]) === range.end - range.start) return data;
    },
  });
  const points = useMemo(() => {
    const data = result.data;
    if (result.isPlaceholderData) return data?.warnings?.length ? [] : data?.items?.[0]?.points ?? [];
    return samples(range, data);
  }, [result.data, result.isPlaceholderData, range]);
  return { points, loading: result.isLoading, failed: result.isError, refetch: result.refetch,
    partial: !!result.data?.warnings?.length, enabled: !!query };
}

export function useTraffic(range: TimeRange, metrics?: TraceMetricNames | null, scope?: Scope) {
  const q = trafficQueries(metrics, scope);
  const requests = useSeries(q.rps, range);
  const errors = useSeries(q.errorRate, range);
  const latency = useSeries(q.p99, range);
  const sources = [requests, errors, latency];
  const series = useMemo(() => ({ rps: requests.points, errorRate: errors.points, p99: latency.points,
    failures: failureRates(requests.points, errors.points) }), [requests.points, errors.points, latency.points]);
  return { series, rps: series.rps.at(-1)?.[1] ?? null, errorRate: series.errorRate.at(-1)?.[1] ?? null,
    p99: series.p99.at(-1)?.[1] ?? null, loading: sources.some(s => s.loading), failed: sources.some(s => s.failed),
    partial: sources.some(s => s.partial), retry: () => { for (const s of sources) if (s.enabled) void s.refetch(); } };
}

type Traffic = ReturnType<typeof useTraffic>;
const units = { rps: 'rps', errorRate: 'ratio', p99: 'ms' };

export function TrafficSpark({ traffic, metric }: { traffic: Traffic; metric: Metric }) {
  const id = useId();
  const { t } = useTranslation('telemetry');
  const timeZone = useTimezone();
  const data = traffic.series[metric];
  const values = data.flatMap(([, v]) => v == null ? [] : [v]);
  if (values.length < 2) return null;
  const min = Math.min(...values);
  const span = Math.max(...values) - min;
  const lines: string[][] = [];
  data.forEach(([, v], i) => {
    if (v == null) return;
    if (data[i - 1]?.[1] == null) lines.push([]);
    lines.at(-1)!.push(`${100 * i / (data.length - 1)},${span ? 32 - (v - min) * 29 / span : 24}`);
  });
  return <div className="relative size-full cursor-crosshair">
    <svg className={`size-full ${{ rps: 'text-accent-fg', errorRate: 'text-bad', p99: 'text-warn' }[metric]}`}
    viewBox="0 0 100 36" preserveAspectRatio="none" aria-hidden>
    <defs><linearGradient id={id} x2="0" y2="1"><stop stopColor="currentColor" stopOpacity=".24" /><stop offset="1" stopColor="currentColor" stopOpacity="0" /></linearGradient></defs>
    {lines.map((line, i) => <g key={i}>
      <polygon fill={`url(#${id})`} points={`${line[0].split(',')[0]},36 ${line.join(' ')} ${line.at(-1)!.split(',')[0]},36`} />
      <polyline points={line.join(' ')} stroke="currentColor" fill="none" strokeWidth="1.4" vectorEffect="non-scaling-stroke" />
    </g>)}
    </svg>
    <RangePick source={'overview:' + metric} title={t(`traffic.${metric}`)} timeZone={timeZone}
      start={data[0][0]} end={data[data.length - 1][0]} style={{ inset: 0 }}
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
};

/** The request and resource panels use the same axes, units, tooltip and missing-value handling. */
export function MetricPlot({ metric, name, points, formatValue, tone = 'accent', failures }: MetricPlotProps) {
  const { t } = useTranslation('telemetry');
  const zone = useTimezone();
  const palette = usePaletteKey();
  const brush = useTrendBrush(metric, name, points, formatValue, failures);
  const option = useMemo(() => {
    const theme = readChartTheme();
    const isolated = points.some(([, v], i) => v != null && points[i - 1]?.[1] == null && points[i + 1]?.[1] == null);
    const color = theme[tone];
    const formatY2 = (n: number) => {
      if (n === 0) return '0';
      const abs = Math.abs(n);
      if (abs < 0.001) return formatNumber(n, { maximumFractionDigits: 5 });
      if (abs < 0.01) return formatNumber(n, { maximumFractionDigits: 4 });
      if (abs < 0.1) return formatNumber(n, { maximumFractionDigits: 3 });
      return formatNumber(n, { maximumFractionDigits: 2 });
    };
    const axis = { type: 'value', splitNumber: !failures ? 2 : 4, min: 0,
      axisLabel: { color: theme.dim, fontSize: 11, formatter: formatValue },
      splitLine: { lineStyle: { color: theme.line, type: 'dashed' } } };
    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      grid: { top: 16, left: 12, right: 14, bottom: 12, containLabel: true },
      tooltip: { trigger: 'axis', renderMode: 'richText', confine: true, backgroundColor: theme.panel2, borderColor: theme.lineStrong,
        textStyle: { color: theme.text, fontSize: 12 }, axisPointer: { label: { formatter: ({ value }: { value: string }) => formatTime(Number(value), zone) } } },
      xAxis: { type: 'category', data: points.map(([at]) => String(at)), axisTick: { show: false },
        axisLine: { lineStyle: { color: theme.lineStrong } },
        axisLabel: { color: theme.dim, fontSize: 11, hideOverlap: true, interval: Math.max(0, Math.ceil(points.length / (!failures ? 4 : 7)) - 1), formatter: (stamp: string) => formatTime(Number(stamp), zone, 'minute') } },
      yAxis: !failures ? [axis] : [axis, { ...axis, splitLine: { show: false }, axisLabel: { color: theme.dim, fontSize: 11, formatter: formatY2 } }],
      series: [{ type: 'line', name, data: points.map(([, v]) => v), showSymbol: isolated, symbol: 'circle', symbolSize: 6,
        lineStyle: { width: 1.8 }, itemStyle: { color }, tooltip: { valueFormatter: (v: number | null) => v == null ? '—' : formatValue(v) },
        areaStyle: { color: { type: 'linear', x: 0, x2: 0, y: 0, y2: 1, colorStops: [{ offset: 0, color }, { offset: 1, color: theme.panel }] }, opacity: 0.18 } },
      ...!failures ? [] : [{ type: 'bar', name: t('traffic.failures'), yAxisIndex: 1, data: failures.map(([, v]) => v),
        tooltip: { valueFormatter: (v: number | null) => v == null ? '—' : formatUnit(v, 'rps') },
        barMaxWidth: 10, itemStyle: { color: theme.danger, borderRadius: [2, 2, 0, 0] } }]],
    };
  }, [points, palette, t, zone, name, tone, failures, formatValue]);
  return <EChart timeSelection={brush} option={option} ariaLabel={name} className="h-full!" />;
}

function Plot({ traffic, metric }: { traffic: Traffic; metric?: Metric }) {
  const { t } = useTranslation('telemetry');
  const { series, loading, failed, partial } = traffic;
  const key = metric ?? 'rps';
  const formatValue = useMemo(() => (value: number) => formatUnit(value, units[key]), [key]);
  if (!series[key].some(([, v]) => v != null)) return (
    <div role="status" className="flex h-full items-center justify-center gap-2 text-xs text-muted">
      {t(loading ? 'traffic.loading' : failed || partial ? 'traffic.failed' : 'traffic.empty')}
      {!loading && (failed || partial) && <button type="button" className="text-accent-fg" onClick={traffic.retry}>{t('common.retry')}</button>}
    </div>
  );
  return <MetricPlot metric={metric ?? 'traffic'} name={t(`traffic.${key}`)} points={series[key]} formatValue={formatValue}
    tone={key === 'errorRate' ? 'danger' : key === 'p99' ? 'warn' : 'accent'} failures={metric ? undefined : series.failures} />;
}

export function TrafficChart({ traffic, title }: { traffic: Traffic; title: string }) {
  const { t } = useTranslation('telemetry');
  return <TrendScope title={title}><div className="flex h-full min-h-0 flex-1 flex-col">
    <header className="flex min-h-[clamp(45px,5.9vh,57px)] flex-wrap items-center justify-between gap-x-3 gap-y-1 border-b border-line px-4 py-2">
      <h2 className="text-sm font-semibold">{title}</h2>
      <div className="flex items-center gap-4 text-xs text-muted" title={t('traffic.window')}>
        <span className="flex items-center gap-2"><i className="h-0.5 w-4 bg-accent-fg" />{t('traffic.requests')}</span>
        <span className="flex items-center gap-2"><i className="size-2 rounded-xs bg-bad" />{t('traffic.failures')}</span>
      </div>
    </header>
    <div className="min-h-0 flex-1 pt-1"><Plot traffic={traffic} /></div>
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
  return <div className="rounded-lg border border-line bg-bg/40">
    <div className="grid grid-cols-3 gap-1 p-1">
      {(['rps', 'errorRate', 'p99'] as const).map(key => {
        const tone = key === 'p99' ? snapshot?.p99Tone : key === 'errorRate' ? snapshot?.errorTone : undefined;
        const value = snapshot?.[key] ?? traffic[key];
        return <MetricButton key={key} active={metric === key} onSelect={() => select(key)} label={t(`traffic.${key}`)}
          value={value == null ? '—' : formatUnit(value, units[key])} tone={tone} />;
      })}
    </div>
    <div key={metric} className="page-enter h-32"><Plot traffic={traffic} metric={metric} /></div>
  </div>;
}
