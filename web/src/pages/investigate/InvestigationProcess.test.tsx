import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import i18n from '../../i18n';
import type { Report } from './api';
import { InvestigationProcess } from './InvestigationProcess';

vi.mock('../../i18n', async () => {
  const { createInstance } = await import('i18next');
  const instance = createInstance();
  const files = import.meta.glob<Record<string, unknown>>('../../locales/en/*.json', { eager: true, import: 'default' });
  const en = Object.fromEntries(Object.entries(files).map(([path, data]) => [path.split('/').at(-1)!.slice(0, -5), data]));
  await instance.init({ lng: 'en', fallbackLng: false, defaultNS: 'common', resources: { en } });
  return { default: instance };
});

function render(client: QueryClient, fields: Partial<Report>) {
  const report = {
    id: 23, run_id: 41, status: 'investigating', duration_ms: 3200, tool_calls: 4,
    input_tokens: 3921, output_tokens: 320, model_name: 'demo-model', ...fields,
  } as Report;
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <InvestigationProcess report={report} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

it('limits live progress to the current run and prioritizes retry notices over a cached tool', () => {
  const client = new QueryClient();
  client.setQueryData(['investigate', 'steps', 23, 41, 'latest', true], {
    items: [{ id: 1, seq: 1, kind: 'tool', name: 'still_running', status: 'running', result: 'detail-only' }],
    total: 3, has_more: true,
  });
  const live = render(client, {});
  expect(live).not.toContain(i18n.t('investigate:viewProcess'));
  expect(live).toContain(i18n.t('investigate:processEarlier', { count: 2 }));
  expect(live).toContain('still_running');
  expect(live).not.toContain('detail-only');
  const retry = render(client, { retry: { attempt: 1, max: 3, wait_ms: 3000 } });
  expect(retry).toContain(i18n.t('assistant:notices.model_retry', { attempt: 1, max: 3, seconds: 3 }));
  expect(retry).not.toContain('still_running');
  expect(render(client, { run_id: 42 })).not.toContain('still_running');
  expect(render(client, { status: 'queued' })).toBe('');
  expect(render(client, { status: 'skipped' })).toBe('');
  const done = render(client, { status: 'failed' });
  expect(done).toContain('aria-haspopup="dialog"');
  expect(done).toContain('demo-model');
  expect(done).not.toContain('still_running');
  expect(done).not.toContain('3.9k');
});

it('does not render cached step results after retention cleanup', () => {
  const client = new QueryClient();
  client.setQueryData(['investigate', 'steps', 23, 41, 'latest', true], {
    items: [{ id: 11, seq: 1, kind: 'tool', name: 'expired_tool', status: 'running' }],
    total: 1, has_more: false,
  });
  const html = render(client, { process_purged_at: '2026-01-02T03:04:05Z' });
  expect(html).toContain(i18n.t('investigate:processPurged'));
  expect(html).not.toContain('expired_tool');
});
