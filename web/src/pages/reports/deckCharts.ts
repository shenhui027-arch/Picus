import type PptxGenJS from 'pptxgenjs';
import type { OfficeChart } from './exportPlan';
import { longestValue, officeLabels, sharedAxis } from './deckChartScale';
import { chartAppearance, isBar, isRadial, radialLayout } from './deckChartLayout';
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
  if (isRadial(chart)) {
    const { labels } = chart.data[0];
    return labels.length <= 5 && labels.every(s => labelWidth(s, 14) <= 180);
  }
  const needsKey = !isBar(chart) || chart.data.length > 1;
  if (needsKey && (chart.data.length > 3 || chart.data.reduce((w, s) => w + labelWidth(s.name, 13) + 42, 0) > 444)) return false;
  if (!isBar(chart)) return chart.kind !== 'area' || chart.data.length <= 2;
  const { labels } = chart.data[0];
  if (labels.length > 6 || (chart.data.length > 1 && labels.length * chart.data.length > 12)) return false;
  const width = Math.max(...labels.map(label => labelWidth(label, 12)));
  const value = longestValue(chart, 12);
  return chart.horizontal ? width <= 142 && width + 6 * value <= 480
    : width <= 140 && Math.max(width, value) + 8 <= 420 / labels.length;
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
  if (chart.part || chart.detailLabel || isRadial(chart)) return [chart];
  const bySeries = !isBar(chart);
  const { labels } = chart.data[0];
  // A full slide has a 1184 × 370 chart slot. Budget one line of legend
  // names or up to twelve bar rows, reserving room for the value axis.
  const minLegend = chart.kind === 'area' ? legendWidth / 2 : 256;
  const widths = bySeries ? chart.data.map(s => Math.max(minLegend, labelWidth(s.name, 16) + 48))
    : labels.map(label => labelWidth(label, 14));
  const horizontal = !bySeries && (chart.horizontal || (!chart.vertical && (labels.length > 8 ||
    Math.max(...widths, longestValue(chart, 14)) + 12 > 960 / labels.length)));
  const clustered = chart.kind === 'bar' && chart.data.length > 1;
  const limit = horizontal ? (clustered ? Math.max(2, Math.floor(18 / chart.data.length)) : 12)
    : (clustered ? Math.max(2, Math.floor(24 / chart.data.length)) : 8);
  const parts = bySeries ? ranges(widths, legendWidth)
    : horizontal ? ranges(widths.map(w => w > maxBarLabelWidth ? limit : 1), limit)
    : ranges(widths.map(w => Math.max(960 / limit, w > maxBarLabelWidth ? 960 : w + 16)), 960);
  const axis = parts.length > 1 ? sharedAxis(chart) : undefined;
  return parts.map(({ start, end }, i) => {
    const part = axis ? { axis, part: { index: i + 1, count: parts.length } } : {};
    if (bySeries) {
      return { ...chart, ...part, data: chart.data.slice(start, end), seriesOffset: start,
        detailLabel: widths[start] > legendWidth ? chart.data[start].name : undefined };
    }
    return { ...chart, ...part, horizontal, detailLabel: widths[start] > maxBarLabelWidth ? labels[start] : undefined,
      data: chart.data.map(s => ({ ...s, labels: s.labels.slice(start, end), values: s.values.slice(start, end) })) };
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

// PptxGenJS 4.0.1 writes falsy non-scatter values as empty worksheet cells.
// Its serializer interpolates these tokens directly into numeric <v> elements
// in both files. Preserve zero as the literal numeric token at this boundary.
function worksheetValues(values: number[]) {
  return values.map(n => n === 0 ? '0' : n) as number[];
}

function addRadial(
  deck: PptxGenJS, slide: Slide, chart: OfficeChart, pos: Box, appearance: ReturnType<typeof chartAppearance>,
) {
  const { ink, palette } = appearance;
  const { d, cx, cy, left, right, start, mark, pitch, nameWidth, valueSize, valueRight, shareFont, center, rows } = radialLayout(chart, pos.w * 96, pos.h * 96);
  const at = (x: number, y: number, w: number, h: number) =>
    ({ x: pos.x + x / 96, y: pos.y + y / 96, w: w / 96, h: h / 96 });
  const { name, labels, values } = chart.data[0];
  const bg = hex(ink.bg);
  slide.addChart(chart.kind === 'donut' ? deck.ChartType.doughnut : deck.ChartType.pie,
    [{ name, labels: [...labels], values: worksheetValues(values) }], {
      ...at(cx - d / 2, cy - d / 2, d, d), layout: { x: 0, y: 0, w: 1, h: 1 },
      chartArea: { fill: { color: bg } }, plotArea: { fill: { color: bg } },
      chartColors: palette.map(hex), dataBorder: { color: bg, pt: 1.5 }, dataNoEffects: true,
      showLegend: false, showLabel: false, showValue: false, showPercent: false, showLeaderLines: false,
      holeSize: 64, firstSliceAng: 0, dataLabelColor: hex(ink.text), dataLabelFontFace: face,
    });
  const style = { fontFace: face, margin: 0, paraSpaceAfter: 0, valign: 'middle', fit: 'shrink', wrap: false } as const;
  if (center) {
    const { width, totalFont, captionFont, summary, label } = center;
    slide.addText(summary, { ...at(cx - width / 2, cy - captionFont - totalFont * .7, width, totalFont * 1.4),
      ...style, fontSize: totalFont * .75, bold: true, align: 'center', color: hex(ink.text) });
    slide.addText(label, { ...at(cx - width / 2, cy + totalFont * .7 - captionFont * .8, width, captionFont * 1.6),
      ...style, fontSize: captionFont * .75, align: 'center', color: hex(ink.muted) });
  }
  for (const [i, row] of rows.entries()) {
    if (i) slide.addShape(deck.ShapeType.rect, {
      ...at(left, row.y - pitch / 2, right - left, 1), line: { transparency: 100 }, fill: { color: hex(ink.line) },
    });
    slide.addShape(deck.ShapeType.rect, {
      ...at(left, row.y - mark / 2, mark, mark), line: { transparency: 100 }, fill: { color: hex(palette[i]) },
    });
    slide.addText(row.lines.join('\n'), {
      ...at(start, row.y - pitch / 2, nameWidth, pitch), ...style, fontSize: row.size * 0.75, color: hex(ink.text),
    });
    const valueX = start + nameWidth + mark;
    slide.addText(row.value, {
      ...at(valueX, row.y - pitch / 2, valueRight - valueX, pitch), ...style,
      fontSize: valueSize * 0.75, bold: true, align: 'right', color: hex(ink.text),
    });
    if (row.share) slide.addText(row.share, {
      ...at(valueRight + 6, row.y - pitch / 2, right - valueRight - 6, pitch), ...style,
      fontSize: shareFont * .75, align: 'right', color: hex(ink.muted),
    });
  }
}

export function addOfficeChart(
  deck: PptxGenJS, slide: Slide, chart: OfficeChart, pos: Box, colors: readonly string[], theme: 'light' | 'dark' = 'light',
) {
  const appearance = chartAppearance(chart, pos.w * 96, colors, theme);
  if (isRadial(chart)) return addRadial(deck, slide, chart, pos, appearance);
  const { ink, unit, small, labelSize, tickSize, valueSize, palette, legend, opacity, showValues } = appearance;
  const font = labelSize * 0.75;
  const muted = hex(ink.muted);
  const background = hex(ink.bg);
  const labels = officeLabels(chart, pos.w * 96);
  const area = chart.kind === 'area', scatter = chart.kind === 'scatter';
  const trend = area || chart.kind === 'line';
  const count = chart.data[0].values.length;
  // 4.0.1 writes both OOXML values verbatim but its declarations list only
  // minMax/autoZero. Reverse the category axis, not the workbook rows.
  const direction = chart.horizontal ? {
    catAxisOrientation: 'maxMin' as PptxGenJS.IChartOpts['catAxisOrientation'],
    catAxisCrossesAt: 'max' as PptxGenJS.IChartOpts['catAxisCrossesAt'],
  } : {};
  // The library adds internal indices and nests labels in-place. Keep the
  // original plan reusable by the browser and by repeated placements.
  const data = chart.data.map(s => ({ name: s.name, labels: [...s.labels], values: scatter ? [...s.values] : worksheetValues(s.values) }));
  const type = scatter ? deck.ChartType.scatter : area ? deck.ChartType.area
    : trend ? deck.ChartType.line : deck.ChartType.bar;
  const input = scatter ? [{ name: 'X', values: [...chart.xValues!] }, ...data.map(({ name, values }) => ({ name, values }))] : data;
  slide.addChart(type, input, {
    ...chartArea(slide, chart.detailLabel, pos, hex(ink.text)), ...direction, chartColors: palette.map(hex),
    chartArea: { fill: { color: background } }, plotArea: { fill: { color: background } },
    barDir: chart.horizontal ? 'bar' : 'col', barGapWidthPct: count < 3 ? 155 : 65,
    barGrouping: chart.kind === 'stacked_bar' ? 'stacked' : area ? 'standard' : 'clustered',
    chartColorsOpacity: area ? opacity : undefined,
    dataBorder: area && data.length === 1 ? { pt: 2, color: hex(palette[0]) } : undefined,
    lineDataSymbol: scatter || count <= 12 ? 'circle' : 'none', lineDataSymbolSize: scatter ? 7 : count === 1 ? 8 : 5,
    lineSize: scatter ? 0 : small ? 2.25 : 2.75,
    showLegend: legend, legendPos: 'b', legendFontFace: face, legendFontSize: font, legendColor: muted,
    catAxisLabelFontSize: tickSize * 0.75, catAxisLabelFontFace: face, catAxisLabelColor: muted,
    catAxisLabelFrequency: scatter ? undefined : trend ? String(labels.tickEvery) : '1',
    catAxisLabelPos: isBar(chart) && chart.detailLabel ? 'none' : 'low',
    catAxisMinVal: labels.xAxis?.min, catAxisMaxVal: labels.xAxis?.max, catAxisMajorUnit: labels.xAxis?.step,
    catAxisLineColor: hex(ink.lineStrong), catAxisMajorTickMark: 'none', catGridLine: { style: 'none' },
    valAxisMinVal: labels.axis?.min, valAxisMaxVal: labels.axis?.max, valAxisMajorUnit: labels.axis?.step,
    valAxisLabelFormatCode: scatter ? 'General' : labels.ticks?.code,
    valAxisLabelFontSize: font, valAxisLabelFontFace: face, valAxisLabelColor: muted,
    valAxisLineShow: false, valAxisMajorTickMark: 'none', valGridLine: { color: hex(ink.gridLine ?? ink.line), size: 0.7, style: 'solid' },
    showValAxisTitle: !!unit, valAxisTitle: unit, valAxisTitleFontSize: font,
    valAxisTitleFontFace: face, valAxisTitleColor: muted, showValue: showValues,
    dataLabelPosition: showValues ? 'outEnd' : undefined, dataLabelFormatCode: labels.values.code, dataLabelColor: hex(ink.text),
    dataLabelFontFace: face, dataLabelFontBold: true, dataLabelFontSize: valueSize * 0.75,
  });
}
