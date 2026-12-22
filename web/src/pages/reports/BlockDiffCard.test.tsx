import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import i18n from '../../i18n';
import { TooltipProvider } from '../../ui';
import { BlockDiffCard } from './BlockDiffCard';
import type { ResolvedBlock } from './types';

vi.mock('../../i18n', async () => {
  const { createInstance } = await import('i18next');
  const { default: reports } = await import('../../locales/en/reports.json');
  const { default: assistant } = await import('../../locales/en/assistant.json');
  const instance = createInstance();
  await instance.init({ lng: 'en', resources: { en: { reports, assistant } } });
  return { default: instance };
});

const before: ResolvedBlock = {
  key: 'trend', title: 'Latency', width: 'full', state: 'ok', type: 'chart', takeaway: 'All requests',
  data: {
    kind: 'line', window: [0, 120000], unit: 'ms',
    series: [{ label: 'P50', points: [[0, 18], [60000, 20], [120000, 19]] },
      { label: 'P99', points: [[0, 43], [60000, 86], [120000, 55]] }],
  },
};

function renderDiff(after: ResolvedBlock) {
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter><TooltipProvider>
          <BlockDiffCard from={2} to={3} previousIssue={false} viewMode="side-by-side" timezone="UTC"
            change={{ key: before.key, before, after, before_index: 0, after_index: 0, changes: ['changed'] }} />
        </TooltipProvider></MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

it('summarizes width and caption edits without repeating unchanged panels or claiming a move', () => {
  const html = renderDiff({ ...before, width: 'half', takeaway: 'Selected requests' });
  expect(html).toContain(i18n.t('assistant:revision.widths.full'));
  expect(html).toContain(i18n.t('assistant:revision.widths.half'));
  expect(html).not.toContain('data-dash-body');
  expect(html).not.toContain(i18n.t('reports:diff.movedFromTo', { from: 1, to: 1 }));
});

it('shows a filtered chart as a selection change without reporting a fall to zero', () => {
  const html = renderDiff({ ...before, data: {
    kind: 'area', window: [0, 60000], unit: 'ms', series: [{ label: 'P99', points: [[0, 43], [60000, 86]] }],
  } });
  expect(html).toContain(i18n.t('reports:diff.chartChange'));
  expect(html).toContain(i18n.t('reports:diff.rangeChange'));
  expect(html).toContain(i18n.t('reports:diff.seriesChange'));
  expect(html).not.toContain(i18n.t('reports:diff.numericChanges'));
  expect(html.match(/data-dash-body/g)).toHaveLength(2);
});
