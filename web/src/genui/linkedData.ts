import { selectedSpans } from '../ui/chart/sampleRange';
import { isObject } from './format';

type Span = [number, number];
export type Links = { rows: Set<number>; ranges: Span[] };
export const emptyLinks: Links = { rows: new Set(), ranges: [] };
type RowFigure = {
  id: string;
  dataset: string;
  keys: string[];
  selected?: Set<string>;
  shared?: { dataset: string; keys: (string | undefined)[]; selected: Set<string> };
};
type TimeFigure = {
  id: string;
  dataset: string;
  ticks: number[];
  observed: Set<number>;
  selected?: Span[];
};
export type LinkFigure = RowFigure | TimeFigure;

const text = (value: unknown): value is string => typeof value === 'string' && !!value.trim();
const cluster = ['cluster', 'cluster_id', 'k8s_cluster_name', 'k8s_cluster_uid'];
const unique = ['service_instance_id', 'pod_uid', 'device_id', 'k8s_pod_uid', 'host_id'];
const object = ['service', 'service_name', 'instance', 'pod', 'node', 'job', 'host', 'app', 'workload'];

// Never compare individual dimensions independently: (east,prod) and (west,dev)
// have the same sets of labels as (east,dev) and (west,prod).
function identity(labels: unknown, acrossReplies: boolean) {
  if (!isObject(labels) || !Object.values(labels).every(v => typeof v === 'string')) return;
  const has = (name: string) => Object.hasOwn(labels, name) && text(labels[name]);
  const frozen = !acrossReplies && typeof labels.picus_identity === 'string' && /^[a-f0-9]{64}$/.test(labels.picus_identity);
  if (!frozen && !unique.some(has) && !(cluster.some(has) && (!acrossReplies || object.some(has)))) return;
  return JSON.stringify(Object.keys(labels).sort().map(key => [key, labels[key]]));
}

function globalRow(key: string) {
  try { return identity(JSON.parse(key), true); } catch { return; }
}

export function rowFigure(id: string, dataset: string, keys: string[], rows: number[]): RowFigure {
  const selected = rows.length && rows.every(row => Number.isInteger(row) && row >= 0 && row < keys.length)
    ? new Set(rows.map(index => keys[index])) : undefined;
  return { id, dataset, keys, selected };
}

/** ref belongs to one answer. Only a named source, exact time window and qualified
 * Prometheus series identify the same saved object in a different answer. */
export function boundFigure(scope: string, id: string, binding: unknown, count: number, rows: number[]) {
  if (!isObject(binding)) return;
  const { tool, ref, row_keys: keys, start, end, datasource_id: source } = binding;
  if (!text(tool) || !text(ref) || !count || !Array.isArray(keys) || keys.length !== count ||
    !keys.every(text) || new Set(keys).size !== count || (source !== undefined && !text(source))) return;
  const timed = start !== undefined || end !== undefined;
  if (timed && (typeof start !== 'number' || typeof end !== 'number' || !Number.isSafeInteger(start) ||
    !Number.isSafeInteger(end) || start < 0 || start > end)) return;
  const dataset = JSON.stringify(['bound', scope, tool, ref, source, start, end, tool === 'log_stats' ? binding.metric : undefined]);
  const figure = rowFigure(id, dataset, keys, rows);
  if (tool === 'query_promql' && timed && text(source) && /^[a-f0-9]{64}$/.test(source)) {
    const sharedKeys = keys.map(globalRow);
    const valid = sharedKeys.filter(text);
    if (valid.length && new Set(valid).size === valid.length) {
      figure.shared = {
        dataset: JSON.stringify([tool, source, start, end]),
        keys: sharedKeys,
        selected: figure.selected ? new Set(rows.map(i => sharedKeys[i]).filter(text)) : new Set(),
      };
    }
  }
  return figure;
}

type Series = { labels?: Record<string, string>; points: [number, number | null][] };

export function timeFigure(scope: string, id: string, source: string | undefined, series: Series[], periods: Span[]): TimeFigure | undefined {
  if (!text(source) || !series.length) return;
  const labels = series.map(item => identity(item.labels, false));
  if (!labels.every(text)) return;
  const dataset = JSON.stringify(['time', scope, source, labels.sort()]);
  const ticks = new Set<number>(), observed = new Set<number>();
  for (const item of series) {
    for (const [at, value] of item.points) {
      if (!Number.isSafeInteger(at)) return;
      ticks.add(at);
      if (Number.isFinite(value)) observed.add(at);
    }
  }
  const sorted = [...ticks].sort((a, b) => a - b);
  const spans = periods.flatMap(([a, b]) => a <= b && observed.has(a) && observed.has(b)
    ? selectedSpans(sorted.filter(t => a <= t && t <= b), observed) : []);
  return { id, dataset, ticks: sorted, observed, selected: spans.length ? spans : undefined };
}

export function projectLinks(peer: LinkFigure, origins: readonly LinkFigure[]): Links {
  const rows = new Set<number>(), ranges: Span[] = [];
  for (const origin of origins) {
    if (!origin.selected || origin.id === peer.id) continue;
    const same = peer.dataset === origin.dataset;
    if ('keys' in peer && 'keys' in origin) {
      if (!same && (!peer.shared || peer.shared.dataset !== origin.shared?.dataset)) continue;
      const keys = same ? peer.keys : peer.shared!.keys;
      const selected = same ? origin.selected : origin.shared!.selected;
      keys.forEach((key, index) => { if (key && selected.has(key)) rows.add(index); });
    } else if (same && 'ticks' in peer && 'ticks' in origin) {
      for (const [from, to] of origin.selected) {
        const window = peer.ticks.filter(t => from <= t && t <= to);
        for (const [a, b] of selectedSpans(window, peer.observed)) {
          if (!ranges.some(([x, y]) => a === x && b === y)) ranges.push([a, b]);
        }
      }
    }
  }
  return rows.size || ranges.length ? { rows, ranges } : emptyLinks;
}
