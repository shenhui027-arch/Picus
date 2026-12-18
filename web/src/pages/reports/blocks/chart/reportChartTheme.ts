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

const DEFAULT_FONT_SANS =
  "'Segoe UI', -apple-system, BlinkMacSystemFont, 'PingFang SC', 'Microsoft YaHei', 'Noto Sans CJK SC', sans-serif";

const DARK_COLORS = {
  categorical: ['#6ea8fe', '#3cc5cf', '#a994ff', '#e77fc3', '#9aa7c2'],
  sequential: ['#162033', '#1e3a66', '#2d5ea8', '#6a9cf0', '#dce9ff'],
  ok: '#4ade80',
  warn: '#fbbf24',
  bad: '#f87171',
  neutral: '#6b7280',
  text: '#ececf1',
  muted: '#7c7c8a',
  axis: '#34343f',
  grid: '#22222b',
  background: '#121218',
  tooltipBg: '#1c1c24',
  tooltipText: '#ececf1',
};

const LIGHT_COLORS = {
  categorical: ['#2f6fde', '#0e9aa7', '#7a5af8', '#c2409a', '#5b6b8c'],
  sequential: ['#eef4fe', '#a9c6f8', '#789ff0', '#2a59c4', '#173b8f'],
  ok: '#0b7a53',
  warn: '#b45309',
  bad: '#c62828',
  neutral: '#9aa4b2',
  text: '#0f172a',
  muted: '#64748b',
  axis: '#cbd5e1',
  grid: '#e8edf3',
  background: '#ffffff',
  tooltipBg: '#ffffff',
  tooltipText: '#0f172a',
};

function readToken(style: CSSStyleDeclaration | null, token: string, fallback: string): string {
  if (!style) return fallback;
  const val = style.getPropertyValue(token).trim();
  return val || fallback;
}

function resolveColorStyle(mode: ChartMode, doc?: Document): CSSStyleDeclaration | null {
  if (!doc || typeof getComputedStyle !== 'function') return null;
  if (mode === 'screen-dark') {
    return getComputedStyle(doc.documentElement);
  }
  const lightEl =
    doc.documentElement.getAttribute('data-theme') === 'light'
      ? doc.documentElement
      : doc.querySelector('.report-theme-light');
  return lightEl ? getComputedStyle(lightEl) : null;
}

/** Returns the theme for a mode. Colours read from CSS custom properties when a document is given, else the built-in light/dark values. */
export function reportChartTheme(mode: ChartMode, doc?: Document): ReportChartTheme {
  const isDark = mode === 'screen-dark';
  const base = isDark ? DARK_COLORS : LIGHT_COLORS;
  const style = resolveColorStyle(mode, doc);
  const rootStyle = doc && typeof getComputedStyle === 'function' ? getComputedStyle(doc.documentElement) : null;

  const fontFamily = readToken(rootStyle ?? style, '--font-sans', DEFAULT_FONT_SANS);
  const mutedFallback = mode === 'print-a4' || mode === 'slide-16x9' ? '#475569' : base.muted;

  const colors: ReportChartTheme['colors'] = {
    categorical: CATEGORICAL_TOKENS.map((tok, i) => readToken(style, tok, base.categorical[i])),
    sequential: SEQUENTIAL_TOKENS.map((tok, i) => readToken(style, tok, base.sequential[i])),
    ok: readToken(style, STATUS_TOKENS.ok, base.ok),
    warn: readToken(style, STATUS_TOKENS.warn, base.warn),
    bad: readToken(style, STATUS_TOKENS.bad, base.bad),
    neutral: readToken(style, STATUS_TOKENS.neutral, base.neutral),
    text: readToken(style, '--color-fg', base.text),
    muted: readToken(style, '--color-muted', mutedFallback),
    axis: readToken(style, '--color-line-strong', base.axis),
    grid: readToken(style, '--chart-grid', base.grid),
    background: readToken(style, '--color-panel', base.background),
    tooltipBg: readToken(style, isDark ? '--color-panel-2' : '--color-panel', base.tooltipBg),
    tooltipText: readToken(style, '--color-fg', base.tooltipText),
  };

  if (mode === 'slide-16x9') {
    return {
      mode,
      fontFamily,
      fontSize: { tick: 13, label: 13, title: 18, annotation: 12 },
      colors,
      line: { width: 3, areaOpacity: 0.14, endLabel: true },
      grid: { top: 16, right: 24, bottom: 36, left: 8 },
      axis: { showSplitLines: 'y', tickCount: 3 },
    };
  }

  if (mode === 'print-a4') {
    return {
      mode,
      fontFamily,
      fontSize: { tick: 11, label: 11, title: 15, annotation: 11 },
      colors,
      line: { width: 1.67, areaOpacity: 0.10, endLabel: true },
      grid: { top: 12, right: 16, bottom: 28, left: 8 },
      axis: { showSplitLines: 'y', tickCount: 4 },
    };
  }

  return {
    mode,
    fontFamily,
    fontSize: { tick: 12, label: 12, title: 14, annotation: 11 },
    colors,
    line: { width: 2, areaOpacity: 0.12, endLabel: true },
    grid: { top: 12, right: 16, bottom: 28, left: 8 },
    axis: { showSplitLines: 'y', tickCount: 4 },
  };
}

/** Inline SVG inherits the palette of its container, including the separate paper theme. */
export function reportSvgTheme(mode: 'screen-dark' | 'print-a4' = 'screen-dark'): ReportChartTheme {
  return {
    ...reportChartTheme(mode),
    colors: {
      categorical: CATEGORICAL_TOKENS.map(token => 'var(' + token + ')'),
      sequential: SEQUENTIAL_TOKENS.map(token => 'var(' + token + ')'),
      ok: 'var(--color-ok)',
      warn: 'var(--color-warn)',
      bad: 'var(--color-bad)',
      neutral: 'var(--chart-neutral)',
      text: 'var(--color-fg)',
      muted: 'var(--color-muted)',
      axis: 'var(--color-line-strong)',
      grid: 'var(--chart-grid)',
      background: 'var(--color-panel)',
      tooltipBg: 'var(--color-panel-2)',
      tooltipText: 'var(--color-fg)',
    },
  };
}

/** One scale for a whole axis: every tick and label in the same unit and digits (no "1.02 s" next to "900 ms"). */
export interface ValueScale {
  divisor: number;
  unit: string; // display unit, e.g. "ms", "s", "MB/s", "%"
  digits: number;
}

function areScaledIntegers(values: number[], divisor: number): boolean {
  return values.every(v => {
    const scaled = v / divisor;
    return Math.abs(scaled - Math.round(scaled)) < 1e-6;
  });
}

function pickBinaryScale(maxAbs: number, units: readonly string[]): { divisor: number; unit: string; digits: number } {
  let idx = 0;
  let val = maxAbs;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx += 1;
  }
  return {
    divisor: 1024 ** idx,
    unit: units[idx],
    digits: idx === 0 ? 0 : 1,
  };
}

/** Chooses the scale for all values of an axis given their base unit (s, bytes, bytes/s, percent, count, ...). */
export function pickScale(values: number[], unit: string): ValueScale {
  const finite = values.filter((v): v is number => typeof v === 'number' && Number.isFinite(v));
  const maxAbs = finite.length > 0 ? Math.max(...finite.map(v => Math.abs(v))) : 0;
  const nonZero = finite.filter(v => v !== 0);
  const u = (unit ?? '').trim();

  if (u === 's') {
    if (maxAbs > 0 && maxAbs < 1) {
      const maxMs = maxAbs * 1000;
      const digits = maxMs < 10 && !areScaledIntegers(nonZero, 0.001) ? 1 : 0;
      return { divisor: 0.001, unit: 'ms', digits };
    }
    if (maxAbs >= 3600) {
      const maxH = maxAbs / 3600;
      return { divisor: 3600, unit: 'h', digits: maxH < 10 && !areScaledIntegers(nonZero, 3600) ? 1 : 0 };
    }
    if (maxAbs >= 60) {
      const maxMin = maxAbs / 60;
      return { divisor: 60, unit: 'min', digits: maxMin < 10 && !areScaledIntegers(nonZero, 60) ? 1 : 0 };
    }
    if (maxAbs === 0) return { divisor: 1, unit: 's', digits: 0 };
    return { divisor: 1, unit: 's', digits: areScaledIntegers(nonZero, 1) ? 0 : maxAbs < 10 ? 2 : 1 };
  }

  if (u === 'ms') {
    if (maxAbs >= 60_000) {
      const maxMin = maxAbs / 60_000;
      return { divisor: 60_000, unit: 'min', digits: maxMin < 10 && !areScaledIntegers(nonZero, 60_000) ? 1 : 0 };
    }
    if (maxAbs >= 1000) {
      const maxS = maxAbs / 1000;
      return { divisor: 1000, unit: 's', digits: areScaledIntegers(nonZero, 1000) ? 0 : maxS < 10 ? 2 : 1 };
    }
    if (maxAbs === 0) return { divisor: 1, unit: 'ms', digits: 0 };
    return { divisor: 1, unit: 'ms', digits: maxAbs < 10 && !areScaledIntegers(nonZero, 1) ? 1 : 0 };
  }

  if (u === 'min') {
    if (maxAbs >= 60) {
      return { divisor: 60, unit: 'h', digits: maxAbs / 60 < 10 ? 1 : 0 };
    }
    return { divisor: 1, unit: 'min', digits: maxAbs === 0 || areScaledIntegers(nonZero, 1) ? 0 : 1 };
  }

  if (u === 'bytes' || u === 'B' || u === 'byte') {
    return pickBinaryScale(maxAbs, ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB']);
  }

  if (u === 'bytes/s' || u === 'B/s' || u === 'byte/s') {
    return pickBinaryScale(maxAbs, ['B/s', 'KiB/s', 'MiB/s', 'GiB/s', 'TiB/s']);
  }

  if (u === 'bps' || u === 'bits/s') {
    const units = ['bps', 'Kbps', 'Mbps', 'Gbps', 'Tbps'];
    let idx = 0;
    let val = maxAbs;
    while (val >= 1000 && idx < units.length - 1) {
      val /= 1000;
      idx += 1;
    }
    return { divisor: 1000 ** idx, unit: units[idx], digits: idx === 0 ? 0 : 1 };
  }

  if (u === 'ratio' || u === '%' || u === 'percent' || u === 'pct') {
    const divisor = u === 'ratio' ? 0.01 : 1;
    return { divisor, unit: '%', digits: 2 };
  }

  if (u === 'pp') {
    if (maxAbs === 0) return { divisor: 1, unit: 'pp', digits: 0 };
    return { divisor: 1, unit: 'pp', digits: areScaledIntegers(nonZero, 1) ? 0 : maxAbs >= 10 ? 1 : 2 };
  }

  if (u === 'count' || u === '') {
    if (maxAbs >= 1e9) {
      return { divisor: 1e9, unit: 'G', digits: maxAbs / 1e9 < 10 ? 2 : 1 };
    }
    if (maxAbs >= 1e6) {
      return { divisor: 1e6, unit: 'M', digits: maxAbs / 1e6 < 10 ? 2 : 1 };
    }
    if (maxAbs >= 10_000) {
      return { divisor: 1e3, unit: 'K', digits: maxAbs / 1e3 < 100 ? 1 : 0 };
    }
    if (u === 'count' || maxAbs === 0 || areScaledIntegers(nonZero, 1)) {
      return { divisor: 1, unit: '', digits: 0 };
    }
    return { divisor: 1, unit: '', digits: maxAbs >= 100 ? 0 : maxAbs >= 10 ? 1 : 2 };
  }

  if (maxAbs === 0) return { divisor: 1, unit: u, digits: 0 };
  if (areScaledIntegers(nonZero, 1) && maxAbs >= 10) {
    return { divisor: 1, unit: u, digits: 0 };
  }
  return { divisor: 1, unit: u, digits: maxAbs >= 100 ? 0 : maxAbs >= 10 ? 1 : 2 };
}

/** How a series should be drawn: the four degraded cases replace the plain chart (§3.6). */
export type SeriesShape = 'empty' | 'zero' | 'flat' | 'sparse' | 'normal';

/**
 * Classifies a series over its query window: empty (no samples), zero (all 0), flat (within a small
 * relative band), sparse (too few samples for the window and step to draw a line — never join two
 * points across the window), normal.
 */
export function classifySeries(points: [number, number | null][], windowMs: number, stepMs: number): SeriesShape {
  const valid: [number, number][] = [];
  for (const pt of points) {
    const ts = pt?.[0];
    const v = pt?.[1];
    if (typeof ts === 'number' && Number.isFinite(ts) && typeof v === 'number' && Number.isFinite(v)) {
      valid.push([ts, v]);
    }
  }

  if (valid.length === 0) return 'empty';
  if (valid.length < 3) return 'sparse';
  if (valid.every(([, v]) => v === 0)) return 'zero';

  valid.sort((a, b) => a[0] - b[0]);

  if (stepMs > 0 && windowMs > stepMs * 4) {
    let hasAdjacent = false;
    for (let i = 1; i < valid.length; i += 1) {
      if (valid[i][0] - valid[i - 1][0] <= stepMs * 1.5) {
        hasAdjacent = true;
        break;
      }
    }
    if (!hasAdjacent) return 'sparse';
  }

  let min = Infinity;
  let max = -Infinity;
  for (const [, v] of valid) {
    if (v < min) min = v;
    if (v > max) max = v;
  }
  const denom = Math.max(Math.abs(max), Math.abs(min));
  if (denom > 0 && (max - min) / denom < 0.05) {
    return 'flat';
  }

  return 'normal';
}
