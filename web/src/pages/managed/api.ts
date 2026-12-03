import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../lib/api';

/**
 * Delivering a generated file (the custom alert rules, the Alertmanager configuration) to a
 * Prometheus or an Alertmanager outside the platform, through the Edge on its machine. Every
 * delivery is approved by a person unless its target approves automatically.
 */
export type ManagedKind = 'prometheus_rules' | 'alertmanager';

export type DeliveryStatus = 'pending' | 'approved' | 'running' | 'applied' | 'failed' | 'unknown' | 'rejected' | 'superseded' | 'cancelled';

export interface DeviceCap {
  state: 'ok' | 'degraded' | 'unavailable' | 'missing';
  reason?: string;
  detail?: string;
}

export interface ManagedTarget {
  id: number;
  kind: ManagedKind;
  device_id: number;
  device_name: string;
  online: boolean;
  path: string;
  capability: DeviceCap;
  auto_approve: boolean;
  enabled: boolean;
  created_by: string;
  created_at: string;
  updated_by: string;
  updated_at: string;
  applied_sha256: string;
}

export interface ManagedCandidate {
  device_id: number;
  name: string;
  online: boolean;
  path: string;
  capability: DeviceCap;
  supported: boolean;
}

export interface Delivery {
  id: number;
  target_id: number;
  kind: ManagedKind;
  device_id: number;
  device_name: string;
  sha256: string;
  size: number;
  status: DeliveryStatus;
  trigger: 'change' | 'manual';
  requested_by: string;
  requested_at: string;
  decided_by?: string;
  decided_at?: string;
  decision_note?: string;
  auto_approved: boolean;
  self_approval: boolean;
  result_code?: string;
  result_message?: string;
  previous_sha256?: string;
  finished_at?: string;
  /** Already sent to the Edge when its target was disabled: the outcome is recorded, nothing is undone. */
  started_before_disable: boolean;
  may_decide: boolean;
}

export interface ManagedOverview {
  kind: ManagedKind;
  ready: string;
  message?: string;
  targets: ManagedTarget[] | null;
  candidates: ManagedCandidate[] | null;
  deliveries: Delivery[] | null;
  pending: number;
  self_approval: boolean;
}

const key = (kind: ManagedKind) => ['managed', kind] as const;

/** A delivery waiting to run or running is followed closely; otherwise the panel checks now and then. */
export function useManaged(kind: ManagedKind, enabled = true) {
  return useQuery({
    queryKey: key(kind),
    queryFn: () => api<ManagedOverview>(`/managed/${kind}`),
    enabled,
    retry: false,
    refetchInterval: q => (q.state.data?.deliveries ?? []).some(d => d.status === 'approved' || d.status === 'running') ? 3_000 : 30_000,
  });
}

function useManagedMutation<T, R>(kind: ManagedKind, fn: (input: T) => Promise<R>) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSettled: () => client.invalidateQueries({ queryKey: key(kind) }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['actions'] });
      void client.invalidateQueries({ queryKey: ['home', 'todo'] });
      void client.invalidateQueries({ queryKey: ['home', 'changes'] });
    },
  });
}

export function useAddTarget(kind: ManagedKind) {
  return useManagedMutation(kind, (body: { device_id: number; auto_approve: boolean }) =>
    api<ManagedTarget>('/managed/targets', { method: 'POST', body: { kind, ...body } }));
}

export function useUpdateTarget(kind: ManagedKind) {
  return useManagedMutation(kind, ({ id, ...body }: { id: number; auto_approve?: boolean; enabled?: boolean }) =>
    api<ManagedTarget>(`/managed/targets/${id}`, { method: 'PATCH', body }));
}

export function useRemoveTarget(kind: ManagedKind) {
  return useManagedMutation(kind, (id: number) => api<void>(`/managed/targets/${id}`, { method: 'DELETE' }));
}

export function useDeliverNow(kind: ManagedKind) {
  return useManagedMutation(kind, (id: number) => api<Delivery>(`/managed/targets/${id}/deliver`, { method: 'POST' }));
}

export function useDecide(kind: ManagedKind) {
  return useManagedMutation(kind, ({ id, approve, note }: { id: number; approve: boolean; note?: string }) =>
    api<Delivery>(`/managed/deliveries/${id}/${approve ? 'approve' : 'reject'}`, { method: 'POST', body: { note: note ?? '' } }));
}
