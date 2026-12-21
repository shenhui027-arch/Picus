import { escapeXml } from '../../lib/format';
import { renderChartToSvgString } from '../../ui/chart/echartsCore';
import { getExportChartTheme } from '../../ui/chart/exportTheme';
import { officeLabels } from './deckCharts';
import type { OfficeChart } from './exportPlan';
import { face, linesFor, measure } from './pptxLayout';

const plain = (value: string) => value.replace(/[\x00-\x08\x0b\x0c\x0e-\x1f]/g, '');

// The editable chart uses the same reserved strip when one category name
// exceeds even a full-width axis. Only escaped text goes into the SVG here.
function caption(label: string | undefined, width: number, height: number, color: string) {
  if (!label) return { h: 0, svg: '' };
  const lines = linesFor(plain(label), width - 12, 15);
  const h = lines.length * 22 + 8;
  const scale = Math.min(1, height * 0.4 / h);
  const text = lines.map((s, i) => '<text x="4" y="' + (20 + 22 * i) + '">' + escapeXml(s) + '</text>').join('');
  return { h: h * scale, svg: '<g fill="' + color + '" font-family="' + face +
    '" font-size="15" transform="scale(' + scale + ')">' + text + '</g>' };
}

// The chart is already projected, ordered and split by the deck plan. Use
// opaque ordinal keys so repeated labels and series names stay distinct.
export async function officePreview(
  chart: OfficeChart, width: number, height: number, colors: readonly string[], theme: 'light' | 'dark' = 'light',
): Promise<string> {
  const ink = getExportChartTheme(theme);
  const line = chart.kind === 'line', horizontal = !!chart.horizontal;
  const { labels, values } = chart.data[0];
  const small = width < 7 * 96;
  const labelSize = small ? 12 : 14;
  const longCategories = horizontal && labels.some(s => measure(s, 14) > 305);
  const legend = line && !chart.detailLabel && (chart.data.length > 1 || !!chart.part);
  const { axis, ticks, values: valueLabels, tickEvery } = officeLabels(chart, width);
  // ECharts rounds tiny intervals to zero. Use ticks as SVG coordinates for
  // extreme scales, keeping the actual values for labels, cache and workbook.
  const divisor = axis && (axis.step < 1e-4 || axis.step >= 1e8) ? axis.step : 1;
  const top = caption(chart.detailLabel, width, height, ink.text);
  const text = { color: ink.muted, fontFamily: face, fontSize: labelSize };
  const showValues = !line && labels.length <= (small ? 6 : 12);
  const tickSize = longCategories ? 12 : labelSize;
  const endWidth = (n: number) => measure(valueLabels.format(n), labelSize, { bold: true }) + 10;
  // A negative bar may reach the very edge of the plot. Reserve a lane
  // between its end value and the category, including in the compact slot.
  const negatives = showValues ? values.filter(n => n < 0) : [];
  const gap = !negatives.length ? 0 : horizontal ? Math.max(...negatives.map(endWidth)) : labelSize + 6;
  const category = {
    type: 'category', inverse: horizontal, boundaryGap: true,
    data: labels.map((_, i) => String(i)),
    axisTick: { show: false }, axisLine: { onZero: false, lineStyle: { color: ink.lineStrong } },
    axisLabel: {
      ...text, fontSize: tickSize, show: line || !chart.detailLabel, margin: 8 + gap,
      width: horizontal && !chart.detailLabel ? Math.ceil(Math.max(...labels.map(s => measure(s, tickSize)))) : undefined,
      interval: line ? (i: number) => i % tickEvery === 0 : 0,
      formatter: (index: string) => {
        const label = plain(labels[Number(index)]);
        return line ? label.replace(/^(\d{4}-\d\d-\d\d) /, '$1\n') : label;
      },
    },
  };
  const tickWidth = axis && ticks && !horizontal
    ? Math.max(...[axis.min, axis.min + axis.step, axis.max - axis.step, axis.max].map(n => measure(ticks.format(n), labelSize)))
    : 0;
  const numeric = {
    type: 'value', min: axis && axis.min / divisor, max: axis && axis.max / divisor, interval: axis && axis.step / divisor,
    name: plain(chart.unit), nameLocation: 'middle', nameGap: horizontal ? 30 : Math.max(43, tickWidth + 20), nameTextStyle: text,
    axisTick: { show: false }, axisLine: { show: false },
    axisLabel: { ...text, hideOverlap: horizontal, formatter: ticks ? (n: number) => ticks.format(n * divisor) : undefined },
    splitLine: { lineStyle: { color: ink.gridLine ?? ink.line, width: 1 } },
  };
  const series = chart.data.map((s, i) => {
    const hex = colors[(chart.seriesOffset ?? 0) + i] ?? '';
    const color = /^[\da-f]{6}$/i.test(hex) ? '#' + hex : ink.accent;
    const base = { name: String(i), data: s.values.map(n => n / divisor), silent: true, itemStyle: { color } };
    return line ? {
      ...base, type: 'line', symbol: 'circle', symbolSize: labels.length === 1 ? 11 : 6, showSymbol: labels.length <= 12,
      lineStyle: { color, width: small ? 3 : 3.66 },
    } : {
      ...base, type: 'bar', barWidth: labels.length < 3 ? '39%' : '61%',
      label: { ...text, color: ink.text, show: showValues, position: 'outside', fontWeight: 'bold',
        formatter: ({ dataIndex }: { dataIndex: number }) => valueLabels.format(s.values[dataIndex]) },
    };
  });
  const svg = await renderChartToSvgString({
    animation: false, backgroundColor: ink.bg,
    grid: {
      outerBoundsMode: 'same', outerBoundsContain: 'all',
      top: top.h + (showValues && !horizontal ? 24 : 8), bottom: legend ? 39 : 10,
      left: 10, right: horizontal && showValues ? Math.max(32, ...values.map(endWidth)) : 12,
    },
    ...(legend ? { legend: {
      bottom: 0, left: 'center', selectedMode: false, itemWidth: 22, itemHeight: 8,
      itemGap: 16, textStyle: text, formatter: (key: string) => plain(chart.data[Number(key)].name),
    } } : {}),
    xAxis: horizontal ? numeric : category, yAxis: horizontal ? category : numeric, series,
  }, width, height);
  return top.svg ? svg.replace('</svg>', () => top.svg + '</svg>') : svg;
}
