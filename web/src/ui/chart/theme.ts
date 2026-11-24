export interface ChartTheme {
  bg: string;
  panel: string;
  panel2: string;
  gridLine?: string;
  line: string;
  lineStrong: string;
  text: string;
  muted: string;
  dim: string;
  accent: string;
  ok: string;
  warn: string;
  danger: string;
  bar: string;
  series: string[];
  fontSans: string;
  fontMono: string;
}

export const SERIES_VAR_COUNT = 6;

const FALLBACK_SERIES = [
  '#60a5fa',
  '#4ade80',
  '#fbbf24',
  '#a78bfa',
  '#f87171',
  '#2dd4bf',
];

function cssVar(style: CSSStyleDeclaration, name: string, fallback: string): string {
  const val = style.getPropertyValue(name).trim();
  return val || fallback;
}

/** Reads chart design tokens from computed CSS variables so SVG, uPlot, and ECharts share one palette. */
export function readChartTheme(element?: Element | null): ChartTheme {
  if (typeof window === 'undefined' || typeof getComputedStyle !== 'function') {
    return {
      bg: '#0b0b0f',
      panel: '#121218',
      panel2: '#1c1c24',
      line: '#26262f',
      lineStrong: '#34343f',
      text: '#ececf1',
      muted: '#a1a1ae',
      dim: '#7c7c8a',
      accent: '#a78bfa',
      ok: '#4ade80',
      warn: '#fbbf24',
      danger: '#f87171',
      bar: '#3f3f4d',
      series: [...FALLBACK_SERIES],
      fontSans: 'Inter, system-ui, sans-serif',
      fontMono: 'ui-monospace, monospace',
    };
  }

  const rootStyle = getComputedStyle(document.documentElement);
  const elStyle = element ? getComputedStyle(element) : rootStyle;

  const series: string[] = [];
  for (let i = 0; i < SERIES_VAR_COUNT; i += 1) {
    series.push(cssVar(rootStyle, `--color-series-${i + 1}`, FALLBACK_SERIES[i]));
  }

  return {
    bg: cssVar(rootStyle, '--color-bg', '#0b0b0f'),
    panel: cssVar(rootStyle, '--color-panel', '#121218'),
    panel2: cssVar(rootStyle, '--color-panel-2', '#1c1c24'),
    line: cssVar(rootStyle, '--color-line', '#26262f'),
    lineStrong: cssVar(rootStyle, '--color-line-strong', '#34343f'),
    text: cssVar(rootStyle, '--color-fg', '#ececf1'),
    muted: cssVar(rootStyle, '--color-muted', '#a1a1ae'),
    dim: cssVar(rootStyle, '--color-dim', '#7c7c8a'),
    accent: cssVar(rootStyle, '--color-accent-fg', '#a78bfa'),
    ok: cssVar(rootStyle, '--color-ok', '#4ade80'),
    warn: cssVar(rootStyle, '--color-warn', '#fbbf24'),
    danger: cssVar(rootStyle, '--color-bad', '#f87171'),
    bar: cssVar(rootStyle, '--color-bar', '#3f3f4d'),
    series,
    fontSans: elStyle.fontFamily || cssVar(rootStyle, '--font-sans', 'Inter, system-ui, sans-serif'),
    fontMono: cssVar(rootStyle, '--font-mono', 'ui-monospace, monospace'),
  };
}

export function seriesColor(theme: ChartTheme, index: number): string {
  const len = theme.series.length || SERIES_VAR_COUNT;
  const i = ((index % len) + len) % len;
  return theme.series[i] ?? FALLBACK_SERIES[i % FALLBACK_SERIES.length];
}

export function prefersReducedMotion(): boolean {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return false;
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}
