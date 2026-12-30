import { drawRecord } from './drawing';
import { ArrowDownRight, ArrowUpRight, ChevronDown } from 'lucide-react';
import { useContext, useId, useLayoutEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Tooltip } from '../ui/Tooltip';
import { bindRangeGesture } from '../ui/rangeGesture';
import { figureTarget, useFigureRows } from './figureTarget';
import { useLinkedFigure, useLinkedRows } from './linked';
import { useCrossHighlight } from './crossHighlight';
import { useFigureSelection } from './useFigureSelection';
import { sampleRange, sampleTimes } from '../ui/chart/sampleRange';
import { seriesSampling } from '../ui/chart/seriesSampling';
import { lastValue } from './evidence';
import { formatClock, formatNumber, formatPercent } from '../lib/format';
import { HasDetailTable, LayoutContext, useA2uiReply, usePanelState } from './context';
import { useSource } from './source';
import { exactReading, reportUnit, statReading } from './format';
import { chartRanges, snapshotSeriesName, SnapshotNote, SourceNote, type Snapshot } from './evidence';
import { useCountUp } from './useCountUp';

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
  neutral: 'var(--picus-figure-neutral)',
};

/** A number as an operations figure reads: a few significant digits, thousands grouped. */
export function figure(value: number): string {
  const abs = Math.abs(value);
  if (abs > 0 && abs < 0.01) return formatNumber(value, { maximumSignificantDigits: 3 });
  const digits = abs >= 100 ? 0 : abs >= 10 ? 1 : 2;
  return formatNumber(value, { maximumFractionDigits: digits });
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
export function sparkPath(
  values: number[],
  width: number,
  height: number,
  evidence?: Snapshot,
  sampling = evidence && seriesSampling(evidence.items[0]),
): { line: string; area: string; end: { x: number; y: number } | null; coords: ({ x: number; y: number } | null)[] } | null {
  if (values.length < 2) return null;
  const min = Math.min(...values);
  const span = Math.max(...values) - min || 1;
  const points = evidence?.items[0].points ?? values.map((v, i) => [i, v] as const);
  const start = evidence ? evidence.start * 1000 : 0;
  const duration = evidence ? (evidence.end - evidence.start) * 1000 : values.length - 1;
  let line = '';
  let area = '';
  let first = '';
  const coords: ({ x: number; y: number } | null)[] = [];
  for (const [i, [t, v]] of points.entries()) {
    if (v === null) {
      coords.push(null);
      continue;
    }
    const nx = (t - start) / duration * width;
    const ny = 2 + (1 - (v - min) / span) * (height - 8);
    coords.push({ x: nx, y: ny });
    const x = nx.toFixed(1);
    const y = ny.toFixed(1);
    const segment = `${first ? 'L' : 'M'}${x},${y}`;
    line += segment;
    area += segment;
    // Close each observed run independently, including isolated samples.
    if (points[i + 1]?.[1] == null || sampling?.breakAfter.has(i)) {
      if (!first) line += 'l0,0';
      area += `L${x},${height}L${first || x},${height}Z`;
      first = '';
    } else if (!first) {
      first = x;
    }
  }
  const end = coords.at(-1) ?? null;
  return { line, area, end, coords };
}

/** A figure with its recent trend: the latest value, the change over the window, and a small line. */
export function Sparkline({ componentId = '', evidence, ...props }: SparklineProps & { componentId?: string; evidence?: Snapshot }) {
  const { t } = useTranslation('assistant');
  const gradient = useId();
  const { timezone, streamed } = useA2uiReply();
  const [hover, setHover] = useState<number | null>(null);
  const [focus, setFocus] = useState<number | null>(null);
  const values = props.values ?? evidence?.items[0].points.flatMap(([, v]) => v === null ? [] : [v]) ?? [];
  const sampling = evidence && seriesSampling(evidence.items[0]);
  const path = sparkPath(values, 120, 40, evidence, sampling);
  const unit = reportUnit(props.unit, false);
  const samples = evidence?.items[0].points;
  const last = (samples ?? values).length - 1;
  const choice = useFigureSelection(props.query && !evidence ? '' : componentId, props.label || t('a2ui.trend'), props.query ? undefined : 'values');
  const linked = useLinkedFigure(componentId);
  const plot = useRef<HTMLDivElement>(null);
  const dragged = useRef(false);
  const [preview, setPreview] = useState<[number, number]>();
  const [empty, setEmpty] = useState(false);
  const cursor = hover ?? focus;
  const index = Math.min(cursor ?? last, last);
  const position = (i: number) => evidence && samples
    ? (samples[i][0] / 1000 - evidence.start) / (evidence.end - evidence.start)
    : i / last;
  const describe = (i: number) => {
    const at = samples ? formatClock(samples[i][0], timezone, true) : `#${i + 1}`;
    return `${at} · ${exactReading(samples ? samples[i][1] : values[i], unit)}`;
  };
  const fraction = (clientX: number) => {
    const box = plot.current!.getBoundingClientRect();
    return Math.min(1, Math.max(0, (clientX - box.left) / box.width));
  };
  const timeAt = (x: number) => evidence ? (evidence.start + x * (evidence.end - evidence.start)) * 1000 : 0;
  const timePosition = (ms: number) => evidence ? (ms / 1000 - evidence.start) / (evidence.end - evidence.start) : 0;
  function pick(start: number, end: number, append: boolean, shift = false) {
    if (!evidence) {
      const a = Math.round(Math.min(start, end) * last);
      const b = Math.round(Math.max(start, end) * last);
      if (a === b) choice.toggle(a, shift);
      else choice.selectIndices(Array.from({ length: b - a + 1 }, (_, i) => a + i));
      return;
    }
    const from = shift && choice.range ? choice.range[0] : timeAt(start);
    const span = sampleRange(sampleTimes(evidence), from, timeAt(end));
    setEmpty(!span);
    if (span) choice.selectTime(span[0], span[1], append);
  }
  useLayoutEffect(() => {
    const host = plot.current;
    if (!choice.enabled || !host) return;
    return bindRangeGesture(host, event => {
      dragged.current = false;
      const start = fraction(event.clientX);
      return {
        move(e) {
          if (Math.abs(e.clientX - event.clientX) < 4 && !dragged.current) return false;
          dragged.current = true;
          const x = fraction(e.clientX);
          setPreview([Math.min(start, x), Math.max(start, x)]);
          return true;
        },
        finish(e) {
          setPreview(undefined);
          if (e && dragged.current) pick(start, fraction(e.clientX), event.shiftKey || e.ctrlKey || e.metaKey);
        },
      };
    });
  }, [componentId, evidence, last, choice.enabled, choice.whole, choice.indices.join(), choice.ranges.join()]);
  const spans = evidence
    ? choice.ranges.map(([a, b]) => [timePosition(a), timePosition(b)])
    : choice.indices.map(i => [position(i), position(i)]);
  if (preview) spans.push(preview);
  const end = samples?.at(-1);
  const latest = evidence ? (end?.[0] === evidence.end * 1000 ? end[1] ?? undefined : undefined) : values.at(-1);
  const animatedLatest = useCountUp(latest, Boolean(streamed), 280);
  const shownLatest = animatedLatest ?? latest;
  const percent = unit === 'ratio' || unit === '%';
  const first = evidence ? (samples?.[0]?.[0] === evidence.start * 1000 ? samples[0][1] : null) : values[0];
  const change = values.length > 1 && first !== null && first !== 0 && latest !== undefined
    ? ((latest - first) / Math.abs(first)) * 100 : null;
  const ink = figureInk[props.tone ?? 'neutral'];

  const tinted = props.tone && props.tone !== 'neutral';
  const pill = tinted ? deltaPill[props.tone!] : 'bg-panel-2 text-muted';
  const activeDot = path ? (cursor !== null ? path.coords[index] : latest !== undefined ? path.end : null) : null;

  // Keep the source caption in its own flex box so it can move without
  // stretching with the plot. A wide standalone card can sit side by side.
  return (
    <div data-tile {...figureTarget(choice, undefined, true)} className="@container flex min-w-[8.5rem] flex-none flex-col gap-2 picus-a2ui-card px-3.5 py-3">
      <div data-flow-parts className="flex flex-col gap-1.5 @min-[18rem]:flex-row @min-[18rem]:items-center @min-[18rem]:gap-4">
        <div className="flex min-w-0 flex-col gap-0.5 @min-[18rem]:flex-1">
          {props.label && <span className="text-xs font-medium text-muted [overflow-wrap:anywhere]">{props.label}</span>}
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span className="picus-a2ui-figure [overflow-wrap:anywhere] text-[24px] font-semibold leading-7 tracking-tight tabular-nums text-fg">
              {shownLatest === undefined ? '—' : percent ? statReading(String(shownLatest), unit).reading : figure(shownLatest)}
              {shownLatest !== undefined && unit && <span className="ml-0.5 text-[13px] font-normal tracking-normal text-muted">{unit === 'ratio' ? '%' : unit}</span>}
            </span>
            {change !== null && Number.isFinite(change) && Math.abs(change) >= 0.5 && (
              <span className={`inline-flex items-center gap-0.5 rounded-full px-1.5 py-0.5 text-[11px] font-medium tabular-nums ${pill}`}>
                {change > 0 ? <ArrowUpRight size={11} aria-hidden /> : <ArrowDownRight size={11} aria-hidden />}
                <span className="sr-only">{change > 0 ? '+' : '−'}</span>{formatPercent(Math.abs(change), 'percent')}
              </span>
            )}
          </div>
        </div>
        {path ? (
          <div data-flow-plot ref={plot} onClick={e => {
            if (!choice.enabled) return;
            e.stopPropagation();
            if (!dragged.current) {
              const x = fraction(e.clientX);
              pick(x, x, e.ctrlKey || e.metaKey, e.shiftKey);
            }
            dragged.current = false;
          }} className="relative h-10 w-full cursor-crosshair rounded focus-within:outline-2 focus-within:outline-accent-fg @min-[18rem]:w-28 @min-[18rem]:shrink-0"
            onPointerMove={e => {
              const rect = e.currentTarget.getBoundingClientRect();
              const x = (e.clientX - rect.left) / rect.width;
              if (x < position(0) || x > position(last)) {
                setHover(null);
                return;
              }
              let nearest = 0;
              for (let i = 1; i <= last; i++) {
                if (Math.abs(position(i) - x) <= Math.abs(position(nearest) - x)) nearest = i;
              }
              setHover(nearest);
            }}
            onPointerLeave={() => setHover(null)}
            onPointerCancel={() => setHover(null)}
          >
            {linked.ranges.map(([a, b]) => (
              <span key={a + '-' + b} data-linked aria-hidden className="pointer-events-none absolute inset-y-0 min-w-0.5 border-x border-dashed border-accent-fg/70 bg-accent-fg/10"
                style={{ left: `${timePosition(a) * 100}%`, width: `${(timePosition(b) - timePosition(a)) * 100}%` }} />
            ))}
            {spans.map(([a, b], i) => (
              <span key={i} aria-hidden className="pointer-events-none absolute inset-y-0 min-w-0.5 border-x border-selection-ink bg-selection-ink/15"
                style={{ left: `${a * 100}%`, width: `${(b - a) * 100}%` }} />
            ))}
            <svg viewBox="0 0 120 40" preserveAspectRatio="none" className="picus-spark pointer-events-none size-full overflow-visible" aria-hidden>
              <defs>
                <linearGradient id={gradient} x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0%" stopColor={ink} stopOpacity="0.30" />
                  <stop offset="55%" stopColor={ink} stopOpacity="0.10" />
                  <stop offset="100%" stopColor={ink} stopOpacity="0" />
                </linearGradient>
              </defs>
              <path d={path.area} fill={`url(#${gradient})`} />
              <path d={path.line} fill="none" stroke={ink} strokeWidth="1.75" strokeLinejoin="round" strokeLinecap="round" vectorEffect="non-scaling-stroke" />
            </svg>
            {activeDot && (
              <span
                aria-hidden
                className="pointer-events-none absolute -translate-x-1/2 -translate-y-1/2"
                style={{ left: `${(activeDot.x / 120) * 100}%`, top: `${(activeDot.y / 40) * 100}%` }}
              >
                <span className="block size-3.5 rounded-full opacity-25" style={{ backgroundColor: ink }} />
                <span className="absolute inset-0 m-auto block size-2 rounded-full ring-2 ring-panel" style={{ backgroundColor: ink }} />
              </span>
            )}
            <input type="range" className="pointer-events-none sr-only" min={0} max={last} value={Math.min(focus ?? last, last)}
              aria-label={props.label || t('a2ui.trend')} aria-valuetext={describe(Math.min(focus ?? last, last))}
              onFocus={() => { setHover(null); setFocus(last); }}
              onChange={e => { setHover(null); setFocus(e.currentTarget.valueAsNumber); }}
              onBlur={() => setFocus(null)}
              onKeyDown={e => {
                if (choice.enabled && (e.key === 'Enter' || e.key === ' ')) {
                  e.preventDefault();
                  if (samples?.[index][1] === null && !e.shiftKey) setEmpty(true);
                  else if (!e.repeat) pick(position(index), position(index), e.ctrlKey || e.metaKey, e.shiftKey);
                }
                if (e.key === 'Escape' && cursor !== null) {
                  e.preventDefault();
                  setHover(null);
                  setFocus(null);
                }
              }}
            />
            {cursor !== null && (
              <>
                <span aria-hidden className="pointer-events-none absolute inset-y-0 border-l border-dashed border-muted" style={{ left: `${position(index) * 100}%` }} />
                <div role="tooltip" className="pointer-events-none absolute right-0 bottom-full z-20 mb-1 w-max max-w-[min(100cqw,18rem)] rounded-md border border-line-strong bg-float px-2 py-1 text-xs tabular-nums text-fg shadow-float [overflow-wrap:anywhere]">
                  {describe(index)}
                </div>
              </>
            )}
          </div>
        ) : latest !== undefined && <span className="text-xs text-dim">{t('a2ui.singleValue')}</span>}
      </div>
      {empty && <span role="status" className="text-xs text-warn">{t('a2ui.period.empty')}</span>}
      {sampling?.notice && <span className="text-xs text-muted">{t(`reports:chart.coverage.${sampling.notice}`)}</span>}
      {props.query ? <SnapshotNote evidence={evidence} unit={unit} /> : <SourceNote componentId={componentId} />}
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
export function barRows(props: BarListProps, series: { labels: Record<string, string>; points: [number, number | null][] }[] | null): (BarListItem & { sourceIndex: number })[] {
  const rows = props.items?.length
    ? props.items.map((item, sourceIndex) => ({ ...item, sourceIndex }))
    : (series ?? []).flatMap((s, sourceIndex) => {
        const value = lastValue(s.points);
        return value === null ? [] : [{ sourceIndex, label: snapshotSeriesName(props.legend ?? '', s.labels), value }];
      });
  return rows.sort((a, b) => b.value - a.value).slice(0, props.limit ?? 8);
}

/** A ranking: one row per item with a bar in proportion to the largest, as for the busiest hosts. */
export function BarList({ componentId = '', evidence, ...props }: BarListProps & { componentId?: string; evidence?: Snapshot }) {
  const { t } = useTranslation('assistant');
  const linked = useLinkedRows(componentId);
  const { setActiveEntity, matchesEntity } = useCrossHighlight();
  const rows = barRows(props, evidence?.items ?? null);
  const source = useSource(componentId);
  const reading = useContext(LayoutContext).readings.get(source?.component_id ?? componentId);
  const details = useContext(HasDetailTable) ? undefined : reading?.rank;
  const heading = reading?.titleCovered ? undefined : props.title;
  const [expanded, setExpanded] = usePanelState(componentId, 'expanded', false);
  const rowsId = useId();
  const target = useFigureRows(props.query && !evidence ? '' : componentId, props.title || t('a2ui.figure.barList'),
    props.query ? 'series' : 'items', rows.map(row => row.sourceIndex));
  const total = props.items?.length ?? evidence?.items.length ?? 0;
  // A percentage is drawn against 100, so 86 % does not read as full; anything else against the largest.
  const unit = reportUnit(props.unit, false);
  const top = props.max ?? (unit === '%' ? 100 : unit === 'ratio' ? 1 : Math.max(...rows.map(r => r.value), 0));
  const percent = unit === 'ratio' || unit === '%';
  const digits = Math.max(0, ...rows.map(row => decimals(row.value)));
  const sum = rows.reduce((acc, row) => acc + Math.max(0, row.value), 0);

  return (
    <div {...target.frame} className="@container flex min-w-[min(14rem,100%)] flex-none flex-col gap-2.5 picus-a2ui-card picus-a2ui-card--elevated px-4 py-3.5">
      {(heading || details) && <div data-flow-parts className="flex flex-wrap items-center justify-end gap-1.5">
        {heading && <span className="mr-auto text-[13.5px] font-semibold tracking-[-0.01em] text-fg">{heading}</span>}
        {details && <button type="button" aria-expanded={expanded} aria-controls={rowsId} onClick={() => setExpanded(!expanded)}
          className="flex min-h-6 items-center gap-1 text-xs text-accent-fg hover:underline">
          {t('a2ui.ops.status')} · RPS <ChevronDown aria-hidden size={13} className={`transition-transform duration-[var(--motion-state,150ms)] ${expanded ? 'rotate-180' : ''}`} />
        </button>}
      </div>}
      {rows.length > 0 && (
        <ol id={rowsId} className="m-0 grid list-none grid-cols-[minmax(0,1fr)_auto] gap-x-3 gap-y-0.5 p-0 @min-[24rem]:grid-cols-[minmax(0,32%)_minmax(0,1fr)_auto]">
          {rows.map((row, position) => {
            const mark = target.row(row.sourceIndex);
            const detail = expanded && details?.[row.sourceIndex];
            const tone = row.tone ?? props.tone ?? 'neutral';
            const barInk = figureInk[tone];
            const width = top > 0 ? Math.max(0, Math.min(100, (row.value / top) * 100)) : 0;
            const shareText = !percent && sum > 0 && row.value >= 0 ? formatPercent(row.value / sum) : null;
            const valueTone = tone === 'bad' ? 'text-bad-text' : tone === 'warn' ? 'text-warn' : 'text-fg';
            const crossMatched = matchesEntity(row.label);
            return (
              <Tooltip key={row.sourceIndex} content={
                <span className="[overflow-wrap:anywhere]">
                  #{position + 1} · {row.label} · {exactReading(row.value, unit)}
                  {shareText && <span className="ml-1.5 text-muted">({shareText})</span>}
                  {row.hint && <span className="ml-1.5 text-muted">{row.hint}</span>}
                </span>
              }>
                <li data-flow-parts {...drawRecord(position)} tabIndex={0} {...mark}
                  data-linked={linked.has(row.sourceIndex) && !mark?.['aria-pressed'] || undefined}
                  data-cross-highlighted={crossMatched || undefined}
                  onPointerEnter={() => setActiveEntity(row.label)}
                  onPointerLeave={() => setActiveEntity(null)}
                  onFocus={() => setActiveEntity(row.label)}
                  onBlur={() => setActiveEntity(null)}
                  className="data-linked:bg-accent-soft/60 data-linked:outline-1 data-linked:-outline-offset-1 data-linked:outline-dashed data-linked:outline-accent-fg/60 data-[cross-highlighted=true]:bg-info-soft/50 transition-colors duration-[var(--motion-state,150ms)] col-span-full grid grid-cols-subgrid items-center gap-y-1.5 rounded-lg px-2 py-2 text-[13px] leading-5 hover:bg-panel-2/60 focus-visible:bg-panel-2/60">
                  <span className="flex min-w-0 items-center gap-2 text-fg [overflow-wrap:anywhere]">
                    <span
                      aria-hidden
                      className={`size-1.5 shrink-0 rounded-full ${position === 0 ? 'ring-2 ring-current/25' : 'opacity-75'}`}
                      style={{ backgroundColor: barInk, color: barInk }}
                    />
                    <span className="min-w-0">{row.label}</span>
                  </span>
                  <span data-flow-plot aria-hidden className="col-span-full row-start-2 h-2 overflow-hidden rounded-full bg-panel-2/85 @min-[24rem]:col-span-1 @min-[24rem]:row-auto">
                    <span
                      className="chart-bar-enter relative block h-full rounded-full motion-safe:transition-[width]"
                      style={{
                        width: `${width}%`,
                        background: `linear-gradient(90deg, color-mix(in srgb, ${barInk} 76%, transparent), ${barInk})`,
                      }}
                    >
                      {percent && width > 0 && width < 2 && <span className="absolute inset-y-0 right-0.5 w-1 translate-x-full rounded-full bg-inherit" />}
                    </span>
                  </span>
                  <span className={`text-right font-medium tabular-nums ${valueTone}`}>
                    {percent ? statReading(String(row.value), unit).reading
                      : row.value !== 0 && Math.abs(row.value) < 0.01
                      ? figure(row.value)
                      : formatNumber(row.value, { minimumFractionDigits: digits, maximumFractionDigits: digits })}
                    {unit && <span className="ml-0.5 text-xs font-normal text-muted">{unit === 'ratio' ? '%' : unit}</span>}
                  </span>
                  {detail && <span className="col-span-full text-xs tabular-nums text-muted">
                    {t('a2ui.ops.status')} {String(detail.status)} · {figure(Number(detail.rps))} RPS
                  </span>}
                </li>
              </Tooltip>
            );
          })}
        </ol>
      )}
      {total > rows.length && <span className="text-xs text-dim">{t('a2ui.topRows', { shown: rows.length, total })}</span>}
      {props.query ? <SnapshotNote evidence={evidence} unit={unit} /> : <SourceNote componentId={componentId} />}
    </div>
  );
}
