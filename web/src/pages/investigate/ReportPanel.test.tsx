import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import i18n from '../../i18n';
import { TooltipProvider } from '../../ui';
import { ReportPanel } from './ReportPanel';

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
      id: 90, status, run_id: null, reason_code: '', root_cause: 'Connection refused', object: 'payments',
      gaps: ['No trace coverage'], refutation_checks: [{ check: 'Check for retries', result: 'inconclusive', refs: [] }],
      tool_calls: 0, duration_ms: 300, window_start: null, window_end: null, created_at: '2026-11-01T08:05:00Z',
    },
    history: [], auto: { model_configured: true },
  });
  client.setQueryData(['pages', 'by-source', 'report', 90], { items: [{ id: 91, path: '/reports/91' }] });
  client.setQueryData(['pages', 'detail', 91, 'current'], {
    snapshot: { sources: [], blocks: [{ key: 'errors', type: 'chart', state: 'missing', title: 'Errors by service' }] },
  });
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter><TooltipProvider><ReportPanel incidentId={24} /></TooltipProvider></MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

it('shows the unverified candidate and missing evidence before allowing an operator to review it', () => {
  const operator = renderReport('operator', 'awaiting_review');
  const confirm = i18n.t('investigate:review.confirmButton');
  expect(operator).toContain(i18n.t('investigate:panel.candidate'));
  expect(operator).toContain(i18n.t('reports:checklist.passedSummary', { passed: 0, total: 1 }));
  expect(operator).toContain('No trace coverage');
  expect(operator).toContain(confirm);
  expect(operator.indexOf('No trace coverage')).toBeLessThan(operator.indexOf(confirm));
  expect(operator).toContain('Errors by service');
  expect(operator).toContain(i18n.t('reports:blocks.missingData'));
  expect(renderReport('viewer', 'awaiting_review')).not.toContain(confirm);
  expect(renderReport('operator', 'confirmed')).not.toContain(i18n.t('investigate:panel.candidate'));
});
