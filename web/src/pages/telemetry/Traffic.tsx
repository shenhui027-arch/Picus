import { useQuery } from '@tanstack/react-query';
import { useId, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatPercent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Button, ChartSkeleton } from '../../ui';
import { areaLinearGradient, baseTooltipOption, buildTooltipHtml, hexWithAlpha } from '../../ui/chart/chartUtils';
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
    // Only keep a completed frame during a rolling refresh of the same scope.
    placeholderData: (data, previous) => {
      const key = previous?.queryKey;
      if (key && key[3] === query && Number(key[5]) - Number(key[4]) === range.end - range.start) return data;
    },
  });
  const points = useMemo(() => {
    const data = result.data;
    if (result.isPlaceholderData) {
      if (!data || data.warnings?.length) return [];
      const raw = data.items?.[0]?.points ?? [];
      if (!(data.step > 0) || raw.length === 0) return raw;
      return raw.map(([at, v]) => [at, v != null && Number.isFinite(v) ? v : null] as [number, number | null]);
    }
    return samples(range, data);
  }, [result.data, result.isPlaceholderData, range]);
  return { points, loading: result.isLoading, failed: result.isError, placeholder: result.isPlaceholderData,
    refetch: result.refetch, partial: !!result.data?.warnings?.length, enabled: !!query };
}

export function useTraffic(range: TimeRange, metrics?: TraceMetricNames | null, scope?: Scope) {
  const q = trafficQueries(metrics, scope);
  const requests = useSeries(q.rps, range);
  const errors = useSeries(q.errorRate, range);
  const latency = useSeries(q.p99, range);
  const sources = [requests, errors, latency];
  const series = useMemo(() => {
    // During a rolling refresh, keep RPS & errorRate aligned if one finishes slightly ahead of the other.
    let alignedErrors = errors.points;
    if (requests.placeholder !== errors.placeholder && requests.points.length > 0 && errors.points.length > 0) {
      const reqTimes = new Set(requests.points.map(([at]) => at));
      const hasExactOverlap = errors.points.some(([at]) => reqTimes.has(at));
      if (!hasExactOverlap && requests.points.length === errors.points.length) {
        alignedErrors = requests.points.map(([at], i) => [at, errors.points[i][1]]);
      }
    }
    return {
      rps: requests.points,
      errorRate: errors.points,
      p99: latency.points,
      failures: failureRates(requests.points, alignedErrors),
    };
  }, [requests.points, errors.points, latency.points, requests.placeholder, errors.placeholder]);
  return { series, rps: series.rps.at(-1)?.[1] ?? null, errorRate: series.errorRate.at(-1)?.[1] ?? null,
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
  syncGroup?: string;
  markAreas?: MetricMarkArea[];
  markPoints?: MetricMarkPoint[];
};

/**
 * The request and resource panels use the same axes, units, tooltip and missing-value handling.
 * Failures share the primary left Y axis as a stacked red band above success throughput so
 * visual height stays strictly proportional to the true error ratio (never inflated by a 2nd axis).
 */
export function MetricPlot({ metric, name, points, formatValue, tone = 'accent', failures, syncGroup, markAreas, markPoints }: MetricPlotProps) {
  const { t } = useTranslation('telemetry');
  const zone = useTimezone();
  const palette = usePaletteKey();
  const brush = useTrendBrush(metric, name, points, formatValue, failures);
  const option = useMemo(() => {
    const theme = readChartTheme();
    const color = theme[tone];
    const hasFailureData = Boolean(failures && failures.some(([, v]) => v != null && Number.isFinite(v)));
    const okData: (number | null)[] = [];
    const failData: (number | null)[] = [];
    const unmatchedTotal: (number | null)[] = [];
    let hasUnmatched = false;

    if (hasFailureData && failures) {
      for (let i = 0; i < points.length; i++) {
        const total = points[i]?.[1];
        const fail = failures[i]?.[1];
        if (total != null && Number.isFinite(total) && fail != null && Number.isFinite(fail)) {
          const clampedFail = Math.max(0, Math.min(total, fail));
          okData.push(Math.max(0, total - clampedFail));
          failData.push(clampedFail);
          unmatchedTotal.push(null);
        } else {
          okData.push(null);
          failData.push(null);
          const hasTotal = total != null && Number.isFinite(total);
          unmatchedTotal.push(hasTotal ? total : null);
          if (hasTotal) hasUnmatched = true;
        }
      }
    }

    const isolatedMain = points.some(([, v], i) => v != null && points[i - 1]?.[1] == null && points[i + 1]?.[1] == null);
    const isolatedFail = hasFailureData && failData.some((v, i) => v != null && v > 0 && (failData[i - 1] ?? 0) === 0 && (failData[i + 1] ?? 0) === 0);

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
          if (total != null && fail != null) {
            const clampedFail = Math.max(0, Math.min(total, fail));
            rows.push({
              color: theme.accent,
              label: t('traffic.ok'),
              value: formatValue(Math.max(0, total - clampedFail)),
            });
            rows.push({
              color: theme.danger,
              label: t('traffic.failures'),
              value: formatUnit(clampedFail, 'rps'),
            });
            rows.push({
              label: t('traffic.errorRate'),
              value: total > 0 ? formatPercent(clampedFail / total) : '—',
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

    const seriesList = hasFailureData
      ? [
          {
            type: 'line',
            name: t('traffic.ok'),
            stack: 'traffic',
            data: okData,
            showSymbol: isolatedMain,
            symbol: 'circle',
            symbolSize: 5,
            lineStyle: { width: 1.5, color: theme.accent },
            itemStyle: { color: theme.accent },
            areaStyle: { color: areaLinearGradient(theme.accent, 0.22, 0.02) },
            z: 2,
          },
          {
            type: 'line',
            name: t('traffic.failures'),
            stack: 'traffic',
            data: failData,
            showSymbol: isolatedFail,
            symbol: 'circle',
            symbolSize: 5,
            lineStyle: { width: 1.5, color: theme.danger },
            itemStyle: { color: theme.danger },
            areaStyle: { color: hexWithAlpha(theme.danger, 0.62) },
            z: 3,
            ...areaSpec,
            ...pointSpec,
          },
          ...(hasUnmatched
            ? [
                {
                  type: 'line',
                  name: t('traffic.total'),
                  data: unmatchedTotal,
                  showSymbol: true,
                  symbol: 'circle',
                  symbolSize: 4,
                  lineStyle: { width: 1.5, type: 'dashed', color: theme.accent },
                  itemStyle: { color: theme.accent },
                  z: 2,
                },
              ]
            : []),
        ]
      : [
          {
            type: 'line',
            name,
            data: points.map(([, v]) => v),
            showSymbol: isolatedMain,
            symbol: 'circle',
            symbolSize: 6,
            lineStyle: { width: 1.8, color },
            itemStyle: { color },
            areaStyle: { color: areaLinearGradient(color, 0.22, 0.02) },
            ...areaSpec,
            ...pointSpec,
          },
        ];

    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      grid: { top: markPoints?.length ? 26 : 16, left: 12, right: 14, bottom: 12, containLabel: true },
      tooltip,
      xAxis: {
        type: 'category',
        boundaryGap: false,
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
  const { series, loading, failed, partial } = traffic;
  const key = metric ?? 'rps';
  const formatValue = useMemo(() => (value: number) => formatUnit(value, units[key]), [key]);
  if (!series[key].some(([, v]) => v != null)) {
    if (loading) {
      return <div className="h-full w-full p-2"><ChartSkeleton height={180} variant="line" className="!h-full min-h-[84px]" /></div>;
    }
    return (
      <div role="status" className="flex h-full items-center justify-center gap-2 text-xs text-muted">
        {t(failed || partial ? 'traffic.failed' : 'traffic.empty')}
        {(failed || partial) && <Button size="sm" variant="ghost" onClick={traffic.retry}>{t('common.retry')}</Button>}
      </div>
    );
  }
  return <MetricPlot metric={metric ?? 'traffic'} name={t(`traffic.${key}`)} points={series[key]} formatValue={formatValue}
    tone={key === 'errorRate' ? 'danger' : key === 'p99' ? 'warn' : 'accent'} failures={metric ? undefined : series.failures}
    syncGroup={syncGroup} markAreas={markAreas} markPoints={markPoints} />;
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
        <span className="flex items-center gap-2"><i className="h-0.5 w-4 bg-accent-fg" />{t(hasFailures ? 'traffic.ok' : 'traffic.requests')}</span>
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
