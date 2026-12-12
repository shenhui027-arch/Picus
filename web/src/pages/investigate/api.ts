import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useMemo, useState } from 'react';
import i18n from '../../i18n';
import { api } from '../../lib/api';
import type { Coded } from '../../lib/coded';
import type { StepThinking } from '../assistant/api';
import type { Retry, Step } from '../assistant/types';

export type ReportStatus = 'queued' | 'investigating' | 'awaiting_review' | 'confirmed' | 'rejected' | 'inconclusive' | 'failed' | 'skipped';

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
  /** The approval request propose_action filed for it in the run, if any. */
  request_id?: number;
}

/** An approval request the investigation filed, with what became of it (read when the report is shown). */
export interface ActionResult {
  id: number;
  action: string;
  device?: string;
  status: string;
  error_code?: string;
  exit_code?: number;
  /** The end of the output. */
  output?: string;
  output_cut?: boolean;
  /** What the Edge or the external service said of a failure, apart from the output. */
  error_text?: string;
  created_at: string;
  finished_at?: string;
}

/** One structured verification check trying to disprove the top candidate. */
export interface RefutationCheck {
  check: string;
  result: 'held' | 'refuted' | 'inconclusive';
  refs: string[];
}

/** One investigation report; mirrors the server's JSON. */
export interface Report {
  id: number;
  incident_id: number;
  trigger: 'auto' | 'manual';
  requested_by: string;
  status: ReportStatus;
  reason_code: string;
  /** The values the reason is worded with: those of a model failure (status, detail, retries, retry_after_s, retry_cap_s), and `variant`, the wording a code has in this case (its i18n context). */
  reason_params?: Record<string, string | number> | null;
  /** How often the investigation was queued again after the model was briefly unavailable or the server stopped under it. */
  model_retries?: number;
  /** When the latest such retry may start; with status `queued` and reason_code `retry_scheduled` it is waiting for it. */
  retry_at?: string | null;
  /** How the root cause stands to the algorithm's candidates: the first one, a lower one, none of them, or none to compare with; '' without a root cause. */
  rca_agreement?: '' | 'top' | 'lower' | 'outside' | 'no_candidates';
  /** The object of the first candidate the root cause was compared with; '' when it was not compared. */
  rca_top_object?: string;
  /** The approval requests the investigation filed, newest first, with what became of them. */
  action_results?: ActionResult[];
  /** The runs of the attempts before the one `run_id` points at, oldest first. */
  earlier_runs?: number[];
  /** Clues people added during earlier attempts, or while it waited to be tried again, oldest first; the next attempt starts with them. */
  steer_notes?: SteerNote[];
  model_name: string;
  run_id: number | null;
  root_cause: string;
  /** Why the investigation found the alert reflects no fault, in one sentence; set only for such a report, whose root_cause and object are then empty. */
  no_fault?: string;
  object: string;
  window_start: string | null;
  window_end: string | null;
  evidence: Evidence[] | null;
  /** What the model could not establish, in its words. */
  gaps: string[] | null;
  /** What the platform adds to them (tools missing, members not accounted for, ...), as codes. */
  system_gaps?: Coded[] | null;
  trace_resume: { repo: string; direction: 'back' | 'forward'; cursor: string; expires_at?: string; looked: number; planned: number }[];
  actions: SuggestedAction[] | null;
  /** Tool calls and run time of every attempt, earlier ones included. */
  tool_calls: number;
  duration_ms: number;
  /** Model tokens of every attempt. */
  input_tokens?: number;
  output_tokens?: number;
  cache_read_tokens?: number | null;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
  reviewed_by_name: string;
  mode?: 'algorithm_only';
  manual_root_cause?: boolean;
  reviewed_at: string | null;
  review_note: string;
  /** When the steps of the run were deleted after the retention period; the calls evidence and candidates point at stay. */
  process_purged_at?: string | null;
  /** The candidate the report chose ("C1"); empty when it chose none. */
  candidate?: string;
  headline?: string;
  refutation?: string;
  refutation_checks?: RefutationCheck[] | null;
  ruled_out?: { candidate: string; reason: string }[] | null;
  /** Fields the platform cut short as it stored the report: "root_cause", "evidence[2].finding" (indexes from 0), or a whole list ("evidence"). */
  truncated_fields?: string[];
  /** Set while the model call of a running investigation waits to be sent again. */
  retry?: Retry;
}

/** A clue a person added to an investigation: when, who, and what they said. */
export interface SteerNote {
  at: string;
  who: string;
  text: string;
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

/** How the incident's fault group bears on its investigations; null when it is alone in its group. */
interface GroupCoverage {
  group_id: number;
  /** The group's latest investigation, of another member and newer than this incident's own. */
  covered_by: { report_id: number; incident_id: number; status: ReportStatus } | null;
  /** That investigation when it never looked at this incident: it joined the group too late. */
  joined_late: { report_id: number; incident_id: number; status: ReportStatus } | null;
  /** That investigation when this incident was in the group as it started but never reached it. */
  not_shown?: { report_id: number; incident_id: number; status: ReportStatus } | null;
  /** Members that joined the group after the shown report started. */
  joined_after: number;
  /** Members already in the group when the shown report started that never reached it. */
  not_delivered?: number;
  /** Members this report looked at that came back since: their new episode is not covered. */
  recurred_after?: number;
}

export interface IncidentReports {
  report: Report | null;
  history: HistoryEntry[];
  auto: AutoState;
  group: GroupCoverage | null;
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
  /** Read-only: effective report language configured on the server (`server.report_language`). */
  report_language?: string;
}

/** What a save sends: the server rejects fields it does not know, so read-only fields stay out. */
type InvestigationSettingsInput = Omit<InvestigationSettings, 'used_this_hour' | 'report_language'>;

export const isActive = (status: ReportStatus | undefined) => status === 'queued' || status === 'investigating';

const poll = (status: ReportStatus | undefined) => (isActive(status) ? 3000 : false);

/** The incident's latest report, its history and the auto-investigation state; polled while a report is running. */
export function useIncidentReports(incidentId: string | number) {
  return useQuery({
    queryKey: ['investigate', 'incident', String(incidentId)],
    queryFn: () => api<IncidentReports>(`/investigations/incident/${incidentId}`),
    refetchInterval: query => {
      const data = query.state.data;
      return isActive(data?.report?.status) || isActive(data?.group?.covered_by?.status) || isActive(data?.group?.joined_late?.status) || isActive(data?.group?.not_shown?.status) ? 3000 : false;
    },
    retry: false,
  });
}

/** Resolve a selected report by ID, even when the incident history no longer lists it. */
export function useReport(id: number | null) {
  return useQuery({
    queryKey: ['investigate', 'report', id],
    queryFn: () => api<Report>(`/investigations/${id}`),
    enabled: id !== null,
    refetchInterval: query => poll(query.state.data?.status),
    retry: false,
  });
}

/** Some steps of an investigation, in the order they were taken; `total` counts all of them, `has_more` says older ones remain. */
interface StepPage {
  items: Step[];
  total: number;
  has_more: boolean;
}

/** How many of the coordinator's steps a page of the process holds (the specialists' come with them). */
const stepPageSize = 200;

const fetchStepPage = (reportId: number, before: number) =>
  api<StepPage>(`/investigations/${reportId}/steps?limit=${stepPageSize}${before ? `&before=${before}` : ''}`);

/**
 * The process of an investigation: the newest page, and older pages on request.
 *
 * While the run goes on only the newest page is polled (`active` is in its key, so the run finishing
 * triggers one last fetch with the final steps). Older pages start from an anchor, the oldest step the
 * newest page held when a person first asked for more, so they never move and are fetched once. Steps
 * that slide out of the newest page after that are kept, so the run on the page stays whole from the
 * oldest loaded step to the newest.
 *
 * The server has no "after" cursor: a gap would need more than a page (200 coordinator steps) added
 * between two polls 3 s apart, which a run does not do. Folding the process away drops the older pages,
 * since nothing is polled while it is folded.
 */
const emptyKept: ReadonlyMap<number, Step> = new Map();

export function useStepPages(reportId: number, runId: number | null, enabled: boolean, active: boolean) {
  const scope = enabled && runId !== null ? `${reportId}:${runId}` : '';
  const [stateScope, setStateScope] = useState(scope);
  const [anchor, setAnchor] = useState<number | null>(null);
  // Every step the newest page has held since the anchor was set; a poll's copy replaces an earlier one.
  const [kept, setKept] = useState<ReadonlyMap<number, Step>>(emptyKept);
  if (stateScope !== scope) {
    setStateScope(scope);
    if (anchor !== null) setAnchor(null);
    if (kept.size > 0) setKept(emptyKept);
  }
  const currentAnchor = stateScope === scope ? anchor : null;
  const currentKept = stateScope === scope ? kept : emptyKept;

  const latest = useQuery({
    queryKey: ['investigate', 'steps', reportId, runId, 'latest', active],
    queryFn: () => fetchStepPage(reportId, 0),
    enabled: enabled && runId !== null,
    refetchInterval: active && runId !== null ? 3000 : false,
    placeholderData: (previousData, previousQuery) =>
      previousQuery?.queryKey[2] === reportId && previousQuery?.queryKey[3] === runId ? previousData : undefined,
    retry: false,
  });
  const older = useInfiniteQuery({
    queryKey: ['investigate', 'steps', reportId, runId, 'older', currentAnchor],
    queryFn: ({ pageParam }) => fetchStepPage(reportId, pageParam),
    initialPageParam: currentAnchor ?? 0,
    getNextPageParam: last => (last.has_more && last.items.length > 0 ? last.items[0].seq : undefined),
    enabled: enabled && runId !== null && currentAnchor !== null,
    // Steps that old do not change.
    staleTime: Infinity,
    retry: false,
  });
  useEffect(() => {
    const items = latest.data?.items;
    if (currentAnchor === null || !items) return;
    setKept(previous => {
      const next = new Map(previous);
      for (const step of items) next.set(step.id, step);
      return next;
    });
  }, [currentAnchor, latest.data]);

  const data = useMemo(() => {
    if (runId === null) return enabled ? { steps: [], total: 0 } : undefined;
    if (!latest.data) return undefined;
    const byId = new Map<number, Step>();
    if (currentAnchor !== null) {
      for (const page of older.data?.pages ?? []) for (const step of page.items) byId.set(step.id, step);
      for (const step of currentKept.values()) byId.set(step.id, step);
    }
    for (const step of latest.data.items) byId.set(step.id, step);
    return { steps: [...byId.values()].sort((a, b) => a.seq - b.seq), total: latest.data.total };
  }, [runId, enabled, currentAnchor, older.data, currentKept, latest.data]);

  const first = runId === null ? undefined : latest.data?.items[0];
  const hasEarlier = runId !== null && (currentAnchor === null ? Boolean(latest.data?.has_more && first) : !older.data || older.hasNextPage);
  const error = runId === null ? null : latest.error ?? older.error;
  return {
    data,
    isPending: runId !== null && latest.isPending,
    error,
    hasEarlier,
    loadingEarlier: runId !== null && (older.isFetching || (currentAnchor !== null && !older.data && !older.error)),
    loadEarlier: () => {
      if (runId === null) return;
      if (currentAnchor === null) {
        if (first) setAnchor(first.seq);
      } else void older.fetchNextPage();
    },
    retry: () => {
      if (latest.error) void latest.refetch();
      if (older.error) {
        if ((older.data?.pages.length ?? 0) > 0) void older.fetchNextPage();
        else void older.refetch();
      }
    },
  };
}

/** The steps evidence points at, by id, whichever page of the process they are on. */
export function useStepsById(reportId: number, ids: number[], enabled: boolean) {
  return useQuery({
    queryKey: ['investigate', 'steps', reportId, 'ids', ids],
    queryFn: async () => (await api<StepPage>(`/investigations/${reportId}/steps?ids=${ids.join(',')}`)).items,
    enabled: enabled && ids.length > 0,
    retry: false,
  });
}

/** The newest successful call of one tool in an investigation; null when there is none. */
export function useLatestStep(reportId: number, tool: string, enabled: boolean) {
  return useQuery({
    queryKey: ['investigate', 'steps', reportId, 'tool', tool],
    queryFn: async () => (await api<StepPage>(`/investigations/${reportId}/steps?tool=${encodeURIComponent(tool)}&limit=1`)).items[0] ?? null,
    enabled,
    retry: false,
  });
}

function useInvestigateMutation<Input>(request: (input: Input) => Promise<unknown>, extraKeys: readonly string[][] = []) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: request,
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['investigate'] });
      for (const queryKey of extraKeys) void client.invalidateQueries({ queryKey });
    },
  });
}

/** Starts an investigation, or a new analysis of an incident that already has one. */
/** Starts an investigation by hand; the model writes the report in the language of the person who started it. */
export function useRunInvestigation(incidentId: string | number) {
  return useInvestigateMutation(() => api<Report>(`/investigations/incident/${incidentId}/run`, { method: 'POST', body: { language: i18n.resolvedLanguage ?? 'zh-CN' } }));
}

/** Adds a clue to a running investigation: its run takes it after its current tool calls. 409 when it is not running. */
export function useSteerInvestigation(reportId: number) {
  return useInvestigateMutation((content: string) => api<void>(`/investigations/${reportId}/steer`, { method: 'POST', body: { content } }));
}

export function useReview(reportId: number, decision: 'confirm' | 'reject') {
  return useInvestigateMutation((note: string) => api<Report>(`/investigations/${reportId}/${decision}`, { method: 'POST', body: { note } }), [['postmortems'], ['knowledge']]);
}

export type ManualCauseInput = { root_cause: string; object: string; note: string };

export function useRecordRootCause(reportId: number) {
  return useInvestigateMutation((input: ManualCauseInput) => api<Report>(`/investigations/${reportId}/record-root-cause`, {
    method: 'POST', body: input,
  }), [['postmortems'], ['knowledge'], ['pages']]);
}

export function useInvestigationSettings() {
  return useQuery({ queryKey: ['investigate', 'settings'], queryFn: () => api<InvestigationSettings>('/investigations/settings'), retry: false });
}

export function useSaveInvestigationSettings() {
  return useInvestigateMutation((input: InvestigationSettingsInput) => api<InvestigationSettings>('/investigations/settings', { method: 'PUT', body: input }));
}

/** Takes back the review of a report: it is pending again, and what it left in the knowledge base is withdrawn. */
export function useUnreview(reportId: number) {
  return useInvestigateMutation(() => api<Report>(`/investigations/${reportId}/unreview`, { method: 'POST', body: {} }), [['postmortems'], ['knowledge'], ['pages']]);
}

export type Relation = 'symptom' | 'cause' | 'unrelated' | 'unknown';

/** What an investigation judged of one concurrent incident, and what came of it. */
export interface Judgment {
  report_id: number;
  incident_id: number;
  group_id: number;
  in_group: boolean;
  relation: Relation;
  /** The model's reasons; empty when the platform recorded the judgment for it, with reason_code saying why. */
  reason: string;
  reason_code?: '' | 'not_accounted' | 'not_assessed';
  refs: string[];
  /** attached: put into the group; suggest_remove / suggest_attach: waiting for a person. */
  effect: '' | 'attached' | 'suggest_remove' | 'suggest_attach';
  decision: '' | 'accepted' | 'dismissed' | 'reverted';
  decided_by_name: string;
  decided_at: string | null;
  incident?: import('../incidents/api').Incident;
}

export function useJudgments(reportId: number, enabled: boolean) {
  return useQuery({
    queryKey: ['investigate', 'related', reportId],
    queryFn: () => api<{ items: Judgment[] }>(`/investigations/${reportId}/related`),
    enabled,
    retry: false,
  });
}

export function useDecideJudgment(reportId: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ incidentId, action }: { incidentId: number; action: 'accept' | 'dismiss' | 'revert' }) =>
      api<void>(`/investigations/${reportId}/related/${incidentId}/${action}`, { method: 'POST', body: {} }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['investigate', 'related', reportId] });
      void client.invalidateQueries({ queryKey: ['investigate', 'incident'] });
      void client.invalidateQueries({ queryKey: ['incidents'] });
    },
  });
}

/** One step of an investigation with its detail, as a row of the process is opened (the pages leave out the detail of concluded calls). */
export async function fetchReportStep(reportId: number, stepId: number): Promise<Step> {
  const step = (await api<StepPage>(`/investigations/${reportId}/steps?ids=${stepId}`)).items[0];
  if (!step) throw new Error(i18n.t('errors.step_not_found', { ns: 'investigate' }));
  return step;
}

/** The stored thinking of one model turn of an investigation, fetched when the reader opens it. */
export function fetchReportThinking(reportId: number, stepId: number): Promise<StepThinking> {
  return api<StepThinking>(`/investigations/${reportId}/steps/${stepId}/thinking`);
}
