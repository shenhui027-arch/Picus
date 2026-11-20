import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import uPlot from 'uplot';
import 'uplot/dist/uPlot.min.css';
import { formatTime, formatUnit, useSiteTimezone, type TimeRange } from './common';

interface ChartSeries {
  name: string;
  /** [Unix milliseconds, value]; null draws a gap. */
  points: [number, number | null][];
}

const seriesColorCount = 6;

/** Reads a design token at draw time: canvas cannot use Tailwind classes, and the tokens stay the only place colors live. */
function token(name: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
}

function yRange(unit: string, min: number | null, max: number | null): [number, number] {
  if (unit === 'percent') {
    return [min !== null && min < 0 ? min * 1.1 : 0, max !== null && max > 100 ? max * 1.05 : 100];
  }
  const lo = min ?? 0;
  const hi = max ?? 0;
  if (lo >= 0) return [0, hi > 0 ? hi * 1.1 : 1];
  if (hi <= 0) return [lo < 0 ? lo * 1.1 : -1, 0];
  const pad = (hi - lo) * 0.1;
  return [lo - pad, hi + pad];
}

const countSteps = [1, 2, 5].flatMap(step => [1, 10, 100, 1e3, 1e4, 1e5, 1e6, 1e7, 1e8, 1e9].map(scale => step * scale)).sort((a, b) => a - b);

/**
 * uPlot wants one shared x column. Series may be sampled at slightly different instants, so take
 * the union of all timestamps (in seconds, which is what uPlot's time scale expects) and leave
 * null where a series has no sample.
 */
function align(series: ChartSeries[]): (number | null)[][] {
  const stamps = new Set<number>();
  for (const s of series) for (const [ms] of s.points) stamps.add(ms / 1000);
  const xs = [...stamps].sort((a, b) => a - b);
  const index = new Map(xs.map((x, i) => [x, i]));
  const columns = series.map(s => {
    const column = new Array<number | null>(xs.length).fill(null);
    for (const [ms, value] of s.points) column[index.get(ms / 1000)!] = value;
    return column;
  });
  return [xs, ...columns];
}

/** `legend` false leaves out the series list (a single series its caption already names). */
export function TimeSeriesChart({ title, series, unit, range, height = 150, legend = true }: { title: string; series: ChartSeries[]; unit: string; range: TimeRange; height?: number; legend?: boolean }) {
  const { t, i18n } = useTranslation('telemetry');
  const timeZone = useSiteTimezone();
  const host = useRef<HTMLDivElement>(null);
  const [hover, setHover] = useState<number | null>(null);
  const data = useMemo(() => align(series), [series]);
  const seriesKey = useMemo(() => `${series.length}:${series.map(s => s.name).join('\0')}`, [series]);
  const rangeRef = useRef(range);
  const dataRef = useRef(data);
  const seriesRef = useRef(series);
  rangeRef.current = range;
  dataRef.current = data;
  seriesRef.current = series;
  const uPlotRef = useRef<{ instance: uPlot; data: (number | null)[][]; start: number; end: number } | null>(null);

  useEffect(() => {
    const element = host.current;
    if (!element) return;
    const line = token('--color-line-strong');
    const grid = token('--color-panel-2');
    const text = token('--color-dim');
    const font = `11px ${getComputedStyle(element).fontFamily}`;
    const axisDefaults = { stroke: text, font, ticks: { stroke: line, width: 1 }, grid: { stroke: grid, width: 1, dash: [3, 4] } };

    const options: uPlot.Options = {
      width: Math.max(element.clientWidth, 100),
      height,
      legend: { show: false },
      cursor: { drag: { x: false, y: false }, points: { size: 6 } },
      // Tick positions follow the site's time zone, not the browser's.
      tzDate: timeZone ? ts => uPlot.tzDate(new Date(ts * 1e3), timeZone) : undefined,
      padding: [8, 12, 0, 0],
      scales: {
        x: { time: true, range: () => [rangeRef.current.start, rangeRef.current.end] },
        y: { range: (_u, min, max) => yRange(unit, min, max) },
      },
      axes: [
        { ...axisDefaults, grid: { show: false }, size: 28, values: (_u, ticks) => ticks.map(tick => formatTime(tick * 1000, timeZone, 'minute')) },
        {
          ...axisDefaults,
          // Wide enough for the longest label so values like "1023.9 MB/s" are not clipped.
          size: (_u, values) => Math.max(44, ...(values ?? []).map(v => v.length * 7 + 20)),
          // A count has no fractions: whole-number steps keep two ticks from reading the same.
          ...(unit === 'count' && { incrs: countSteps }),
          values: (_u, ticks) => ticks.map(tick => formatUnit(tick, unit)),
        },
      ],
      series: [
        {},
        ...seriesRef.current.map((s, i) => ({ label: s.name, stroke: token(`--color-series-${(i % seriesColorCount) + 1}`), width: 1.6, points: { show: false } })),
      ],
      hooks: { setCursor: [u => setHover(u.cursor.idx ?? null)] },
    };
    const instance = new uPlot(options, dataRef.current as uPlot.AlignedData, element);
    uPlotRef.current = { instance, data: dataRef.current, start: rangeRef.current.start, end: rangeRef.current.end };

    const observer = new ResizeObserver(() => instance.setSize({ width: Math.max(element.clientWidth, 100), height }));
    observer.observe(element);
    return () => {
      observer.disconnect();
      instance.destroy();
      uPlotRef.current = null;
    };
  }, [seriesKey, unit, timeZone, height, i18n.language]);

  useEffect(() => {
    const current = uPlotRef.current;
    if (!current) return;
    if (current.data === data && current.start === range.start && current.end === range.end) return;
    current.data = data;
    current.start = range.start;
    current.end = range.end;
    current.instance.setData(data as uPlot.AlignedData);
  }, [data, range.start, range.end]);

  const safeHover = hover !== null && hover < data[0].length ? hover : null;
  const hoverX = safeHover === null ? undefined : data[0][safeHover];
  return (
    <div className="px-3 pb-3 pt-2">
      <div ref={host} role="img" aria-label={t('metrics.chartLabel', { title, count: series.length })} onMouseLeave={() => setHover(null)} className="w-full" style={{ height }} />
      <p className="mt-1 h-4 text-[11px] leading-4 tabular-nums text-dim">{hoverX == null ? '' : formatTime(hoverX * 1000, timeZone, 'date')}</p>
      {legend && <ul className="flex max-h-[72px] flex-wrap gap-x-4 gap-y-0.5 overflow-y-auto text-[11px] leading-4 text-muted">
        {series.map((s, i) => {
          const value = safeHover === null ? undefined : data[i + 1][safeHover];
          return (
            <li key={`${i}-${s.name}`} className="flex min-w-0 max-w-full items-center gap-1.5">
              <span aria-hidden className="h-2 w-3.5 shrink-0 rounded-sm" style={{ background: `var(--color-series-${(i % seriesColorCount) + 1})` }} />
              <span className="truncate" title={s.name}>{s.name}</span>
              {safeHover !== null && <span className="shrink-0 font-medium tabular-nums text-fg">{value == null ? '—' : formatUnit(value, unit)}</span>}
            </li>
          );
        })}
      </ul>}
    </div>
  );
}
