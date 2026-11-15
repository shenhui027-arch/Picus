import { formatNumber } from './format';

/** The largest context window the server takes. */
export const maxTokens = 100_000_000;

/** Context windows offered as one-click choices where a window is set. */
export const tokenPresets = [64_000, 128_000, 200_000, 256_000, 1_000_000] as const;

/** Answer caps offered as one-click choices. */
export const outputPresets = [8_000, 16_000, 32_000, 64_000, 128_000] as const;

/**
 * A token count the way it is written everywhere in the product, in every language alike (never
 * "万"): k is a thousand and M a million (decimal, as the presets are), thousands with at most one
 * decimal and millions with at most two — 467.5k, 128k, 1M, 1.05M — so a share computed from the
 * exact count agrees with the numbers shown.
 */
export function formatTokens(n: number): string {
  if (n < 1000) return String(n);
  const thousands = Math.round(n / 100) / 10;
  if (thousands < 1000) return `${thousands}k`;
  return `${Math.round(n / 10_000) / 100}M`;
}

/** The exact count with the language's separators, for a tooltip: "1,048,576". */
export function fullTokens(n: number): string {
  return formatNumber(n);
}

/**
 * A count as it goes into a field, written as everywhere else ("128k", "1.05M"); "" for 0 (not
 * known). Where that writing rounds, the field keeps the exact count until it is edited
 * (readTokens).
 */
export function tokenInput(n: number): string {
  return n <= 0 ? '' : formatTokens(n);
}

/** What a token field holds: the count it was opened with while its text is unchanged, else what was typed. */
export function readTokens(text: string, initial: number): number | null {
  return initial > 0 && text === tokenInput(initial) ? initial : parseTokens(text);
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
