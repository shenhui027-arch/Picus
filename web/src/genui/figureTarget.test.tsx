import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import { TooltipProvider } from '../ui';
import { A2uiReplyContext } from './context';
import { DiagramView } from '../app/genui/diagrams';
import { BarList, Sparkline } from './figures';
import { SourceContext } from './source';

it('preserves snapshot series indices through ranking and scopes multiple references to the source component', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {} } } });
  const onSelect = vi.fn();
  const base = { step_id: 42, message_id: 13, kind: 'component' as const };
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <TooltipProvider>
        <SourceContext.Provider value={{ stepId: 42, originals: new Map([['_picus_0', 'top-requests']]) }}>
          <A2uiReplyContext.Provider value={{ messageId: 13, onSelect, selections: [
            { ref: { ...base, component_id: 'top-requests', field: 'series', rows: [2] }, label: 'Top' },
            { ref: { ...base, component_id: 'flow', field: 'edges', rows: [0] }, label: 'Edge' },
            { ref: { ...base, component_id: 'flow', field: 'nodes', rows: [1] }, label: 'Node' },
            { ref: { ...base, component_id: 'latency', kind: 'chart', from_ms: 1000, to_ms: 3000 }, label: 'Interval' },
          ] }}>
            <BarList componentId="_picus_0" query="requests" evidence={{
              source: 'demo', query: 'requests', start: 0, end: 4,
              items: [1, 7, 15].map((n, i) => ({ labels: { service: String(i) }, points: [[4000, n]] })),
            }} limit={2} />
            <DiagramView componentId="flow" nodes={[{ id: 'a', label: 'Gateway' }, { id: 'b', label: 'Cache' }]}
              edges={[{ from: 'a', to: 'b' }]} />
            <Sparkline componentId="latency" query="p99" evidence={{
              source: 'demo', query: 'p99', start: 0, end: 4, items: [{ labels: {}, points: [[1000, 4], [2000, null], [3000, 7]] }],
            }} />
            <Sparkline componentId="unsaved" query="missing" />
          </A2uiReplyContext.Provider>
        </SourceContext.Provider>
      </TooltipProvider>
    </I18nextProvider>,
  );
  expect(html.match(/<li[^>]*data-figure-target="(\d)"/g)?.map(value => value.slice(-2, -1))).toEqual(['2', '1']);
  expect(html).toMatch(/<li[^>]*data-figure-target="2"[^>]*aria-pressed="true"/);
  expect(html).toMatch(/<g[^>]*data-figure-target="0"[^>]*aria-pressed="true"/);
  expect(html).toMatch(/<div[^>]*data-figure-target="1"[^>]*aria-pressed="true"/);
  expect(html).toContain('left:25%;width:50%');
  expect(html.match(/data-figure-target="whole"/g)).toHaveLength(3);
  expect(onSelect).not.toHaveBeenCalled();
});
