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

export const REPORT_PALETTE = {
  accent: PRESENTATION_LIGHT_THEME.accent,
  accentSoft: '#ebf0fc',
  darkBg: '#1E293B',
  darkFg: '#F8FAFC',
  darkMuted: '#94A3B8',
  darkDim: '#64748B',
  darkLine: '#475569',
  surface: '#F8FAFC',
  surfaceWhite: '#FFFFFF',
  tableHead: '#F1F5F9',
  tableZebra: '#F8FAFC',
  calloutBg: '#F4F6F8',
  logBg: '#F1F5F9',
  border: '#E2E8F0',
  borderStrong: '#CBD5E1',
  ink: '#1E293B',
  inkStrong: '#334155',
  inkBody: '#475569',
  inkMuted: '#64748B',
  inkSubtle: '#94A3B8',
} as const;

export const DECK_LAYOUT = {
  width: 1280,
  height: 720,
  marginX: REPORT_SPACE.s48, // 48
  contentWidth: 1184, // 1280 - 2 * 48
  columns: 12,
  gutter: REPORT_SPACE.s24, // 24
  slideGap: REPORT_SPACE.s24, // 24
  headerHeight: REPORT_SPACE.s64, // 64 (header hairline at y=64)
  headerToTitleGap: REPORT_SPACE.s24, // 24
  titleY: 88, // 64 + 24
  titleHeight: 56, // y=88..144
  titleFontSize: 28,
  titleToBodyGap: REPORT_SPACE.s32, // 32
  bodyY: 176, // 144 + 32
  bodyHeight: 464, // y=176..640
  bodyToFooterGap: REPORT_SPACE.s24, // 24
  footerLineY: 664, // 640 + 24
  footerHeight: 56, // y=664..720
  footerSlotHeight: REPORT_SPACE.s32, // 32
  footerPadY: REPORT_SPACE.s12, // 12 (footer slot y=676..708, bottom margin 12)
  footerFontSize: REPORT_SPACE.s12, // 12
  panelPad: REPORT_SPACE.s24, // 24
  mediaPanelPad: REPORT_SPACE.s20, // 20
  accentBarWidth: 88,
  accentBarHeight: 6,
  calloutBarWidth: 6,
} as const;

export const DECK_SLOTS = {
  cover: {
    accentBar: { x: 48, y: 232, w: 88, h: 6 },
    title: { x: 48, y: 280, w: 1184, h: 96, fontSize: 52 },
    subtitle: { x: 48, y: 400, w: 900, h: 48, fontSize: 22 },
    meta: { x: 48, y: 600, w: 900, h: 32, fontSize: 16 },
  },
  section: {
    number: { x: 48, y: 200, w: 200, h: 72, fontSize: 56 },
    line: { x: 48, y: 300, w: 1184, h: 1 },
    title: { x: 48, y: 336, w: 1184, h: 80, fontSize: 44 },
    description: { x: 48, y: 440, w: 900, h: 56, fontSize: 20 },
  },
  closing: {
    accentBar: { x: 48, y: 280, w: 88, h: 6 },
    title: { x: 48, y: 330, w: 1184, h: 96, fontSize: 44 },
    nextStep: { x: 48, y: 452, w: 900, h: 48, fontSize: 20 },
  },
  kpiCard: { width: 278, height: 120, gap: REPORT_SPACE.s24 }, // 4*278 + 3*24 = 1184
  kpiEvidence: { width: 1184, height: 320, gapTop: REPORT_SPACE.s24 }, // 120 + 24 + 320 = 464
  twoCol: { width: 576, height: 464, gap: REPORT_SPACE.s32 }, // 2*576 + 32 = 1184
  chartInsight: {
    chartW: 800,
    insightW: 360,
    height: 464,
    gap: REPORT_SPACE.s24, // 800 + 24 + 360 = 1184
  },
  chartBottomStrip: {
    chartW: 1184,
    chartH: 376,
    stripH: 72,
    gap: REPORT_SPACE.s16, // 376 + 16 + 72 = 464
  },
  tableSummary: {
    tableW: 856,
    summaryW: 304,
    height: 464,
    gap: REPORT_SPACE.s24, // 856 + 24 + 304 = 1184
    headH: 52,
    rowMinH: REPORT_SPACE.s48, // 48
    rowMaxH: 56,
    tableFontSize: 15,
    headFontSize: 14,
  },
  timeline: {
    axisY: 280,
    nodeRadius: 10,
    stepW: 272,
    conclusionH: REPORT_SPACE.s64, // 64
    horizontalMax: 6,
  },
  log: {
    maxLinesPerSlide: 17,
    fontSize: 13,
    lineHeight: 20,
    pad: REPORT_SPACE.s20,
  },
  actions: {
    rowH: 56,
  },
} as const;

export const DECK_CHART_SIZES = {
  full: { width: 1144, height: 304 },
  split: { width: 760, height: 296 },
  bottomStrip: { width: 1144, height: 220 },
  pair: { width: 536, height: 264 },
  summaryLead: { width: 520, height: 216 },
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
