import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../lib/api';

export type Provider = 'anthropic' | 'openai';
export type Purpose = 'chat' | 'investigation';

/**
 * A configured model as the server shows it; the API key is never part of it. Non-admins only get
 * `id`, `name` and `enabled`: the rest is absent for them.
 */
export interface Model {
  id: number;
  name: string;
  enabled: boolean;
  provider?: Provider;
  base_url?: string;
  /** The model name sent to the provider. */
  model?: string;
  has_key?: boolean;
  tested_at?: string | null;
  test_ok?: boolean;
  /** The server's own sentence about the last test; the fallback for `test_reason`. */
  test_detail?: string;
  /** The outcome of the last test as a code with its values (the HTTP status, the provider's own words). */
  test_reason?: { code: string; params?: Record<string, unknown> } | null;
  created_at?: string;
  updated_at?: string;
}

export type Defaults = Record<Purpose, number | null>;

export interface ModelList {
  items: Model[];
  total: number;
  defaults: Defaults;
}

export interface NewModel {
  name: string;
  provider: Provider;
  base_url: string;
  model: string;
  api_key: string;
  enabled: boolean;
}

/** An empty `api_key` keeps the stored key. */
export type ModelEdit = NewModel;

const queryKey = ['llm', 'models'];

/** The configured models and which one is the default for each purpose; shared with the assistant page's model picker. */
export function useModels() {
  return useQuery({
    queryKey,
    queryFn: () => api<ModelList>('/llm/models'),
    retry: false,
  });
}

/** A mutation on the llm module; on success the model list is refetched. */
function useLlmMutation<Input, Output>(request: (input: Input) => Promise<Output>) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: request,
    onSuccess: () => client.invalidateQueries({ queryKey: ['llm'] }),
  });
}

export const useCreateModel = () => useLlmMutation((model: NewModel) => api<Model>('/llm/models', { method: 'POST', body: model }));

export const useUpdateModel = (id: number) => useLlmMutation((model: ModelEdit) => api<Model>(`/llm/models/${id}`, { method: 'PUT', body: model }));

export const useDeleteModel = (id: number) => useLlmMutation(() => api<void>(`/llm/models/${id}`, { method: 'DELETE' }));

export const useTestModel = (id: number) => useLlmMutation(() => api<Model>(`/llm/models/${id}/test`, { method: 'POST', body: {} }));

/** Replaces both defaults at once, as the endpoint does. */
export const useSetDefaults = () => useLlmMutation((defaults: Defaults) => api<unknown>('/llm/defaults', { method: 'PUT', body: defaults }));
