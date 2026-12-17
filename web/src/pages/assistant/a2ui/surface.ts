import type { assistantCatalog } from './catalog';
import { isObject, mediaAllowed, type Json, type UiArgs } from './format';

const layouts = new Set(['Row', 'Column', 'List', 'Grid', 'Section', 'Summary']);
const inputs = new Set(['Button', 'TextField', 'CheckBox', 'ChoicePicker', 'Slider', 'DateTimeInput', 'Modal', 'Tabs', 'Video', 'AudioPlayer']);
const maxNodes = 80;

function sourceValid(name: string, props: Json) {
  const modes = ['query', 'value', 'values', 'items', 'links', 'points'].filter(key => key in props);
  if (modes.length !== 1) return false;
  const key = modes[0];
  if (key === 'query') return typeof props.query === 'string' && !!props.query.trim() && !['scatter', 'sankey'].includes(String(props.kind));
  if ('range' in props || 'legend' in props) return false;
  if (name === 'Sparkline') return key === 'values' && Array.isArray(props.values) && props.values.length >= 2;
  if (name === 'BarList') return key === 'items' && Array.isArray(props.items) && props.items.length > 0;
  switch (props.kind) {
    case 'progress':
    case 'gauge': return key === 'value';
    case 'scatter':
    case 'heatmap': return key === 'points' && Array.isArray(props.points) && props.points.length > 0 &&
      props.points.every(p => (props.kind === 'scatter' || typeof p.value === 'number') && String(p.x).trim() && String(p.y).trim());
    case 'sankey': return key === 'links' && Array.isArray(props.links) && props.links.length > 0;
    case 'line':
    case 'area': return false;
    default: return key === 'items' && Array.isArray(props.items) && props.items.length > 0;
  }
}

const unsafePath = (path: string) => path.split('/').some(key => ['__proto__', 'prototype', 'constructor'].includes(key));

/** Historical buttons may only report an event. No nested function can run while binding a view. */
function safeBindings(value: unknown, depth = 0): boolean {
  if (depth > 32) return false;
  if (Array.isArray(value)) return value.every(item => safeBindings(item, depth + 1));
  if (!isObject(value)) return true;
  if ('@call' in value || 'call' in value || 'functionCall' in value) return false;
  if ('@path' in value) return typeof value['@path'] === 'string' && !unsafePath(value['@path']);
  return Object.values(value).every(item => safeBindings(item, depth + 1));
}

function validProps(name: string, props: Json, catalog: typeof assistantCatalog) {
  const schema = catalog.components.get(name)?.schema;
  if (!schema || !safeBindings(props)) return false;
  const parsed = schema.safeParse(props);
  if (!parsed.success || Object.keys(props).some(key => !Object.hasOwn(parsed.data, key))) return false;
  if (name === 'Chart' || name === 'Sparkline' || name === 'BarList') return sourceValid(name, props);
  if (name === 'Timeline') return ('incident' in props) !== ('items' in props);
  if (name === 'Table' && Array.isArray(props.rows)) {
    const columns = props.columns as string[];
    return props.rows.every(row => row.length === columns.length);
  }
  if (name === 'Button') return isObject(props.action) && isObject(props.action.event) && typeof props.action.event.name === 'string' && !!props.action.event.name.trim();
  return true;
}

/** Count the rows a template will actually instantiate, including relative paths in a nested list. */
function templateRows(rows: unknown[], data: Json | undefined, path: string): unknown[] | null {
  const parts = path === '.' ? [] : path.split('/').filter(Boolean).map(k => k.replaceAll('~1', '/').replaceAll('~0', '~'));
  if (unsafePath(path)) return null;
  const children: unknown[] = [];
  for (const row of rows) {
    let value: unknown = path.startsWith('/') ? data : row;
    for (const key of parts) {
      value = value && typeof value === 'object' && Object.hasOwn(value, key) ? (value as Json)[key] : undefined;
    }
    if (value === undefined) continue;
    if (!Array.isArray(value) || value.length + children.length > maxNodes) return null;
    children.push(...value);
  }
  return children;
}

/** Validate reachable definitions only. Repeated references cannot expand a DAG into a tree of copies. */
export function prepareSurface(args: UiArgs, catalog: typeof assistantCatalog): { args: UiArgs; partial: boolean } | null {
  const byId = new Map<string, Json>();
  const duplicates = new Set<string>();
  for (const c of args.components) {
    if (typeof c.id !== 'string' || !c.id) continue;
    if (byId.has(c.id)) duplicates.add(c.id);
    byId.set(c.id, c);
  }
  const accepted = new Map<string, Json>();
  let remaining = maxNodes;
  let partial = false;
  // Rollback can revisit invalid branches. Cap that work independently of rendered rows.
  let visits = 0;
  function visit(id: unknown, depth: number, rows: unknown[], insideButton: boolean): boolean {
    if (++visits > maxNodes * 3 || depth > 32 || rows.length > remaining || accepted.size >= maxNodes) return false;
    if (typeof id !== 'string' || accepted.has(id) || duplicates.has(id)) return false;
    const c = byId.get(id);
    if (!c || !mediaAllowed({ components: [c] })) return false;
    const { component, id: _, ...props } = c;
    if (typeof component !== 'string' || (insideButton && inputs.has(component))) return false;
    const before = remaining;
    const size = accepted.size;
    accepted.set(id, { id, component });
    remaining -= rows.length;
    const child = (kid: unknown, scope = rows) => visit(kid, depth + 1, scope, insideButton || component === 'Button');
    let valid = true;
    if (layouts.has(component) && Array.isArray(props.children)) {
      const kids = props.children.filter(kid => child(kid));
      if (kids.length !== props.children.length) partial = true;
      valid = kids.length > 0 || props.children.length === 0 || component === 'Summary';
      props.children = kids;
    } else if (layouts.has(component) && isObject(props.children)) {
      const { path, componentId } = props.children;
      const scope = typeof path === 'string' && path ? templateRows(rows, args.data, path) : null;
      valid = scope !== null && child(componentId, scope);
    } else if (component === 'Tabs' && Array.isArray(props.tabs)) {
      const tabs = props.tabs.filter(tab => isObject(tab) &&
        validProps(component, { ...props, tabs: [tab] }, catalog) && child(tab.child));
      if (tabs.length !== props.tabs.length) partial = true;
      valid = tabs.length > 0;
      props.tabs = tabs;
    } else if (component === 'Card' || component === 'Button') {
      valid = child(props.child);
    } else if (component === 'Modal') {
      valid = typeof props.trigger === 'string' && byId.get(props.trigger)?.component === 'Button' && child(props.trigger) && child(props.content);
    }
    if (valid && validProps(component, props, catalog)) {
      accepted.set(id, { id, component, ...props });
      return true;
    }
    // A rejected branch must not consume another branch's budget or reserve its child IDs.
    remaining = before;
    for (const key of [...accepted.keys()].slice(size)) accepted.delete(key);
    return false;
  }
  if (!visit('root', 0, [args.data], false)) return null;
  return { args: { ...args, components: [...accepted.values()] }, partial };
}
