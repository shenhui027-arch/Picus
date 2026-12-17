import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { createMemoryRouter, MemoryRouter, RouterProvider } from 'react-router';
import { expect, it, vi } from 'vitest';
import i18n from '../../i18n';
import { TooltipProvider } from '../../ui';
import { incidentContextChanged, refreshIncidentContext, type IncidentDetail, type IncidentGroup } from './api';
import { PostmortemPanel } from '../postmortem/PostmortemPanel';
import { GroupImpact, impactEntries, redChange, redSample, relapseAt, screenImpact } from './Impact';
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

it('links a filtered follow-up to its saved review and keeps completion evidence as plain text', () => {
  const client = new QueryClient();
  client.setQueryData(['postmortems', 'action-items', { page: 2, owner: 'Pat', status: 'done' }], {
    total: 51,
    items: [{
      incident_id: 21, postmortem_id: 44, episode_id: 302, episode_number: 2, title: primary.title, service: 'queue',
      item: { owner: 'Pat', text: 'Reduce retries', status: 'done', evidence: 'Ticket <73>' }, overdue: false,
    }],
  });
  const html = renderList(client, 'view=actions&owner=Pat&action_status=done&page=2');
  expect(html).toContain('href="/incidents/21?tab=postmortem&amp;postmortem_id=44"');
  expect(html).toContain(i18n.t('postmortem:history.round', { id: 21, number: 2 }));
  expect(html).toContain('Ticket &lt;73&gt;');
  expect(html).toContain('href="/incidents/21"');
  expect(html).toContain(i18n.t('postmortem:effect.unknown'));
  expect(html).not.toContain(i18n.t('postmortem:effect.pending'));
  expect(html).not.toContain(i18n.t('postmortem:effect.none'));
  expect(html).toContain(i18n.t('postmortem:history.status.done'));
  expect(html).toContain('value="Pat"');
  expect(html).not.toContain(i18n.t('postmortem:items.overdue'));
});

it('keeps the owner shortcut and deadline on the saved round, with mine scoped to the signed-in account', () => {
  const client = new QueryClient();
  const entry = {
    incident_id: 21, postmortem_id: 44, episode_id: 302, episode_number: 2, title: primary.title, service: 'queue',
    item: { owner: 'Pat', text: 'Check queue', status: 'open', due: '2026-11-05' }, overdue: false, due_soon: true,
  };
  client.setQueryData(['postmortems', 'action-items', { page: 1, owner: 'Pat', exactOwner: true, status: 'due_soon' }],
    { total: 1, items: [entry] });
  const due = renderList(client, 'view=actions&owner=Pat&owner_exact=true&action_status=due_soon');
  expect(due).toContain(i18n.t('postmortem:followUps.dueSoonHint'));
  expect(due).toContain(i18n.t('postmortem:followUps.onlyOwner', { owner: 'Pat' }));
  expect(due).toContain('data-tone="warn"');
  expect(due).toContain('postmortem_id=44');
  expect(due).not.toContain(i18n.t('postmortem:followUps.mine'));

  const mine = 'view=actions&action_status=mine&owner=Team&owner_exact=true';
  expect(renderList(client, mine)).toContain(i18n.t('postmortem:followUps.noIdentity'));
  client.setQueryData(['me'], { id: 2, username: 'Pat', display_name: 'Team' });
  client.setQueryData(['postmortems', 'action-items', { page: 1, owner: '', status: 'mine', userId: 2 }],
    { total: 1, items: [entry] });
  const own = renderList(client, mine);
  expect(own).toContain(i18n.t('postmortem:followUps.mineHint', { username: 'Pat' }));
  expect(own).toContain('Check queue');
  expect(own).not.toContain('Team');
  client.setQueryData(['me'], { id: 3, username: 'Dan', display_name: 'Pat' });
  expect(renderList(client, mine)).not.toContain('Check queue');
});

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
  expect(html).toContain(i18n.t('incidents:group.activeCount', { count: 1 }));
  expect(html).toContain('href="/incidents/22#investigation"');
  expect(html).toContain('href="/incidents/21?tab=postmortem"');
  expect(html).toContain(i18n.t('investigate:panel.humanConfirmed'));
  expect(html).not.toContain('href="/incidents/22?tab=postmortem"');
});

it('shows the nearest entry even when its incident is outside the listed members', () => {
  const client = new QueryClient();
  const impact = { member: 84, path: ['queue-01', 'worker', 'public-api'] };
  const group = { id: 49, primary_id: 21, member_count: 65, members: [primary], severity: 'P2', started_at: start, status: 'firing', impact };
  client.setQueryData(['incidents', 'groups', { status: '', severity: '', page: 1 }], { items: [group], total: 1 });
  const list = renderList(client, 'status=all');
  expect(list).toContain(i18n.t('incidents:group.impactEntry', { entry: 'public-api' }));
  expect(list).not.toContain('queue-01');

  const detail = (value: IncidentGroup['impact']) => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter><GroupImpact impact={value} current={21} /></MemoryRouter>
    </I18nextProvider>,
  );
  const multiple = detail({ ...impact, entries: [{ ...impact, node_id: 76 }, { member: 21, path: ['gateway'], node_id: 79 }], truncated: true });
  expect(multiple).toContain('href="/topology?node=76"');
  expect(multiple).toContain(i18n.t('incidents:group.impactMore', { count: 1 }));
  expect(multiple).toContain(i18n.t('incidents:group.impactTruncated'));
  expect(multiple).toContain(i18n.t('incidents:group.impactRelated'));
  const path = detail(impact);
  expect(path).toContain('queue-01 → worker → public-api');
  expect(path).toContain('href="/incidents/84"');
  expect(path).toContain(i18n.t('incidents:group.impactHint'));
  expect(path).toContain(i18n.t('incidents:group.impactDirection'));
  const direct = detail({ member: 21, path: ['gateway'] });
  expect(direct).toContain('gateway');
  expect(direct).toContain(i18n.t('incidents:group.impactDirect'));
  expect(direct).not.toContain('href=');
  expect(direct).not.toContain(i18n.t('incidents:group.impactDirection'));
  for (const missing of [null, { member: 21, path: [] }, { member: 21, path: ['db', ' ', 'api'] }]) {
    expect(detail(missing)).toContain(i18n.t('incidents:group.impactUnknown'));
  }
});

it('shows the group size without extrapolating active incidents from a partial member list', () => {
  const client = new QueryClient();
  const group = { id: 49, primary_id: 21, member_count: 12, members: [primary], severity: 'P2', started_at: start, status: 'firing' };
  client.setQueryData(['incidents', 'groups', { status: '', severity: '', page: 1 }], { items: [group], total: 1 });
  const html = renderList(client, 'status=all');
  expect(html).toContain(i18n.t('incidents:group.members', { count: 12 }));
  expect(html).not.toContain(i18n.t('incidents:group.activeCount', { count: 0 }));
});

it('keeps cycle and incident counts separate and targets the report owner after regrouping', () => {
  const client = new QueryClient();
  const activity = { id: 2, status: 'firing', opened_at: start, last_triggered_at: end, trigger_count: 2 };
  const related_fault = { group_id: 49, title: 'Queue delay', report_id: 61, report_incident_id: 84 };
  client.setQueryData(['incidents', 'alerts', { page: 1, severity: '' }], { items: [{ ...primary, activity, related_fault }], total: 1 });
  const html = renderList(client, 'view=alerts');
  expect(html).toContain(i18n.t('incidents:alerts.triggered', { count: 2 }));
  expect(html).toContain(i18n.t('incidents:list.triggers', { count: 3 }));
  expect(html).toContain('href="/incidents/84?report=61#investigation"');
  expect(html).not.toContain('/incidents/21?report=');
});

it('distinguishes an earlier confirmed postmortem from the active incident and its group', () => {
  const client = new QueryClient();
  const member = { ...primary, id: 22, status: 'firing', title: 'Queue depth' };
  const group = { id: 49, primary_id: 21, member_count: 2, members: [primary, member], severity: 'P2', started_at: start, status: 'firing' };
  client.setQueryData(['incidents', 'groups', { status: '', severity: '', page: 1 }], { items: [group], total: 1 });
  client.setQueryData(['postmortems', 'status', [21, 22]], new Map([[22, { status: 'confirmed', previous: false, postmortem_id: 44 }]]));
  const html = renderList(client, 'status=all');
  expect(html).toContain('href="/incidents/22?tab=postmortem&amp;postmortem_id=44"');
  expect(html).toContain(i18n.t('postmortem:previous.confirmed'));
  expect(html).not.toContain(i18n.t('postmortem:mark.confirmed'));
});

it('refreshes coverage and prior review when a poll crosses a reopen or group change, ignoring free text', () => {
  const before = { incident: primary, group: null, timeline: [] } as unknown as IncidentDetail;
  const line = { id: 1, at: end, kind: 'system' as const, actor: '', text: 'reopened' };
  expect(incidentContextChanged(before, { ...before, timeline: [line] })).toBe(false);
  expect(incidentContextChanged(before, { ...before, timeline: [{ ...line, code: 'reopened' }] })).toBe(true);
  expect(incidentContextChanged(before, { ...before, incident: { ...before.incident, group_id: 80 } })).toBe(true);
  const client = new QueryClient();
  const keys = [['investigate', 'incident', '21'], ['investigate', 'report', 61], ['investigate', 'related', 61],
    ['postmortems', 'incident', 21], ['postmortems', 'status', [21]], ['home', 'incidents']];
  for (const key of keys) client.setQueryData(key, {});
  client.setQueryData(['postmortems', 'incident', 22], {});
  refreshIncidentContext(client, 21);
  for (const key of keys) expect(client.getQueryState(key)?.isInvalidated).toBe(true);
  expect(client.getQueryState(['postmortems', 'incident', 22])?.isInvalidated).toBe(false);
});

function renderPreviousDraft(over: boolean, unassigned = false) {
  const client = new QueryClient();
  client.setQueryData(['me'], { role: 'operator' });
  client.setQueryData(['postmortems', 'incident', 21, 'postmortem_id=44'], {
    eligible: !unassigned, selected_episode_id: unassigned ? null : 900, latest_episode_id: 901,
    episodes: [
      { episode_id: unassigned ? null : 900, episode_number: unassigned ? null : 1, started_at: unassigned ? null : start, postmortem_id: 44, status: 'draft' },
      { episode_id: 901, episode_number: 2, started_at: end, postmortem_id: 45, status: 'confirmed' },
    ], ai: { model_configured: true }, disposal: {}, page: { page_id: 42, version: 3 },
    postmortem: { id: 44, incident_id: 21, status: 'draft', root_cause: 'Backlog', summary: '', lessons: '', version: 1, updated_at: end },
    investigation: unassigned ? null : { report_id: 67, status: 'awaiting_review', root_cause: 'Queue saturation' },
    durations: unassigned ? null : { episode_number: 1, episode_count: 2, detected_at: start, recovered_at: end,
      duration_seconds: 300, detect_seconds: null, recover_seconds: 300, incident_span_seconds: null },
  });
  const router = createMemoryRouter([{ path: '/incidents/21', element: <PostmortemPanel incidentId={21} over={over} /> }],
    { initialEntries: ['/incidents/21?tab=postmortem&postmortem_id=44'] });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <TooltipProvider><RouterProvider router={router} /></TooltipProvider>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  router.dispose();
  return html;
}

it('disables confirmation on reopen even before the cached review updates and links the reviewed report', () => {
  const html = renderPreviousDraft(false);
  expect(html).toContain('Backlog');
  expect(html).toContain(i18n.t('postmortem:reviewEpisode', { number: 1, total: 2 }));
  expect(html).toContain('href="/incidents/21?report=67#investigation"');
  expect(html).toContain(i18n.t('postmortem:import.report', { id: 67, state: i18n.t('postmortem:import.unconfirmed') }));
  const confirm = html.match(/<button\b[^>]*>.*?<\/button>/g)?.find(button => button.includes(i18n.t('postmortem:confirm.button')));
  expect(confirm).toContain('disabled');
});

it('keeps prior reviews distinct after recovery and allows manual confirmation of only the reviewed episode', () => {
  const client = new QueryClient();
  const group = { id: 49, primary_id: 21, member_count: 1, members: [primary], severity: 'P2', started_at: start, status: 'resolved' };
  client.setQueryData(['incidents', 'groups', { status: '', severity: '', page: 1 }], { items: [group], total: 1 });
  client.setQueryData(['postmortems', 'status', [21]], new Map([[21, { status: 'confirmed', previous: true }]]));
  const list = renderList(client, 'status=all');
  expect(list).toContain(i18n.t('postmortem:previous.confirmed'));
  expect(list).not.toContain(i18n.t('postmortem:mark.confirmed'));

  const html = renderPreviousDraft(true);
  expect(html).toContain('href="/reports/42/v/3"');
  expect(html).toContain(i18n.t('postmortem:previous.draft'));
  expect(html).not.toContain(i18n.t('postmortem:import.button'));
  const buttons = html.match(/<button\b[^>]*>.*?<\/button>/g) ?? [];
  expect(buttons.find(button => button.includes(i18n.t('postmortem:draft.button')))).toContain('disabled');
  const confirm = buttons.find(button => button.includes(i18n.t('postmortem:confirm.episode', { number: 1 })));
  expect(confirm).toBeDefined();
  expect(confirm).not.toContain('disabled');
});

it('keeps unassigned history readable by ID without giving it current timings or write controls', () => {
  const html = renderPreviousDraft(true, true);
  expect(html).toContain('Backlog');
  expect(html).toContain(i18n.t('postmortem:rounds.unassigned', { id: 44 }));
  expect(html).toContain(i18n.t('postmortem:rounds.readOnly'));
  expect(html).toContain(i18n.t('postmortem:rounds.compare'));
  expect(html).not.toContain(i18n.t('postmortem:durations.recovered'));
  expect(html).not.toContain('<textarea');
  expect(html).not.toContain(i18n.t('postmortem:confirm.button'));
});

it('shows later rounds as clues without assigning an effectiveness verdict', () => {
  const client = new QueryClient();
  client.setQueryData(['postmortems', 'action-items', { page: 1, owner: '', status: 'done' }], {
    total: 1,
    items: [{
      incident_id: 21, postmortem_id: 44, episode_id: 302, episode_number: 2, title: primary.title, service: 'queue',
      item: { id: 'a', owner: 'Pat', owner_kind: 'team', text: 'Reduce retries', status: 'done', completed_at: start },
      observation: { ends_at: '2026-10-17T00:00:00Z', finished: false, count: 2, latest_at: end },
    }],
  });
  const html = renderList(client, 'view=actions&action_status=done');
  expect(html).toContain(i18n.t('postmortem:effect.clues', { count: 2 }));
  expect(html).toContain(i18n.t('postmortem:effect.pending'));
  expect(html).toContain(i18n.t('postmortem:effect.team'));
  expect(html).not.toContain(i18n.t('postmortem:effect.ineffective'));
});

it.each(['review_due', 'review_overdue'])('keeps %s separate from the action deadline and links to the observed round', status => {
  const client = new QueryClient();
  const overdue = status === 'review_overdue';
  const history = [{ text: 'Original', effect: 'inconclusive', effect_note: 'Check again', evidence: 'Ticket 12',
    reviewed_by: 'Lin', reviewed_at: end, completed_at: start, observation_days: 7 }];
  client.setQueryData(['postmortems', 'action-items', { page: 1, owner: 'Pat', status }], {
    total: 1,
    items: [{
      incident_id: 21, postmortem_id: 44, episode_id: 302, episode_number: 2, title: primary.title, service: 'queue',
      item: { id: 'a', owner: 'Pat', text: 'Limit retries', status: 'done', completed_at: start, review_history: history },
      observation: { ends_at: end, finished: true, count: 1, review_due: true, review_overdue: overdue,
        recurrences: [{ episode_id: 311, episode_number: 3, started_at: end, ended_at: null }] },
    }],
  });
  const html = renderList(client, 'view=actions&owner=Pat&action_status=' + status);
  expect(html).toContain(i18n.t(overdue ? 'postmortem:followUps.reviewOverdueHint' : 'postmortem:followUps.reviewDueHint'));
  expect(html).toContain('href="/incidents/21?tab=postmortem&amp;episode_id=311"');
  expect(html).toContain(i18n.t('postmortem:effect.noEnd'));
  expect(html).toContain('Check again');
  expect(html).toContain('Ticket 12');
  expect(html).not.toContain(i18n.t('postmortem:effect.pending'));
});

it('keeps the all-page review counts when an exact owner and service have no matches for one outcome', () => {
  const client = new QueryClient();
  const filter = { page: 1, status: 'ineffective', owner: 'Pat', ownerKind: 'user', ownerUserId: '5', exactOwner: true, service: 'queue' };
  client.setQueryData(['postmortems', 'action-items', filter], {
    total: 0, items: [],
    summary: { total: 57, review_due: 12, review_overdue: 3, recurring: 5, unavailable: 2, effective: 31, ineffective: 0, inconclusive: 4 },
  });
  const url = 'view=actions&action_status=ineffective&owner=Pat&owner_exact=true&service=queue&owner_kind=user&owner_user_id=5';
  const html = renderList(client, url);
  expect(html).toContain(i18n.t('postmortem:followUps.allStatuses', { count: 57 }));
  expect(html).toContain(i18n.t('postmortem:followUps.noMatch'));
  expect(html).toContain(i18n.t('postmortem:followUps.recurring'));
  expect(html).toContain(i18n.t('postmortem:followUps.clearService', { service: 'queue' }));
  expect(html).toContain('Pat #5');
  for (const other of [url.replace('queue', 'Queue'), url.replace('id=5', 'id=6'), url.replace('user&owner_user_id=5', 'team')]) {
    expect(renderList(client, other)).not.toContain(i18n.t('postmortem:followUps.allStatuses', { count: 57 }));
  }
});

it('scopes both the second page and its all-status totals to the selected date range, owner and service', () => {
  const client = new QueryClient();
  const filter = { page: 2, owner: 'Pat', service: 'queue', status: 'recurring',
    dateField: 'completed', dateFrom: '2026-10-01', dateTo: '2026-10-10' };
  client.setQueryData(['postmortems', 'action-items', filter], {
    total: 51, summary: { total: 63, review_due: 12, review_overdue: 3, recurring: 51, unavailable: 2, effective: 31, ineffective: 0, inconclusive: 4 },
    items: [{
      incident_id: 21, postmortem_id: 44, episode_id: 302, episode_number: 2, title: primary.title, service: 'queue',
      item: { id: 'a', owner: 'Pat', text: 'Limit retries', status: 'done', completed_at: start, effect: 'effective', effect_note: 'Verified by Pat' },
      observation: { ends_at: end, finished: true, count: 1, review_due: false, review_overdue: false,
        recurrences: [{ episode_id: 311, episode_number: 3, started_at: end, ended_at: null }] },
    }],
  });
  const url = 'view=actions&page=2&owner=Pat&service=queue&action_status=recurring&date_field=completed&date_from=2026-10-01&date_to=2026-10-10';
  const html = renderList(client, url);
  expect(html).toContain(i18n.t('postmortem:dates.completed') + ' · 2026-10-01 – 2026-10-10');
  expect(html).toContain(i18n.t('postmortem:followUps.allStatuses', { count: 63 }));
  expect(html).toContain('href="/incidents/21?tab=postmortem&amp;episode_id=311"');
  expect(html).toContain('Verified by Pat');
  for (const other of [url.replace('completed', 'due'), url.replace('10-01', '10-02'), url.replace('10-10', '10-09')]) {
    const changed = renderList(client, other);
    expect(changed).not.toContain('Verified by Pat');
    expect(changed).not.toContain(i18n.t('postmortem:followUps.allStatuses', { count: 63 }));
  }
});

it('matches RED samples to exact interval ends without shifting a missing bucket or losing zero', () => {
  const data = { step: 300, series: {
    requests: [[600000, 150], [900000, 0]], error_rate: [[900000, 0]], p95_ms: [[600000, 80]],
    apdex: [], p50_ms: [], p99_ms: [],
  } } satisfies Parameters<typeof redSample>[0];
  expect(redSample(data, 600)).toEqual({ rps: 0.5, errors: null, latency: 80 });
  expect(redSample(data, 900)).toEqual({ rps: 0, errors: 0, latency: null });
});

it('uses absolute rates, percentage points and signed latency without inferring recovery from missing samples', () => {
  expect(redChange('errors', 0.005, 0.032)).toBe('+2.7');
  expect(redChange('rps', 2, 0)).toBe('-2');
  expect(redChange('latency', 80, 110)).toContain('+30');
  expect(redChange('errors', 0, 0)).toBe('0');
  expect(redChange('latency', 600, null)).toBeNull();
  expect(redChange('errors', null, 0)).toBeNull();
});

it('screens independent entry samples without treating tiny counts or missing metrics as recovery', () => {
  const normal = { rps: 100, errors: 0.01, latency: 100 };
  const spike = { rps: 50, errors: 0.2, latency: 1000 };
  expect(screenImpact(normal, spike)).toMatchObject({ grade: 'multiple', failures: 3000, traffic: true });
  expect(screenImpact(normal, { ...normal, latency: 199 })).toMatchObject({ grade: 'steady' });
  expect(screenImpact(normal, { ...normal, latency: 200 }).grade).toBe('single');
  expect(screenImpact(normal, { ...spike, rps: 5 / 300 }).grade).toBe('insufficient');
  expect(screenImpact(normal, { ...normal, errors: null })).toMatchObject({ grade: 'insufficient', failures: null });
  expect(screenImpact(normal, { ...normal, errors: 0, rps: 0 })).toMatchObject({ grade: 'insufficient', failures: 0 });
  expect(relapseAt('multiple', ['steady', 'multiple', 'steady'])).toBe(1);
  expect(relapseAt('multiple', ['insufficient', 'multiple', undefined])).toBe(-1);
  expect(relapseAt('insufficient', ['steady', 'multiple', 'steady'])).toBe(-1);
});

it('counts a convergent metric scope once without merging namespaces or environments', () => {
  const entry = { member: 1, path: ['worker', 'api'], namespace: 'shop', environment: 'qa', node_id: 9 };
  const entries = [entry, { ...entry, member: 2, path: ['queue', 'api'], node_id: 12 },
    { ...entry, namespace: 'catalog' }, { ...entry, environment: 'prod' }];
  expect(impactEntries({ ...entry, entries })).toEqual([entry, ...entries.slice(2)]);
});

it('distinguishes an algorithm-only investigation from an evidence gap', () => {
  const client = new QueryClient();
  const group = { id: 49, primary_id: 21, member_count: 1, members: [primary], severity: 'P2', started_at: start, status: 'resolved' };
  client.setQueryData(['incidents', 'groups', { status: '', severity: '', page: 1 }], { items: [group], total: 1 });
  for (const [reason, key] of [['no_model', 'algorithm'], ['model_inconclusive', 'insufficient'], ['model_unavailable', 'unavailable']]) {
    client.setQueryData(['investigate', 'incident', 'status', [21]], { statuses: { 21: 'inconclusive' }, reasons: { 21: reason } });
    expect(renderList(client, 'status=all')).toContain(i18n.t('investigate:outcome.' + key));
  }
});
