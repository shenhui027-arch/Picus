import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import uPlot from 'uplot';
import 'uplot/dist/uPlot.min.css';
import { Tooltip } from '../../ui';
import { formatTime, formatUnit, useSiteTimezone, type TimeRange } from './common';

export interface ChartSeries {
  name: string;
  /** [Unix milliseconds, value]; null draws a gap. */
  points: [number, number | null][];
}

const seriesColorCount = 6;

/** Reads a design token at draw time: canvas cannot use Tailwind classes, and the tokens stay the only place colors live. */
function token(name: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
}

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

export function TimeSeriesChart({ title, series, unit, range, height = 150 }: { title: string; series: ChartSeries[]; unit: string; range: TimeRange; height?: number }) {
  const { t, i18n } = useTranslation('telemetry');
  const timeZone = useSiteTimezone();
  const host = useRef<HTMLDivElement>(null);
  const [hover, setHover] = useState<number | null>(null);
  const data = useMemo(() => align(series), [series]);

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
        x: { time: true, range: () => [range.start, range.end] },
        y: unit === 'percent' ? { range: [0, 100] } : { range: (_u, _min, max) => [0, max > 0 ? max * 1.1 : 1] },
      },
      axes: [
        { ...axisDefaults, grid: { show: false }, size: 28, values: (_u, ticks) => ticks.map(t => formatTime(t * 1000, timeZone, 'minute')) },
        {
          ...axisDefaults,
          // Wide enough for the longest label so values like "1023.9 MB/s" are not clipped.
          size: (_u, values) => Math.max(44, ...(values ?? []).map(v => v.length * 7 + 20)),
          values: (_u, ticks) => ticks.map(t => formatUnit(t, unit)),
        },
      ],
      series: [
        {},
        ...series.map((s, i) => ({ label: s.name, stroke: token(`--color-series-${(i % seriesColorCount) + 1}`), width: 1.6, points: { show: false } })),
      ],
      hooks: { setCursor: [u => setHover(u.cursor.idx ?? null)] },
    };
    const instance = new uPlot(options, data as uPlot.AlignedData, element);

    const observer = new ResizeObserver(() => instance.setSize({ width: Math.max(element.clientWidth, 100), height }));
    observer.observe(element);
    return () => {
      observer.disconnect();
      instance.destroy();
    };
    // The language is a dependency because tick labels are formatted once, at build time. Rebuilding is cheap at a few hundred points and keeps colors, names and scales in sync.
  }, [data, series, unit, range.start, range.end, timeZone, height, i18n.language]);

  const hoverX = hover === null ? undefined : data[0][hover];
  return (
    <div className="px-3 pb-3 pt-2">
      <div ref={host} role="img" aria-label={t('metrics.chartLabel', { title, count: series.length })} onMouseLeave={() => setHover(null)} className="w-full" style={{ height }} />
      <p className="mt-1 h-4 text-[11px] leading-4 tabular-nums text-dim">{hoverX == null ? '' : formatTime(hoverX * 1000, timeZone, 'date')}</p>
      <ul className="flex max-h-[72px] flex-wrap gap-x-4 gap-y-0.5 overflow-y-auto text-[11px] leading-4 text-muted">
        {series.map((s, i) => {
          const value = hover === null ? undefined : data[i + 1][hover];
          return (
            <li key={`${i}-${s.name}`} className="flex min-w-0 max-w-full items-center gap-1.5">
              <span aria-hidden className="h-2 w-3.5 shrink-0 rounded-sm" style={{ background: `var(--color-series-${(i % seriesColorCount) + 1})` }} />
              <Tooltip content={s.name}><span className="truncate">{s.name}</span></Tooltip>
              {hover !== null && <span className="shrink-0 font-medium tabular-nums text-fg">{value == null ? '—' : formatUnit(value, unit)}</span>}
            </li>
          );
        })}
      </ul>
    </div>
  );
}
