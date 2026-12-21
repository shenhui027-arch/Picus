import { formatNumber } from '../../lib/format';
import { getExportChartTheme } from '../../ui/chart/exportTheme';
import type { OfficeChart } from './deckChartData';
import { longestValue, numberLabels } from './deckChartScale';
import { formatUnitLabel } from './format';
import { linesFor, measure } from './pptxLayout';

export const isRadial = (c: OfficeChart) => c.kind === 'pie' || c.kind === 'donut';
export const isBar = (c: OfficeChart) => c.kind === 'bar' || c.kind === 'stacked_bar';

function similarColors(a: string, b: string) {
  const diff = (i: number) => parseInt(a.slice(i, i + 2), 16) - parseInt(b.slice(i, i + 2), 16);
  return Math.hypot(diff(1), diff(3), diff(5)) < 32;
}

// All measurements are in 96 dpi slide pixels. Both writers consume the same
// colours, label policy, sizes and row geometry.
export function chartAppearance(chart: OfficeChart, width: number, colors: readonly string[], theme: 'light' | 'dark') {
  const ink = getExportChartTheme(theme);
  const small = width < 7 * 96;
  const n = chart.data[0].values.length;
  const seriesCount = chart.data.length;
  const bar = isBar(chart);
  const grouped = bar && seriesCount > 1;
  const count = isRadial(chart) ? n : seriesCount;
  // Reserve status colours before assigning the remaining categorical
  // colours. In the dark palette an explicit info slice and the first blue
  // swatch would otherwise be indistinguishable.
  const fixed = Array.from({ length: count }, (_, i) => {
    const tone = isRadial(chart) ? chart.sliceTones?.[i] : chart.data[i].tone;
    return tone && ink[tone];
  });
  const reserved = fixed.filter((c): c is string => !!c);
  const categorical = colors.filter(c => /^[\da-f]{6}$/i.test(c)).map(c => '#' + c);
  const distinct = categorical.filter(c => !reserved.some(s => similarColors(s, c)));
  const free = [...distinct, ...categorical.filter(c => !distinct.includes(c))];
  let cursor = chart.seriesOffset ?? 0;
  const palette = fixed.map(c => c || free[cursor++] || ink.accent);
  const labelSize = small ? 13 : 16;
  const valueSize = small ? 14 : grouped ? 16 : 18;
  const tickSize = chart.horizontal && chart.data[0].labels.some(s => measure(s, labelSize) > 346) ? 13 : labelSize;
  const legend = bar ? grouped : !chart.detailLabel && (seriesCount > 1 || !!chart.part);
  const showValues = chart.kind === 'bar' && n * seriesCount <= (small ? 6 : 12)
    && (chart.horizontal || longestValue(chart, valueSize) + 10 <= (width - 116) / (n * seriesCount));
  const opacity = seriesCount === 1 ? 58 : 42;
  return { ink, unit: formatUnitLabel(chart.unit), small, palette, labelSize, valueSize, tickSize, legend, showValues, grouped, opacity };
}

// A pie must keep all of its slices on one page. Place the editable key next
// to the chart, so tiny and zero-valued slices still have legible measurements.
export function radialLayout(chart: OfficeChart, width: number, height: number) {
  const { labels, values } = chart.data[0];
  const small = width < 7 * 96;
  const d = Math.min(height * 0.94, width * 0.41);
  const cx = width * 0.23, cy = height / 2;
  const left = width * 0.47;
  const right = width - (small ? 8 : 26);
  const mark = small ? 10 : 14;
  const start = left + mark * 2;
  const pitch = Math.min(small ? 45 : 68, (height - 8) / labels.length);
  const font = Math.min(small ? 15 : 20, pitch * 0.53);
  const valueFont = Math.min(small ? 18 : 25, pitch * 0.6);
  const unit = formatUnitLabel(chart.unit);
  const readings = values.map(n => {
    const value = chart.unit === 'count' && Number.isSafeInteger(n) ? formatNumber(n, { useGrouping: true }) : numberLabels([n]).format(n);
    return value + (unit === '%' ? unit : unit ? ' ' + unit : '');
  });
  const valueWidth = Math.max(...readings.map(s => measure(s, valueFont, { bold: true })));
  const valueSize = valueFont * Math.min(1, (right - start) * 0.48 / valueWidth);
  const nameWidth = right - start - valueWidth * (valueSize / valueFont) - mark * 1.5;
  const rows = labels.map((label, i) => {
    let size = font;
    let lines = linesFor(label, nameWidth, size);
    while (size > 10 && lines.length * size * 1.2 > pitch - 4) lines = linesFor(label, nameWidth, --size);
    size = Math.min(size, (pitch - 4) / (Math.max(1, lines.length) * 1.2));
    return { y: cy + (i - (labels.length - 1) / 2) * pitch, lines, size, value: readings[i] };
  });
  return { d, cx, cy, left, right, start, mark, pitch, nameWidth, valueSize, rows };
}
