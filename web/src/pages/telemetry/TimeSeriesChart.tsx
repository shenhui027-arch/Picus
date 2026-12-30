import { useEffect, useMemo, useRef, useState, type MouseEvent } from 'react';
import { createPortal } from 'react-dom';
import { RangePick, type RangePickSource } from '../../ui/chart/RangePick';
import { useTranslation } from 'react-i18next';
import uPlot from 'uplot';
import 'uplot/dist/uPlot.min.css';
import { useTimezone } from '../../lib/session';
import { Tooltip } from '../../ui';
import { formatTime, formatUnit, type TimeRange } from './common';
import { usePaletteKey } from '../../ui/useColorMode';
import { readChartTheme, seriesColor } from '../../ui/chart/theme';

export interface ChartSeries {
  name: string;
  /** [Unix milliseconds, value]; null draws a gap. */
  points: [number, number | null][];
  /** CSS custom property name, e.g. `--color-ok` or `--color-bad`. */
  colorVar?: string;
  /** Fill the area under the line with translucent color. */
  fill?: boolean;
  /** Mark samples so an isolated point is visible even when it has no connecting line. */
  showPoints?: boolean;
  /** Dashed line pattern in CSS pixels, e.g. `[4, 4]`. */
  dash?: number[];
  /** Scale key: default `y`, or `y2` for a secondary right-hand axis. */
  axis?: 'y' | 'y2';
}

function yRange(unit: string, min: number | null, max: number | null, bounds?: [number, number]): [number, number] {
  if (bounds) return bounds;
  if (unit === 'percent') {
    return [min !== null && min < 0 ? min * 1.1 : 0, max !== null && max > 100 ? max * 1.05 : 100];
  }
  if (unit === 'apdex') {
    return [0, 1];
  }
  const lo = min ?? 0;
  const hi = max ?? 0;
  if (lo >= 0) return [0, hi > 0 ? hi * 1.12 : 1];
  if (hi <= 0) return [lo < 0 ? lo * 1.12 : -1, 0];
  const pad = (hi - lo) * 0.1;
  return [lo - pad, hi + pad];
}

const countSteps = [1, 2, 5].flatMap(step => [1, 10, 100, 1e3, 1e4, 1e5, 1e6, 1e7, 1e8, 1e9].map(scale => step * scale)).sort((a, b) => a - b);

/** Converts a resolved CSS color into a translucent rgba fill when hex/rgb, else uses color-mix. */
function translucentFill(color: string, alpha = 0.14): string {
  const trimmed = color.trim();
  if (/^#[0-9a-fA-F]{6}$/.test(trimmed)) {
    const r = parseInt(trimmed.slice(1, 3), 16);
    const g = parseInt(trimmed.slice(3, 5), 16);
    const b = parseInt(trimmed.slice(5, 7), 16);
    return `rgba(${r}, ${g}, ${b}, ${alpha})`;
  }
  if (/^#[0-9a-fA-F]{3}$/.test(trimmed)) {
    const r = parseInt(trimmed[1] + trimmed[1], 16);
    const g = parseInt(trimmed[2] + trimmed[2], 16);
    const b = parseInt(trimmed[3] + trimmed[3], 16);
    return `rgba(${r}, ${g}, ${b}, ${alpha})`;
  }
  const pct = Math.round(alpha * 100);
  return `color-mix(in srgb, ${trimmed} ${pct}%, transparent)`;
}

/**
 * A range query returns no samples at all while a target was down or the store was offline, so
 * the line would bridge the hole with a straight segment. A stamp with every series null, one
 * step after the last sample before a hole wider than three steps, breaks it as a gap instead.
 */
export function withGapMarkers(xs: number[]): number[] {
  if (xs.length < 3) return xs;
  const deltas = xs.slice(1).map((x, i) => x - xs[i]).sort((a, b) => a - b);
  const step = deltas[Math.floor(deltas.length / 2)];
  if (!(step > 0)) return xs;
  const out: number[] = [xs[0]];
  for (let i = 1; i < xs.length; i++) {
    if (xs[i] - xs[i - 1] > step * 3) out.push(xs[i - 1] + step);
    out.push(xs[i]);
  }
  return out;
}

/**
 * uPlot wants one shared x column. Series may be sampled at slightly different instants, so take
 * the union of all timestamps (in seconds, which is what uPlot's time scale expects) and leave
 * null where a series has no sample.
 */
function align(series: ChartSeries[]): (number | null)[][] {
  const stamps = new Set<number>();
  for (const s of series) for (const [ms] of s.points) stamps.add(ms / 1000);
  const xs = withGapMarkers([...stamps].sort((a, b) => a - b));
  const index = new Map(xs.map((x, i) => [x, i]));
  const columns = series.map(s => {
    const column = new Array<number | null>(xs.length).fill(null);
    for (const [ms, value] of s.points) column[index.get(ms / 1000)!] = value;
    return column;
  });
  return [xs, ...columns];
}

interface HoverState {
  idx: number;
  left: number;
  top: number;
}

const maxTooltipItems = 8;

/** `legend` false leaves out the series list (a single series its caption already names). */
export function TimeSeriesChart({
  title,
  subject,
  selection,
  series,
  unit,
  y2Unit,
  y2RangeBounds,
  range,
  height = 150,
  legend = true,
  syncKey,
  onZoom,
}: {
  title: string;
  subject?: string;
  selection?: RangePickSource;
  series: ChartSeries[];
  unit: string;
  y2Unit?: string;
  y2RangeBounds?: [number, number];
  range: TimeRange;
  height?: number;
  legend?: boolean;
  syncKey?: string;
  onZoom?: (next: TimeRange) => void;
}) {
  const { t, i18n } = useTranslation('telemetry');
  const y2Min = y2RangeBounds?.[0];
  const y2Max = y2RangeBounds?.[1];
  const palette = usePaletteKey();
  const timeZone = useTimezone();
  const host = useRef<HTMLDivElement>(null);
  const [hover, setHover] = useState<HoverState | null>(null);
  const [hiddenIndices, setHiddenIndices] = useState<Set<number>>(() => new Set());
  const data = useMemo(() => align(series), [series]);
  const hasY2 = useMemo(() => series.some(s => s.axis === 'y2'), [series]);
  const seriesKey = useMemo(
    () =>
      `${series.length}:${hasY2}:${series
        .map(s => `${s.name}|${s.colorVar ?? ''}|${s.fill ? 1 : 0}|${s.showPoints ? 1 : 0}|${s.dash?.join(',') ?? ''}|${s.axis ?? 'y'}`)
        .join('\0')}`,
    [series, hasY2],
  );
  const rangeRef = useRef(range);
  const dataRef = useRef(data);
  const seriesRef = useRef(series);
  const [overlay, setOverlay] = useState<HTMLElement | null>(null);
  rangeRef.current = range;
  dataRef.current = data;
  seriesRef.current = series;
  const uPlotRef = useRef<{ instance: uPlot; data: (number | null)[][]; start: number; end: number } | null>(null);
  const [resolvedColors, setResolvedColors] = useState<string[]>([]);

  useEffect(() => {
    setHiddenIndices(new Set());
  }, [seriesKey]);

  useEffect(() => {
    const element = host.current;
    if (!element) return;
    if (syncKey) uPlot.sync(syncKey);
    const theme = readChartTheme(element);
    const rootStyle = getComputedStyle(document.documentElement);
    const colors = seriesRef.current.map((s, i) => {
      if (s.colorVar) {
        const val = rootStyle.getPropertyValue(s.colorVar).trim();
        if (val) return val;
      }
      return seriesColor(theme, i);
    });
    setResolvedColors(colors);

    const font = `11px ${theme.fontSans}`;
    const axisDefaults = {
      stroke: theme.dim,
      font,
      ticks: { stroke: theme.lineStrong, width: 1 },
      grid: { stroke: theme.panel2, width: 1, dash: [3, 4] },
    };

    const scales: Record<string, uPlot.Scale> = {
      x: { time: true, range: () => [rangeRef.current.start, rangeRef.current.end] },
      y: { range: (_u, min, max) => yRange(unit, min, max) },
    };
    if (hasY2) {
      const bounds: [number, number] | undefined = y2Min !== undefined && y2Max !== undefined ? [y2Min, y2Max] : undefined;
      scales.y2 = { range: (_u, min, max) => yRange(y2Unit ?? unit, min, max, bounds) };
    }

    const axes: uPlot.Axis[] = [
      { ...axisDefaults, grid: { show: false }, size: 28, values: (_u, ticks) => ticks.map(tick => formatTime(tick * 1000, timeZone, 'minute')) },
      {
        ...axisDefaults,
        size: (_u, values) => Math.max(44, ...(values ?? []).map(v => v.length * 7 + 20)),
        ...(unit === 'count' && { incrs: countSteps }),
        values: (_u, ticks) => ticks.map(tick => formatUnit(tick, unit)),
      },
    ];
    if (hasY2) {
      const secondaryUnit = y2Unit ?? unit;
      axes.push({
        ...axisDefaults,
        scale: 'y2',
        side: 1,
        grid: { show: false },
        size: (_u, values) => Math.max(40, ...(values ?? []).map(v => v.length * 7 + 16)),
        values: (_u, ticks) => ticks.map(tick => formatUnit(tick, secondaryUnit)),
      });
    }

    const options: uPlot.Options = {
      width: Math.max(element.clientWidth, 100),
      height,
      legend: { show: false },
      cursor: {
        drag: { x: false, y: false, setScale: false },
        points: { size: 6 },
        ...(syncKey ? { sync: { key: syncKey, setSeries: true } } : {}),
      },
      tzDate: timeZone ? ts => uPlot.tzDate(new Date(ts * 1e3), timeZone) : undefined,
      padding: [8, hasY2 ? 8 : 12, 0, 0],
      scales,
      axes,
      series: [
        {},
        ...seriesRef.current.map((s, i) => ({
          label: s.name,
          scale: s.axis ?? 'y',
          stroke: colors[i],
          fill: s.fill ? translucentFill(colors[i], 0.14) : undefined,
          dash: s.dash,
          width: 1.7,
          points: { show: s.showPoints ?? false, size: 4 },
        })),
      ],
      hooks: {
        setCursor: [
          u => {
            const idx = u.cursor.idx;
            if (idx == null || u.cursor.left == null || u.cursor.left < 0) {
              setHover(null);
              return;
            }
            const dpr = window.devicePixelRatio || 1;
            const plotLeft = u.bbox.left / dpr;
            const plotTop = u.bbox.top / dpr;
            setHover({
              idx,
              left: plotLeft + (u.cursor.left ?? 0),
              top: plotTop + Math.max(0, u.cursor.top ?? 0),
            });
          },
        ],
      },
    };
    const instance = new uPlot(options, dataRef.current as uPlot.AlignedData, element);
    setOverlay(instance.over);
    uPlotRef.current = { instance, data: dataRef.current, start: rangeRef.current.start, end: rangeRef.current.end };

    const observer = new ResizeObserver(() => instance.setSize({ width: Math.max(element.clientWidth, 100), height }));
    observer.observe(element);
    return () => {
      observer.disconnect();
      instance.destroy();
      uPlotRef.current = null;
    };
  }, [palette, seriesKey, unit, y2Unit, timeZone, height, i18n.language, syncKey, hasY2, y2Min, y2Max]);

  useEffect(() => {
    const current = uPlotRef.current;
    if (!current) return;
    if (current.data === data && current.start === range.start && current.end === range.end) return;
    current.data = data;
    current.start = range.start;
    current.end = range.end;
    current.instance.setData(data as uPlot.AlignedData);
  }, [data, range.start, range.end]);

  useEffect(() => {
    const current = uPlotRef.current;
    if (!current) return;
    for (let i = 0; i < series.length; i += 1) {
      current.instance.setSeries(i + 1, { show: !hiddenIndices.has(i) });
    }
  }, [palette, hiddenIndices, series.length]);

  const toggleSeries = (idx: number, e: MouseEvent) => {
    if (series.length <= 1) return;
    const soloMode = e.altKey || e.shiftKey || e.detail >= 2;
    setHiddenIndices(prev => {
      if (soloMode) {
        const onlyThisVisible = prev.size === series.length - 1 && !prev.has(idx);
        if (onlyThisVisible) return new Set();
        const next = new Set<number>();
        for (let i = 0; i < series.length; i += 1) if (i !== idx) next.add(i);
        return next;
      }
      const next = new Set(prev);
      if (next.has(idx)) next.delete(idx);
      else if (next.size < series.length - 1) next.add(idx);
      else return new Set();
      return next;
    });
  };

  const safeHover = hover !== null && hover.idx < data[0].length ? hover.idx : null;
  const hoverX = safeHover === null ? undefined : data[0][safeHover];

  const tooltipItems = useMemo(() => {
    if (safeHover === null) return [];
    const items: { idx: number; name: string; value: number; unit: string; color: string }[] = [];
    for (let i = 0; i < series.length; i += 1) {
      if (hiddenIndices.has(i)) continue;
      const val = data[i + 1]?.[safeHover];
      if (val === null || val === undefined) continue;
      const s = series[i];
      items.push({
        idx: i,
        name: s.name,
        value: val,
        unit: s.axis === 'y2' && y2Unit ? y2Unit : unit,
        color: resolvedColors[i] ?? `var(--color-series-${(i % 6) + 1})`,
      });
    }
    items.sort((a, b) => Math.abs(b.value) - Math.abs(a.value));
    return items;
  }, [safeHover, series, data, hiddenIndices, y2Unit, unit, resolvedColors]);

  const hostWidth = host.current?.clientWidth ?? 320;
  const flipLeft = hover !== null && hover.left > hostWidth * 0.58;

  return (
    <div className="px-3 pb-3 pt-2">
      <div className="relative" onMouseLeave={() => setHover(null)}>
        <div
          ref={host}
          role="img"
          aria-label={t('metrics.chartLabel', { title, count: series.length })}
          className="chart-wipe w-full cursor-crosshair"
          style={{ height }}
        />
        {overlay && createPortal(
          <RangePick source={selection?.source ?? `series:${subject ?? ''}:${title}`}
            capture={selection?.capture} filters={selection?.filters} unit={selection ? unit : undefined}
            title={[subject, title].filter(Boolean).join(' · ')} timeZone={timeZone} style={{ inset: 0 }}
            start={range.start * 1000} end={range.end * 1000}
            samples={(from, to) => series.flatMap((item, i) => hiddenIndices.has(i) ? [] : item.points
              .filter(([ms]) => ms >= from && ms <= to)
              .map(([at, value]) => ({ at, value, series: item.name || title, unit: item.axis === 'y2' && y2Unit ? y2Unit : unit })))}
            zoom={onZoom && ((from, to) => onZoom({ start: Math.floor(from / 1000), end: Math.ceil(to / 1000) }))}
            summarize={(from, to) => {
              const lines: string[] = [];
              let omitted = 0;
              for (const [i, item] of series.entries()) {
                if (hiddenIndices.has(i)) continue;
                if (lines.length === maxTooltipItems) {
                  if (item.points.some(([ms, value]) => ms >= from && ms <= to && Number.isFinite(value))) omitted++;
                  continue;
                }
                const points = item.points.filter(([ms]) => ms >= from && ms <= to);
                const values = points.flatMap(([, v]) => v != null && Number.isFinite(v) ? [v] : []);
                if (!values.length) continue;
                const format = (v: number) => formatUnit(v, item.axis === 'y2' && y2Unit ? y2Unit : unit);
                const last = points.at(-1)?.[1];
                const stats = t('traffic.summary', { valid: values.length, count: points.length,
                  low: format(Math.min(...values)), high: format(Math.max(...values)), last: last != null && Number.isFinite(last) ? format(last) : '—' });
                lines.push(`${item.name} · ${stats}`);
              }
              if (omitted) lines.push(`+${omitted}`);
              return lines.join('\n');
            }}
          />, overlay)}
        {hover !== null && hoverX != null && tooltipItems.length > 0 && (
          <div
            role="tooltip"
            className="pointer-events-none absolute z-20 w-56 rounded-lg border border-line-strong bg-panel/95 px-2.5 py-2 text-[11px] shadow-float backdrop-blur-sm"
            style={{
              top: Math.max(4, Math.min(hover.top - 12, Math.max(8, height - 110))),
              ...(flipLeft ? { right: Math.max(8, hostWidth - hover.left + 12) } : { left: Math.min(hover.left + 12, Math.max(8, hostWidth - 232)) }),
            }}
          >
            <p className="mb-1 border-b border-line pb-1 font-mono text-[10px] text-dim tabular-nums">
              {formatTime(hoverX * 1000, timeZone, 'date')}
            </p>
            <ul className="space-y-0.5">
              {tooltipItems.slice(0, maxTooltipItems).map(item => (
                <li key={item.idx} className="flex items-center justify-between gap-2 leading-4">
                  <span className="flex min-w-0 items-center gap-1.5 text-muted">
                    <span aria-hidden className="size-2 shrink-0 rounded-full" style={{ background: item.color }} />
                    <span className="truncate">{item.name}</span>
                  </span>
                  <span className="shrink-0 font-mono font-medium text-fg tabular-nums">
                    {formatUnit(item.value, item.unit)}
                  </span>
                </li>
              ))}
            </ul>
            {tooltipItems.length > maxTooltipItems && (
              <p className="mt-1 text-[10px] text-dim">+{tooltipItems.length - maxTooltipItems}</p>
            )}
          </div>
        )}
      </div>
      {hoverX != null && (
        <p className="mt-1 text-[11px] leading-4 tabular-nums text-dim">
          {formatTime(hoverX * 1000, timeZone, 'date')}
        </p>
      )}
      {legend && (
        <ul className={`flex max-h-[72px] flex-wrap content-start items-start gap-x-3 gap-y-0.5 overflow-y-auto text-[11px] leading-4 text-muted ${series.length <= 1 ? 'min-h-6' : 'min-h-[36px]'}`}>
          {series.map((s, i) => {
            const value = safeHover === null ? undefined : data[i + 1]?.[safeHover];
            const hidden = hiddenIndices.has(i);
            const swatch = resolvedColors[i] ?? `var(--color-series-${(i % 6) + 1})`;
            const sUnit = s.axis === 'y2' && y2Unit ? y2Unit : unit;
            return (
              <li key={`${i}-${s.name}`} className="flex min-w-0 max-w-full items-center">
                <Tooltip content={series.length > 1 ? `${s.name} · ${t('metrics.legendHint')}` : s.name}>
                  <button
                    type="button"
                    onClick={e => toggleSeries(i, e)}
                    className={`flex min-w-0 items-center gap-1.5 rounded px-1 py-0.5 text-left transition-opacity hover:bg-panel-2 ${
                      hidden ? 'opacity-35 line-through' : ''
                    } ${series.length > 1 ? 'cursor-pointer' : 'cursor-default'}`}
                  >
                    {s.dash ? (
                      <span
                        aria-hidden
                        className="h-0 w-3.5 shrink-0 border-t-2 border-dashed"
                        style={{ borderColor: swatch }}
                      />
                    ) : (
                      <span
                        aria-hidden
                        className="h-2 w-3.5 shrink-0 rounded-sm"
                        style={{ background: swatch }}
                      />
                    )}
                    <span className="truncate">{s.name}</span>
                    {safeHover !== null && !hidden && (
                      <span className="shrink-0 font-medium tabular-nums text-fg">
                        {value == null ? '—' : formatUnit(value, sUnit)}
                      </span>
                    )}
                  </button>
                </Tooltip>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
