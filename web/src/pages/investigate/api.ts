import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../lib/api';
import type { Step } from '../assistant/types';
import { strings } from './strings';

export type ReportStatus = 'queued' | 'investigating' | 'pending' | 'confirmed' | 'rejected' | 'inconclusive' | 'failed' | 'skipped';

export interface Evidence {
  ref: string;
  /** The agent step (a real tool call) this fact came from. */
  step_id: number;
  tool: string;
  finding: string;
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
  actions: SuggestedAction[] | null;
  tool_calls: number;
  duration_ms: number;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
  reviewed_by_name: string;
  reviewed_at: string | null;
  review_note: string;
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
}

/** A failed call that keeps the server's stable `code` (the shared `ApiError` drops it). */
export class CodedError extends ApiError {
  constructor(
    status: number,
    message: string,
    readonly code: string,
  ) {
    super(status, message);
  }
}

async function send<T>(path: string, method: string, body: unknown): Promise<T> {
  let response: Response;
  try {
    response = await fetch(`/api/v1${path}`, { method, credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  } catch {
    throw new ApiError(0, strings.offline);
  }
  const payload: unknown = await response.json().catch(() => null);
  if (!response.ok) {
    const record = payload && typeof payload === 'object' ? (payload as Record<string, unknown>) : {};
    throw new CodedError(response.status, typeof record.error === 'string' ? record.error : strings.requestFailed(response.status), typeof record.code === 'string' ? record.code : '');
  }
  return payload as T;
}

/** What to tell the person when starting an investigation or reviewing a report fails. */
export function actionErrorMessage(error: Error): string {
  if (error instanceof CodedError) {
    if (error.code === 'no_model') return strings.noModel;
    if (error.code === 'busy') return strings.busy;
  }
  return error.message;
}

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
export function useRunInvestigation(incidentId: string | number) {
  return useInvestigateMutation(() => send<Report>(`/investigations/incident/${incidentId}/run`, 'POST', {}));
}

export function useReview(reportId: number, decision: 'confirm' | 'reject') {
  return useInvestigateMutation((note: string) => send<Report>(`/investigations/${reportId}/${decision}`, 'POST', { note }));
}

export function useInvestigationSettings() {
  return useQuery({ queryKey: ['investigate', 'settings'], queryFn: () => api<InvestigationSettings>('/investigations/settings'), retry: false });
}

export function useSaveInvestigationSettings() {
  return useInvestigateMutation((input: InvestigationSettings) => send<InvestigationSettings>('/investigations/settings', 'PUT', input));
}
