import { tryCatalog } from '../../lib/catalog';
import type { Span } from './pattern';

export const redactionDir = 'redaction';
export const settingsKey = '_settings';

/** The built-in rules, in the server's order. */
export const builtinRules = ['key_value', 'bearer', 'url_password', 'private_key', 'jwt', 'cloud_key'] as const;

/** The setting of the built-in rules: all on or off, and which are off. */
export interface RedactionSettings {
  builtin?: boolean;
  disable?: string[];
}

/** A pattern of one's own. */
export interface RedactionPattern {
  name: string;
  pattern: string;
  samples?: { input: string; expect: string }[];
}

export interface RedactionTryResult {
  output: string;
  count: number;
  hits: { rule: string; count: number }[];
  spans: Span[];
}

/** Redacts a text under a candidate entry. The text goes into this request only: never stored. */
export function tryRedaction(key: string, value: RedactionSettings | RedactionPattern, text: string) {
  return tryCatalog<RedactionTryResult>(redactionDir, { key, value, input: { text } });
}
