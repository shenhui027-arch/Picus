// An answer may mix days, time zones or relative times. Never infer a date from a clock label.
export function timelineOrder(items: readonly { time?: unknown }[]): number[] {
  const order = items.map((_, i) => i);
  const timestamps = items.map(({ time }) => {
    if (typeof time !== 'string' || !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:Z|[+-]\d{2}:\d{2})$/i.test(time)) return NaN;
    const date = Date.parse(time);
    const day = Date.parse(time.slice(0, 10));
    return Number.isFinite(day) && new Date(day).toISOString().slice(0, 10) === time.slice(0, 10) ? date : NaN;
  });
  return timestamps.every(Number.isFinite) ? order.sort((a, b) => timestamps[a] - timestamps[b]) : order;
}
