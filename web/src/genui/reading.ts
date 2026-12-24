import { hashKey } from '@tanstack/react-query';
import { binding, type Snapshot } from './evidence';
import { isObject, type Json } from './format';
import type { Panel } from './panels';
import { readOperation } from './OperationFigureData';

// This plan changes disclosure only. The SDK, selection, linked figures and reports
// still receive the complete, immutable panels with their original component ids.
export interface Reading {
  same: string;
  view?: 'bars' | 'table' | 'chart';
  dataset?: string;
  values?: [string, number | string][];
  rank?: Json[];
  tableRows?: unknown[][];
  limited?: boolean;
  titleCovered?: boolean;
  note?: string;
  snapshot?: Snapshot;
  unit?: string;
  rows?: number;
}

export interface Group {
  main: number;
  more: { index: number; rows?: number; duplicate: boolean }[];
}

function figure(panel: Panel, node: Json, result: ReturnType<typeof binding.safeParse>): Reading | undefined {
  const { id, title, ...body } = node;
  const name = String(id);
  const p = panel.args.presentation;
  if (title != null && typeof title !== 'string') return;
  const snapshot = panel.evidence.get(name);
  const unit = typeof node.unit === 'string' ? node.unit : undefined;
  if (snapshot && p) {
    const note = hashKey([snapshot.source, snapshot.start, snapshot.end, snapshot.denominator, snapshot.bucket_reduce, !!unit?.trim()]);
    return { same: hashKey([body, p.snapshots[name]]), note, snapshot, unit };
  }
  const raw = p?.bindings && Object.hasOwn(p.bindings, name) ? p.bindings[name] : undefined;
  if (raw === undefined) {
    if ((node.component === 'Stat' || node.component === 'Sparkline') && !node.query) {
      const ranked = p?.service_rankings && Object.entries(p.service_rankings).some(([k, v]) =>
        k === name || (isObject(v) && v.table_id === name));
      if (!ranked) return { same: hashKey(['model', name, body]), note: 'model' };
    }
    return;
  }
  if (!p || node.query) return;
  if (!result.success) return;
  const b = result.data;
  const count = b.row_keys.length;
  if ((b.filtered && !b.filter) || (!b.aggregate && b.inputs !== count)) return;
  if (unit !== b.unit && (node.component !== 'Table' || unit)) return;
  const table = node.component === 'Table';
  const bar = node.component === 'BarList';
  const chart = node.component === 'Chart' && node.kind === 'bar';
  const items = table ? node.rows : node.items;
  if (table || bar || chart) {
    if (!Array.isArray(items) || items.length !== count) return;
  } else if (node.component !== 'Stat' && node.component !== 'Sparkline' && node.component !== 'Chart') return;
  const rank = p.service_rankings?.[name];
  const same = hashKey([body, raw, rank]);
  const reading: Reading = { same, note: hashKey([raw]), rows: table ? count : undefined };
  if (!Array.isArray(items) || !(table || bar || chart)) return reading;
  const values: NonNullable<Reading['values']> = [];
  // Bound tables use the label in the first cell and the measurement in the
  // last. Preserve intermediate cells (status, RPS, etc.) in the actual table.
  for (const item of items) {
    const label = table && Array.isArray(item) ? item[0] : isObject(item) ? item.label : undefined;
    const value = table && Array.isArray(item) ? item.at(-1) : isObject(item) ? item.value : undefined;
    if (typeof label !== 'string' || !label.trim() || !(typeof value === 'number' && Number.isFinite(value)
      || table && b.unit === '%' && typeof value === 'string' && /^-?\d+\.\d\d%$/.test(value))) return;
    values.push([label, value]);
  }
  if (new Set(values.map(([label]) => label)).size !== count) return;
  if (bar) {
    const limit = Number(node.limit ?? 8);
    if (values.some(([, v], i) => i && values[i - 1][1] < v)) return;
    reading.limited = limit < count;
  }
  if (rank != null) {
    if (!isObject(rank) || rank.ref !== b.ref || rank.end !== b.end || rank.seconds !== b.end - b.start ||
      !Array.isArray(rank.rows) || rank.rows.length !== count || !rank.rows.every(isObject)) return;
    if (!rank.rows.every((r, i) => r.service_label === values[i][0] && typeof r.error_rate === 'number'
      && r.error_rate * 100 === values[i][1] && typeof r.status === 'string' && typeof r.rps === 'number'
      && Number.isFinite(r.rps))) return;
    reading.rank = rank.rows;
  }
  if (table) reading.tableRows = items as unknown[][];
  return { ...reading, dataset: reading.note, values, view: table ? 'table' : bar ? 'bars' : 'chart' };
}

function equivalent(a: Reading, b: Reading) {
  if (a.same === b.same) return true;
  if (!a.dataset || a.dataset !== b.dataset || a.view === b.view || !a.values || !b.values || a.values.length !== b.values.length) return false;
  // A truncated leaderboard may open the complete rows of the same binding, never a different Top N.
  if (a.limited && !b.tableRows || b.limited && !a.tableRows) return false;
  const rank = a.rank ?? b.rank;
  const rows = a.tableRows ?? b.tableRows;
  if (rank && rows && !rank.every((r, i) => r.status === rows[i][1] && r.rps === rows[i][2])) return false;
  return a.values.every(([label, x], i) => {
    const [other, y] = b.values![i];
    if (label !== other) return false;
    if (typeof x === 'number' && typeof y === 'string') return x.toFixed(2) + '%' === y;
    if (typeof y === 'number' && typeof x === 'string') return y.toFixed(2) + '%' === x;
    return x === y;
  });
}

// Do not move items across unrelated text, controls, tabs or another section.
// A duplicate remains inspectable even if its caption was reworded.
export function groupReadings(items: (Reading | undefined)[]): Group[] {
  const result: Group[] = [];
  for (const [index, item] of items.entries()) {
    const previous = result.at(-1);
    const lead = previous && items[previous.main];
    if (!previous || !lead || !item || !equivalent(lead, item) ||
      previous.more.some(({ index: i }) => !equivalent(items[i]!, item))) {
      result.push({ main: index, more: [] });
    } else {
      previous.more.push({ index, duplicate: lead.same === item.same, rows: item.rows });
    }
  }
  return result;
}

export function readPanel(panel: Panel) {
  const { args, partial, invalid } = panel;
  const p = args.presentation;
  const readings = new Map<string, Reading>();
  const refs = new Set<string>();
  const nodes = args.components;
  const safe = !invalid && !partial && !p?.ranking_conflicts?.length && !p?.scope_conflicts?.length &&
    !Object.keys(p?.failures ?? {}).length && !args.data && nodes.every(c => !isObject(c.children) &&
      ['Grid', 'Summary', 'Section', 'Row', 'Column', 'Chart', 'Stat', 'Table', 'Sparkline', 'BarList',
        'Text', 'Callout', 'Card', 'Timeline', 'OpsView', 'Steps', 'CodeBlock', 'KeyValue', 'Badge',
        'ViewSwitch', 'CompareCard', 'ActionBar', 'WhatIf', 'VisualCanvas', 'Diagram', 'Topology'].includes(String(c.component)));
  if (safe) {
    const byId = new Map(nodes.map(node => [String(node.id), node]));
    for (const c of nodes) {
      const id = String(c.id);
      const b = binding.safeParse(p?.bindings?.[id]);
      const item = figure(panel, c, b);
      if (item) readings.set(id, item);
      if (b.success) refs.add(b.data.ref);
      if (c.component === 'OpsView') {
        const op = readOperation(p?.operations?.[id]);
        if (op && op.ref === c.source && op.kind === c.kind && !op.partial) refs.add(op.ref);
      }
    }
    // A plain Card is transparent to the reader. Its child keeps the original
    // selection id and renders unchanged inside the SDK's wrapper.
    for (const c of nodes) {
      if (c.component === 'Card' && Object.keys(c).length === 3) {
        const item = readings.get(String(c.child));
        if (item) readings.set(String(c.id), item);
      }
      // A section title or adjacent line may already name the ranking, with a
      // parenthesized qualifier. Keep the full line and the original figure label.
      if (!Array.isArray(c.children)) continue;
      for (const [index, id] of c.children.entries()) {
        const item = readings.get(id);
        if (item?.view !== 'bars') continue;
        const title = byId.get(id)?.title;
        if (typeof title !== 'string' || !title) continue;
        const previous = byId.get(c.children[index - 1]);
        const label = previous?.component === 'Text' ? previous.text : !index ? c.title : undefined;
        if (typeof label !== 'string' || !label.startsWith(title)) continue;
        const suffix = label.slice(title.length).trim();
        if (!suffix || /^[(（][^\n]+[)）]$/.test(suffix)) item.titleCovered = true;
      }
    }
  }
  // Identity for a whole read-only panel follows the prepared tree's reading
  // order, never the input definition order or a renderer-generated handle.
  let whole: Reading | undefined;
  if (safe && p && !args.panel_id && readings.size) {
    const keys: unknown[] = [];
    let complete = true;
    for (const { id, children, ...props } of nodes) {
      const single = readings.get(String(id));
      if (single && single.note !== 'model') keys.push(single.same);
      else if (Array.isArray(children)) keys.push([props, children.length]);
      else complete = false;
    }
    if (complete) whole = nodes.length === 1 ? readings.get('root') : { same: hashKey(keys) };
  }
  return { readings, refs: [...refs], whole };
}
