import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it } from 'vitest';
import { ChartSelectionProvider, createSelection } from '../../../../packages/ui/src/chartSelection';
import { fullCatalog } from '../../../genui/basicCatalog';
import { chartAttachment } from '../../../genui/selection';
import { prepareSurface } from '../../../genui/surface';
import { TooltipProvider } from '../../../ui';
import type { ResolvedBlock } from '../types';
import { frozenFigureSelection } from './frozenFigureSelection';
import { PageBlockCard } from './PageBlockCard';
import { PageRenderContext } from './RichText';

const origin = { id: 17, version: 3, key: 'ui-7-0' };
const graph = { component: 'Topology', nodes: [{ id: 'a', label: 'Gateway' }, { id: 'b', label: 'Store' }],
  edges: [{ from: 'a', to: 'b', label: 'checkout' }] };

it('keeps the static topology contract separate from live focus and depth', () => {
  const view = (props: object) => prepareSurface({ components: [{ id: 'root', component: 'Topology', ...props }] }, fullCatalog);
  expect(view(graph)?.partial).toBe(false);
  expect(view({ focus: 'Gateway', depth: 2 })?.partial).toBe(false);
  expect(view({ ...graph, focus: 'Gateway' })).toBeNull();
  expect(view({ nodes: graph.nodes })).toBeNull();
  expect(view({ ...graph, edges: [{ from: 'a', to: 'unknown' }] })).toBeNull();
});

it('reopens a saved graph without any live query client and disables selection for a static render', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {}, reports: {}, investigate: {} } } });
  const block: ResolvedBlock = { type: 'table', key: origin.key, title: 'Path', width: 'full', state: 'ok',
    refs: ['display:ui-7-0'], data: { figure: graph,
      columns: ['type', 'id', 'label', 'from', 'to', 'details'].map((label, i) => ({ key: 'c' + (i + 1), label })),
      rows: [{ c1: 'node', c2: 'a', c3: 'Gateway' }, { c1: 'node', c2: 'b', c3: 'Store' },
        { c1: 'edge', c3: 'checkout', c4: 'a', c5: 'b' }] } };
  const render = (staticMode: boolean) => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}><MemoryRouter><TooltipProvider>
      <ChartSelectionProvider scope="reports" limit={32} renderControls={() => null}>
        <PageRenderContext.Provider value={{ sources: new Map([['display:ui-7-0', { kind: 'show_ui' }]]),
          exportMeta: { reportId: origin.id, version: origin.version }, timezone: 'UTC' }}>
          <PageBlockCard block={block} staticMode={staticMode} />
        </PageRenderContext.Provider>
      </ChartSelectionProvider>
    </TooltipProvider></MemoryRouter></I18nextProvider>,
  );
  const interactive = render(false);
  expect(interactive).toContain('Gateway');
  expect(interactive).toContain('checkout');
  expect(interactive).toMatch(/<g[^>]*data-figure-target="0"/);
  expect(interactive).toMatch(/<div[^>]*data-figure-target="1"/);
  expect(interactive).toContain('chart.showTable');
  const staticHtml = render(true);
  expect(staticHtml).toContain('checkout');
  expect(staticHtml).not.toContain('data-figure-target');
  expect(staticHtml).not.toContain('/topology');
});

it('selects nodes and edges together in the frozen version and preserves original rows when clearing a field', () => {
  const store = createSelection(32);
  const selection = () => frozenFigureSelection(origin, 'Path', graph.nodes.length, {
    enabled: true, items: store.items('p'), clear: () => store.clearSource('p'),
    select: (item, append) => store.select('p', item, append),
  }, String);
  const choose = (field: 'nodes' | 'edges' | 'items', rows: number[]) =>
    selection().onSelect?.({ label: 'Path', ref: { message_id: 17, kind: 'component', field, rows } });
  choose('nodes', [1]);
  choose('edges', [0]);
  const attached = chartAttachment('reports', store.snapshot()[0]);
  expect(attached).toMatchObject({ kind: 'report', report: origin, field: 'rows', rows: [1, 2] });
  expect(attached).not.toHaveProperty('message_id');
  expect(attached).not.toHaveProperty('samples');
  const saved = selection();
  expect(saved.selections?.map(s => [s.ref.field, s.ref.rows])).toEqual([['nodes', [1]], ['edges', [0]]]);
  saved.onSelect?.(null, saved.selections![1].ref);
  expect(store.items('p')[0].slice?.rows).toEqual([1]);
  store.undo();
  expect(store.items('p')[0].slice?.rows).toEqual([1, 2]);
  selection().onSelect?.(null, selection().selections!.map(s => s.ref));
  expect(store.items('p')).toEqual([]);
});

it('renders frozen VisualCanvas via isolated sandbox iframe interactively and degrades to summary in static mode', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {}, reports: {}, investigate: {} } } });
  const canvasBlock: ResolvedBlock = {
    type: 'table', key: 'ui-41-0', title: 'Circuit Breaker', width: 'full', state: 'ok',
    refs: ['display:ui-41-0'],
    data: {
      columns: ['field', 'value'].map((label, i) => ({ key: 'c' + (i + 1), label })),
      rows: [
        { c1: 'title', c2: 'Circuit Breaker' },
        { c1: 'subtitle', c2: 'Half-open probe' },
        { c1: 'caption', c2: 'Illustrative state machine' },
      ],
      figure: {
        component: 'VisualCanvas',
        title: 'Circuit Breaker',
        subtitle: 'Half-open probe',
        caption: 'Illustrative state machine',
        height: 280,
        html: '<svg viewBox="0 0 120 40"><rect class="svg-box c-blue" width="120" height="40"/></svg>',
      },
    },
  };
  const client = new QueryClient({ defaultOptions: { queries: { enabled: false, gcTime: 0 } } });
  const renderBlock = (block: ResolvedBlock, staticMode: boolean) => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}><QueryClientProvider client={client}><MemoryRouter><TooltipProvider>
      <ChartSelectionProvider scope="reports" limit={32} renderControls={() => null}>
        <PageRenderContext.Provider value={{
          sources: new Map([[block.refs![0], { kind: 'show_ui' }]]),
          exportMeta: { reportId: origin.id, version: origin.version }, timezone: 'UTC',
        }}>
          <PageBlockCard block={block} staticMode={staticMode} />
        </PageRenderContext.Provider>
      </ChartSelectionProvider>
    </TooltipProvider></MemoryRouter></QueryClientProvider></I18nextProvider>,
  );

  const interactive = renderBlock(canvasBlock, false);
  expect(interactive).toContain('<iframe');
  expect(interactive).toContain('sandbox="allow-scripts"');
  expect(interactive).not.toContain('allow-same-origin');
  expect(interactive).toContain('src="/canvas-sandbox.html"');
  expect(interactive).toContain('Half-open probe');
  expect(interactive).toContain('Illustrative state machine');
  expect(interactive).toContain('chart.showTable');

  const staticHtml = renderBlock(canvasBlock, true);
  expect(staticHtml).not.toContain('<iframe');
  expect(staticHtml).not.toContain('<script');
  expect(staticHtml).toContain('Circuit Breaker');
  expect(staticHtml).toContain('Half-open probe');
  expect(staticHtml).toContain('Illustrative state machine');

  // Table-only frozen figures (WhatIf / CompareCard) and exported canvas summaries render cleanly without unavailable warning.
  const whatIfBlock: ResolvedBlock = {
    type: 'table', key: 'ui-41-1', title: 'Capacity Sim', width: 'full', state: 'ok',
    refs: ['display:ui-41-1'],
    data: {
      columns: ['item', 'kind', 'value', 'detail'].map((label, i) => ({ key: 'c' + (i + 1), label })),
      rows: [{ c1: 'Replicas', c2: 'input', c3: 4, c4: 'key=replicas · range=1–16' }],
      figure: { component: 'WhatIf' },
    },
  };
  const whatIfHtml = renderBlock(whatIfBlock, false);
  expect(whatIfHtml).toContain('Replicas');
  expect(whatIfHtml).not.toContain('a2ui.ops.unavailable');

  const exportedCanvasBlock: ResolvedBlock = {
    ...canvasBlock,
    data: { ...(canvasBlock.data as Record<string, unknown>), figure: { component: 'VisualCanvas' } },
  };
  const exportedCanvasHtml = renderBlock(exportedCanvasBlock, true);
  expect(exportedCanvasHtml).toContain('Illustrative state machine');
  expect(exportedCanvasHtml).not.toContain('a2ui.ops.unavailable');
});
