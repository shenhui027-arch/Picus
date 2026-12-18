import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import i18n from '../../i18n';
import { ApiError } from '../../lib/api';
import { TooltipProvider } from '../../ui';
import { ReportPanel } from './ReportPanel';
import { ReviewForm } from './ReviewForm';
import type { Report } from './api';
import { reportCitation } from './reportEvidence';

vi.mock('../../i18n', async () => {
  const { createInstance } = await import('i18next');
  const instance = createInstance();
  const files = import.meta.glob<Record<string, unknown>>('../../locales/en/*.json', { eager: true, import: 'default' });
  const en = Object.fromEntries(Object.entries(files).map(([path, data]) => [path.split('/').at(-1)!.slice(0, -5), data]));
  await instance.init({ lng: 'en', fallbackLng: false, defaultNS: 'common', resources: { en } });
  return { default: instance };
});

vi.mock('../../ui/Time', async original => ({
  ...await original<typeof import('../../ui/Time')>(),
  Ago: ({ at }: { at: string }) => <time dateTime={at} />,
}));

function renderReport(role: string, status: string) {
  const client = new QueryClient();
  client.setQueryData(['me'], { role });
  client.setQueryData(['investigate', 'incident', '24'], {
    report: {
      id: 90, incident_id: 24, status, run_id: 505, reason_code: '', root_cause: 'Connection refused', object: 'payments',
      headline: 'Payment errors', rca_agreement: 'top',
      gaps: ['No trace coverage'], refutation_checks: [{ check: 'Check for retries', result: 'inconclusive', refs: [] }],
      tool_calls: 1, duration_ms: 300, window_start: '2026-11-01T07:30:00Z', window_end: '2026-11-01T08:00:00Z', created_at: '2026-11-01T08:05:00Z',
      evidence: [{ ref: 'E1', step_id: 1, tool: 'logs', finding: 'Three refused requests' }],
      actions: [{ kind: 'readonly', title: 'Inspect upstream logs' }],
    },
    history: [], auto: { model_configured: true },
  });
  client.setQueryData(['pages', 'by-source', 'report', 90], { items: [{ id: 91, path: '/reports/91' }] });
  client.setQueryData(['pages', 'detail', 91, 'current'], {
    snapshot: { sources: [], blocks: [{ key: 'errors', type: 'chart', state: 'missing', title: 'Errors by service' }] },
  });
  return renderPanel(client, 24);
}

function renderPanel(client: QueryClient, incidentId: number, reportId?: number) {
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={[`/incidents/${incidentId}${reportId == null ? '' : '?report=' + reportId}`]}>
          <TooltipProvider><ReportPanel incidentId={incidentId} /></TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

it('shows live progress once above the operator clue input and keeps finished processes on demand', () => {
  const live = renderReport('operator', 'investigating');
  const progress = i18n.t('investigate:investigatingNote');
  const clue = i18n.t('investigate:steer.label');
  expect(live.split(progress)).toHaveLength(2);
  expect(live.indexOf(clue)).toBeGreaterThan(live.indexOf(progress));
  expect(live).not.toContain(i18n.t('investigate:viewProcess'));
  expect(renderReport('viewer', 'investigating')).not.toContain(clue);
  const done = renderReport('operator', 'awaiting_review');
  expect(done).toContain(i18n.t('investigate:viewProcess'));
  expect(done).not.toContain(progress);
  expect(done).not.toContain(clue);
});

it('shows the unverified candidate and missing evidence before allowing an operator to review it', () => {
  const operator = renderReport('operator', 'awaiting_review');
  const confirm = i18n.t('investigate:review.confirmButton');
  expect(operator).toContain(i18n.t('investigate:panel.candidate'));
  expect(operator).toContain(i18n.t('reports:refutation.unknown'));
  expect(operator).toContain('No trace coverage');
  expect(operator).toContain(confirm);
  expect(operator).toContain('Three refused requests');
  expect(operator).toContain('Inspect upstream logs');
  expect(operator.indexOf('Three refused requests')).toBeLessThan(operator.indexOf('Inspect upstream logs'));
  expect(operator).toContain('Payment errors');
  expect(operator).toContain(i18n.t('investigate:agreement.top'));
  expect(operator.indexOf('Payment errors')).toBeLessThan(operator.indexOf('Connection refused'));
  expect(operator.indexOf('Connection refused')).toBeLessThan(operator.indexOf(confirm));
  expect(operator.indexOf(confirm)).toBeLessThan(operator.indexOf('Three refused requests'));
  expect(operator).toContain('aria-haspopup="dialog"');
  expect(operator).not.toContain('type="submit"');
  expect(operator).not.toContain(i18n.t('investigate:panel.faultTimeline'));
  expect(operator).toContain('Errors by service');
  expect(operator.indexOf('Three refused requests')).toBeLessThan(operator.indexOf('Errors by service'));
  const row = operator.slice(operator.indexOf('id="evidence-row-0"'), operator.indexOf('Three refused requests'));
  expect(row.slice(row.lastIndexOf('<button'))).toContain('aria-haspopup="dialog"');
  expect(operator).toContain(i18n.t('reports:blocks.missingData'));
  expect(renderReport('viewer', 'awaiting_review')).not.toContain(confirm);
  const confirmed = renderReport('operator', 'confirmed');
  expect(confirmed).not.toContain(i18n.t('investigate:panel.candidate'));
  expect(confirmed).toContain(i18n.t('investigate:panel.humanConfirmed'));
});

it.each(['confirm', 'reject'] as const)('presents evidence, gaps, checks and suggestions before submitting %s', decision => {
  const report = {
    root_cause: 'Connection refused [E1]', object: 'payments',
    evidence: [{ ref: 'E1', step_id: 1, tool: 'logs', finding: 'Three refused requests' }],
    gaps: ['No trace coverage'],
    refutation_checks: [{ check: 'Check for retries', result: 'refuted', refs: ['E1'] }],
    actions: [{ kind: 'readonly', title: 'Inspect upstream logs' }],
  } as Report;
  const form = (pending: boolean) => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={new QueryClient()}>
        <TooltipProvider>
          <ReviewForm report={report} cited={['E1']} systemGaps={['Missing metrics']} decision={decision}
            pending={pending} error={null} onCancel={vi.fn()} onSubmit={vi.fn()} />
        </TooltipProvider>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  const html = form(false);
  const submit = html.indexOf('type="submit"');
  expect(submit).toBeGreaterThan(0);
  for (const finding of ['Three refused requests', 'No trace coverage', 'Missing metrics', 'Check for retries',
    i18n.t('reports:refutation.fail'), 'Inspect upstream logs']) {
    expect(html.slice(0, submit)).toContain(finding);
  }
  expect(form(true)).toMatch(/<button[^>]*type="submit"[^>]*disabled/);
});

it('links the latest ranked evidence and a refuted first choice without confirming a candidate', () => {
  const client = new QueryClient();
  client.setQueryData(['me'], { role: 'viewer' });
  client.setQueryData(['investigate', 'incident', '24'], {
    report: {
      id: 90, incident_id: 24, status: 'awaiting_review', run_id: 505, reason_code: '', root_cause: 'Pool exhausted',
      candidate: 'C2', refutation_checks: [{ check: 'Check upstream', result: 'refuted', refs: ['E1'] }],
      created_at: '2026-11-01T08:05:00Z', tool_calls: 2, duration_ms: 300,
    },
    history: [], auto: { model_configured: true },
  });
  client.setQueryData(['investigate', 'steps', 90, 'tool', 'get_rca_candidates'], {
    status: 'ok', full_result: JSON.stringify({ verdict: 'candidates', candidates: [
      { id: 'C1', object: 'cache', supports: ['Slow'], against: ['Recovered before the incident'] },
      { id: 'C2', object: 'pool', supports: ['Queue growth'] },
    ] }),
  });
  const html = renderPanel(client, 24);
  const summary = html.slice(0, html.indexOf('</nav>'));
  expect(summary).toContain(i18n.t('investigate:status.awaiting_review'));
  expect(summary).toContain(i18n.t('investigate:rca.compareCandidates', { count: 2 }));
  expect(summary).toContain('cache');
  expect(summary).toContain(i18n.t('investigate:rca.mixedEvidence'));
  expect(summary).toContain(i18n.t('investigate:rca.refuted'));
  expect(html).toContain(i18n.t('reports:refutation.fail'));
  expect(html).toContain('id="inv-candidates"');
  expect(html).not.toContain(i18n.t('investigate:panel.humanConfirmed'));
});

it('points to available read-only checks without treating an inconclusive investigation as a finding', () => {
  const html = renderReport('viewer', 'inconclusive');
  expect(html).toContain(i18n.t('reports:detail.nextCheck.readOnly'));
  expect(html).toContain('id="inv-actions"');
  expect(html).not.toContain('Connection refused');
  expect(renderReport('viewer', 'confirmed')).not.toContain(i18n.t('reports:detail.nextCheck.readOnly'));
});

it('keeps the conclusion visible but mounts evidence buttons only after grouping or a snapshot fallback', async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } });
  const lookup = ['pages', 'by-source', 'report', 90];
  const detail = ['pages', 'detail', 91, 'current'];
  client.setQueryData(['investigate', 'incident', '24'], {
    report: {
      id: 90, incident_id: 24, status: 'confirmed', run_id: null, reason_code: '', root_cause: 'Connection refused',
      created_at: '2026-11-01T08:05:00Z', tool_calls: 1, duration_ms: 300,
      evidence: [
        { ref: 'E1', step_id: 1, tool: 'logs', finding: 'Empty logs' },
        { ref: 'E2', step_id: 2, tool: 'metrics', finding: 'Elevated errors' },
      ],
    },
    history: [], auto: { model_configured: true },
  });
  const view = () => renderPanel(client, 24, 90);
  const pending = view();
  expect(pending).toContain('Connection refused');
  expect(pending).toContain('id="inv-evidence"');
  expect(pending).not.toContain('id="evidence-row-');
  client.setQueryData(lookup, { items: [] });
  expect(view()).toContain('id="evidence-row-0"');
  client.setQueryData(lookup, { items: [{ id: 91, path: '/reports/91' }] });
  expect(view()).not.toContain('id="evidence-row-');
  await client.prefetchQuery({ queryKey: detail, queryFn: () => Promise.reject(new ApiError(404, 'Unavailable')) });
  expect(view()).toContain('id="evidence-row-0"');
  client.setQueryData(detail, {
    snapshot: { sources: [], blocks: [{ key: 'evidence', type: 'evidence', data: { rows: [{ ref: 'E1', state: 'empty' }] } }] },
  });
  const grouped = view();
  expect(grouped).not.toContain('id="evidence-row-0"');
  expect(grouped).toContain('id="evidence-row-1"');
});

it('preserves original findings and links only the cited evidence in this report, including folded aliases', () => {
  const client = new QueryClient();
  const finding = 'Unchanged  [E12]\n  last line';
  const action = 'Review [E7, E13][E99] and compare E7';
  client.setQueryData(['investigate', 'incident', '24'], {
    report: {
      id: 90, incident_id: 24, status: 'confirmed', run_id: null, reason_code: '', root_cause: 'A finding',
      created_at: '2026-11-01T08:05:00Z', tool_calls: 2, duration_ms: 300,
      evidence: [
        { ref: 'E12', step_id: 0, tool: 'logs', finding },
        { ref: 'E7', step_id: 42, tool: 'metrics', finding: 'Original record' },
        { ref: 'E13', step_id: 42, tool: 'metrics', finding: 'Reused record' },
      ],
      actions: [{ kind: 'approval', title: action, request_id: 48 }],
    },
    history: [], auto: { model_configured: true },
  });
  client.setQueryData(['pages', 'by-source', 'report', 90], { items: [{ id: 91, path: '/reports/91' }] });
  client.setQueryData(['pages', 'detail', 91, 'current'], {
    snapshot: {
      sources: [{ ref: 'E99', kind: 'logs' }],
      blocks: [{ key: 'evidence', type: 'evidence', data: { rows: [{ ref: 'E7', refs: ['E13'], state: 'normal' }] } }],
    },
  });
  const html = renderPanel(client, 24);
  expect(html).toContain(finding);
  expect(html).toContain(i18n.t('investigate:panel.normalEvidence', { count: 2 }));
  expect(html).not.toContain('Original record');
  expect(html).not.toContain('Reused record');
  expect(html.replace(/<[^>]+>/g, '')).toContain(action);
  expect(html).toContain('aria-label="Locate evidence E7"');
  expect(html).toContain('aria-label="Locate evidence E13"');
  expect(html).not.toContain('aria-label="Locate evidence E99"');
  expect(html).toContain('href="/approvals?scope=all&amp;id=48"');
});

it('identifies the incident linked to a group report independently of the primary incident', () => {
  const client = new QueryClient();
  client.setQueryData(['me'], { role: 'viewer' });
  client.setQueryData(['investigate', 'incident', '808'], {
    report: null, history: [], auto: { model_configured: true },
    group: { group_id: 309, covered_by: { incident_id: 822, report_id: 441, status: 'investigating' } },
  });
  const panel = renderPanel(client, 808);
  expect(panel).toContain('#309');
  expect(panel).toContain(i18n.t('investigate:panel.linkedIncident'));
  expect(panel).toContain('#822');
  expect(panel).toContain('href="/incidents/822?report=441#investigation"');
  expect(panel).not.toContain(i18n.t('investigate:startOwn', { id: 808 }));
});

it('provides both the newer group coverage and the incident’s own report without mixing their findings', () => {
  const client = new QueryClient();
  client.setQueryData(['me'], { role: 'viewer' });
  const report = {
    id: 112, incident_id: 808, status: 'confirmed', trigger: 'auto', root_cause: 'Previous incident finding',
    reason_code: '', reason_params: { investigated: 807 }, run_id: null, created_at: '2026-11-01T08:05:00Z', duration_ms: 100, tool_calls: 0,
  };
  client.setQueryData(['investigate', 'incident', '808'], {
    report, history: [report], auto: { model_configured: true },
    group: { group_id: 309, joined_late: { incident_id: 822, report_id: 441, status: 'confirmed' } },
  });
  const group = renderPanel(client, 808);
  expect(group).toContain(i18n.t('investigate:group.joinedLate', { id: 808 }));
  expect(group).toContain('href="/incidents/822?report=441#investigation"');
  expect(group).toContain(report.root_cause);
  const own = renderPanel(client, 808, 112);
  expect(own).toContain(report.root_cause);
  expect(own).toContain('href="/incidents/807"');
  expect(own).toContain(i18n.t('investigate:group.viewReport', { id: 441 }));
  expect(own).not.toContain(i18n.t('investigate:rerun'));
});

it('keeps a member’s pending decision visible when another incident has a newer covering report', () => {
  const client = new QueryClient();
  client.setQueryData(['me'], { role: 'viewer' });
  const report = {
    id: 112, incident_id: 808, status: 'awaiting_review', trigger: 'manual', root_cause: 'Member candidate',
    reason_code: '', reason_params: {}, run_id: null, created_at: '2026-11-01T08:05:00Z', duration_ms: 100, tool_calls: 0,
  };
  client.setQueryData(['investigate', 'incident', '808'], {
    report, history: [report], auto: { model_configured: true },
    group: { group_id: 309, covered_by: { incident_id: 822, report_id: 441, status: 'confirmed' } },
  });
  const html = renderPanel(client, 808);
  expect(html).toContain('Member candidate');
  expect(html).toContain('href="/incidents/822?report=441#investigation"');
});

it('keeps an explicit report pinned while resolving its current incident, even if history is stale', () => {
  const client = new QueryClient();
  client.setQueryData(['me'], { role: 'operator' });
  const requested = {
    id: 441, incident_id: 808, status: 'awaiting_review', trigger: 'auto', root_cause: 'Original finding', object: 'payments',
    run_id: null, reason_code: '', created_at: '2026-11-01T08:05:00Z', duration_ms: 300, tool_calls: 0,
  };
  const latest = { ...requested, id: 901, incident_id: 822, root_cause: 'Unrelated finding' };
  client.setQueryData(['investigate', 'incident', '822'], {
    report: latest, history: [latest], auto: { model_configured: true },
    group: { group_id: 309, covered_by: { incident_id: 827, report_id: 999, status: 'confirmed' } },
  });
  const loading = renderPanel(client, 822, 441);
  expect(loading).toContain(i18n.t('investigate:loading'));
  expect(loading).not.toContain('#999');
  expect(loading).not.toContain(latest.root_cause);

  client.setQueryData(['investigate', 'report', 441], requested);
  const moved = renderPanel(client, 822, 441);
  expect(moved).toContain('href="/incidents/808?report=441#investigation"');
  expect(moved).not.toContain('#999');
  expect(moved).not.toContain(latest.root_cause);
  expect(moved).not.toContain(requested.root_cause);
  expect(moved).not.toContain(i18n.t('investigate:review.confirmButton'));
  expect(moved).not.toContain(i18n.t('investigate:rerun'));

  client.setQueryData(['investigate', 'incident', '808'], {
    report: null, history: [], auto: { model_configured: true },
    group: { group_id: 309, covered_by: { incident_id: 822, report_id: 441, status: 'investigating' } },
  });
  const linked = renderPanel(client, 808, 441);
  expect(linked).toContain(requested.root_cause);
  expect(linked).toContain(i18n.t('investigate:panel.readOnly'));
  expect(linked).not.toContain('id="inv-review"');
  expect(linked).not.toContain(i18n.t('investigate:review.confirmButton'));
  expect(linked).not.toContain('href="/incidents/822?report=441#investigation"');
});

it('does not silently follow the latest report when an explicit ID is invalid', () => {
  const client = new QueryClient();
  client.setQueryData(['investigate', 'incident', '822'], {
    report: null, history: [], auto: {}, group: { group_id: 309, covered_by: { incident_id: 827, report_id: 999 } },
  });
  const panel = renderPanel(client, 822, 0);
  expect(panel).toContain(i18n.t('investigate:panel.showCurrent'));
  expect(panel).not.toContain('#999');
});

it.each([403, 404])('offers retry without substituting another report on HTTP %i', async status => {
  const client = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } });
  client.setQueryData(['me'], { role: 'operator' });
  client.setQueryData(['investigate', 'incident', '822'], {
    report: null, history: [], auto: { model_configured: true },
    group: { group_id: 309, covered_by: { incident_id: 827, report_id: 999, status: 'confirmed' } },
  });
  await client.prefetchQuery({ queryKey: ['investigate', 'report', 441], queryFn: () => Promise.reject(new ApiError(status, 'Unavailable')) });
  const panel = renderPanel(client, 822, 441);
  expect(panel).toContain('#441');
  expect(panel).toContain(i18n.t('investigate:retry'));
  expect(panel).not.toContain('#999');
  expect(panel).not.toContain(i18n.t('investigate:startOwn', { id: 822 }));
});

it('rejects missing and mismatched evidence, then retries the original citation without caching a bad response', async () => {
  const client = new QueryClient();
  const source = { ref: 'E3', step_id: 3, tool: 'query_traces', finding: 'timeout' };
  const citation = reportCitation(client, 11, source);
  const read = vi.fn()
    .mockResolvedValueOnce(Response.json({ items: [] }))
    .mockResolvedValueOnce(Response.json({ step: { id: 2 }, availability: 'full' }))
    .mockResolvedValueOnce(Response.json({ step: { id: 3, name: source.tool, summary: 'timeout' }, availability: 'summary' }));
  vi.stubGlobal('fetch', read);
  try {
    await expect(citation.loadFull!()).rejects.toThrow(i18n.t('investigate:stepMissing'));
    await expect(citation.loadFull!()).rejects.toThrow(i18n.t('investigate:stepMissing'));
    await expect(citation.loadFull!()).resolves.toMatchObject({ stepId: 3, ref: 'E3', summaryOnly: true });
  } finally {
    vi.unstubAllGlobals();
  }
});

it('loads only the cited archive, sharing an in-flight read across aliases while preserving the original reference', async () => {
  const client = new QueryClient();
  const fetch = vi.fn(async () => new Response(JSON.stringify({
    step: { id: 42, ref: 'E2', name: 'query_promql', status: 'ok', result: 'digest', full_result: 'archived rows', truncated: true },
    availability: 'full',
  })));
  vi.stubGlobal('fetch', fetch);
  try {
    const source = { ref: 'E2', step_id: 42, tool: 'query_promql', finding: 'Elevated latency' };
    const first = reportCitation(client, 90, source);
    const alias = reportCitation(client, 90, { ...source, ref: 'E7' });
    expect(fetch).not.toHaveBeenCalled();
    const records = await Promise.all([first.loadFull!(), alias.loadFull!()]);
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(fetch).toHaveBeenCalledWith('/api/v1/investigations/90/evidence/42', expect.anything());
    expect(records[0]).toMatchObject({ ref: 'E2', result: 'archived rows', truncated: false });
    expect(records[1]).toMatchObject({ ref: 'E7', result: 'archived rows' });
    expect(reportCitation(client, 90, { ...source, step_id: 0 })).toMatchObject({ summaryOnly: true, loadFull: undefined });
  } finally {
    vi.unstubAllGlobals();
  }
});
