import { useQuery } from '@tanstack/react-query';
import { api } from '../../lib/api';
import { tryCatalog } from '../../lib/catalog';
import type { Incident, Reason } from '../incidents/api';

export const fusionDir = 'fusion';

/** One entry of the fusion catalog; the three built-in ones each hold one of the lists. */
export interface FusionEntry {
  name: string;
  host_rules?: string[];
  peer_labels?: string[];
  shared_labels?: string[];
  samples?: { rule?: string; label?: string }[];
}

export type FusionList = 'host_rules' | 'peer_labels' | 'shared_labels';
export const fusionLists: FusionList[] = ['host_rules', 'peer_labels', 'shared_labels'];

/** Where the console's additions to each list are saved: the built-in entry that holds it. */
export const homeEntry: Record<FusionList, string> = { host_rules: 'host-faults', peer_labels: 'peer-labels', shared_labels: 'shared-labels' };

export interface FusionSide {
  labels: Record<string, string>;
  started_at?: string;
  ended_at?: string;
  status?: string;
}

export interface FusionTryResult {
  score: number;
  threshold: number;
  grouped: boolean;
  reasons: Reason[];
  topology: 'used' | 'unavailable' | 'none';
  a: { rule: string; host_rule: boolean; object_kind: string; object: string; placed: boolean };
  b: { rule: string; host_rule: boolean; object_kind: string; object: string; placed: boolean };
}

/** Scores two alerts against each other under a candidate catalog; nothing is saved or regrouped. */
export function tryFusion(value: FusionEntry, input: { a: FusionSide; b: FusionSide }) {
  return tryCatalog<FusionTryResult>(fusionDir, { key: value.name, value, input });
}

/** The latest incidents, any status: examples for the patterns and alerts to try. */
export function useRecentIncidents() {
  return useQuery({
    queryKey: ['incidents', 'recent-for-catalog'],
    queryFn: () => api<{ items: Incident[] | null; total: number }>('/incidents?page_size=50').then(r => r.items ?? []),
    staleTime: 60_000,
    retry: false,
  });
}

/** An incident as one side of a try: its labels, start, end and status. */
export function sideOf(incident: Incident): FusionSide {
  return {
    labels: incident.labels ?? {},
    started_at: incident.started_at,
    ended_at: incident.resolved_at ?? undefined,
    status: incident.status,
  };
}
