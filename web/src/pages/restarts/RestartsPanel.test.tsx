import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import en from '../../locales/en/restarts.json';
import zh from '../../locales/zh-CN/restarts.json';
import { TooltipProvider } from '../../ui';
import { RestartsPanel } from './RestartsPanel';
import type { Coverage } from './api';

vi.mock('../../i18n', () => ({ default: { language: 'en', t: (key: string) => key } }));

it.each([['en', en], ['zh-CN', zh]] as const)('keeps unknown collection separate from a quiet window in %s', async (lng, restarts) => {
  const i18n = createInstance();
  await i18n.init({ lng, fallbackLng: false, resources: { [lng]: { restarts } } });
  const client = new QueryClient();
  client.setQueryData(['system-info'], { site: { timezone: 'UTC' } });
  const from = '2026-11-01T09:30:00Z';
  const to = '2026-11-08T09:30:00Z';
  const render = (coverage: Coverage, items: unknown[] = []) => {
    client.setQueryData(['restarts', 'list', 'hours=168&device_id=1'], { from, to, items, total: items.length, coverage });
    return renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <TooltipProvider><RestartsPanel scope={{ deviceIds: [1] }} /></TooltipProvider>
        </QueryClientProvider>
      </I18nextProvider>,
    );
  };
  const base = { host: 'device:1', host_name: 'web', form: 'process' as const };
  const blind: Coverage = {
    state: 'unobservable', missing: [{ ...base, reason: 'read_failed' }],
    forms: [{ ...base, state: 'unobservable', first_observed_at: null, through: null, intervals: [] }],
  };
  const unknown = render(blind);
  expect(unknown).toContain('<details class=');
  expect(unknown).not.toContain('<details open=""');
  expect(unknown).toContain(restarts.coverage.unknownTime);
  expect(unknown).toContain(restarts.coverage.check.process);
  expect(unknown).not.toContain(restarts.noRecords);
  expect(render({ state: 'observed', missing: [], through: to, forms: [
    { ...base, state: 'observed', first_observed_at: from, through: to, intervals: [{ from, to }] },
  ] })).toContain(i18n.t('restarts:none', { count: 7 }));
  const withRecord = render(blind, [{ ...base, id: 1, object_key: 'process/1/demo', name: 'demo', up_at: to,
    down_at: null, downtime_ms: null, exit_code: null, reason: 'unknown', source: 'passive', precision: 'exact',
    trigger: 'unknown', restarts: null, incident_id: null }]);
  expect(withRecord).toContain('<ol');
  expect(withRecord).toContain(restarts.coverage.unobservable);
  expect(withRecord).not.toContain('<details open=""');
});
