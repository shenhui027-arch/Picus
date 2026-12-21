import { useEffect, useMemo, useRef, useState, type CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import { useTimezone } from '../../lib/session';
import { RangePick } from '../../ui/chart/RangePick';
import { durationSample, tracePoint, useTraceSelection } from './traceSelection';
import { formatDuration, formatTime } from './common';
import type { TraceSummary } from './tracesApi';

export interface ScatterPoint {
  trace: TraceSummary;
  x: number;
  y: number;
  r: number;
}

export interface ScatterLayout {
  points: ScatterPoint[];
  /** Horizontal guides, bottom first: pixel row and the duration it stands for. */
  yTicks: { y: number; ms: number }[];
  /** The first and last instant on the time axis, Unix milliseconds. */
  span: [number, number];
  plot: { left: number; right: number; top: number; bottom: number };
  /** Log when the durations spread over more than a factor of twenty, so one slow trace does not flatten the rest. */
  scale: 'linear' | 'log';
  /** The strip under the dots: how many traces started in each slice of the time axis, and how many failed. */
  bars: { x: number; width: number; total: number; failed: number }[];
  /** The strip's top and height in pixels. */
  strip: { top: number; height: number };
}

const stripHeight = 16;
const gutter = { left: 52, right: 14, top: 12, bottom: 22 + stripHeight + 4 };
/** One strip bar per this many pixels of time axis. */
const barPitch = 8;

/** The smallest of 1, 2, 2.5, 5 × 10ⁿ that is not below value: a round top for the duration axis. */
export function roundCeiling(value: number): number {
  if (!(value > 0)) return 1;
  const power = 10 ** Math.floor(Math.log10(value));
  for (const step of [1, 2, 2.5, 5, 10]) {
    if (value <= step * power) return step * power;
  }
  return 10 * power;
}

/**
 * Where each trace sits in a width × height drawing: start time across, duration up. The time axis
 * covers the listed traces' own span, since the newest fifty may fill only the last minute of the
 * searched range. Slower traces get a larger dot.
 */
/** Log when the durations spread over more than a factor of twenty, so one slow trace does not flatten the rest. */
export function durationScale(traces: TraceSummary[]): 'linear' | 'log' {
  const longest = Math.max(1, ...traces.map(trace => trace.duration_ms));
  const positive = traces.map(trace => trace.duration_ms).filter(ms => ms > 0);
  const shortest = positive.length ? Math.min(...positive) : longest;
  return longest / shortest > 20 ? 'log' : 'linear';
}

/** Sample P95 and P99 durations for reference lines; null when fewer than 2 traces are available. */
export function durationPercentiles(traces: TraceSummary[]): { p95: number; p99: number } | null {
  if (traces.length < 2) return null;
  const sorted = traces.map(t => t.duration_ms).filter(v => Number.isFinite(v) && v >= 0).sort((a, b) => a - b);
  if (sorted.length < 2) return null;
  const pick = (q: number) => sorted[Math.min(sorted.length - 1, Math.max(0, Math.ceil(q * sorted.length) - 1))];
  return { p95: pick(0.95), p99: pick(0.99) };
}

export function scatterLayout(traces: TraceSummary[], width: number, height: number): ScatterLayout {
  const plot = { left: gutter.left, right: Math.max(gutter.left + 1, width - gutter.right), top: gutter.top, bottom: Math.max(gutter.top + 1, height - gutter.bottom) };
  const starts = traces.map(trace => trace.start);
  const first = starts.length ? Math.min(...starts) : 0;
  const last = starts.length ? Math.max(...starts) : 0;
  const pad = Math.max((last - first) * 0.04, 1000);
  const span: [number, number] = [first - pad, last + pad];
  const longest = Math.max(1, ...traces.map(trace => trace.duration_ms));
  const positive = traces.map(trace => trace.duration_ms).filter(ms => ms > 0);
  const shortest = positive.length ? Math.min(...positive) : longest;
  const scale = durationScale(traces);
  const across = plot.right - plot.left;
  const up = plot.bottom - plot.top;
  let share: (ms: number) => number;
  let yTicks: { y: number; ms: number }[];
  if (scale === 'log') {
    // Whole powers of ten at both ends; a duration of zero sits on the floor.
    const low = Math.floor(Math.log10(Math.max(0.1, shortest)));
    const high = Math.max(low + 1, Math.ceil(Math.log10(longest)));
    share = ms => (ms <= 0 ? 0 : Math.min(1, Math.max(0, (Math.log10(ms) - low) / (high - low))));
    const every = high - low > 4 ? 2 : 1;
    yTicks = [];
    for (let power = low; power <= high; power += every) yTicks.push({ y: plot.bottom - share(10 ** power) * up, ms: 10 ** power });
  } else {
    const top = roundCeiling(longest);
    share = ms => Math.max(0, ms) / top;
    yTicks = [0, 0.5, 1].map(share => ({ y: plot.bottom - share * up, ms: top * share }));
  }
  const xOf = (start: number) => plot.left + ((start - span[0]) / (span[1] - span[0])) * across;
  const points = traces.map(trace => ({
    trace,
    x: xOf(trace.start),
    y: plot.bottom - share(trace.duration_ms) * up,
    r: 3.5 + Math.sqrt(Math.max(0, trace.duration_ms) / longest) * 4.5,
  }));
  const slices = Math.max(1, Math.floor(across / barPitch));
  const bars = Array.from({ length: slices }, (_, i) => ({ x: plot.left + (i * across) / slices, width: across / slices, total: 0, failed: 0 }));
  for (const point of points) {
    const bar = bars[Math.min(slices - 1, Math.max(0, Math.floor(((point.x - plot.left) / across) * slices)))];
    bar.total += 1;
    if (point.trace.error_count > 0) bar.failed += 1;
  }
  return { points, yTicks, span, plot, scale, bars, strip: { top: plot.bottom + 4, height: stripHeight } };
}

/**
 * Every listed trace as a dot: when it started against how long it took, failures in red. A click
 * opens the trace; `activeId` lights the dot of the row the pointer is on, and the other way round.
 */
export function TraceScatter({ traces, height = 260, activeId, onActive, onSelect, onBrush }: {
  traces: TraceSummary[];
  height?: number;
  activeId?: string | null;
  onActive?: (id: string | null) => void;
  onSelect: (id: string) => void;
  /** Dragging across the chart picks that stretch of time, Unix milliseconds. */
  onBrush?: (start: number, end: number) => void;
}) {
  const { t } = useTranslation('telemetry');
  const timeZone = useTimezone();
  const pick = useTraceSelection();
  const hostRef = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);

  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;
    setWidth(host.clientWidth);
    if (typeof ResizeObserver !== 'function') return;
    const observer = new ResizeObserver(() => setWidth(host.clientWidth));
    observer.observe(host);
    return () => observer.disconnect();
  }, []);

  const layout = useMemo(() => scatterLayout(traces, width, height), [traces, width, height]);
  const pct = useMemo(() => durationPercentiles(traces), [traces]);
  const refY = (ms: number) => {
    const up = layout.plot.bottom - layout.plot.top;
    if (layout.scale === 'log') {
      const positive = traces.map(tr => tr.duration_ms).filter(v => v > 0);
      const longest = Math.max(1, ...traces.map(tr => tr.duration_ms));
      const shortest = positive.length ? Math.min(...positive) : longest;
      const low = Math.floor(Math.log10(Math.max(0.1, shortest)));
      const high = Math.max(low + 1, Math.ceil(Math.log10(longest)));
      const share = ms <= 0 ? 0 : Math.min(1, Math.max(0, (Math.log10(ms) - low) / (high - low)));
      return layout.plot.bottom - share * up;
    }
    const longest = Math.max(1, ...traces.map(tr => tr.duration_ms));
    const top = roundCeiling(longest);
    return layout.plot.bottom - Math.min(1, Math.max(0, ms / top)) * up;
  };
  // Failures are drawn over successes and the lit dot over all, so none of them hides behind a neighbour.
  const ordered = useMemo(() => {
    const rank = (point: ScatterPoint) => (point.trace.trace_id === activeId ? 2 : point.trace.error_count > 0 ? 1 : 0);
    return [...layout.points].sort((a, b) => rank(a) - rank(b));
  }, [layout.points, activeId]);
  const active = activeId ? layout.points.find(point => point.trace.trace_id === activeId) : undefined;
  const seconds = layout.span[1] - layout.span[0] < 10 * 60_000;
  const clock = (ms: number) => formatTime(ms, timeZone, seconds ? 'time' : 'minute');
  const { plot, strip } = layout;
  const tallest = Math.max(1, ...layout.bars.map(bar => bar.total));

  return (
    <div ref={hostRef} className="relative w-full cursor-crosshair select-none" style={{ height }}>
      {width > 0 && (
        <svg width={width} height={height} role="group" aria-label={t('traces.overview.chart')} className="block">
          {layout.bars.map((bar, index) =>
            bar.total === 0 ? null : (
              <g key={index} className="pointer-events-none">
                <rect
                  x={bar.x + 0.5}
                  width={Math.max(1, bar.width - 1.5)}
                  y={strip.top + strip.height - (bar.total / tallest) * strip.height}
                  height={(bar.total / tallest) * strip.height}
                  rx={1}
                  className="fill-bar"
                />
                {bar.failed > 0 && (
                  <rect
                    x={bar.x + 0.5}
                    width={Math.max(1, bar.width - 1.5)}
                    y={strip.top + strip.height - (bar.failed / tallest) * strip.height}
                    height={(bar.failed / tallest) * strip.height}
                    rx={1}
                    className="fill-bad"
                  />
                )}
              </g>
            ),
          )}
          {layout.yTicks.map(tick => (
            <g key={tick.ms} className="pointer-events-none">
              <line x1={layout.plot.left} x2={layout.plot.right} y1={tick.y} y2={tick.y} className="stroke-panel-2" strokeWidth={1} />
              <text x={layout.plot.left - 8} y={tick.y} dy="0.32em" textAnchor="end" className="fill-dim text-[11px] tabular-nums">
                {formatDuration(tick.ms)}
              </text>
            </g>
          ))}
          <text x={layout.plot.left} y={height - 5} className="fill-dim text-[11px] tabular-nums">{clock(layout.span[0])}</text>
          <text x={layout.plot.right} y={height - 5} textAnchor="end" className="fill-dim text-[11px] tabular-nums">{clock(layout.span[1])}</text>
          {pct && (
            <g className="pointer-events-none">
              <line x1={layout.plot.left} x2={layout.plot.right} y1={refY(pct.p95)} y2={refY(pct.p95)} className="stroke-warn/70" strokeWidth={1} strokeDasharray="4 3" />
              <text x={layout.plot.right - 2} y={Math.max(layout.plot.top + 9, refY(pct.p95) - 3)} textAnchor="end" className="fill-warn text-[10px] font-medium tabular-nums">
                {t('traces.overview.p95')} {formatDuration(pct.p95)}
              </text>
              {Math.abs(refY(pct.p99) - refY(pct.p95)) > 12 && (
                <>
                  <line x1={layout.plot.left} x2={layout.plot.right} y1={refY(pct.p99)} y2={refY(pct.p99)} className="stroke-bad/70" strokeWidth={1} strokeDasharray="4 3" />
                  <text x={layout.plot.right - 2} y={Math.max(layout.plot.top + 9, refY(pct.p99) - 3)} textAnchor="end" className="fill-bad text-[10px] font-medium tabular-nums">
                    {t('traces.overview.p99')} {formatDuration(pct.p99)}
                  </text>
                </>
              )}
            </g>
          )}
          {ordered.map(point => {
            const id = point.trace.trace_id;
            const failed = point.trace.error_count > 0;
            const selected = pick.items.some(item => item.key === id);
            const lit = id === activeId || selected;
            const activate = (shift: boolean) => {
              if (pick.enabled && id && shift) pick.select(tracePoint(point.trace, t('traces.title'), timeZone), true);
              else onSelect(id);
            };
            const entry = point.trace.root_service || point.trace.root_name
              ? `${point.trace.root_service} · ${point.trace.root_name}`
              : t('traces.list.rootPending');
            return (
              <g
                key={id}
                role="button"
                tabIndex={0}
                aria-label={`${entry} · ${formatDuration(point.trace.duration_ms)}`}
                className="scatter-in cursor-pointer outline-none focus-visible:outline-none"
                style={{ '--d': `${Math.round(((point.x - layout.plot.left) / Math.max(1, layout.plot.right - layout.plot.left)) * 360)}ms` } as CSSProperties}
                onMouseEnter={() => onActive?.(id)}
                onMouseLeave={() => onActive?.(null)}
                onFocus={() => onActive?.(id)}
                onBlur={() => onActive?.(null)}
                aria-pressed={pick.enabled ? selected : undefined}
                data-chart-point-picked={selected || undefined}
                aria-keyshortcuts={pick.enabled ? 'Shift+Enter Shift+Space' : undefined}
                onClick={event => activate(event.shiftKey)}
                onContextMenu={event => {
                  if (!event.altKey || !selected) return;
                  event.preventDefault();
                  event.stopPropagation();
                  pick.select(tracePoint(point.trace, t('traces.title'), timeZone), true);
                }}
                onKeyDown={event => {
                  if (event.key === 'Escape' && selected) { event.stopPropagation(); pick.clear(); }
                  if (event.repeat) return;
                  if (event.key === 'Enter' || event.key === ' ') {
                    event.preventDefault();
                    activate(event.shiftKey);
                  }
                }}
              >
                {/* A wider invisible target: the smallest dots are hard to hit. */}
                {selected && <circle cx={point.x} cy={point.y} r={point.r + 5} fill="none" className="stroke-accent-fg" strokeWidth={1.5} />}
                <circle cx={point.x} cy={point.y} r={Math.max(point.r + 3, 9)} fill="transparent" />
                <circle
                  cx={point.x}
                  cy={point.y}
                  r={lit ? point.r + 2 : point.r}
                  className={`motion-fast transition-[r,fill-opacity] ${failed ? 'fill-bad' : 'fill-accent-fg'} ${lit ? 'stroke-fg' : 'stroke-panel'}`}
                  fillOpacity={lit ? 1 : failed ? 0.85 : 0.6}
                  strokeWidth={lit ? 1.5 : 1}
                />
              </g>
            );
          })}
        </svg>
      )}
      {width > 0 && traces.length > 0 && (
        <RangePick source="trace-scatter" unit="ms"
          samples={(from: number, to: number) => traces.filter(trace => trace.start >= from && trace.start <= to).map(durationSample)}
          title={t('traces.overview.chart')} timeZone={timeZone}
          start={layout.span[0]} end={layout.span[1]} zoom={onBrush}
          style={{ left: plot.left, top: plot.top, width: plot.right - plot.left, height: strip.top + strip.height - plot.top }}
          summarize={(from, to) => {
            const samples = traces.filter(trace => trace.start >= from && trace.start <= to);
            if (!samples.length) return '';
            const slowest = samples.reduce((current, next) => next.duration_ms > current.duration_ms ? next : current);
            return [
              t('traces.overview.sampleOnly', { count: samples.length }),
              t('traces.overview.failedInSample', { count: samples.filter(trace => trace.error_count > 0).length }),
              `${t('traces.overview.slowestInSample')} ${formatDuration(slowest.duration_ms)}`,
              slowest.root_service, slowest.root_name, slowest.trace_id,
            ].filter(Boolean).join(' · ');
          }}
        />
      )}
      {active && (
        <div
          role="presentation"
          className="pointer-events-none absolute z-10 max-w-[280px] rounded-lg border border-line-strong bg-panel px-2.5 py-1.5 text-xs shadow-float"
          style={{
            top: Math.max(4, active.y - active.r - 62),
            ...(active.x > width / 2 ? { right: width - active.x + 10 } : { left: active.x + 10 }),
          }}
        >
          <div className="truncate font-mono font-semibold text-fg">
            {active.trace.root_service || active.trace.root_name ? `${active.trace.root_service} · ${active.trace.root_name}` : t('traces.list.rootPending')}
          </div>
          <div className="mt-0.5 flex items-center gap-2 tabular-nums text-muted">
            <span className={active.trace.error_count > 0 ? 'font-semibold text-bad' : 'font-semibold text-fg'}>{formatDuration(active.trace.duration_ms)}</span>
            <span>{formatTime(active.trace.start, timeZone, 'time')}</span>
            <span>{t('traces.detail.spans', { count: active.trace.span_count })}</span>
          </div>
          {pick.enabled && <div className="mt-1 text-muted">{t('traces.overview.pickPoint')}</div>}
        </div>
      )}
    </div>
  );
}
