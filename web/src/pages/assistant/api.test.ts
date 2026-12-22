import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { conversationKey, ConvertReportError, convertConversationReport, useConversation } from './api';

vi.mock('../../i18n', () => ({ default: { language: 'en' } }));

it('withdraws cached replies after access is refused or the conversation disappears', async () => {
  for (const status of [404, 403, 401]) {
    const client = new QueryClient();
    client.setQueryData(conversationKey('2'), { conversation: { id: 2 }, messages: [{ id: 3, content: 'previous answer' }] });
    const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => Response.json({ error: 'unavailable' }, { status }));
    let detail!: ReturnType<typeof useConversation>;
    function Read() {
      detail = useConversation('2');
      return null;
    }
    const read = () => renderToStaticMarkup(createElement(QueryClientProvider, { client }, createElement(Read)));
    try {
      read();
      expect(detail.data?.messages[0].content).toBe('previous answer');
      await detail.refetch();
      read();
      expect(detail.isError).toBe(true);
      expect(detail.data).toBeUndefined();
      expect(client.getQueryData(conversationKey('2'))).toBeNull();
      expect(fetch).toHaveBeenCalledOnce();
    } finally {
      fetch.mockRestore();
      client.clear();
    }
  }
});

it('posts the chosen template for the selected reply and preserves structured validation issues', async () => {
  const request = { template_key: 'latency-degradation', message_id: 12, language: 'zh-TW' };
  const issues = [{ at: 'bindings.latency', code: 'ref_not_found', hint: 'Choose another source.' }];
  const fetch = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
    Response.json({ ok: false, errors: issues }, { status: 422 }),
  );

  try {
    const result = convertConversationReport('23', request);
    await expect(result).rejects.toBeInstanceOf(ConvertReportError);
    await expect(result).rejects.toMatchObject({ issues });
    expect(fetch).toHaveBeenCalledExactlyOnceWith('/api/v1/assistant/conversations/23/report', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(request),
    });
  } finally {
    fetch.mockRestore();
  }
});
