import { keepPreviousData, useMutation, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query';
import type { TFunction } from 'i18next';
import { useRef } from 'react';
import { api, ApiError } from '../../lib/api';
import { formatNumber } from '../../lib/format';
import type { UsageCoverage } from '../usage/api';

export type Kind = 'anthropic' | 'openai';
export type Purpose = 'chat' | 'investigation';
/** What a model is for: talking, turning text into vectors, or re-ordering search candidates. */
export type Capability = 'chat' | 'embedding' | 'rerank';
export const capabilities: Capability[] = ['chat', 'embedding', 'rerank'];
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
  /** The most one answer may take, thinking included; 0 when not known (the service's default applies). */
  max_output: number;
  capability: Capability;
  /** Vector length of an embedding model; 0 means detected when it is set up. */
  dimensions: number;
  max_input_tokens: number;
  /** Whether the model checks the prefix of the thinking sent back, as the administrator set it; null follows the catalog. */
  prefix_check: boolean | null;
  /** The catalog's value of it. */
  catalog_prefix_check: boolean;
  /** Manual per-million-token rates. A zero rate is an explicit override. */
  input_price_per_m?: number | null;
  output_price_per_m?: number | null;
  cache_read_price_per_m?: number | null;
  cache_write_price_per_m?: number | null;
  price_currency?: PriceCurrency | null;
  /** Read-only catalog match. Applies only in the absence of all manual fields. */
  reference_price?: {
    currency: PriceCurrency;
    input: number;
    output: number;
    cache_read?: number;
    cache_write?: number;
    source: string;
    as_of: string;
    basis?: 'off_peak';
  };
}

export type PriceCurrency = 'CNY' | 'USD' | 'EUR';
export const priceCurrencies: PriceCurrency[] = ['CNY', 'USD', 'EUR'];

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
  /** The server's own sentence about the last test; the fallback for `test_reason`. */
  test_detail: string;
  /** The outcome of the last test as a code with its values (the HTTP status, the provider's own words). */
  test_reason: Reason | null;
  models: Model[];
}

/** Why a connection test or a model list came out as it did, as a code with its values. */
export interface Reason {
  code: string;
  params?: Record<string, unknown>;
}

/** A reason in the user's language (`testReasons` in llm.json), or `fallback` when it has no translation. */
export function reasonText(t: TFunction<'llm'>, reason: Reason | null | undefined, fallback: string): string {
  if (!reason?.code) return fallback;
  const params = reason.params ?? {};
  return t(`testReasons.${reason.code}`, { ...params, context: params.detail ? 'detail' : undefined, defaultValue: fallback });
}

/** Why the model list could not be fetched: the reason worded like a connection test, else the error itself. */
export function discoverError(t: TFunction<'llm'>, error: Error): string {
  if (!(error instanceof ApiError) || error.code !== 'llm.discover_failed' || typeof error.details?.reason !== 'string') return error.message;
  const reason = reasonText(t, { code: error.details.reason, params: error.details }, '');
  return reason ? t('discover.failed', { reason }) : error.message;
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
  /** False when neither the service nor the table of known models says: the two values above are then not known, not "none". */
  described: boolean;
  /** The answer cap to suggest, thinking included; 0 when not known. */
  max_output: number;
  /** The server's guess from the model's name; the admin confirms it. */
  suggested_capability: Capability;
}

/** What the table of known models says of a model typed by hand. */
interface KnownModel {
  context_window: number;
  reasoning: boolean;
  max_output: number;
  described: boolean;
}

/** Admin only: the catalog's values for `model` at the given service (debounced by the caller); idle while it is empty. */
export function useKnownModel(model: string, service: { kind: Kind; base_url: string }) {
  return useQuery({
    queryKey: [...llmKey, 'known', model, service.kind, service.base_url],
    queryFn: () => api<KnownModel>(`/llm/known-model?${new URLSearchParams({ model, kind: service.kind, base_url: service.base_url })}`),
    enabled: model !== '',
    staleTime: Infinity,
    retry: false,
  });
}

interface ModelPatch {
  name?: string;
  enabled?: boolean;
  context_window?: number;
  reasoning?: boolean;
  max_output?: number;
  prefix_check?: PrefixCheck;
  input_price_per_m?: number | null;
  output_price_per_m?: number | null;
  cache_read_price_per_m?: number | null;
  cache_write_price_per_m?: number | null;
  price_currency?: PriceCurrency | null;
}

/** How a model's prefix check is set: as the catalog says, or on or off by hand. */
export type PrefixCheck = 'catalog' | 'on' | 'off';

export const prefixCheckOf = (m: Model): PrefixCheck => (m.prefix_check == null ? 'catalog' : m.prefix_check ? 'on' : 'off');

/** A model offered to everybody signed in: only usable ones, nothing about how to reach it. */
interface ChatModel {
  id: number;
  name: string;
  enabled: boolean;
  context_window: number;
  reasoning: boolean;
  /** Display name of the provider. */
  provider: string;
}

interface ChatModelList {
  items: ChatModel[];
  defaults: Defaults;
}

const llmKey = ['llm'];
const providersKey = [...llmKey, 'providers'] as const;

/** The usable models and the default for each purpose; for any signed-in user (the chat box's model picker). */
export function useChatModels() {
  return useQuery({ queryKey: [...llmKey, 'models'], queryFn: () => api<ChatModelList>('/llm/models'), retry: false });
}

export type LlmUsageDays = 7 | 14 | 30;

export interface LlmUsageTotals {
  usage_coverage?: UsageCoverage;
  runs: number;
  calls: number;
  errors: number;
  retries: number;
  limit_hits: number;
  compactions: number;
  input: number;
  cache_read: number;
  cache_write: number;
  output: number;
  thinking: number;
  total_input: number;
  total_output: number;
  cache_hit_ratio: number | null;
  p50_ms: number | null;
  p95_ms: number | null;
}

export interface LlmUsageDaily {
  date: string;
  input: number;
  cache_read: number;
  cache_write: number;
  output: number;
  thinking: number;
  total_input: number;
  total_output: number;
  cache_hit_ratio: number | null;
  calls: number;
  errors: number;
  retries: number;
  limit_hits: number;
  p50_ms: number | null;
  p95_ms: number | null;
}

export interface LlmUsageByKind {
  kind: string;
  runs: number;
  calls: number;
  errors: number;
  limit_hits: number;
  input: number;
  cache_read: number;
  cache_write: number;
  output: number;
  thinking: number;
  total_tokens: number;
}

export interface LlmUsageByModel {
  model: string;
  runs: number;
  calls: number;
  errors: number;
  retries: number;
  input: number;
  cache_read: number;
  cache_write: number;
  output: number;
  thinking: number;
  total_tokens: number;
  cache_hit_ratio: number | null;
  p50_ms: number | null;
  p95_ms: number | null;
}

export interface LlmUsageTopUser {
  username: string;
  runs: number;
  input: number;
  cache_read: number;
  cache_write: number;
  output: number;
  thinking: number;
  total_tokens: number;
}

export interface LlmUsageReport {
  days: number;
  totals: LlmUsageTotals;
  daily: LlmUsageDaily[];
  by_kind: LlmUsageByKind[];
  by_model: LlmUsageByModel[];
  top_users: LlmUsageTopUser[];
}

export function useLlmUsage(days: LlmUsageDays, enabled = true) {
  return useQuery({
    queryKey: [...llmKey, 'usage', days],
    queryFn: () => api<LlmUsageReport>(`/llm/usage?days=${days}`),
    enabled,
    placeholderData: keepPreviousData,
    retry: false,
    staleTime: 30_000,
  });
}

export function usePresets() {
  return useQuery({ queryKey: [...llmKey, 'presets'], queryFn: async () => (await api<{ items: Preset[]; total: number }>('/llm/presets')).items, staleTime: Infinity });
}

/** Admin only: every provider with its models, and the defaults. */
export function useProviders() {
  return useQuery({ queryKey: providersKey, queryFn: () => api<{ items: Provider[]; defaults: Defaults }>('/llm/providers'), retry: false });
}

/** Asks the provider which models it serves. Kept out of the `llm` key so a refetch of the configuration does not repeat it. */
export function useDiscover(providerId: number, enabled: boolean) {
  return useQuery({
    queryKey: ['llm-discover', providerId],
    queryFn: () => api<{ items: Discovered[]; total: number }>(`/llm/providers/${providerId}/discover`, { method: 'POST', body: {} }),
    enabled,
    retry: false,
    gcTime: 0,
    staleTime: 0,
    refetchOnWindowFocus: false,
  });
}

function invalidateLlm(client: QueryClient, withKnowledge = false) {
  void client.invalidateQueries({ queryKey: providersKey });
  void client.invalidateQueries({ queryKey: [...llmKey, 'models'] });
  void client.invalidateQueries({ queryKey: [...llmKey, 'usage'] });
  // Pricing and model identity are resolved at query time, including for past runs.
  void client.invalidateQueries({ queryKey: ['usage', 'dashboard'] });
  void client.invalidateQueries({ queryKey: ['usage', 'runs'] });
  void client.invalidateQueries({ queryKey: [...llmKey, 'embedding'] });
  void client.invalidateQueries({ queryKey: [...llmKey, 'rerank'] });
  void client.invalidateQueries({ queryKey: ['assistant', 'models'] });
  if (withKnowledge) void client.invalidateQueries({ queryKey: ['knowledge'] });
}

function setCachedProvider(client: QueryClient, saved: Provider) {
  client.setQueryData<{ items: Provider[]; defaults: Defaults }>(providersKey, data =>
    data ? { ...data, items: data.items.map(item => (item.id === saved.id ? saved : item)) } : data);
}

/** A change to the configuration; everything under `llm` (and the assistant's model picker) is refetched after it. */
function useLlmMutation<Input, Output>(request: (input: Input) => Promise<Output>, withKnowledge = false) {
  const client = useQueryClient();
  return useMutation({ mutationFn: request, onSettled: () => invalidateLlm(client, withKnowledge) });
}

export const useCreateProvider = () => useLlmMutation((input: ProviderInput) => api<Provider>('/llm/providers', { method: 'POST', body: input }));

export type ProviderPatch = Partial<Pick<ProviderInput, 'name' | 'base_url' | 'api_key' | 'clear_key' | 'enabled'>>;

/**
 * Serializes updates to one provider so a blur-rename, a switch toggle and a connection save fired
 * in the same click each build on the previous response instead of overwriting one another.
 */
export function useSaveProvider(provider: Provider) {
  const client = useQueryClient();
  const latest = useRef({ kind: provider.kind, name: provider.name, base_url: provider.base_url, enabled: provider.enabled });
  const inFlight = useRef(0);
  const queue = useRef<Promise<unknown>>(Promise.resolve());
  if (inFlight.current === 0) {
    latest.current = { kind: provider.kind, name: provider.name, base_url: provider.base_url, enabled: provider.enabled };
  }
  return (patch: ProviderPatch): Promise<Provider> => {
    inFlight.current += 1;
    const run = queue.current.catch(() => undefined).then(async () => {
      const body: ProviderInput = { ...latest.current, api_key: '', ...patch };
      const saved = await api<Provider>(`/llm/providers/${provider.id}`, { method: 'PUT', body });
      latest.current = { kind: saved.kind, name: saved.name, base_url: saved.base_url, enabled: saved.enabled };
      setCachedProvider(client, saved);
      return saved;
    }).finally(() => {
      inFlight.current -= 1;
      if (inFlight.current === 0) invalidateLlm(client);
    });
    queue.current = run;
    return run;
  };
}

export const useDeleteProvider = () => useLlmMutation((id: number) => api<void>(`/llm/providers/${id}`, { method: 'DELETE' }), true);

export function useTestProvider() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<Provider>(`/llm/providers/${id}/test`, { method: 'POST', body: {} }),
    onSuccess: saved => setCachedProvider(client, saved),
    onSettled: () => invalidateLlm(client),
  });
}

export const useAddModels = () =>
  useLlmMutation(({ providerId, models }: { providerId: number; models: { model: string; context_window?: number; reasoning?: boolean; max_output?: number; capability?: Capability }[] }) =>
    api<{ items: Model[] }>(`/llm/providers/${providerId}/models`, { method: 'POST', body: { models } }));

export const useUpdateModel = () => useLlmMutation(({ id, ...patch }: ModelPatch & { id: number }) => api<Model>(`/llm/models/${id}`, { method: 'PUT', body: patch }));

export const useDeleteModel = () => useLlmMutation((id: number) => api<void>(`/llm/models/${id}`, { method: 'DELETE' }), true);

let defaultsQueue: Promise<unknown> = Promise.resolve();
let defaultsInFlight = 0;
let defaultsBaseline: Defaults | undefined;

/** Replaces both defaults at once, as the endpoint does, keeping consecutive picks serialized and optimistic. */
export function useSetDefaults() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (defaults: Record<Purpose, number | null>) => {
      const run = defaultsQueue.catch(() => undefined).then(() =>
        api<{ defaults: Defaults }>('/llm/defaults', { method: 'PUT', body: { chat: defaults.chat, investigation: defaults.investigation } }));
      defaultsQueue = run;
      return run;
    },
    onMutate: defaults => {
      if (defaultsInFlight === 0) {
        defaultsBaseline = client.getQueryData<{ items: Provider[]; defaults: Defaults }>(providersKey)?.defaults;
      }
      defaultsInFlight += 1;
      void client.cancelQueries({ queryKey: providersKey });
      client.setQueryData<{ items: Provider[]; defaults: Defaults }>(providersKey, data => (data ? { ...data, defaults } : data));
    },
    onError: () => {
      if (defaultsInFlight === 1 && defaultsBaseline) {
        const fallback = defaultsBaseline;
        client.setQueryData<{ items: Provider[]; defaults: Defaults }>(providersKey, data => (data ? { ...data, defaults: fallback } : data));
      }
    },
    onSuccess: ({ defaults }) => {
      defaultsBaseline = defaults;
      if (defaultsInFlight === 1) {
        client.setQueryData<{ items: Provider[]; defaults: Defaults }>(providersKey, data => (data ? { ...data, defaults } : data));
      }
    },
    onSettled: () => {
      defaultsInFlight -= 1;
      if (defaultsInFlight === 0) {
        defaultsBaseline = undefined;
        invalidateLlm(client);
      }
    },
  });
}

/** The vector model the knowledge base is indexed with, and where its text goes. */
export interface EmbeddingConfig {
  model_id: number | null;
  model: string;
  model_name: string;
  provider_id: number | null;
  provider: string;
  /** Where knowledge text is sent; the admin has to confirm it. */
  host: string;
  confirmed_host: string;
  /** The address changed since it was confirmed: nothing is sent until it is confirmed again. */
  needs_confirm: boolean;
  enabled: boolean;
  dimensions: number;
  max_input_tokens: number;
  /** Where the input limit comes from; empty when none is known yet. */
  input_limit_source: InputLimitSource | '';
  query_prefix: string;
  document_prefix: string;
  /** A same-named model at another provider, used only for background batch work. */
  batch_model_id: number | null;
  batch_host: string;
  batch_confirmed_host: string;
  batch_needs_confirm: boolean;
}

/** How the input limit came about: measured exactly, only known to be at least this much, or assumed because the service reports no token counts. */
export type InputLimitSource = 'measured' | 'lower_bound' | 'assumed';

export interface EmbeddingInput {
  model_id: number | null;
  confirm_host: string;
  dimensions: number;
  max_input_tokens: number;
  query_prefix: string;
  document_prefix: string;
  batch_model_id: number | null;
  batch_confirm_host: string;
}

/** The rerank model: same idea, and what it is sent is the query and the candidate passages. */
export type RerankConfig = Pick<EmbeddingConfig, 'model_id' | 'model' | 'model_name' | 'provider_id' | 'provider' | 'host' | 'confirmed_host' | 'needs_confirm' | 'enabled'>;

export function useEmbedding(enabled = true) {
  return useQuery({ queryKey: [...llmKey, 'embedding'], queryFn: () => api<EmbeddingConfig>('/llm/embedding'), retry: false, enabled });
}

export function useRerank() {
  return useQuery({ queryKey: [...llmKey, 'rerank'], queryFn: () => api<RerankConfig>('/llm/rerank'), retry: false });
}

/** Saving a vector or rerank model also changes what the knowledge base shows, so its queries are refreshed too. */
export function useSaveEmbedding() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: EmbeddingInput) => api<EmbeddingConfig & { detected_dimensions?: number; measured_input_tokens?: number }>('/llm/embedding', { method: 'PUT', body: input }),
    onSettled: () => invalidateLlm(client, true),
  });
}

export function useSaveRerank() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: { model_id: number | null; confirm_host: string }) => api<RerankConfig>('/llm/rerank', { method: 'PUT', body: input }),
    onSettled: () => invalidateLlm(client, true),
  });
}

/** A failed vector or rerank save in words; a probe failure names why the model could not be used. */
export function retrievalError(t: TFunction<'llm'>, error: Error): string {
  if (error instanceof ApiError && (error.code === 'llm.embedding_probe_failed' || error.code === 'llm.rerank_probe_failed') && typeof error.details?.reason === 'string') {
    const reason = t(`probe.${error.details.reason}`, {
      status: error.details.status,
      context: error.code === 'llm.rerank_probe_failed' ? 'rerank' : undefined,
      defaultValue: error.details.reason,
    });
    return t('probe.failed', { reason });
  }
  if (error instanceof ApiError && error.code === 'llm.embedding_batch_mismatch' && typeof error.details?.min_cosine === 'number') {
    return t('errors.embedding_batch_mismatch', {
      ...error.details,
      min_cosine: formatNumber(error.details.min_cosine, { maximumFractionDigits: 4 }),
    });
  }
  // The same code has three sentences: every probe was refused (no measured limit), a model too small for any passage, or a service whose context length can be raised.
  if (error instanceof ApiError && error.code === 'llm.embedding_input_too_small') {
    const measured = Number(error.details?.measured) > 0;
    return t('errors.embedding_input_too_small', { ...error.details, context: !measured ? 'rejected' : error.details?.kind === 'model' ? 'model' : undefined });
  }
  return error.message;
}

