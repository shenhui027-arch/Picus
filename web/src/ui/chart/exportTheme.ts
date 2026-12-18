import type { ChartTheme } from './theme';

export interface ExportTheme extends ChartTheme {
  sequential: string[];
  warnSoft: string;
  badSoft: string;
  badText: string;
  info: string;
  topology: Record<string, string>;
}

declare const __PICUS_CHART_PALETTES__: Record<'light' | 'dark', ExportTheme>;

/** The same palette as the console, with a white canvas for paper and slides. */
export const PRESENTATION_LIGHT_THEME: ExportTheme = {
  ...__PICUS_CHART_PALETTES__.light, bg: '#ffffff', panel: '#ffffff',
};
export const PRESENTATION_DARK_THEME: ExportTheme = __PICUS_CHART_PALETTES__.dark;

export function getExportChartTheme(mode: 'light' | 'dark'): ExportTheme {
  return mode === 'dark' ? PRESENTATION_DARK_THEME : PRESENTATION_LIGHT_THEME;
}
