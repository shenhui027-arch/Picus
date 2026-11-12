import i18n from '../../i18n';
import { ApiError } from '../../lib/api';
import { createSseParser } from './sse';
import type { Reasoning, StreamEvent } from './types';

/** A send the server refused before the stream began; `code` is the server's machine-readable reason, if any. */
export class SendError extends ApiError {
  constructor(
    status: number,
    message: string,
    readonly code: string,
  ) {
    super(status, message, code);
  }
}

/** What a reply is generated with; the same for a new message and a retry. */
export interface ReplyOptions {
  model_id: number | null;
  use_knowledge: boolean;
  reasoning: Reasoning;
  language: string;
}

const eventTypes = new Set(['start', 'text', 'step_start', 'step_end', 'notice', 'done']);

/**
 * The server's reasons for refusing a reply that the page tells apart; worded under `errors.<code>`
 * in assistant.json, other refusals keep the server's text. The server sends them bare
 * (`no_model`) or with the module prefix (`assistant.no_model`); `replyCode` folds both.
 */
export const replyCodes = { noModel: 'no_model', tooMany: 'too_many', busy: 'busy', notRetryable: 'not_retryable' } as const;
const knownCodes = new Set<string>(Object.values(replyCodes));

export function replyCode(code: string): string {
  return code.startsWith('assistant.') ? code.slice('assistant.'.length) : code;
}

/**
 * Posts to a reply endpoint and feeds the answering stream to `onEvent`. Resolves with whether the
 * final `done` event arrived; rejects with the abort error when `signal` fires, or with a SendError
 * when the server refuses before streaming.
 */
async function streamReply(path: string, body: object, signal: AbortSignal, onEvent: (event: StreamEvent) => void): Promise<boolean> {
  const t = (key: string, options?: Record<string, unknown>) => i18n.t(key, { ns: 'assistant', ...options });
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
    throw new SendError(0, t('errors.unreachable'), '');
  }
  if (!response.ok) {
    const payload: unknown = await response.json().catch(() => null);
    const record = payload && typeof payload === 'object' ? (payload as Record<string, unknown>) : {};
    const code = typeof record.code === 'string' ? replyCode(record.code) : '';
    const message = knownCodes.has(code) ? t(`errors.${code}`) : typeof record.error === 'string' ? record.error : t('errors.failed', { status: response.status });
    throw new SendError(response.status, message, code);
  }
  if (!response.body) throw new SendError(0, t('errors.noStream'), '');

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
    if (chunk.done) return done;
    parser.push(chunk.value);
  }
}

/** Sends a message and streams the reply. */
export function sendMessage(conversationId: string, content: string, options: ReplyOptions, signal: AbortSignal, onEvent: (event: StreamEvent) => void) {
  return streamReply(`/assistant/conversations/${conversationId}/messages`, { content, ...options }, signal, onEvent);
}

/** Generates the last reply again (it failed, was stopped or hit a limit) and streams it. */
export function retryReply(conversationId: string, options: ReplyOptions, signal: AbortSignal, onEvent: (event: StreamEvent) => void) {
  return streamReply(`/assistant/conversations/${conversationId}/retry`, options, signal, onEvent);
}
