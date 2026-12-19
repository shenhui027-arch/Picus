import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../lib/api';

export type Risk = 'low' | 'medium' | 'high';
export type ParamKind = 'unit' | 'path' | 'int';
/** `unknown`: the request reached the device but no answer came back, so it may or may not have run. */
export type RequestStatus = 'pending' | 'approved' | 'running' | 'succeeded' | 'failed' | 'unknown' | 'rejected' | 'expired' | 'cancelled';
export type Source = 'manual' | 'incident' | 'ai' | 'workflow' | 'change_run' | 'managed';
/** `waiting`: what the signed-in user asked for that still waits for someone else to decide. */
export type Scope = 'todo' | 'waiting' | 'mine' | 'all';
export type ApprovalType = 'all' | 'action' | 'managed';

export interface ChangeGroupItem {
  step_id: number;
  device_id: number;
  device_name: string;
  seq: number;
  action: string;
}

export interface ChangeView {
  run_id: number;
  step_id?: number;
  skill_name: string;
  revision: number;
  content_digest: string;
  role?: string;
  seq?: number;
  direction?: 'forward' | 'rollback' | string;
  attempt?: number;
  from_version: string;
  to_version: string;
  classes?: string[];
  precheck?: Record<string, unknown>;
  rollback?: string;
  group?: ChangeGroupItem[];
}

/** One thing an action does on the host: a program run without a shell (`exec`), or an operation the Edge implements itself (`builtin` with `args`). */
export interface Step {
  exec?: string[];
  builtin?: string;
  args?: Record<string, string>;
}

export interface ActionParam {
  name: string;
  kind: ParamKind;
  required: boolean;
  min?: number;
  max?: number;
}

/** One entry of the fixed action catalog. Its name, impact and undo text are translated by id. */
export interface CatalogAction {
  id: string;
  risk: Risk;
  timeout_seconds: number;
  params: ActionParam[];
}

/** The external-service call behind an `mcp.call` request. */
export interface McpCall {
  server_id: number;
  server: string;
  tool: string;
  /** The tool's own description, plain text. */
  description: string;
  /** The full arguments; values that look like credentials are already `***`. Null for viewers. */
  arguments: unknown;
  definition_hash: string;
}

/** An action someone asked to run on a device, and where it is on its way from request to result. */
export interface ActionRequest {
  id: number;
  action: string;
  params: Record<string, string>;
  /** Exactly what will be done, frozen when the request was filed. */
  steps: Step[];
  risk: Risk;
  device_id: number;
  device_name: string;
  reason: string;
  /** The whole reason of an AI proposal whose reason was cut to fit (`reason` then ends in "…"). */
  reason_full?: string;
  source: Source;
  incident_id: number | null;
  requested_by: string;
  /** Empty for the AI, whose name the console translates. */
  requested_by_name: string;
  /** Where an automatic request came from: a conversation or an automatic investigation (AI), a workflow run (`origin_id` is the run), or a change run; '' for a person. */
  origin_kind: '' | 'conversation' | 'investigation' | 'workflow' | 'change_run';
  origin_id: number | null;
  /** For a workflow's request: who wrote the definition that filed it (a username; may be empty). */
  origin_author?: string;
  status: RequestStatus;
  decided_by: string;
  decided_by_name: string;
  /** Decided by its own requester (or the author of the workflow that filed it), which the site allows. */
  self_approval: boolean;
  decided_at: string | null;
  decision_note: string;
  created_at: string;
  expires_at?: string;
  /** Once approved: the run has to start before this, or the request expires. */
  execute_by: string | null;
  started_at: string | null;
  finished_at: string | null;
  exit_code: number | null;
  /** Empty in list responses, and for viewers (then `output_hidden`). */
  output: string;
  output_hidden?: boolean;
  /** True when the signed-in user may not read why an external call was proposed (below operator). */
  reason_hidden?: boolean;
  output_truncated: boolean;
  error_code: '' | 'device_offline' | 'timeout' | 'edge_refused' | 'exit_nonzero' | 'unit_not_authorized' | 'no_answer' | 'interrupted' | 'execute_deadline' | (string & {});
  /** Only what the Edge sent: for `edge_refused` a code such as "unit_not_allowed" or "invalid_params:dir". */
  error_text: string;
  /** Only on an `mcp.call` request (a tool of an external MCP service; no device, no steps). */
  mcp?: McpCall;
  /** Present on `source === 'change_run'` requests. */
  change?: ChangeView;
  can_decide: boolean;
  can_cancel: boolean;
  /** A terminal request whose window is active: the requester may open the workspace. */
  can_open: boolean;
  /** Pending, and nobody but its requester could decide it: no other enabled operator or admin. */
  no_approver?: boolean;
  /** A terminal request once decided: whether its sessions are recorded (always, for windows approved since recording stopped being a choice). */
  record?: boolean;
  /** A decided terminal request: at most this many file transfers in the window; null = unlimited. */
  max_transfers?: number | null;
  /** A decided terminal request: what the approver granted (root, and each direction of file transfer). */
  granted_root?: boolean;
  granted_upload?: boolean;
  granted_download?: boolean;
}

/** What the approver of a terminal request chose; a field left out takes what was asked. */
export interface TerminalChoice {
  root?: boolean;
  minutes?: number;
  upload?: boolean;
  download?: boolean;
  max_transfers?: number;
}

interface ApprovalList {
  items: ActionRequest[];
  total: number;
  todo_count: number;
  /** The user's own requests waiting for someone else. */
  waiting_count?: number;
}

interface NewRequest {
  action: string;
  params: Record<string, string>;
  device_id: number;
  reason: string;
  incident_id?: number;
}

export const pageSize = 20;

/** A request is moving on its own (the executor has it): poll quickly until it lands. */
export const inFlight = (status: RequestStatus) => status === 'approved' || status === 'running';

/** Terminal sessions and group approvals stay `approved` until finished; only active runs need 2 s polling. */
const fastPoll = (item: Pick<ActionRequest, 'action' | 'status'>) =>
  item.status === 'running' || (item.status === 'approved' && item.action !== 'terminal.open' && item.action !== 'change.group');

export function useCatalog() {
  return useQuery({ queryKey: ['actions', 'catalog'], queryFn: () => api<{ items: CatalogAction[] }>('/actions/catalog'), staleTime: Infinity });
}

export interface ApprovalDailyStat {
  date: string;
  pending: number;
  approved: number;
  running: number;
  succeeded: number;
  failed: number;
  unknown: number;
  rejected: number;
  expired: number;
  cancelled: number;
}

export interface ApprovalTopAction {
  name: string;
  count: number;
}

export interface ApprovalTopDevice {
  device_id: number;
  name: string;
  count: number;
}

export interface ApprovalLatency {
  p50_decide_ms: number | null;
  p90_decide_ms: number | null;
  p50_exec_ms: number | null;
}

export interface ApprovalFunnel {
  requested: number;
  pending: number;
  approved: number;
  rejected: number;
  expired: number;
  cancelled: number;
  succeeded: number;
  failed: number;
  unknown: number;
}

export interface RiskSourceCell {
  risk: Risk | string;
  source: string;
  count: number;
  rejected_count: number;
  expired_count: number;
  friction_rate: number;
}

export interface ApprovalStats {
  days: number;
  daily: ApprovalDailyStat[];
  by_source: Record<string, number>;
  by_risk: Record<string, number>;
  top_actions: ApprovalTopAction[];
  top_devices: ApprovalTopDevice[];
  latency: ApprovalLatency;
  funnel?: ApprovalFunnel;
  risk_source_matrix?: RiskSourceCell[];
}

export function useApprovalStats(days: 14 | 30 = 14, enabled = true) {
  return useQuery({
    queryKey: ['actions', 'approvals', 'stats', days],
    queryFn: () => api<ApprovalStats>(`/approvals/stats?days=${days}`),
    enabled,
    placeholderData: keepPreviousData,
    staleTime: 60_000,
    retry: (count, error) => !(error instanceof ApiError && error.status === 404) && count < 2,
  });
}

/** One page of approvals; every 2 s while a listed request is running, every 15 s otherwise. The previous page stays while the next loads. */
export function useApprovals(scope: Scope, page: number, type: ApprovalType, enabled = true) {
  return useQuery({
    queryKey: ['actions', 'approvals', scope, page, type],
    queryFn: () => api<ApprovalList>(`/approvals?scope=${scope}&page=${page}&page_size=${pageSize}${type === 'all' ? '' : `&type=${type}`}`),
    enabled,
    placeholderData: keepPreviousData,
    refetchInterval: query => (query.state.data?.items.some(fastPoll) ? 2000 : 15_000),
  });
}

/** One request with its output; polled every 2 s while it is approved or running, every 15 s while it waits for someone. */
export function useApproval(id: number | null, fallback?: Pick<ActionRequest, 'action' | 'status'> | null) {
  return useQuery({
    queryKey: ['actions', 'approval', id],
    queryFn: () => api<ActionRequest>(`/approvals/${id}`),
    enabled: id !== null,
    retry: false,
    refetchInterval: query => {
      if (query.state.error instanceof ApiError && query.state.error.status === 404) return false;
      const item = query.state.data ?? fallback;
      if (!item) return false;
      if (fastPoll(item)) return query.state.data ? 2000 : 5000;
      return item.status === 'pending' || (item.action === 'terminal.open' && item.status === 'approved') ? 15_000 : false;
    },
  });
}

/** What an action would do with these parameters; the server validates them the same way it will on submit. */
export function usePreview(input: { action: string; params: Record<string, string> } | null) {
  return useQuery({
    queryKey: ['actions', 'preview', input],
    queryFn: () => api<{ steps: Step[] }>('/actions/preview', { method: 'POST', body: input }),
    enabled: input !== null,
    retry: false,
    placeholderData: keepPreviousData,
    staleTime: Infinity,
  });
}

/** A change to a request: the answer replaces the cached request, and the lists refetch. */
function useRequestMutation<Input>(request: (input: Input) => Promise<ActionRequest>) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: request,
    onError: error => {
      if (error instanceof ApiError && error.code === 'actions.config_changed') {
        void client.invalidateQueries({ queryKey: ['actions'] });
        void client.invalidateQueries({ queryKey: ['managed'] });
        void client.invalidateQueries({ queryKey: ['home', 'todo'] });
      }
    },
    onSuccess: result => {
      client.setQueryData(['actions', 'approval', result.id], result);
      void client.invalidateQueries({ queryKey: ['actions', 'approvals'] });
      if (result.source === 'change_run') {
        void client.invalidateQueries({ queryKey: ['change-runs'] });
      }
      if (result.source === 'managed') {
        void client.invalidateQueries({ queryKey: ['managed'] });
        void client.invalidateQueries({ queryKey: ['home', 'todo'] });
        void client.invalidateQueries({ queryKey: ['home', 'changes'] });
      }
    },
  });
}

export const useCreateRequest = () => useRequestMutation((input: NewRequest) => api<ActionRequest>('/actions/requests', { method: 'POST', body: input }));
/** `record` is only sent for a terminal request (the approver decides whether it is recorded). */
export const useApprove = (id: number) => useRequestMutation((input: { note: string; terminal?: TerminalChoice }) => api<ActionRequest>(`/approvals/${id}/approve`, {
  method: 'POST',
  body: { ...(input.note ? { note: input.note } : {}), ...input.terminal },
}));
export const useReject = (id: number) => useRequestMutation((note: string) => api<ActionRequest>(`/approvals/${id}/reject`, { method: 'POST', body: { note } }));
export const useCancel = (id: number) => useRequestMutation(() => api<ActionRequest>(`/approvals/${id}/cancel`, { method: 'POST', body: {} }));
