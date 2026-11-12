/** The first non-empty line of a tool's description, cut to a length that fits one line of the list. */
export function summaryOf(text: string): string {
  const line = text.split('\n').find(part => part.trim())?.trim() ?? '';
  return line.length > 140 ? `${line.slice(0, 140)}…` : line;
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
