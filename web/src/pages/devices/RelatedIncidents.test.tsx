import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import devices from '../../locales/en/devices.json';
import incidents from '../../locales/en/incidents.json';
import ui from '../../locales/en/ui.json';
import { TooltipProvider } from '../../ui';
import { RelatedIncidents } from './RelatedIncidents';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));

it('offers continuation even for an empty partial page and keeps unverified incidents out of the active count', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', fallbackLng: false, resources: { en: { devices, incidents, ui } } });
  const client = new QueryClient();
  const render = (overrides: Record<string, unknown>) => {
    client.setQueryData(['assets', 'hosts/731', 'incidents', ''], {
      state: 'ok', window_days: 7, truncated: false, items: [], ...overrides,
    });
    return renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <MemoryRouter>
            <TooltipProvider><RelatedIncidents path="hosts/731" scope="host" /></TooltipProvider>
          </MemoryRouter>
        </QueryClientProvider>
      </I18nextProvider>,
    );
  };
  const none = i18n.t('devices:incidents.none', { count: 7 });
  const partial = render({ truncated: true, next_cursor: 'next' });
  expect(partial).toContain(devices.incidents.truncated);
  expect(partial).toContain(ui.pagination.next);
  expect(partial).not.toContain(none);
  expect(render({ truncated: true })).not.toContain(none);
  const scanned = render({ truncated: true, next_cursor: 'next', truncated_reason: 'candidate_limit', scanned: 200 });
  expect(scanned).toContain(i18n.t('devices:incidents.candidate_limit', { scanned: 200 }));
  expect(scanned).not.toContain(none);
  expect(render({ state: 'not_in_topology' })).toContain(devices.incidents.notInTopology);
  expect(render({})).toContain(none);

  const uncertain = render({
    items: [{ id: 8101, status: 'firing', severity: 'P2', started_at: '2026-12-01T00:00:00Z', title: 'Cache', match: 'direct', ambiguous: true }],
  });
  expect(uncertain).toContain(devices.incidents.ambiguous);
  expect(uncertain).toContain('href="/incidents/8101"');
  expect(uncertain).toContain('#8101');
  expect(uncertain).not.toContain(`>${devices.incidents.active}<`);
});
