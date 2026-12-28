import type { SelectionRef } from '../../genui/selection';
import { ApiError, apiError, sessionFetch } from '../../lib/api';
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
// The server sends a comment every 15s. Allow two missed pings, including the wait for headers.
const idleMs = 30_000;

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
  signal.throwIfAborted();
  const request = new AbortController();
  const abort = () => request.abort(signal.reason);
  const expire = () => request.abort();
  let timer = setTimeout(expire, idleMs);
  const touch = () => {
    clearTimeout(timer);
    timer = setTimeout(expire, idleMs);
  };
  const interrupted = new Promise<boolean>((resolve, reject) => {
    request.signal.addEventListener('abort', () => signal.aborted ? reject(signal.reason) : resolve(false), { once: true });
  });
  signal.addEventListener('abort', abort, { once: true });
  try {
    return await Promise.race([readReply(path, body, request.signal, onEvent, touch), interrupted]);
  } finally {
    clearTimeout(timer);
    signal.removeEventListener('abort', abort);
  }
}

async function readReply(path: string, body: object, signal: AbortSignal, onEvent: (event: StreamEvent) => void, touch: () => void): Promise<boolean> {
  const response = await sessionFetch(`/api/v1${path}`, {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', Accept: 'text/event-stream' },
    body: JSON.stringify(body),
    signal,
  });
  signal.throwIfAborted();
  if (!response.ok) {
    throw apiError(response.status, await response.json().catch(() => null));
  }
  if (!response.body) throw new ApiError(0, '', 'assistant.no_stream');

  let done = false;
  const parser = createSseParser(({ event, data }) => {
    if (done || signal.aborted || !eventTypes.has(event)) return;
    let payload: unknown;
    try {
      payload = JSON.parse(data);
    } catch {
      return;
    }
    if (!payload || typeof payload !== 'object') return;
    if (event === 'done') done = true;
    onEvent({ ...payload, type: event } as StreamEvent);
  });
  const reader = response.body.getReader();
  // A proxy may keep the body open after done, or never acknowledge cancellation.
  const cancel = () => { void reader.cancel().catch(() => undefined); };
  signal.addEventListener('abort', cancel, { once: true });
  try {
    while (!done && !signal.aborted) {
      const chunk = await reader.read().catch(() => null);
      if (!chunk || signal.aborted) break;
      if (chunk.done) {
        parser.flush();
        break;
      }
      if (chunk.value.byteLength) touch();
      parser.push(chunk.value);
    }
    return done;
  } finally {
    signal.removeEventListener('abort', cancel);
    if (!signal.aborted) cancel();
    reader.releaseLock();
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

// The start frame can precede assignment of the run. Until then only the message ID is known.
type ReplyIdentity = { id: number; run_id?: number | null };

export function sameReply(message: ReplyIdentity, reply: ReplyIdentity) {
  return message.id === reply.id || (reply.run_id != null && message.run_id === reply.run_id);
}

/** A stale page may not have this turn yet. A later reply also supersedes a retired retry. */
export function replyStored(messages: readonly (ReplyIdentity & { status: string; role?: string; model_name?: string })[], reply: ReplyIdentity) {
  const copy = messages.find(message => sameReply(message, reply));
  if (copy) return copy.status !== 'streaming';
  return messages.some(message => message.id > reply.id && message.role === 'assistant' && (message.run_id || message.model_name));
}

/**
 * Polls the server conversation copy until the reply stops streaming or hits a terminal
 * status/retry cap, preventing `busy` / `sendingRef` from getting stuck on 5xx or offline faults.
 */
export async function settleReply<T extends { messages: (ReplyIdentity & { status: string })[] }>(
  convId: string,
  messageId: number,
  mine: () => boolean,
  deps: {
    runId?: number | null;
    fetchPage: (id: string) => Promise<T>;
    cancelPage?: () => void;
    wait?: (ms: number) => Promise<void>;
    now?: () => number;
  },
): Promise<void> {
  const reply = { id: messageId, run_id: deps.runId };
  const now = deps.now ?? Date.now;
  const wait = deps.wait ?? (ms => new Promise<void>(resolve => setTimeout(resolve, ms)));
  // Bound even the first GET, which can hang just like the stream it is checking.
  const deadline = now() + 15_000;
  let timer: ReturnType<typeof setTimeout>;
  const expired = new Promise<null>(resolve => { timer = setTimeout(() => resolve(null), 15_000); });
  try {
    for (let attempt = 0; attempt < 15 && mine() && now() < deadline; attempt += 1) {
      try {
        const page = await Promise.race([deps.fetchPage(convId), expired]);
        if (!mine()) return;
        if (!page) {
          deps.cancelPage?.();
          return;
        }
        if (replyStored(page.messages, reply)) return;
      } catch (error) {
        if (!(error instanceof ApiError) || conversationAccessLost(error) || error.status === 0 || error.status >= 500) return;
      }
      if (attempt < 14 && await Promise.race([wait(1000), expired]) === null) return;
    }
  } finally {
    clearTimeout(timer!);
  }
}
