import { ArrowDownRight, ArrowUpRight } from 'lucide-react';
import { useId } from 'react';
import { useTranslation } from 'react-i18next';
import { Tooltip } from '../../../ui/Tooltip';
import { seriesName } from '../../telemetry/metricsApi';
import { lastValue } from './ChartView';
import { chartRanges, SnapshotNote, type Snapshot } from './evidence';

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
export function Sparkline({ evidence, ...props }: SparklineProps & { evidence?: Snapshot }) {
  const { t } = useTranslation('assistant');
  const gradient = useId();
  const values = props.values ?? evidence?.items[0].points.flatMap(([, v]) => v === null ? [] : [v]) ?? [];
  const path = sparkPath(values, 120, 40);
  const latest = values.at(-1);
  const change = values.length > 1 && values[0] !== 0 ? ((values[values.length - 1] - values[0]) / Math.abs(values[0])) * 100 : null;
  const ink = figureInk[props.tone ?? 'neutral'];

  const tinted = props.tone && props.tone !== 'neutral';
  const pill = tinted ? deltaPill[props.tone!] : 'bg-panel-2 text-muted';

  // Narrow cells stack the figure over its line; a wide cell (a phone's single column) puts them side by side.
  return (
    <div data-tile className="@container min-w-[8.5rem] flex-none [a2ui-basic-row>*>&]:flex-[1_1_10rem] rounded-xl border border-panel-2 bg-bg/50 px-3 py-2.5">
      <div className="flex flex-col gap-1 @min-[18rem]:flex-row @min-[18rem]:items-center @min-[18rem]:gap-4">
        <div className="flex min-w-0 flex-col gap-0.5 @min-[18rem]:flex-1">
          {props.label && <span className="text-xs text-muted [overflow-wrap:anywhere]">{props.label}</span>}
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span className="picus-a2ui-figure [overflow-wrap:anywhere] text-[22px] font-semibold leading-7 tracking-tight tabular-nums text-fg">
              {latest === undefined ? '—' : figure(latest)}
              {latest !== undefined && props.unit && <span className="ml-0.5 text-[13px] font-normal tracking-normal text-muted">{props.unit}</span>}
            </span>
            {change !== null && Math.abs(change) >= 0.5 && (
              <span className={`flex items-center rounded-full px-1.5 py-px text-[11px] font-medium tabular-nums ${pill}`}>
                {change > 0 ? <ArrowUpRight size={11} aria-hidden /> : <ArrowDownRight size={11} aria-hidden />}
                <span className="sr-only">{change > 0 ? '+' : '−'}</span>{figure(Math.abs(change))}%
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
        ) : latest !== undefined && <span className="text-xs text-dim">{t('a2ui.singleValue')}</span>}
      </div>
      {props.query && <SnapshotNote evidence={evidence} />}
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
  range?: Range;
  legend?: string;
  limit?: number;
  max?: number;
  tone?: FigureTone;
}

/** Decimal places a figure needs at most (two), so a list's figures line up on one precision. */
function decimals(value: number): number {
  if (Number.isInteger(value)) return 0;
  return Number.isInteger(value * 10) ? 1 : 2;
}

/** The rows a bar list shows: its own items or each series' latest value, largest first. */
export function barRows(props: BarListProps, series: { labels: Record<string, string>; points: [number, number | null][] }[] | null): BarListItem[] {
  const rows = props.items?.length
    ? props.items
    : (series ?? []).flatMap(s => {
        const value = lastValue(s.points);
        return value === null ? [] : [{ label: seriesName(props.legend ?? '', s.labels), value }];
      });
  return [...rows].sort((a, b) => b.value - a.value).slice(0, props.limit ?? 8);
}

/** A ranking: one row per item with a bar in proportion to the largest, as for the busiest hosts. */
export function BarList({ evidence, ...props }: BarListProps & { evidence?: Snapshot }) {
  const { t } = useTranslation('assistant');
  const rows = barRows(props, evidence?.items ?? null);
  const total = props.items?.length ?? evidence?.items.length ?? 0;
  // A percentage is drawn against 100, so 86 % does not read as full; anything else against the largest.
  const percent = props.unit?.trim() === '%';
  const top = props.max ?? (percent ? 100 : Math.max(...rows.map(r => r.value), 0));
  const digits = Math.max(0, ...rows.map(r => decimals(r.value)));

  return (
    <div className="@container flex min-w-[min(14rem,100%)] flex-none [a2ui-basic-row>*>&]:flex-[1_1_16rem] flex-col gap-2 rounded-xl border border-panel-2 bg-bg/45 px-3 py-2.5">
      {props.title && <span className="text-[13px] font-medium text-fg">{props.title}</span>}
      {rows.length > 0 && (
        <ol className="m-0 grid list-none grid-cols-[minmax(0,1fr)_auto] gap-x-3 gap-y-1 p-0 @min-[24rem]:grid-cols-[minmax(0,30%)_minmax(0,1fr)_auto]">
          {rows.map((row, index) => {
            const tone = row.tone ?? props.tone ?? 'neutral';
            const width = top > 0 ? Math.max(0, Math.min(100, (row.value / top) * 100)) : 0;
            return (
              <Tooltip key={index} content={
                <span className="[overflow-wrap:anywhere]">{row.label}{row.hint && <span className="ml-1.5 text-muted">{row.hint}</span>}</span>
              }>
                <li tabIndex={0} className="col-span-full grid grid-cols-subgrid items-center gap-y-1 rounded-md px-1.5 py-1 text-[13px] leading-5 hover:bg-panel-2/50 focus-visible:bg-panel-2/50">
                  <span className="truncate text-fg">{row.label}</span>
                  <span aria-hidden className="col-span-full row-start-2 h-1.5 overflow-hidden rounded-full bg-panel-2 @min-[24rem]:col-span-1 @min-[24rem]:row-auto @min-[24rem]:h-2">
                    <span className="block h-full rounded-full motion-safe:transition-[width]" style={{ width: `${width}%`, background: figureInk[tone] }} />
                  </span>
                  <span className="text-right font-medium tabular-nums text-fg">
                    {row.value.toLocaleString(undefined, { minimumFractionDigits: digits, maximumFractionDigits: digits })}
                    {props.unit && <span className="ml-0.5 text-xs font-normal text-muted">{props.unit}</span>}
                  </span>
                </li>
              </Tooltip>
            );
          })}
        </ol>
      )}
      {total > rows.length && <span className="text-xs text-dim">{t('a2ui.topRows', { shown: rows.length, total })}</span>}
      {props.query && <SnapshotNote evidence={evidence} />}
    </div>
  );
}
