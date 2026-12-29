import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError, apiWithStatus } from '../../lib/api';
import type { CatalogAction } from '../actions/api';
import type { DeliveryState } from '../notify/api';
import type { Coded } from '../../lib/coded';

export type TriggerType = 'manual' | 'incident' | 'schedule';
export type IncidentEvent = 'created' | 'reopened' | 'resolved';
export type StepType = 'query' | 'condition' | 'ai' | 'page' | 'notify' | 'propose' | 'wait';
export type ConditionOp = 'eq' | 'ne' | 'contains' | 'not_contains' | 'gt' | 'lt' | 'empty' | 'not_empty';

export interface Position {
  x: number;
  y: number;
}

/** What starts a run. Only the fields of its type are read. */
export interface Trigger {
  type: TriggerType;
  inputs?: string[];
  events?: IncidentEvent[];
  /** P1..P4; empty means all. */
  severities?: string[];
  /** Empty means all. */
  services?: string[];
  interval_minutes?: number;
  /** Standard 5-field cron expression (mutually exclusive with interval_minutes). */
  cron?: string;
  /** Optional IANA timezone for schedule triggers (defaults to site timezone / UTC). */
  timezone?: string;
  position: Position;
}

export interface QueryConfig { tool: string; args: Record<string, unknown> }
export interface ConditionConfig { left: string; op: ConditionOp; right: string }
export interface AIPageConfig { template_key?: string }
export interface AIConfig { prompt: string; skill?: string; page?: AIPageConfig }
export interface PageBinding { ref: string; pick?: string }
export interface PageConfig { template_key: string; bindings: Record<string, PageBinding> }
/** `channel_id` 0 is every enabled channel. */
export interface NotifyConfig { channel_id: number; title: string; text: string }
/** Catalog actions target a device or a reference to one. MCP proposals target a write tool. */
export interface ProposeConfig {
  action: string;
  device_id?: number | string;
  params?: Record<string, string>;
  mcp_tool?: string;
  /** Omitted for viewers, whose reason is also empty. */
  mcp_arguments?: Record<string, unknown>;
  reason: string;
}
export interface WaitConfig { seconds: number }

export interface RetryPolicy {
  max_attempts: number;
  backoff_seconds: number;
}

export type OnErrorPolicy = '' | 'fail' | 'continue';
export type JoinMode = '' | 'all' | 'any';

export interface CanvasNote {
  id: string;
  title?: string;
  text?: string;
  x: number;
  y: number;
  width: number;
  height: number;
  color?: string;
}

interface StepBase {
  id: string;
  name: string;
  /** Absent or 0: the default of the type. */
  timeout_seconds?: number;
  retry?: RetryPolicy;
  on_error?: OnErrorPolicy;
  join_mode?: JoinMode;
  position: Position;
}

export type Step = StepBase & (
  | { type: 'query'; config: QueryConfig }
  | { type: 'condition'; config: ConditionConfig }
  | { type: 'ai'; config: AIConfig }
  | { type: 'page'; config: PageConfig }
  | { type: 'notify'; config: NotifyConfig }
  | { type: 'propose'; config: ProposeConfig }
  | { type: 'wait'; config: WaitConfig }
);
export type StepOf<T extends StepType> = Extract<Step, { type: T }>;

export interface Edge {
  /** 'trigger' or a step id. */
  from: string;
  to: string;
  /** Exactly on the edges that leave a condition. */
  branch?: 'true' | 'false';
}

export interface Definition {
  trigger: Trigger;
  steps: Step[];
  edges: Edge[];
  notes?: CanvasNote[];
  max_concurrent?: number;
  dedupe_minutes?: number;
}

export type RunStatus = 'queued' | 'running' | 'waiting' | 'succeeded' | 'failed' | 'interrupted' | 'skipped' | 'cancelled';
export type StepStatus = 'pending' | 'running' | 'succeeded' | 'failed' | 'skipped' | 'waiting_approval' | 'unknown';

export interface Workflow {
  id: number;
  name: string;
  description: string;
  enabled: boolean;
  enabled_by: string;
  version: number;
  trigger: Trigger;
  step_count: number;
  next_run_at: string | null;
  last_run: { id: number; status: RunStatus; created_at: string } | null;
  created_by: string;
  updated_by: string;
  created_at: string;
  updated_at: string;
  preset_key?: string;
  definition?: Definition;
}

export interface RunStep {
  step_id: string;
  type: StepType;
  name: string;
  status: StepStatus;
  attempt?: number;
  duration_ms?: number;
  input: unknown;
  output: unknown;
  output_truncated: boolean;
  reason_code: string;
  reason_params: Record<string, unknown> | null;
  started_at: string | null;
  finished_at: string | null;
}

export interface Run {
  id: number;
  workflow_id: number;
  workflow_name: string;
  version: number;
  trigger_kind: string;
  trigger: { type?: string; event?: string; by?: string; inputs?: Record<string, string>; incident?: Record<string, unknown> } | null;
  status: RunStatus;
  reason_code: string;
  reason_params: Record<string, unknown> | null;
  triggered_by: string;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
  definition?: Definition;
  steps?: RunStep[];
}

/** A JSON Schema, as far as the query form reads it. */
export interface Schema {
  type?: string | string[];
  description?: string;
  enum?: unknown[];
  items?: Schema;
  properties?: Record<string, Schema>;
  required?: string[];
  minimum?: number;
  maximum?: number;
}

export interface Tool { name: string; description: string; schema: Schema }
export interface Channel { id: number; name: string; kind: string; enabled: boolean }
/** What a skill asks for that a workflow step cannot give it (skills.Gap), worded from "skillGap.<code>". */
export type SkillGap = Coded;
export interface Catalog { tools: Tool[]; actions: CatalogAction[]; channels: Channel[]; skill_gaps?: Record<string, SkillGap[]> }

/** One thing wrong with a definition; `step` '' is the trigger or the graph as a whole. */
export interface Issue { step: string; field?: string; code: string; hint?: string }

export interface Version { version: number; created_by: string; created_at: string; definition?: Definition }

export interface WorkflowInput {
  name: string;
  description: string;
  definition: Definition;
  /** Saving a changed definition of an enabled workflow: keep it enabled (on the saver's name) or turn the trigger off. */
  keep_enabled?: boolean;
  /** The saved state the draft was taken from; a save over a newer one is refused (workflows.version_conflict). */
  version?: number;
  updated_at?: string;
}

/** A built-in example to start a new workflow from, in the interface language. */
export interface Template { key: string; name: string; description: string; definition: Definition; can_enable?: boolean }

/** The run has not ended: poll it. */
export const runActive = (status: RunStatus | undefined) => status === 'queued' || status === 'running' || status === 'waiting';

export const listKey = ['workflows', 'list'];

/** The list; every 2 s while one of the latest runs is moving, every 15 s otherwise. */
export interface WorkflowDailyStat {
  date: string;
  succeeded: number;
  failed: number;
  interrupted: number;
  cancelled: number;
  skipped: number;
  active: number;
  manual: number;
  incident: number;
  schedule: number;
}

export interface WorkflowRecentRunBrief {
  id: number;
  status: RunStatus;
  created_at: string;
}

export interface WorkflowStatEntry {
  workflow_id: number;
  recent_runs: WorkflowRecentRunBrief[];
}

export interface WorkflowStats {
  days: number;
  daily: WorkflowDailyStat[];
  workflows: WorkflowStatEntry[];
}

export function useWorkflowStats(days: 14 | 30 = 14, enabled = true) {
  return useQuery({
    queryKey: ['workflows', 'stats', days],
    queryFn: () => api<WorkflowStats>(`/workflows/stats?days=${days}`),
    enabled,
    placeholderData: keepPreviousData,
    staleTime: 60_000,
    retry: (count, error) => !(error instanceof ApiError && error.status === 404) && count < 2,
  });
}

export function useWorkflows() {
  return useQuery({
    queryKey: listKey,
    retry: false,
    queryFn: () => api<{ items: Workflow[]; total: number }>('/workflows'),
    refetchInterval: query => (query.state.data?.items.some(item => item.last_run && (item.last_run.status === 'queued' || item.last_run.status === 'running')) ? 2000 : 15_000),
  });
}

export function useWorkflow(id: number | null) {
  return useQuery({
    queryKey: ['workflows', 'one', id],
    queryFn: () => api<Workflow>(`/workflows/${id}`),
    enabled: id !== null,
    retry: false,
  });
}

/** The examples a new workflow can start from, in the language the console is showing. */
export function useTemplates(lang: string) {
  return useQuery({
    queryKey: ['workflows', 'templates', lang],
    queryFn: () => api<{ items: Template[]; total: number }>(`/workflows/templates?lang=${encodeURIComponent(lang)}`),
    staleTime: Infinity,
  });
}

/** A run found by its id alone (without steps), for following a link from elsewhere (an approval). */
export function useWorkflowRun(runID: number | null) {
  return useQuery({
    queryKey: ['workflows', 'run-ref', runID],
    queryFn: () => api<Run>(`/workflow-runs/${runID}`),
    enabled: runID !== null,
    retry: false,
    staleTime: 60_000,
  });
}

export function useCatalog() {
  return useQuery({ queryKey: ['workflows', 'catalog'], queryFn: () => api<Catalog>('/workflows/catalog'), staleTime: 60_000 });
}

/** The saved versions, newest first; asked for only while the list is open. */
export function useVersions(id: number | null, open: boolean) {
  return useQuery({
    queryKey: ['workflows', 'versions', id],
    queryFn: () => api<{ items: Version[]; total: number }>(`/workflows/${id}/versions`),
    enabled: id !== null && open,
  });
}

export function useVersion(id: number, version: number | null) {
  return useQuery({
    queryKey: ['workflows', 'version', id, version],
    queryFn: () => api<Version>(`/workflows/${id}/versions/${version}`),
    enabled: version !== null,
    staleTime: Infinity,
  });
}

export const runsPageSize = 50;

/** One page of a workflow's runs, newest first; every 2 s while one of them is moving. Turning a page keeps the last one up meanwhile; another workflow does not. */
export function useRuns(id: number | null, open: boolean, page: number) {
  return useQuery({
    queryKey: ['workflows', 'runs', id, page],
    queryFn: () => api<{ items: Run[]; total: number }>(`/workflows/${id}/runs?limit=${runsPageSize}&offset=${(page - 1) * runsPageSize}`),
    enabled: id !== null && open,
    retry: false,
    placeholderData: (previous, previousQuery) => (previousQuery?.queryKey[2] === id ? previous : undefined),
    refetchInterval: query => (query.state.data?.items.some(run => runActive(run.status)) ? 2000 : 15_000),
  });
}

export function stepDeliveries(step: RunStep | undefined): DeliveryState[] {
  if (step?.type !== 'notify') return [];
  const deliveries = (step.output as { deliveries?: unknown } | null)?.deliveries;
  return Array.isArray(deliveries) ? deliveries : [];
}

/** A send can outlive the run. Its claim lasts 70 s, including the receipt write. */
export function runPollInterval(run: Run | undefined): number | false {
  if (runActive(run?.status)) return 2000;
  if (!run?.finished_at) return false;
  const age = Date.now() - Date.parse(run.finished_at);
  if (!(age >= 0 && age < 70_000)) return false;
  return run.steps?.some(step => stepDeliveries(step).some(d => d.error_code === 'notify.delivery_unknown')) ? 5000 : false;
}

export function useRun(id: number, runID: number) {
  return useQuery({
    queryKey: ['workflows', 'run', id, runID],
    queryFn: () => api<Run>(`/workflows/${id}/runs/${runID}`),
    retry: false,
    refetchInterval: query => runPollInterval(query.state.data),
  });
}

function useWorkflowMutation<Input, Output>(request: (input: Input) => Promise<Output>) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: request,
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['nav', 'counts'] });
      return Promise.all([
        client.invalidateQueries({ queryKey: listKey }),
        client.invalidateQueries({ queryKey: ['workflows', 'one'] }),
        client.invalidateQueries({ queryKey: ['workflows', 'versions'] }),
        client.invalidateQueries({ queryKey: ['workflows', 'runs'] }),
        client.invalidateQueries({ queryKey: ['workflows', 'run'] }),
        client.invalidateQueries({ queryKey: ['workflows', 'run-ref'] }),
        client.invalidateQueries({ queryKey: ['workflows', 'stats'] }),
      ]);
    },
  });
}

export const useCreateWorkflow = () => useWorkflowMutation((input: WorkflowInput) => api<Workflow>('/workflows', { method: 'POST', body: input }));
export const useEnableTemplate = () =>
  useWorkflowMutation(({ key, lang }: { key: string; lang: string }) =>
    apiWithStatus<Workflow>(`/workflows/templates/${encodeURIComponent(key)}/enable?lang=${encodeURIComponent(lang)}`, { method: 'POST', body: {} }),
  );
export const useSaveWorkflow = (id: number | null) => useWorkflowMutation((input: WorkflowInput) => api<Workflow>(`/workflows/${id}`, { method: 'PUT', body: input }));
export const useDeleteWorkflow = () => useWorkflowMutation((id: number) => api<void>(`/workflows/${id}`, { method: 'DELETE' }));
export const useCancelRun = (id: number) => useWorkflowMutation((runID: number) => api<Run>(`/workflows/${id}/runs/${runID}/cancel`, { method: 'POST', body: {} }));
export interface ManualRunInput { version: number; inputs: Record<string, string>; incident_id?: number }
export const useStartRun = (id: number | null) =>
  useWorkflowMutation((input: ManualRunInput) => api<Run>(`/workflows/${id}/runs`, { method: 'POST', body: input }));

export interface CronPreviewRequest {
  cron: string;
  timezone?: string;
  count?: number;
}

export interface CronPreviewResponse {
  valid: boolean;
  timezone?: string;
  next_runs: string[];
  error?: string;
}

export interface TestUpstreamOutput {
  status: string;
  output: unknown;
  error?: string;
}

export interface SchemaPath {
  path: string;
  type: string;
  sample: string;
}

export interface TestStepRequest {
  step: Step;
  trigger?: unknown;
  upstream_outputs?: Record<string, TestUpstreamOutput>;
  definition?: Definition;
}

export interface TestStepResponse {
  status: StepStatus | string;
  input: unknown;
  output: unknown;
  duration_ms: number;
  reason_code?: string;
  reason_params?: Record<string, unknown>;
  schema_paths: SchemaPath[];
}

export interface CopilotRequest {
  prompt: string;
  current_definition?: Definition;
  language?: string;
}

export interface CopilotResponse {
  name: string;
  description: string;
  summary: string;
  definition: Definition;
  issues: Issue[];
}

export function previewCron(input: CronPreviewRequest) {
  return api<CronPreviewResponse>('/workflows/cron/preview', { method: 'POST', body: input });
}

export function useCronPreview() {
  return useMutation({
    mutationFn: (input: CronPreviewRequest) => previewCron(input),
  });
}

export function useTestStep() {
  return useMutation({
    mutationFn: (input: TestStepRequest) => api<TestStepResponse>('/workflows/test-step', { method: 'POST', body: input }),
  });
}

export function useWorkflowCopilot() {
  return useMutation({
    mutationFn: (input: CopilotRequest) => api<CopilotResponse>('/workflows/copilot', { method: 'POST', body: input }),
  });
}

/**
 * Turns a trigger on or off. Turning it on names the version that was shown to the person, so a
 * newer save cannot slip in unseen (409 version_conflict). The switch moves at once; a failure puts it back.
 */
export function useSetEnabled() {
  const client = useQueryClient();
  type List = { items: Workflow[]; total: number };
  return useMutation({
    mutationFn: ({ id, enabled, version }: { id: number; enabled: boolean; version: number }) => api<Workflow>(`/workflows/${id}/enabled`, { method: 'POST', body: { enabled, version } }),
    onMutate: async ({ id, enabled }) => {
      await client.cancelQueries({ queryKey: listKey });
      const before = client.getQueryData<List>(listKey);
      client.setQueryData<List>(listKey, list => list && { ...list, items: list.items.map(item => (item.id === id ? { ...item, enabled } : item)) });
      return { before };
    },
    onError: (_error, _input, context) => { if (context?.before) client.setQueryData(listKey, context.before); },
    onSuccess: workflow => {
      client.setQueryData<Workflow>(['workflows', 'one', workflow.id], current => (current ? { ...current, ...workflow, definition: workflow.definition ?? current.definition } : current));
    },
    onSettled: () => client.invalidateQueries({ queryKey: listKey }),
  });
}
