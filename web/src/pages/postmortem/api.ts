import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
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

export interface Observation {
  ends_at: string;
  finished: boolean;
  count: number;
  latest_at?: string;
  review_due: boolean;
  review_overdue: boolean;
  recurrences: { episode_id: number; episode_number: number; started_at: string; ended_at: string | null }[];
}

export interface ActionReview {
  text: string;
  evidence: string;
  completed_at: string | null;
  observation_days: number;
  effect: 'effective' | 'ineffective' | 'inconclusive';
  effect_note: string;
  reviewed_at: string | null;
  reviewed_by: string;
}

export interface ActionItem {
  id?: string;
  owner_kind?: 'user' | 'team' | '';
  owner_user_id?: number;
  completed_at?: string;
  observation_days?: number;
  effect?: ActionReview['effect'] | '';
  review_history?: ActionReview[];
  effect_note?: string;
  reviewed_at?: string;
  reviewed_by?: string;
  text: string;
  type?: ActionItemType | '';
  owner: string;
  due?: string;
  status: 'open' | 'done';
  evidence?: string;
}

export interface ActionRow extends Pick<HistoryItem, 'incident_id' | 'postmortem_id' | 'title' | 'service'> {
  episode_id: number | null;
  episode_number: number | null;
  item: ActionItem;
  observation?: Observation;
  overdue: boolean;
  due_soon: boolean;
}

export function useActionOwners() {
  return useQuery({
    queryKey: ['postmortems', 'action-owners'],
    queryFn: () => api<{ items: { id: number; username: string }[] }>('/postmortems/action-owners'),
    staleTime: 60_000,
    retry: false,
  });
}

export const actionPageSize = 50;

interface ActionFilter {
  status: string;
  owner: string;
  page: number;
  service?: string;
  dateField?: string;
  dateFrom?: string;
  dateTo?: string;
  exactOwner?: boolean;
  ownerKind?: string;
  ownerUserId?: string;
  userId?: number;
}

export interface ActionSummary {
  total: number;
  review_due: number;
  review_overdue: number;
  recurring: number;
  unavailable: number;
  effective: number;
  ineffective: number;
  inconclusive: number;
}

export function useActionItems(filter: ActionFilter, enabled: boolean) {
  return useQuery({
    queryKey: ['postmortems', 'action-items', filter] as const,
    queryFn: () => {
      const params = new URLSearchParams({ offset: String((filter.page - 1) * actionPageSize) });
      if (filter.status) params.set('status', filter.status);
      if (filter.owner) params.set('owner', filter.owner);
      if (filter.exactOwner) params.set('owner_exact', 'true');
      if (filter.ownerKind) params.set('owner_kind', filter.ownerKind);
      if (filter.ownerUserId) params.set('owner_user_id', filter.ownerUserId);
      if (filter.service) params.set('service', filter.service);
      if (filter.dateField) params.set('date_field', filter.dateField);
      if (filter.dateFrom) params.set('date_from', filter.dateFrom);
      if (filter.dateTo) params.set('date_to', filter.dateTo);
      return api<{ items: ActionRow[]; total: number; summary: ActionSummary }>(`/postmortems/action-items?${params}`);
    },
    enabled,
    // Keep the page stable while paging, but never show another owner's rows under a new filter.
    placeholderData: (data, previous) => {
      const last = previous?.queryKey[2];
      return last && last.status === filter.status && last.owner === filter.owner &&
        last.dateField === filter.dateField && last.dateFrom === filter.dateFrom && last.dateTo === filter.dateTo &&
        last.exactOwner === filter.exactOwner && last.userId === filter.userId && last.service === filter.service &&
        last.ownerKind === filter.ownerKind && last.ownerUserId === filter.ownerUserId ? data : undefined;
    },
    refetchInterval: 60_000,
    retry: false,
  });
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

export interface EpisodeSummary {
  episode_id: number | null;
  episode_number: number | null;
  started_at: string | null;
  ended_at: string | null;
  postmortem_id: number | null;
  status: PostmortemStatus | null;
}

export interface HistoryItem {
  incident_id: number;
  postmortem_id: number;
  episode_id: number;
  episode_number: number;
  same_incident: boolean;
  service: string;
  title: string;
  started_at: string;
  root_cause: string;
  action_items: ActionItem[];
  case: PostmortemView['case'];
}

export interface PostmortemView {
  observations?: Record<string, Observation>;
  history: HistoryItem[];
  selected_episode_id: number | null;
  episodes: EpisodeSummary[];
  postmortem: Postmortem | null;
  /** Latest incident episode observed by this reader, regardless of the reviewed episode. */
  latest_episode_id: number;
  /** The event is over and this selection can be reviewed. Unassigned history is read-only. */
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

export function postmortemPath(incidentId: number, id?: number) {
  return `/incidents/${incidentId}?tab=postmortem${id ? `&postmortem_id=${id}` : ''}`;
}

export function reviewSelection(params: URLSearchParams) {
  const selection = new URLSearchParams();
  for (const name of ['episode_id', 'postmortem_id']) {
    for (const value of params.getAll(name)) selection.append(name, value);
  }
  return selection.toString();
}

export function episodeSelection(episode: EpisodeSummary) {
  return episode.episode_id === null ? `postmortem_id=${episode.postmortem_id}` : `episode_id=${episode.episode_id}`;
}

const viewKey = (incidentId: number, selection = '') =>
  ['postmortems', 'incident', incidentId, ...(selection ? [selection] : [])];

const fetchView = (incidentId: number, selection: string) =>
  api<PostmortemView>(`/postmortems/incident/${incidentId}${selection ? '?' + selection : ''}`);

export function usePostmortemView(incidentId: number, selection: string, enabled = true) {
  const client = useQueryClient();
  return useQuery({
    queryKey: viewKey(incidentId, selection),
    initialData: () => {
      const latest = client.getQueryData<PostmortemView>(viewKey(incidentId));
      return latest?.postmortem && selection === `postmortem_id=${latest.postmortem.id}` ? latest : undefined;
    },
    queryFn: () => fetchView(incidentId, selection),
    enabled: enabled && incidentId > 0,
    retry: false,
  });
}

/** Reload the reviewed record even if the incident has reopened since the editor loaded. */
export function useReloadPostmortem(incidentId: number, id: number) {
  const client = useQueryClient();
  return async () => {
    const view = await fetchView(incidentId, `postmortem_id=${id}`);
    client.setQueriesData<PostmortemView>({ queryKey: viewKey(incidentId) }, old => old?.postmortem?.id === id ? view : old);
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
      const result = await api<{ items: { incident_id: number; postmortem_id: number; status: PostmortemStatus; previous: boolean }[] }>(`/postmortems/status?incident_ids=${ids.join(',')}`);
      return new Map(result.items.map(item => [item.incident_id, item]));
    },
    enabled: ids.length > 0,
    placeholderData: keepPreviousData,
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
      // A late response belongs only to the record it wrote. Other rounds refresh their marks.
      const key = viewKey(incidentId);
      const id = view.postmortem?.id;
      client.setQueriesData<PostmortemView>({ queryKey: key }, old =>
        old && (old.postmortem?.id === id || (!old.postmortem && old.selected_episode_id === view.selected_episode_id)) ? view : old);
      // Another incident's history can point to this review and its case.
      void client.invalidateQueries({ queryKey: ['postmortems', 'incident'], predicate: query =>
        query.queryKey[2] === incidentId || !!(query.state.data as PostmortemView | undefined)?.history?.some(item => item.postmortem_id === id),
      });
      void client.invalidateQueries({ queryKey: ['postmortems', 'status'] });
      void client.invalidateQueries({ queryKey: ['postmortems', 'action-items'] });
      void client.invalidateQueries({ queryKey: ['knowledge'] });
    },
  });
}

export function useCreatePostmortem(incidentId: number) {
  return useViewMutation<Pick<PostmortemView, 'latest_episode_id' | 'selected_episode_id'>>(incidentId, view =>
    api<PostmortemView>('/postmortems', {
      method: 'POST',
      body: { incident_id: incidentId, latest_episode_id: view.latest_episode_id, episode_id: view.selected_episode_id },
    }));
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
