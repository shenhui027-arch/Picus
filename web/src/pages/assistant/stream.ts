import type { SelectionRef } from '../../genui/selection';
import { ApiError, apiError } from '../../lib/api';
import type { PageSubject, SubjectKind } from '../../lib/assistantDock';
import { createSseParser } from './sse';
import type { Message, Reasoning, StreamEvent } from './types';

/** What a reply is generated with; the same for a new message and a retry. */
export interface ReplyOptions {
  model_id: number | null;
  use_knowledge: boolean;
  reasoning: Reasoning;
  language: string;
  template_key?: string;
  /** What the reader is looking at, so the model knows what "this" is. */
  context?: ReplyContext;
  selections?: SelectionRef[];
}

/** The page subject as the server takes it: the time range flattened into `from` / `to`. */
export interface ReplyContext {
  kind: SubjectKind;
  id: string;
  name: string;
  from?: string;
  to?: string;
}

/**
 * The object the conversation was last asked about. The server keeps it with that user message, so
 * it survives a reload and a retry is about it; the composer shows it when the page offers none.
 */
export function conversationSubject(messages: readonly Message[]): PageSubject | null {
  const context = [...messages].reverse().find(message => message.role === 'user' && message.context)?.context;
  if (!context) return null;
  const { kind, id, name, from, to } = context;
  return { kind, id, name, range: from && to ? { from, to } : undefined };
}

const eventTypes = new Set(['start', 'text', 'thinking', 'ui_preview', 'step_start', 'step_end', 'page', 'notice', 'retry', 'done']);

/**
 * The server's reasons for refusing a reply that the page tells apart. "assistant.no_model" is worded
 * under `errors.no_model` in assistant.json; refusals without a translation keep the server's text.
 */
export const replyCodes = { noModel: 'assistant.no_model' } as const;

/**
 * Posts to a reply endpoint and feeds the answering stream to `onEvent`. Resolves with whether the
 * final `done` event arrived; rejects with the abort error when `signal` fires, or with an ApiError
 * when the server refuses before streaming.
 */
async function streamReply(path: string, body: object, signal: AbortSignal, onEvent: (event: StreamEvent) => void): Promise<boolean> {
  let response: Response;
  try {
    response = await fetch(`/api/v1${path}`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', Accept: 'text/event-stream' },
      body: JSON.stringify(body),
      signal,
    });
  } catch (error) {
    if (signal.aborted) throw error;
    throw new ApiError(0, '', 'network.unreachable');
  }
  if (!response.ok) {
    throw apiError(response.status, await response.json().catch(() => null));
  }
  if (!response.body) throw new ApiError(0, '', 'assistant.no_stream');

  let done = false;
  const parser = createSseParser(({ event, data }) => {
    if (!eventTypes.has(event)) return;
    let payload: unknown;
    try {
      payload = JSON.parse(data);
    } catch {
      return;
    }
    if (!payload || typeof payload !== 'object') return;
    if (event === 'done') done = true;
    onEvent({ type: event, ...payload } as StreamEvent);
  });
  const reader = response.body.getReader();
  for (;;) {
    let chunk: ReadableStreamReadResult<Uint8Array>;
    try {
      chunk = await reader.read();
    } catch (error) {
      if (signal.aborted) throw error;
      return done;
    }
    if (chunk.done) {
      parser.flush();
      return done;
    }
    parser.push(chunk.value);
  }
}

/** Sends a message and streams the reply. */
export function sendMessage(conversationId: string, content: string, options: ReplyOptions, signal: AbortSignal, onEvent: (event: StreamEvent) => void) {
  return streamReply(`/assistant/conversations/${conversationId}/messages`, { content, ...options }, signal, onEvent);
}

/** Answers the open question of reply `messageId` with option `optionId` and streams the reply to it. */
export function answerQuestion(conversationId: string, messageId: number, optionId: string, options: ReplyOptions, signal: AbortSignal, onEvent: (event: StreamEvent) => void) {
  return streamReply(`/assistant/conversations/${conversationId}/answer`, { message_id: messageId, option_id: optionId, ...options }, signal, onEvent);
}

/** Generates the last reply again (it failed, was stopped or hit a limit) and streams it. */
export function retryReply(conversationId: string, options: ReplyOptions, signal: AbortSignal, onEvent: (event: StreamEvent) => void) {
  return streamReply(`/assistant/conversations/${conversationId}/retry`, options, signal, onEvent);
}

/** Restores a draft lost to route navigation when the request never started a server reply. */
export function shouldRestoreAbortedDraft(params: {
  manual: boolean;
  hasSelections: boolean;
  hasTrends: boolean;
  replyStarted: boolean;
  movedAway: boolean;
  inExistingChat: boolean;
}): boolean {
  return (params.manual || params.hasSelections || params.hasTrends)
    && !params.replyStarted
    && params.movedAway
    && params.inExistingChat;
}

export function conversationAccessLost(error: unknown) {
  return error instanceof ApiError && [401, 403, 404].includes(error.status);
}

/**
 * Polls the server conversation copy until reply `messageId` stops streaming or hits a terminal
 * status/retry cap, preventing `busy` / `sendingRef` from getting stuck on 5xx or offline faults.
 */
export async function settleReply<T extends { messages: { id: number; status: string }[] }>(
  convId: string,
  messageId: number,
  mine: () => boolean,
  deps: {
    fetchPage: (id: string) => Promise<T>;
    wait?: (ms: number) => Promise<void>;
    now?: () => number;
  },
): Promise<void> {
  const now = deps.now ?? Date.now;
  const wait = deps.wait ?? (ms => new Promise<void>(resolve => setTimeout(resolve, ms)));
  const deadline = now() + 15_000;
  for (let attempt = 0; attempt < 15 && mine() && now() < deadline; attempt += 1) {
    try {
      const page = await deps.fetchPage(convId);
      if (!mine()) return;
      if (!page.messages.some(message => message.id === messageId && message.status === 'streaming')) return;
    } catch (error) {
      if (!(error instanceof ApiError) || conversationAccessLost(error) || error.status === 0 || error.status >= 500) return;
    }
    await wait(1000);
  }
}
