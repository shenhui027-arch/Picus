import { expect, it, vi } from 'vitest';
import { conversationSubject } from './stream';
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
