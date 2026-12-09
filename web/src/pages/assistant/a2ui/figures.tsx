import { ArrowDownRight, ArrowUpRight } from 'lucide-react';
import { useId, useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { seriesName } from '../../telemetry/metricsApi';
import { chartRanges, lastValue, useSeries } from './ChartView';

/** Status tones as the model writes them, and their ink. */
export type FigureTone = 'good' | 'warn' | 'bad' | 'neutral';

/** The change pill: the tone's own soft fill, so the movement carries the color, not the figure. */
const deltaPill: Record<FigureTone, string> = {
  good: 'bg-ok-soft text-ok',
  warn: 'bg-warn-soft text-warn',
  bad: 'bg-bad-soft text-bad-text',
  neutral: 'bg-panel-2 text-muted',
};

export const figureInk: Record<FigureTone, string> = {
  good: 'var(--color-ok)',
  warn: 'var(--color-warn)',
  bad: 'var(--color-bad)',
  neutral: 'var(--color-accent-fg)',
};

/** A number as an operations figure reads: a few significant digits, thousands grouped. */
export function figure(value: number): string {
  const abs = Math.abs(value);
  const digits = abs >= 100 ? 0 : abs >= 10 ? 1 : 2;
  return value.toLocaleString(undefined, { maximumFractionDigits: digits });
}

type Range = keyof typeof chartRanges;

export interface SparklineProps {
  label?: string;
  query?: string;
  range?: Range;
  values?: number[];
  unit?: string;
  tone?: FigureTone;
}

/** The path of a line through `values`, scaled into a width × height box, and the area under it. */
export function sparkPath(values: number[], width: number, height: number): { line: string; area: string } | null {
  if (values.length < 2) return null;
  const min = Math.min(...values);
  const max = Math.max(...values);
  const span = max - min || 1;
  const top = 2;
  const bottom = 6;
  const pts = values.map((v, i) => [(i / (values.length - 1)) * width, top + (1 - (v - min) / span) * (height - top - bottom)] as const);
  const line = pts.map(([x, y], i) => `${i === 0 ? 'M' : 'L'}${x.toFixed(1)},${y.toFixed(1)}`).join('');
  return { line, area: `${line}L${width},${height}L0,${height}Z` };
}

/** A figure with its recent trend: the latest value, the change over the window, and a small line. */
export function Sparkline(props: SparklineProps) {
  const { t } = useTranslation('assistant');
  const gradient = useId();
  const live = !props.values?.length;
  const result = useSeries(props.query, props.range, live);
  const values = useMemo(() => {
    if (!live) return props.values ?? [];
    const first = result.data?.items[0];
    return (first?.points ?? []).flatMap(p => (p[1] === null ? [] : [p[1]]));
  }, [live, props.values, result.data]);
  const path = sparkPath(values, 120, 40);
  const latest = values.at(-1);
  const change = values.length > 1 && values[0] !== 0 ? ((values[values.length - 1] - values[0]) / Math.abs(values[0])) * 100 : null;
  const ink = figureInk[props.tone ?? 'neutral'];

  const tinted = props.tone && props.tone !== 'neutral';
  const pill = tinted ? deltaPill[props.tone!] : 'bg-panel-2 text-muted';

  // Narrow cells stack the figure over its line; a wide cell (a phone's single column) puts them side by side.
  return (
    <div data-tile className="@container min-w-[8.5rem] flex-[1_1_10rem] rounded-xl border border-panel-2 bg-bg/50 px-3 py-2.5">
      <div className="flex flex-col gap-1 @min-[18rem]:flex-row @min-[18rem]:items-center @min-[18rem]:gap-4">
        <div className="flex min-w-0 flex-col gap-0.5 @min-[18rem]:flex-1">
          {props.label && <span className="truncate text-xs text-muted">{props.label}</span>}
          <div className="flex items-center gap-2">
            <span className="picus-a2ui-figure text-[22px] font-semibold leading-7 tracking-tight tabular-nums text-fg">
              {latest === undefined ? (live && result.isPending ? '…' : '—') : figure(latest)}
              {latest !== undefined && props.unit && <span className="ml-0.5 text-[13px] font-normal tracking-normal text-muted">{props.unit}</span>}
            </span>
            {change !== null && Math.abs(change) >= 0.5 && (
              <span className={`flex items-center rounded-full px-1.5 py-px text-[11px] font-medium tabular-nums ${pill}`}>
                {change > 0 ? <ArrowUpRight size={11} aria-hidden /> : <ArrowDownRight size={11} aria-hidden />}
                {figure(Math.abs(change))}%
              </span>
            )}
          </div>
        </div>
        {path ? (
          <svg viewBox="0 0 120 40" preserveAspectRatio="none" className="h-10 w-full overflow-visible @min-[18rem]:w-28 @min-[18rem]:shrink-0" aria-hidden>
            <defs>
              <linearGradient id={gradient} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor={ink} stopOpacity="0.24" />
                <stop offset="100%" stopColor={ink} stopOpacity="0" />
              </linearGradient>
            </defs>
            <path d={path.area} fill={`url(#${gradient})`} />
            <path d={path.line} fill="none" stroke={ink} strokeWidth="1.5" strokeLinejoin="round" strokeLinecap="round" vectorEffect="non-scaling-stroke" />
          </svg>
        ) : (
          <span className="h-10 text-[11px] leading-10 text-dim">{live && result.isError ? t('a2ui.chartFailed', { error: result.error.message }) : live && result.isPending ? '' : t('a2ui.chartEmpty')}</span>
        )}
      </div>
    </div>
  );
}

export interface BarListItem {
  label: string;
  value: number;
  hint?: string;
  tone?: FigureTone;
}

export interface BarListProps {
  title?: string;
  unit?: string;
  items?: BarListItem[];
  query?: string;
  legend?: string;
  limit?: number;
  max?: number;
  tone?: FigureTone;
}

/** Decimal places a figure needs at most (two), so a list's figures line up on one precision. */
function decimals(value: number): number {
  const abs = Math.abs(value);
  if (Number.isInteger(value) || abs >= 100) return 0;
  return abs >= 10 ? 1 : 2;
}

/** The rows a bar list shows: its own items or each series' latest value, largest first. */
export function barRows(props: BarListProps, series: { labels: Record<string, string>; points: [number, number | null][] }[] | null): BarListItem[] {
  const rows = props.items?.length
    ? props.items
    : (series ?? []).flatMap(s => {
        const value = lastValue(s.points);
        return value === null ? [] : [{ label: seriesName(props.legend ?? '', s.labels), value }];
      });
  return [...rows].sort((a, b) => b.value - a.value).slice(0, Math.min(Math.max(props.limit ?? 8, 1), 20));
}

/** A ranking: one row per item with a bar in proportion to the largest, as for the busiest hosts. */
export function BarList(props: BarListProps) {
  const { t } = useTranslation('assistant');
  const live = !props.items?.length;
  const result = useSeries(props.query, '15m', live);
  const rows = barRows(props, live ? (result.data?.items ?? []) : null);
  // A percentage is drawn against 100, so 86 % does not read as full; anything else against the largest.
  const percent = props.unit?.trim() === '%';
  const top = props.max ?? (percent ? 100 : Math.max(...rows.map(r => r.value), 0));
  const digits = Math.max(0, ...rows.map(r => decimals(r.value)));

  return (
    <div className="flex min-w-[14rem] flex-[1_1_16rem] flex-col gap-2 rounded-xl border border-panel-2 bg-bg/45 px-3 py-2.5">
      {props.title && <span className="text-xs font-medium text-muted">{props.title}</span>}
      {rows.length === 0 ? (
        <p className="m-0 py-3 text-center text-xs text-dim">
          {live && result.isPending ? '…' : live && result.isError ? t('a2ui.chartFailed', { error: result.error.message }) : t('a2ui.chartEmpty')}
        </p>
      ) : (
        <ol className="m-0 flex list-none flex-col gap-1.5 p-0">
          {rows.map((row, index) => {
            const tone = row.tone ?? props.tone ?? 'neutral';
            const width = top > 0 ? Math.max(1.5, Math.min(100, (row.value / top) * 100)) : 0;
            return (
              <li key={index} className="flex items-center gap-3 text-[13px] leading-5">
                <span className="relative flex h-7 min-w-0 flex-1 items-center overflow-hidden rounded-md px-2">
                  <span
                    aria-hidden
                    className="absolute inset-y-0 left-0 rounded-md transition-[width] duration-500 ease-out"
                    style={{ width: `${width}%`, background: `color-mix(in oklab, ${figureInk[tone]} ${tone === 'neutral' ? 16 : 20}%, transparent)` }}
                  />
                  <span className="relative min-w-0 truncate text-fg" title={row.label}>
                    {row.label}
                    {row.hint && <span className="ml-1.5 text-xs text-dim">{row.hint}</span>}
                  </span>
                </span>
                <span className="w-16 shrink-0 text-right font-medium tabular-nums text-fg">
                  {row.value.toLocaleString(undefined, { minimumFractionDigits: digits, maximumFractionDigits: digits })}
                  {props.unit && <span className="ml-0.5 text-xs font-normal text-muted">{props.unit}</span>}
                </span>
              </li>
            );
          })}
        </ol>
      )}
    </div>
  );
}
