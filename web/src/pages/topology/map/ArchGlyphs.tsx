import { RotateCcw } from 'lucide-react';
import type { MapStatus } from './api';
import type { ArchBlock } from './archModel';
import { archRowTierTone, type ArchThemePalette } from './archTheme';
import { statusDotShape } from './visual';

export interface ArchRestart {
  countText: string;
  label: string;
  abnormal: boolean;
}

/** The icon and its gap use 11 px, followed by the compact count. */
export const restartGlyphWidth = (mark: ArchRestart) => 11 + mark.countText.length * 7;

/** Screen-only annotation. Keep the same node rectangles and routes as the static exports. */
export function renderRestartGlyph(mark: ArchRestart, x: number, cy: number, pal: ArchThemePalette) {
  const color = mark.abnormal ? pal.warn : pal.sub;
  return (
    <g transform={`translate(${x},${cy})`} color={color} role="img" aria-label={mark.label}>
      <RotateCcw size={9} y={-4.5} strokeWidth={2.5} aria-hidden />
      <text x={11} y={0} dominantBaseline="central" fontSize={11} fontWeight={600} fill={color}>
        {mark.countText}
      </text>
    </g>
  );
}

export function renderUnitBadge(
  block: ArchBlock,
  x: number,
  y: number,
  pal: ArchThemePalette,
) {
  const abbr = (block.abbr || block.label.slice(0, 2) || '••').slice(0, 2);
  if (block.more && block.more > 0) {
    return (
      <g transform={`translate(${x},${y})`}>
        <rect x={3} y={5} width={14} height={14} rx={3} fill="none" stroke={pal.muted} strokeWidth={1.4} />
        <rect x={7} y={3} width={14} height={14} rx={3} fill={pal.card} stroke={pal.muted} strokeWidth={1.4} />
      </g>
    );
  }
  const tier = pal.tiers[archRowTierTone(block.row)];
  if (block.row === 'users') {
    return (
      <g transform={`translate(${x},${y})`}>
        <circle cx={12} cy={12} r={9} fill={tier.soft} stroke={tier.fg} strokeWidth={1.4} strokeDasharray="2.5 2" />
        <ellipse cx={12} cy={12} rx={4} ry={8.4} fill="none" stroke={tier.fg} strokeWidth={1.2} opacity={0.7} />
        <line x1={3.5} y1={12} x2={20.5} y2={12} stroke={tier.fg} strokeWidth={1.2} opacity={0.7} />
      </g>
    );
  }
  if (block.row === 'access' && !block.abbr) {
    return (
      <g transform={`translate(${x},${y})`}>
        <rect x={1.5} y={1.5} width={21} height={21} rx={7} fill={tier.soft} stroke={tier.fg} strokeWidth={1.5} />
        <path
          d="M5.5 12h4.2l2.8-3.5h4.5M9.7 12l2.8 3.5h4.5M15.3 6.5 17.5 8.5l-2.2 2M15.3 13.5 17.5 15.5l-2.2 2"
          fill="none"
          stroke={tier.fg}
          strokeWidth={1.4}
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </g>
    );
  }
  if (block.row === 'app') {
    return (
      <g transform={`translate(${x},${y})`}>
        <polygon
          points="12,2.5 20.2,7.25 20.2,16.75 12,21.5 3.8,16.75 3.8,7.25"
          fill={tier.soft}
          stroke={tier.fg}
          strokeWidth={1.5}
          strokeLinejoin="round"
        />
        <circle cx={12} cy={12} r={2.2} fill={tier.fg} opacity={0.75} />
      </g>
    );
  }
  if (block.row === 'data') {
    return (
      <g transform={`translate(${x},${y})`}>
        <path
          d="M4.5 5.8v12.4c0 1.44 3.36 2.6 7.5 2.6s7.5-1.16 7.5-2.6V5.8Z"
          fill={tier.soft}
          stroke={tier.fg}
          strokeWidth={1.4}
        />
        <ellipse cx={12} cy={5.8} rx={7.5} ry={2.6} fill={tier.soft} stroke={tier.fg} strokeWidth={1.4} />
        <text
          x={12}
          y={14}
          textAnchor="middle"
          dominantBaseline="central"
          fill={tier.fg}
          fontSize={9}
          fontWeight={600}
          fontFamily={pal.fontMono}
        >
          {abbr}
        </text>
      </g>
    );
  }
  return (
    <g transform={`translate(${x},${y})`}>
      <rect x={1.5} y={1.5} width={21} height={21} rx={7} fill={tier.soft} stroke={tier.fg} strokeWidth={1.5} />
      <text
        x={12}
        y={12.5}
        textAnchor="middle"
        dominantBaseline="central"
        fill={tier.fg}
        fontSize={9.5}
        fontWeight={600}
        fontFamily={pal.fontMono}
      >
        {abbr}
      </text>
    </g>
  );
}

export function renderStatusDot(status: MapStatus, cx: number, cy: number, pal: ArchThemePalette) {
  const shape = statusDotShape(status);
  if (shape === 'square') {
    return (
      <g data-status-shape="square">
        <rect x={cx - 6.5} y={cy - 6.5} width={13} height={13} rx={3.5} fill={pal.bad} opacity={0.22} />
        <rect x={cx - 4} y={cy - 4} width={8} height={8} rx={2} fill={pal.bad} />
      </g>
    );
  }
  if (shape === 'triangle') {
    return (
      <polygon
        data-status-shape="triangle"
        points={`${cx},${cy - 4.5} ${cx + 5},${cy + 4} ${cx - 5},${cy + 4}`}
        fill={pal.warn}
      />
    );
  }
  if (shape === 'circle') {
    return (
      <g data-status-shape="circle">
        <circle cx={cx} cy={cy} r={6} fill={pal.ok} opacity={0.16} />
        <circle cx={cx} cy={cy} r={3.5} fill={pal.ok} />
      </g>
    );
  }
  return <circle data-status-shape="ring" cx={cx} cy={cy} r={3.5} fill="none" stroke={pal.sub} strokeWidth={1.5} />;
}
