import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import i18n from '../../i18n';
import { TooltipProvider } from '../../ui';
import { IncidentListPage } from './IncidentListPage';

vi.mock('../../i18n', async () => {
  const { createInstance } = await import('i18next');
  const instance = createInstance();
  const files = import.meta.glob<Record<string, unknown>>('../../locales/en/*.json', { eager: true, import: 'default' });
  const en = Object.fromEntries(Object.entries(files).map(([path, data]) => [path.split('/').at(-1)!.slice(0, -5), data]));
  await instance.init({ lng: 'en', fallbackLng: false, defaultNS: 'common', resources: { en } });
  return { default: instance };
});

function renderList(client: QueryClient, search: string) {
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={['/incidents?' + search]}>
          <TooltipProvider>
            <IncidentListPage returnRow={{ current: null }} open={new Set([49])} setOpen={() => undefined} />
          </TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

const start = '2026-10-10T00:00:00Z';
const end = '2026-10-10T00:05:00Z';
const primary = {
  id: 21, title: 'Queue latency', group_id: 49, status: 'resolved', severity: 'P2', firing_count: 2,
  alert_count: 3, started_at: start, flapping: { flapping: false }, reasons: [], source: 'manual',
};

it('shows a group even without an investigation and separates the observation window from alerts still firing', () => {
  const client = new QueryClient();
  const activity = { id: 12, status: 'resolving', opened_at: start, last_triggered_at: start, trigger_count: 1, resolve_after: end };
  client.setQueryData(['incidents', 'alerts', { page: 1, severity: 'P2' }], { items: [{ ...primary, activity }], total: 1 });
  const html = renderList(client, 'view=alerts&severity=P2');
  expect(html).toContain(i18n.t('incidents:group.title', { id: 49 }));
  expect(html).toContain('href="/incidents/21"');
  expect(html).toContain(end);
  expect(html).toContain(i18n.t('incidents:group.firingAlerts', { count: 2 }));
  expect(html).not.toContain('?report=');
});

it('keeps the expanded member accessible and opens the recovered primary’s postmortem separately from investigation', () => {
  const client = new QueryClient();
  const member = { ...primary, id: 22, status: 'firing', title: 'Queue depth' };
  const group = { id: 49, primary_id: 21, member_count: 2, members: [primary, member], severity: 'P2', started_at: start, status: 'firing' };
  client.setQueryData(['incidents', 'groups', { status: '', severity: '', page: 1 }], { items: [group], total: 1 });
  client.setQueryData(['investigate', 'incident', 'status', [21]], { statuses: { 21: 'confirmed' } });
  const html = renderList(client, 'status=all');
  expect(html).toContain('id="incident-member-22"');
  expect(html).toContain('href="/incidents/22#investigation"');
  expect(html).toContain('href="/incidents/21?tab=postmortem"');
  expect(html).toContain(i18n.t('investigate:panel.humanConfirmed'));
  expect(html).not.toContain('href="/incidents/22?tab=postmortem"');
});
