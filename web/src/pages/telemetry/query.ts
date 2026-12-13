/** A window of time in Unix seconds, as the telemetry API takes it. */
export interface TimeRange {
  start: number;
  end: number;
}

export const defaultRangeSeconds = 60 * 60;

/** `key` names the label in the telemetry namespace (common.ranges.<key>). */
export const rangePresets = [
  { seconds: 5 * 60, key: 'm5' },
  { seconds: 15 * 60, key: 'm15' },
  { seconds: defaultRangeSeconds, key: 'h1' },
  { seconds: 3 * 60 * 60, key: 'h3' },
  { seconds: 6 * 60 * 60, key: 'h6' },
  { seconds: 12 * 60 * 60, key: 'h12' },
  { seconds: 24 * 60 * 60, key: 'h24' },
  { seconds: 2 * 24 * 60 * 60, key: 'd2' },
  { seconds: 7 * 24 * 60 * 60, key: 'd7' },
];

/** The range length from `?range=`, accepted only if it is one the picker offers. */
export function parseRangeSeconds(param: string | null): number {
  const seconds = Number(param);
  return rangePresets.some(preset => preset.seconds === seconds) ? seconds : defaultRangeSeconds;
}

/** An absolute window from `?from=&to=` (Unix seconds); undefined unless both are whole and in order. */
export function fixedRange(from: string | null, to: string | null): TimeRange | undefined {
  if (!from || !to || !/^\d+$/.test(from) || !/^\d+$/.test(to)) return undefined;
  const start = Number(from);
  const end = Number(to);
  return Number.isSafeInteger(start) && Number.isSafeInteger(end) && start < end && end <= 8_640_000_000_000 ? { start, end } : undefined;
}

/** `start=…&end=…` plus any other parameters, ready to append after `?`. Empty values are left out. */
export function queryString(range: TimeRange | null, extra: Record<string, string | number | undefined> = {}): string {
  const params = new URLSearchParams();
  if (range) {
    params.set('start', String(range.start));
    params.set('end', String(range.end));
  }
  for (const [key, value] of Object.entries(extra)) {
    if (value !== undefined && value !== '') params.set(key, String(value));
  }
  return params.toString();
}
