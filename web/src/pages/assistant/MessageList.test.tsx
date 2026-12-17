import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import assistant from '../../locales/en/assistant.json';
import { TooltipProvider } from '../../ui';
import { useA2uiReply, type A2uiReply } from './a2ui/context';
import { MessageList } from './MessageList';
import type { Message, Step } from './types';

vi.mock('../../i18n', () => ({ default: { language: 'en' } }));
const replies: A2uiReply[] = [];
vi.mock('./a2ui/ShownUi', async importOriginal => ({
  ...await importOriginal<typeof import('./a2ui/ShownUi')>(),
  ShownUi() {
    replies.push(useA2uiReply());
    return null;
  },
}));

it('allows historical follow-ups only on saved, complete UI replies and shows the original rows on the user message', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant } } });
  const step = { kind: 'tool', name: 'show_ui', status: 'ok', id: 9 } as Step;
  const message: Message = {
    id: 12, role: 'assistant', content: '', status: 'complete', error: '', notice: '', model_name: '', run_id: 4,
    created_at: '2026-12-03T00:00:00Z', steps: [step],
  };
  const selection = { ref: { kind: 'table' as const, message_id: 12, step_id: 9, component_id: 'disk', rows: [0, 2] }, label: 'Disk' };
  const onSelect = vi.fn();
  const messages: Message[] = [
    message,
    { ...message, role: 'user', id: 13, steps: [], content: 'Why?', selection: selection.ref },
    { ...message, id: 14, status: 'failed' },
    { ...message, id: 15, steps: [{ ...step, id: 0 }] },
    { ...message, id: 16, status: 'streaming' },
    { ...message, id: -2 },
  ];
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter>
          <TooltipProvider>
            <MessageList messages={messages.map(message => ({ message }))} conversationId={5} liveId={16}
              enterAfter={20} retryId={null} notices={[]} loadStep={vi.fn()} onRetry={vi.fn()} answering={null}
              onUiAction={vi.fn()} onSelect={onSelect} selection={selection} />
          </TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  expect(replies[0]).toMatchObject({ historical: true, messageId: 12, selection, onSelect, onAction: undefined });
  expect(replies.slice(1).every(reply => !reply.onSelect && !reply.selection && !reply.messageId)).toBe(true);
  expect(onSelect).not.toHaveBeenCalled();
  expect(html).toContain('Reply #12 · Table disk');
  expect(html).toContain('Rows 1, 3');
  expect(html).toContain('Why?');
});
