import type { ChartTheme } from './theme';

declare const __PICUS_CHART_PALETTES__: Record<'light' | 'dark', ChartTheme>;

/** The same palette as the console, with a white canvas for paper and slides. */
export const PRESENTATION_LIGHT_THEME: ChartTheme = {
  ...__PICUS_CHART_PALETTES__.light, bg: '#ffffff', panel: '#ffffff',
};
export const PRESENTATION_DARK_THEME: ChartTheme = __PICUS_CHART_PALETTES__.dark;

export function getExportChartTheme(mode: 'light' | 'dark'): ChartTheme {
  return mode === 'dark' ? PRESENTATION_DARK_THEME : PRESENTATION_LIGHT_THEME;
}
