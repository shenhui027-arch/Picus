import { getExportChartTheme, PRESENTATION_DARK_THEME } from './exportTheme';

export interface ChartTheme {
  scheme: 'light' | 'dark';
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
  info?: string;
  ok: string;
  warn: string;
  danger: string;
  okSoft?: string;
  warnSoft?: string;
  badSoft?: string;
  bar: string;
  series: string[];
  sequential?: string[];
  fontSans: string;
  fontMono: string;
}

export const SERIES_VAR_COUNT = 6;
export const SEQUENTIAL_VAR_COUNT = 5;

const FALLBACK_SERIES = PRESENTATION_DARK_THEME.series;
const FALLBACK_SEQUENTIAL = PRESENTATION_DARK_THEME.sequential;

/** Resolve colors at the chart, including a light report nested in a dark console. */
export function readChartTheme(element?: Element | null): ChartTheme {
  if (typeof window === 'undefined' || typeof getComputedStyle !== 'function') {
    return {
      ...PRESENTATION_DARK_THEME,
      okSoft: '#142d24',
      series: [...FALLBACK_SERIES],
      sequential: [...FALLBACK_SEQUENTIAL],
    };
  }
  const node = element ?? document.documentElement;
  const style = getComputedStyle(node);
  const scope = node.closest('.report-theme-light, [data-theme], [data-picus-theme]');
  const light = scope?.matches('.report-theme-light, [data-picus-theme="light"], [data-theme="light"]');
  const base = getExportChartTheme(light ? 'light' : 'dark');
  const token = (name: string, fallback: string) => style.getPropertyValue(name).trim() || fallback;
  return {
    scheme: base.scheme,
    bg: token('--color-bg', base.bg),
    panel: token('--color-panel', base.panel),
    panel2: token('--color-panel-2', base.panel2),
    gridLine: token('--chart-grid', base.gridLine ?? base.line),
    line: token('--color-line', base.line),
    lineStrong: token('--color-line-strong', base.lineStrong),
    text: token('--color-fg', base.text),
    muted: token('--color-muted', base.muted),
    dim: token('--color-dim', base.dim),
    accent: token('--color-accent-fg', base.accent),
    info: token('--color-info', base.info),
    ok: token('--color-ok', base.ok),
    warn: token('--color-warn', base.warn),
    danger: token('--color-bad', base.danger),
    okSoft: token('--color-ok-soft', base.scheme === 'light' ? '#e2f3eb' : '#142d24'),
    warnSoft: token('--color-warn-soft', base.warnSoft),
    badSoft: token('--color-bad-soft', base.badSoft),
    bar: token('--color-bar', base.bar),
    series: base.series.map((color, i) => token(`--color-series-${i + 1}`, color)),
    sequential: (base.sequential.length ? base.sequential : FALLBACK_SEQUENTIAL).map((color, i) =>
      token(`--chart-seq-${i + 1}`, color),
    ),
    fontSans: style.fontFamily || token('--font-sans', base.fontSans),
    fontMono: token('--font-mono', base.fontMono),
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
