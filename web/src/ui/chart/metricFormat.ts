import { formatPercentLiteral } from '../../lib/format';
export { formatPercentLiteral };
import i18n from '../../i18n';
import { formatBytes as sharedFormatBytes, formatNumber, formatPercent } from '../../lib/format';
import { pickScale, type ValueScale } from './reportChartTheme';
import type { ChartBlockData } from './chartData';
export { pickScale, type ValueScale };

const MINUS = '\u2212';

function withMinus(text: string): string {
  return text.startsWith('-') ? `${MINUS}${text.slice(1)}` : text;
}

/** Frozen reports store RFC 3339 dates. Preview and legacy charts use millisecond pairs. */
export function chartWindow(window: ChartBlockData['window']): [number, number] | undefined {
  if (!window) return;
  const [start, end] = Array.isArray(window) ? window : [Date.parse(window.start), Date.parse(window.end)];
  if (Number.isFinite(start) && Number.isFinite(end) && start < end) return [start, end];
}

export function formatBytes(bytes: number): string {
  return sharedFormatBytes(bytes, { signed: true });
}

/** Formats a number using a pre-computed axis/column scale so every tick/cell shares unit and precision (§3.7). */
export function formatScaledValue(value: number, scale: ValueScale, withUnit = false): string {
  if (!Number.isFinite(value)) return '—';
  if (scale.unit === '%') {
    const formatted = withMinus(formatPercent(value, scale.divisor === 0.01 ? 'ratio' : 'percent'));
    return withUnit ? formatted : formatted.replace(/%$/, '');
  }
  const rawScaled = value / scale.divisor;
  const scaled = Math.abs(rawScaled) < 1e-12 ? 0 : rawScaled;
  const num =
    scaled === 0
      ? '0'
      : withMinus(
          formatNumber(scaled, {
            minimumFractionDigits: scale.digits,
            maximumFractionDigits: scale.digits,
            useGrouping: Math.abs(scaled) >= 10_000,
          }),
        );
  if (!withUnit || !scale.unit) return num;
  if (scale.unit === 'K' || scale.unit === 'M' || scale.unit === 'G' || /[\u4e00-\u9fff]/.test(scale.unit)) {
    return `${num}${scale.unit}`;
  }
  return `${num} ${scale.unit}`;
}

export function formatUnitLabel(unit?: string): string {
  const u = (unit ?? '').trim();
  if (!u || u === 'count') return '';
  if (u === 'ratio' || u === 'percent' || u === 'pct') return '%';
  if (u === 'bytes') return 'B';
  return u;
}

function formatDurationSpan(ms: number): string {
  const sign = ms < 0 ? MINUS : '';
  const seconds = Math.round(Math.abs(ms) / 1000);
  const minutes = Math.floor(seconds / 60);
  const remSec = seconds % 60;
  if (minutes < 60) {
    return `${sign}${remSec === 0 ? i18n.t('duration.minutes', { minutes }) : i18n.t('duration.minutesSeconds', { minutes, seconds: remSec })}`;
  }
  const hours = Math.floor(minutes / 60);
  const remMin = minutes % 60;
  return `${sign}${remMin === 0 ? i18n.t('duration.hours', { hours }) : i18n.t('duration.hoursMinutes', { hours, minutes: remMin })}`;
}

/** Formats a resolved scalar metric with its unit for display in stats, kv, comparison, and tables (§3.7). */
export function formatMetricValue(
  value: unknown,
  unit?: string,
  empty = '—',
): string {
  if (value === null || value === undefined || value === '') return empty;
  if (typeof value === 'string') return formatPercentLiteral(value);
  if (typeof value === 'boolean') {
    const isZh = (i18n.resolvedLanguage ?? i18n.language ?? '').startsWith('zh');
    return isZh ? (value ? '是' : '否') : (value ? 'Yes' : 'No');
  }
  if (typeof value !== 'number' || Number.isNaN(value)) return empty;

  const u = (unit ?? '').trim();
  if (u === 'ms') {
    const abs = Math.abs(value);
    if (abs < 1000) {
      const digits = abs > 0 && abs < 10 ? 1 : 0;
      return `${withMinus(formatNumber(value, { maximumFractionDigits: digits, useGrouping: abs >= 10_000 }))} ms`;
    }
    if (abs < 60_000) {
      const sec = value / 1000;
      return `${withMinus(formatNumber(sec, { maximumFractionDigits: Math.abs(sec) < 10 ? 2 : 1 }))} s`;
    }
    return formatDurationSpan(value);
  }
  if (u === 's') {
    const abs = Math.abs(value);
    if (value !== 0 && abs < 1) {
      const ms = value * 1000;
      return `${withMinus(formatNumber(ms, { maximumFractionDigits: Math.abs(ms) < 10 ? 1 : 0 }))} ms`;
    }
    if (abs < 60) {
      return `${withMinus(formatNumber(value, { maximumFractionDigits: abs < 10 ? 2 : 1 }))} s`;
    }
    return formatDurationSpan(value * 1000);
  }
  if (u === 'min') {
    if (Math.abs(value) >= 60) {
      return formatDurationSpan(value * 60_000);
    }
    const isZh = (i18n.resolvedLanguage ?? i18n.language ?? '').startsWith('zh');
    const num = withMinus(formatNumber(value, { maximumFractionDigits: 1, useGrouping: Math.abs(value) >= 10_000 }));
    return `${num} ${isZh ? '分钟' : 'min'}`;
  }
  if (u === 'bytes' || u === 'B') {
    return formatBytes(value);
  }
  if (u === 'bytes/s' || u === 'B/s') {
    return `${formatBytes(value)}/s`;
  }
  if (u === 'ratio' || u === '%' || u === 'percent' || u === 'pct') {
    return withMinus(formatPercent(value, u === 'ratio' ? 'ratio' : 'percent'));
  }
  if (u === 'pp') {
    const digits = Math.abs(value) > 0 && Math.abs(value) < 10 ? 2 : 1;
    return `${withMinus(formatNumber(value, { maximumFractionDigits: digits }))} pp`;
  }
  if (u === 'count') {
    return withMinus(formatNumber(value, { maximumFractionDigits: 0, useGrouping: Math.abs(value) >= 10_000 }));
  }
  const abs = Math.abs(value);
  const digits = abs >= 100 ? 0 : abs >= 10 ? 1 : 2;
  const num = withMinus(formatNumber(value, { maximumFractionDigits: digits, useGrouping: abs >= 10_000 }));
  return u ? `${num} ${u}` : num;
}

/** Splits a formatted metric value into its numeric core and trailing unit for KPI typography hierarchy. */
export function splitMetricValue(
  value: unknown,
  unit?: string,
  empty = '—',
): { num: string; unit: string; missing: boolean } {
  if (value === null || value === undefined || value === '' || (typeof value === 'number' && Number.isNaN(value))) {
    return { num: empty, unit: '', missing: true };
  }
  const formatted = formatMetricValue(value, unit, empty);
  if (formatted === empty) return { num: empty, unit: '', missing: true };
  if (formatted.endsWith('%')) {
    return { num: formatted.slice(0, -1), unit: '%', missing: false };
  }
  const match = /^([+\-\u2212]?[\d.,]+)\s+(.+)$/.exec(formatted);
  if (match) {
    return { num: match[1], unit: match[2], missing: false };
  }
  return { num: formatted, unit: '', missing: false };
}

/** Normalizes legacy series labels (e.g. `(ratio)` or empty label with unit) into readable names. */
export function cleanSeriesLabel(
  label: string | undefined,
  labels: Record<string, string> | undefined,
  unit: string | undefined,
  index: number,
): string {
  const raw = (label ?? '').trim().replace(/\(ratio\)/g, '(%)');
  const bareParen = /^\(([^)]+)\)$/.exec(raw);
  if (raw && !bareParen) return raw;

  const identityKeys = ['service_name', 'service', 'pod', 'instance', 'host', 'job', 'method'];
  const parts: string[] = [];
  if (labels) {
    for (const key of identityKeys) {
      const v = labels[key]?.trim();
      if (v && !parts.includes(v)) {
        parts.push(v);
        if (parts.length >= 2) break;
      }
    }
    if (parts.length === 0 && labels.__name__) {
      parts.push(labels.__name__.replaceAll('_', ' ').trim());
    }
  }
  const unitText = formatUnitLabel(unit || bareParen?.[1]);
  if (parts.length > 0) {
    return unitText ? `${parts.join(' · ')} (${unitText})` : parts.join(' · ');
  }
  return unitText ? `S${index + 1} (${unitText})` : `S${index + 1}`;
}

export function formatSignedDelta(delta: number, unit?: string): string {
  if (delta === 0) return formatMetricValue(0, unit);
  const sign = delta > 0 ? '+' : MINUS;
  return `${sign}${formatMetricValue(Math.abs(delta), unit)}`;
}

export function formatRelativePercent(change: number): string {
  const percent = withMinus(formatPercent(change));
  return change > 0 && percent !== formatPercent(0) ? `+${percent}` : percent;
}
