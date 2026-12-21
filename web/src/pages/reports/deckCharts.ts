import type PptxGenJS from 'pptxgenjs';
import { getExportChartTheme } from '../../ui/chart/exportTheme';
import type { OfficeChart } from './exportPlan';
import { face, linesFor, measure, type Box } from './pptxLayout';

const maxBarLabelWidth = 408;
const legendWidth = 1024;
const hex = (value: string) => value.slice(1).toUpperCase();
const labelWidth = (label: string, size: number) => /[\r\n]/.test(label) ? Infinity : measure(label, size);

type Slide = ReturnType<PptxGenJS['addSlide']>;

// A shared chart must fit the smallest slot (536 × 216), including its legend.
// Never promote just the first shard of a chart to an executive summary.
export function canShareChart(chart: OfficeChart): boolean {
  if (chart.part || chart.detailLabel) return false;
  if (chart.kind === 'line') {
    return chart.data.length <= 3 && chart.data.reduce((w, s) => w + labelWidth(s.name, 12) + 42, 0) <= 444;
  }
  const { labels } = chart.data[0];
  if (labels.length > 6) return false;
  const width = Math.max(...labels.map(label => labelWidth(label, 12)));
  const value = longestValue(chart, 12);
  return chart.horizontal ? width <= 142 && width + 6 * value <= 480
    : width <= 140 && Math.max(width, value) + 8 <= 420 / labels.length;
}

// PowerPoint auto-scales each chart independently. Compute a single nice
// numeric range before splitting, including the baseline for every bar.
function sharedAxis(chart: OfficeChart) {
  const values = chart.data.flatMap(s => s.values);
  let min = Math.min(...values), max = Math.max(...values);
  if (min === 0 && max === 0) return { min: 0, max: 1, step: 0.2 };
  const resolution = Math.max(Number.MIN_VALUE, Math.max(Math.abs(min), Math.abs(max)) * Number.EPSILON);
  const span = (divisor: number) => Number.isFinite(max - min) ? (max - min) / divisor : max / divisor - min / divisor;
  if (chart.kind === 'bar') {
    // Leave room at either end for labels outside the longest bars.
    const pad = Math.max(max, 0) / 16 - Math.min(min, 0) / 16;
    min = min < 0 ? Math.max(-Number.MAX_VALUE, min - pad) : 0;
    max = max > 0 ? Math.min(Number.MAX_VALUE, max + pad) : 0;
  } else {
    const pad = Math.max(resolution, min === max ? Math.abs(min / 10) : span(20));
    min = Math.max(-Number.MAX_VALUE, min - pad);
    max = Math.min(Number.MAX_VALUE, max + pad);
  }
  const target = Math.max(resolution, span(5));
  const base = 10 ** Math.floor(Math.log10(target)) || Number.MIN_VALUE;
  const step = ([1, 2, 2.5, 5].find(factor => base * factor >= target) ?? 10) * base;
  // Never round absolute bounds to fewer digits than the range spans.
  // A tiny change on top of a high baseline can otherwise add hundreds of ticks.
  const low = Math.floor(min / step) * step;
  const high = Math.ceil(max / step) * step;
  return {
    min: Number.isFinite(low) ? Math.min(low, min) : min,
    max: Number.isFinite(high) ? Math.max(high, max) : max,
    step,
  };
}

// Format only the rendered labels. In particular a percent unit is already
// expressed in points, so Office's percentage format would scale it twice.
function numberLabels(values: number[], step?: number) {
  const abs = values.map(Math.abs);
  const largest = Math.max(...abs);
  const smallest = Math.min(...abs.filter(n => n > 0));
  const scientific = largest >= 1e9 || smallest < 1e-4;
  const precision = step ? Math.ceil(Math.log10(largest) - Math.log10(step)) : 3;
  const places = scientific ? Math.min(15, Math.max(3, precision))
    : values.every(Number.isInteger) ? 0 : Math.min(6, Math.max(3, 2 - Math.floor(Math.log10(smallest))));
  const pattern = places ? '0.0' + '#'.repeat(places - 1) : '0';
  const code = pattern + (scientific ? 'E+00' : '');
  const format = (n: number) => {
    if (!n) return '0';
    const [digits, exponent] = (scientific ? n.toExponential(places) : n.toFixed(places)).split('e');
    const label = digits.replace(/(\.\d*?)0+$/, '$1').replace(/\.$/, '.0');
    return exponent ? label + 'E' + exponent[0] + exponent.slice(1).padStart(2, '0') : label;
  };
  return { code: places ? code + ';-' + code + ';0' : code, format };
}

function longestValue(chart: OfficeChart, size: number) {
  const { values } = chart.data[0];
  const { format } = numberLabels(values);
  return Math.max(...values.map(n => measure(format(n), size, { bold: true })));
}

// Share the tick cadence and number formats across the preview and PowerPoint.
// Multi-slide charts derive the tick format from the common scale, never from
// the individual shard. Leave ordinary independent axes editable in auto mode.
export function officeLabels(chart: OfficeChart, width: number) {
  const { labels, values } = chart.data[0];
  const small = width < 7 * 96;
  const size = small ? 12 : 14;
  const scale = chart.axis ?? sharedAxis(chart);
  const axis = chart.axis ?? (scale.step < 1e-4 || scale.step >= 1e8 ? scale : undefined);
  const ticks = axis && numberLabels([axis.min, axis.max, axis.step], axis.step);
  const tickWidth = Math.max(small ? 172 : 192, ...labels.map(s => measure(s, size) + 16));
  const tickCount = Math.max(2, Math.floor((width - 80) / tickWidth));
  return { axis, ticks, values: numberLabels(values), tickEvery: Math.ceil(labels.length / tickCount) };
}

// Contiguous ranges keep source order. Rebalance a short tail only if the
// receiving chart has room for the preceding category or legend entry.
function ranges(widths: number[], budget: number) {
  const parts: { start: number; end: number; used: number }[] = [];
  for (const [i, width] of widths.entries()) {
    const last = parts.at(-1);
    if (!last || last.used + width > budget) parts.push({ start: i, end: i + 1, used: width });
    else { last.end++; last.used += width; }
  }
  for (let i = parts.length - 1; i > 0; i--) {
    const prev = parts[i - 1], next = parts[i];
    while (prev.end - prev.start > next.end - next.start + 1 && next.used + widths[next.start - 1] <= budget) {
      const width = widths[--next.start];
      prev.end--;
      prev.used -= width;
      next.used += width;
    }
  }
  return parts;
}

export function splitOfficeChart(chart: OfficeChart): OfficeChart[] {
  if (chart.part || chart.detailLabel) return [chart];
  const line = chart.kind === 'line';
  const { labels } = chart.data[0];
  // A full slide has a 1184 × 370 chart slot. Budget one line of legend
  // names or up to twelve bar rows, reserving room for the value axis.
  const widths = line ? chart.data.map(s => Math.max(256, labelWidth(s.name, 14) + 48))
    : labels.map(label => labelWidth(label, 14));
  const horizontal = !line && (chart.horizontal || labels.length > 8 ||
    Math.max(...widths, longestValue(chart, 14)) + 12 > 960 / labels.length);
  const parts = line ? ranges(widths, legendWidth) : ranges(widths.map(w => w > maxBarLabelWidth ? 12 : 1), 12);
  const axis = parts.length > 1 ? sharedAxis(chart) : undefined;
  return parts.map(({ start, end }, i) => {
    const part = axis ? { axis, part: { index: i + 1, count: parts.length } } : {};
    if (line) {
      return { ...chart, ...part, data: chart.data.slice(start, end), seriesOffset: start,
        detailLabel: widths[start] > legendWidth ? chart.data[start].name : undefined };
    }
    return { ...chart, ...part, horizontal, detailLabel: widths[start] > maxBarLabelWidth ? labels[start] : undefined,
      data: chart.data.map(s => ({ name: s.name, labels: s.labels.slice(start, end), values: s.values.slice(start, end) })) };
  });
}

// A single name too wide even for a horizontal axis gets an editable caption.
// Keep the exact original in the chart cache and the attached worksheet.
function chartArea(slide: Slide, label: string | undefined, pos: Box, color: string) {
  if (!label) return pos;
  const lines = linesFor(label, pos.w * 96 - 12, 15);
  const h = Math.min(pos.h * 0.4, (lines.length * 22 + 8) / 96);
  slide.addText(lines.join('\n'), {
    ...pos, h, margin: 0, fontFace: face, fontSize: 11, align: 'left', valign: 'middle',
    color, fit: 'shrink', paraSpaceAfter: 0,
  });
  return { ...pos, y: pos.y + h, h: pos.h - h };
}

export function addOfficeChart(
  deck: PptxGenJS, slide: Slide, chart: OfficeChart, pos: Box, colors: readonly string[], theme: 'light' | 'dark' = 'light',
) {
  const ink = getExportChartTheme(theme);
  const muted = hex(ink.muted);
  const background = hex(ink.bg);
  const labels = officeLabels(chart, pos.w * 96);
  const small = pos.w < 7;
  const line = chart.kind === 'line';
  const count = chart.data[0].values.length;
  const longCategories = chart.horizontal && chart.data[0].labels.some(v => measure(v, 14) > 305);
  const offset = chart.seriesOffset ?? 0;
  const palette = chart.data.map((_, i) => {
    const color = colors[offset + i] ?? '';
    return /^[\da-f]{6}$/i.test(color) ? color : hex(ink.accent);
  });
  // 4.0.1 writes both OOXML values verbatim but its declarations list only
  // minMax/autoZero. Reverse the category axis, not the workbook rows.
  const direction = chart.horizontal ? {
    catAxisOrientation: 'maxMin' as PptxGenJS.IChartOpts['catAxisOrientation'],
    catAxisCrossesAt: 'max' as PptxGenJS.IChartOpts['catAxisCrossesAt'],
  } : {};
  // PptxGenJS adds internal indices and nests labels in-place. The same plan
  // can still be used by the browser preview or another copy of this figure.
  const data = chart.data.map(s => ({ name: s.name, labels: [...s.labels], values: [...s.values] }));
  slide.addChart(line ? deck.ChartType.line : deck.ChartType.bar, data, {
    ...chartArea(slide, chart.detailLabel, pos, hex(ink.text)), ...direction, chartColors: palette,
    chartArea: { fill: { color: background } }, plotArea: { fill: { color: background } },
    barDir: chart.horizontal ? 'bar' : 'col', barGapWidthPct: count < 3 ? 155 : 65,
    lineDataSymbol: count <= 12 ? 'circle' : 'none', lineDataSymbolSize: count === 1 ? 8 : 5, lineSize: small ? 2.25 : 2.75,
    showLegend: line && !chart.detailLabel && (data.length > 1 || !!chart.part), legendPos: 'b',
    legendFontFace: face, legendFontSize: small ? 9 : 10.5, legendColor: muted,
    catAxisLabelFontSize: small || longCategories ? 9 : 10.5, catAxisLabelFontFace: face, catAxisLabelColor: muted,
    catAxisLabelFrequency: line ? String(labels.tickEvery) : '1',
    catAxisLabelPos: !line && chart.detailLabel ? 'none' : 'low',
    catAxisLineColor: hex(ink.lineStrong), catAxisMajorTickMark: 'none', catGridLine: { style: 'none' },
    valAxisMinVal: labels.axis?.min, valAxisMaxVal: labels.axis?.max, valAxisMajorUnit: labels.axis?.step,
    valAxisLabelFormatCode: labels.ticks?.code,
    valAxisLabelFontSize: small ? 9 : 10.5, valAxisLabelFontFace: face, valAxisLabelColor: muted,
    valAxisLineShow: false, valAxisMajorTickMark: 'none', valGridLine: { color: hex(ink.gridLine ?? ink.line), size: 0.7, style: 'solid' },
    showValAxisTitle: !!chart.unit, valAxisTitle: chart.unit, valAxisTitleFontSize: small ? 9 : 10.5,
    valAxisTitleFontFace: face, valAxisTitleColor: muted, showValue: !line && count <= (small ? 6 : 12),
    dataLabelPosition: 'outEnd', dataLabelFormatCode: labels.values.code, dataLabelColor: hex(ink.text),
    dataLabelFontBold: true, dataLabelFontSize: small ? 9 : 10.5,
  });
}
