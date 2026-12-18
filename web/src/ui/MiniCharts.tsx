import type { MouseEvent, ReactNode } from 'react';
import { useChartMark } from '../../packages/ui/src/chartSelection.js';
import { formatPercent } from '../lib/format';
import type { Tone } from './Badge';

/** Tones as chart ink: a status is always drawn in its own color. */
export const toneInk: Record<Tone, string> = {
  ok: 'var(--color-ok)',
  warn: 'var(--color-warn)',
  bad: 'var(--color-bad)',
  info: 'var(--color-info)',
  accent: 'var(--color-accent)',
  neutral: 'var(--color-line-strong)',
};

export interface ChartSegment {
  value: number;
  /** A status tone, or any CSS color for categories that carry no status. */
  tone?: Tone;
  color?: string;
  label: string;
}

const inkOf = (segment: ChartSegment) => segment.color ?? toneInk[segment.tone ?? 'neutral'];

export function formatShare(value: number, total: number): string {
  if (!(total > 0) || !Number.isFinite(total) || !(value >= 0 && value <= total)) return '—';
  return formatPercent(value / total);
}

/**
 * A ring split into parts in proportion to their values; the center holds a number or nothing.
 * Its title lists every part, so the split can be read without the colors.
 */
export function Donut({
  subject,
  onSegment,
  segments,
  size = 56,
  thickness = 6,
  center,
  summary: summaryText,
  className = '',
}: {
  subject?: string;
  onSegment?: (index: number, shift: boolean) => void;
  segments: ChartSegment[];
  size?: number;
  thickness?: number;
  center?: ReactNode;
  /** Read out in place of the parts list. */
  summary?: string;
  className?: string;
}) {
  const mark = useChartMark(subject);
  const parts = segments.filter(segment => segment.value > 0);
  const total = parts.reduce((sum, segment) => sum + segment.value, 0);
  const radius = (size - thickness) / 2;
  const circumference = 2 * Math.PI * radius;
  // A hairline gap between parts, none when one part fills the ring.
  const gap = parts.length > 1 ? Math.min(2.5, circumference / parts.length / 4) : 0;
  let offset = 0;
  const summary = summaryText ?? parts.map(segment => `${segment.label} ${segment.value}`).join(' · ');

  return (
    <span className={`relative inline-grid shrink-0 place-items-center ${className}`} style={{ width: size, height: size }} role={subject ? 'group' : 'img'} aria-label={summary} title={summary}>
      <span className="chart-ring-enter grid place-items-center">
        <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`} className="-rotate-90">
        <circle cx={size / 2} cy={size / 2} r={radius} fill="none" stroke="var(--color-panel-2)" strokeWidth={thickness} />
        {total > 0 &&
          parts.map(segment => {
            const length = (segment.value / total) * circumference;
            const dash = length - Math.min(gap, length / 4);
            const circle = (
              <circle
                key={segment.label}
                {...(onSegment ? { onClick: (event: MouseEvent) => onSegment(segments.indexOf(segment), event.shiftKey) }
                  : mark(segment.label, `${segment.label} · ${segment.value} / ${total} · ${formatShare(segment.value, total)}`))}
                cx={size / 2}
                cy={size / 2}
                r={radius}
                fill="none"
                stroke={inkOf(segment)}
                strokeWidth={thickness}
                strokeDasharray={`${dash} ${circumference - dash}`}
                strokeDashoffset={-offset}
                className="motion-chart aria-pressed:opacity-60 [&[role=button]]:cursor-pointer"
              />
            );
            offset += length;
            return circle;
          })}
        </svg>
      </span>
      {center !== undefined && <span className="pointer-events-none absolute inset-0 grid place-items-center text-[11px] font-semibold tabular-nums text-fg">{center}</span>}
    </span>
  );
}

/** One share of a whole as a ring, e.g. how much of the index is filled; tone follows the caller's judgement. */
export function Gauge({ ratio, tone = 'accent', size = 56, thickness = 6, label }: { ratio: number; tone?: Tone; size?: number; thickness?: number; label: string }) {
  const mark = useChartMark(label);
  const clamped = Number.isFinite(ratio) ? Math.max(0, Math.min(1, ratio)) : null;
  const percent = formatPercent(clamped);
  return (
    <span {...(clamped === null ? {} : mark(label, percent))} className="inline-flex rounded-full aria-pressed:ring-2 aria-pressed:ring-accent-fg [&[role=button]]:cursor-pointer">
    <Donut
      size={size}
      thickness={thickness}
      segments={clamped === null ? [] : [{ value: clamped, tone, label }, { value: 1 - clamped, color: 'transparent', label: 'rest' }]}
      center={<span className="text-[10px] tracking-tight">{percent}</span>}
      summary={`${label} ${percent}`}
    />
    </span>
  );
}

/** Parts of a whole laid end to end in one slim bar. */
export function StackBar({ subject, segments, className = '' }: { subject?: string; segments: ChartSegment[]; className?: string }) {
  const mark = useChartMark(subject);
  const parts = segments.filter(segment => segment.value > 0);
  const total = parts.reduce((sum, segment) => sum + segment.value, 0);
  const summary = parts.map(segment => `${segment.label} ${segment.value}`).join(' · ');
  return (
    <span className={`chart-bar-enter flex h-1.5 w-full gap-0.5 overflow-hidden rounded-full bg-panel-2 ${className}`} role={subject ? 'group' : 'img'} aria-label={summary} title={summary}>
      {total > 0 &&
        parts.map(segment => (
          <span key={segment.label} {...mark(segment.label, `${segment.label} · ${segment.value} / ${total} · ${formatShare(segment.value, total)}`)} className="motion-chart aria-pressed:opacity-60 [&[role=button]]:cursor-pointer h-full first:rounded-l-full last:rounded-r-full" style={{ width: `${(segment.value / total) * 100}%`, background: inkOf(segment) }} />
        ))}
    </span>
  );
}

/** A usage percentage as a short bar with its number; warm from `warn`, red from `bad`. */
export function Meter({ subject, label, value, warn = 80, bad = 90 }: { subject?: string; label: string; value: number | null | undefined; warn?: number; bad?: number }) {
  const mark = useChartMark(subject);
  const missing = value === null || value === undefined || !Number.isFinite(value);
  const pct = missing ? 0 : Math.max(0, Math.min(100, value));
  const percent = formatPercent(missing ? null : pct, 'percent');
  const tone: Tone = pct >= bad ? 'bad' : pct >= warn ? 'warn' : 'ok';
  return (
    <span {...(missing ? {} : mark(label, label + ' · ' + percent))} className="inline-flex w-20 flex-col gap-1 aria-pressed:ring-1 aria-pressed:ring-accent-fg [&[role=button]]:cursor-pointer" title={`${label} ${percent}`}>
      <span className="flex items-baseline justify-between text-[11px] leading-none tabular-nums">
        <span className="text-dim">{label}</span>
        <span className={missing ? 'text-dim' : tone === 'ok' ? 'text-muted' : tone === 'warn' ? 'font-semibold text-warn' : 'font-semibold text-bad-text'}>
          {percent}
        </span>
      </span>
      <span className="h-1 overflow-hidden rounded-full bg-panel-2">
        {!missing && <span className="motion-chart chart-bar-enter block h-full rounded-full" style={{ width: `${pct}%`, background: toneInk[tone] }} />}
      </span>
    </span>
  );
}

/** A legend row for a chart part: its swatch, name and count. */
export function LegendItem({ segment }: { segment: ChartSegment }) {
  return (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap text-xs">
      <span className="size-2 shrink-0 rounded-full" style={{ background: inkOf(segment) }} aria-hidden />
      <span className="text-muted">{segment.label}</span>
      <span className="tabular-nums text-fg">{segment.value}</span>
    </span>
  );
}
