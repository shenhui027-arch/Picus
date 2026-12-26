import type { assistantCatalog } from './catalog';
import type { Snapshot } from './evidence';
import { validDiagramLinks } from './diagramData';
import { isObject, isValidActionIntent, mediaAllowed, type Json, type UiArgs } from './format';
import { validateSafeExpr } from './safeExpr';
import { alignedWhatIfValue, whatIfGrid } from './whatIfGrid';
import { isSafeCanvasSpec } from './VisualCanvasView';

import capabilities from './components.json';

const layouts = new Set(['Row', 'Column', 'List', 'Grid', 'Section', 'Summary']);
const inputs = new Set(['Button', 'ActionBar', 'TextField', 'CheckBox', 'ChoicePicker', 'Slider', 'DateTimeInput', 'Modal', 'Tabs', 'Video', 'AudioPlayer']);
const maxNodes = capabilities.maxNodes;
const whatIfKeyPattern = /^[a-zA-Z_][a-zA-Z0-9_]{0,31}$/;

function sourceValid(name: string, props: Json) {
  const modes = ['query', 'value', 'values', 'items', 'links', 'points'].filter(key => key in props);
  if (modes.length !== 1) return false;
  const key = modes[0];
  if (key === 'query') return typeof props.query === 'string' && !!props.query.trim() && !['scatter', 'sankey'].includes(String(props.kind));
  if ('range' in props || 'legend' in props) return false;
  if (name === 'Sparkline') return key === 'values' && Array.isArray(props.values) && props.values.length >= 2;
  if (name === 'BarList') return key === 'items' && Array.isArray(props.items) && props.items.length > 0 &&
    new Set(props.items.map(item => String(item.label).trim())).size === props.items.length;
  if (key === 'items' && Array.isArray(props.items)) {
    const pie = props.kind === 'pie' || props.kind === 'donut';
    const labels = new Set<string>();
    let positive = false;
    for (const item of props.items) {
      if (!isObject(item) || typeof item.label !== 'string' || typeof item.value !== 'number') return false;
      if (pie && item.value < 0) return false;
      positive ||= item.value > 0;
      const name = JSON.stringify([item.label.trim(), pie ? '' : String(item.series || 'value').trim()]);
      if (labels.has(name)) return false;
      labels.add(name);
    }
    if (pie && !positive) return false;
  }
  switch (props.kind) {
    case 'progress':
    case 'gauge': return key === 'value';
    case 'heatmap':
      if (!Array.isArray(props.points) || new Set(props.points.map(p => JSON.stringify([String(p.x), String(p.y)]))).size !== props.points.length) return false;
      return key === 'points' && props.points.length > 0 && props.points.every(p => typeof p.value === 'number' && String(p.x).trim() && String(p.y).trim());
    case 'scatter': return key === 'points' && Array.isArray(props.points) && props.points.length > 0 &&
      props.points.every(p => String(p.x).trim() && String(p.y).trim());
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

function validProps(name: string, props: Json, catalog: typeof assistantCatalog, replay = false) {
  const schema = catalog.components.get(name)?.schema;
  if (!schema || !safeBindings(props)) return false;
  // Layout weight is shared by every node, including Picus catalog components.
  const { weight, ...fields } = props;
  if (weight !== undefined && (typeof weight !== 'number' || !Number.isFinite(weight) || weight < 0)) return false;
  const parsed = schema.safeParse(fields);
  if (!parsed.success || Object.keys(fields).some(key => !Object.hasOwn(parsed.data, key))) return false;
  if (name === 'Chart' || name === 'Sparkline' || name === 'BarList') return sourceValid(name, props);
  if (name === 'Topology' && !('nodes' in props || 'edges' in props || 'direction' in props)) return true;
  if (name === 'Diagram' || name === 'Topology') {
    if (!Array.isArray(props.nodes) || !Array.isArray(props.edges) || 'focus' in props || 'depth' in props) return false;
    return validDiagramLinks({ nodes: props.nodes, edges: props.edges });
  }
  if (name === 'Timeline') return ('incident' in props) !== ('items' in props);
  if (name === 'Table' && Array.isArray(props.rows)) {
    const columns = props.columns as string[];
    return props.rows.every(row => row.length === columns.length);
  }
  if (name === 'Button') return isObject(props.action) && isObject(props.action.event) && typeof props.action.event.name === 'string' && !!props.action.event.name.trim();
  if (name === 'ViewSwitch') {
    if (!Array.isArray(props.options) || props.options.length < 2 || props.options.length > 8) return false;
    const seen = new Set<string>();
    for (const opt of props.options) {
      if (!isObject(opt) || typeof opt.value !== 'string' || !opt.value.trim() || seen.has(opt.value)) return false;
      if (typeof opt.label === 'string' && !opt.label.trim()) return false;
      if (typeof opt.child !== 'string' || !opt.child.trim()) return false;
      seen.add(opt.value);
    }
    if (props.defaultValue !== undefined && (typeof props.defaultValue !== 'string' || !seen.has(props.defaultValue))) return false;
    return true;
  }
  if (name === 'CompareCard') {
    if (typeof props.title === 'string' && !props.title.trim()) return false;
    if (typeof props.leftLabel !== 'string' || !props.leftLabel.trim()) return false;
    if (typeof props.rightLabel !== 'string' || !props.rightLabel.trim()) return false;
    if (!Array.isArray(props.items) || props.items.length < 1 || props.items.length > 20) return false;
    return props.items.every(item => isObject(item) && typeof item.label === 'string' && !!item.label.trim());
  }
  if (name === 'ActionBar') {
    if (!Array.isArray(props.items) || props.items.length < 1 || props.items.length > 6) return false;
    return props.items.every(item => {
      if (!isObject(item) || typeof item.label !== 'string' || !item.label.trim()) return false;
      const hasAction = 'action' in item && item.action !== undefined;
      const hasIntent = 'intent' in item && item.intent !== undefined;
      if (!hasAction && !hasIntent) return false;
      if ('target' in item && item.target !== undefined && !hasIntent) return false;
      if (hasIntent && !isValidActionIntent(item.intent, item.target)) return false;
      if (hasAction) {
        if (!isObject(item.action) || !isObject(item.action.event)) return false;
        const event = item.action.event;
        if (typeof event.name !== 'string' || !event.name.trim()) return false;
        if (typeof event.userMessage === 'string' && !event.userMessage.trim()) return false;
      }
      return true;
    });
  }
  if (name === 'WhatIf') {
    if (typeof props.title === 'string' && !props.title.trim()) return false;
    if (!Array.isArray(props.controls) || props.controls.length < 1 || props.controls.length > 6) return false;
    if (!Array.isArray(props.metrics) || props.metrics.length < 1 || props.metrics.length > 6) return false;
    const keys = new Set<string>();
    for (const c of props.controls) {
      if (!isObject(c) || typeof c.key !== 'string' || !whatIfKeyPattern.test(c.key) || unsafePath(c.key) || keys.has(c.key)) return false;
      if (typeof c.label !== 'string' || !c.label.trim()) return false;
      if (typeof c.min !== 'number' || typeof c.max !== 'number' || typeof c.value !== 'number') return false;
      if (!Number.isFinite(c.min) || !Number.isFinite(c.max) || !Number.isFinite(c.value)) return false;
      if (c.max <= c.min || c.value < c.min || c.value > c.max) return false;
      if (c.step !== undefined && (typeof c.step !== 'number' || !Number.isFinite(c.step) || c.step <= 0)) return false;
      const grid = whatIfGrid({ min: c.min, max: c.max, step: c.step });
      if (!grid || (!replay && (grid.last === grid.min || !alignedWhatIfValue(grid, c.value)))) return false;
      keys.add(c.key);
    }
    return props.metrics.every(m =>
      isObject(m) && typeof m.label === 'string' && !!m.label.trim() &&
      typeof m.expr === 'string' && !!m.expr.trim() && (replay || validateSafeExpr(m.expr, keys)),
    );
  }
  if (name === 'VisualCanvas') {
    if (typeof props.title === 'string' && !props.title.trim()) return false;
    return isSafeCanvasSpec({ html: props.html, css: props.css, script: props.script });
  }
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

export type LayoutMode = 'compact' | 'smallPlot' | 'plot' | 'stack' | 'flow';

// Estimate the space required by *frozen* labels. Never query live data to place a historical chart.
function figureSize(node: Json, snapshot?: Snapshot): LayoutMode {
  const type = String(node.component);
  if (capabilities.layouts.compact.includes(type)) return 'compact';
  if (capabilities.layouts.stack.includes(type) || type === 'Topology' || type === 'Diagram') return 'stack';
  if (!capabilities.layouts.plot.includes(type)) return 'flow';
  const short = (label: unknown) => typeof label === 'string' && label.replace(/[^\x00-\x7f]/gu, 'xx').length <= 16;
  if (type === 'BarList' || ['pie', 'donut', 'bar'].includes(String(node.kind))) {
    if (Array.isArray(node.items) && node.items.length <= 8 &&
      node.items.every(item => isObject(item) && !item.series && short(item.label))) return 'smallPlot';
  }
  if (snapshot && (type === 'BarList' || node.kind === 'line' || node.kind === 'area')) {
    if (snapshot.items.length > 3) return 'stack';
    if (snapshot.items.length <= 2 && (!node.legend || short(node.legend)) &&
      snapshot.items.every(item => short(Object.values(item.labels).join(' ')))) return 'smallPlot';
  }
  return 'plot';
}

// prepareSurface stores parents before their children. Measure each subtree once, from the leaves up.
// A comparison fits beside another plot, but a group of comparisons needs its own row.
function layoutSurface(args: UiArgs, originals: Map<string, string>, evidence?: ReadonlyMap<string, Snapshot>) {
  const lanes = new Map<string, LayoutMode[]>();
  const modes = new Map<string, LayoutMode>();
  const footprint = new Map<string, LayoutMode>();
  const components = args.components.slice();
  for (let i = components.length - 1; i >= 0; i--) {
    const node = components[i];
    const type = String(node.component);
    const id = String(node.id);
    // Cards, tab panes, and view switches expose one child at a time. Reserve space for the widest pane.
    if (type === 'Card' || type === 'Tabs' || type === 'ViewSwitch') {
      const panes = Array.isArray(node.tabs) ? node.tabs.filter(isObject).map(tab => tab.child)
        : Array.isArray(node.options) ? node.options.filter(isObject).map(opt => opt.child)
        : [node.child];
      const sizes = panes.map(key => footprint.get(String(key)));
      footprint.set(id, sizes.includes('stack') ? 'stack' : sizes.includes('plot') ? 'plot' : sizes.includes('smallPlot') ? 'smallPlot' : 'flow');
      continue;
    }
    if (!layouts.has(type)) {
      footprint.set(id, figureSize(node, evidence?.get(originals.get(id) ?? id)));
      continue;
    }
    const template = isObject(node.children) ? node.children : undefined;
    const ids = Array.isArray(node.children) ? node.children : template ? [template.componentId] : [];
    const children = ids.map(key => footprint.get(String(key)) ?? 'flow');
    // The SDK resolves children to runtime handles. Plan by definition order before that remap.
    if (!template) lanes.set(id, children);
    const plots = children.includes('plot') || children.includes('smallPlot');
    const hasFlow = children.includes('flow');
    const full = children.includes('stack') || (plots && hasFlow);
    const plain = Object.keys(node).every(key => ['id', 'component', 'children', 'weight'].includes(key));
    // A Column may start with one sentence and later acquire a chart or
    // table. Keep its renderer stable as the remaining children arrive.
    if (plain && !template && (type === 'Column' || type === 'Row')) {
      const columns = children.every(child => child === 'flow') ? (type === 'Row' ? Math.min(4, Math.max(2, children.length)) : 1)
        : plots || full || hasFlow ? 2 : Math.min(4, Math.max(1, children.length));
      components[i] = { ...node, component: 'Grid', columns };
    }
    const mode = full ? 'stack' : children.includes('plot') ? 'plot' : plots ? 'smallPlot'
      : children.length && children.every(child => child === 'compact') ? 'compact' : 'flow';
    modes.set(id, mode);
    const group = !!template || children.length > 1;
    footprint.set(id, plots && group ? 'stack' : mode === 'compact' ? 'flow' : mode);
  }
  return { modes, lanes, render: { ...args, components } };
}

// The SDK requires UAX #31 identifiers. Older turns and tool responses use
// IDs such as cpu-1. Remap references only in the renderer, never in the audit record.
export function rendererSurface(args: UiArgs, evidence?: ReadonlyMap<string, Snapshot>) {
  const originals = new Map<string, string>();
  const names = new Map<string, string>();
  const used = new Set(args.components.map(c => String(c.id)));
  let next = 0;
  for (const id of used) {
    if (/^[\p{XID_Start}_]\p{XID_Continue}*$/u.test(id)) continue;
    let key: string;
    do { key = '_picus_' + next++; } while (used.has(key));
    names.set(id, key);
    originals.set(key, id);
  }
  const ref = (value: unknown) => typeof value === 'string' ? names.get(value) ?? value : value;
  const renamed = names.size === 0 ? args : { ...args, components: args.components.map(c => {
    const node: Json = { ...c };
    for (const field of ['id', 'child', 'trigger', 'content']) if (field in c) node[field] = ref(c[field]);
    if (Array.isArray(c.children)) node.children = c.children.map(ref);
    if (isObject(c.children)) node.children = { ...c.children, componentId: ref(c.children.componentId) };
    if (Array.isArray(c.tabs)) node.tabs = c.tabs.map(tab => isObject(tab) ? { ...tab, child: ref(tab.child) } : tab);
    if (Array.isArray(c.options)) node.options = c.options.map(opt => isObject(opt) && 'child' in opt ? { ...opt, child: ref(opt.child) } : opt);
    return node;
  }) };
  // Match original table IDs first so a stale ID cannot alias an SDK-generated name.
  const conflicts = new Set(args.presentation?.ranking_conflicts);
  const warnings = new Set<string>();
  for (const c of args.components) {
    if (c.component === 'Table' && typeof c.id === 'string' && conflicts.has(c.id)) warnings.add(names.get(c.id) ?? c.id);
  }
  return { ...layoutSurface(renamed, originals, evidence), names, originals, warnings };
}

/** Validate reachable definitions only. Repeated references cannot expand a DAG into a tree of copies. */
export function prepareSurface(args: UiArgs, catalog: typeof assistantCatalog, replay = false): { args: UiArgs; partial: boolean } | null {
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
    } else if (component === 'ViewSwitch' && Array.isArray(props.options)) {
      const seen = new Set<string>();
      const options = props.options.filter(option => {
        if (!isObject(option) || typeof option.value !== 'string' || !option.value.trim() || seen.has(option.value)) return false;
        if (!child(option.child)) return false;
        seen.add(option.value);
        return true;
      });
      if (options.length !== props.options.length) partial = true;
      valid = options.length >= 2 && options.length <= 8;
      props.options = options;
    } else if (component === 'Card' || component === 'Button') {
      valid = child(props.child);
    } else if (component === 'Modal') {
      valid = typeof props.trigger === 'string' && byId.get(props.trigger)?.component === 'Button' && child(props.trigger) && child(props.content);
    }
    if (valid && validProps(component, props, catalog, replay)) {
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
