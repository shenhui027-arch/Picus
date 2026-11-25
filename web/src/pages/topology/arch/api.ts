import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { api } from '../../../lib/api';

/** Mirrors server/internal/topology/architecture.go. */
export type ArchTierKey = 'entry' | 'access' | 'app' | 'middleware' | 'data' | 'observability' | 'infra';
export type ArchStatus = 'ok' | 'warn' | 'bad' | 'unknown';

export interface ArchComponent {
  key: string;
  name: string;
  kind: string;
  family: string;
  icon: string;
  instances: number;
  hosts: string[];
  status: ArchStatus;
  node_ids: number[];
}

export interface ArchGroup {
  key: string;
  title: string;
  app_id?: number;
  components: ArchComponent[];
}

export interface ArchTier {
  key: ArchTierKey;
  groups: ArchGroup[];
}

export interface ArchLink {
  from: string;
  to: string;
  edges: number;
  rps?: number;
  status: 'ok' | 'warn' | 'bad';
}

export interface ArchView {
  app?: { id: number; name: string };
  tiers: ArchTier[];
  links: ArchLink[];
}

/** The architecture view, refreshed every 60 seconds. */
export function useArchitecture(app: number | null) {
  return useQuery({
    queryKey: ['topology', 'architecture', app],
    queryFn: () => api<ArchView>(`/topology/architecture${app ? `?app=${app}` : ''}`),
    refetchInterval: 60_000,
    placeholderData: keepPreviousData,
  });
}
