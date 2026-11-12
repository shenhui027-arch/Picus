import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../lib/api';
import { sortSteps } from './live';
import type { Conversation, Message } from './types';

export const conversationsKey = ['assistant', 'conversations'] as const;
export const conversationKey = (id: string) => ['assistant', 'conversation', id] as const;

export interface ConversationList {
  items: Conversation[];
  total: number;
}

/** The signed-in user's conversations, most recently updated first. */
export function useConversations(limit: number) {
  return useQuery({ queryKey: [...conversationsKey, limit], queryFn: () => api<ConversationList>(`/assistant/conversations?limit=${limit}`), retry: 1 });
}

export interface ConversationDetail {
  conversation: Conversation;
  messages: Message[];
}

function orderSteps(detail: ConversationDetail): ConversationDetail {
  return { ...detail, messages: detail.messages.map(message => (message.steps ? { ...message, steps: sortSteps(message.steps) } : message)) };
}

export function useConversation(id: string | undefined) {
  return useQuery({
    queryKey: conversationKey(id ?? ''),
    queryFn: () => api<ConversationDetail>(`/assistant/conversations/${id}`),
    select: orderSteps,
    enabled: id !== undefined,
    // A reply the server is still writing (one stopped a moment ago and not yet closed, or one
    // running in another tab) is checked again until it has an end state.
    refetchInterval: query => (query.state.data?.messages.some(message => message.status === 'streaming') ? 1500 : false),
    // A missing conversation stays missing; do not hammer the server for it.
    retry: (count, error) => !(error instanceof ApiError && error.status === 404) && count < 2,
  });
}

export function createConversation() {
  return api<Conversation>('/assistant/conversations', { method: 'POST', body: {} });
}

export function useRenameConversation(id: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (title: string) => api<Conversation>(`/assistant/conversations/${id}`, { method: 'PATCH', body: { title } }),
    onSuccess: () => Promise.all([client.invalidateQueries({ queryKey: conversationKey(id) }), client.invalidateQueries({ queryKey: conversationsKey })]),
  });
}

export function useDeleteConversation(id: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => api<void>(`/assistant/conversations/${id}`, { method: 'DELETE' }),
    onSuccess: () => {
      client.removeQueries({ queryKey: conversationKey(id) });
      return client.invalidateQueries({ queryKey: conversationsKey });
    },
  });
}

/** The few fields of a configured model the model picker needs. */
export interface ModelOption {
  id: number;
  name: string;
  model: string;
  enabled: boolean;
}

export interface ModelList {
  items: ModelOption[];
  defaults: { chat: number | null };
}

export function useChatModels() {
  return useQuery({ queryKey: ['assistant', 'models'], queryFn: () => api<ModelList>('/llm/models'), staleTime: 30_000 });
}

export interface AssistantTool {
  name: string;
  description: string;
}

/** The tools the current user's agent may call; fetched only while `enabled`. */
export function useAssistantTools(enabled: boolean) {
  return useQuery({ queryKey: ['assistant', 'tools'], queryFn: () => api<{ items: AssistantTool[] }>('/assistant/tools'), enabled, staleTime: 60_000 });
}
