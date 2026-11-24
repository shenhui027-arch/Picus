import { expect, it, vi } from 'vitest';
import { ConvertReportError, convertConversationReport } from './api';

vi.mock('../../i18n', () => ({ default: { language: 'en' } }));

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
