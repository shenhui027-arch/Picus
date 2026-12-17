import { expect, it, vi } from 'vitest';
import { conversationSubject, sendMessage } from './stream';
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

it('sends a follow-up as coordinates alongside the original question', async () => {
  const selection = { kind: 'chart' as const, message_id: 7, step_id: 11, component_id: 'latency', from_ms: 1000, to_ms: 2000 };
  const selections = [selection, { kind: 'message' as const, message_id: 13, quote: 'slow requests' }];
  const fetch = vi.fn(async (_url: string, _init: RequestInit) => new Response('event: done\ndata: {}\n\n'));
  vi.stubGlobal('fetch', fetch);
  try {
    await sendMessage('12', 'Why?', { model_id: 9, use_knowledge: false, reasoning: '', language: 'en', selections },
      new AbortController().signal, vi.fn());
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe('/api/v1/assistant/conversations/12/messages');
    expect(JSON.parse(String(init.body))).toEqual({
      model_id: 9, use_knowledge: false, reasoning: '', language: 'en', content: 'Why?', selections,
    });
  } finally {
    vi.unstubAllGlobals();
  }
});
