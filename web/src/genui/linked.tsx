import { createContext, useContext, useMemo, type ReactNode } from 'react';
import { sampleTimes, selectedSpans } from '../ui/chart/sampleRange';
import type { Snapshot } from './evidence';
import { useA2uiReply } from './context';
import type { FollowupRef, FollowupSelection } from './followup';
import { isObject, reportUnit, type Json } from './format';
import type { Panel } from './panels';
import { useSource } from './source';

type Span = [number, number];
type Links = { rows: Set<number>; ranges: Span[] };
const empty: Links = { rows: new Set(), ranges: [] };
const LinkedContext = createContext(new Map<string, Links>());
const key = (step: number, id: string) => step + ':' + id;

// A server-bound ranking names its table. Older static figures must agree on a
// unique entity column and a full column of readings, never just a common label.
function tableOrder(table: Json, figure: Json, bound: boolean) {
  const rows = table.rows as unknown[][];
  const columns = table.columns as string[];
  const items = figure.items as { label: string; value: number }[];
  if (!items.length || rows.length !== items.length) return;
  const labels = new Map(items.map(({ label }, i) => [label.trim(), i]));
  if (labels.size !== items.length || labels.has('')) return;
  const matches = columns.flatMap((_, col) => {
    const order = rows.map(row => typeof row[col] === 'string' ? labels.get(row[col].trim()) : undefined);
    if (order.includes(undefined) || new Set(order).size !== items.length) return [];
    return [{ col, order: order as number[] }];
  });
  if (matches.length !== 1) return;
  const { col, order } = matches[0];
  if (bound) return order;
  const unit = reportUnit(typeof figure.unit === 'string' ? figure.unit : undefined, false);
  const agrees = columns.some((heading, c) => {
    const name = heading.trim();
    if (c === col || /^(?:#|rank|ranking|no\.?|index|排名|名次|序号|序號)$/i.test(name)) return false;
    const suffix = /[(（\[]\s*([^()（）\[\]]+)\s*[)）\]]$/.exec(name)?.[1];
    const bare = /^(?:ns|[µμu]s|ms|s|sec|seconds?|milliseconds|min|ratio|pct|percent)$/i.test(name) ? name : undefined;
    const declared = reportUnit(suffix ?? (/[%％]$/.test(name) ? '%' : bare), false)?.replace('％', '%');
    if (unit && declared && unit !== declared && !(unit === 'ratio' && declared === '%')) return false;
    return rows.every((row, i) => {
      const raw = row[c];
      if (typeof raw !== 'number' && typeof raw !== 'string') return false;
      const text = String(raw).trim();
      const percent = /[%％]$/.test(text);
      const number = percent ? text.slice(0, -1).trim() : text;
      if (!number || (percent && unit !== '%' && unit !== 'ratio')) return false;
      const value = items[order[i]].value;
      if (unit === 'ratio' && (percent || declared === '%')) {
        const scaled = value * 100;
        return Number.isFinite(scaled) && Math.abs(Number(number) - scaled) <= Math.abs(scaled) * Number.EPSILON;
      }
      return Number(number) === value;
    });
  });
  return agrees ? order : undefined;
}

type BoundRows = {
  step: number;
  id: string;
  dataset: string;
  keys: string[];
  selected: Set<string>;
};

// Bindings address saved rows before sorting or filtering. Treat a damaged binding
// as unavailable, never as permission to infer identity from display text.
function boundRows(step: number, node: Json, binding: unknown, refs: FollowupRef[]): BoundRows | undefined {
  if (!isObject(binding)) return;
  const { tool, ref, row_keys: keys } = binding;
  const id = String(node.id);
  const table = node.component === 'Table';
  const rows = table ? node.rows : node.items;
  if (typeof tool !== 'string' || !tool.trim() || typeof ref !== 'string' || !ref.trim()
    || !Array.isArray(rows) || !Array.isArray(keys) || !keys.length || keys.length !== rows.length
    || !keys.every(k => typeof k === 'string' && k.trim()) || new Set(keys).size !== keys.length) return;
  const selected = new Set<string>();
  for (const origin of refs) {
    if (origin.component_id !== id || !origin.rows?.length) continue;
    if (table ? origin.kind !== 'table' : origin.kind !== 'component' || origin.field !== 'items') continue;
    if (origin.rows.every(i => Number.isInteger(i) && i >= 0 && i < keys.length)) {
      for (const i of origin.rows) selected.add(keys[i]);
    }
  }
  return { step, id, dataset: JSON.stringify([tool, ref]), keys, selected };
}

// Legacy panels have no stable row keys. Never infer a join across sections,
// cards or tabs, even if a second environment reports the exact same readings.
function readingGroups(nodes: Json[]) {
  const groups = new Map<string, string>();
  for (const node of nodes) {
    const id = String(node.id);
    const scope = ['Section', 'Card', 'Summary', 'Modal'].includes(String(node.component)) ? id : groups.get(id);
    if (Array.isArray(node.tabs)) {
      for (const tab of node.tabs) if (isObject(tab)) groups.set(String(tab.child), String(tab.child));
    }
    if (!scope) continue;
    if (Array.isArray(node.children)) for (const child of node.children) groups.set(String(child), scope);
    if (typeof node.child === 'string') groups.set(node.child, scope);
    if (typeof node.content === 'string') groups.set(node.content, scope);
  }
  return groups;
}

// Matching time alone is not enough when two dashboards share a data source
// but explicitly name different tenants, clusters, namespaces or environments.
function metricScope(snapshot: Snapshot) {
  const labels = new Map<string, Set<string>>();
  for (const { labels: series } of snapshot.items) {
    for (const name of ['tenant', 'cluster', 'namespace', 'environment', 'deployment_environment']) {
      if (!series[name]) continue;
      const values = labels.get(name) ?? new Set<string>();
      values.add(series[name]);
      labels.set(name, values);
    }
  }
  return labels;
}

function metricWindow(snapshot: Snapshot, ranges: Span[]) {
  return {
    source: snapshot.source, scope: metricScope(snapshot), ranges,
    times: new Set(sampleTimes(snapshot)),
    ticks: [...new Set(snapshot.items.flatMap(item => item.points.map(([at]) => at)))].sort((a, b) => a - b),
  };
}

function linkedFigures(panels: Panel[], selections: FollowupSelection[], messageId: number) {
  const result = new Map<string, Links>();
  const target = (step: number, id: string) => {
    const k = key(step, id);
    const links = result.get(k) ?? { rows: new Set<number>(), ranges: [] as Span[] };
    result.set(k, links);
    return links;
  };
  const refs = selections.map(s => s.ref).filter(ref => ref.message_id === messageId);
  if (!refs.length) return result;
  const bound: BoundRows[] = [];
  const metrics = new Map<string, ReturnType<typeof metricWindow>>();
  for (const { args, evidence, id: step, invalid } of panels) {
    if (invalid) continue;
    const local = refs.filter(ref => ref.step_id === step);
    const blocked = new Set([...(args.presentation?.ranking_conflicts ?? []), ...(args.presentation?.scope_conflicts ?? []),
      ...Object.keys(args.presentation?.failures ?? {})]);
    const bindings = args.presentation?.bindings ?? {};
    const groups = readingGroups(args.components);
    const tables = args.components.filter(c => c.component === 'Table' && !blocked.has(String(c.id)) && !Object.hasOwn(bindings, String(c.id)));
    const rankings = args.presentation?.service_rankings;
    const reserved = new Set(Object.values(rankings ?? {}).filter(isObject).map(entry => entry.table_id));
    for (const c of args.components) {
      const id = String(c.id);
      if (blocked.has(id)) continue;
      if (Object.hasOwn(bindings, id)) {
        const rows = boundRows(step, c, bindings[id], local);
        if (rows) bound.push(rows);
        continue;
      }
      const snapshot = evidence.get(id);
      if (snapshot && (c.component === 'Sparkline' || (c.component === 'Chart' && ['line', 'area', 'heatmap'].includes(String(c.kind))))) {
        metrics.set(key(step, id), metricWindow(snapshot, target(step, id).ranges));
      }
      if (!local.length || c.query || !Array.isArray(c.items) ||
        !(c.component === 'BarList' || (c.component === 'Chart' && ['bar', 'stacked_bar', 'pie', 'donut'].includes(String(c.kind))))) continue;
      const ranking = rankings && Object.hasOwn(rankings, id) ? rankings[id] : undefined;
      const matches = tables.flatMap(table => {
        if (ranking === undefined ? reserved.has(table.id) : !isObject(ranking) || ranking.table_id !== table.id) return [];
        if (ranking === undefined && groups.get(id) !== groups.get(String(table.id))) return [];
        const order = tableOrder(table, c, ranking !== undefined);
        return order ? [{ tableId: String(table.id), order }] : [];
      });
      if (matches.length !== 1) continue;
      const { tableId, order } = matches[0];
      for (const ref of local) {
        if (ref.kind === 'table' && ref.component_id === tableId) {
          for (const row of ref.rows ?? []) if (order[row] != null) target(step, id).rows.add(order[row]);
        } else if (ref.kind === 'component' && ref.component_id === id && ref.field === 'items') {
          const selected = new Set(ref.rows);
          order.forEach((item, row) => { if (selected.has(item)) target(step, tableId).rows.add(row); });
        }
      }
    }
  }
  for (const origin of bound) {
    if (!origin.selected.size) continue;
    for (const peer of bound) {
      if (peer === origin || peer.dataset !== origin.dataset) continue;
      peer.keys.forEach((row, index) => {
        if (origin.selected.has(row)) target(peer.step, peer.id).rows.add(index);
      });
    }
  }
  for (const { kind, step_id, component_id, from_ms, to_ms } of refs) {
    if (kind !== 'chart' || !step_id || !component_id || from_ms == null || to_ms == null) continue;
    const origin = metrics.get(key(step_id, component_id));
    if (!origin || !origin.times.has(from_ms) || !origin.times.has(to_ms)) continue;
    for (const peer of metrics.values()) {
      if (peer === origin || peer.source !== origin.source) continue;
      if ([...peer.scope].some(([k, values]) => {
        const other = origin.scope.get(k);
        return other && ![...values].some(v => other.has(v));
      })) continue;
      // A missing sample breaks a highlight. Never paint a continuous band across a known gap.
      const window = peer.ticks.filter(at => at >= from_ms && at <= to_ms);
      for (const [start, end] of selectedSpans(window, peer.times)) {
        if (!peer.ranges.some(([a, b]) => a === start && b === end)) peer.ranges.push([start, end]);
      }
    }
  }
  return result;
}

export function LinkedFigures({ panels, children }: { panels: Panel[]; children: ReactNode }) {
  const { messageId, selections } = useA2uiReply();
  const links = useMemo(() => messageId && selections?.length
    ? linkedFigures(panels, selections, messageId) : new Map<string, Links>(), [panels, selections, messageId]);
  return <LinkedContext.Provider value={links}>{children}</LinkedContext.Provider>;
}

export function useLinkedFigure(componentId: string) {
  const source = useSource(componentId);
  const links = useContext(LinkedContext);
  return (source && links.get(key(source.step_id, source.component_id))) ?? empty;
}

export function useLinkedRows(componentId: string): ReadonlySet<number> {
  return useLinkedFigure(componentId).rows;
}
