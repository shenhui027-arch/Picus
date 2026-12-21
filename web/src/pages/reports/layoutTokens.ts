import { PRESENTATION_LIGHT_THEME } from '../../ui/chart/exportTheme';
import type { ChartBlockData, ResolvedBlock } from './types';

/**
 * Single source of truth for report 16:9 presentation deck and A4 document layout tokens
 * (mirrored 1:1 by --rpt-* CSS variables in print.css).
 * Spacing ladder strictly uses: 8, 12, 16, 20, 24, 32, 48, 64.
 */

export const REPORT_SPACE = {
  s8: 8,
  s12: 12,
  s16: 16,
  s20: 20,
  s24: 24,
  s32: 32,
  s48: 48,
  s64: 64,
} as const;

export const REPORT_RADIUS = {
  sm: 8,
  lg: 12,
} as const;

export const REPORT_PALETTE = PRESENTATION_LIGHT_THEME;

export const DECK_LAYOUT = {
  width: 1280,
  height: 720,
  marginX: REPORT_SPACE.s48, // 48
  contentWidth: 1184, // 1280 - 2 * 48
  columns: 12,
  gutter: REPORT_SPACE.s24, // 24
  slideGap: REPORT_SPACE.s24, // 24
  headerHeight: REPORT_SPACE.s64, // 64 (header hairline at y=64)
  titleY: 74,
  titleHeight: 84,
  bodyY: 176,
  bodyHeight: 464,
  footerLineY: 664,
} as const;

export const A4_LAYOUT = {
  canvasWidthPx: 1240,
  canvasHeightPx: 1754,
  marginPx: 80,
  pageWidthMm: 210,
  pageHeightMm: 297,
  marginXMm: 13.5, // (80 / 1240) * 210 = 13.55mm
  marginTopMm: 24,
  marginBottomMm: 18,
  coverMarginTopMm: 14,
  contentWidthMm: 183, // 210 - 2 * 13.5
  bodyPt: 10.5, // ~22px @ 150dpi (0.48pt/px)
  bodyLinePt: 16.5, // 1.57x
  h1Pt: 19, // ~40px @ 150dpi
  h1LinePt: 25,
  h2Pt: 13.5, // ~28px @ 150dpi
  h2LinePt: 19,
  h3Pt: 11.5, // ~24px @ 150dpi
  h3LinePt: 16,
  kpiValuePt: 19,
  tablePt: 9.5,
  tableHeadPt: 9,
  captionSubPt: 8.5,
  footnotePt: 8,
  runningPt: 8,
  monoPt: 8.5,
  captionGapPt: 6, // ~12.5px <= 24px
  sourceGapPt: 6,
  paraGapPt: 8,
  blockGapPt: 12,
  sectionGapPt: 22,
  calloutBarPx: 6,
} as const;

export const A4_CHART_SIZES = {
  full: { width: 690, height: 248 },
  half: { width: 332, height: 196 },
} as const;

/** Charts that render as compact horizontal bars / single-value gauges with small natural height. */
export function isCompactChartBlock(block: ResolvedBlock): boolean {
  if (block.type !== 'chart' || !block.data) return false;
  const chart = block.data as ChartBlockData;
  const kind = chart.kind ?? 'line';
  if (kind === 'gauge' || kind === 'progress') return true;
  if (kind === 'pie' || kind === 'donut') {
    const positive = (chart.slices ?? []).filter(s => s.value > 0).length;
    const count = positive > 0 ? positive : (chart.slices ?? []).length;
    return count <= 4;
  }
  return false;
}

export function resolveA4ChartSize(
  block: ResolvedBlock,
  pairedKeys?: ReadonlySet<string>,
): { width: number; height?: number } {
  const half = block.width === 'half' && (!pairedKeys || pairedKeys.has(block.key));
  const base = half ? A4_CHART_SIZES.half : A4_CHART_SIZES.full;
  if (isCompactChartBlock(block)) {
    return { width: base.width };
  }
  return base;
}
