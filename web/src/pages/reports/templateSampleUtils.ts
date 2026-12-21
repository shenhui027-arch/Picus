import type { ResolvedComparison, ResolvedField } from './types';

export const DEFAULT_SAMPLE_TZ = 'Asia/Shanghai';
const SAMPLE_BASE_TS = 1763975700000;
export const tsAt = (idx: number) => SAMPLE_BASE_TS + idx * 60_000;
export const dayTsAt = (idx: number) => SAMPLE_BASE_TS + idx * 86_400_000;
export const halfDayTsAt = (idx: number) => SAMPLE_BASE_TS + idx * 43_200_000;

export function futureYmd(daysFromNow: number): string {
  const dt = new Date(Date.now() + daysFromNow * 86_400_000);
  const y = dt.getUTCFullYear();
  const m = String(dt.getUTCMonth() + 1).padStart(2, '0');
  const d = String(dt.getUTCDate()).padStart(2, '0');
  return `${y}-${m}-${d}`;
}

export function formatClockInTz(tsMs: number, timezone: string): string {
  try {
    return new Intl.DateTimeFormat('en-GB', {
      timeZone: timezone,
      hour: '2-digit',
      minute: '2-digit',
      hourCycle: 'h23',
    }).format(new Date(tsMs));
  } catch {
    return new Intl.DateTimeFormat('en-GB', {
      timeZone: 'UTC',
      hour: '2-digit',
      minute: '2-digit',
      hourCycle: 'h23',
    }).format(new Date(tsMs));
  }
}

export function buildLatencyHeatmapPoints(variant: 'service' | 'standalone') {
  // Ordered low-to-high so lower latency buckets sit at the bottom of the Y axis.
  const buckets = ['20ms', '50ms', '150ms', '500ms', '1s+'] as const;
  const profiles: readonly (readonly [number, number, number, number, number])[] =
    variant === 'service'
      ? [
          [78, 34, 10, 3, 0],
          [72, 39, 13, 4, 1],
          [54, 48, 26, 11, 3],
          [26, 42, 52, 34, 14],
          [14, 31, 58, 66, 29],
          [18, 36, 54, 59, 24],
          [32, 46, 41, 28, 9],
          [51, 44, 24, 11, 3],
          [68, 37, 14, 5, 1],
          [75, 32, 11, 3, 0],
        ]
      : [
          [84, 31, 9, 2, 0],
          [76, 36, 14, 4, 1],
          [52, 49, 28, 12, 3],
          [22, 38, 56, 38, 16],
          [12, 28, 59, 68, 33],
          [16, 34, 53, 61, 26],
          [29, 45, 43, 27, 10],
          [49, 46, 25, 10, 2],
          [66, 39, 15, 4, 1],
          [79, 33, 10, 2, 0],
        ];
  const points: { x: number; y: string; value: number }[] = [];
  for (let col = 0; col < profiles.length; col += 1) {
    const x = tsAt(col * 3);
    const counts = profiles[col];
    for (let b = 0; b < buckets.length; b += 1) {
      points.push({ x, y: buckets[b], value: counts[b] });
    }
  }
  return points;
}

export function makeField(
  label: string,
  value: number,
  unit?: string,
  opts?: {
    polarity?: ResolvedField['polarity'];
    compare?: ResolvedComparison;
  },
): ResolvedField {
  return {
    label,
    ref: 'sample',
    pick: 'latest',
    value,
    unit,
    polarity: opts?.polarity ?? 'lower_better',
    compare: opts?.compare,
    state: 'ok',
  };
}

export function makeCompare(
  kind: ResolvedComparison['kind'],
  value: number,
  delta: number,
  unit: string | undefined,
  tone: ResolvedComparison['tone'],
  direction?: ResolvedComparison['direction'],
  deltaUnit?: string,
): ResolvedComparison {
  return {
    kind,
    label_key: `kpiCompare.${kind}`,
    ref: 'sample',
    value,
    unit,
    delta,
    delta_unit: deltaUnit ?? unit,
    direction: direction ?? (delta > 0 ? 'up' : delta < 0 ? 'down' : 'flat'),
    tone,
  };
}

const MONTHLY_TREND_COUNTS: readonly [number, number, number, number][] = [
  [0, 0, 0, 1],
  [0, 0, 1, 1],
  [0, 0, 0, 1],
  [0, 0, 1, 0],
  [0, 1, 1, 1],
  [0, 0, 0, 2],
  [0, 0, 0, 0],
  [0, 0, 1, 1],
  [0, 0, 0, 1],
  [0, 0, 1, 1],
  [0, 0, 0, 0],
  [1, 0, 1, 1],
  [0, 0, 1, 1],
  [0, 0, 0, 1],
  [0, 0, 1, 0],
  [0, 0, 0, 1],
  [0, 0, 1, 1],
  [0, 0, 0, 1],
  [0, 1, 1, 1],
  [0, 0, 1, 1],
  [0, 0, 0, 1],
  [0, 0, 1, 0],
  [0, 0, 0, 1],
  [0, 0, 1, 1],
  [0, 0, 0, 0],
  [0, 0, 1, 1],
  [0, 0, 0, 1],
  [0, 0, 1, 1],
  [0, 0, 1, 0],
  [0, 0, 0, 0],
];

export function buildMonthlyTrendCategories() {
  const severities: { name: string; semantic?: 'error' | 'warn' }[] = [
    { name: 'P1', semantic: 'error' },
    { name: 'P2', semantic: 'warn' },
    { name: 'P3' },
    { name: 'P4' },
  ];
  const categories: { label: string; series: string; value: number; unit: string; semantic?: 'error' | 'warn' }[] = [];
  for (let dayIdx = 0; dayIdx < MONTHLY_TREND_COUNTS.length; dayIdx += 1) {
    const dt = new Date(Date.UTC(2026, 9, 27 + dayIdx));
    const mm = String(dt.getUTCMonth() + 1).padStart(2, '0');
    const dd = String(dt.getUTCDate()).padStart(2, '0');
    const label = `${mm}-${dd}`;
    const counts = MONTHLY_TREND_COUNTS[dayIdx];
    for (let sIdx = 0; sIdx < severities.length; sIdx += 1) {
      const sev = severities[sIdx];
      categories.push({
        label,
        series: sev.name,
        value: counts[sIdx],
        unit: 'count',
        ...(sev.semantic ? { semantic: sev.semantic } : {}),
      });
    }
  }
  return categories;
}

export type SampleTranslator = (key: string, fallback: string) => string;
