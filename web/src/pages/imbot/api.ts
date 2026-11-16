import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../lib/api';

export type PlatformId = 'feishu' | 'dingtalk' | 'wecom';
export const platformIds: PlatformId[] = ['feishu', 'dingtalk', 'wecom'];
export type BotMode = 'stream' | 'callback';
export type BotState = 'disabled' | 'connecting' | 'connected' | 'listening' | 'error';

export interface PlatformStatus {
  state: BotState;
  /** Reason code when `state` is "error" (`imbot:reason.<code>`). */
  code: string;
  /** The platform's own error code and message; never contains an address or a secret. */
  detail: string;
  at: string;
}

/** A platform's configuration as the console sees it: secrets never come back, only whether one is stored. */
export interface Platform {
  platform: PlatformId;
  enabled: boolean;
  mode: BotMode;
  app_id: string;
  base_url: string;
  agent_id: string;
  robot_code: string;
  card_template_id: string;
  language: string;
  has_app_secret: boolean;
  has_verify_token: boolean;
  has_encrypt_key: boolean;
  /** False when the stored credentials cannot be decrypted with the current security.master_key. */
  credentials_ok: boolean;
  /** Empty when server.public_url is not set. */
  callback_url: string;
  supports_stream: boolean;
  /** False for DingTalk, which only has Stream. */
  supports_callback: boolean;
  status: PlatformStatus;
}

/** Empty secrets keep the stored value. */
export interface PlatformInput {
  enabled: boolean;
  mode: BotMode;
  app_id: string;
  base_url: string;
  agent_id: string;
  robot_code: string;
  card_template_id: string;
  language: string;
  app_secret: string;
  verify_token: string;
  encrypt_key: string;
}

export interface TestResult {
  ok: boolean;
  code: string;
  detail: string;
}

export interface Chat {
  platform: PlatformId;
  chat_id: string;
  name: string;
  seen_at: string;
}

export interface Binding {
  id: number;
  platform: PlatformId;
  im_name: string;
  user_id: number;
  username: string;
  created_at: string;
}

export interface BindingCandidate {
  platform: PlatformId;
  im_name: string;
}

interface List<T> {
  items: T[];
  total: number;
}

const platformsKey = ['imbot', 'platforms'];
const bindingsKey = ['imbot', 'bindings'];
const refreshMs = 5_000;

export function usePlatforms() {
  return useQuery({
    queryKey: platformsKey,
    queryFn: () => api<List<Platform>>('/imbot/platforms'),
    refetchInterval: refreshMs,
    retry: false,
  });
}

export function useSavePlatform(platform: PlatformId) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: PlatformInput) => api<Platform>(`/imbot/platforms/${platform}`, { method: 'PUT', body: input }),
    // The saved row replaces the cached one at once, so the form settles without waiting for the next poll.
    onSuccess: saved => client.setQueryData<List<Platform>>(platformsKey, data => (data ? { ...data, items: data.items.map(item => (item.platform === saved.platform ? saved : item)) } : data)),
    onSettled: () => client.invalidateQueries({ queryKey: ['imbot'] }),
  });
}

export const useTestPlatform = (platform: PlatformId) =>
  useMutation({ mutationFn: () => api<TestResult>(`/imbot/platforms/${platform}/test`, { method: 'POST', body: {} }) });

/** The groups the bots have been seen in (admin). */
export function useChats(enabled = true) {
  return useQuery({ queryKey: ['imbot', 'chats'], queryFn: () => api<List<Chat>>('/imbot/chats'), enabled, retry: false });
}

/** Every binding (admin). */
export function useBindings(enabled = true) {
  return useQuery({ queryKey: bindingsKey, queryFn: () => api<List<Binding>>('/imbot/bindings'), enabled, retry: false });
}

/** The signed-in user's own bindings. */
export function useMyBindings() {
  return useQuery({ queryKey: [...bindingsKey, 'mine'], queryFn: () => api<List<Binding>>('/imbot/bindings/mine'), retry: false });
}

function useBindingsMutation<Input, Output>(request: (input: Input) => Promise<Output>) {
  const client = useQueryClient();
  return useMutation({ mutationFn: request, onSuccess: () => client.invalidateQueries({ queryKey: bindingsKey }) });
}

export const useLookupCode = () =>
  useMutation({ mutationFn: (code: string) => api<BindingCandidate>('/imbot/bindings/lookup', { method: 'POST', body: { code } }) });

export const useBind = () => useBindingsMutation((code: string) => api<Binding>('/imbot/bindings', { method: 'POST', body: { code } }));

export const useUnbind = () => useBindingsMutation((id: number) => api<void>(`/imbot/bindings/${id}`, { method: 'DELETE' }));

/** Where a notification channel of kind `imbot` sends to, in the address the server stores. */
export const boundChat = '@bound';
export const imbotUrl = (platform: PlatformId, chat: string) => `imbot://${platform}/${encodeURIComponent(chat)}`;
