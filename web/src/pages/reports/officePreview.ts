import { escapeXml } from '../../lib/format';
import { renderChartToSvgString } from '../../ui/chart/echartsCore';
import { chartAppearance, isRadial, radialLayout } from './deckChartLayout';
import { numberLabels, officeLabels } from './deckChartScale';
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

async function radialPreview(chart: OfficeChart, width: number, height: number, appearance: ReturnType<typeof chartAppearance>) {
  const { palette, ink } = appearance;
  const { d, cx, cy, left, right, start, mark, pitch, valueSize, valueRight, shareFont, center, rows } = radialLayout(chart, width, height);
  const svg = await renderChartToSvgString({
    animation: false, backgroundColor: ink.bg,
    series: [{
      type: 'pie', center: [cx, cy], radius: [chart.kind === 'donut' ? 0.64 * d / 2 : 0, d / 2],
      startAngle: 90, clockwise: true, silent: true, label: { show: false }, labelLine: { show: false },
      itemStyle: { borderWidth: 2, borderColor: ink.bg },
      data: chart.data[0].values.map((value, i) => ({ value, name: String(i), itemStyle: { color: palette[i] } })),
    }],
  }, width, height);
  const total = center ? '<text x="' + cx + '" y="' + (cy - center.captionFont) + '" text-anchor="middle" font-size="' +
    center.totalFont + '" font-weight="bold">' + escapeXml(center.summary) + '</text><text x="' + cx + '" y="' +
    (cy + center.totalFont * .7) + '" fill="' + ink.muted + '" text-anchor="middle" font-size="' + center.captionFont +
    '">' + escapeXml(center.label) + '</text>' : '';
  const key = rows.map(({ y, size, lines, value, share }, i) => {
    const divider = i ? '<path d="M' + left + ' ' + (y - pitch / 2) + 'H' + right + '" stroke="' + ink.line + '"/>' : '';
    const ratio = share ? '<text x="' + right + '" y="' + y + '" fill="' + ink.muted + '" font-size="' +
      shareFont + '" text-anchor="end">' + escapeXml(share) + '</text>' : '';
    const swatch = '<rect x="' + left + '" y="' + (y - mark / 2) + '" width="' + mark + '" height="' + mark +
      '" fill="' + palette[i] + '"/>';
    const label = lines.map((s, index) => '<text x="' + start + '" y="' +
      (y + (index - (lines.length - 1) / 2) * size * 1.2) + '" font-size="' + size + '">' + escapeXml(plain(s)) + '</text>').join('');
    return divider + swatch + label + ratio + '<text x="' + valueRight + '" y="' + y + '" font-size="' + valueSize +
      '" font-weight="bold" text-anchor="end">' + escapeXml(plain(value)) + '</text>';
  }).join('');
  return svg.replace('</svg>', () => '<g dominant-baseline="central" font-family="' + face + '" fill="' +
    ink.text + '">' + total + key + '</g></svg>');
}

// The chart is already projected, ordered and split by the deck plan. Use
// opaque ordinal keys so repeated labels and series names stay distinct.
export async function officePreview(
  chart: OfficeChart, width: number, height: number, colors: readonly string[], theme: 'light' | 'dark' = 'light',
): Promise<string> {
  const appearance = chartAppearance(chart, width, colors, theme);
  if (isRadial(chart)) return radialPreview(chart, width, height, appearance);
  const { ink, unit, small, labelSize, tickSize, valueSize, palette, legend, grouped, showValues, opacity } = appearance;
  const area = chart.kind === 'area', scatter = chart.kind === 'scatter';
  const trend = chart.kind === 'line' || area, horizontal = !!chart.horizontal;
  const { labels } = chart.data[0];
  const values = chart.data.flatMap(s => s.values);
  const { axis, xAxis, ticks, values: valueLabels, tickEvery } = officeLabels(chart, width);
  // ECharts rounds tiny intervals to zero. Use ticks as SVG coordinates for
  // extreme scales, keeping the actual values for labels, cache and workbook.
  const divisor = axis && (axis.step < 1e-4 || axis.step >= 1e8) ? axis.step : 1;
  const top = caption(chart.detailLabel, width, height, ink.text);
  const text = { color: ink.muted, fontFamily: face, fontSize: labelSize };
  const endWidth = (n: number) => measure(valueLabels.format(n), valueSize, { bold: true }) + 10;
  // A negative bar may reach the very edge of the plot. Reserve a lane
  // between its end value and the category, including in the compact slot.
  const negatives = showValues ? values.filter(n => n < 0) : [];
  const gap = !negatives.length ? 0 : horizontal ? Math.max(...negatives.map(endWidth)) : labelSize + 6;
  const category = {
    type: 'category', inverse: horizontal, boundaryGap: true,
    data: labels.map((_, i) => String(i)),
    axisTick: { show: false }, axisLine: { onZero: false, lineStyle: { color: ink.lineStrong } },
    axisLabel: {
      ...text, fontSize: tickSize, show: trend || !chart.detailLabel, margin: 8 + gap,
      width: horizontal && !chart.detailLabel ? Math.ceil(Math.max(...labels.map(s => measure(s, tickSize)))) : undefined,
      interval: trend ? (i: number) => i % tickEvery === 0 : 0,
      formatter: (index: string) => {
        const label = plain(labels[Number(index)]);
        return trend ? label.replace(/^(\d{4}-\d\d-\d\d) /, '$1\n') : label;
      },
    },
  };
  const tickWidth = axis && ticks && !horizontal
    ? Math.max(...[axis.min, axis.min + axis.step, axis.max - axis.step, axis.max].map(n => measure(ticks.format(n), labelSize)))
    : 0;
  const numeric = {
    type: 'value', min: axis && axis.min / divisor, max: axis && axis.max / divisor, interval: axis && axis.step / divisor,
    name: plain(unit), nameLocation: 'middle', nameGap: horizontal ? 30 : Math.max(43, tickWidth + 20), nameTextStyle: text,
    axisTick: { show: false }, axisLine: { show: false },
    axisLabel: { ...text, hideOverlap: horizontal, formatter: ticks ? (n: number) => ticks.format(n * divisor) : undefined },
    splitLine: { lineStyle: { color: ink.gridLine ?? ink.line, width: 1 } },
  };
  const xDivisor = xAxis && (xAxis.step < 1e-4 || xAxis.step >= 1e8) ? xAxis.step : 1;
  const xTicks = xAxis && numberLabels([xAxis.min, xAxis.max, xAxis.step], xAxis.step);
  const scatterX = xAxis && xTicks && {
    type: 'value', min: xAxis.min / xDivisor, max: xAxis.max / xDivisor, interval: xAxis.step / xDivisor,
    axisLine: { show: true, onZero: false, lineStyle: { color: ink.lineStrong } }, axisTick: { show: false },
    axisLabel: { ...text, hideOverlap: true, formatter: (n: number) => xTicks.format(n * xDivisor) }, splitLine: { show: false },
  };
  const series = chart.data.map((s, i) => {
    const color = palette[i];
    const base = { name: String(i), data: s.values.map(n => n / divisor), silent: true, itemStyle: { color } };
    if (scatter) return {
      ...base, type: 'scatter', symbol: 'circle', symbolSize: 9, itemStyle: { color, opacity: 1 },
      data: base.data.map((n, j) => [chart.xValues![j] / xDivisor, n]),
    };
    if (trend) return {
      ...base, type: 'line', symbol: 'circle', symbolSize: labels.length === 1 ? 11 : 6,
      showSymbol: !area && labels.length <= 12, areaStyle: area ? { color, opacity: opacity / 100 } : undefined,
      lineStyle: { color, width: area ? (chart.data.length === 1 ? 2.66 : 0) : small ? 3 : 3.66 },
    };
    return {
      ...base, type: 'bar', stack: chart.kind === 'stacked_bar' ? 'total' : undefined,
      barWidth: grouped ? undefined : labels.length < 3 ? '39%' : '61%',
      barCategoryGap: labels.length < 3 ? '61%' : '39%', barGap: '0%',
      label: { ...text, fontSize: valueSize, color: ink.text, show: showValues, position: 'outside', fontWeight: 'bold',
        formatter: ({ dataIndex }: { dataIndex: number }) => valueLabels.format(s.values[dataIndex]) },
    };
  });
  let legendHeight = legend ? 39 : 10;
  if (legend) {
    let used = 0;
    for (const s of chart.data) {
      const entry = measure(s.name, labelSize) + 48;
      if (used && used + entry > width - 24) {
        legendHeight += labelSize + 16;
        used = 0;
      }
      used += entry;
    }
  }
  const svg = await renderChartToSvgString({
    animation: false, backgroundColor: ink.bg,
    grid: {
      outerBoundsMode: 'same', outerBoundsContain: 'all',
      top: top.h + (showValues && !horizontal ? 24 : 8), bottom: legendHeight,
      left: 10, right: horizontal && showValues ? Math.max(32, ...values.map(endWidth)) : 12,
    },
    ...(legend ? { legend: {
      bottom: 0, left: 'center', selectedMode: false, itemWidth: 22, itemHeight: 8,
      itemGap: 16, textStyle: text, formatter: (key: string) => plain(chart.data[Number(key)].name),
    } } : {}),
    xAxis: scatterX ?? (horizontal ? numeric : category), yAxis: horizontal ? category : numeric, series,
  }, width, height);
  return top.svg ? svg.replace('</svg>', () => top.svg + '</svg>') : svg;
}
