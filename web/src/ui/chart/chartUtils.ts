import { useLayoutEffect, useRef, useState } from 'react';
import type { Tone } from '../Badge';
import { readChartTheme, seriesColor, type ChartTheme } from './theme';

export function resolveToneColor(theme: ChartTheme, tone: Tone | undefined, fallbackIndex = 0): string {
  switch (tone) {
    case 'ok':
      return theme.ok;
    case 'warn':
      return theme.warn;
    case 'bad':
      return theme.danger;
    case 'info':
      return theme.info ?? seriesColor(theme, 0);
    case 'neutral':
      return theme.dim;
    case 'accent':
      return theme.accent;
    default:
      return fallbackIndex === 0 ? theme.accent : seriesColor(theme, fallbackIndex);
  }
}

export function resolveCategoryColor(theme: ChartTheme, tone: Tone | undefined, color: string | undefined, index: number): string {
  if (color) return color;
  if (tone) return resolveToneColor(theme, tone, index);
  // Multi-category series deliberately pull from theme.series so dark #CEFA46 stays focal-only.
  return seriesColor(theme, index);
}

export function resolveToneSoft(theme: ChartTheme, tone: Tone | undefined): string {
  switch (tone) {
    case 'ok':
      return theme.okSoft ?? hexWithAlpha(theme.ok, 0.14);
    case 'warn':
      return theme.warnSoft ?? hexWithAlpha(theme.warn, 0.14);
    case 'bad':
      return theme.badSoft ?? hexWithAlpha(theme.danger, 0.14);
    case 'info':
      return hexWithAlpha(theme.info ?? seriesColor(theme, 0), 0.12);
    case 'accent':
      return hexWithAlpha(theme.accent, 0.12);
    default:
      return hexWithAlpha(theme.dim, 0.10);
  }
}

function parseRgbAlpha(color: string): [number, number, number, number] | null {
  const trimmed = color.trim();
  const hex3 = /^#([\da-f])([\da-f])([\da-f])$/i.exec(trimmed);
  if (hex3) {
    return [parseInt(hex3[1] + hex3[1], 16), parseInt(hex3[2] + hex3[2], 16), parseInt(hex3[3] + hex3[3], 16), 1];
  }
  const hex6 = /^#([\da-f]{2})([\da-f]{2})([\da-f]{2})$/i.exec(trimmed);
  if (hex6) {
    return [parseInt(hex6[1], 16), parseInt(hex6[2], 16), parseInt(hex6[3], 16), 1];
  }
  const hex8 = /^#([\da-f]{2})([\da-f]{2})([\da-f]{2})([\da-f]{2})$/i.exec(trimmed);
  if (hex8) {
    return [parseInt(hex8[1], 16), parseInt(hex8[2], 16), parseInt(hex8[3], 16), parseInt(hex8[4], 16) / 255];
  }
  const rgb = /^rgba?\(\s*([\d.]+)\s*,\s*([\d.]+)\s*,\s*([\d.]+)(?:\s*,\s*([\d.]+))?\s*\)$/i.exec(trimmed);
  if (rgb) {
    const a = rgb[4] !== undefined ? Math.max(0, Math.min(1, Number(rgb[4]))) : 1;
    return [Number(rgb[1]), Number(rgb[2]), Number(rgb[3]), a];
  }
  return null;
}

function channelLuminance(c: number): number {
  const s = Math.max(0, Math.min(1, c / 255));
  return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
}

function relativeLuminance(rgb: [number, number, number]): number {
  return 0.2126 * channelLuminance(rgb[0]) + 0.7152 * channelLuminance(rgb[1]) + 0.0722 * channelLuminance(rgb[2]);
}

function contrastRatio(l1: number, l2: number): number {
  return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
}

/** Pick whichever theme ink (dark or light) yields the higher WCAG contrast against `bgColor`. */
export function contrastInk(bgColor: string, theme: ChartTheme): string {
  const parsed = parseRgbAlpha(bgColor);
  if (!parsed) return theme.text;
  let [r, g, b, a] = parsed;
  if (a < 1) {
    const backdrop = parseRgbAlpha(theme.panel) ?? (theme.scheme === 'light' ? [253, 253, 254, 1] : [27, 29, 31, 1]);
    r = r * a + backdrop[0] * (1 - a);
    g = g * a + backdrop[1] * (1 - a);
    b = b * a + backdrop[2] * (1 - a);
  }
  const bgLum = relativeLuminance([r, g, b]);
  const darkInk = theme.scheme === 'light' ? theme.text : theme.bg;
  const lightInk = theme.scheme === 'dark' ? theme.text : theme.panel;
  const darkParsed = parseRgbAlpha(darkInk) ?? [20, 20, 25, 1];
  const lightParsed = parseRgbAlpha(lightInk) ?? [243, 244, 243, 1];
  const darkRatio = contrastRatio(bgLum, relativeLuminance([darkParsed[0], darkParsed[1], darkParsed[2]]));
  const lightRatio = contrastRatio(bgLum, relativeLuminance([lightParsed[0], lightParsed[1], lightParsed[2]]));
  return lightRatio >= darkRatio ? lightInk : darkInk;
}

export function hexWithAlpha(color: string, alpha: number): string {
  const clamped = Math.max(0, Math.min(1, alpha));
  const trimmed = color.trim();
  const hex3 = /^#([\da-f])([\da-f])([\da-f])$/i.exec(trimmed);
  if (hex3) {
    const r = parseInt(hex3[1] + hex3[1], 16);
    const g = parseInt(hex3[2] + hex3[2], 16);
    const b = parseInt(hex3[3] + hex3[3], 16);
    return `rgba(${r}, ${g}, ${b}, ${clamped})`;
  }
  const hex6 = /^#([\da-f]{2})([\da-f]{2})([\da-f]{2})$/i.exec(trimmed);
  if (hex6) {
    const r = parseInt(hex6[1], 16);
    const g = parseInt(hex6[2], 16);
    const b = parseInt(hex6[3], 16);
    return `rgba(${r}, ${g}, ${b}, ${clamped})`;
  }
  const rgb = /^rgba?\(\s*([\d.]+)\s*,\s*([\d.]+)\s*,\s*([\d.]+)/i.exec(trimmed);
  if (rgb) {
    return `rgba(${rgb[1]}, ${rgb[2]}, ${rgb[3]}, ${clamped})`;
  }
  return trimmed;
}

export function areaLinearGradient(color: string, topAlpha = 0.22, bottomAlpha = 0.02) {
  return {
    type: 'linear' as const,
    x: 0,
    y: 0,
    x2: 0,
    y2: 1,
    colorStops: [
      { offset: 0, color: hexWithAlpha(color, topAlpha) },
      { offset: 1, color: hexWithAlpha(color, bottomAlpha) },
    ],
  };
}

export function escapeHtml(text: string): string {
  return text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
}

export function formatStatValue(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '—';
  return Number.isInteger(value) ? value.toLocaleString() : value.toFixed(2).replace(/\.?0+$/, '');
}

export function formatOffsetMs(ms: number): string {
  if (!Number.isFinite(ms)) return '—';
  const abs = Math.abs(ms);
  if (abs < 1000) return `${Math.round(ms)}ms`;
  if (abs < 60_000) return `${(ms / 1000).toFixed(1)}s`;
  return `${(ms / 60_000).toFixed(1)}m`;
}

export function estimateTextWidth(text: string, fontSize = 11): number {
  let units = 0;
  for (const ch of text) {
    units += ch.charCodeAt(0) > 127 ? 1.0 : 0.6;
  }
  return Math.ceil(units * fontSize);
}

export function estimateMaxLabelWidth(labels: string[], minPx: number, maxPx: number, fontSize = 11): number {
  let widest = 0;
  for (const label of labels) {
    widest = Math.max(widest, estimateTextWidth(label, fontSize));
  }
  return Math.max(minPx, Math.min(maxPx, widest + 6));
}

export function buildTooltipHtml(
  theme: ChartTheme,
  heading: string,
  rows: { color?: string; label: string; value: string; muted?: boolean }[],
): string {
  const safeHeading = `<div style="font-weight:600;margin-bottom:4px;color:${theme.text};">${escapeHtml(heading)}</div>`;
  const body = rows
    .map(row => {
      const swatch = row.color
        ? `<span style="display:inline-block;width:7px;height:7px;border-radius:999px;background:${row.color};margin-right:6px;flex:none;"></span>`
        : '';
      const color = row.muted ? theme.dim : theme.text;
      return `<div style="display:flex;align-items:center;justify-content:space-between;gap:14px;line-height:1.55;">
        <span style="display:inline-flex;align-items:center;color:${theme.muted};white-space:nowrap;">${swatch}${escapeHtml(row.label)}</span>
        <span style="font-family:${escapeHtml(theme.fontMono)};font-variant-numeric:tabular-nums;color:${color};white-space:nowrap;text-align:right;">${escapeHtml(row.value)}</span>
      </div>`;
    })
    .join('');
  return `${safeHeading}${body}`;
}

export function baseTooltipOption(theme: ChartTheme, extra?: Record<string, unknown>) {
  return {
    confine: true,
    backgroundColor: theme.panel,
    borderColor: theme.lineStrong,
    borderWidth: 1,
    padding: [8, 10],
    textStyle: { color: theme.text, fontSize: 12, fontFamily: theme.fontSans },
    extraCssText: 'box-shadow: var(--shadow-float); border-radius: 6px;',
    ...extra,
  };
}

export function axisCrossPointer(theme: ChartTheme) {
  return {
    type: 'cross' as const,
    lineStyle: { color: theme.lineStrong, type: 'dashed' as const, width: 1 },
    crossStyle: { color: theme.lineStrong, type: 'dashed' as const, width: 1 },
    label: {
      backgroundColor: theme.panel2,
      color: theme.text,
      borderColor: theme.line,
      borderWidth: 1,
      fontSize: 10,
      fontFamily: theme.fontMono,
    },
  };
}

function themeSignature(theme: ChartTheme): string {
  return [
    theme.scheme,
    theme.bg,
    theme.panel,
    theme.accent,
    theme.info ?? '',
    theme.gridLine ?? '',
    theme.ok,
    theme.warn,
    theme.danger,
  ].join('|');
}

const WIDTH_BUCKET_PX = 64;

function quantizeWidth(width: number): number {
  if (width <= 0) return 0;
  return Math.max(WIDTH_BUCKET_PX, Math.round(width / WIDTH_BUCKET_PX) * WIDTH_BUCKET_PX);
}

/** Binds theme reads to the actual chart DOM node (safe for nested .report-theme-light) and tracks bucketed container width. */
export function useChartHost(paletteKey: string | number) {
  const hostRef = useRef<HTMLDivElement | null>(null);
  const [theme, setTheme] = useState<ChartTheme>(() => readChartTheme(null, paletteKey));
  const [containerWidth, setContainerWidth] = useState(0);

  useLayoutEffect(() => {
    const node = hostRef.current;
    if (!node) return;
    const next = readChartTheme(node, paletteKey);
    setTheme(prev => (themeSignature(prev) === themeSignature(next) ? prev : next));
  }, [paletteKey]);

  useLayoutEffect(() => {
    const node = hostRef.current;
    if (!node) return;
    const initialWidth = quantizeWidth(Math.round(node.clientWidth));
    if (initialWidth > 0) setContainerWidth(prev => (prev === initialWidth ? prev : initialWidth));
    if (typeof ResizeObserver !== 'function') return;
    let raf = 0;
    const observer = new ResizeObserver(entries => {
      const rect = entries[0]?.contentRect;
      if (!rect) return;
      const width = quantizeWidth(Math.round(rect.width));
      if (width <= 0) return;
      if (raf) cancelAnimationFrame(raf);
      raf = requestAnimationFrame(() => {
        raf = 0;
        setContainerWidth(prev => (prev === width ? prev : width));
      });
    });
    observer.observe(node);
    return () => {
      if (raf) cancelAnimationFrame(raf);
      observer.disconnect();
    };
  }, []);

  return { hostRef, theme, containerWidth };
}
