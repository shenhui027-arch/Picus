import { useQuery, type QueryClient } from '@tanstack/react-query';
import { api } from '../lib/api';
import type { IncidentTitle } from '../pages/incidents/api';

export type NavCountState = 'ok' | 'absent' | 'error';

export interface NavCountValues {
  total?: number;
  affected?: number;
  down?: number;
  components?: number;
  hosts?: number;
  middleware?: number;
  high_risk?: number;
  documents?: number;
  repositories?: number;
}

export interface NavCountEntry {
  state: NavCountState;
  counts?: NavCountValues;
  /** The middleware graph and the host register have separate database clocks. */
  now?: string;
  hosts_now?: string;
}

export interface NavCountsResponse {
  items: Record<string, NavCountEntry>;
}

export const navCountsKey = ['nav', 'counts'] as const;

type Reading = { now: string; total: number; received: number };
type AssetReadings = Partial<Record<'hosts' | 'middleware', Reading>>;
const readingsKey = ['nav', 'asset-readings'] as const;

function recordReading(client: QueryClient, kind: keyof AssetReadings, now: string, total?: number) {
  if (total == null || !Number.isFinite(Date.parse(now))) return;
  client.setQueryData<AssetReadings>(readingsKey, previous => {
    const last = previous?.[kind];
    if (last && Date.parse(last.now) >= Date.parse(now)) return previous;
    return { ...previous, [kind]: { now, total, received: Date.now() } };
  });
}

export function recordHostSnapshot(client: QueryClient, list: { now: string; total: number }) {
  recordReading(client, 'hosts', list.now, list.total);
}

export function recordMiddlewareSnapshot(client: QueryClient, graph: { now: string; middleware_total?: number }) {
  recordReading(client, 'middleware', graph.now, graph.middleware_total);
}

/** Preserve independently refreshed totals when a slower navigation response arrives last. */
function currentDevices(entry: NavCountEntry, readings: AssetReadings, received: number): NavCountEntry {
  if (entry.state !== 'ok' || !entry.counts) return entry;
  // Older servers did not timestamp navigation. Only override them until the next poll.
  const newer = (reading: Reading | undefined, now?: string) =>
    reading && (now ? Date.parse(reading.now) > Date.parse(now) : reading.received > received) ? reading : undefined;
  const hostList = newer(readings.hosts, entry.hosts_now);
  const graph = newer(readings.middleware, entry.now);
  if (!hostList && !graph) return entry;
  const hosts = hostList?.total ?? entry.counts.hosts;
  const middleware = graph?.total ?? entry.counts.middleware;
  if (hosts == null || middleware == null) return entry;
  return {
    ...entry, now: graph?.now ?? entry.now, hosts_now: hostList?.now ?? entry.hosts_now,
    counts: { hosts, middleware, total: hosts + middleware },
  };
}

export function useNavCounts(enabled = true) {
  // Only successful list/detail/graph reads publish here. This observer never issues a request.
  const { data: readings } = useQuery<AssetReadings | null>({ queryKey: readingsKey, queryFn: () => null, enabled: false });
  const query = useQuery({
    queryKey: navCountsKey,
    queryFn: () => api<NavCountsResponse>('/nav/counts'),
    enabled,
    staleTime: 15_000,
    refetchInterval: 30_000,
  });
  const data = query.data;
  const entry = data?.items.devices;
  if (!data || !entry) return query;
  const devices = query.isError ? { state: 'error' as const } : readings ? currentDevices(entry, readings, query.dataUpdatedAt) : entry;
  return devices === entry ? query : { ...query, data: { items: { ...data.items, devices } } };
}

export type NavSearchKind = 'route' | 'device' | 'incident' | 'report' | 'conversation';

export interface NavSearchItem extends IncidentTitle {
  kind: NavSearchKind;
  key?: string;
  path: string;
}

export interface NavSearchResponse {
  items: NavSearchItem[];
  failed: string[];
}

export function useNavSearch(query: string, open: boolean, limit = 5) {
  const trimmed = query.trim().slice(0, 100);
  return useQuery({
    queryKey: ['nav', 'search', trimmed, limit] as const,
    queryFn: () => {
      const sp = new URLSearchParams({ q: trimmed, limit: String(limit) });
      return api<NavSearchResponse>(`/nav/search?${sp.toString()}`);
    },
    enabled: open && trimmed.length > 0,
    staleTime: 10_000,
  });
}

/** Numeric count for sidebar display. Returns undefined for absent, error, or 0 (never shows 0). */
export function countTotalOf(key: string, entry?: NavCountEntry): number | undefined {
  if (!entry || entry.state !== 'ok' || !entry.counts) return undefined;
  if (key === 'knowledge') {
    const sum = (entry.counts.documents ?? 0) + (entry.counts.repositories ?? 0);
    return sum > 0 ? sum : undefined;
  }
  const total = entry.counts.total ?? 0;
  return total > 0 ? total : undefined;
}
