import i18n from '../../i18n';
import { useMutation, useQuery, useQueryClient, type QueryFunctionContext } from '@tanstack/react-query';
import { api, ApiError, apiError } from '../../lib/api';
import { assistantDock } from '../../lib/assistantDock';
import { sortSteps } from './live';
import { conversationAccessLost } from './stream';
import type { SlotSource, TemplateBlock, TemplateSection, TemplateSlot } from '../reports/types';
import type { Conversation, Message, PageReceipt, PageReceiptWarning, Reasoning, Step, Usage } from './types';

import { conversationsKey } from './conversationsQuery';
export { conversationsKey, useConversations } from './conversationsQuery';
export const conversationKey = (id: string) => ['assistant', 'conversation', id] as const;

/** Older turns the model wrote a summary of; the messages themselves are all still there. */
export interface Compaction {
  id: number;
  /** The summary covers the conversation up to and including this message. */
  upto_message_id: number;
  summary: string;
  created_at: string;
}

/** One page of a conversation: the newest messages, oldest first; `has_more` says there are older ones. */
interface ConversationDetail {
  conversation: Conversation;
  messages: Message[];
  has_more: boolean;
  /** Only on the newest page, like the usage. */
  compactions?: Compaction[];
  /** Only on the newest page. */
  usage?: Usage;
}

/**
 * Orders each reply's steps, and keeps a page from opening on a user message while older ones
 * remain: that message may be the answer to a question asked just before it, and without the
 * question the list cannot tell an answer (which the card shows) from a message to show. It is
 * left for the older page, which the next one is fetched before.
 */
function shownPage(detail: ConversationDetail): ConversationDetail {
  const messages = detail.has_more && detail.messages.length > 1 && detail.messages[0].role === 'user' ? detail.messages.slice(1) : detail.messages;
  return { ...detail, messages: messages.map(message => (message.steps ? { ...message, steps: sortSteps(message.steps) } : message)) };
}

/** The page of messages older than the message `before`. */
export function fetchEarlier(id: string, before: number): Promise<ConversationDetail> {
  return api<ConversationDetail>(`/assistant/conversations/${id}?before=${before}`).then(shownPage);
}

/** The stored thinking of one model turn: 'not_saved' when none was kept (too large, or none came), 'hidden' when the service gave none people can read. */
export interface StepThinking {
  state: 'saved' | 'not_saved' | 'hidden';
  text: string;
}

/** Fetched only when the reader opens it: lists never carry thinking. */
export function fetchThinking(stepId: number): Promise<StepThinking> {
  return api<StepThinking>(`/assistant/steps/${stepId}/thinking`);
}

/** One step with its result, which lists and streams leave out. */
export function fetchStep(id: number): Promise<Step> {
  return api<{ step: Step }>(`/assistant/steps/${id}`).then(response => response.step);
}

/** The newest page of a conversation as the server has it now, unshaped: what the query cache holds. */
export function conversationQuery(id: string) {
  const queryKey = conversationKey(id);
  return {
    queryKey,
    queryFn: async ({ client, signal }: QueryFunctionContext) => {
      try {
        return await api<ConversationDetail>(`/assistant/conversations/${id}`, { signal });
      } catch (error) {
        // A failed refresh normally retains the last success. Clear denied data even if the next attempt goes offline.
        if (!signal.aborted && conversationAccessLost(error)) client.setQueryData(queryKey, null);
        throw error;
      }
    },
  };
}

const selectConversation = (detail: ConversationDetail | null) => detail ? shownPage(detail) : undefined;

export function useConversation(id: string | undefined) {
  return useQuery({
    ...conversationQuery(id ?? ''),
    select: selectConversation,
    enabled: id !== undefined,
    // A reply the server is still writing (one stopped a moment ago and not yet closed, or one
    // running in another tab) is checked again until it has an end state.
    refetchInterval: query => (query.state.data?.messages.some(message => message.status === 'streaming') ? 1500 : false),
    retry: (count, error) => !conversationAccessLost(error) && count < 2,
  });
}

export function createConversation() {
  return api<Conversation>('/assistant/conversations', { method: 'POST', body: {} });
}

/** Summarizes all but the latest turns now, in the reader's language. */
export function useCompactConversation(id: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => api<Compaction>(`/assistant/conversations/${id}/compact`, { method: 'POST', body: { language: i18n.resolvedLanguage ?? 'zh-CN' } }),
    onSuccess: () => client.invalidateQueries({ queryKey: conversationKey(id) }),
  });
}

/** Removes a conversation that was created for a send the reader walked away from. */
export function discardConversation(id: string) {
  return api<void>(`/assistant/conversations/${id}`, { method: 'DELETE' });
}

/** Cancels the reply being written in a conversation; succeeds when there is none, too. */
export function stopReply(id: string, messageId: number) {
  return api<void>(`/assistant/conversations/${id}/stop?message_id=${messageId}`, { method: 'POST', body: {} });
}

/** Adds to the reply being written: the run takes it after its current tool calls. Fails with 409 when no reply is being written. */
export function steerReply(id: string, content: string) {
  return api<void>(`/assistant/conversations/${id}/steer`, { method: 'POST', body: { content } });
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
      // The drawer lets go of it too, or it would open on a conversation that is gone.
      assistantDock.forgetConversation(id);
      client.removeQueries({ queryKey: conversationKey(id) });
      void client.invalidateQueries({ queryKey: ['nav', 'counts'] });
      return client.invalidateQueries({ queryKey: conversationsKey });
    },
  });
}

/** The fields of a configured model every user sees; all the model picker needs. */
export interface ModelOption {
  id: number;
  name: string;
  enabled: boolean;
  /** In tokens; 0 when nobody filled it in. */
  context_window: number;
  /** Whether the model takes a thinking effort. */
  reasoning: boolean;
  /** The efforts offered for it (low, medium, high, max), and the one it uses by default ("" when not stated). */
  reasoning_levels: Exclude<Reasoning, ''>[];
  reasoning_default: string;
  /** The name of the provider the model is configured under. */
  provider: string;
}

interface ModelList {
  items: ModelOption[];
  defaults: { chat: number | null };
}

export function useChatModels() {
  return useQuery({ queryKey: ['assistant', 'models'], queryFn: () => api<ModelList>('/llm/models'), staleTime: 30_000 });
}

interface AssistantTool {
  name: string;
  description: string;
}

/** The tools the current user's agent may call, without the knowledge tools when a reply would not get them; fetched only while `enabled`. */
export function useAssistantTools(enabled: boolean, useKnowledge = true) {
  return useQuery({
    queryKey: ['assistant', 'tools', useKnowledge],
    queryFn: () => api<{ items: AssistantTool[] }>(useKnowledge ? '/assistant/tools' : '/assistant/tools?use_knowledge=false'),
    enabled,
    staleTime: 60_000,
  });
}

export type CustomTemplateScope = 'personal' | 'platform';
export type CustomTemplateTheme = 'auto' | 'editorial' | 'executive' | 'compact' | 'technical';

export interface CustomTemplateLayoutSpec {
  layout_preset?: string;
  blocks: TemplateBlock[];
  sections?: TemplateSection[];
  cover?: string[];
  slots?: TemplateSlot[];
}

export interface AssistantCustomTemplate {
  id: number;
  key: string;
  name: string;
  description: string;
  category: string;
  scope: CustomTemplateScope;
  theme: CustomTemplateTheme;
  base_template_key?: string;
  template_key: string;
  template_version: number;
  layout_spec?: CustomTemplateLayoutSpec;
  bindings: Record<string, SlotSource>;
  owner_id: number;
  assistant_eligible: boolean;
  can_edit: boolean;
  can_delete: boolean;
  created_at: string;
  updated_at: string;
}

/** Fetches assistant-eligible custom templates (personal & platform) without touching reports/api.ts. */
export function useAssistantCustomTemplates(enabled = true) {
  return useQuery({
    queryKey: ['pages', 'custom-templates', 'assistant'],
    queryFn: () =>
      api<{ items: AssistantCustomTemplate[]; total: number }>('/pages/templates/custom?entrypoint=assistant'),
    enabled,
    staleTime: 60_000,
    retry: false,
  });
}

export type WhatIfConvertMode = 'original' | 'adjusted';

export interface WhatIfOverridePayload {
  step_id: number;
  component_id: string;
  values: Record<string, number>;
}

export interface ConvertReportRequest {
  template_key: string;
  message_id?: number;
  language?: string;
  what_if_mode?: WhatIfConvertMode;
  what_if_overrides?: WhatIfOverridePayload[];
}

export class ConvertReportError extends Error {
  constructor(
    message: string,
    readonly issues: PageReceiptWarning[] = [],
  ) {
    super(message);
  }
}

export async function convertConversationReport(
  conversationId: string,
  body: ConvertReportRequest,
): Promise<PageReceipt> {
  let response: Response;
  try {
    response = await fetch(`/api/v1/assistant/conversations/${conversationId}/report`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
  } catch {
    throw new ApiError(0, '', 'network.unreachable');
  }

  const parsed: (PageReceipt & { errors?: PageReceiptWarning[] }) | null = await response.json().catch(() => null);
  if (response.ok) {
    if (typeof parsed?.page_id === 'number' && typeof parsed.version === 'number' && typeof parsed.path === 'string') {
      return parsed;
    }
    throw new ApiError(response.status, '', 'request.failed');
  }

  const issues = parsed?.errors;
  if (Array.isArray(issues) && issues.length > 0) {
    throw new ConvertReportError(issues[0].hint || issues[0].code, issues);
  }
  throw apiError(response.status, parsed);
}

export function useConvertConversationReport(conversationId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (body: ConvertReportRequest) => convertConversationReport(conversationId, body),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: conversationKey(conversationId) });
      void client.invalidateQueries({ queryKey: ['pages', 'gallery'] });
    },
  });
}
