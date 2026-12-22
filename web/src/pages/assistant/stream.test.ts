import { expect, it, vi } from 'vitest';
import { ApiError } from '../../lib/api';
import { conversationSubject, sendMessage, settleReply, shouldRestoreAbortedDraft } from './stream';
import type { Message } from './types';

vi.mock('../../i18n', () => ({ default: { language: 'en' } }));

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
