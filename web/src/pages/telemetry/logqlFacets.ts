import { quoted } from './links';

/**
 * Facet clicks on the logs page, as edits of the LogQL text. A facet is one `label="value"`
 * filter per label: a stream label lives in the `{…}` selector, any other label in a
 * `| label="value"` stage. Picking a value replaces the label's filter, picking it again removes
 * it, and everything else the user wrote is kept as written.
 */

/** One `name op value` matcher inside the `{…}` selector, as written. */
interface Matcher {
  name: string;
  op: string;
  /** The decoded value of a double-quoted or backtick string. */
  value: string;
  /** The matcher's own text, trimmed, for writing it back unchanged. */
  text: string;
}

/** A query cut at its top level: the selector, if it starts with one, and the rest split before each `|` stage. */
interface Parts {
  /** null when the query does not start with a well-formed `{…}`; the whole text is then `head` and `stages`. */
  matchers: Matcher[] | null;
  /** Text after the selector up to the first stage, verbatim (whitespace, or a line filter such as `!= "x"`). */
  head: string;
  /** Each pipeline stage from its `|` up to (not including) the next stage's `|`, verbatim with trailing whitespace. */
  stages: string[];
}

function decodeValue(raw: string): string {
  if (raw.startsWith('`')) return raw.slice(1, -1);
  try {
    return JSON.parse(raw) as string;
  } catch {
    return raw.slice(1, -1);
  }
}

/**
 * Cuts `query` into `Parts`. Quotes ("…" with backslash escapes, and `…`) and nesting in (), {} and []
 * hide everything inside them. A stage starts at a top-level `|` that is not followed by `=` or `~`
 * (those are the line filters `|=` and `|~`, which stay inside the stage or head they appear in).
 * The selector's inside is split at top-level commas; a part that is not `name op value` (op one of
 * `=`, `!=`, `=~`, `!~`, the value one quoted string) makes `matchers` null, as does an unclosed `{`.
 */
export function splitQuery(query: string): Parts {
  let quote: '"' | '`' | null = null;
  let escaped = false;
  const stack: string[] = [];
  let firstNonWs = -1;
  let selStart = -1;
  let selEnd = -1;
  const commas: number[] = [];
  const stageStarts: number[] = [];

  for (let i = 0; i < query.length; i++) {
    const ch = query.charAt(i);
    if (quote === '"') {
      if (escaped) escaped = false;
      else if (ch === '\\') escaped = true;
      else if (ch === '"') quote = null;
      continue;
    }
    if (quote === '`') {
      if (ch === '`') quote = null;
      continue;
    }
    if (firstNonWs < 0) {
      if (/\s/.test(ch)) continue;
      firstNonWs = i;
      if (ch === '{') selStart = i;
    }
    if (ch === '"' || ch === '`') {
      quote = ch;
    } else if (ch === '(') {
      stack.push(')');
    } else if (ch === '[') {
      stack.push(']');
    } else if (ch === '{') {
      stack.push('}');
    } else if (ch === ')' || ch === ']' || ch === '}') {
      if (stack[stack.length - 1] === ch) {
        stack.pop();
        if (selStart >= 0 && selEnd < 0 && stack.length === 0) selEnd = i;
      }
    } else if (ch === ',' && selStart >= 0 && selEnd < 0 && stack.length === 1) {
      commas.push(i);
    } else if (ch === '|' && stack.length === 0) {
      const next = query[i + 1];
      if (next !== '=' && next !== '~') stageStarts.push(i);
    }
  }

  let matchers: Matcher[] | null = null;
  if (selStart >= 0 && selEnd >= 0) {
    const matcherRe = /^([A-Za-z_][A-Za-z0-9_]*)\s*(=~|!~|!=|=)\s*("(?:[^"\\]|\\.)*"|`[^`]*`)$/;
    const parsed: Matcher[] = [];
    let segStart = selStart + 1;
    let ok = true;
    for (const segEnd of [...commas, selEnd]) {
      const text = query.slice(segStart, segEnd).trim();
      const m = matcherRe.exec(text);
      if (!m || !m[1] || !m[2] || !m[3]) {
        ok = false;
        break;
      }
      parsed.push({ name: m[1], op: m[2], value: decodeValue(m[3]), text });
      segStart = segEnd + 1;
    }
    if (ok) matchers = parsed;
  }

  const bodyStart = matchers !== null ? selEnd + 1 : 0;
  const firstStage = stageStarts[0];
  if (firstStage === undefined) {
    return { matchers, head: query.slice(bodyStart), stages: [] };
  }
  const head = query.slice(bodyStart, firstStage);
  const stages = stageStarts.map((start, k) => query.slice(start, stageStarts[k + 1] ?? query.length));
  return { matchers, head, stages };
}

/** Writes `Parts` back: `{m1, m2}` (matchers joined by ", ") + head + stages, with trailing whitespace trimmed. */
function joinQuery(parts: Parts): string {
  const prefix = parts.matchers === null ? '' : `{${parts.matchers.map(m => m.text).join(', ')}}`;
  return (prefix + parts.head + parts.stages.join('')).trimEnd();
}

/** The value of a `| label="value"` stage (any spacing, double-quoted or backtick value), or undefined when the stage is anything else. */
function stageValue(stage: string, label: string): string | undefined {
  const m = new RegExp(`^\\|\\s*${label}\\s*=\\s*("(?:[^"\\\\]|\\\\.)*"|\`[^\`]*\`)\\s*$`).exec(stage);
  return m && m[1] ? decodeValue(m[1]) : undefined;
}

/**
 * The value the query currently filters `label` on, or undefined. For a stream label: its `=` matcher in the selector,
 * else the last `| label="…"` stage. For any other label: the last `| label="…"` stage.
 */
export function facetValue(query: string, label: string, streamLabel = 'service_name'): string | undefined {
  const parts = splitQuery(query);
  if (label === streamLabel && parts.matchers) {
    const matcher = parts.matchers.find(m => m.name === label && m.op === '=');
    if (matcher) return matcher.value;
  }
  for (let i = parts.stages.length - 1; i >= 0; i--) {
    const stage = parts.stages[i];
    if (stage === undefined) continue;
    const val = stageValue(stage, label);
    if (val !== undefined) return val;
  }
  return undefined;
}

/**
 * The query without any filter on `label`: every `| label="…"` stage goes, and for a stream label every matcher on it
 * goes from the selector; if that empties the selector, `label=~".+"` stands in (Loki needs one non-empty matcher).
 */
export function withoutFacet(query: string, label: string, streamLabel = 'service_name'): string {
  const parts = splitQuery(query);
  const stages = parts.stages.filter(s => stageValue(s, label) === undefined);
  let matchers = parts.matchers;
  if (label === streamLabel && matchers !== null) {
    matchers = matchers.filter(m => m.name !== label);
    if (matchers.length === 0) {
      matchers = [{ name: label, op: '=~', value: '.+', text: `${label}=~".+"` }];
    }
  }
  return joinQuery({ matchers, head: parts.head, stages });
}

/**
 * The query after clicking `value` in the `label` facet: removes the filter when `value` is already the picked one;
 * otherwise drops any filter on `label` and adds `label="value"` — at the first removed matcher's place in the
 * selector for a stream label (at the end of the selector when there was none), else as a stage at the end.
 * When the query has no well-formed selector, a stream label falls back to a stage too.
 */
export function toggleFacet(query: string, label: string, value: string, streamLabel = 'service_name'): string {
  if (facetValue(query, label, streamLabel) === value) return withoutFacet(query, label, streamLabel);
  const parts = splitQuery(query);
  const stages = parts.stages.filter(s => stageValue(s, label) === undefined);
  if (label === streamLabel && parts.matchers !== null) {
    const firstIdx = parts.matchers.findIndex(m => m.name === label);
    const matchers = parts.matchers.filter(m => m.name !== label);
    const added: Matcher = { name: label, op: '=', value, text: `${label}=${quoted(value)}` };
    if (firstIdx >= 0) matchers.splice(firstIdx, 0, added);
    else matchers.push(added);
    return joinQuery({ matchers, head: parts.head, stages });
  }
  return `${joinQuery({ matchers: parts.matchers, head: parts.head, stages })} | ${label}=${quoted(value)}`;
}

/** The value of a `| label!="value"` stage, or undefined when the stage is anything else. */
function excludedStageValue(stage: string, label: string): string | undefined {
  const m = new RegExp(`^\\|\\s*${label}\\s*!=\\s*("(?:[^"\\\\]|\\\\.)*"|\`[^\`]*\`)\\s*$`).exec(stage);
  return m && m[1] ? decodeValue(m[1]) : undefined;
}

/** The values the query leaves out of `label`, one `| label!="value"` stage each, in the order written. */
export function excludedValues(query: string, label: string): string[] {
  const out: string[] = [];
  for (const stage of splitQuery(query).stages) {
    const value = excludedStageValue(stage, label);
    if (value !== undefined && !out.includes(value)) out.push(value);
  }
  return out;
}

/**
 * The query after excluding `value` from `label`, or taking the exclusion back when it is already there. Excluding
 * the picked value drops the pick first, so the query never asks for a value and against it at once.
 */
export function toggleExclude(query: string, label: string, value: string, streamLabel = 'service_name'): string {
  const parts = splitQuery(query);
  if (excludedValues(query, label).includes(value)) {
    return joinQuery({ ...parts, stages: parts.stages.filter(s => excludedStageValue(s, label) !== value) });
  }
  const base = facetValue(query, label, streamLabel) === value ? withoutFacet(query, label, streamLabel) : query;
  return `${base} | ${label}!=${quoted(value)}`;
}
