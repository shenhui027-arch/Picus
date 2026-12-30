import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import type { MouseEvent, ReactNode } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import { api, ApiError } from '../../lib/api';
import notify from '../../locales/en/notify.json';
import { Button, ConfirmDialog, TooltipProvider } from '../../ui';
import type { Delivery } from './api';
import { ChannelsSection } from './ChannelsSection';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));
vi.mock('../../lib/api', async importOriginal => ({
  ...await importOriginal<typeof import('../../lib/api')>(),
  api: vi.fn(async () => ({})),
}));
vi.mock('../../ui', async importOriginal => {
  const ui = await importOriginal<typeof import('../../ui')>();
  return {
    ...ui, Button: vi.fn(ui.Button), ConfirmDialog: vi.fn(ui.ConfirmDialog),
    PopoverContent: ({ children }: { children: ReactNode }) => <>{children}</>,
  };
});

const failure: Delivery = {
  id: 1, channel_id: 2, channel_name: 'Ops', event: 'workflow', incident_id: null, title: 'Alert',
  status: 'failed', attempts: 1, error: 'SMTP 451', created_at: '2026-12-01T09:30:00Z', sent_at: null,
};

async function renderChannels(items: Delivery[], role = 'admin') {
  vi.clearAllMocks();
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { notify } } });
  const client = new QueryClient();
  client.setQueryData(['me'], { role });
  const channel = { kind: 'email', credentials_ok: true, target: '', last_delivery: null };
  client.setQueryData(['notify', 'channels'], {
    items: [{ ...channel, id: 1, name: 'Old', enabled: false }, { ...channel, id: 2, name: 'Ops', enabled: true }], total: 2,
  });
  client.setQueryData(['notify', 'deliveries', 1], { items, total: items.length });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter><TooltipProvider><ChannelsSection /></TooltipProvider></MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  const buttons = (label: string) => vi.mocked(Button).mock.calls.filter(([props]) => props.children === label).map(([props]) => props);
  return { html, client, tests: buttons(notify.channels.sendTest), retries: buttons(notify.deliveries.resend) };
}

it('blocks tests and resends for disabled channels and preserves the original failure after recipient removal', async () => {
  const { html, tests, retries } = await renderChannels([
    { ...failure, channel_id: 1, channel_name: 'Old' },
    { ...failure, id: 2, recipient: 'removed@example.org', retry_blocked: true, retry_blocked_reason: 'recipient_removed' },
    { ...failure, id: 3, recipient: 'active@example.org' },
    {
      ...failure, id: 4, recipient: 'active@example.org', error: '',
      error_code: 'notify.delivery_abandoned', error_params: { reason: 'step_timeout' }, retry_blocked: true, retry_blocked_reason: 'step_timeout',
    },
  ]);
  expect(tests.map(b => !!b.disabled)).toEqual([true, false]);
  expect(retries.map(b => !!b.disabled)).toEqual([true, true, false, true]);
  retries[2].onClick!({} as MouseEvent<HTMLButtonElement>);
  await vi.waitFor(() => expect(api).toHaveBeenCalledWith('/notify/deliveries/3/retry', { method: 'POST', body: {} }));
  expect(html).toContain(notify.stopReason.channel_disabled);
  expect(html).toContain(notify.stopReason.recipient_removed);
  expect(html).toContain(notify.stopReason.step_timeout);
  expect(html).toContain('removed@example.org');
  expect(html.match(/SMTP 451/g)).toHaveLength(3);
});

it('requires an admin to confirm possible duplicates, keeps blocked retries disabled and leaves ordinary skips alone', async () => {
  const unknown: Delivery = { ...failure, status: 'skipped', error: '', error_code: 'notify.delivery_unknown' };
  const items: Delivery[] = [
    {
      ...unknown, delivery_key: 'dd67ebff-9987-488b-bb20-4a6690b26338',
      attempt_history: [{ number: 1, started_at: unknown.created_at, outcome: 'unknown', http_status: 202 }],
    },
    { ...failure, id: 2, duplicate_risk: true, attempts: 3 },
    { ...unknown, id: 3, retry_blocked: true, retry_blocked_reason: 'workflow_cancelled' },
    { ...unknown, id: 4, error_code: undefined },
    { ...failure, id: 5, status: 'sent', duplicate_risk: true },
    {
      ...failure, id: 6, attempts: 2,
      attempt_history: [
        { number: 1, started_at: unknown.created_at, outcome: 'unknown' },
        { number: 2, started_at: '2026-12-01T09:35:00Z', outcome: 'failed' },
      ],
    },
  ];
  const { html, client, retries } = await renderChannels(items);
  expect(html).toContain(notify.status.unknown);
  expect(html).toContain(notify.status.skipped);
  expect(html).toContain(notify.deliveries.duplicateRisk);
  expect(html).toContain(items[0].delivery_key);
  expect(html).toContain('HTTP 202');
  expect(retries.map(b => !!b.disabled)).toEqual([false, false, true, false]);
  const dialogs = vi.mocked(ConfirmDialog).mock.calls.map(([props]) => props);
  expect(dialogs.map(d => d.children)).toEqual([
    notify.deliveries.resendWarning_one.replace('{{count}}', '1'),
    notify.deliveries.resendWarning_other.replace('{{count}}', '3'),
    notify.deliveries.resendWarning_other.replace('{{count}}', '2'),
  ]);
  retries[0].onClick!({} as MouseEvent<HTMLButtonElement>);
  retries[1].onClick!({} as MouseEvent<HTMLButtonElement>);
  expect(client.getMutationCache().getAll()).toHaveLength(0);
  // The cache can advance before the old dialog's click reaches the server.
  client.setQueryData(['notify', 'deliveries', 1], {
    items: items.map(d => d.id === 2 ? { ...d, attempts: 4 } : d), total: items.length,
  });
  vi.mocked(api).mockRejectedValueOnce(new ApiError(409, 'stale', 'notify.retry_confirmation_required'));
  dialogs[1].onConfirm();
  await vi.waitFor(() => expect(client.getQueryState(['notify', 'deliveries', 1])?.isInvalidated).toBe(true));
  expect(vi.mocked(api).mock.calls).toEqual([['/notify/deliveries/2/retry', { method: 'POST', body: { confirmed_attempts: 3 } }]]);
  expect((await renderChannels(items, 'operator')).retries).toHaveLength(0);
  expect(ConfirmDialog).not.toHaveBeenCalled();
});
