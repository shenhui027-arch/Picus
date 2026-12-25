import { useMutation } from '@tanstack/react-query';
import { api } from '../../lib/api';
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

// ---- DSL RE2 Sample Regression Tester & AI Draft ----

export interface TestRedactionRequest {
  name?: string;
  pattern: string;
  positive_samples: string[];
  negative_samples: string[];
  include_builtin?: boolean;
}

export interface RedactionSpan {
  start: number;
  end: number;
  text: string;
}

export interface PositiveSampleResult {
  input: string;
  output: string;
  matched: boolean;
  hits: number;
  spans: RedactionSpan[];
}

export interface NegativeSampleResult {
  input: string;
  output: string;
  false_positive: boolean;
  hits: number;
  spans: RedactionSpan[];
}

export interface TestRedactionResponse {
  valid: boolean;
  error?: string;
  warnings: string[];
  positive_passed: number;
  positive_total: number;
  negative_passed: number;
  negative_total: number;
  ready_to_save: boolean;
  positive_results: PositiveSampleResult[];
  negative_results: NegativeSampleResult[];
}

export interface DraftRedactionRequest {
  prompt: string;
  positive_samples: string[];
  negative_samples?: string[];
  language?: string;
}

export interface DraftRedactionResponse {
  name: string;
  pattern: string;
  explanation: string;
  test_result: TestRedactionResponse | null;
  issues: string[];
}

export function testRedactionRule(body: TestRedactionRequest) {
  return api<TestRedactionResponse>('/dsl/redaction/test', { method: 'POST', body });
}

export function draftRedactionRule(body: DraftRedactionRequest) {
  return api<DraftRedactionResponse>('/dsl/redaction/ai-draft', { method: 'POST', body });
}

export function useTestRedactionRule() {
  return useMutation({ mutationFn: testRedactionRule });
}

export function useDraftRedactionRule() {
  return useMutation({ mutationFn: draftRedactionRule });
}
