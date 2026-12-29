import { useEffect, useRef } from 'react';
import { keepPreviousData, useMutation, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../lib/api';
import { incidentDetailQuery } from './detailQueries';
import type { Coded } from '../../lib/coded';
import type { ReportStatus } from '../investigate/api';

export type Severity = 'P1' | 'P2' | 'P3' | 'P4';
export type IncidentStatus = 'firing' | 'acknowledged' | 'resolved' | 'closed';

export interface IncidentTitle {
  title: string;
  title_key?: string;
  title_params?: Record<string, string>;
  labels?: Record<string, string> | null;
}

export interface Incident extends IncidentTitle {
  id: number;
  group_key: string;
  description: string;
  severity: Severity;
  status: IncidentStatus;
  service: string;
  assignee: string;
  assignee_name: string;
  labels: Record<string, string> | null;
  alert_count: number;
  firing_count: number;
  suppressed?: boolean;
  silenced_by?: string[];
  started_at: string;
  last_seen_at: string;
  resolved_at: string | null;
  closed_at: string | null;
  rule: string;
  object_kind: string;
  object: string;
  group_id: number;
}

export interface AlertCycle {
  id: number;
  status: 'firing' | 'resolving' | 'resolved';
  trigger_count: number;
  opened_at: string;
  last_triggered_at: string;
  resolve_after: string | null;
  resolved_at: string | null;
}

export interface RelatedFault {
  group_id: number;
  title: string;
  report_id: number;
  report_incident_id: number;
}

export type ActiveAlert = Incident & {
  activity: AlertCycle;
  related_fault?: RelatedFault;
};

/** One ground of a fault group membership or of its primary; the console words it by code. */
export interface Reason {
  code: string;
  params?: Record<string, unknown>;
}

export interface Flapping {
  count: number;
  typical_seconds: number;
  flapping: boolean;
}

export interface GroupMember extends Incident {
  source: 'auto' | 'manual' | 'investigation';
  related_to: number | null;
  score: number;
  reasons: Reason[];
  joined_at: string;
  flapping: Flapping;
}

export interface GroupLog {
  id: number;
  at: string;
  kind: 'joined' | 'left' | 'primary';
  incident_id: number | null;
  actor: string;
  detail: { reason?: Reason; from?: number; [key: string]: unknown };
}

export interface ImpactEntry {
  member: number;
  path: string[];
  node_id?: number;
  namespace?: string;
  environment?: string;
}

/** The incidents of one fault; members come primary first. */
export interface IncidentGroup {
  id: number;
  primary_id: number;
  primary_pinned: boolean;
  started_at: string;
  severity: Severity;
  status: IncidentStatus;
  ended_at: string | null;
  member_count: number;
  /** From the member object back to its nearest entry service, including both ends. */
  impact: (ImpactEntry & { entries?: ImpactEntry[]; truncated?: boolean }) | null;
  members: GroupMember[];
  log?: GroupLog[];
}

/** One line of an incident's history. A line the platform wrote has a code and its params, which the
 * console words (detail.timeline.code); text is then only what a person or monitoring wrote with it.
 * A line without a code (worded by another module) is its text. */
export interface TimelineEntry extends Partial<Coded> {
  id: number;
  at: string;
  kind: 'alert' | 'human' | 'system' | 'ai';
  actor: string;
  text: string;
}

/** One alert of the incident with the annotations worth showing; runbook_url is http(s) only, but is checked again before it becomes a link. */
export interface IncidentAlert {
  fingerprint: string;
  name: string;
  status: 'firing' | 'resolved';
  starts_at: string;
  ends_at?: string | null;
  reconciled_at?: string | null;
  resolved_received_at?: string | null;
  summary?: string;
  description?: string;
  runbook_url?: string;
}

/** How an alert Picus detected itself went through Alertmanager; null for every other incident. */
export interface AlertRoute {
  state: 'pending' | 'routed' | 'direct' | 'suppressed' | 'muted' | 'dropped';
  /** For `direct`: not_configured, push_failed, not_routed_back, no_picus_route or status_unknown. */
  reason: string;
  suppressed_by: string[];
  routed_at: string | null;
  accepted_at: string | null;
  push_error: string;
  fingerprint: string;
  /** The alert's labels as Alertmanager holds them. */
  labels?: Record<string, string>;
}

export interface IncidentDetail {
  incident: Incident;
  timeline: TimelineEntry[];
  group: IncidentGroup | null;
  /** Firing first, newest first. */
  alerts?: IncidentAlert[];
  alert_route?: AlertRoute | null;
}

export type IncidentActionInput = { note?: string } & (
  | { action: 'acknowledge'; takeover?: false }
  | { action: 'acknowledge'; takeover: true; expected_assignee: string }
  | { action: 'resolve' | 'close'; confirm_firing?: boolean }
);
export type IncidentAction = IncidentActionInput['action'];

/** A detail poll must not silently change whom the open dialog takes over from. */
export function takeoverInput(from: string, current: string): IncidentActionInput | null {
  return from && from === current ? { action: 'acknowledge', takeover: true, expected_assignee: from } : null;
}

export const pageSize = 20;
const refreshMs = 15_000;

interface IncidentFilter {
  /** Comma-separated statuses as the API takes them; empty means all. */
  status: string;
  /** One severity; empty means all. */
  severity: string;
  page: number;
}

/** Fault groups, newest activity first, filtered like the incident list. */
export function useIncidentGroups(filter: IncidentFilter, enabled = true) {
  const params = new URLSearchParams({ page: String(filter.page), page_size: String(pageSize) });
  if (filter.status) params.set('status', filter.status);
  if (filter.severity) params.set('severity', filter.severity);
  return useQuery({
    queryKey: ['incidents', 'groups', filter],
    queryFn: () => api<{ items: IncidentGroup[]; total: number }>(`/incidents/groups?${params}`),
    enabled,
    refetchInterval: refreshMs,
    placeholderData: keepPreviousData,
    retry: false,
  });
}

/** Use the incident prefix so a review or group correction invalidates these badges too. */
export function useInvestigationStatuses(incidentIds: number[]) {
  const ids = [...new Set(incidentIds)].sort((a, b) => a - b);
  return useQuery({
    queryKey: ['investigate', 'incident', 'status', ids],
    queryFn: () => api<{ statuses: Partial<Record<number, ReportStatus>>; reasons?: Partial<Record<number, string>> }>(`/investigations/status?incident_ids=${ids.join(',')}`),
    enabled: ids.length > 0,
    placeholderData: keepPreviousData,
    refetchInterval: refreshMs,
    retry: false,
  });
}

/** Active alerts (open alert cycles), newest trigger first. */
export async function fetchActiveAlerts(params: { page?: number; page_size?: number; severity?: string } = {}): Promise<{ items: ActiveAlert[]; total: number }> {
  const query = new URLSearchParams({
    activity: 'active',
    page: String(params.page ?? 1),
    page_size: String(params.page_size ?? pageSize),
  });
  if (params.severity) query.set('severity', params.severity);
  const data = await api<{ items: ActiveAlert[] | null; total: number }>(`/incidents?${query}`);
  return { items: data.items ?? [], total: data.total };
}

type GroupAction = 'remove' | 'move' | 'primary';

// Completed reports stop polling. A reopened incident or changed group can alter their
// coverage, the report owner and the postmortem's eligibility without changing a report ID.
export function refreshIncidentContext(client: QueryClient, id: number) {
  void client.invalidateQueries({ queryKey: ['investigate', 'incident'] });
  void client.invalidateQueries({ queryKey: ['investigate', 'report'] });
  void client.invalidateQueries({ queryKey: ['investigate', 'related'] });
  void client.invalidateQueries({ queryKey: ['postmortems', 'incident', id] });
  void client.invalidateQueries({ queryKey: ['postmortems', 'status'] });
  void client.invalidateQueries({ queryKey: ['home'] });
}

/** A person's correction of the incident's fault group. */
export function useGroupAction(id: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ action, groupId }: { action: GroupAction; groupId?: number }) =>
      api<IncidentDetail>(`/incidents/${id}/group/${action}`, { method: 'POST', body: groupId ? { group_id: groupId } : {} }),
    onSuccess: detail => {
      client.setQueryData(['incidents', 'detail', String(id)], detail);
      void client.invalidateQueries({ queryKey: ['incidents'] });
      refreshIncidentContext(client, id);
      void client.invalidateQueries({ queryKey: ['nav', 'counts'] });
    },
  });
}

export interface IncidentDailyPoint {
  date: string;
  p1: number;
  p2: number;
  p3: number;
  p4: number;
  avg_mttr_seconds: number | null;
}

export interface ServiceSummaryRow {
  service: string;
  total: number;
  p1: number;
  p2: number;
  p3: number;
  p4: number;
}

export interface AlertStormPoint {
  date: string;
  triggered: number;
  suppressed: number;
  cycles: number;
}

export interface NoisyRuleRow {
  rule: string;
  incidents: number;
  triggers: number;
  suppressed: number;
}

export interface IncidentFunnel {
  generations: number;
  cycles: number;
  incidents: number;
  fault_groups: number;
  investigated: number;
  human_confirmed: number;
  postmortems: number;
}

export interface StormHeatmapCell {
  dow: number;
  hour: number;
  count: number;
}

export interface FlappingRuleRow {
  rule: string;
  avg_trigger_count: number;
  suppressed_ratio: number;
  incident_count: number;
}

export interface ShadowRuleRow {
  rule: string;
  firings: number;
  median_duration_seconds: number | null;
}

export interface IncidentSummary {
  days: number;
  timezone: string;
  window_start: string;
  total: number;
  resolved_total: number;
  avg_mttr_seconds: number | null;
  daily: IncidentDailyPoint[];
  by_status: Record<string, number>;
  by_investigation_status: Record<string, number>;
  top_services: ServiceSummaryRow[];
  alerts_daily: AlertStormPoint[];
  top_rules: NoisyRuleRow[];
  funnel?: IncidentFunnel;
  storm_heatmap?: StormHeatmapCell[];
  flapping_rules?: FlappingRuleRow[];
  shadow_rules?: ShadowRuleRow[];
}

export type SummaryDays = 7 | 14 | 30;

export function useIncidentSummary(days: SummaryDays, enabled = true) {
  return useQuery({
    queryKey: ['incidents', 'summary', days],
    queryFn: () => api<IncidentSummary>(`/incidents/summary?days=${days}`),
    enabled,
    placeholderData: keepPreviousData,
    staleTime: 60_000,
    refetchInterval: 60_000,
    retry: (count, err) => !(err instanceof ApiError && err.status === 404) && count < 1,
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
  const client = useQueryClient();
  const detail = useQuery({
    ...incidentDetailQuery(id),
    refetchInterval: query => {
      const status = query.state.data?.incident.status;
      if (status === 'closed') return false;
      if (status === 'resolved') return 60_000;
      return refreshMs;
    },
  });
  const previous = useRef<IncidentDetail | undefined>(undefined);
  useEffect(() => {
    const before = previous.current;
    const next = detail.data;
    previous.current = next;
    if (!before || !next || before.incident.id !== next.incident.id) return;
    if (incidentContextChanged(before, next)) refreshIncidentContext(client, next.incident.id);
  }, [client, detail.data]);
  return detail;
}

export function incidentContextChanged(before: IncidentDetail, next: IncidentDetail) {
  return before.incident.status !== next.incident.status
    || before.incident.group_id !== next.incident.group_id
    || before.group?.primary_id !== next.group?.primary_id
    || before.group?.member_count !== next.group?.member_count
    || before.group?.log?.[0]?.id !== next.group?.log?.[0]?.id
    || before.timeline.find(entry => entry.kind === 'system' && entry.code === 'reopened')?.id
      !== next.timeline.find(entry => entry.kind === 'system' && entry.code === 'reopened')?.id;
}

export function useIncidentAction(id: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ action, ...body }: IncidentActionInput) =>
      api<IncidentDetail>(`/incidents/${encodeURIComponent(id)}/${action}`, { method: 'POST', body }),
    onError: (error, input) => {
      if (input.action === 'acknowledge' && error instanceof ApiError && error.status === 409 && error.code?.startsWith('incidents.')) {
        // Wait for the current owner before offering another confirmation. Never replay a write.
        return client.invalidateQueries({ queryKey: incidentDetailQuery(id).queryKey });
      }
    },
    onSuccess: async detail => {
      const { queryKey } = incidentDetailQuery(id);
      // A poll started before the write must not restore the former owner.
      await client.cancelQueries({ queryKey });
      client.setQueryData(queryKey, detail);
      void client.invalidateQueries({ queryKey: ['incidents', 'groups'] });
      void client.invalidateQueries({ queryKey: ['incidents', 'alerts'] });
      void client.invalidateQueries({ queryKey: ['incidents', 'detail'], predicate: query => query.queryKey[2] !== id });
      void client.invalidateQueries({ queryKey: ['postmortems', 'incident', detail.incident.id] });
      void client.invalidateQueries({ queryKey: ['home'] });
      void client.invalidateQueries({ queryKey: ['nav', 'counts'] });
    },
  });
}
