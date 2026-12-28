import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import notify from '../../locales/en/notify.json';
import { Button, TooltipProvider } from '../../ui';
import { ChannelsSection } from './ChannelsSection';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));
vi.mock('../../ui', async importOriginal => {
  const ui = await importOriginal<typeof import('../../ui')>();
  return { ...ui, Button: vi.fn(ui.Button) };
});

it('blocks tests and resends for disabled channels and preserves the original failure after recipient removal', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { notify } } });
  const client = new QueryClient();
  const channel = { kind: 'email', credentials_ok: true, target: '', last_delivery: null };
  client.setQueryData(['notify', 'channels'], {
    items: [{ ...channel, id: 1, name: 'Old', enabled: false }, { ...channel, id: 2, name: 'Ops', enabled: true }], total: 2,
  });
  const failure = { event: 'workflow', incident_id: null, status: 'failed', attempts: 1, error: 'SMTP 451', created_at: '2026-12-01T09:30:00Z' };
  client.setQueryData(['notify', 'deliveries', 1], {
    items: [
      { ...failure, id: 1, channel_id: 1, channel_name: 'Old' },
      { ...failure, id: 2, channel_id: 2, channel_name: 'Ops', recipient: 'removed@example.org', retry_blocked: true, retry_blocked_reason: 'recipient_removed' },
      { ...failure, id: 3, channel_id: 2, channel_name: 'Ops', recipient: 'active@example.org' },
      {
        ...failure, id: 4, channel_id: 2, channel_name: 'Ops', recipient: 'active@example.org', error: '',
        error_code: 'notify.delivery_abandoned', error_params: { reason: 'step_timeout' }, retry_blocked: true, retry_blocked_reason: 'step_timeout',
      },
    ], total: 4,
  });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter><TooltipProvider><ChannelsSection /></TooltipProvider></MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  const disabled = (label: string) => vi.mocked(Button).mock.calls.filter(([props]) => props.children === label).map(([props]) => !!props.disabled);
  expect(disabled(notify.channels.sendTest)).toEqual([true, false]);
  expect(disabled(notify.deliveries.resend)).toEqual([true, true, false, true]);
  expect(html).toContain(notify.stopReason.channel_disabled);
  expect(html).toContain(notify.stopReason.recipient_removed);
  expect(html).toContain(notify.stopReason.step_timeout);
  expect(html).toContain('removed@example.org');
  expect(html.match(/SMTP 451/g)).toHaveLength(3);
});
