import { PRESENTATION_DARK_THEME } from '../../ui/chart/exportTheme';
import { DECK_LAYOUT, REPORT_PALETTE } from './layoutTokens';
import type { ReportMeta } from './reportDoc';
import type { TemplateTheme } from './types';
import { box, type Box } from './pptxLayout';
import { BAD, BRAND, INK_100, INK_50, INK_70, LINE_WEAK, OK, SURFACE_SUB, WARN } from './wordStyles';

// This registry is the only template input. No markup, file names, arbitrary
// colors, coordinates or type sizes are ever accepted from a report.
export const deckStyles = ['atlas', 'signal', 'review', 'pulse', 'folio'] as const;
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
const dark = PRESENTATION_DARK_THEME;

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
const cyan = hex(dark.info);
const night: Stock = { ...charcoal, accent: cyan };
const page: Stock = { ...cool, background: white };

// The theme belongs to the selected template. A console theme switch cannot
// change the document. Office and browser adapters consume the same table
// paints and plot series, even when a table spans multiple sheets.
interface Interior {
  scheme: 'light' | 'dark';
  panel: string;
  line: string;
  head: string;
  headInk: string;
  alternate: string;
  series: readonly string[];
  semanticInk: (color: string) => string;
}

const paper: Interior = {
  scheme: 'light', panel: SURFACE_SUB, line: LINE_WEAK, head: INK_100, headInk: white,
  alternate: SURFACE_SUB, series: brand.series, semanticInk: color => color,
};

// Only semantic colors coming from the shared document/table formatter
// need translating. Unknown styles are never accepted from report data.
const darkTones = new Map([
  [INK_100, lightText], [INK_70, subtle], [INK_50, subtle], [BRAND, lime],
  [BAD, hex(dark.danger)], [OK, hex(dark.ok)], [WARN, hex(dark.warn)],
  [hex(REPORT_PALETTE.info), hex(dark.info)],
]);
const darkInterior: Interior = {
  scheme: 'dark', panel: graphite, line: hex(dark.line), head: hex(dark.panel2), headInk: lime,
  alternate: graphite, series: [lime, ...dark.series.map(hex).filter(value => value !== lime), hex(dark.danger), lightText],
  semanticInk: color => darkTones.get(color) ?? lightText,
};

export type Template = {
  id: DeckStyle;
  sheets: Record<Master, Stock>;
  interior: Interior;
  graphic: 'planes' | 'orbit' | 'contour' | 'frequency' | 'aperture';
  masthead: 'line' | 'index' | 'band' | 'meter' | 'ledger';
  cover: { label: Box; headline: Box; detail: Box; notice: Box; art: Box; size: number };
  agenda: 'list' | 'rail' | 'columns';
  summary: 'column' | 'row' | 'brief' | 'focus' | 'report';
  timeline: 'horizontal' | 'vertical';
};

export function tablePaint(template: Template, index: number) {
  const { interior, sheets } = template;
  return {
    fill: !index ? interior.head : index % 2 ? sheets.Evidence.background : interior.alternate,
    ink: !index ? interior.headInk : sheets.Evidence.ink,
    line: interior.line,
  };
}

export function mastheadStock(template: Template, master: Master): Stock {
  return template.masthead === 'band' && (master === 'Briefing' || master === 'Evidence')
    ? template.sheets.Cover : template.sheets[master];
}

const covers = {
  landscape: {
    label: box(56, 143, 655, 40), headline: box(54, 207, 665, 214),
    detail: box(56, 432, 663, 73), notice: box(56, 510, 670, 49), art: box(746, 65, 501, 493), size: 58,
  },
  report: {
    label: box(56, 125, 683, 44), headline: box(54, 179, 680, 222),
    detail: box(56, 415, 680, 78), notice: box(56, 506, 680, 52), art: box(741, 86, 496, 462), size: 61,
  },
  pulse: {
    label: box(56, 156, 695, 42), headline: box(54, 205, 696, 212),
    detail: box(56, 436, 690, 73), notice: box(56, 510, 690, 49), art: box(748, 85, 532, 493), size: 57,
  },
  folio: {
    label: box(56, 154, 658, 42), headline: box(54, 213, 662, 196),
    detail: box(56, 426, 659, 74), notice: box(56, 506, 660, 49), art: box(762, 100, 464, 464), size: 56,
  },
  review: {
    label: box(56, 124, 1104, 42), headline: box(54, 185, 1136, 186),
    detail: box(56, 385, 1080, 64), notice: box(56, 456, 866, 60), art: box(0, 381, 1280, 216), size: 64,
  },
} satisfies Record<string, Template['cover']>;

// The dark performance and white editorial templates have different
// information hierarchies, not just alternate paper colors.
const spectrum: Interior = {
  ...darkInterior, head: graphite, headInk: cyan, alternate: charcoal.background,
  series: [cyan, lime, ...darkInterior.series.slice(2)],
  semanticInk: color => color === BRAND ? cyan : darkInterior.semanticInk(color),
};

const collection: Record<DeckStyle, Template> = {
  pulse: { id: 'pulse', graphic: 'frequency', cover: covers.pulse, masthead: 'meter', agenda: 'columns', summary: 'focus',
    timeline: 'vertical', interior: spectrum,
    sheets: { Cover: night, Chapter: night, Closing: night, Briefing: night, Evidence: night } },
  folio: { id: 'folio', graphic: 'aperture', cover: covers.folio, masthead: 'ledger', agenda: 'list', summary: 'report',
    timeline: 'horizontal', interior: { ...paper, head: white, headInk: BRAND, alternate: white },
    sheets: { Cover: page, Chapter: cool, Closing: page, Briefing: page, Evidence: page } },
  atlas: { id: 'atlas', graphic: 'planes', cover: covers.landscape, interior: paper, masthead: 'line', agenda: 'list', summary: 'row', timeline: 'horizontal',
    sheets: { Cover: cool, Chapter: cobalt, Closing: cool, Briefing: page, Evidence: page } },
  signal: { id: 'signal', graphic: 'orbit', cover: covers.report, interior: darkInterior, masthead: 'index', agenda: 'rail', summary: 'column', timeline: 'vertical',
    sheets: { Cover: charcoal, Chapter: charcoal, Closing: charcoal, Briefing: charcoal, Evidence: charcoal } },
  review: { id: 'review', graphic: 'contour', cover: covers.review, masthead: 'band', agenda: 'columns', summary: 'brief', timeline: 'horizontal',
    interior: { ...paper, head: SURFACE_SUB, headInk: BRAND, alternate: white },
    sheets: { Cover: cobalt, Chapter: cool, Closing: cobalt, Briefing: page, Evidence: page } },
};

export function selectTemplate(key?: ReportMeta['purpose'], choice?: TemplateChoice): Template {
  if (choice && deckStyles.some(id => id === choice)) return collection[choice as DeckStyle];
  if (key === 'investigation') return collection.signal;
  if (key === 'review') return collection.review;
  return collection.atlas;
}

/** Maps a report/custom-template visual theme to its matching 16:9 deck preset. */
export function themeToDeckChoice(theme?: TemplateTheme | string): TemplateChoice {
  switch (theme) {
    case 'editorial':
      return 'folio';
    case 'executive':
      return 'review';
    case 'compact':
      return 'atlas';
    case 'technical':
      return 'pulse';
    default:
      return 'auto';
  }
}

// Positive, non-overlapping design slots on a 16:9 artboard. Slots shared
// across outputs are expressed once, always in the same CSS pixel space.
const { marginX: x, contentWidth: width, bodyY: y, bodyHeight, footerLineY } = DECK_LAYOUT;
const pairGap = 32;
const half = (width - pairGap) / 2;
const side = (w: number, gap: number, h = bodyHeight) => [
  box(x, y, w, h), box(x + w + gap, y, width - w - gap, h),
] as const;
export const slots = {
  masthead: { title: box(x, DECK_LAYOUT.titleY, width, DECK_LAYOUT.titleHeight), counter: box(167, 14, 120, 34), section: box(298, 14, 934, 34) },
  body: box(x, y, width, bodyHeight),
  agenda: {
    list: [box(x, y, width, bodyHeight)],
    rail: [box(376, y, 856, bodyHeight)],
    columns: side(half - 12, pairGap + 24),
    index: box(x, y, 282, bodyHeight),
  },
  comparison: { label: box(x, 187, width, 59), before: box(x, 270, 404, 232),
    after: box(510, 270, 410, 232), change: box(956, 270, 276, 232) },
  chart: { full: box(x, y, width, bodyHeight), pair: side(half, pairGap),
    split: side(800, DECK_LAYOUT.gutter), strip: box(x, y, width, 362), notes: box(x, 550, width, 90) },
  table: {
    full: box(x, y, width, 400),
    source: box(x, 588, width, 52),
  },
  overview: {
    row: { stats: box(x, y, width, 116), text: box(x, 312, 584, 328), chart: box(672, 312, 560, 328) },
    brief: { lead: box(x, y, width, 85), stats: box(x, 276, 431, 364),
      text: box(516, 276, 716, 94), chart: box(516, 378, 716, 262) },
    article: { lead: box(x, 187, 547, 410), text: box(652, 187, 580, 410) },
    focus: { lead: box(x, y, 808, 84), chart: box(x, 272, 808, 368), stats: box(888, y, 344, bodyHeight) },
    report: { lead: box(x, y, width, 80), stats: box(x, 518, width, 122),
      text: box(x, 266, 455, 228), chart: box(541, 258, 691, 248) },
    column: { stats: box(x, y, 306, 464), text: box(390, y, 842, 162), chart: box(390, 350, 842, 290) },
  },
  footer: { ref: box(x, footerLineY + 6, 494, 42), status: box(554, footerLineY + 6, 523, 42),
    page: box(1088, footerLineY + 6, 144, 42) },
};
