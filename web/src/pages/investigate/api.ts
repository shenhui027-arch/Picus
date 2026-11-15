import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import i18n from '../../i18n';
import { api } from '../../lib/api';
import type { Step } from '../assistant/types';

export type ReportStatus = 'queued' | 'investigating' | 'pending' | 'confirmed' | 'rejected' | 'inconclusive' | 'failed' | 'skipped';

export interface Evidence {
  ref: string;
  /** The agent step (a real tool call) this fact came from. */
  step_id: number;
  tool: string;
  finding: string;
  source?: { title: string; heading: string; link: string };
  /** Set only on a report stored without a submission that passed check: a finding of the model's last draft, or a tool call the platform listed itself. */
  origin?: 'draft' | 'platform';
}

export type ActionKind = 'readonly' | 'approval' | 'ticket';

export interface SuggestedAction {
  kind: ActionKind;
  title: string;
  command?: string;
}

/** One investigation report; mirrors the server's JSON. */
export interface Report {
  id: number;
  incident_id: number;
  trigger: 'auto' | 'manual';
  requested_by: string;
  status: ReportStatus;
  reason_code: string;
  reason: string;
  model_name: string;
  run_id: number | null;
  root_cause: string;
  object: string;
  window_start: string | null;
  window_end: string | null;
  evidence: Evidence[] | null;
  gaps: string[] | null;
  trace_resume: { repo: string; direction: 'back' | 'forward'; cursor: string; expires_at?: string; looked: number; planned: number }[];
  actions: SuggestedAction[] | null;
  tool_calls: number;
  duration_ms: number;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
  reviewed_by_name: string;
  reviewed_at: string | null;
  review_note: string;
  /** The candidate the report chose ("C1"); absent or empty on older reports. */
  candidate?: string;
  refutation?: string;
  ruled_out?: { candidate: string; reason: string }[] | null;
  /** Fields the platform cut short as it stored the report: "root_cause", "evidence[2].finding" (indexes from 0), or a whole list ("evidence"). Absent on older reports. */
  truncated_fields?: string[];
}

export interface HistoryEntry {
  id: number;
  status: ReportStatus;
  trigger: 'auto' | 'manual';
  created_at: string;
}

export interface AutoState {
  enabled: boolean;
  severities: string[];
  model_configured: boolean;
}

export interface IncidentReports {
  report: Report | null;
  history: HistoryEntry[];
  auto: AutoState;
}

export interface InvestigationSettings {
  enabled: boolean;
  severities: string[];
  max_concurrent: number;
  /** Whether an unattended investigation may call the external MCP tools an admin connected. */
  use_mcp: boolean;
  /** Whether an investigation may file action candidates (pending approval requests; nothing runs until a person approves). Off by default. */
  allow_propose: boolean;
  /** At most this many automatic investigations start per hour (1 to 100). */
  max_per_hour: number;
  /** Read-only: automatic investigations already counted against the limit this hour. */
  used_this_hour: number;
}

/** What a save sends: the server rejects fields it does not know, so the read-only count stays out. */
export type InvestigationSettingsInput = Omit<InvestigationSettings, 'used_this_hour'>;

export const isActive = (status: ReportStatus | undefined) => status === 'queued' || status === 'investigating';

const poll = (status: ReportStatus | undefined) => (isActive(status) ? 3000 : false);

/** The incident's latest report, its history and the auto-investigation state; polled while a report is running. */
export function useIncidentReports(incidentId: string | number) {
  return useQuery({
    queryKey: ['investigate', 'incident', String(incidentId)],
    queryFn: () => api<IncidentReports>(`/investigations/incident/${incidentId}`),
    refetchInterval: query => poll(query.state.data?.report?.status),
    retry: false,
  });
}

/** An older report picked from the history; `id` null means "not looking at one". */
export function useReport(id: number | null) {
  return useQuery({
    queryKey: ['investigate', 'report', id],
    queryFn: () => api<Report>(`/investigations/${id}`),
    enabled: id !== null,
    refetchInterval: query => poll(query.state.data?.status),
    retry: false,
  });
}

/**
 * Every step of one investigation. `active` keeps it polling while the run is going; it is part of
 * the key so that the run finishing triggers one last fetch with the final steps.
 */
export function useSteps(reportId: number | undefined, enabled: boolean, active: boolean) {
  return useQuery({
    queryKey: ['investigate', 'steps', reportId, active],
    queryFn: async () => {
      const result = await api<{ items: Step[] | null; total: number }>(`/investigations/${reportId}/steps`);
      return [...(result.items ?? [])].sort((a, b) => a.seq - b.seq);
    },
    enabled: enabled && reportId !== undefined,
    refetchInterval: active ? 3000 : false,
    placeholderData: keepPreviousData,
    retry: false,
  });
}

function useInvestigateMutation<Input>(request: (input: Input) => Promise<unknown>) {
  const client = useQueryClient();
  return useMutation({ mutationFn: request, onSuccess: () => client.invalidateQueries({ queryKey: ['investigate'] }) });
}

/** Starts an investigation, or a new analysis of an incident that already has one. */
/** Starts an investigation by hand; the model writes the report in the language of the person who started it. */
export function useRunInvestigation(incidentId: string | number) {
  return useInvestigateMutation(() => api<Report>(`/investigations/incident/${incidentId}/run`, { method: 'POST', body: { language: i18n.resolvedLanguage ?? 'zh-CN' } }));
}

export function useReview(reportId: number, decision: 'confirm' | 'reject') {
  return useInvestigateMutation((note: string) => api<Report>(`/investigations/${reportId}/${decision}`, { method: 'POST', body: { note } }));
}

export function useInvestigationSettings() {
  return useQuery({ queryKey: ['investigate', 'settings'], queryFn: () => api<InvestigationSettings>('/investigations/settings'), retry: false });
}

export function useSaveInvestigationSettings() {
  return useInvestigateMutation((input: InvestigationSettingsInput) => api<InvestigationSettings>('/investigations/settings', { method: 'PUT', body: input }));
}
