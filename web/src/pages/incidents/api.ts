import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../lib/api';

export type Severity = 'P1' | 'P2' | 'P3' | 'P4';
export type IncidentStatus = 'firing' | 'acknowledged' | 'resolved' | 'closed';

export interface Incident {
  id: number;
  group_key: string;
  title: string;
  description: string;
  severity: Severity;
  status: IncidentStatus;
  service: string;
  assignee: string;
  assignee_name: string;
  labels: Record<string, string> | null;
  alert_count: number;
  firing_count: number;
  started_at: string;
  last_seen_at: string;
  resolved_at: string | null;
  closed_at: string | null;
}

export interface TimelineEntry {
  id: number;
  at: string;
  kind: 'alert' | 'human' | 'system' | 'ai';
  actor: string;
  text: string;
}

export interface IncidentDetail {
  incident: Incident;
  timeline: TimelineEntry[];
}

export type IncidentAction = 'acknowledge' | 'resolve' | 'close';

export interface IncidentActionInput {
  action: IncidentAction;
  /** Only for acknowledge: take the incident over from another assignee. */
  takeover?: boolean;
}

export const pageSize = 20;
const refreshMs = 15_000;

export interface IncidentFilter {
  /** Comma-separated statuses as the API takes them; empty means all. */
  status: string;
  /** One severity; empty means all. */
  severity: string;
  page: number;
}

export function useIncidents(filter: IncidentFilter) {
  const params = new URLSearchParams({ page: String(filter.page), page_size: String(pageSize) });
  if (filter.status) params.set('status', filter.status);
  if (filter.severity) params.set('severity', filter.severity);
  return useQuery({
    queryKey: ['incidents', 'list', filter],
    queryFn: () => api<{ items: Incident[]; total: number }>(`/incidents?${params}`),
    refetchInterval: refreshMs,
    placeholderData: keepPreviousData,
    retry: false,
  });
}

/** Whether the platform has an alert webhook token; without it every alert from Alertmanager is rejected. */
export function useIngestStatus() {
  return useQuery({
    queryKey: ['incidents', 'ingest'],
    queryFn: () => api<{ configured: boolean }>('/incidents/ingest'),
    staleTime: 60_000,
    retry: false,
  });
}

export function useIncident(id: string) {
  return useQuery({
    queryKey: ['incidents', 'detail', id],
    queryFn: () => api<IncidentDetail>(`/incidents/${encodeURIComponent(id)}`),
    refetchInterval: refreshMs,
    retry: false,
  });
}

export function useIncidentAction(id: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ action, takeover }: IncidentActionInput) =>
      api<IncidentDetail>(`/incidents/${encodeURIComponent(id)}/${action}`, { method: 'POST', body: takeover ? { takeover: true } : {} }),
    onSuccess: detail => {
      client.setQueryData(['incidents', 'detail', id], detail);
      void client.invalidateQueries({ queryKey: ['incidents', 'list'] });
    },
  });
}
