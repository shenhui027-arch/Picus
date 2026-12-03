import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../lib/api';
import type { TerminalSession } from '../terminal/api';

export type RevisionStatus = 'draft' | 'published' | 'archived';
export type PlanPhase = 'precheck' | 'version_check' | 'change' | 'verify';
export type PlanKind = 'upgrade' | 'config_change';
export type ParamKind = 'unit' | 'package' | 'version' | 'path_key' | 'int' | 'enum';
export type FindingLevel = 'error' | 'warning';
export type CandidateKind = 'check' | 'write' | 'manual';

export interface EvidenceRef {
  event_id: number;
  window_id: number;
  session_id: number;
  device_id: number;
  seq: number;
  started_at: string;
  offset_ms: number;
}

export interface CandidateStep {
  index: number;
  kind: CandidateKind;
  class: string;
  program?: string;
  subcommand?: string;
  evidence?: string;
  mapping?: string;
  action?: string;
  cwd?: string;
  command: string;
  exit_code?: number | null;
  ref: EvidenceRef;
  repeats?: EvidenceRef[];
  /** Drafts stored before 0.1.2-rc.17 may carry null. */
  reasons: string[] | null;
  needs_review: boolean;
}

export interface FoldedEvent {
  ref: EvidenceRef;
  command: string;
  reason: string;
}

export interface SideEvidence {
  ref: EvidenceRef;
  command: string;
  exit_code?: number | null;
  reason: string;
  retried_by?: number;
}

export interface GapEvidence {
  ref: EvidenceRef;
  gap: string;
}

export interface DenoiseResult {
  steps: CandidateStep[];
  folded: FoldedEvent[];
  side: SideEvidence[];
  gaps: GapEvidence[];
}

export interface Finding {
  rule: string;
  level: FindingLevel;
  step?: string;
  field?: string;
  message: string;
}

export interface PlanRole {
  name: string;
  min_nodes: number;
  order: number;
  source_devices?: number[];
}

export interface PlanParam {
  name: string;
  kind: ParamKind;
  values?: string[];
  min?: number;
  max?: number;
  default?: string;
  required: boolean;
}

export interface VersionPair {
  from: string;
  to: string;
}

export interface PlanStep {
  id: string;
  phase: PlanPhase;
  role: string;
  title: string;
  action?: string;
  params?: Record<string, string>;
  probes?: string[];
  manual?: string;
  evidence: number[];
  depends_on?: string[];
  executable: boolean;
}

export interface RollbackStep {
  for_step: string;
  action?: string;
  params?: Record<string, string>;
  manual?: string;
  /** Set when the step needs no undoing (a restart, a backup): why. */
  none?: string;
}

export interface Plan {
  name: string;
  title: string;
  description: string;
  component: string;
  kind: PlanKind;
  summary: string;
  risks: string[];
  manual: string[];
  roles: PlanRole[];
  params: PlanParam[];
  version_pairs: VersionPair[];
  steps: PlanStep[];
  rollback: RollbackStep[];
  open_questions: string[];
  /** Reviewed configuration input of each config.apply step, by step id. */
  config_edits?: Record<string, ConfigEdit>;
}

export type ConfigFormat = 'nginx' | 'redis' | 'properties';

export interface ConfigEdit {
  /** Relative to the step's config root. */
  file: string;
  format: ConfigFormat;
  /** JSON object of field names and string values. */
  fields: string;
}

export interface ChangeSkillSummary {
  id: number;
  skill_name: string;
  revision: number;
  title: string;
  component: string;
  status: RevisionStatus;
  executable: boolean;
  source_change_id: number | null;
  source_outcome: string;
  author: string;
  reviewer?: string;
  content_digest: string;
  created_at: string;
  updated_at: string;
  published_at?: string | null;
  archived_at?: string | null;
  expires_at?: string | null;
  error_count: number;
  warning_count: number;
}

export interface ChangeSkillDraft extends ChangeSkillSummary {
  plan: Plan;
  evidence: DenoiseResult;
  findings: Finding[];
  files: Record<string, string>;
  model: string;
  archive_note?: string;
  can_publish: boolean;
  can_edit: boolean;
  can_archive: boolean;
}

export interface ChangeRecord {
  id: number;
  title: string;
  component: string;
  from_version: string;
  to_version: string;
  created_by: string;
  created_at: string;
  status: 'open' | 'closed';
  outcome?: string;
  note: string;
  closed_by?: string;
  closed_at?: string | null;
  window_count: number;
  host_count: number;
  command_count: number;
  failed_count: number;
  gap_count: number;
}

export interface ChangeWindowRef {
  window_id: number;
  device_id: number;
  device_name: string;
  requester: string;
  starts_at: string;
  sessions: number[];
}

export interface ChangeEventRecord {
  id: number;
  window_id: number;
  session_id: number;
  device_id: number;
  device_name: string;
  seq: number;
  kind: 'command' | 'gap' | string;
  started_at: string;
  ended_at?: string | null;
  cwd?: string;
  command?: string;
  exit_code?: number | null;
  gap?: string;
}

export interface ChangeRecordDetail extends ChangeRecord {
  windows: ChangeWindowRef[];
  events: ChangeEventRecord[];
}

const listKey = ['change-skills'] as const;
const detailKey = (id: number) => ['change-skills', 'one', id] as const;

export function useChangeSkills(params?: { status?: RevisionStatus | ''; changeId?: number }, enabled = true) {
  const status = params?.status ?? '';
  const changeId = params?.changeId ?? 0;
  const sp = new URLSearchParams();
  if (status) sp.set('status', status);
  if (changeId > 0) sp.set('change_id', String(changeId));
  const query = sp.toString();
  return useQuery({
    queryKey: [...listKey, 'list', status, changeId],
    queryFn: () => api<{ items: ChangeSkillSummary[] }>(`/change-skills${query ? `?${query}` : ''}`),
    enabled,
    placeholderData: keepPreviousData,
    retry: (count, error) => !(error instanceof ApiError && (error.status === 403 || error.status === 404)) && count < 2,
  });
}

export function useChangeSkill(id: number, enabled = true) {
  return useQuery({
    queryKey: detailKey(id),
    queryFn: () => api<ChangeSkillDraft>(`/change-skills/${id}`),
    enabled: enabled && Number.isInteger(id) && id > 0,
    retry: (count, error) => !(error instanceof ApiError && (error.status === 403 || error.status === 404)) && count < 2,
  });
}

export function useExtractChangeSkill(changeId: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: { component: string; kind: '' | PlanKind }) =>
      api<ChangeSkillDraft>(`/changes/${changeId}/skill-drafts`, { method: 'POST', body: input }),
    onSuccess: created => {
      client.setQueryData(detailKey(created.id), created);
      return client.invalidateQueries({ queryKey: listKey });
    },
  });
}

export function useUpdateChangeSkill(id: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (plan: Plan) =>
      api<ChangeSkillDraft>(`/change-skills/${id}`, { method: 'PUT', body: { plan } }),
    onSuccess: updated => {
      client.setQueryData(detailKey(id), updated);
      return client.invalidateQueries({ queryKey: [...listKey, 'list'] });
    },
  });
}

export function usePublishChangeSkill(id: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (digest: string) =>
      api<ChangeSkillDraft>(`/change-skills/${id}/publish`, { method: 'POST', body: { digest } }),
    onSuccess: updated => {
      client.setQueryData(detailKey(id), updated);
      void client.invalidateQueries({ queryKey: listKey });
      return client.invalidateQueries({ queryKey: ['skills'] });
    },
  });
}

export function useArchiveChangeSkill(id: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (note: string) =>
      api<ChangeSkillDraft>(`/change-skills/${id}/archive`, { method: 'POST', body: { note } }),
    onSuccess: updated => {
      client.setQueryData(detailKey(id), updated);
      return client.invalidateQueries({ queryKey: listKey });
    },
  });
}

export const changePageSize = 50;
/** The server's page_size ceiling; whole-list reads use it to keep the number of requests small. */
export const changePageSizeMax = 200;

type ChangePage = { items: ChangeRecord[]; total: number; next_cursor?: string };

/** The list request for one page; status is left out when it is empty (all changes). */
export function changeListPath(status: '' | 'open' | 'closed', page: number, pageSize = changePageSize) {
  const query = new URLSearchParams({ page: String(page), page_size: String(pageSize) });
  if (status) query.set('status', status);
  return `/changes?${query}`;
}

/** Reads the list page from the URL: anything missing or not a positive integer is page 1. */
export function changePageParam(raw: string | null) {
  const page = Number(raw);
  return Number.isInteger(page) && page > 0 ? page : 1;
}

/** The last page for a total (page 1 when the list is empty). */
export function lastChangePage(total: number, pageSize = changePageSize) {
  return Math.max(1, Math.ceil(total / pageSize));
}

export function useChanges(status: '' | 'open' | 'closed' = '', enabled = true, page = 1) {
  return useQuery({
    queryKey: ['changes', 'list', status, page],
    queryFn: () => api<ChangePage>(changeListPath(status, page)),
    enabled,
    placeholderData: keepPreviousData,
    retry: (count, error) => !(error instanceof ApiError && (error.status === 403 || error.status === 404)) && count < 2,
  });
}

/** The keyset request for one batch: an empty cursor starts from the newest change. */
export function changeCursorPath(status: '' | 'open' | 'closed', cursor: string, pageSize = changePageSizeMax) {
  const query = new URLSearchParams({ cursor, page_size: String(pageSize) });
  if (status) query.set('status', status);
  return `/changes?${query}`;
}

/** Guard against a server that never ends the cursor chain: 200 batches of 200 rows. */
export const changeCursorMaxPages = 200;

/**
 * Reads every change with the status by cursor (newest first) until the server returns no next
 * cursor. Unlike page offsets, a row closed between batches cannot shift a still-open row out of view.
 */
export async function fetchAllChanges(status: '' | 'open' | 'closed', fetchPage: (path: string) => Promise<ChangePage> = api) {
  const items: ChangeRecord[] = [];
  const seen = new Set<number>();
  let cursor = '';
  for (let page = 0; page < changeCursorMaxPages; page++) {
    const result = await fetchPage(changeCursorPath(status, cursor));
    for (const item of result.items) {
      if (!seen.has(item.id)) {
        seen.add(item.id);
        items.push(item);
      }
    }
    if (!result.next_cursor || result.next_cursor === cursor) return items;
    cursor = result.next_cursor;
  }
  return items;
}

/** Every open change, for picking one to join; not paged, since a missing row could not be picked. */
export function useOpenChanges(enabled = true) {
  return useQuery({
    queryKey: ['changes', 'list', 'open', 'all'],
    queryFn: () => fetchAllChanges('open'),
    enabled,
    retry: (count, error) => !(error instanceof ApiError && (error.status === 403 || error.status === 404)) && count < 2,
  });
}

export type ChangeOutcome = 'success' | 'failed' | 'partial';

/** Closes an open change with its outcome; only a closed change can become a skill. */
export function useCloseChange(id: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: { outcome: ChangeOutcome; note: string }) => api<ChangeRecord>(`/changes/${id}/close`, { method: 'POST', body: input }),
    onSuccess: () => void client.invalidateQueries({ queryKey: ['changes'] }),
  });
}

export function useChangeRecord(id: number, enabled = true) {
  return useQuery({
    queryKey: ['changes', 'detail', id],
    queryFn: () => api<ChangeRecordDetail>(`/changes/${id}`),
    enabled: enabled && Number.isInteger(id) && id > 0,
    retry: (count, error) => !(error instanceof ApiError && (error.status === 403 || error.status === 404)) && count < 2,
  });
}

/**
 * Checks whether the current user can replay a terminal session without hitting /recording
 * (which writes a replay audit entry). Unauthorized sessions answer 404 per server/internal/terminal/http.go.
 */
export async function checkSessionReplayAccess(sessionId: number): Promise<'allowed' | 'denied'> {
  if (!Number.isInteger(sessionId) || sessionId <= 0) return 'denied';
  try {
    const session = await api<TerminalSession>(`/terminal/sessions/${sessionId}`);
    return session.can_replay ? 'allowed' : 'denied';
  } catch (error) {
    if (error instanceof ApiError && (error.status === 403 || error.status === 404)) {
      return 'denied';
    }
    throw error;
  }
}
