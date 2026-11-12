import { ApiError } from '../../lib/api';
import { createSseParser } from './sse';
import type { StreamEvent } from './types';

/** A send the server refused before the stream began; `code` is the server's machine-readable reason, if any. */
export class SendError extends ApiError {
  constructor(
    status: number,
    message: string,
    readonly code: string,
  ) {
    super(status, message);
  }
}

export interface SendBody {
  content: string;
  model_id: number | null;
  use_knowledge: boolean;
}

const eventTypes = new Set(['start', 'text', 'step_start', 'step_end', 'notice', 'done']);

/**
 * Posts a message and feeds the answering stream to `onEvent`. Resolves with whether the final
 * `done` event arrived; rejects with the abort error when `signal` fires, or with a SendError
 * when the server refuses the message before streaming.
 */
export async function sendMessage(conversationId: string, body: SendBody, signal: AbortSignal, onEvent: (event: StreamEvent) => void): Promise<boolean> {
  let response: Response;
  try {
    response = await fetch(`/api/v1/assistant/conversations/${conversationId}/messages`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', Accept: 'text/event-stream' },
      body: JSON.stringify(body),
      signal,
    });
  } catch (error) {
    if (signal.aborted) throw error;
    throw new SendError(0, '连不上服务器，请检查网络后重试', '');
  }
  if (!response.ok) {
    const payload: unknown = await response.json().catch(() => null);
    const record = payload && typeof payload === 'object' ? (payload as Record<string, unknown>) : {};
    throw new SendError(response.status, typeof record.error === 'string' ? record.error : `请求失败（${response.status}）`, typeof record.code === 'string' ? record.code : '');
  }
  if (!response.body) throw new SendError(0, '服务器没有返回数据流', '');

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
