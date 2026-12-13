import { memo, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatPercent, formatTime, type TimeRange } from './common';
import type { ServiceStatus, ServiceSummary, ServiceTrendWindow } from './servicesApi';

const colors: Partial<Record<ServiceStatus, string>> = {
  down: 'text-bad', degraded: 'text-warn', unknown: 'text-dim', idle: 'text-dim',
};

export function projectTrend(trend: ServiceSummary['trend'], range: TimeRange, window?: ServiceTrendWindow, compact = false) {
  const width = compact ? 64 : 120;
  const height = compact ? 20 : 28;
  const bounds = window && window.end_ms > window.start_ms ? window : undefined;
  const start = bounds?.start_ms ?? range.start * 1000;
  const end = bounds?.end_ms ?? range.end * 1000;
  const step = bounds && Number.isFinite(bounds.step_seconds) && bounds.step_seconds > 0 ? bounds.step_seconds * 1000 : 0;
  // Older responses have no query cadence. Preserve their timestamps but don't infer continuity.
  let peak = 0;
  let sorted = true;
  let previous = start;
  const samples = trend.filter(([ms, value]) => {
    if (!Number.isFinite(ms) || ms < start || ms > end || !Number.isFinite(value)) return false;
    if (ms < previous) sorted = false;
    previous = ms;
    peak = Math.max(peak, value);
    return true;
  });
  if (!sorted) samples.sort((a, b) => a[0] - b[0]);
  const scale = Math.max(peak, 0.05);
  const pixelsPerMs = (width - 4) / (end - start);
  let path = '';
  const isolated: { ms: number; x: number; y: number }[] = [];
  // Prometheus evaluates on a regular grid starting at start_ms, including end_ms when aligned.
  const gaps = step > 0 && samples.length < 1 + Math.floor((end - start) / step);
  const points = samples.map(([ms, value], i) => {
    const x = 2 + (ms - start) * pixelsPerMs;
    const y = height - 2 - (value / scale) * (height - 4);
    const before = step > 0 && i > 0 && ms - samples[i - 1][0] <= step;
    const after = step > 0 && i + 1 < samples.length && samples[i + 1][0] - ms <= step;
    // Keep every sample for the keyboard and pointer. A flat run only needs
    // its endpoints in the SVG, even for a long window of zero errors.
    const flat = before && after && value === samples[i - 1][1] && value === samples[i + 1][1];
    if (!flat && (before || after)) path += `${before ? 'L' : 'M'}${x.toFixed(1)} ${y.toFixed(1)}`;
    const point = { ms, value, x, y, isolated: !before && !after };
    if (point.isolated) isolated.push(point);
    return point;
  });
  return { width, height, points, isolated, path, peak, gaps, step, radius: step ? pixelsPerMs * step / 2 : 2 };
}

/** Inside a gap, hovering must not report a distant sample as the value under the cursor. */
export function trendIndex({ points, radius, width }: ReturnType<typeof projectTrend>, x: number) {
  x = Math.max(2, Math.min(width - 2, x));
  let nearest = -1;
  let distance = radius;
  for (let i = 0; i < points.length; i++) {
    const delta = Math.abs(points[i].x - x);
    if (delta <= distance) {
      nearest = i;
      distance = delta;
    }
  }
  return nearest;
}

interface ServiceTrendProps {
  service: ServiceSummary;
  range: TimeRange;
  trendWindow?: ServiceTrendWindow;
  timeZone?: string;
  compact?: boolean;
}

export const ServiceTrend = memo(function ServiceTrend({ service, range, trendWindow, timeZone, compact = false }: ServiceTrendProps) {
  const { t } = useTranslation('telemetry');
  const chart = useMemo(() => projectTrend(service.trend, range, trendWindow, compact), [service.trend, range, trendWindow, compact]);
  const [hover, setHover] = useState<number | null>(null);
  const [focus, setFocus] = useState<number | null>(null);
  const { points, width, height, path, peak, gaps, step } = chart;
  const { label, peakLabel, coverage } = useMemo(() => {
    if (!points.length) return { label: t('services.sparkline.empty') };
    const peakLabel = t('services.sparkline.peak', { val: formatPercent(peak) });
    const coverage = !step ? t('services.sparkline.noStep') : gaps ? t('services.sparkline.gaps') : '';
    const label = [t('services.sparkline.label', { name: service.name, count: points.length }), peakLabel, coverage].filter(Boolean).join(' · ');
    return { label, peakLabel, coverage };
  }, [t, points.length, peak, step, gaps, service.name]);
  if (!points.length) return <span role="img" aria-label={label} className="text-dim">—</span>;
  const last = points.length - 1;
  const cursor = hover ?? focus;
  const selected = cursor === null ? undefined : points[Math.min(cursor, last)];
  const describe = (point: typeof points[number]) => `${formatTime(point.ms, timeZone, 'date')} · ${formatPercent(point.value)}`;
  const plot = (
    <svg role="img" aria-hidden={!compact} aria-label={label} width={width} height={height} viewBox={`0 0 ${width} ${height}`}
      className={colors[service.status] ?? 'text-ok'} fill="none">
      {compact && <title>{label}</title>}
      {path && <path d={path} stroke="currentColor" strokeWidth={compact ? 1.5 : 1.8} strokeLinejoin="round" />}
      {chart.isolated.map(point => (
        <circle key={point.ms} cx={point.x} cy={point.y} r={!step && points.length > 1 ? (compact ? 0.8 : 1.2) : 1.8} fill="currentColor" />
      ))}
      {selected && (
        <>
          <line x1={selected.x} x2={selected.x} y1={2} y2={height - 2} className="stroke-line-strong" strokeDasharray="2 2" />
          <circle cx={selected.x} cy={selected.y} r={2.5} className="fill-fg" />
        </>
      )}
    </svg>
  );
  if (compact) return plot;

  return (
    <div className="relative flex w-fit cursor-crosshair rounded focus-within:outline-2 focus-within:outline-accent-fg [&>svg]:pointer-events-none"
      onPointerMove={e => setHover(trendIndex(chart, e.nativeEvent.offsetX))}
      onPointerLeave={() => setHover(null)}
      onPointerCancel={() => setHover(null)}
    >
      {plot}
      <input type="range" className="pointer-events-none sr-only" min={0} max={last} value={Math.min(focus ?? last, last)}
        aria-label={label} aria-valuetext={focus === null ? undefined : describe(points[Math.min(focus, last)])}
        onFocus={() => setFocus(last)}
        onChange={e => { setHover(null); setFocus(e.currentTarget.valueAsNumber); }}
        onBlur={() => setFocus(null)}
        onKeyDown={e => { if (e.key === 'Escape') { setHover(null); setFocus(null); } }}
      />
      {cursor !== null && (
        <div role="tooltip" className="pointer-events-none absolute bottom-full left-1/2 z-20 mb-1 -translate-x-1/2 whitespace-nowrap rounded-md border border-line-strong bg-panel px-2 py-1 text-xs text-fg shadow-lg tabular-nums">
          {selected ? describe(selected) : t('services.sparkline.missing')}
          <span className="ml-1.5 text-muted">({peakLabel})</span>
          {!step && <div className="text-muted">{coverage}</div>}
        </div>
      )}
    </div>
  );
});
