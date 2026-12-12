import type { UseQueryResult } from '@tanstack/react-query';
import { ApiError } from '../../lib/api';
import type { ComponentStatus } from '../../lib/session';
import type { ActiveIncident, HomeAssets, HomeIncidents } from './api';

type Reading<T> = Pick<UseQueryResult<T>, 'data' | 'error'>;
const probes = ['Alertmanager', 'Prometheus', 'Loki', 'Tempo'] as const;

/** A webhook accepts pushes independently of Picus being able to probe Alertmanager.
 * Neither signal proves end-to-end delivery. A zero only describes the records in Picus. */
export function situation(
  incidents: Reading<HomeIncidents>,
  components: Reading<ComponentStatus[]>,
  ingest: Reading<{ configured: boolean }>,
  assets?: Reading<HomeAssets>,
) {
  const denied = incidents.error instanceof ApiError && incidents.error.status === 403;
  const active = !denied && incidents.data?.state === 'ok' ? incidents.data : undefined;
  const stale = !!active && !!(active.stale || incidents.error);
  const alerts = active && (active.active_alert_total ?? active.firing_alerts);
  const known = !!(active?.total || alerts || active?.items?.length || active?.unmerged_alerts?.length);
  const sources = components.error ? undefined : components.data;
  const webhook = ingest.error ? undefined : ingest.data?.configured;
  const statuses = new Map(sources?.map(item => [item.name, item.status]));
  const missing = probes.filter(name => statuses.get(name) === 'not_configured');
  const down = sources?.filter(item => item.status === 'down').map(item => item.name) ?? [];
  const pending = (!components.data && !components.error) || (!ingest.data && !ingest.error);
  const unknown = !pending && (webhook === undefined || probes.some(name => !statuses.has(name)));
  const disconnected = webhook === false || missing.includes('Alertmanager');
  const assetGap = !!assets?.error || !!assets?.data?.items.some(item => item.partial || item.stale || item.state === 'error');
  const affected = assets?.error ? [] : assets?.data?.items.filter(item => item.state === 'ok' && !item.stale && item.bad + item.warn > 0) ?? [];
  const limited = unknown || disconnected || down.length > 0 || missing.length > 0 || active?.findings_state === 'error';
  const state = denied ? 'denied'
    : !active ? (incidents.error || incidents.data ? 'failed' : 'loading')
    : stale ? 'stale'
    : known ? 'active'
    : disconnected ? 'disconnected'
    : pending ? 'loading'
    : limited || assetGap ? 'partial'
    : 'empty';
  return { state, active, alerts, stale, known, missing, down, webhook, unknown, pending, limited, assetGap, affected } as const;
}

export type Situation = ReturnType<typeof situation>;

export function byPriority(a: ActiveIncident, b: ActiveIncident) {
  return a.severity.localeCompare(b.severity)
    || Number(!!a.assignee) - Number(!!b.assignee)
    || Date.parse(b.started_at) - Date.parse(a.started_at)
    || b.id - a.id;
}
