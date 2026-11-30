import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../lib/api';

export type ChannelKind = 'dingtalk' | 'feishu' | 'wecom' | 'webhook' | 'imbot' | 'email';
/** `held`: an email the recipient's hourly cap held back; `digested`: it went out in a summary email; `muted`: waiting out a policy's mute or outside its active time window. */
export type DeliveryStatus = 'pending' | 'retrying' | 'sent' | 'failed' | 'held' | 'digested' | 'muted' | 'skipped';
export type DeliveryEvent = 'created' | 'reopened' | 'resolved' | 'test' | 'workflow' | 'conclusion' | 'updated' | 'digest';

export type EmailSecurity = 'none' | 'starttls' | 'tls';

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
  last_delivery: { status: DeliveryStatus; event: DeliveryEvent; at: string; error: string } | null;
  /** An email channel's settings, without the password; absent for other kinds or undecryptable credentials. */
  email?: EmailSettings;
}

interface Delivery {
  id: number;
  channel_id: number;
  channel_name: string;
  /** The address an email delivery went to; empty for other kinds. */
  recipient?: string;
  event: DeliveryEvent;
  incident_id: number | null;
  title: string;
  status: DeliveryStatus;
  attempts: number;
  error: string;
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

/** A mutation on the notify module; on success every notify query is refetched. */
function useNotifyMutation<Input, Output>(request: (input: Input) => Promise<Output>) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: request,
    onSuccess: () => client.invalidateQueries({ queryKey: ['notify'] }),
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
  useNotifyMutation(() => api<Delivery>(`/notify/deliveries/${id}/retry`, { method: 'POST', body: {} }));
