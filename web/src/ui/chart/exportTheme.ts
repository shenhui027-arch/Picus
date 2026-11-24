import type { ChartTheme } from './theme';

const FONT_SANS =
  "'Segoe UI', -apple-system, BlinkMacSystemFont, 'PingFang SC', 'Microsoft YaHei', 'Noto Sans CJK SC', sans-serif";
const FONT_MONO = "'Cascadia Mono', 'SF Mono', Consolas, 'Liberation Mono', Menlo, ui-monospace, monospace";

/** High-contrast white-canvas palette for PPT exports, PDF slides, and light offline HTML. */
export const PRESENTATION_LIGHT_THEME: ChartTheme = {
  bg: '#ffffff',
  panel: '#ffffff',
  panel2: '#f1f5f9',
  gridLine: '#e2e8f0',
  line: '#cbd5e1',
  lineStrong: '#94a3b8',
  text: '#0f172a',
  muted: '#475569',
  dim: '#64748b',
  accent: '#4f46e5',
  ok: '#059669',
  warn: '#d97706',
  danger: '#dc2626',
  bar: '#64748b',
  series: ['#2563eb', '#059669', '#d97706', '#7c3aed', '#dc2626', '#0891b2'],
  fontSans: FONT_SANS,
  fontMono: FONT_MONO,
};

/** Dark console palette for dark-mode offline HTML exports. */
export const PRESENTATION_DARK_THEME: ChartTheme = {
  bg: '#0b0b0f',
  panel: '#121218',
  panel2: '#1c1c24',
  gridLine: '#26262f',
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
  series: ['#60a5fa', '#4ade80', '#fbbf24', '#a78bfa', '#f87171', '#2dd4bf'],
  fontSans: FONT_SANS,
  fontMono: FONT_MONO,
};

export function getExportChartTheme(mode: 'light' | 'dark'): ChartTheme {
  return mode === 'dark' ? PRESENTATION_DARK_THEME : PRESENTATION_LIGHT_THEME;
}
