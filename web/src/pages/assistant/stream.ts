import { ApiError, apiError } from '../../lib/api';
import { createSseParser } from './sse';
import type { StreamEvent } from './types';

export interface SendBody {
  content: string;
  model_id: number | null;
  use_knowledge: boolean;
}

const eventTypes = new Set(['start', 'text', 'step_start', 'step_end', 'notice', 'done']);

/**
 * Posts a message and feeds the answering stream to `onEvent`. Resolves with whether the final
 * `done` event arrived; rejects with the abort error when `signal` fires, or with an ApiError
 * (its `code` says why) when the server refuses the message before streaming.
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
    throw new ApiError(0, '', 'network.unreachable');
  }
  if (!response.ok) throw apiError(response.status, await response.json().catch(() => null));
  if (!response.body) throw new ApiError(0, '', 'request.failed');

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
