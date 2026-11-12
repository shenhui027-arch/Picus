import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../lib/api';

export type Kind = 'anthropic' | 'openai';
export type Purpose = 'chat' | 'investigation';
export type Defaults = Record<Purpose, number | null>;

/** A starting point offered when a provider is added. */
export interface Preset {
  key: string;
  name: string;
  kind: Kind;
  base_url: string;
  needs_key: boolean;
}

/** A model under a provider, as an admin sees it. */
export interface Model {
  id: number;
  provider_id: number;
  /** Display name of the provider. */
  provider: string;
  /** Display name; the model name by default. */
  name: string;
  /** The name sent to the provider. */
  model: string;
  enabled: boolean;
  /** Tokens; 0 means not known. */
  context_window: number;
  /** Whether the model takes a reasoning effort. */
  reasoning: boolean;
}

/** A configured provider; the key itself never comes back, only whether one is stored. */
export interface Provider {
  id: number;
  kind: Kind;
  name: string;
  base_url: string;
  has_key: boolean;
  enabled: boolean;
  tested_at: string | null;
  test_ok: boolean;
  test_detail: string;
  models: Model[];
}

export interface ProviderInput {
  kind: Kind;
  name: string;
  base_url: string;
  /** Empty keeps the stored key, unless the address or kind changed. */
  api_key: string;
  clear_key?: boolean;
  enabled: boolean;
}

/** A model the provider says it serves; `known` means it is already added. */
export interface Discovered {
  model: string;
  known: boolean;
  context_window: number;
  reasoning: boolean;
}

export interface ModelPatch {
  name?: string;
  enabled?: boolean;
  context_window?: number;
  reasoning?: boolean;
}

/** A model offered to everybody signed in: only usable ones, nothing about how to reach it. */
export interface ChatModel {
  id: number;
  name: string;
  enabled: boolean;
  context_window: number;
  reasoning: boolean;
  /** Display name of the provider. */
  provider: string;
}

export interface ChatModelList {
  items: ChatModel[];
  defaults: Defaults;
}

const llmKey = ['llm'];

/** The usable models and the default for each purpose; for any signed-in user (the chat box's model picker). */
export function useChatModels() {
  return useQuery({ queryKey: [...llmKey, 'models'], queryFn: () => api<ChatModelList>('/llm/models'), retry: false });
}

export function usePresets() {
  return useQuery({ queryKey: [...llmKey, 'presets'], queryFn: () => api<Preset[]>('/llm/presets'), staleTime: Infinity });
}

/** Admin only: every provider with its models, and the defaults. */
export function useProviders() {
  return useQuery({ queryKey: [...llmKey, 'providers'], queryFn: () => api<{ items: Provider[]; defaults: Defaults }>('/llm/providers'), retry: false });
}

/** Asks the provider which models it serves. Kept out of the `llm` key so a refetch of the configuration does not repeat it. */
export function useDiscover(providerId: number, enabled: boolean) {
  return useQuery({
    queryKey: ['llm-discover', providerId],
    queryFn: () => api<{ items: Discovered[] }>(`/llm/providers/${providerId}/discover`, { method: 'POST', body: {} }),
    enabled,
    retry: false,
    gcTime: 0,
    staleTime: 0,
    refetchOnWindowFocus: false,
  });
}

/** A change to the configuration; everything under `llm` is refetched after it. */
function useLlmMutation<Input, Output>(request: (input: Input) => Promise<Output>) {
  const client = useQueryClient();
  return useMutation({ mutationFn: request, onSettled: () => client.invalidateQueries({ queryKey: llmKey }) });
}

export const useCreateProvider = () => useLlmMutation((input: ProviderInput) => api<Provider>('/llm/providers', { method: 'POST', body: input }));

export const useUpdateProvider = () => useLlmMutation(({ id, ...input }: ProviderInput & { id: number }) => api<Provider>(`/llm/providers/${id}`, { method: 'PUT', body: input }));

export const useDeleteProvider = () => useLlmMutation((id: number) => api<void>(`/llm/providers/${id}`, { method: 'DELETE' }));

export const useTestProvider = () => useLlmMutation((id: number) => api<Provider>(`/llm/providers/${id}/test`, { method: 'POST', body: {} }));

export const useAddModels = () =>
  useLlmMutation(({ providerId, models }: { providerId: number; models: { model: string; context_window?: number; reasoning?: boolean }[] }) =>
    api<{ items: Model[] }>(`/llm/providers/${providerId}/models`, { method: 'POST', body: { models } }));

export const useUpdateModel = () => useLlmMutation(({ id, ...patch }: ModelPatch & { id: number }) => api<Model>(`/llm/models/${id}`, { method: 'PUT', body: patch }));

export const useDeleteModel = () => useLlmMutation((id: number) => api<void>(`/llm/models/${id}`, { method: 'DELETE' }));

/** Replaces both defaults at once, as the endpoint does. */
export const useSetDefaults = () => useLlmMutation((defaults: Defaults) => api<{ defaults: Defaults }>('/llm/defaults', { method: 'PUT', body: defaults }));

/** The request body that changes only `patch` of a saved provider (the stored key is kept). */
export function providerInput(provider: Provider, patch: Partial<ProviderInput> = {}): ProviderInput & { id: number } {
  return { id: provider.id, kind: provider.kind, name: provider.name, base_url: provider.base_url, api_key: '', enabled: provider.enabled, ...patch };
}

/** "128K", "1M": a context window the way model pages write it. */
export function formatTokens(n: number): string {
  if (n >= 1_000_000) return `${Math.round(n / 100_000) / 10}M`;
  if (n >= 1000) return `${Math.round(n / 1000)}K`;
  return String(n);
}
