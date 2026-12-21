import { PRESENTATION_DARK_THEME } from '../../ui/chart/exportTheme';
import { DECK_LAYOUT, DECK_SLOTS, REPORT_PALETTE } from './layoutTokens';
import type { ReportMeta } from './reportDoc';
import { box, type Box } from './pptxLayout';
import { BRAND, INK_100, INK_70, LINE_WEAK, SURFACE_SUB } from './wordStyles';

// This registry is the only template input. No markup, file names, arbitrary
// colors, coordinates or type sizes are ever accepted from a report.
export const deckStyles = ['atlas', 'signal', 'review'] as const;
export type DeckStyle = typeof deckStyles[number];
export type TemplateChoice = DeckStyle | 'auto';
export type Master = 'Cover' | 'Chapter' | 'Closing' | 'Briefing' | 'Evidence';

const hex = (value: string) => value.slice(1).toUpperCase();
const white = hex(REPORT_PALETTE.panel);
const graphite = hex(PRESENTATION_DARK_THEME.panel);
const lime = hex(PRESENTATION_DARK_THEME.accent);
const lightText = hex(PRESENTATION_DARK_THEME.text);
const subtle = hex(PRESENTATION_DARK_THEME.muted);
const blue = REPORT_PALETTE.sequential.map(hex);

export const brand = {
  paper: white, ink: INK_100, muted: INK_70, cobalt: BRAND, line: LINE_WEAK, surface: SURFACE_SUB, graphite, lime,
  series: [...REPORT_PALETTE.series.map(hex), hex(REPORT_PALETTE.danger), blue[4]],
};

interface Stock {
  background: string;
  ink: string;
  secondary: string;
  accent: string;
  line: string;
}

const charcoal: Stock = { background: hex(PRESENTATION_DARK_THEME.bg), ink: lightText, secondary: subtle,
  accent: lime, line: hex(PRESENTATION_DARK_THEME.lineStrong) };
const cobalt: Stock = { background: BRAND, ink: white, secondary: blue[0], accent: white, line: blue[2] };
const cool: Stock = { background: SURFACE_SUB, ink: INK_100, secondary: INK_70, accent: BRAND, line: hex(REPORT_PALETTE.lineStrong) };
const page: Stock = { ...cool, background: white };

// Cover, divider and closing form a family. Body pages share the same light
// paper, status palette and plot semantics, including in a dark console.
export type Template = {
  id: DeckStyle;
  sheets: Record<Master, Stock>;
  graphic: 'planes' | 'orbit' | 'contour';
  masthead: 'left' | 'inset';
  cover: { label: Box; headline: Box; detail: Box; notice: Box; art: Box; size: number };
  summary: 'column' | 'row';
  timeline: 'horizontal' | 'vertical';
};

const covers = {
  landscape: {
    label: box(56, 143, 655, 40), headline: box(54, 207, 665, 214),
    detail: box(56, 432, 663, 73), notice: box(56, 510, 670, 49), art: box(746, 65, 501, 493), size: 58,
  },
  report: {
    label: box(56, 125, 683, 44), headline: box(54, 179, 680, 222),
    detail: box(56, 415, 680, 78), notice: box(56, 506, 680, 52), art: box(741, 86, 496, 462), size: 61,
  },
  review: {
    label: box(56, 124, 1104, 42), headline: box(54, 185, 1136, 186),
    detail: box(56, 385, 1080, 64), notice: box(56, 456, 866, 60), art: box(0, 381, 1280, 216), size: 64,
  },
} satisfies Record<string, Template['cover']>;

const collection: Record<DeckStyle, Template> = {
  atlas: { id: 'atlas', graphic: 'planes', cover: covers.landscape, masthead: 'left', summary: 'row', timeline: 'horizontal',
    sheets: { Cover: cool, Chapter: cobalt, Closing: cool, Briefing: page, Evidence: page } },
  signal: { id: 'signal', graphic: 'orbit', cover: covers.report, masthead: 'inset', summary: 'column', timeline: 'vertical',
    sheets: { Cover: charcoal, Chapter: charcoal, Closing: charcoal, Briefing: page, Evidence: page } },
  review: { id: 'review', graphic: 'contour', cover: covers.review, masthead: 'left', summary: 'row', timeline: 'horizontal',
    sheets: { Cover: cobalt, Chapter: cool, Closing: cobalt, Briefing: page, Evidence: page } },
};

export function selectTemplate(key?: ReportMeta['purpose'], choice?: TemplateChoice): Template {
  if (choice && deckStyles.some(id => id === choice)) return collection[choice as DeckStyle];
  if (key === 'investigation') return collection.signal;
  if (key === 'review') return collection.review;
  return collection.atlas;
}

// Positive, non-overlapping design slots on a 16:9 artboard. Slots shared
// across outputs are expressed once, always in the same CSS pixel space.
const { marginX: x, contentWidth: width, bodyY: y, bodyHeight, footerLineY } = DECK_LAYOUT;
const { twoCol, chartInsight, tableSummary } = DECK_SLOTS;
const side = (w: number, gap: number, h = bodyHeight) => [
  box(x, y, w, h), box(x + w + gap, y, width - w - gap, h),
] as const;
export const slots = {
  masthead: { title: box(x, 74, width, 84), counter: box(167, 14, 120, 34), section: box(298, 14, 934, 34) },
  body: box(x, y, width, bodyHeight),
  chart: { full: box(x, y, width, bodyHeight), pair: side(twoCol.width, twoCol.gap),
    split: side(chartInsight.chartW, chartInsight.gap), strip: box(x, y, width, 362), notes: box(x, 550, width, 90) },
  table: { full: box(x, y, width, bodyHeight), split: side(tableSummary.tableW, tableSummary.gap) },
  overview: {
    row: { stats: box(x, y, width, 116), text: box(x, 312, 584, 328), chart: box(672, 312, 560, 328) },
    column: { stats: box(x, y, 306, 464), text: box(390, y, 842, 138), chart: box(390, 326, 842, 314) },
  },
  footer: { ref: box(x, footerLineY + 6, 494, 42), status: box(554, footerLineY + 6, 523, 42),
    page: box(1088, footerLineY + 6, 144, 42) },
};
