import { ArrowDownRight, ArrowUpRight, Minus } from 'lucide-react';
import { useId, type ReactNode } from 'react';
import type { Tone } from '../Badge';
import { formatStatValue } from './chartUtils';

const TONE_CSS: Record<Tone, string> = {
  ok: 'var(--color-ok)',
  warn: 'var(--color-warn)',
  bad: 'var(--color-bad)',
  info: 'var(--color-info)',
  accent: 'var(--color-accent-fg)',
  neutral: 'var(--color-dim)',
};

const START_DEG = 160;
const SWEEP_DEG = 220;

function polar(cx: number, cy: number, r: number, deg: number): [number, number] {
  const rad = (deg * Math.PI) / 180;
  return [cx + r * Math.cos(rad), cy + r * Math.sin(rad)];
}

function describeArc(cx: number, cy: number, r: number, startDeg: number, endDeg: number): string {
  const [sx, sy] = polar(cx, cy, r, startDeg);
  const [ex, ey] = polar(cx, cy, r, endDeg);
  const large = Math.abs(endDeg - startDeg) > 180 ? 1 : 0;
  return `M ${sx.toFixed(2)} ${sy.toFixed(2)} A ${r.toFixed(2)} ${r.toFixed(2)} 0 ${large} 1 ${ex.toFixed(2)} ${ey.toFixed(2)}`;
}

export interface GaugeBand {
  from: number;
  to: number;
  tone?: Tone;
  color?: string;
}

export interface MetricGaugeProps {
  value: number | null | undefined;
  min?: number;
  max?: number;
  target?: number | null;
  bands?: GaugeBand[];
  unit?: string;
  label?: string;
  formatValue?: (value: number) => string;
  tone?: Tone;
  size?: number;
  strokeWidth?: number;
  className?: string;
}

function gaugeHeight(size: number, strokeWidth: number): number {
  const r = (size - strokeWidth - 6) / 2;
  return Math.round(size / 2 + r * Math.sin((20 * Math.PI) / 180) + strokeWidth + 6);
}

/** Crisp 220° SVG arc gauge with threshold color bands and optional target tick; zero ECharts weight. */
export function MetricGauge({
  value,
  min = 0,
  max = 100,
  target,
  bands,
  unit,
  label,
  formatValue = formatStatValue,
  tone,
  size = 120,
  strokeWidth = 9,
  className = '',
}: MetricGaugeProps) {
  const safeMin = Number.isFinite(min) ? min : 0;
  const safeMax = Number.isFinite(max) && max > safeMin ? max : safeMin + 1;
  const safeSpan = safeMax - safeMin;
  const hasValue = typeof value === 'number' && Number.isFinite(value);
  const ratio = hasValue ? Math.max(0, Math.min(1, (value - safeMin) / safeSpan)) : 0;
  const toRatio = (v: number) => Math.max(0, Math.min(1, (v - safeMin) / safeSpan));

  let activeTone: Tone = tone ?? 'accent';
  if (!tone && hasValue && bands?.length) {
    const matched = bands.find(b => Number.isFinite(b.from) && Number.isFinite(b.to) && value >= b.from && value <= b.to);
    if (matched?.tone) activeTone = matched.tone;
  }

  const r = (size - strokeWidth - 6) / 2;
  const cx = size / 2;
  const cy = size / 2;
  const vbHeight = gaugeHeight(size, strokeWidth);
  const trackPath = describeArc(cx, cy, r, START_DEG, START_DEG + SWEEP_DEG);
  const arcLength = (2 * Math.PI * r * SWEEP_DEG) / 360;
  const filledLength = hasValue ? arcLength * ratio : 0;

  const hasTarget = typeof target === 'number' && Number.isFinite(target);
  const targetDeg = hasTarget ? START_DEG + toRatio(target) * SWEEP_DEG : 0;
  const [tx1, ty1] = hasTarget ? polar(cx, cy, r - strokeWidth * 0.72, targetDeg) : [0, 0];
  const [tx2, ty2] = hasTarget ? polar(cx, cy, r + strokeWidth * 0.72, targetDeg) : [0, 0];

  const readout = hasValue ? formatValue(value) : '—';
  const ariaLabel = label
    ? `${label}: ${readout}${hasValue && unit ? ` ${unit}` : ''}`
    : `${readout}${hasValue && unit ? ` ${unit}` : ''}`;

  const compact = size < 72;

  return (
    <span
      role="meter"
      aria-label={ariaLabel}
      aria-valuemin={min}
      aria-valuemax={max}
      aria-valuenow={hasValue ? value : undefined}
      className={`relative inline-flex shrink-0 flex-col items-center ${className}`}
      style={{ width: size }}
    >
      <svg width={size} height={vbHeight} viewBox={`0 0 ${size} ${vbHeight}`} className="overflow-visible">
        <path
          d={trackPath}
          fill="none"
          stroke="var(--color-panel-2)"
          strokeWidth={strokeWidth}
          strokeLinecap="round"
        />
        {bands?.map((band, idx) => {
          if (!Number.isFinite(band.from) || !Number.isFinite(band.to)) return null;
          const fromR = toRatio(band.from);
          const toR = toRatio(band.to);
          if (!Number.isFinite(fromR) || !Number.isFinite(toR) || toR <= fromR) return null;
          const bStart = START_DEG + fromR * SWEEP_DEG;
          const bEnd = START_DEG + toR * SWEEP_DEG;
          return (
            <path
              key={idx}
              d={describeArc(cx, cy, r, bStart, bEnd)}
              fill="none"
              stroke={band.color ?? TONE_CSS[band.tone ?? 'neutral']}
              strokeOpacity={0.3}
              strokeWidth={strokeWidth}
              strokeLinecap="butt"
            />
          );
        })}
        {hasValue && ratio > 0 && (
          <path
            d={trackPath}
            fill="none"
            stroke={TONE_CSS[activeTone]}
            strokeWidth={strokeWidth}
            strokeLinecap="round"
            strokeDasharray={`${filledLength.toFixed(2)} ${arcLength.toFixed(2)}`}
            className="motion-chart"
          />
        )}
        {hasTarget && (
          <line
            x1={tx1.toFixed(2)}
            y1={ty1.toFixed(2)}
            x2={tx2.toFixed(2)}
            y2={ty2.toFixed(2)}
            stroke="var(--color-fg)"
            strokeWidth={compact ? 1.5 : 2}
            strokeLinecap="round"
          >
            <title>{`${formatValue(target)}${unit ? ` ${unit}` : ''}`}</title>
          </line>
        )}
      </svg>
      <span
        className={`pointer-events-none absolute inset-x-0 flex flex-col items-center justify-center tabular-nums leading-none ${hasValue ? 'text-fg' : 'text-dim'}`}
        style={{ top: compact ? cy - 7 : cy - 11 }}
      >
        <span className={compact ? 'text-[11px] font-semibold tracking-tight' : 'text-[18px] font-semibold tracking-tight'}>
          {readout}
          {!compact && hasValue && unit && (
            <span className="ml-0.5 text-[11px] font-normal text-muted">{unit}</span>
          )}
        </span>
      </span>
      {label && !compact && (
        <span className="-mt-1 max-w-full truncate text-[11px] text-muted">{label}</span>
      )}
    </span>
  );
}

export interface KpiDelta {
  /** Relative change ratio (0.12 => +12%), or null when unavailable. */
  ratio: number | null | undefined;
  direction?: 'up' | 'down' | 'flat';
  /** 'up-good' (default), 'up-bad', or 'neutral'. */
  polarity?: 'up-good' | 'up-bad' | 'neutral';
  label?: string;
}

export type KpiVisualSlot =
  | { kind: 'spark'; data: (number | null)[]; tone?: Tone; color?: string; showArea?: boolean; height?: number }
  | { kind: 'gauge'; ratio: number | null | undefined; min?: number; max?: number; target?: number | null; bands?: GaugeBand[]; tone?: Tone }
  | { kind: 'bar'; ratio: number | null | undefined; tone?: Tone; label?: string };

export interface KpiSparkCardProps {
  label: ReactNode;
  value: number | string | null | undefined;
  unit?: string;
  delta?: KpiDelta;
  visual?: KpiVisualSlot;
  formatValue?: (value: number) => string;
  footnote?: ReactNode;
  loading?: boolean;
  onClick?: () => void;
  className?: string;
}

function Sparkline({
  data,
  tone = 'accent',
  color,
  showArea = true,
  height = 30,
}: {
  data: (number | null)[];
  tone?: Tone;
  color?: string;
  showArea?: boolean;
  height?: number;
}) {
  const gradId = useId();
  const finite = data.filter((v): v is number => typeof v === 'number' && Number.isFinite(v));
  if (finite.length === 0) {
    return <div className="flex items-center text-[11px] text-dim" style={{ height }}>—</div>;
  }
  const stroke = color ?? TONE_CSS[tone];
  const w = 120;
  const h = height;
  const padY = 3;
  const minVal = Math.min(...finite);
  const maxVal = Math.max(...finite);
  const span = maxVal - minVal || 1;
  const stepX = data.length > 1 ? w / (data.length - 1) : 0;
  const toY = (v: number) => padY + (1 - (v - minVal) / span) * (h - padY * 2);

  // Split path segments at null/non-finite entries so gaps stay broken honestly.
  const segments: { x: number; y: number }[][] = [];
  let current: { x: number; y: number }[] = [];
  for (let i = 0; i < data.length; i++) {
    const v = data[i];
    if (typeof v === 'number' && Number.isFinite(v)) {
      current.push({ x: data.length > 1 ? i * stepX : w / 2, y: toY(v) });
    } else if (current.length > 0) {
      segments.push(current);
      current = [];
    }
  }
  if (current.length > 0) segments.push(current);

  const lastSeg = segments[segments.length - 1];
  const lastPt = lastSeg?.[lastSeg.length - 1];

  return (
    <svg
      aria-hidden
      width="100%"
      height={h}
      viewBox={`0 0 ${w} ${h}`}
      preserveAspectRatio="none"
      className="block overflow-visible"
    >
      {showArea && (
        <defs>
          <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor={stroke} stopOpacity="0.22" />
            <stop offset="100%" stopColor={stroke} stopOpacity="0.02" />
          </linearGradient>
        </defs>
      )}
      {segments.map((seg, idx) => {
        if (seg.length === 1) return null;
        const lineD = seg.map((p, i) => `${i === 0 ? 'M' : 'L'}${p.x.toFixed(1)} ${p.y.toFixed(1)}`).join(' ');
        const areaD = `${lineD} L${seg[seg.length - 1].x.toFixed(1)} ${h} L${seg[0].x.toFixed(1)} ${h} Z`;
        return (
          <g key={idx}>
            {showArea && <path d={areaD} fill={`url(#${gradId})`} />}
            <path d={lineD} fill="none" stroke={stroke} strokeWidth="1.6" strokeLinejoin="round" strokeLinecap="round" vectorEffect="non-scaling-stroke" />
          </g>
        );
      })}
      {lastPt && <circle cx={lastPt.x.toFixed(1)} cy={lastPt.y.toFixed(1)} r="2.2" fill={stroke} />}
    </svg>
  );
}

/** Unified commercial KPI card with honest missing display, delta polarity, and spark/gauge/bar visual slots. */
export function KpiSparkCard({
  label,
  value,
  unit,
  delta,
  visual,
  formatValue = formatStatValue,
  footnote,
  loading = false,
  onClick,
  className = '',
}: KpiSparkCardProps) {
  const missing =
    value === null ||
    value === undefined ||
    (typeof value === 'number' && !Number.isFinite(value)) ||
    value === '';
  const displayValue = missing
    ? '—'
    : typeof value === 'number'
      ? formatValue(value)
      : value;

  const hasDelta = delta && typeof delta.ratio === 'number' && Number.isFinite(delta.ratio);
  const inferredDir = hasDelta
    ? delta.direction ?? (Math.abs(delta.ratio!) < 0.0005 ? 'flat' : delta.ratio! > 0 ? 'up' : 'down')
    : null;
  const polarity = delta?.polarity ?? 'up-good';
  const deltaToneClass =
    !inferredDir || inferredDir === 'flat' || polarity === 'neutral'
      ? 'text-muted'
      : (inferredDir === 'up' && polarity === 'up-good') || (inferredDir === 'down' && polarity === 'up-bad')
        ? 'text-ok'
        : 'text-bad-text';
  const deltaPct = hasDelta ? `${delta.ratio! > 0 ? '+' : ''}${(delta.ratio! * 100).toFixed(1).replace(/\.0$/, '')}%` : null;

  const content = (
    <>
      <div className="flex min-w-0 items-start justify-between gap-2">
        <div className="min-w-0 flex-1">
          <div className="truncate text-xs font-medium text-muted" title={typeof label === 'string' ? label : undefined}>{label}</div>
          <div className={`mt-1.5 flex min-w-0 items-baseline ${unit === '%' ? 'gap-0.5' : 'gap-1.5'}`}>
            {loading ? (
              <span aria-hidden className="ui-skeleton inline-block h-7 w-20 rounded-sm" />
            ) : (
              <>
                <span className={`truncate text-[22px] font-semibold leading-7 tracking-tight tabular-nums ${missing ? 'text-dim' : 'text-fg'}`}>
                  {displayValue}
                </span>
                {!missing && unit && (
                  <span className="shrink-0 text-xs font-normal text-muted">{unit}</span>
                )}
              </>
            )}
          </div>
          {loading && delta && (
            <div className="mt-1 flex h-4 items-center">
              <span aria-hidden className="ui-skeleton h-3 w-16 rounded-sm" />
            </div>
          )}
          {!loading && hasDelta && (
            <div className="mt-1 flex items-center gap-1 text-[11px] leading-4 tabular-nums">
              <span className={`inline-flex items-center gap-0.5 font-medium ${deltaToneClass}`}>
                {inferredDir === 'up' ? (
                  <ArrowUpRight size={12} aria-hidden />
                ) : inferredDir === 'down' ? (
                  <ArrowDownRight size={12} aria-hidden />
                ) : (
                  <Minus size={12} aria-hidden />
                )}
                {deltaPct}
              </span>
              {delta.label && <span className="truncate text-dim">{delta.label}</span>}
            </div>
          )}
        </div>
        {loading && visual?.kind === 'gauge' && (
          <span
            aria-hidden
            className="ui-skeleton shrink-0 rounded-full"
            style={{ width: 56, height: gaugeHeight(56, 6) }}
          />
        )}
        {!loading && visual?.kind === 'gauge' && (
          <MetricGauge
            value={visual.ratio}
            min={visual.min ?? 0}
            max={visual.max ?? 1}
            target={visual.target}
            bands={visual.bands}
            tone={visual.tone}
            size={56}
            strokeWidth={6}
            formatValue={v => ((visual.max ?? 1) <= 1 ? `${Math.round(v * 100)}%` : visual.max === 100 ? `${Math.round(v)}%` : formatStatValue(v))}
          />
        )}
      </div>

      {loading && visual?.kind === 'spark' && (
        <div className="mt-2.5">
          <div aria-hidden className="ui-skeleton w-full rounded-sm" style={{ height: visual.height ?? 30 }} />
        </div>
      )}
      {!loading && visual?.kind === 'spark' && (
        <div className="mt-2.5">
          <Sparkline
            data={visual.data}
            tone={visual.tone}
            color={visual.color}
            showArea={visual.showArea}
            height={visual.height ?? 30}
          />
        </div>
      )}

      {loading && visual?.kind === 'bar' && (
        <div className="mt-2.5 flex flex-col gap-1">
          {visual.label && (
            <div className="flex h-[11px] items-center justify-between">
              <span aria-hidden className="ui-skeleton h-2.5 w-16 rounded-sm" />
              <span aria-hidden className="ui-skeleton h-2.5 w-7 rounded-sm" />
            </div>
          )}
          <div aria-hidden className="ui-skeleton h-1.5 w-full rounded-full" />
        </div>
      )}
      {!loading && visual?.kind === 'bar' && (() => {
        const hasBar = typeof visual.ratio === 'number' && Number.isFinite(visual.ratio);
        const pct = hasBar ? Math.max(0, Math.min(100, visual.ratio! * 100)) : 0;
        return (
          <div className="mt-2.5 flex flex-col gap-1">
            {visual.label && (
              <div className="flex items-center justify-between text-[11px] leading-none text-dim tabular-nums">
                <span className="truncate">{visual.label}</span>
                <span>{hasBar ? `${Math.round(pct)}%` : '—'}</span>
              </div>
            )}
            <div className="h-1.5 w-full overflow-hidden rounded-full bg-panel-2">
              {hasBar && (
                <span
                  className="motion-chart chart-bar-enter block h-full rounded-full"
                  style={{ width: `${pct}%`, background: TONE_CSS[visual.tone ?? 'accent'] }}
                />
              )}
            </div>
          </div>
        );
      })()}

      {loading && footnote && (
        <div className="mt-2 flex h-4 items-center">
          <span aria-hidden className="ui-skeleton h-3 w-28 rounded-sm" />
        </div>
      )}
      {!loading && footnote && (
        <div className="mt-2 truncate text-[11px] leading-4 text-dim">{footnote}</div>
      )}
    </>
  );

  const baseClass =
    `flex min-w-0 flex-col justify-between rounded-[var(--radius-panel)] border border-line bg-panel px-3.5 py-3 text-left transition-colors motion-fast ${className}`;

  if (onClick) {
    return (
      <button
        type="button"
        onClick={onClick}
        className={`${baseClass} cursor-pointer hover:border-line-strong hover:bg-panel-2/40`}
      >
        {content}
      </button>
    );
  }
  return <div className={baseClass}>{content}</div>;
}
