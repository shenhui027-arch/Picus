/**
 * How a pattern of one's own is replaced: the whole match, or the part in its group. The server
 * replaces the first group when there is one, so "whole" with groups is written as one named group
 * `s` around the pattern — that is how it is read back too.
 */
export type Scope = 'whole' | 'group';

const wrapStart = '(?P<s>';

/** Whether the pattern has a capturing group (plain or named), outside escapes and classes. */
export function hasGroups(pattern: string): boolean {
  let inClass = false;
  for (let i = 0; i < pattern.length; i++) {
    const c = pattern[i];
    if (c === '\\') { i++; continue; }
    if (inClass) { if (c === ']') inClass = false; continue; }
    if (c === '[') { inClass = true; if (pattern[i + 1] === ']') i++; continue; }
    if (c === '(') {
      if (pattern[i + 1] !== '?') return true;
      if (pattern.startsWith('?P<', i + 1) || (pattern[i + 2] === '<' && pattern[i + 3] !== '=' && pattern[i + 3] !== '!')) return true;
    }
  }
  return false;
}

/** The index of the parenthesis closing the one at `open`, or -1. */
function closing(pattern: string, open: number): number {
  let depth = 0;
  let inClass = false;
  for (let i = open; i < pattern.length; i++) {
    const c = pattern[i];
    if (c === '\\') { i++; continue; }
    if (inClass) { if (c === ']') inClass = false; continue; }
    if (c === '[') { inClass = true; if (pattern[i + 1] === ']') i++; continue; }
    if (c === '(') depth++;
    if (c === ')' && --depth === 0) return i;
  }
  return -1;
}

/** A stored pattern as the form shows it: the regex people typed, and its scope. */
export function readPattern(stored: string): { regex: string; scope: Scope } {
  if (stored.startsWith(wrapStart) && closing(stored, 0) === stored.length - 1) {
    return { regex: stored.slice(wrapStart.length, -1), scope: 'whole' };
  }
  return { regex: stored, scope: hasGroups(stored) ? 'group' : 'whole' };
}

/** The pattern to store for the form's regex and scope; null when "group" has no group to replace. */
export function writePattern(regex: string, scope: Scope): string | null {
  if (scope === 'group') return hasGroups(regex) ? regex : null;
  return hasGroups(regex) ? `${wrapStart}${regex})` : regex;
}

export interface Span {
  start: number;
  end: number;
  rule: string;
}

/** The text cut at the spans (merged where they overlap), for rendering marks. */
export function segments(text: string, spans: Span[]): { text: string; rules: string[] }[] {
  const sorted = [...spans].filter(s => s.end > s.start).sort((a, b) => a.start - b.start);
  const out: { text: string; rules: string[] }[] = [];
  let at = 0;
  let i = 0;
  while (i < sorted.length) {
    const start = sorted[i].start;
    let end = sorted[i].end;
    const rules = new Set([sorted[i].rule]);
    i++;
    while (i < sorted.length && sorted[i].start < end) {
      end = Math.max(end, sorted[i].end);
      rules.add(sorted[i].rule);
      i++;
    }
    if (start > at) out.push({ text: text.slice(at, start), rules: [] });
    out.push({ text: text.slice(Math.max(start, at), end), rules: [...rules] });
    at = Math.max(at, end);
  }
  if (at < text.length) out.push({ text: text.slice(at), rules: [] });
  return out;
}
