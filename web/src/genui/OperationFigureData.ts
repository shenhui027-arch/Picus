import type { HTMLAttributes, RefAttributes } from 'react';
import { formatClock, formatNumber, formatPercent } from '../lib/format';
import { isObject, reportUnit, type Json } from './format';
import { timelineOrder } from './timelineOrder';

export const operationKinds = ['trace', 'logs', 'resources', 'dependencies', 'timeline', 'distribution',
  'comparison', 'evidence', 'forecast', 'matrix', 'flame', 'change'] as const;

export interface Operation {
  kind: typeof operationKinds[number];
  tool: string;
  ref: string;
  captured_at: string;
  items: Json[];
  partial?: boolean;
  unit?: string;
  trace_id?: string;
}

export type Target = HTMLAttributes<HTMLDivElement> & RefAttributes<HTMLDivElement>;
export interface Rows {
  op: Operation;
  order: number[];
  row: (index: number) => Target | undefined;
  timezone?: string;
}

export const scalar = (value: unknown) => typeof value === 'string' || typeof value === 'number' ? String(value) : '';
export const numeric = (value: unknown): value is number => typeof value === 'number' && Number.isFinite(value);
export const join = (...values: unknown[]) => values.map(scalar).filter(Boolean).join(' · ');

export function readOperation(value: unknown): Operation | undefined {
  if (!isObject(value) || !operationKinds.some(k => k === value.kind) || typeof value.tool !== 'string' || !value.tool
    || typeof value.ref !== 'string' || !value.ref || typeof value.captured_at !== 'string' || !Number.isFinite(Date.parse(value.captured_at))
    || !Array.isArray(value.items) || !value.items.length || value.items.length > 100 || !value.items.every(isObject)
    || value.trace_id != null && typeof value.trace_id !== 'string' || value.unit != null && typeof value.unit !== 'string'
    || value.partial != null && typeof value.partial !== 'boolean') return;
  return value as unknown as Operation;
}

export function nameOf(r: Json, index: number) {
  if (isObject(r.labels) && Object.keys(r.labels).length) {
    return Object.entries(r.labels).map(([k, v]) => k + '=' + scalar(v)).join(' · ');
  }
  return join(r.service_label ?? r.service ?? r.name ?? r.title ?? r.object ?? r.component ?? r.skill_name ?? r.object_key,
    r.operation ?? r.metric) || scalar(r.id) || '#' + (index + 1);
}

export const scope = (r: Json) => join(r.namespace, r.environment ?? r.deployment_environment);
export const eventTime = (r: Json) => r.down_at ?? r.started_at ?? r.created_at ?? r.at ?? r.time;
export const stateOf = (r: Json) => scalar(r.level ?? r.status ?? r.state ?? r.outcome);
export const tone = (state: string) => /^(error|failed|down|disconnected|critical|fatal|panic)$/i.test(state)
  ? 'text-bad-text' : /^(warn|warning|degraded)$/i.test(state) ? 'text-warn' : 'text-muted';

export function clock(value: unknown, timezone?: string) {
  if (numeric(value)) return formatClock(value, timezone, true);
  return typeof value === 'string' && Number.isFinite(Date.parse(value)) ? formatClock(value, timezone, true) : scalar(value);
}

export function unitOf(op: Operation, r: Json) {
  const unit = scalar(r.unit) || op.unit;
  if (unit) return reportUnit(unit, false) ?? '';
  // Old APM snapshots predate per-row units. These three metrics have a fixed transport scale.
  if (op.tool === 'query_apm') {
    if (r.metric === 'error_rate') return 'ratio';
    if (r.metric === 'p95_ms') return 'ms';
    if (r.metric === 'rps') return 'req/s';
  }
  return '';
}

export function reading(n: unknown, unit = '', signed = false) {
  if (!numeric(n)) return '—';
  const prefix = signed && n > 0 ? '+' : '';
  if (unit === 'ratio' || unit === '%') return prefix + formatPercent(n, unit === 'ratio' ? 'ratio' : 'percent');
  return prefix + formatNumber(n, { maximumSignificantDigits: 8 }) + (unit ? ' ' + unit : '');
}

export function domain(values: unknown[], zero = false) {
  const numbers = values.filter(numeric);
  if (zero || !numbers.length) numbers.push(0);
  const min = Math.min(...numbers), max = Math.max(...numbers);
  const position = (n: number) => max === min ? 50 : (n - min) / (max - min) * 100;
  return { min, max, position, left: (n: number) => position(n) + '%' };
}

/** Keep original evidence indices when sorting or narrowing the display. */
export function operationOrder(op: Operation, filter = '') {
  const { items, kind } = op;
  const order = items.map((_, i) => i);
  if (kind === 'timeline' || kind === 'change') return timelineOrder(items.map(r => ({ time: eventTime(r) })));
  if (kind === 'flame') {
    const self = (i: number) => numeric(items[i].self) ? items[i].self : -Infinity;
    return order.sort((a, b) => self(b) - self(a));
  }
  if (kind === 'logs' && filter.trim()) {
    const term = filter.trim().toLowerCase();
    return order.filter(i => {
      const r = items[i];
      return join(r.time, r.service, r.level, r.line, r.trace_id).toLowerCase().includes(term);
    });
  }
  return order;
}
