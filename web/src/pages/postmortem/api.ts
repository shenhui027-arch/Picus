import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../lib/api';

export type PostmortemStatus = 'draft' | 'confirmed';
export type AiField = 'summary' | 'root_cause' | 'lessons';

export const TIMELINE_PHASES = [
  'onset',
  'detect',
  'diagnose',
  'mitigate',
  'recover',
  'review',
] as const;
export type TimelinePhase = (typeof TIMELINE_PHASES)[number];

export const ACTION_ITEM_TYPES = [
  'prevent',
  'mitigate',
  'detect',
  'process',
] as const;
export type ActionItemType = (typeof ACTION_ITEM_TYPES)[number];

export interface TimelineItem {
  at: string;
  text: string;
  /** Who wrote the line, kept apart from its text. */
  actor?: string;
  /** Which incident stage this event belongs to. */
  phase?: TimelinePhase | '';
  /** Origin of this entry (alert, system, human, ai, etc.). */
  source?: string;
  /** The text was cut to fit. */
  truncated?: boolean;
  /** A placeholder for this many lines left out of a long history; it has no text. */
  omitted?: number;
}

export interface ActionItem {
  text: string;
  type?: ActionItemType | '';
  owner: string;
  due?: string;
  status: 'open' | 'done';
}

export interface Durations {
  episode_number: number;
  episode_count: number;
  incident_span_seconds: number | null;
  onset_at: string | null;
  detected_at: string;
  recovered_at: string | null;
  duration_seconds: number | null;
  duration_from: 'onset' | 'detected' | '';
  detect_seconds: number | null;
  recover_seconds: number | null;
}

export interface PageRef {
  page_id: number;
  version: number;
}

export interface Postmortem {
  id: number;
  incident_id: number;
  episode_id: number | null;
  status: PostmortemStatus;
  /** Bumped on every write; a save or step sends the one it read, and a stale one is refused. */
  version: number;
  summary: string;
  services: string[];
  timeline: TimelineItem[];
  root_cause: string;
  lessons: string;
  action_items: ActionItem[];
  /** Fields whose text came from AI and nobody has changed since. */
  ai_fields: AiField[];
  created_by_name: string;
  created_at: string;
  updated_by_name: string;
  updated_at: string;
  confirmed_by_name: string;
  confirmed_at: string | null;
}

/** The body of a save: the whole editable part, replaced at once. */
export type Editable = Pick<Postmortem, 'summary' | 'services' | 'timeline' | 'root_cause' | 'lessons' | 'action_items' | 'ai_fields'>;

export interface DisposalAction {
  id: number;
  action: string;
  title: string;
  device_name: string;
  status: string;
  source: string;
  requested_by_name: string;
  decided_by_name: string;
  created_at: string;
  finished_at: string | null;
}

export interface DisposalRun {
  id: number;
  workflow_id: number;
  workflow_name: string;
  status: string;
  trigger_kind: string;
  triggered_by: string;
  created_at: string;
  finished_at: string | null;
}

export interface PostmortemView {
  postmortem: Postmortem | null;
  /** Latest incident episode observed by this reader, regardless of the reviewed episode. */
  latest_episode_id: number;
  /** The incident is resolved or closed, so a postmortem may be started. False with a postmortem present: the incident was reopened. */
  eligible: boolean;
  impact: { started_at: string; ended_at: string | null; duration_seconds: number | null };
  durations: Durations | null;
  page: PageRef | null;
  /** no_fault is set instead of root_cause when the investigation found the alert reflects no fault. */
  investigation: { report_id: number; status: string; root_cause: string; no_fault?: string; object: string; model_name: string } | null;
  disposal: { actions: DisposalAction[] | null; workflow_runs: DisposalRun[] | null };
  case: { document_id: number; title: string; saved_at: string; stale: boolean } | null;
  ai: { model_configured: boolean };
}

const viewKey = (incidentId: number) => ['postmortems', 'incident', incidentId];

const fetchView = (incidentId: number) => api<PostmortemView>(`/postmortems/incident/${incidentId}`);

export function usePostmortemView(incidentId: number, enabled = true) {
  return useQuery({
    queryKey: viewKey(incidentId),
    queryFn: () => fetchView(incidentId),
    enabled: enabled && incidentId > 0,
    retry: false,
  });
}

/** Fetches the view afresh, ignoring the cache, and puts it there. */
export function useReloadPostmortem(incidentId: number) {
  const client = useQueryClient();
  return async () => {
    const view = await fetchView(incidentId);
    client.setQueryData(viewKey(incidentId), view);
    void client.invalidateQueries({ queryKey: ['postmortems', 'status'] });
    return view;
  };
}

/** Which of these incidents have a postmortem, and in what state; for the marks on the incident list. */
export function usePostmortemStatuses(incidentIds: number[]) {
  const ids = [...new Set(incidentIds)].slice(0, 100).sort((a, b) => a - b);
  return useQuery({
    queryKey: ['postmortems', 'status', ids],
    queryFn: async () => {
      const result = await api<{ items: { incident_id: number; status: PostmortemStatus; previous: boolean }[] }>(`/postmortems/status?incident_ids=${ids.join(',')}`);
      return new Map(result.items.map(item => [item.incident_id, item]));
    },
    enabled: ids.length > 0,
    staleTime: 15_000,
    refetchInterval: 15_000,
    retry: false,
  });
}

/** Every write answers with the whole view; it replaces the cached one, and the list marks refresh. */
function useViewMutation<T>(incidentId: number, request: (input: T) => Promise<PostmortemView>) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: request,
    onError: error => {
      if (error instanceof ApiError && error.status === 409) {
        void client.invalidateQueries({ queryKey: viewKey(incidentId) });
        void client.invalidateQueries({ queryKey: ['postmortems', 'status'] });
      }
    },
    onSuccess: view => {
      client.setQueryData(viewKey(incidentId), view);
      void client.invalidateQueries({ queryKey: ['postmortems', 'status'] });
      void client.invalidateQueries({ queryKey: ['knowledge'] });
    },
  });
}

export function useCreatePostmortem(incidentId: number) {
  return useViewMutation<number>(incidentId, latestEpisodeId => api<PostmortemView>('/postmortems', { method: 'POST', body: { incident_id: incidentId, latest_episode_id: latestEpisodeId } }));
}

export function useSavePostmortem(incidentId: number) {
  return useViewMutation<{ id: number; body: Editable & { version: number } }>(incidentId, ({ id, body }) => api<PostmortemView>(`/postmortems/${id}`, { method: 'PUT', body }));
}

/** Every step acts on the reviewed revision. Confirmation also acknowledges the latest episode. */
export function usePostmortemStep(incidentId: number, step: 'confirm' | 'draft' | 'case') {
  return useViewMutation<{ id: number; version: number; latestEpisodeId: number }>(incidentId, ({ id, version, latestEpisodeId }) =>
    api<PostmortemView>(`/postmortems/${id}/${step}`, {
      method: 'POST', body: step === 'confirm' ? { version, latest_episode_id: latestEpisodeId } : { version },
    }));
}
