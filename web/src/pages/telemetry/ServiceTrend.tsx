import { memo, useId, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { useTranslation } from 'react-i18next';
import { formatPercent } from '../../lib/format';
import { RangePick } from '../../ui/chart/RangePick';
import { formatTime, type TimeRange } from './common';
import { identityKey, type ServiceStatus, type ServiceSummary, type ServiceTrendWindow } from './servicesApi';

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
  const axes = { start, pixelsPerMs, scale, height };
  for (let i = 0; i < samples.length; i++) {
    const [ms, value] = samples[i];
    const before = step > 0 && i > 0 && ms - samples[i - 1][0] <= step;
    const after = step > 0 && i + 1 < samples.length && samples[i + 1][0] - ms <= step;
    // Keep all samples for keyboard and pointer input, but project only the
    // endpoints of flat runs. A long zero-error window needs just two vertices.
    if (before && after && value === samples[i - 1][1] && value === samples[i + 1][1]) continue;
    const point = trendPoint(axes, samples[i]);
    if (before || after) path += `${before ? 'L' : 'M'}${point.x.toFixed(1)} ${point.y.toFixed(1)}`;
    else isolated.push(point);
  }
  return { ...axes, end, width, samples, isolated, path, peak, gaps, step, radius: step ? pixelsPerMs * step / 2 : 2 };
}

export function trendPoint({ start, pixelsPerMs, scale, height }: { start: number; pixelsPerMs: number; scale: number; height: number }, [ms, value]: [number, number]) {
  return { ms, x: 2 + (ms - start) * pixelsPerMs, y: height - 2 - (value / scale) * (height - 4) };
}

/** Inside a gap, hovering must not report a distant sample as the value under the cursor. */
export function trendIndex({ samples, start, pixelsPerMs, radius, width }: ReturnType<typeof projectTrend>, x: number) {
  x = Math.max(2, Math.min(width - 2, x));
  const at = (i: number) => 2 + (samples[i][0] - start) * pixelsPerMs;
  let lo = 0;
  let hi = samples.length;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (at(mid) <= x) lo = mid + 1;
    else hi = mid;
  }
  const left = lo > 0 ? x - at(lo - 1) : Infinity;
  const right = lo < samples.length ? at(lo) - x : Infinity;
  if (left < right) return left <= radius ? lo - 1 : -1;
  if (right > radius) return -1;
  // Keep the later sample when two observations are equally close.
  while (lo + 1 < samples.length && at(lo + 1) === at(lo)) lo++;
  return lo;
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
  const gradId = useId();
  const chart = useMemo(() => projectTrend(service.trend, range, trendWindow, compact),
    [service.trend, range.start, range.end, trendWindow?.start_ms, trendWindow?.end_ms, trendWindow?.step_seconds, compact]);
  const [hover, setHover] = useState<number | null>(null);
  const [focus, setFocus] = useState<number | null>(null);
  const { samples, width, height, path, peak, gaps, step, isolated } = chart;
  const areaPolygons = useMemo(() => {
    if (!path) return [];
    const baseline = height - 2;
    return path.split('M').filter(Boolean).map(segment => {
      const coords = segment.split('L').map(pair => pair.trim()).filter(Boolean);
      if (coords.length < 2) return '';
      const firstX = coords[0].split(/\s+/)[0];
      const lastX = coords[coords.length - 1].split(/\s+/)[0];
      return `${firstX},${baseline} ${coords.map(c => c.replace(/\s+/, ',')).join(' ')} ${lastX},${baseline}`;
    }).filter(Boolean);
  }, [path, height]);
  // A round cap on each zero-length subpath draws independent dots without
  // joining gaps. Keep the static trace intact as the pointer or slider moves.
  const trace = useMemo(() => {
    const radius = !step && samples.length > 1 ? (compact ? 0.8 : 1.2) : 1.8;
    return (
      <>
        {areaPolygons.length > 0 && (
          <defs>
            <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stopColor="currentColor" stopOpacity="0.22" />
              <stop offset="100%" stopColor="currentColor" stopOpacity="0.02" />
            </linearGradient>
          </defs>
        )}
        {areaPolygons.map((pts, idx) => <polygon key={idx} points={pts} fill={`url(#${gradId})`} />)}
        {path && <path d={path} stroke="currentColor" strokeWidth={compact ? 1.5 : 1.8} strokeLinejoin="round" />}
        {isolated.length > 2
          ? <path d={isolated.map(({ x, y }) => `M${x} ${y}h0`).join('')} stroke="currentColor" strokeWidth={radius * 2} strokeLinecap="round" />
          : isolated.map((point, index) => <circle key={index} cx={point.x} cy={point.y} r={radius} fill="currentColor" />)}
      </>
    );
  }, [areaPolygons, gradId, path, isolated, step, samples.length, compact]);
  const { label, peakLabel, coverage } = useMemo(() => {
    if (!samples.length) return { label: t('services.sparkline.empty') };
    const peakLabel = t('services.sparkline.peak', { val: formatPercent(peak) });
    const coverage = !step ? t('services.sparkline.noStep') : gaps ? t('services.sparkline.gaps') : '';
    const label = [t('services.sparkline.label', { name: service.name, count: samples.length }), peakLabel, coverage].filter(Boolean).join(' · ');
    return { label, peakLabel, coverage };
  }, [t, samples.length, peak, step, gaps, service.name]);
  const hostRef = useRef<HTMLDivElement>(null);
  const [anchor, setAnchor] = useState<{ left: number; top: number; bottom: number } | null>(null);
  const last = Math.max(0, samples.length - 1);
  const cursor = hover ?? focus;
  useLayoutEffect(() => {
    if (compact || !samples.length || cursor === null) {
      setAnchor(null);
      return;
    }
    const update = () => {
      const rect = hostRef.current?.getBoundingClientRect();
      if (!rect) return;
      setAnchor({ left: rect.left + rect.width / 2, top: rect.top, bottom: rect.bottom });
    };
    update();
    window.addEventListener('scroll', update, true);
    window.addEventListener('resize', update);
    return () => {
      window.removeEventListener('scroll', update, true);
      window.removeEventListener('resize', update);
    };
  }, [compact, samples.length, cursor]);
  if (!samples.length) return <span role="img" aria-label={label} className="text-dim">—</span>;
  const sample = cursor === null ? undefined : samples[Math.min(cursor, last)];
  const selected = sample && trendPoint(chart, sample);
  const describe = ([ms, value]: [number, number]) => `${formatTime(ms, timeZone, 'date')} · ${formatPercent(value)}`;
  const plot = (
    <svg role="img" aria-hidden={!compact} aria-label={label} width={width} height={height} viewBox={`0 0 ${width} ${height}`}
      className={colors[service.status] ?? 'text-ok'} fill="none">
      {compact && <title>{label}</title>}
      {trace}
      {selected && (
        <>
          <line x1={selected.x} x2={selected.x} y1={2} y2={height - 2} className="stroke-line-strong" strokeDasharray="2 2" />
          <circle cx={selected.x} cy={selected.y} r={2.5} className="fill-fg" />
        </>
      )}
    </svg>
  );
  const identity = [service.name, service.namespace, service.environment].filter(Boolean).join(' · ');
  const selection = (
    <RangePick horizontalTouch source={`service-errors:${identityKey(service)}`} title={`${identity} · ${t('traffic.errorRate')}`} timeZone={timeZone}
      start={chart.start} end={chart.end} style={{ inset: '0 2px' }} unit="ratio"
      filters={{ service: service.name, namespace: service.namespace ?? '', environment: service.environment ?? '',
        ...(step > 0 && { start_ms: String(chart.start), end_ms: String(chart.end), step_seconds: String(step / 1000) }) }}
      samples={(from, to) => samples.filter(([ms]) => ms >= from && ms <= to)
        .map(([at, value]) => ({ at, value, series: 'errorRate' }))}
      summarize={(from, to) => {
        const values = samples.filter(([ms]) => ms >= from && ms <= to).map(([, v]) => v);
        if (!values.length) return '';
        const slots = step ? Math.floor((to - chart.start) / step) - Math.ceil((from - chart.start) / step) + 1 : values.length;
        return t('traffic.summary', { valid: values.length, count: Math.max(slots, values.length), low: formatPercent(Math.min(...values)),
          high: formatPercent(Math.max(...values)), last: formatPercent(values.at(-1)) });
      }}
    />
  );
  if (compact) return <span className="relative inline-flex cursor-crosshair touch-pan-y touch-pinch-zoom items-center select-none pointer-coarse:min-h-11">{plot}{selection}</span>;

  const tipNode = cursor !== null && anchor && typeof document !== 'undefined' ? createPortal(
    <div
      role="tooltip"
      className="pointer-events-none fixed z-50 -translate-x-1/2 whitespace-nowrap rounded-md border border-line-strong bg-panel px-2 py-1 text-xs text-fg shadow-float tabular-nums"
      style={anchor.top < 56 ? { left: anchor.left, top: anchor.bottom + 6 } : { left: anchor.left, top: anchor.top - 6, transform: 'translate(-50%, -100%)' }}
    >
      {sample ? describe(sample) : t('services.sparkline.missing')}
      <span className="ml-1.5 text-muted">({peakLabel})</span>
      {!step && <div className="text-muted">{coverage}</div>}
    </div>,
    document.body,
  ) : null;

  return (
    <div ref={hostRef} className="relative flex w-fit cursor-crosshair touch-pan-y touch-pinch-zoom items-center rounded pointer-coarse:min-h-11 focus-within:outline-2 focus-within:outline-accent-fg [&>svg]:pointer-events-none"
      onPointerMove={e => setHover(trendIndex(chart, e.nativeEvent.offsetX))}
      onPointerLeave={() => setHover(null)}
      onPointerCancel={() => setHover(null)}
    >
      {plot}
      {selection}
      <input type="range" className="pointer-events-none sr-only" min={0} max={last} value={Math.min(focus ?? last, last)}
        aria-label={label} aria-valuetext={focus === null ? undefined : describe(samples[Math.min(focus, last)])}
        onFocus={() => setFocus(last)}
        onChange={e => { setHover(null); setFocus(e.currentTarget.valueAsNumber); }}
        onBlur={() => setFocus(null)}
        onKeyDown={e => { if (e.key === 'Escape') { setHover(null); setFocus(null); } }}
      />
      {tipNode}
    </div>
  );
});
