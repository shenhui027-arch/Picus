import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter, Route, Routes } from 'react-router';
import { expect, it, vi } from 'vitest';
import changeRuns from '../../locales/en/changeRuns.json';
import { TooltipProvider } from '../../ui';
import { ChangeRunDetailPage } from './ChangeRunDetailPage';
import type { ChangeRun } from './runsApi';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));
// The relative-time widget is client-only; the detail uses absolute dates for both deadlines.
vi.mock('../../ui/Time', async importOriginal => ({ ...await importOriginal<typeof import('../../ui/Time')>(), Ago: () => null }));

it('uses the rollback eligibility and deadline returned by the API', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { changeRuns } } });
  const client = new QueryClient();
  const identity = {
    skill_name: 'NGINX upgrade', revision: 1, content_digest: 'nginx',
    component: 'nginx', from_version: '1.2.3', to_version: '1.2.4',
  };
  const run: ChangeRun = {
    ...identity, id: 42, revision_id: 1, environment: 'test', params: {},
    mode: 'stepwise', status: 'succeeded', requested_by: 'requester',
    created_at: '2026-11-25T10:00:00Z', updated_at: '2026-11-25T12:00:00Z',
    expires_at: '2026-11-26T10:00:00Z', plan_digest: 'plan',
    plan: { ...identity, kind: 'upgrade', roles: [], steps: [], rollback: [], observe_seconds: 0 },
    eligibility: { successes: 0, threshold: 3, eligible: false },
    can_start: false, can_cancel: false, can_rollback: true, can_request_group: false,
  };
  function render(overrides: Partial<ChangeRun> = {}) {
    client.setQueryData(['change-runs', 'one', run.id], { ...run, ...overrides });
    return renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <MemoryRouter initialEntries={['/change-skills/runs/42']}>
            <Routes>
              <Route path="/change-skills/runs/:id" element={<TooltipProvider><ChangeRunDetailPage /></TooltipProvider>} />
            </Routes>
          </MemoryRouter>
        </QueryClientProvider>
      </I18nextProvider>,
    );
  }

  const rollbackButton = /<button\b[^>]*>(?:(?!<\/button>).)*Roll back<\/button>/s;
  expect(render()).toMatch(rollbackButton);
  const expired = render({ can_rollback: false, rollback_unavailable_reason: 'backup_expired' });
  expect(expired).not.toMatch(rollbackButton);
  expect(expired).toContain(changeRuns.reasons.backup_expired);
  const cleaned = render({ status: 'manual', can_rollback: false, reason: 'backup_missing' });
  expect(cleaned).not.toMatch(rollbackButton);
  expect(cleaned).toContain(changeRuns.reasons.backup_missing);

  const plannedAt = '2026-11-27T10:00:00Z';
  const rollingBack = render({
    status: 'rolling_back', can_rollback: false, rollback_expires_at: '2026-11-28T10:00:00Z',
    steps: [{
      run_id: 42, id: 3, seq: 1, attempt: 1, direction: 'rollback', role: 'canary',
      plan_step: 'apply', phase: 'change', action: 'config.restore', device_id: 7, device_name: 'NGINX',
      approval: 'per_step', request_id: 99, status: 'awaiting_approval', already_at: false, created_at: plannedAt,
    }],
  });
  expect(rollingBack).toContain(changeRuns.detail.expiresAt);
  expect(rollingBack).toContain(changeRuns.detail.rollbackExpiresAt);
  expect(rollingBack).toContain('href="/approvals?id=99"');
});
