import type { OfficeChart } from './deckChartData';
import { measure } from './pptxLayout';

// PowerPoint auto-scales each chart independently. Compute a single nice
// numeric range before splitting, including the baseline for every bar.
export function sharedAxis(chart: OfficeChart) {
  const values = chart.data.flatMap(s => s.values);
  if (chart.kind === 'stacked_bar') {
    // Positive and negative parts stack on opposite sides of the baseline.
    for (let i = 0; i < chart.data[0].values.length; i++) {
      const group = chart.data.map(s => s.values[i]);
      values.push(group.reduce((sum, n) => sum + Math.max(0, n), 0), group.reduce((sum, n) => sum + Math.min(0, n), 0));
    }
  }
  return axisRange(values, chart.kind === 'bar' || chart.kind === 'stacked_bar' || chart.kind === 'area');
}

function axisRange(values: number[], baseline = false) {
  let min = Math.min(...values), max = Math.max(...values);
  if (min === 0 && max === 0) return { min: 0, max: 1, step: 0.2 };
  const resolution = Math.max(Number.MIN_VALUE, Math.max(Math.abs(min), Math.abs(max)) * Number.EPSILON);
  const span = (divisor: number) => Number.isFinite(max - min) ? (max - min) / divisor : max / divisor - min / divisor;
  if (baseline) {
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
export function numberLabels(values: number[], step?: number) {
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

export function longestValue(chart: OfficeChart, size: number) {
  const values = chart.data.flatMap(s => s.values);
  const { format } = numberLabels(values);
  return Math.max(...values.map(n => measure(format(n), size, { bold: true })));
}

// Share the tick cadence and number formats across the preview and PowerPoint.
// Multi-slide charts derive the tick format from the common scale, never from
// the individual shard. Leave ordinary independent axes editable in auto mode.
export function officeLabels(chart: OfficeChart, width: number) {
  const { labels } = chart.data[0];
  const values = chart.data.flatMap(s => s.values);
  const small = width < 7 * 96;
  const size = small ? 13 : 16;
  const scale = chart.axis ?? sharedAxis(chart);
  const fixed = chart.kind === 'area' || chart.kind === 'stacked_bar' || chart.kind === 'scatter';
  const axis = chart.axis ?? (fixed || scale.step < 1e-4 || scale.step >= 1e8 ? scale : undefined);
  const xAxis = chart.xValues && axisRange(chart.xValues);
  const ticks = axis && numberLabels([axis.min, axis.max, axis.step], axis.step);
  const tickWidth = Math.max(small ? 172 : 192, ...labels.map(s => measure(s, size) + 16));
  const tickCount = Math.max(2, Math.floor((width - 80) / tickWidth));
  return { axis, xAxis, ticks, values: numberLabels(values), tickEvery: Math.ceil(labels.length / tickCount) };
}
