import { useQuery } from '@tanstack/react-query';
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
}

export interface NavCountsResponse {
  items: Record<string, NavCountEntry>;
}

export const navCountsKey = ['nav', 'counts'] as const;

export function useNavCounts(enabled = true) {
  return useQuery({
    queryKey: navCountsKey,
    queryFn: () => api<NavCountsResponse>('/nav/counts'),
    enabled,
    staleTime: 15_000,
    refetchInterval: 30_000,
  });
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
