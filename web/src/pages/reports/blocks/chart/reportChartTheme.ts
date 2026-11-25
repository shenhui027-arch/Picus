/**
 * The report chart theme (docs/设计/报告体系重设计.md §3.3 palette, §3.6 ECharts parameters,
 * §3.7 number formats). One source for the console, the A4 document, the 16:9 deck and
 * thumbnails; only the mode changes sizes and colours.
 */

/** Where a chart is drawn. */
export type ChartMode = 'screen-dark' | 'screen-light' | 'print-a4' | 'slide-16x9';

/** Categorical palette: five colours, none of them red, green or amber (those mean status). */
export const CATEGORICAL_TOKENS = [
  '--chart-cat-1',
  '--chart-cat-2',
  '--chart-cat-3',
  '--chart-cat-4',
  '--chart-cat-5',
] as const;

/** Sequential (one hue) and status tokens charts may use. */
export const SEQUENTIAL_TOKENS = ['--chart-seq-1', '--chart-seq-2', '--chart-seq-3', '--chart-seq-4', '--chart-seq-5'] as const;
export const STATUS_TOKENS = { ok: '--color-ok', warn: '--color-warn', bad: '--color-bad', neutral: '--chart-neutral' } as const;

/** Resolved theme values for one mode: what buildOption needs, in px and CSS colours. */
export interface ReportChartTheme {
  mode: ChartMode;
  fontFamily: string;
  fontSize: { tick: number; label: number; title: number; annotation: number }; // px, never below 11 on screen
  colors: {
    categorical: string[]; // CATEGORICAL_TOKENS resolved
    sequential: string[];
    ok: string;
    warn: string;
    bad: string;
    neutral: string;
    text: string;
    muted: string;
    axis: string;
    grid: string;
    background: string;
    tooltipBg: string;
    tooltipText: string;
  };
  line: { width: number; areaOpacity: number; endLabel: boolean };
  grid: { top: number; right: number; bottom: number; left: number };
  axis: { showSplitLines: 'y' | 'none'; tickCount: number };
}

/** Returns the theme for a mode. Colours read from CSS custom properties when a document is given, else the built-in light/dark values. */
export function reportChartTheme(mode: ChartMode, doc?: Document): ReportChartTheme {
  void mode;
  void doc;
  throw new Error('TODO(agy)');
}

/** One scale for a whole axis: every tick and label in the same unit and digits (no "1.02 s" next to "900 ms"). */
export interface ValueScale {
  divisor: number;
  unit: string; // display unit, e.g. "ms", "s", "MB/s", "%"
  digits: number;
}

/** Chooses the scale for all values of an axis given their base unit (s, bytes, bytes/s, percent, count, ...). */
export function pickScale(values: number[], unit: string): ValueScale {
  void values;
  void unit;
  throw new Error('TODO(agy)');
}

/** How a series should be drawn: the four degraded cases replace the plain chart (§3.6). */
export type SeriesShape = 'empty' | 'zero' | 'flat' | 'sparse' | 'normal';

/**
 * Classifies a series over its query window: empty (no samples), zero (all 0), flat (within a small
 * relative band), sparse (too few samples for the window and step to draw a line — never join two
 * points across the window), normal.
 */
export function classifySeries(points: [number, number | null][], windowMs: number, stepMs: number): SeriesShape {
  void points;
  void windowMs;
  void stepMs;
  throw new Error('TODO(agy)');
}
