import { formatNumber } from './format';

/** The largest context window the server takes. */
export const maxTokens = 100_000_000;

/**
 * A token count the way model pages write it, "128K" or "1.05M", in every language alike (never
 * "万"): K is a thousand, M a million, three significant digits.
 */
export function formatTokens(n: number): string {
  if (n < 1000) return String(n);
  const thousands = Number((n / 1000).toPrecision(3));
  if (n < 1_000_000 && thousands < 1000) return `${thousands}K`;
  return `${Number((n / 1_000_000).toPrecision(3))}M`;
}

/** The exact count with the language's separators, for a tooltip: "1,048,576". */
export function fullTokens(n: number): string {
  return formatNumber(n);
}

/** A count as it goes into a field: "128K" or "1M" when that is exact, the digits otherwise; "" for 0 (not known). */
export function tokenInput(n: number): string {
  if (n <= 0) return '';
  if (n % 1_000_000 === 0) return `${n / 1_000_000}M`;
  if (n % 1000 === 0) return `${n / 1000}K`;
  return String(n);
}

/**
 * Reads what was typed into a token field: digits (separators allowed) or a number with K or M,
 * "128K", "1.5M", "131072". Empty is 0, not known. null when it is not a whole count up to maxTokens.
 */
export function parseTokens(text: string): number | null {
  const value = text.trim().replace(/[\s,_]/g, '');
  if (value === '') return 0;
  const match = /^(\d+(?:\.\d+)?)([kKmM])?$/.exec(value);
  if (!match) return null;
  const unit = match[2]?.toLowerCase();
  const n = Number(match[1]) * (unit === 'm' ? 1_000_000 : unit === 'k' ? 1000 : 1);
  const whole = Math.round(n);
  return Math.abs(n - whole) < 1e-6 && whole <= maxTokens ? whole : null;
}
