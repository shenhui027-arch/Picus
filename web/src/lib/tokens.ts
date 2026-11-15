import { formatNumber } from './format';

/** The largest context window the server takes. */
export const maxTokens = 100_000_000;

/** Context windows offered as one-click choices where a window is set. */
export const tokenPresets = [64_000, 128_000, 200_000, 256_000, 1_000_000] as const;

/** Answer caps offered as one-click choices. */
export const outputPresets = [8_000, 16_000, 32_000, 64_000, 128_000] as const;

/**
 * A token count the way it is written everywhere in the product, in every language alike (never
 * "万"): a lower-case k for thousands, an upper-case M for millions, at most one decimal —
 * 467.5k, 128k, 1M.
 */
export function formatTokens(n: number): string {
  if (n < 1000) return String(n);
  const thousands = Math.round(n / 100) / 10;
  if (thousands < 1000) return `${thousands}k`;
  return `${Math.round(n / 100_000) / 10}M`;
}

/** The exact count with the language's separators, for a tooltip: "1,048,576". */
export function fullTokens(n: number): string {
  return formatNumber(n);
}

/** A count as it goes into a field: "128k", "1M" or "1.05M" when that is exact, the digits otherwise; "" for 0 (not known). */
export function tokenInput(n: number): string {
  if (n <= 0) return '';
  if (n % 1000 !== 0) return String(n);
  return n >= 1_000_000 ? `${n / 1_000_000}M` : `${n / 1000}k`;
}

/**
 * Reads what was typed into a token field: digits (separators allowed) or a number with k or M,
 * "128k", "1.5M", "131072". Empty is 0, not known. null when it is not a whole count up to maxTokens.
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
