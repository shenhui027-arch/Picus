import { formatNumber } from '../../lib/format';
import type { ChartBlockData } from './chartData';
import { formatMetricValue } from './metricFormat';
import { reportSvgTheme } from './reportChartTheme';

const svgColors = reportSvgTheme().colors;

function basis(unit?: string) {
  if (unit === 'ratio') return 1;
  if (unit === '%' || unit === 'pct' || unit === 'percent') return 100;
}

/** A gauge specifies the presentation, not the scale, threshold or severity. */
export function gaugeReading(data: ChartBlockData, colors = svgColors) {
  const { field, threshold } = data;
  const value = field?.state === 'ok' && typeof field.value === 'number' && Number.isFinite(field.value)
    ? field.value : undefined;
  const unit = field?.unit || data.unit;
  const limit = basis(unit);
  const comparable = (other?: string) => limit ? basis(other) === limit : !!unit && other === unit;
  const consistent = !data.unit || comparable(data.unit);
  const toPercent = (n: number) => {
    if (!consistent || !limit || !Number.isFinite(n) || n < 0 || n > limit) return;
    return limit === 1 ? n * 100 : n;
  };
  const label = (n: number) => {
    if ((limit === 1 && toPercent(n) === undefined) || (!limit && n !== 0 && Math.abs(n) < .01)) {
      return [formatNumber(n, { maximumSignificantDigits: 17 }), unit].filter(Boolean).join(' ');
    }
    const formatted = formatMetricValue(n, unit);
    // Preserve distinctions that disappear at the default two decimal places.
    if (!limit || Number(formatted.slice(0, -1) + (limit === 1 ? 'e-2' : '')) === n) return formatted;
    return formatNumber(n, { style: limit === 1 ? 'percent' : 'decimal', maximumSignificantDigits: 17 }) +
      (limit === 1 ? '' : '%');
  };
  const toneColor = (tone?: string) =>
    tone === 'ok' || tone === 'bad' || tone === 'warn' ? colors[tone] : undefined;
  const lines = new Map<number, string | undefined>();
  let complete = !threshold || threshold.state === 'ok';
  const add = (value: unknown, sourceUnit?: string, tone?: string) => {
    if (!consistent || typeof value !== 'number' || !Number.isFinite(value) || !comparable(sourceUnit || data.unit)) {
      complete = false;
      return;
    }
    lines.set(value, tone ?? lines.get(value));
  };
  if (threshold?.state === 'ok') add(threshold.value, threshold.unit);
  if (Array.isArray(data.thresholds)) {
    for (const line of data.thresholds) if (line) add(line.value, line.unit, line.tone);
  }

  const compare = field?.compare;
  const pct = value === undefined ? undefined : toPercent(value);
  let barTone: string | undefined;
  if (pct !== undefined && compare?.kind === 'threshold' && comparable(compare.unit || unit) &&
      toPercent(compare.value) !== undefined && (!threshold || lines.has(compare.value))) {
    add(compare.value, compare.unit || unit);
    barTone = compare.tone;
  }
  const marks = [...lines].sort(([a], [b]) => a - b).map(([n, tone]) => ({
    value: n, pct: toPercent(n), label: label(n), tone, color: toneColor(tone) ?? colors.muted,
  }));
  return {
    label: value === undefined ? undefined : label(value), pct, marks, complete, barTone,
    barColor: toneColor(barTone) ?? colors.categorical[0],
  };
}
