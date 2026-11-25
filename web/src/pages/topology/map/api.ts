import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { api } from '../../../lib/api';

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
  hosts: { id: number; name: string }[];
}

/** The component map, refreshed every 30 seconds; the previous map stays while the next loads. */
export function useTopologyMap(app: number | null) {
  return useQuery({
    queryKey: ['topology', 'map', app],
    queryFn: () => api<MapView>(`/topology/map${app ? `?app=${app}` : ''}`),
    refetchInterval: 30_000,
    placeholderData: keepPreviousData,
  });
}
