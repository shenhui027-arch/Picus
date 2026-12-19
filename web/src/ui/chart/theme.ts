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

const themeCache = new Map<string, ChartTheme>();
const motionCache = new Map<string, { base: number; slow: number }>();

function resolveScope(element?: Element | null): { node: Element; light: boolean } {
  const node = element ?? document.documentElement;
  const scope = node.closest('.report-theme-light, [data-theme], [data-picus-theme]');
  const light = Boolean(scope?.matches('.report-theme-light, [data-picus-theme="light"], [data-theme="light"]'));
  return { node, light };
}

function rootPaletteKey(): string {
  const root = document.documentElement;
  const mode = root.dataset.theme === 'light' ? 'light' : 'dark';
  const cssText = root.style?.cssText ?? '';
  if (!cssText.includes('--picus-')) return mode;
  const overrides = cssText.split(';').filter(rule => rule.trimStart().startsWith('--picus-'));
  return [mode, ...overrides].join(';');
}

function scopeCacheKey(light: boolean, paletteKey?: string | number): string {
  return `${paletteKey !== undefined ? String(paletteKey) : rootPaletteKey()}|${light ? 'light' : 'dark'}`;
}

/** Resolve colors at the chart, including a light report nested in a dark console. */
export function readChartTheme(element?: Element | null, paletteKey?: string | number): ChartTheme {
  if (typeof window === 'undefined' || typeof getComputedStyle !== 'function') {
    return {
      ...PRESENTATION_DARK_THEME,
      series: [...FALLBACK_SERIES],
      sequential: [...FALLBACK_SEQUENTIAL],
    };
  }
  const { node, light } = resolveScope(element);
  const key = scopeCacheKey(light, paletteKey);
  const cached = themeCache.get(key);
  if (cached) return cached;

  const style = getComputedStyle(node);
  const base = getExportChartTheme(light ? 'light' : 'dark');
  const token = (name: string, fallback: string) => style.getPropertyValue(name).trim() || fallback;
  const resolved: ChartTheme = {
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
    okSoft: token('--color-ok-soft', base.okSoft ?? ''),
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
  if (themeCache.size > 32) themeCache.clear();
  themeCache.set(key, resolved);
  return resolved;
}

/** Read and cache CSS motion durations (`--picus-base`, `--picus-slow`) per `(paletteKey, isLightScope)`. */
export function readMotionDurations(element?: Element | null, paletteKey?: string | number): { base: number; slow: number } {
  if (typeof window === 'undefined' || typeof getComputedStyle !== 'function') {
    return { base: 0, slow: 0 };
  }
  const { node, light } = resolveScope(element);
  const key = scopeCacheKey(light, paletteKey);
  const cached = motionCache.get(key);
  if (cached) return cached;

  const style = getComputedStyle(node);
  const durations = {
    base: parseFloat(style.getPropertyValue('--picus-base')) || 0,
    slow: parseFloat(style.getPropertyValue('--picus-slow')) || 0,
  };
  if (motionCache.size > 32) motionCache.clear();
  motionCache.set(key, durations);
  return durations;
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
