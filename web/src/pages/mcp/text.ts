/**
 * Turns the description a tool writes for the model into something a person can scan: a one-line
 * summary for the list, and short paragraphs for the expanded view.
 */

const enders = new Set(['。', '！', '？', '!', '?']);
const openers = new Set(['（', '(', '「', '『', '“', '[', '【', '{']);
const closers = new Set(['）', ')', '」', '』', '”', ']', '】', '}']);

/** Sentences, split at a full stop or a line break, but never inside brackets or quotes. */
export function sentencesOf(text: string): string[] {
  const out: string[] = [];
  let current = '';
  let depth = 0;
  const flush = () => {
    if (current.trim()) out.push(current.trim());
    current = '';
  };
  for (const char of text) {
    if (char === '\n') {
      flush();
      continue;
    }
    current += char;
    if (openers.has(char)) depth++;
    else if (closers.has(char)) depth = Math.max(0, depth - 1);
    else if (depth === 0 && enders.has(char)) flush();
  }
  flush();
  // An English full stop ends a sentence only before a space and a capital, so "v1.2" stays whole.
  return out.flatMap(sentence => sentence.split(/(?<=\.)\s+(?=[A-Z])/));
}

/** The first sentence, which the list shows on one line. */
export const summaryOf = (text: string) => sentencesOf(text)[0] ?? '';

/** A short heading a sentence starts with, such as "何时用：" or "Note:". */
export function labelOf(sentence: string): { label: string; rest: string } | null {
  const match = /^([^\s：:，,。]{1,6})[：:]\s*(.+)$/s.exec(sentence);
  return match ? { label: match[1], rest: match[2] } : null;
}

export interface Param {
  name: string;
  type: string;
  required: boolean;
  description: string;
}

interface SchemaNode {
  type?: string | string[];
  enum?: unknown[];
  items?: SchemaNode;
  anyOf?: SchemaNode[];
  oneOf?: SchemaNode[];
  description?: string;
  properties?: Record<string, SchemaNode>;
  required?: string[];
}

function typeOf(node: SchemaNode): string {
  if (node.enum?.length) return node.enum.map(value => JSON.stringify(value)).join(' | ');
  const variants = node.anyOf ?? node.oneOf;
  if (variants?.length) return [...new Set(variants.map(typeOf))].filter(type => type !== 'null').join(' | ') || 'null';
  const type = Array.isArray(node.type) ? node.type.filter(item => item !== 'null').join(' | ') : node.type;
  if (type === 'array' && node.items) return `${typeOf(node.items)}[]`;
  return type ?? '—';
}

/** The top-level arguments from a tool's JSON Schema; empty when there is no schema or it has no properties. */
export function paramsOf(schema: unknown): Param[] {
  if (!schema || typeof schema !== 'object') return [];
  const root = schema as SchemaNode;
  const required = new Set(root.required ?? []);
  return Object.entries(root.properties ?? {})
    .map(([name, node]) => ({ name, type: typeOf(node ?? {}), required: required.has(name), description: node?.description ?? '' }))
    .sort((a, b) => Number(b.required) - Number(a.required));
}
