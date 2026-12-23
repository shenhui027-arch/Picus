import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../../lib/api';
import type { GraphSummary } from '../api';

/** Mirrors server/internal/topology/topomap.go (GET /api/v1/topology/map). */
export type MapTier = 'access' | 'app' | 'middleware' | 'data' | 'observability';
export type MapStatus = 'ok' | 'warn' | 'bad' | 'unknown';

export interface MapSystem {
  id: string;
  name: string;
  derived: boolean;
  entry_ids: string[];
}

export interface MapComponent {
  key: string;
  name: string;
  short_name?: string;
  /** Present only on the canvas projection, never sent to the API. */
  fullName?: string;
  kind: 'service' | 'middleware' | 'external' | 'workload';
  family: string;
  abbr: string;
  tier: MapTier;
  role: 'entry' | 'gateway' | 'shared' | '';
  system_ids: string[];
  depth: number;
  instances: number;
  topology: string;
  host_ids: number[];
  node_ids: number[];
  status: MapStatus;
  reason?: { code: string; params?: Record<string, unknown> } | null;
  /** Hand corrections applied to this component. */
  overrides?: OverrideAction[];
}

export interface MapLink {
  from: string;
  to: string;
  mode: 'sync' | 'async';
  evidence: 'manual' | 'trace' | 'declared' | 'tcp';
  protocol: string;
  port?: number;
  rps?: number;
  err_rate?: number;
  p95_ms?: number;
  no_recent_calls?: boolean;
  status: MapStatus;
  edge_ids: string[];
}

export interface MapOrphan {
  key: string;
  reason: 'no_traffic' | 'not_traced' | 'infra_only' | 'unresolved_peer' | 'client_only';
}

export interface MapView {
  systems: MapSystem[];
  components: MapComponent[];
  links: MapLink[];
  orphans: MapOrphan[];
  coverage: { with_health: number; total: number };
  hosts: { id: number; name: string; code?: string }[];
  /** Corrections whose component is no longer on the map. */
  stale_overrides?: number[];
}

// Older servers used the summary tone "neutral" for measured links below
// both thresholds. Normalize once, before the shared query reaches any view.
export function mapLinkStatus(status: unknown): MapStatus {
  if (status === 'neutral') return 'ok';
  return status === 'ok' || status === 'warn' || status === 'bad' ? status : 'unknown';
}

/** A route prefetch and the mounted page share one request even if the page chunk arrives last. */
export const topologyMapQuery = (app: number | null) => ({
  queryKey: ['topology', 'map', app],
  queryFn: async () => {
    const map = await api<MapView & { summary?: GraphSummary }>(`/topology/map${app ? `?app=${app}` : ''}`);
    for (const link of map.links ?? []) link.status = mapLinkStatus(link.status);
    return map;
  },
  staleTime: 3000,
});

/** The component map, refreshed every 30 seconds; the previous map stays while the next loads. */
export function useTopologyMap(app: number | null) {
  return useQuery({
    ...topologyMapQuery(app),
    refetchInterval: 30_000,
    placeholderData: keepPreviousData,
  });
}

/** A hand correction of the map (server/internal/topology overrides). */
export type OverrideAction = 'rename' | 'hide' | 'merge_into' | 'set_system';

export interface TopologyOverride {
  id: number;
  component_key: string;
  action: OverrideAction;
  value: string;
  created_by?: string;
  created_at: string;
}

const overridesKey = ['topology', 'overrides'];

export function useTopologyOverrides(enabled = true) {
  return useQuery({
    queryKey: overridesKey,
    queryFn: () => api<{ items: TopologyOverride[] }>('/topology/overrides'),
    select: data => data.items,
    enabled,
  });
}

/** Saves a correction (one per component and action) and refreshes the map it changes. */
export function useSaveOverride() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: { component_key: string; action: OverrideAction; value: string }) =>
      api<TopologyOverride>('/topology/overrides', { method: 'POST', body: input }),
    onSuccess: () => client.invalidateQueries({ queryKey: ['topology'] }),
  });
}

export function useDeleteOverride() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<void>(`/topology/overrides/${id}`, { method: 'DELETE' }),
    onSuccess: () => client.invalidateQueries({ queryKey: ['topology'] }),
  });
}

/**
 * A saved arrangement of one canvas: per component its column (x, the layered rank) and its
 * place within that column (y, ascending top to bottom).
 */
export type LayoutPositions = Record<string, { x: number; y: number }>;

const layoutKey = (scope: string) => ['topology-layout', scope];

export function useTopologyLayout(scope: string) {
  return useQuery({
    queryKey: layoutKey(scope),
    queryFn: () => api<{ scope: string; positions: LayoutPositions | null }>(`/topology/layouts/${encodeURIComponent(scope)}`),
    select: data => data.positions ?? {},
    staleTime: Infinity,
  });
}

export function useSaveLayout(scope: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (positions: LayoutPositions) =>
      api<unknown>(`/topology/layouts/${encodeURIComponent(scope)}`, { method: 'PUT', body: { positions } }),
    onMutate: positions => {
      client.setQueryData(layoutKey(scope), { scope, positions });
    },
  });
}

export function useResetLayout(scope: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => api<void>(`/topology/layouts/${encodeURIComponent(scope)}`, { method: 'DELETE' }),
    onSuccess: () => client.setQueryData(layoutKey(scope), { scope, positions: {} }),
  });
}
