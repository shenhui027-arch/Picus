import type { Coded, EdgeSource, Impact, NodeKind, Relation, SummaryItem, TopoNode } from './api';
import { codeText, t } from './text';

const numberFormats = new Map<number, Intl.NumberFormat>();

/** A number in the page's locale with at most `digits` decimals. */
export function formatNumber(value: number, digits = 1): string {
  let format = numberFormats.get(digits);
  if (!format) {
    format = new Intl.NumberFormat(t('locale'), { maximumFractionDigits: digits });
    numberFormats.set(digits, format);
  }
  return format.format(value);
}

/** A 0–1 ratio as a percentage. */
export function formatRatio(ratio: number): string {
  return t('unit.percent', { value: formatNumber(ratio * 100, ratio < 0.1 ? 2 : 1) });
}

/** Seconds as "380 ms" below one second, "2.4 s" above. */
export function formatSeconds(seconds: number): string {
  return seconds < 1 ? t('unit.milliseconds', { value: formatNumber(seconds * 1000, 0) }) : t('unit.seconds', { value: formatNumber(seconds, 2) });
}

/** "3 分钟前" style age of `iso`, measured against the server clock `now`. */
export function formatAge(iso: string, now: string): string {
  const seconds = Math.max(0, Math.floor((Date.parse(now) - Date.parse(iso)) / 1000));
  if (seconds < 60) return t('age.seconds', { count: seconds });
  if (seconds < 3600) return t('age.minutes', { count: Math.floor(seconds / 60) });
  if (seconds < 86_400) return t('age.hours', { count: Math.floor(seconds / 3600) });
  return t('age.days', { count: Math.floor(seconds / 86_400) });
}

const asNumber = (value: unknown) => (typeof value === 'number' ? value : Number(value));
const asText = (value: unknown) => (value === undefined || value === null ? '' : String(value));

/** The words for a status reason; the numbers are formatted here, not by the server. */
export function reasonText(reason: Coded): string {
  const params = reason.params ?? {};
  switch (reason.code) {
    case 'error_rate':
    case 'call_failures':
      return t(`reason.${reason.code}`, { value: formatRatio(asNumber(params.value)) });
    case 'latency_p99':
      return t('reason.latency_p99', { value: formatSeconds(asNumber(params.seconds)) });
    case 'downstream_down':
      return t('reason.downstream_down', { names: (Array.isArray(params.names) ? params.names : []).join(t('list.separator')) });
    case 'high_usage': {
      const metrics = Array.isArray(params.metrics) ? (params.metrics as { name: string; percent: number }[]) : [];
      const items = metrics.map(metric => t('usage.item', { name: codeText('usage', metric.name), percent: t('unit.percent', { value: formatNumber(metric.percent, 0) }) }));
      return t('reason.high_usage', { metrics: items.join(t('list.separator')) });
    }
    case 'members_unhealthy':
      return t('reason.members_unhealthy', { count: asNumber(params.count), total: asNumber(params.total) });
    case 'snmp_failed':
      return t('reason.snmp_failed', { detail: asText(params.detail) });
    case 'source_unavailable':
      return t('reason.source_unavailable', { source: codeText('statusSource', asText(params.source)) });
    default:
      return codeText('reason', reason.code);
  }
}

/** The display name of a node's type: its subtype when it has one, otherwise its kind. */
export function typeName(kind: NodeKind, subtype: string): string {
  return subtype ? codeText('subtype', subtype) : codeText('kind', kind);
}

/** The second line of a node: its type, and why it has its status when there is a reason. */
export function subtitleOf(node: TopoNode): string {
  const type = typeName(node.kind, node.subtype);
  const reason = node.reason ? reasonText(node.reason) : node.status === 'offline' ? t('status.offline') : '';
  return reason ? t('node.subtitle', { type, reason }) : type;
}

export function summaryLabel(item: SummaryItem): string {
  return codeText('summary', item.key);
}

/** A summary value with its unit; null (could not be read) is a dash. */
export function summaryValue(item: SummaryItem): string {
  if (item.value === null) return t('list.dash');
  switch (item.unit) {
    case 'per_second': return t('unit.per_second', { value: formatNumber(item.value, item.value < 0.1 ? 2 : 1) });
    case 'ratio': return formatRatio(item.value);
    case 'seconds': return formatSeconds(item.value);
    case 'percent': return t('unit.percent', { value: formatNumber(item.value, 0) });
    default: return formatNumber(item.value, 0);
  }
}

/** A relation as seen from the node it is listed under. */
export function relationLabel(relation: Relation, direction: 'out' | 'in'): string {
  return codeText('relation', `${relation}_${direction}`);
}

/** Where a relation came from, e.g. 「调用链，3 分钟前」「sw-access-11 的 LLDP 邻居表」「手工录入」. */
export function describeSource(source: EdgeSource, now: string): string {
  if (source.source === 'manual') return t('source.manual');
  const who = source.reporter ? t('source.reporterPrefix', { reporter: source.reporter }) : '';
  let what: string;
  if (source.source === 'traces' || source.source === 'devices') what = t(`source.${source.source}`);
  else if (source.source === 'edge') {
    const edge = source.reporter ? t('source.edgeBy', { reporter: source.reporter }) : t('source.edge');
    what = ['listen', 'tcp', 'lldp'].includes(source.via) ? t(`source.edge_${source.via}`, { who: edge }) : edge;
  } else if (source.source === 'snmp') what = t(['lldp', 'cdp', 'fdb'].includes(source.via) ? `source.snmp_${source.via}` : 'source.snmp', { who });
  else what = `${who}${source.source}`;
  const age = source.last_seen_at ? formatAge(source.last_seen_at, now) : '';
  if (source.stale) return t('source.stale', { what, age: age || t('source.unknownTime') });
  return age ? t('source.seen', { what, age }) : what;
}

const impactKinds: NodeKind[] = ['service', 'application', 'middleware', 'external', 'host', 'container', 'network_device', 'interface'];

/** 「它不可用时，会影响 3 个服务、2 个应用」, leaving out kinds with none. */
export function impactSentence(impact: Impact): string {
  if (impact.counts.total === 0) return t('panel.impactNone');
  const parts = impactKinds.flatMap(kind => {
    const count = impact.counts[kind] ?? 0;
    return count > 0 ? [t(`impactCount.${kind}`, { count })] : [];
  });
  return t('panel.impactSentence', { parts: parts.length ? parts.join(t('list.separator')) : t('panel.impactNodes', { count: impact.counts.total }) });
}

/** A discovery source's display name. */
export function sourceName(source: string): string {
  const key = { traces: 'sourceTraces', devices: 'sourceDevices', edge: 'sourceEdge', snmp: 'sourceSnmp' }[source];
  return key ? t(`discovery.${key}`) : source;
}

/** Why a run failed; the raw upstream text follows when there is one. */
export function runErrorText(error: { code: string; detail: string }): string {
  const words = codeText('runError', error.code);
  return error.detail ? `${words}${t('list.clauses')}${error.detail}` : words;
}

/** A note a source left on its run (a missing table, a truncated list, ...). */
export function noteText(note: Coded): string {
  const params = note.params ?? {};
  const text = (group: string, key: string) => codeText(group, asText(params[key]));
  switch (note.code) {
    case 'section_missing': {
      const words = t('note.section_missing', { section: text('section', 'section'), reason: text('missing', 'reason') });
      return params.detail ? `${words}${t('list.clauses')}${asText(params.detail)}` : words;
    }
    case 'section_truncated':
      return t('note.section_truncated', { section: text('section', 'section'), dropped: asNumber(params.dropped) });
    case 'public_peers_skipped':
      return t('note.public_peers_skipped', { count: asNumber(params.count) });
    case 'neighbor_unidentified':
      return t(params.device ? 'note.neighbor_unidentified_device' : 'note.neighbor_unidentified', { device: asText(params.device), count: asNumber(params.count), protocol: asText(params.protocol).toUpperCase() });
    case 'table_missing': {
      const words = t('note.table_missing', { device: asText(params.device), table: text('table', 'table') });
      return params.detail ? `${words}${t('list.clauses')}${asText(params.detail)}` : words;
    }
    case 'fdb_truncated':
      return t('note.fdb_truncated', { device: asText(params.device), limit: asNumber(params.limit) });
    case 'probe_summary':
      return t('note.probe_summary', { probed: asNumber(params.probed), responders: asNumber(params.responders) });
    case 'walk_failed': {
      const words = t('note.walk_failed', { address: asText(params.address) });
      return params.detail ? `${words}${t('list.clauses')}${asText(params.detail)}` : words;
    }
    case 'probe_truncated':
      return t('note.probe_truncated', { limit: asNumber(params.limit) });
    case 'targets_invalid':
      return t('note.targets_invalid', { targets: (Array.isArray(params.targets) ? params.targets : []).join(t('list.separator')) });
    default:
      return codeText('note', note.code);
  }
}
