import type PptxGenJS from 'pptxgenjs';
import type { OfficeChart } from './exportPlan';
import { face, linesFor, measure, type Box } from './pptxLayout';
import { BRAND, INK_100, INK_70, LINE_STRONG, LINE_WEAK } from './wordStyles';

const maxBarLabelWidth = 408;
const legendWidth = 1024;

type Slide = ReturnType<PptxGenJS['addSlide']>;

// A shared chart must fit the smallest slot (536 × 216), including its legend.
// Never promote just the first shard of a chart to an executive summary.
export function canShareChart(chart: OfficeChart): boolean {
  if (chart.part || chart.detailLabel) return false;
  if (chart.kind === 'line') {
    return chart.data.length <= 3 && chart.data.reduce((w, s) => w + measure(s.name, 12) + 42, 0) <= 444;
  }
  const { labels } = chart.data[0];
  const width = chart.horizontal ? 142 : Math.min(140, 420 / labels.length - 8);
  return labels.length <= 6 && labels.every(label => measure(label, 12) <= width);
}

// PowerPoint auto-scales each chart independently. Compute a single nice
// numeric range before splitting, including the baseline for every bar.
function sharedAxis(chart: OfficeChart) {
  const values = chart.data.flatMap(s => s.values);
  let min = Math.min(...values), max = Math.max(...values);
  if (min === 0 && max === 0) return { min: 0, max: 1, step: 0.2 };
  if (chart.kind === 'bar') {
    // Leave room at either end for labels outside the longest bars.
    const pad = Math.max(max, 0) / 16 - Math.min(min, 0) / 16;
    min = min < 0 ? Math.max(-Number.MAX_VALUE, min - pad) : 0;
    max = max > 0 ? Math.min(Number.MAX_VALUE, max + pad) : 0;
  } else {
    const pad = (max / 20 - min / 20) || Math.abs(min / 10);
    min = Math.max(-Number.MAX_VALUE, min - pad);
    max = Math.min(Number.MAX_VALUE, max + pad);
  }
  const target = (max / 5 - min / 5) || Number.MIN_VALUE;
  const base = 10 ** Math.floor(Math.log10(target)) || Number.MIN_VALUE;
  const step = ([1, 2, 2.5, 5].find(factor => base * factor >= target) ?? 10) * base;
  const low = Number((Math.floor(min / step) * step).toPrecision(14));
  const high = Number((Math.ceil(max / step) * step).toPrecision(14));
  return {
    min: Number.isFinite(low) ? Math.min(low, min) : min,
    max: Number.isFinite(high) ? Math.max(high, max) : max,
    step,
  };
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
  const widths = line ? chart.data.map(s => Math.max(256, measure(s.name, 14) + 48))
    : labels.map(label => measure(label, 14));
  const horizontal = !line && (chart.horizontal || labels.length > 8 || Math.max(...widths) + 12 > 960 / labels.length);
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
function chartArea(slide: Slide, label: string | undefined, pos: Box) {
  if (!label) return pos;
  const lines = linesFor(label, pos.w * 96 - 12, 15);
  const h = Math.min(pos.h * 0.4, (lines.length * 22 + 8) / 96);
  slide.addText(lines.join('\n'), {
    ...pos, h, margin: 0, fontFace: face, fontSize: 11, align: 'left', valign: 'middle',
    color: INK_100, fit: 'shrink', paraSpaceAfter: 0,
  });
  return { ...pos, y: pos.y + h, h: pos.h - h };
}

export function addOfficeChart(deck: PptxGenJS, slide: Slide, chart: OfficeChart, pos: Box, colors: readonly string[]) {
  const small = pos.w < 7;
  const line = chart.kind === 'line';
  const count = chart.data[0].values.length;
  const longCategories = chart.horizontal && chart.data[0].labels.some(v => measure(v, 14) > 305);
  const offset = chart.seriesOffset ?? 0;
  const palette = chart.data.map((_, i) => colors[offset + i] || BRAND);
  const tickLimit = Math.max(2, Math.floor(pos.w / (small ? 1.8 : 2)));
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
    ...chartArea(slide, chart.detailLabel, pos), ...direction, chartColors: palette,
    barDir: chart.horizontal ? 'bar' : 'col', barGapWidthPct: count < 3 ? 155 : 65,
    lineDataSymbol: count <= 12 ? 'circle' : 'none', lineDataSymbolSize: 5, lineSize: small ? 2.25 : 2.75,
    showLegend: line && !chart.detailLabel && (data.length > 1 || !!chart.part), legendPos: 'b',
    legendFontFace: face, legendFontSize: small ? 9 : 10.5, legendColor: INK_70,
    catAxisLabelFontSize: small || longCategories ? 9 : 10.5, catAxisLabelFontFace: face, catAxisLabelColor: INK_70,
    catAxisLabelFrequency: line ? String(Math.ceil(count / tickLimit)) : '1',
    catAxisLabelPos: !line && chart.detailLabel ? 'none' : 'low',
    catAxisLineColor: LINE_STRONG, catAxisMajorTickMark: 'none', catGridLine: { style: 'none' },
    valAxisMinVal: chart.axis?.min, valAxisMaxVal: chart.axis?.max, valAxisMajorUnit: chart.axis?.step,
    valAxisLabelFontSize: small ? 9 : 10.5, valAxisLabelFontFace: face, valAxisLabelColor: INK_70,
    valAxisLineShow: false, valAxisMajorTickMark: 'none', valGridLine: { color: LINE_WEAK, size: 0.7, style: 'solid' },
    showValAxisTitle: !!chart.unit, valAxisTitle: chart.unit, valAxisTitleFontSize: small ? 9 : 10.5,
    valAxisTitleFontFace: face, valAxisTitleColor: INK_70, showValue: !line && count <= (small ? 5 : 12),
    dataLabelPosition: 'outEnd', dataLabelFormatCode: 'General', dataLabelColor: INK_100,
    dataLabelFontBold: true, dataLabelFontSize: small ? 9 : 10.5,
  });
}
