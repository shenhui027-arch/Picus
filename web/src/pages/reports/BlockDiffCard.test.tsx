import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import i18n from '../../i18n';
import { TooltipProvider } from '../../ui';
import { BlockDiffCard } from './BlockDiffCard';
import type { DiffViewMode } from './DiffTextViews';
import type { DiffBlock, ResolvedBlock } from './types';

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

function renderDiff(after: DiffBlock, from: DiffBlock = before, previousIssue = false, viewMode: DiffViewMode = 'side-by-side') {
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter><TooltipProvider>
          <BlockDiffCard from={2} to={3} previousIssue={previousIssue} viewMode={viewMode} timezone="UTC"
            change={{ key: from.key, before: from, after, before_index: 0, after_index: 0, changes: ['changed'] }} />
        </TooltipProvider></MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

it('keeps each revision or issue’s evidence even when the two frozen charts share a display ref', () => {
  const legacy: DiffBlock = {
    key: 'rank', title: 'Requests', width: 'full', state: 'ok', type: 'chart', refs: ['display:rank'],
    data: { kind: 'bar', orientation: 'horizontal', categories: Array.from({ length: 8 }, (_, i) => ({ label: 'api-' + i, value: 8 - i })) },
  };
  const draft: DiffBlock = { ...legacy, provenance: {
    origin: 'model', verification: 'unverified', displayed_count: 8, original_count: 10,
  } };
  const bound: DiffBlock = { ...legacy, title: 'Tool results', provenance: {
    origin: 'source', verification: 'verified', evidence_ref: 'm42:E4', displayed_count: 8, original_count: 8,
  } };
  for (const html of [renderDiff(bound, draft), renderDiff(bound, draft, true, 'unified')]) {
    expect(html).toContain('AI example · Unverified · Shown 8/10');
    expect(html).toContain('Verified tool data · [m42:E4] · Shown 8/8');
    expect(html.indexOf('AI example')).toBeLessThan(html.indexOf('Verified tool data'));
    expect(html).not.toContain('Source verification unknown');
  }
  const old = renderDiff(bound, legacy);
  expect(old).toContain('Source verification unknown');
  expect(old.match(/\[m42:E4\]/g)).toHaveLength(1);
});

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

it('shows the same latency increase for comparable revisions and consecutive issues', () => {
  const old = { ...before, data: {
    kind: 'line', window: [0, 60000], unit: 'ms',
    series: [{ label: 'P99', unit: 'ms', original_unit: 's', points: [[0, 800], [60000, 900]],
      original_points: [[0, 0.8], [60000, 0.9]], polarity: 'lower_better' }],
  } };
  const current = (start: number) => ({ ...before, data: {
    kind: 'line', window: [start, start + 60000], unit: 's',
    series: [{ label: 'P99', unit: 's', points: [[start, 1], [start + 60000, 1.1]], polarity: 'lower_better' }],
  } });
  for (const html of [renderDiff(current(0), old), renderDiff(current(120000), old, true)]) {
    expect(html).toContain('+200 ms');
    expect(html).toContain('+22.22%');
  }
  expect(renderDiff(current(120000), old)).not.toContain(i18n.t('reports:diff.numericChanges'));
});
