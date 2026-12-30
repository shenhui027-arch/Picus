import { expect, it, vi } from 'vitest';
import { ApiError, installSessionGuard } from '../../lib/api';
import { conversationSubject, replyStored, sendMessage, settleReply, shouldRestoreAbortedDraft } from './stream';
import type { Message } from './types';

vi.mock('../../i18n', () => ({ default: { language: 'en', exists: () => false } }));

const options = { model_id: 9, use_knowledge: false, reasoning: '' as const, language: 'en' };

function openStream() {
  let stream!: ReadableStreamDefaultController<Uint8Array>;
  const cancel = vi.fn(() => new Promise<void>(() => {}));
  const body = new ReadableStream<Uint8Array>({ start(controller) { stream = controller; }, cancel });
  const fetch = vi.fn(async () => new Response(body));
  vi.stubGlobal('fetch', fetch);
  return { cancel, fetch, push: (text: string) => stream.enqueue(new TextEncoder().encode(text)) };
}

const message = (id: number, role: Message['role'], context?: Message['context']): Message =>
  ({ id, role, content: '', status: 'complete', error: '', notice: '', model_name: '', run_id: null, created_at: '2026-12-03T00:00:00Z', context });

it('restores the incident and window a reloaded conversation was asked about', () => {
  const incident = { kind: 'incident' as const, id: '42', name: '#42 checkout 5xx', from: '2026-12-03T01:00:00Z', to: '2026-12-03T02:00:00Z' };
  expect(conversationSubject([message(1, 'user', incident), message(2, 'assistant'), message(3, 'user'), message(4, 'assistant')])).toEqual({
    kind: 'incident', id: '42', name: '#42 checkout 5xx', range: { from: incident.from, to: incident.to },
  });
  expect(conversationSubject([message(1, 'user'), message(2, 'assistant')])).toBeNull();
});

it('sends a follow-up as coordinates alongside the original question and flushes EOF stream events', async () => {
  const selection = { kind: 'chart' as const, message_id: 7, step_id: 11, component_id: 'latency', from_ms: 1000, to_ms: 2000 };
  const selections = [selection, { kind: 'message' as const, message_id: 13, quote: 'slow requests' },
    { kind: 'page' as const, page: { captured_ms: 3000, scope: '/devices', source: 'disk', label: 'Disk', detail: '39%' } }];
  // Omit trailing blank line to verify parser.flush() runs on EOF.
  const fetch = vi.fn(async (_url: string, _init: RequestInit) => new Response('event: done\ndata: {}'));
  vi.stubGlobal('fetch', fetch);
  try {
    const finished = await sendMessage('12', 'Why?', { model_id: 9, use_knowledge: false, reasoning: '', language: 'en', selections },
      new AbortController().signal, vi.fn());
    expect(finished).toBe(true);
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe('/api/v1/assistant/conversations/12/messages');
    expect(JSON.parse(String(init.body))).toEqual({
      model_id: 9, use_knowledge: false, reasoning: '', language: 'en', content: 'Why?', selections,
    });
  } finally {
    vi.unstubAllGlobals();
  }
});

it('finishes on the first done frame even if the proxy never closes or acknowledges cancellation', async () => {
  const { fetch, cancel, push } = openStream();
  try {
    const receive = vi.fn();
    const result = sendMessage('12', 'Why?', options, new AbortController().signal, receive);
    push('event: text\ndata: {"delta":"answer"}\n\nevent: do');
    push('ne\ndata: {"message":{"id":10,"run_id":27}}\n\nevent: text\ndata: {"delta":"late"}\n\n');
    await expect(result).resolves.toBe(true);
    expect(receive.mock.calls.map(([event]) => event.type)).toEqual(['text', 'done']);
    expect(receive.mock.calls[1][0].message.run_id).toBe(27);
    expect(cancel).toHaveBeenCalledOnce();
    expect(fetch).toHaveBeenCalledOnce();
  } finally {
    vi.unstubAllGlobals();
  }
});

it('renews on heartbeat comments, then releases a silent stream and a stalled status read within 45 seconds', async () => {
  vi.useFakeTimers();
  const { fetch, cancel, push } = openStream();
  try {
    const receive = vi.fn();
    const result = sendMessage('12', 'Why?', options, new AbortController().signal, receive);
    push('event: text\ndata: {"delta":"partial"}\n\n');
    await vi.advanceTimersByTimeAsync(15_000);
    push(': ping\n\n');
    await vi.advanceTimersByTimeAsync(29_999);
    expect(cancel).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    await expect(result).resolves.toBe(false);
    expect(receive).toHaveBeenCalledExactlyOnceWith({ type: 'text', delta: 'partial' });
    expect(cancel).toHaveBeenCalledOnce();
    const fetchPage = vi.fn(() => new Promise<{ messages: Message[] }>(() => {}));
    const cancelPage = vi.fn();
    const check = settleReply('12', 10, () => true, { fetchPage, cancelPage });
    await vi.advanceTimersByTimeAsync(15_000);
    await check;
    expect(cancelPage).toHaveBeenCalledOnce();
    expect(fetchPage).toHaveBeenCalledExactlyOnceWith('12');
    expect(fetch).toHaveBeenCalledOnce();
    expect(vi.getTimerCount()).toBe(0);
  } finally {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  }
});

it('bounds missing headers and aborts an old conversation locally without replaying its question', async () => {
  vi.useFakeTimers();
  try {
    const hanging = vi.fn(() => new Promise<Response>(() => {}));
    vi.stubGlobal('fetch', hanging);
    const first = sendMessage('1', 'One', options, new AbortController().signal, vi.fn());
    await vi.advanceTimersByTimeAsync(30_000);
    await expect(first).resolves.toBe(false);
    expect(hanging).toHaveBeenCalledOnce();

    const { cancel, fetch, push } = openStream();
    const active = new AbortController();
    const receive = vi.fn();
    const second = sendMessage('2', 'Two', options, active.signal, receive);
    push('event: text\ndata: {"delta":"before switch"}\n\n');
    await vi.advanceTimersByTimeAsync(0);
    active.abort();
    await expect(second).rejects.toMatchObject({ name: 'AbortError' });
    expect(receive).toHaveBeenCalledOnce();
    expect(cancel).toHaveBeenCalledOnce();
    expect(fetch).toHaveBeenCalledOnce();
    expect(vi.getTimerCount()).toBe(0);
  } finally {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  }
});

it('preserves a session refusal and does not send the draft under a new account', async () => {
  let owner = 'first';
  const remove = installSessionGuard({ current: () => owner, verify: async () => { owner = 'second'; }, changed: vi.fn() });
  const fetch = vi.fn();
  vi.stubGlobal('fetch', fetch);
  try {
    await expect(sendMessage('12', 'Private', options, new AbortController().signal, vi.fn()))
      .rejects.toMatchObject({ status: 409, code: 'auth.session_changed' });
    expect(fetch).not.toHaveBeenCalled();
  } finally {
    remove();
    vi.unstubAllGlobals();
  }
});

it('keeps the painted turn through stale and streaming pages, then accepts the saved run once', async () => {
  const reply = { id: 10, run_id: 27 };
  const active = { ...message(10, 'assistant'), status: 'streaming' as const, run_id: 27 };
  const note = message(11, 'assistant');
  const finished = { ...message(10, 'assistant'), run_id: 27 };
  expect(replyStored([message(9, 'user'), note], reply)).toBe(false);
  expect(replyStored([active, note], reply)).toBe(false);
  expect(replyStored([finished], { id: 10, run_id: null })).toBe(true);
  expect(replyStored([finished], { id: 12, run_id: 27 })).toBe(true);
  expect(replyStored([finished], { id: 12, run_id: 28 })).toBe(false);
  const fetchPage = vi.fn().mockResolvedValueOnce({ messages: [] }).mockResolvedValueOnce({ messages: [active] })
    .mockResolvedValueOnce({ messages: [finished] });
  await settleReply('1', reply.id, () => true, { runId: reply.run_id, fetchPage, wait: async () => undefined });
  expect(fetchPage).toHaveBeenCalledTimes(3);
  let here = true;
  const readOld = vi.fn(async () => ({ messages: [active] }));
  await settleReply('1', reply.id, () => here, { fetchPage: readOld, wait: async () => { here = false; } });
  expect(readOld).toHaveBeenCalledOnce();
});

it('exits settleReply promptly on 5xx, network errors, and bounded timeout while allowing plain-text draft recovery', async () => {
  for (const status of [401, 403, 404]) {
    const fetchPage = vi.fn().mockRejectedValue(new ApiError(status, 'unavailable'));
    await settleReply('1', 10, () => true, { fetchPage, wait: async () => undefined });
    expect(fetchPage).toHaveBeenCalledOnce();
  }
  await settleReply('1', 10, () => true, {
    fetchPage: vi.fn().mockRejectedValueOnce(new ApiError(502, 'bad gateway', 'bad_gateway')),
    wait: async () => undefined,
  });
  await settleReply('1', 10, () => true, {
    fetchPage: vi.fn().mockRejectedValueOnce(new TypeError('network down')),
    wait: async () => undefined,
  });

  let polls = 0;
  await settleReply('1', 10, () => true, {
    fetchPage: vi.fn(async () => {
      polls += 1;
      return { messages: [{ id: 10, status: 'streaming' }] };
    }),
    wait: async () => undefined,
    now: () => 1_000,
  });
  expect(polls).toBe(15);

  expect(shouldRestoreAbortedDraft({
    manual: true, hasSelections: false, hasTrends: false,
    replyStarted: false, movedAway: true, inExistingChat: true,
  })).toBe(true);
  expect(shouldRestoreAbortedDraft({
    manual: true, hasSelections: false, hasTrends: false,
    replyStarted: true, movedAway: true, inExistingChat: true,
  })).toBe(false);
});
