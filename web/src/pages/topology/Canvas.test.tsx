import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { ReactFlowProps } from '@xyflow/react';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { TooltipProvider } from '../../ui';
import { computeAnomalySummary } from './anomaly';
import { TopologyCanvas } from './Canvas';
import { sampleGraph } from './testdata';

vi.mock('../../i18n', async () => {
  const i18n = (await import('i18next')).createInstance();
  const { initReactI18next } = await import('react-i18next');
  await i18n.use(initReactI18next).init({ lng: 'en', fallbackLng: false });
  return { default: i18n, i18n };
});

// Render the real node cards without React Flow's browser-only measurement step.
vi.mock('@xyflow/react', async importOriginal => ({
  ...await importOriginal<typeof import('@xyflow/react')>(),
  ReactFlow: ({ nodes, nodeTypes }: Pick<ReactFlowProps, 'nodes' | 'nodeTypes'>) => nodes?.map(node => {
    if (node.type !== 'topo') return null;
    const Card = nodeTypes!.topo;
    return (
      <div key={node.id} data-id={node.id}>
        <Card
          {...node} type={node.type} dragging={false} draggable={false} deletable={false} selectable={false}
          selected={false} isConnectable={false} positionAbsoluteX={0} positionAbsoluteY={0} zIndex={0}
        />
      </div>
    );
  }),
}));

it('renders three health levels and highlights only the incident chain', () => {
  const graph = sampleGraph();
  const [gateway, order, database, portal, portalApi] = ['web-gateway', 'order-service', 'mysql-primary', 'portal-web', 'portal-api']
    .map(name => graph.nodes.find(node => node.name === name)!);
  order.status = 'warn';
  const nodes = [gateway, order, database, portal, portalApi];
  const ids = new Set(nodes.map(node => node.id));
  const edges = graph.edges.filter(edge => ids.has(edge.from) && ids.has(edge.to));
  const anomaly = computeAnomalySummary(nodes, edges, [], [database.id]);
  const noop = () => undefined;
  vi.stubGlobal('CSS', { escape: (value: string) => value.replaceAll('|', '\\|') });
  try {
    const html = renderToStaticMarkup(
      <QueryClientProvider client={new QueryClient()}>
        <TooltipProvider>
          <TopologyCanvas
            mode="flow" nodes={nodes} edges={edges} now="2026-11-01T00:00:00Z"
            selectedId={null} impact={undefined} impactPending={false} anomalyHighlight={anomaly} onSelect={noop}
            boxSelected={new Set()} onBoxSelect={noop} collapsed={new Set()} onToggleLayer={noop}
            locate={null} onLocate={noop} fitKey="test" hideOffline hostScope={null} onScopeHost={noop}
          />
        </TooltipProvider>
      </QueryClientProvider>,
    );
    const card = (id: number) => html.match(new RegExp(`<div data-id="${id}">.*?</button>`, 's'))?.[0];
    const healthyCard = card(gateway.id);
    expect(healthyCard).toContain('topo-node');
    expect(healthyCard).not.toMatch(/topo-(ring|dot)-(warn|bad)/);
    expect(card(order.id)).toContain('topo-ring-warn');
    expect(card(order.id)).toContain('topo-dot-warn');
    expect(card(database.id)).toContain('topo-ring-bad');
    expect(card(database.id)).toContain('topo-dot-bad');

    const style = html.match(/<style>(.*?)<\/style>/s)?.[1];
    const edgeSelector = (from: number, to: number) => `[data-id="${CSS.escape(`${from}|${to}|flow`)}"]`;
    expect(style).toContain(`${edgeSelector(gateway.id, order.id)}) .react-flow__edge-path{stroke:var(--color-warn)`);
    expect(style).toContain(`${edgeSelector(order.id, database.id)}) .react-flow__edge-path{stroke:var(--color-bad)`);
    expect(style).toContain('.react-flow__edge{opacity:.14}');
    expect(style).not.toContain(edgeSelector(portal.id, portalApi.id));
  } finally {
    vi.unstubAllGlobals();
  }
});
