import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../lib/api';

export type ChannelKind = 'dingtalk' | 'feishu' | 'wecom' | 'webhook' | 'imbot' | 'email';
/** `held`: an email the recipient's hourly cap held back; `digested`: it went out in a summary email; `muted`: waiting out a policy's mute or outside its active time window. */
export type DeliveryStatus = 'pending' | 'retrying' | 'sent' | 'failed' | 'held' | 'digested' | 'muted' | 'skipped';
export type DeliveryEvent = 'created' | 'reopened' | 'resolved' | 'test' | 'workflow' | 'conclusion' | 'updated' | 'digest';

export type EmailSecurity = 'none' | 'starttls' | 'tls';

/** Shared by channel history, individual deliveries and workflow receipts. */
export interface DeliveryResult {
  status: DeliveryStatus;
  error: string;
  error_code?: string;
  error_params?: Record<string, unknown> | null;
}

/** The wire status is shared with true skips, which never started sending. */
export function isUnconfirmedDelivery(delivery: DeliveryResult) {
  return delivery.status === 'skipped' && delivery.error_code === 'notify.delivery_unknown';
}

export interface DeliveryState extends DeliveryResult {
  id: number;
  channel: string;
  recipient: string;
}

/** An email channel's settings; the password travels as the channel's `secret` and is never sent back. */
export interface EmailSettings {
  host: string;
  port: number;
  security: EmailSecurity;
  username: string;
  from: string;
  skip_verify: boolean;
  recipients: string[];
  /** zh-CN, zh-TW or en; empty for the platform's default. */
  language: string;
}

export interface Channel {
  id: number;
  name: string;
  kind: ChannelKind;
  enabled: boolean;
  /** The address with its token masked; the real one is never sent back. An IM bot channel reads imbot://<platform>/<chat>. */
  target: string;
  has_secret: boolean;
  /** False when the stored credentials cannot be decrypted with the current security.master_key. */
  credentials_ok: boolean;
  created_at: string;
  updated_at: string;
  last_delivery: (DeliveryResult & { event: DeliveryEvent; at: string }) | null;
  /** An email channel's settings, without the password; absent for other kinds or undecryptable credentials. */
  email?: EmailSettings;
}

export interface Delivery extends DeliveryResult {
  id: number;
  channel_id: number;
  channel_name: string;
  /** The address an email delivery went to; empty for other kinds. */
  recipient?: string;
  event: DeliveryEvent;
  incident_id: number | null;
  title: string;
  attempts: number;
  delivery_key?: string;
  duplicate_risk?: boolean;
  attempt_history?: {
    number: number;
    started_at: string;
    finished_at?: string;
    outcome: 'sending' | 'sent' | 'failed' | 'unknown';
    error_code?: string;
    http_status?: number;
  }[];
  retry_blocked?: boolean;
  retry_blocked_reason?: string;
  created_at: string;
  sent_at: string | null;
}

interface NewChannel {
  name: string;
  kind: ChannelKind;
  url: string;
  secret: string;
  enabled: boolean;
  email?: EmailSettings;
}

/** Empty `url` / `secret` keep the stored value; `clear_secret` removes the secret. */
interface ChannelEdit {
  name: string;
  url: string;
  secret: string;
  clear_secret: boolean;
  enabled: boolean;
  email?: EmailSettings;
}

export const deliveriesPageSize = 20;
const refreshMs = 15_000;

export function useChannels() {
  return useQuery({
    queryKey: ['notify', 'channels'],
    queryFn: () => api<{ items: Channel[]; total: number }>('/notify/channels'),
    refetchInterval: refreshMs,
    retry: false,
  });
}

export function useDeliveries(page: number) {
  return useQuery({
    queryKey: ['notify', 'deliveries', page],
    queryFn: () => api<{ items: Delivery[]; total: number }>(`/notify/deliveries?page=${page}&page_size=${deliveriesPageSize}`),
    refetchInterval: refreshMs,
    placeholderData: keepPreviousData,
    retry: false,
  });
}

export interface DeliveryDailyPoint {
  date: string;
  sent: number;
  failed: number;
  retrying: number;
  pending: number;
  held: number;
  digested: number;
  muted: number;
  skipped: number;
  /** Older summaries include unconfirmed deliveries in skipped. */
  unknown?: number;
  avg_latency_ms: number | null;
}

export interface ChannelDeliverySummary {
  channel_id: number;
  channel_name: string;
  kind: string;
  total: number;
  sent: number;
  failed: number;
  unknown?: number;
  success_rate: number | null;
}

export interface DeliverySummary {
  days: number;
  timezone: string;
  total: number;
  daily: DeliveryDailyPoint[];
  by_channel: ChannelDeliverySummary[];
  by_event: Record<string, number>;
}

export type DeliverySummaryDays = 7 | 14 | 30;

export function useDeliverySummary(days: DeliverySummaryDays, enabled = true) {
  return useQuery({
    queryKey: ['notify', 'deliveries', 'summary', days],
    queryFn: () => api<DeliverySummary>(`/notify/deliveries/summary?days=${days}`),
    enabled,
    placeholderData: keepPreviousData,
    staleTime: 60_000,
    refetchInterval: 60_000,
    retry: (count, err) => !(err instanceof ApiError && err.status === 404) && count < 1,
  });
}

/** A mutation on the notify module; on success every notify query is refetched. */
function useNotifyMutation<Input, Output>(request: (input: Input) => Promise<Output>) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: request,
    onSuccess: () => client.invalidateQueries({ queryKey: ['notify'] }),
    onError: error => {
      // A stale retry can discover a revoked target, a late receipt or another attempt.
      if (error instanceof ApiError && (error.code === 'notify.retry_forbidden' || error.code === 'notify.not_failed' || error.code === 'notify.retry_confirmation_required')) {
        return client.invalidateQueries({ queryKey: ['notify'] });
      }
    },
  });
}

export const useCreateChannel = () =>
  useNotifyMutation((channel: NewChannel) => api<Channel>('/notify/channels', { method: 'POST', body: channel }));

export const useUpdateChannel = (id: number) =>
  useNotifyMutation((channel: ChannelEdit) => api<Channel>(`/notify/channels/${id}`, { method: 'PUT', body: channel }));

export const useDeleteChannel = (id: number) =>
  useNotifyMutation(() => api<void>(`/notify/channels/${id}`, { method: 'DELETE' }));

export const useTestChannel = (id: number) =>
  useNotifyMutation(() => api<Delivery>(`/notify/channels/${id}/test`, { method: 'POST', body: {} }));

export const useRetryDelivery = (id: number) =>
  useNotifyMutation((body: { confirmed_attempts?: number }) => api<Delivery>(`/notify/deliveries/${id}/retry`, { method: 'POST', body }));
