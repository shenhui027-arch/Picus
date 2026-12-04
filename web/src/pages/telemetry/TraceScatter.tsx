import { useEffect, useMemo, useRef, useState, type CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import { formatDuration, formatTime, useSiteTimezone } from './common';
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
}

const gutter = { left: 52, right: 14, top: 12, bottom: 22 };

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
export function scatterLayout(traces: TraceSummary[], width: number, height: number): ScatterLayout {
  const plot = { left: gutter.left, right: Math.max(gutter.left + 1, width - gutter.right), top: gutter.top, bottom: Math.max(gutter.top + 1, height - gutter.bottom) };
  const starts = traces.map(trace => trace.start);
  const first = starts.length ? Math.min(...starts) : 0;
  const last = starts.length ? Math.max(...starts) : 0;
  const pad = Math.max((last - first) * 0.04, 1000);
  const span: [number, number] = [first - pad, last + pad];
  const longest = Math.max(1, ...traces.map(trace => trace.duration_ms));
  const top = roundCeiling(longest);
  const across = plot.right - plot.left;
  const up = plot.bottom - plot.top;
  const points = traces.map(trace => ({
    trace,
    x: plot.left + ((trace.start - span[0]) / (span[1] - span[0])) * across,
    y: plot.bottom - (Math.max(0, trace.duration_ms) / top) * up,
    r: 3.5 + Math.sqrt(Math.max(0, trace.duration_ms) / longest) * 4.5,
  }));
  const yTicks = [0, 0.5, 1].map(share => ({ y: plot.bottom - share * up, ms: top * share }));
  return { points, yTicks, span, plot };
}

/**
 * Every listed trace as a dot: when it started against how long it took, failures in red. A click
 * opens the trace; `activeId` lights the dot of the row the pointer is on, and the other way round.
 */
export function TraceScatter({ traces, height = 260, activeId, onActive, onSelect }: {
  traces: TraceSummary[];
  height?: number;
  activeId?: string | null;
  onActive?: (id: string | null) => void;
  onSelect: (id: string) => void;
}) {
  const { t } = useTranslation('telemetry');
  const timeZone = useSiteTimezone();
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
  // Failures are drawn over successes and the lit dot over all, so none of them hides behind a neighbour.
  const ordered = useMemo(() => {
    const rank = (point: ScatterPoint) => (point.trace.trace_id === activeId ? 2 : point.trace.error_count > 0 ? 1 : 0);
    return [...layout.points].sort((a, b) => rank(a) - rank(b));
  }, [layout.points, activeId]);
  const active = activeId ? layout.points.find(point => point.trace.trace_id === activeId) : undefined;
  const seconds = layout.span[1] - layout.span[0] < 10 * 60_000;
  const clock = (ms: number) => formatTime(ms, timeZone, seconds ? 'time' : 'minute');

  return (
    <div ref={hostRef} className="relative w-full select-none" style={{ height }}>
      {width > 0 && (
        <svg width={width} height={height} role="img" aria-label={t('traces.overview.chart')} className="block">
          {layout.yTicks.map(tick => (
            <g key={tick.ms}>
              <line x1={layout.plot.left} x2={layout.plot.right} y1={tick.y} y2={tick.y} className="stroke-panel-2" strokeWidth={1} />
              <text x={layout.plot.left - 8} y={tick.y} dy="0.32em" textAnchor="end" className="fill-dim text-[11px] tabular-nums">
                {formatDuration(tick.ms)}
              </text>
            </g>
          ))}
          <text x={layout.plot.left} y={height - 5} className="fill-dim text-[11px] tabular-nums">{clock(layout.span[0])}</text>
          <text x={layout.plot.right} y={height - 5} textAnchor="end" className="fill-dim text-[11px] tabular-nums">{clock(layout.span[1])}</text>
          {ordered.map(point => {
            const id = point.trace.trace_id;
            const failed = point.trace.error_count > 0;
            const lit = id === activeId;
            return (
              <g
                key={id}
                className="scatter-in cursor-pointer"
                style={{ '--d': `${Math.round(((point.x - layout.plot.left) / Math.max(1, layout.plot.right - layout.plot.left)) * 360)}ms` } as CSSProperties}
                onMouseEnter={() => onActive?.(id)}
                onMouseLeave={() => onActive?.(null)}
                onClick={() => onSelect(id)}
              >
                {/* A wider invisible target: the smallest dots are hard to hit. */}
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
      {active && (
        <div
          role="presentation"
          className="pointer-events-none absolute z-10 max-w-[280px] rounded-lg border border-line-strong bg-panel px-2.5 py-1.5 text-xs shadow-lg shadow-black/30"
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
        </div>
      )}
    </div>
  );
}
