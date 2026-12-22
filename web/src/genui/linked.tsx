import { createContext, useContext, useMemo, type ReactNode } from 'react';
import { useA2uiReply } from './context';
import type { FollowupRef, FollowupSelection } from './followup';
import { isObject, reportUnit, type Json } from './format';
import { boundFigure, rowFigure, timeFigure, type LinkFigure } from './linkedData';
import { LinkedReply, useLinkedProjection } from './linkedSession';
import type { Panel } from './panels';
import { useSource } from './source';

const LinkedContext = createContext<{ figures: Map<string, LinkFigure>; local: LinkFigure[] }>({ figures: new Map(), local: [] });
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

function rowRefs(refs: FollowupRef[], id: string, table: boolean) {
  return refs.flatMap(ref => ref.component_id === id &&
    (table ? ref.kind === 'table' : ref.kind === 'component' && ref.field === 'items') ? ref.rows ?? [] : []);
}

// Preserve old one-panel comparisons only when the entire reading is unambiguous.
// A scope or object-id column cannot be recovered from the old chart's display label.
function legacyFigures(panel: Panel, scope: string, local: FollowupRef[], blocked: Set<string>, figures: Map<string, LinkFigure>) {
  const { args, id: step } = panel;
  const bindings = args.presentation?.bindings ?? {};
  const groups = readingGroups(args.components);
  const available = args.components.filter(c => !blocked.has(String(c.id)) && !Object.hasOwn(bindings, String(c.id)));
  const tables = available.filter(c => c.component === 'Table' && Array.isArray(c.columns) &&
    !c.columns.some(name => /cluster|tenant|namespace|environment|\benv\b|\bid\b|_id$|集群|叢集|環境|环境|租户|租戶|命名空間|命名空间/i.test(name)));
  const rankings = args.presentation?.service_rankings;
  const reserved = new Set(Object.values(rankings ?? {}).filter(isObject).map(entry => entry.table_id));
  for (const c of available) {
    const id = String(c.id);
    if (c.query || !Array.isArray(c.items) ||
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
    const dataset = JSON.stringify(['local', scope, step, tableId]);
    const keys = order.map((_, index) => String(index));
    const inverse: string[] = [];
    order.forEach((item, row) => { inverse[item] = keys[row]; });
    for (const [node, ids] of [[tableId, keys], [id, inverse]] as const) {
      const address = key(step, node);
      figures.set(address, rowFigure(scope + ':' + address, dataset, ids, rowRefs(local, node, node === tableId)));
    }
  }
}

function linkedFigures(panels: Panel[], selections: FollowupSelection[] | undefined, messageId?: number) {
  const figures = new Map<string, LinkFigure>();
  if (!messageId) return { figures, local: [] };
  const scope = 'message:' + messageId;
  const refs = (selections ?? []).map(s => s.ref).filter(ref => ref.message_id === messageId);
  for (const panel of panels) {
    const { args, evidence, id: step, invalid } = panel;
    if (invalid) continue;
    const local = refs.filter(ref => ref.step_id === step);
    const blocked = new Set([...(args.presentation?.ranking_conflicts ?? []), ...(args.presentation?.scope_conflicts ?? []),
      ...Object.keys(args.presentation?.failures ?? {})]);
    const bindings = args.presentation?.bindings ?? {};
    if (local.length) legacyFigures(panel, scope, local, blocked, figures);
    for (const c of args.components) {
      const id = String(c.id);
      if (blocked.has(id)) continue;
      const address = key(step, id);
      const token = scope + ':' + address;
      if (Object.hasOwn(bindings, id)) {
        const table = c.component === 'Table';
        const rows = table ? c.rows : c.items;
        if (!Array.isArray(rows)) continue;
        const bound = boundFigure(scope, token, bindings[id], rows.length, rowRefs(local, id, table));
        if (bound) figures.set(address, bound);
        continue;
      }
      const snapshot = evidence.get(id);
      if (!snapshot || !(c.component === 'Sparkline' ||
        (c.component === 'Chart' && ['line', 'area', 'heatmap'].includes(String(c.kind))))) continue;
      const periods = local.flatMap(ref => ref.kind === 'chart' && ref.component_id === id &&
        ref.from_ms != null && ref.to_ms != null ? [[ref.from_ms, ref.to_ms] as [number, number]] : []);
      const figure = timeFigure(scope, token, snapshot.source, snapshot.items, periods);
      if (figure) figures.set(address, figure);
    }
  }
  return { figures, local: [...figures.values()].filter(figure => figure.selected) };
}

export function LinkedFigures({ panels, children }: { panels: Panel[]; children: ReactNode }) {
  const { messageId, selections } = useA2uiReply();
  const value = useMemo(() => linkedFigures(panels, selections, messageId), [panels, selections, messageId]);
  return (
    <LinkedReply messageId={messageId}>
      <LinkedContext.Provider value={value}>{children}</LinkedContext.Provider>
    </LinkedReply>
  );
}

export function useLinkedFigure(componentId: string) {
  const source = useSource(componentId);
  const { figures, local } = useContext(LinkedContext);
  return useLinkedProjection(source && figures.get(key(source.step_id, source.component_id)), local);
}

export function useLinkedRows(componentId: string): ReadonlySet<number> {
  return useLinkedFigure(componentId).rows;
}
