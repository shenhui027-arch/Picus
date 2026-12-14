import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it } from 'vitest';
import { loadDocumentI18n } from '../../i18n';
import { IncidentHistory } from './ReviewHistory';
import { PostmortemPanel } from './PostmortemPanel';
import { useReviewReturn } from './ReviewReturn';

it('shows confirmed history before recovery with distinct action statuses and links to the original review and case', async () => {
  const i18n = await loadDocumentI18n('en', ['postmortem']);
  const client = new QueryClient();
  client.setQueryData(['me'], { role: 'viewer' });
  client.setQueryData(['system-info'], { site: { timezone: 'Asia/Taipei' } });
  const history = {
    incident_id: 23, postmortem_id: 42, episode_number: 2, episode_id: 50, started_at: '2025-09-18T06:00:00Z',
    same_incident: false, service: 'worker', title: 'Slow jobs', root_cause: 'Lock contention',
    case: { document_id: 19, stale: true },
    action_items: [
      { id: 'fix-1', effect: 'ineffective', effect_note: 'Queue still stalled', text: 'Reduce retries', status: 'done', owner: 'Lin', due: '2001-01-01', evidence: 'Verified in drill #73' },
      { text: 'Update guide', status: 'open', owner: '' },
      { text: 'Rate limit', status: 'open', owner: 'Pat', due: '2001-01-02' },
    ],
  };
  client.setQueryData(['postmortems', 'incident', 71], {
    eligible: false, postmortem: null, selected_episode_id: 73, history: [history],
  });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={['/incidents/71?tab=postmortem']}>
          <PostmortemPanel incidentId={71} over={false} />
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  const t = i18n.getFixedT('en', 'postmortem');
  expect(html).toContain('href="/incidents/23?tab=postmortem&amp;postmortem_id=42"');
  expect(html).toContain('href="/knowledge/documents/19"');
  expect(html).toContain(t('history.sameService', { service: 'worker' }));
  expect(html).toContain(t('case.stale'));
  expect(html).toContain('Lock contention');
  expect(html).toContain('Verified in drill #73');
  for (const status of ['done', 'open', 'overdue']) expect(html).toContain(t(`history.${status}`, { count: 1 }));
  expect(html).toContain(t('history.unassigned'));
  expect(html).toContain(t('items.noDue'));
  expect(html).toContain('Pat');
  expect(html).toContain('2001-01-02');
  expect(html).not.toContain(t('empty.start'));
  expect(html).not.toContain('<input');

  const overview = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={['/incidents/71']}>
          <IncidentHistory incidentId={71} />
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  expect(overview).toContain(t('history.scope'));
  expect(overview).toContain('id="overview-history-42"');
  expect(overview).toContain('href="/incidents/23?tab=postmortem&amp;postmortem_id=42#follow-up-42-fix-1"');
  expect(overview).toContain(t('effect.ineffective'));
  expect(overview).toContain('Queue still stalled');
  expect(overview).not.toContain(t('effect.effective'));
  expect(overview).not.toContain('<input');
});

it('returns only to a specific internal episode, preserving the time window and matched row', async () => {
  const i18n = await loadDocumentI18n('en', ['postmortem']);
  function ReturnLink() {
    return useReviewReturn();
  }
  const render = (incident: unknown, overview = false) => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter initialEntries={[{ pathname: '/knowledge/documents/19', state: {
        reviewReturn: { overview, incident, episode: 73, review: 42, window: { from: '100', to: '200', snapshot: 'private' } },
      } }]}>
        <ReturnLink />
      </MemoryRouter>
    </I18nextProvider>,
  );
  expect(render(71)).toContain('href="/incidents/71?tab=postmortem&amp;episode_id=73&amp;from=100&amp;to=200#review-history-42"');
  expect(render(71, true)).toContain('href="/incidents/71?from=100&amp;to=200#overview-history-42"');
  expect(render('https://invalid.example')).toBe('');
});

it('returns from a possible recurrence to the saved review and its precise follow-up', async () => {
  const i18n = await loadDocumentI18n('en', ['postmortem']);
  function ReturnLink() {
    return useReviewReturn();
  }
  const render = (action: unknown) => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter initialEntries={[{ pathname: '/incidents/71', search: '?tab=postmortem&episode_id=98', state: {
        clueReturn: { incident: 71, review: 42, action, window: { range: '1h', episode_id: '99' } },
      } }]}><ReturnLink /></MemoryRouter>
    </I18nextProvider>,
  );
  expect(render('legacy-2')).toContain('href="/incidents/71?tab=postmortem&amp;postmortem_id=42&amp;range=1h#follow-up-42-legacy-2"');
  expect(render('../bad#link')).toBe('');
});
