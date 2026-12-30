import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../lib/api';

export type Unit = 'percent' | 'ratio' | 'state' | 'days' | 'seconds';
export type Targets = 'none' | 'units' | 'endpoints';
export type CheckStatus = 'pass' | 'warn' | 'fail' | 'nodata';
export type RunStatus = 'queued' | 'running' | 'done' | 'failed';

/** One check of the fixed catalog; its thresholds are fixed too (null where the check has none). */
export interface Check {
  id: string;
  unit: Unit;
  warn: number | null;
  fail: number | null;
  targets: Targets;
}

export interface TaskCheck {
  id: string;
  targets?: string[];
}

export interface Counts {
  pass: number;
  warn: number;
  fail: number;
  nodata: number;
}

/** Device outcomes are distinct from per-check threshold results. */
export interface RunProgress {
  requested: number;
  completed: number;
  covered: number;
  skipped: number;
  failed: number;
}

export interface Run {
  id: number;
  task_id: number;
  trigger: 'schedule' | 'manual';
  triggered_by: string;
  status: RunStatus;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
  counts: Counts;
  /** Unavailable before planning and for older runs. */
  progress?: RunProgress | null;
}

export interface Task {
  id: number;
  name: string;
  checks: TaskCheck[];
  /** Empty means every device. */
  device_ids: number[];
  interval_minutes: number;
  enabled: boolean;
  archived_at?: string | null;
  next_run_at: string | null;
  created_by: string;
  created_at: string;
  last_run: Run | null;
}

/** One measured thing. `value` is null when it could not be read (`error` says why); never 0 for missing. */
export interface Reading {
  target: string;
  value: number | null;
  text: string;
  error: string;
  status: CheckStatus;
}

export interface Result {
  id: number;
  device_id: number;
  device_name: string;
  check_id: string;
  status: CheckStatus;
  /** The same check on the same device in the task's previous finished run; '' when there was none. */
  previous_status: CheckStatus | '';
  unit: Unit;
  warn: number | null;
  fail: number | null;
  error_code: '' | 'device_offline' | 'edge_error' | (string & {});
  error_text: string;
  incident_id: number | null;
  readings: Reading[];
}

interface RunDetail {
  run: Run;
  task_name: string;
  previous_run_id: number | null;
  results: Result[];
}

export interface TaskInput {
  name: string;
  checks: TaskCheck[];
  device_ids: number[];
  interval_minutes: number;
  enabled: boolean;
}

/** The run has not finished yet: poll it. */
export const active = (run: Run | null | undefined) => !!run && (run.status === 'queued' || run.status === 'running');

const toInput = (task: Task): TaskInput => ({ name: task.name, checks: task.checks, device_ids: task.device_ids, interval_minutes: task.interval_minutes, enabled: task.enabled });

const tasksKey = ['inspections', 'tasks'];

export function useChecks() {
  return useQuery({ queryKey: ['inspections', 'checks'], queryFn: () => api<{ items: Check[] }>('/inspections/checks'), staleTime: Infinity });
}

interface InspectionTargets {
  items: { id: number; name: string; status: 'online' | 'offline' }[];
  next_after: number | null;
}

export function useInspectionTargets(after: number, search: string, enabled: boolean) {
  return useQuery({
    queryKey: ['devices', 'inspection-targets', after, search],
    queryFn: ({ signal }) => {
      const params = new URLSearchParams({ after: String(after), limit: '100' });
      if (search) params.set('q', search);
      return api<InspectionTargets>(`/devices/inspection-targets?${params}`, { signal });
    },
    enabled,
    staleTime: 15_000,
  });
}

export interface InspectionDailyStat {
  date: string;
  pass: number;
  warn: number;
  fail: number;
  nodata: number;
  runs: number;
  failed_runs: number;
}

export interface InspectionTaskRecentRun {
  id: number;
  status: RunStatus;
  pass: number;
  warn: number;
  fail: number;
  nodata: number;
  pass_rate: number | null;
  duration_ms: number | null;
  created_at: string;
}

export interface InspectionTaskStat {
  task_id: number;
  pass: number;
  warn: number;
  fail: number;
  nodata: number;
  pass_rate: number | null;
  recent_runs: InspectionTaskRecentRun[];
}

export interface InspectionStats {
  days: number;
  daily: InspectionDailyStat[];
  tasks: InspectionTaskStat[];
}

export function useInspectionStats(days: 14 | 30 = 14, enabled = true) {
  return useQuery({
    queryKey: ['inspections', 'stats', days],
    queryFn: () => api<InspectionStats>(`/inspections/stats?days=${days}`),
    enabled,
    placeholderData: keepPreviousData,
    staleTime: 60_000,
    retry: (count, error) => !(error instanceof ApiError && error.status === 404) && count < 2,
  });
}

/** The task list; every 2 s while one of them is running, every 15 s otherwise. */
export function useTasks() {
  return useQuery({
    queryKey: tasksKey,
    queryFn: () => api<{ items: Task[]; total: number }>('/inspections/tasks'),
    refetchInterval: query => (query.state.data?.items.some(task => active(task.last_run)) ? 2000 : 15_000),
  });
}

/** Archived tasks are absent from the list but still own their reports. */
export function useTask(taskID: number | null) {
  return useQuery({
    queryKey: [...tasksKey, taskID],
    queryFn: ({ signal }) => api<Task>(`/inspections/tasks/${taskID}`, { signal }),
    enabled: taskID !== null,
    retry: false,
    refetchInterval: query => active(query.state.data?.last_run) ? 2000 : false,
  });
}

export const runsPageSize = 20;

export function useRuns(taskID: number | null, page: number, poll: boolean) {
  return useQuery({
    queryKey: ['inspections', 'runs', taskID, page],
    queryFn: () => api<{ items: Run[]; total: number }>(`/inspections/tasks/${taskID}/runs?page=${page}&page_size=${runsPageSize}`),
    enabled: taskID !== null,
    placeholderData: (data, previous) => (previous?.queryKey[2] === taskID ? data : undefined),
    refetchInterval: poll ? 2000 : false,
  });
}

/** One run's report; polled every 2 s until it finishes. */
export function useRun(runID: number | null) {
  return useQuery({
    queryKey: ['inspections', 'run', runID],
    queryFn: () => api<RunDetail>(`/inspections/runs/${runID}`),
    enabled: runID !== null,
    placeholderData: (data, previous) => (previous?.queryKey[2] === runID ? data : undefined),
    retry: false,
    refetchInterval: query => (active(query.state.data?.run) ? 2000 : false),
  });
}

function useInspectionMutation<Input, Output>(request: (input: Input) => Promise<Output>) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: request,
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: tasksKey });
      void client.invalidateQueries({ queryKey: ['inspections', 'runs'] });
      void client.invalidateQueries({ queryKey: ['inspections', 'run'] });
      void client.invalidateQueries({ queryKey: ['inspections', 'stats'] });
    },
  });
}

export const useCreateTask = () => useInspectionMutation((input: TaskInput) => api<Task>('/inspections/tasks', { method: 'POST', body: input }));
export const useUpdateTask = (id: number) => useInspectionMutation((input: TaskInput) => api<Task>(`/inspections/tasks/${id}`, { method: 'PUT', body: input }));
export const useArchiveTask = (id: number) => useInspectionMutation(() => api<void>(`/inspections/tasks/${id}`, { method: 'DELETE' }));
export const useRunTask = () => useInspectionMutation((id: number) => api<Run>(`/inspections/tasks/${id}/run`, { method: 'POST', body: {} }));
export const useConvert = (resultID: number) => useInspectionMutation(() => api<{ incident_id: number }>(`/inspections/results/${resultID}/incident`, { method: 'POST', body: {} }));

/** Turns a task on or off. The switch moves at once; a failure puts it back. */
export function useToggleTask() {
  const client = useQueryClient();
  type List = { items: Task[]; total: number };
  return useMutation({
    // A device page cannot prove a target was removed. Only an explicit edit changes scope.
    mutationFn: ({ task, enabled }: { task: Task; enabled: boolean }) =>
      api<Task>(`/inspections/tasks/${task.id}`, { method: 'PUT', body: { ...toInput(task), enabled } }),
    onMutate: async ({ task, enabled }) => {
      await client.cancelQueries({ queryKey: tasksKey });
      const before = client.getQueryData<List>(tasksKey);
      client.setQueryData<List>(tasksKey, list => list && { ...list, items: list.items.map(item => (item.id === task.id ? { ...item, enabled } : item)) });
      return { before };
    },
    onError: (_error, _input, context) => { if (context?.before) client.setQueryData(tasksKey, context.before); },
    onSettled: () => client.invalidateQueries({ queryKey: tasksKey }),
  });
}
