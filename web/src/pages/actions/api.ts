import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../lib/api';

export type Risk = 'low' | 'medium' | 'high';
export type ParamKind = 'unit' | 'path' | 'int';
export type RequestStatus = 'pending' | 'approved' | 'running' | 'succeeded' | 'failed' | 'rejected' | 'expired' | 'cancelled';
export type Source = 'manual' | 'incident' | 'ai';
export type Scope = 'todo' | 'mine' | 'all';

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

/** An action someone asked to run on a device, and where it is on its way from request to result. */
export interface ActionRequest {
  id: number;
  action: string;
  params: Record<string, string>;
  /** The exact argv lists that will run, frozen when the request was filed. */
  commands: string[][];
  risk: Risk;
  device_id: number;
  device_name: string;
  reason: string;
  source: Source;
  incident_id: number | null;
  requested_by: string;
  requested_by_name: string;
  status: RequestStatus;
  decided_by: string;
  decided_by_name: string;
  decided_at: string | null;
  decision_note: string;
  created_at: string;
  expires_at: string;
  started_at: string | null;
  finished_at: string | null;
  exit_code: number | null;
  /** Empty in list responses. */
  output: string;
  output_truncated: boolean;
  error_code: '' | 'device_offline' | 'timeout' | 'edge_refused' | 'exit_nonzero' | 'interrupted' | (string & {});
  error_text: string;
  can_decide: boolean;
  can_cancel: boolean;
}

export interface ApprovalList {
  items: ActionRequest[];
  total: number;
  todo_count: number;
}

export interface NewRequest {
  action: string;
  params: Record<string, string>;
  device_id: number;
  reason: string;
  incident_id?: number;
}

export const pageSize = 20;

/** A request is moving on its own (the executor has it): poll quickly until it lands. */
export const inFlight = (status: RequestStatus) => status === 'approved' || status === 'running';

export function useCatalog() {
  return useQuery({ queryKey: ['actions', 'catalog'], queryFn: () => api<{ items: CatalogAction[] }>('/actions/catalog'), staleTime: Infinity });
}

/** One page of approvals; every 2 s while a listed request is running, every 15 s otherwise. The previous page stays while the next loads. */
export function useApprovals(scope: Scope, page: number) {
  return useQuery({
    queryKey: ['actions', 'approvals', scope, page],
    queryFn: () => api<ApprovalList>(`/approvals?scope=${scope}&page=${page}&page_size=${pageSize}`),
    placeholderData: keepPreviousData,
    refetchInterval: query => (query.state.data?.items.some(item => inFlight(item.status)) ? 2000 : 15_000),
  });
}

/** One request with its output; polled every 2 s while it is approved or running, every 15 s while it waits for someone. */
export function useApproval(id: number | null) {
  return useQuery({
    queryKey: ['actions', 'approval', id],
    queryFn: () => api<ActionRequest>(`/approvals/${id}`),
    enabled: id !== null,
    retry: false,
    refetchInterval: query => {
      const status = query.state.data?.status;
      return status && inFlight(status) ? 2000 : status === 'pending' ? 15_000 : false;
    },
  });
}

/** The commands an action would run with these parameters; the server validates them the same way it will on submit. */
export function usePreview(input: { action: string; params: Record<string, string> } | null) {
  return useQuery({
    queryKey: ['actions', 'preview', input],
    queryFn: () => api<{ commands: string[][] }>('/actions/preview', { method: 'POST', body: input }),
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
    onSuccess: result => {
      client.setQueryData(['actions', 'approval', result.id], result);
      void client.invalidateQueries({ queryKey: ['actions', 'approvals'] });
    },
  });
}

export const useCreateRequest = () => useRequestMutation((input: NewRequest) => api<ActionRequest>('/actions/requests', { method: 'POST', body: input }));
export const useApprove = (id: number) => useRequestMutation((note: string) => api<ActionRequest>(`/approvals/${id}/approve`, { method: 'POST', body: note ? { note } : {} }));
export const useReject = (id: number) => useRequestMutation((note: string) => api<ActionRequest>(`/approvals/${id}/reject`, { method: 'POST', body: { note } }));
export const useCancel = (id: number) => useRequestMutation(() => api<ActionRequest>(`/approvals/${id}/cancel`, { method: 'POST', body: {} }));
