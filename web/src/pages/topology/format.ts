import { i18n } from '../../i18n';
import { errorText } from '../../lib/api';
import { formatDateTime, formatNumber } from '../../lib/format';
import type { Coded, EdgeSource, Impact, NodeKind, Relation, RunError, SummaryItem, TopoNode } from './api';
import { catalogEntry } from './catalog';

/**
 * Words and numbers for what the topology API sends as codes. These run during render inside
 * components that called useTranslation('topology'), so the namespace is loaded and they re-run
 * when the language changes.
 */
const ns = 'topology';
type Params = Record<string, unknown>;

export function tt(key: string, params?: Params): string {
  return i18n.t(key, { ns, ...params });
}

/** The words for a code from the server (`reason.error_rate`, `subtype.mysql`); an unknown code is shown as is. */
export function codeText(group: string, code: string, params?: Params): string {
  return i18n.t(`${group}.${code}`, { ns, defaultValue: code, ...params });
}

/** A 0–1 ratio as a percentage, with more precision for small values. */
function formatRatio(ratio: number): string {
  return formatNumber(ratio, { style: 'percent', maximumFractionDigits: ratio < 0.1 ? 2 : 1 });
}

/** Seconds as "380 ms" below one second, "2.4 s" above. */
function formatSeconds(seconds: number): string {
  return seconds < 1
    ? tt('unit.milliseconds', { value: formatNumber(seconds * 1000, { maximumFractionDigits: 0 }) })
    : tt('unit.seconds', { value: formatNumber(seconds, { maximumFractionDigits: 2 }) });
}

export function formatCompactRps(rps: number): string {
  if (rps >= 1000) return `${(rps / 1000).toFixed(1)}k/s`;
  if (rps >= 10) return `${Math.round(rps)}/s`;
  return `${rps.toFixed(1)}/s`;
}

export function formatCompactMs(ms: number): string {
  if (ms >= 1000) return `${(ms / 1000).toFixed(1)}s`;
  if (ms >= 10) return `${Math.round(ms)}ms`;
  return `${ms.toFixed(1)}ms`;
}

/** An exact moment in the site's time zone (the browser's until the server has said which), for hover titles. */
export function siteTime(iso: string, timezone: string | undefined): string {
  return formatDateTime(iso, timezone ?? Intl.DateTimeFormat().resolvedOptions().timeZone);
}

const relativeFormats = new Map<string, Intl.RelativeTimeFormat>();

/** "3 minutes ago" in the current language, measured against the server clock `now`. */
export function formatAge(iso: string, now: string): string {
  let format = relativeFormats.get(i18n.language);
  if (!format) {
    format = new Intl.RelativeTimeFormat(i18n.language, { numeric: 'always', style: 'short' });
    relativeFormats.set(i18n.language, format);
  }
  const seconds = Math.max(0, Math.floor((Date.parse(now) - Date.parse(iso)) / 1000));
  if (seconds < 60) return format.format(-seconds, 'second');
  if (seconds < 3600) return format.format(-Math.floor(seconds / 60), 'minute');
  if (seconds < 86_400) return format.format(-Math.floor(seconds / 3600), 'hour');
  return format.format(-Math.floor(seconds / 86_400), 'day');
}

const asNumber = (value: unknown) => (typeof value === 'number' ? value : Number(value));
const asText = (value: unknown) => (value === undefined || value === null ? '' : String(value));
const asList = (value: unknown) => (Array.isArray(value) ? value.map(asText) : []).join(tt('list.separator'));
const withDetail = (words: string, detail: unknown) => (detail ? `${words}${tt('list.clauses')}${asText(detail)}` : words);

/** The words for a status reason; the numbers are formatted here, not by the server. */
export function reasonText(reason: Coded): string {
  const params = reason.params ?? {};
  switch (reason.code) {
    case 'error_rate':
    case 'call_failures':
      return tt(`reason.${reason.code}`, { value: formatRatio(asNumber(params.value)) });
    case 'latency_p99':
      return tt('reason.latency_p99', { value: formatSeconds(asNumber(params.seconds)) });
    case 'downstream_down':
      return tt('reason.downstream_down', { names: asList(params.names) });
    case 'high_usage': {
      const metrics = Array.isArray(params.metrics) ? (params.metrics as { name: string; percent: number }[]) : [];
      const items = metrics.map(metric => tt('usage.item', { name: codeText('usage', metric.name), percent: formatNumber(metric.percent / 100, { style: 'percent' }) }));
      return tt('reason.high_usage', { metrics: items.join(tt('list.separator')) });
    }
    case 'source_unavailable':
      return tt('reason.source_unavailable', { source: codeText('statusSource', asText(params.source)) });
    case 'container_state':
      return codeText('containerState', asText(params.state));
    default:
      return codeText('reason', reason.code, params);
  }
}

/**
 * A node's type in words: its subtype when it has one, otherwise its kind. A component's role
 * (`starrocks_fe`, `doris_be`) reads as its family when the role itself has no words of its own:
 * the name already says the role. A component the console has no words for reads as the catalog says.
 */
export function typeName(kind: NodeKind, subtype: string): string {
  if (!subtype) return codeText('kind', kind);
  if (i18n.exists(`subtype.${subtype}`, { ns })) return codeText('subtype', subtype);
  // The server's catalog knows every component, including those added on site; a role reads as its family.
  const entry = catalogEntry(subtype);
  if (entry) {
    const family = entry.family.family;
    return i18n.exists(`subtype.${family}`, { ns }) ? codeText('subtype', family) : entry.family.display;
  }
  // Until the catalog arrives: a role subtype is `<family>_<role>`.
  const family = subtype.split('_')[0];
  return codeText('subtype', i18n.exists(`subtype.${family}`, { ns }) ? family : subtype);
}

/** The second line of a node: its type (and port, when its name no longer shows it), and why it has its status when there is a reason. */
export function subtitleOf(node: TopoNode, port?: string): string {
  const kindName = port ? `${typeName(node.kind, node.subtype)} · ${port}` : typeName(node.kind, node.subtype);
  const type = node.namespace ? tt('node.namespaced', { type: kindName, namespace: node.namespace }) : kindName;
  const reasons = [node.reason ? reasonText(node.reason) : node.status === 'offline' ? tt('status.offline') : '', ...(node.hints ?? []).map(reasonText)];
  const reason = reasons.filter(Boolean).join(tt('list.clauses'));
  return reason ? tt('node.subtitle', { type, reason }) : type;
}

/** A summary value with its unit; null (could not be read) is a dash. */
export function summaryValue(item: SummaryItem): string {
  if (item.value === null) return tt('list.dash');
  switch (item.unit) {
    case 'per_second': return tt('unit.per_second', { value: formatNumber(item.value, { maximumFractionDigits: item.value < 0.1 ? 2 : 1 }) });
    case 'ratio': return formatRatio(item.value);
    case 'seconds': return formatSeconds(item.value);
    case 'percent': return formatNumber(item.value / 100, { style: 'percent' });
    default: return formatNumber(item.value, { maximumFractionDigits: 0 });
  }
}

/** A relation as seen from the node it is listed under. */
export function relationLabel(relation: Relation, direction: 'out' | 'in'): string {
  return codeText('relation', `${relation}_${direction}`);
}

/** Where a relation came from, e.g. "Traces, 3 min ago", "LLDP neighbors of sw-access-11", "Added by hand". */
export function describeSource(source: EdgeSource, now: string): string {
  if (source.source === 'manual') return tt('source.manual');
  // The links between instances are drawn from every Edge's report together.
  const specific = source.reporter === 'links' ? `${source.source}_links` : `${source.source}_${source.via}`;
  const what = i18n.exists(`source.${specific}`, { ns }) ? tt(`source.${specific}`, { reporter: source.reporter }) : codeText('source', source.source, { reporter: source.reporter });
  const age = source.last_seen_at ? formatAge(source.last_seen_at, now) : '';
  if (source.stale) return tt('source.stale', { what, age: age || tt('source.unknownTime') });
  return age ? tt('source.seen', { what, age }) : what;
}

const impactKinds: NodeKind[] = ['service', 'process', 'workload', 'application', 'middleware', 'external', 'host', 'container', 'network_device', 'interface'];

/** "If it goes down: 3 services, 2 applications", leaving out kinds with none. */
export function impactSentence(impact: Impact): string {
  if (impact.counts.total === 0) return tt('panel.impactNone');
  const parts = impactKinds.flatMap(kind => {
    const count = impact.counts[kind] ?? 0;
    return count > 0 ? [tt(`impactCount.${kind}`, { count })] : [];
  });
  return tt('panel.impactSentence', { parts: parts.length ? parts.join(tt('list.separator')) : tt('impactCount.nodes', { count: impact.counts.total }) });
}

/** A discovery source's display name. */
export function sourceName(source: string): string {
  const key = { traces: 'sourceTraces', devices: 'sourceDevices', edge: 'sourceEdge', snmp: 'sourceSnmp', kube: 'sourceKube', metrics: 'sourceMetrics' }[source];
  return key ? tt(`discovery.${key}`) : source;
}

/** Translates a nested upstream error when it carries `error_code`, falling back to its raw text. */
function codedDetail(params: Params | null | undefined, fallback: unknown): string {
  const text = asText(fallback);
  if (typeof params?.error_code !== 'string') return text;
  return errorText(params.error_code, (params.error_params as Params | null | undefined) ?? params, text);
}

/** The detail line of a graph warning, translated when the server sent an error code. */
export function warningDetail(warning: Coded): string | undefined {
  const text = codedDetail(warning.params, warning.params?.detail);
  return text || undefined;
}

/** Why a run failed; the cluster's own reason, or the raw upstream text, follows when there is one. */
export function runErrorText(error: RunError): string {
  const words = codeText('runError', error.code);
  const params = error.params ?? {};
  if (!params.reason) return withDetail(words, codedDetail(params, error.detail));
  return words + tt('list.clauses') + withDetail(codeText('kubeReason', asText(params.reason), params), codedDetail(params, params.detail));
}

/** A note a source left on its run (a missing table, a truncated list, ...). */
export function noteText(note: Coded): string {
  const params = note.params ?? {};
  const word = (group: string, key: string) => codeText(group, asText(params[key]));
  switch (note.code) {
    case 'section_missing':
      return withDetail(tt('note.section_missing', { section: word('section', 'section'), reason: word('missing', 'reason') }), params.detail);
    case 'section_incomplete':
      return withDetail(tt('note.section_incomplete', { section: word('section', 'section'), reason: word('incomplete', 'reason') }), params.detail);
    case 'section_truncated':
      return tt('note.section_truncated', { ...params, section: word('section', 'section') });
    case 'neighbor_unidentified':
      return tt(params.device ? 'note.neighbor_unidentified_device' : 'note.neighbor_unidentified', { ...params, protocol: asText(params.protocol).toUpperCase() });
    case 'table_missing':
      return withDetail(tt('note.table_missing', { device: params.device, table: word('table', 'table') }), params.detail);
    case 'table_truncated':
      return tt('note.table_truncated', { device: params.device, table: word('table', 'table') });
    case 'walk_failed':
      return withDetail(tt('note.walk_failed', { address: params.address }), params.detail);
    case 'walk_skipped':
      return tt('note.walk_skipped', { address: params.address, reason: word('skipReason', 'reason') });
    case 'targets_invalid':
      return tt('note.targets_invalid', { targets: asList(params.targets) });
    case 'identity_conflict':
      return tt('note.identity_conflict', { ...params, alias_type: word('aliasType', 'alias_type') });
    case 'probe_summary':
      return tt('note.probe_summary', { ...params, count: asNumber(params.probed) });
    default:
      return codeText('note', note.code, params);
  }
}

/** Names joined as the language joins a list ("Edge and Traces", "Edge和调用链"). */
export function listText(items: string[]): string {
  return new Intl.ListFormat(i18n.language, { style: 'short', type: 'conjunction' }).format(items);
}
