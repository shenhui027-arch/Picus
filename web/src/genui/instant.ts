export interface ParsedInstant {
  /** Whole-second UTC epoch milliseconds (exact safe integer when finite). */
  ms: number;
  /** Fractional second digits with trailing zeros stripped (empty string when exact second). */
  frac: string;
}

const STRICT_INSTANT_RE = /^(\d{4}-\d{2}-\d{2})T(\d{2}:\d{2}(?::\d{2})?)(?:\.(\d+))?(Z|[+-]\d{2}:\d{2})$/i;
const TABLE_DATE_HEAD_RE = /^(\d{4}-\d{2}-\d{2})(?:$|[ T])/i;
const TABLE_FRAC_RE = /^(\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}:\d{2})\.(\d+)(.*)$/i;

function isValidCalendarDate(datePart: string): boolean {
  const day = Date.parse(datePart);
  return Number.isFinite(day) && new Date(day).toISOString().slice(0, 10) === datePart;
}

/** Exact comparison across arbitrary sub-second precision (ms/us/ns+), stable on identical instants. */
export function compareInstant(a: ParsedInstant, b: ParsedInstant): number {
  if (a.ms !== b.ms) return a.ms - b.ms;
  if (a.frac === b.frac) return 0;
  return a.frac < b.frac ? -1 : 1;
}

/**
 * Parses a full ISO-8601 instant with an explicit timezone (`Z` or `±HH:MM`),
 * retaining full fractional-second precision and rejecting rolled-over calendar dates
 * or clock-only labels.
 */
export function parseStrictInstant(time: unknown): ParsedInstant | null {
  if (typeof time !== 'string') return null;
  const m = STRICT_INSTANT_RE.exec(time);
  if (!m) return null;
  const [, datePart, clockPart, rawFrac, tzPart] = m;
  if (rawFrac !== undefined && clockPart.length < 8) return null;
  if (!isValidCalendarDate(datePart)) return null;
  const ms = Date.parse(`${datePart}T${clockPart}${tzPart}`);
  if (!Number.isFinite(ms)) return null;
  return { ms, frac: rawFrac ? rawFrac.replace(/0+$/, '') : '' };
}

/**
 * Parses a date or timestamp table cell, retaining arbitrary sub-millisecond
 * precision without guessing dates for clock-only labels.
 */
export function parseTableInstant(text: string): ParsedInstant | null {
  const head = TABLE_DATE_HEAD_RE.exec(text);
  if (!head || !isValidCalendarDate(head[1])) return null;
  const m = TABLE_FRAC_RE.exec(text);
  const ms = Date.parse(m ? `${m[1]}${m[3]}` : text);
  if (!Number.isFinite(ms)) return null;
  return { ms, frac: m ? m[2].replace(/0+$/, '') : '' };
}
