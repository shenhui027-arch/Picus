import { compareInstant, parseStrictInstant, type ParsedInstant } from './instant';

// An answer may mix days, time zones or relative times. Never infer a date from a clock label.
export function timelineOrder(items: readonly { time?: unknown }[]): number[] {
  const order = items.map((_, i) => i);
  const instants = items.map(({ time }) => parseStrictInstant(time));
  return instants.every((instant): instant is ParsedInstant => instant !== null)
    ? order.sort((a, b) => compareInstant(instants[a], instants[b]))
    : order;
}
