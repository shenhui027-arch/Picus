import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { ReactFlowProps } from '@xyflow/react';
import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { TooltipProvider } from '../../ui';
import { computeAnomalySummary } from './anomaly';
import { TopologyCanvas } from './Canvas';
import { sampleGraph } from './testdata';

const { captureFlow } = vi.hoisted(() => ({
  captureFlow: vi.fn<(props: Pick<ReactFlowProps, 'nodes' | 'edges'>) => void>(),
}));

vi.mock('../../i18n', async () => {
  const i18n = (await import('i18next')).createInstance();
  const { initReactI18next } = await import('react-i18next');
  await i18n.use(initReactI18next).init({ lng: 'en', fallbackLng: false });
  return { default: i18n, i18n };
});

// Render the real node cards without React Flow's browser-only measurement step.
vi.mock('@xyflow/react', async importOriginal => ({
  ...await importOriginal<typeof import('@xyflow/react')>(),
  ReactFlow: ({ nodes, edges, nodeTypes }: Pick<ReactFlowProps, 'nodes' | 'edges' | 'nodeTypes'>) => {
    captureFlow({ nodes, edges });
    return nodes?.map(node => {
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
    });
  },
}));

beforeEach(() => {
  captureFlow.mockClear();
  vi.stubGlobal('CSS', { escape: (value: string) => value.replaceAll('|', '\\|') });
});
afterEach(() => vi.unstubAllGlobals());

function renderCanvas(props: Pick<Parameters<typeof TopologyCanvas>[0], 'mode' | 'nodes' | 'edges' | 'anomalyHighlight'> & { selectedId?: number }) {
  const noop = () => undefined;
  return renderToStaticMarkup(
    <QueryClientProvider client={new QueryClient()}>
      <TooltipProvider>
        <TopologyCanvas
          now="2026-11-01T00:00:00Z" selectedId={null} impact={undefined} impactPending={false} onSelect={noop}
          boxSelected={new Set()} onBoxSelect={noop} collapsed={new Set()} onToggleLayer={noop}
          locate={null} onLocate={noop} fitKey="test" hideOffline hostScope={null} onScopeHost={noop}
          {...props}
        />
      </TooltipProvider>
    </QueryClientProvider>,
  );
}

it('renders three health levels and highlights only the incident chain', () => {
  const graph = sampleGraph();
  const [gateway, order, database, portal, portalApi] = ['web-gateway', 'order-service', 'mysql-primary', 'portal-web', 'portal-api']
    .map(name => graph.nodes.find(node => node.name === name)!);
  order.status = 'warn';
  const nodes = [gateway, order, database, portal, portalApi];
  const ids = new Set(nodes.map(node => node.id));
  const edges = graph.edges.filter(edge => ids.has(edge.from) && ids.has(edge.to));
  const anomaly = computeAnomalySummary(nodes, edges, [], [database.id]);
  const html = renderCanvas({ mode: 'flow', nodes, edges, anomalyHighlight: anomaly });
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
  const backgroundOpacity = Number(style?.match(/\.react-flow__edge\{opacity:([\d.]+)\}/)?.[1]);
  const backgroundNodeDim = Number(style?.match(/\.react-flow__node\{--topo-dim:([\d.]+)\}/)?.[1]);
  expect(backgroundOpacity).toBeGreaterThanOrEqual(0.25);
  expect(backgroundOpacity).toBeLessThan(1);
  expect(backgroundNodeDim).toBeGreaterThanOrEqual(0.35);
  expect(backgroundNodeDim).toBeLessThan(1);
  expect(style).not.toContain(edgeSelector(portal.id, portalApi.id));
});

it('puts a component without observed calls in the collapsed dock without changing the main layout', () => {
  const graph = sampleGraph();
  const [gateway, order, redis] = ['web-gateway', 'order-service', 'redis-sentinel-1']
    .map(name => graph.nodes.find(node => node.name === name)!);
  const call = graph.edges.find(edge => edge.relation === 'calls' && edge.from === gateway.id && edge.to === order.id)!;
  const positions = () => captureFlow.mock.lastCall?.[0].nodes?.map(({ id, position }) => ({ id, position }));

  renderCanvas({ mode: 'flow', nodes: [gateway, order], edges: [call] });
  const mainPositions = positions();
  expect(mainPositions?.map(node => node.id)).toEqual(expect.arrayContaining([String(gateway.id), String(order.id)]));

  const html = renderCanvas({ mode: 'flow', nodes: [gateway, order, redis], edges: [call] });
  expect(positions()).toEqual(mainPositions);
  const collapsedButtons = html.match(/<button\b[^>]*aria-expanded="false"[^>]*>.*?<\/button>/gs);
  expect(collapsedButtons).toEqual(expect.arrayContaining([expect.stringContaining('flow.unobservedTitle')]));
});

it('hides calls between services on the same host until a service is selected', () => {
  const graph = sampleGraph();
  const [host, gateway, order] = ['host-b', 'web-gateway', 'order-service']
    .map(name => graph.nodes.find(node => node.name === name)!);
  const call = graph.edges.find(edge => edge.relation === 'calls' && edge.from === gateway.id && edge.to === order.id)!;
  const nodes = [host, gateway, order];
  const edges = [call, ...[gateway, order].map(node => ({
    ...call, id: `deploy-${node.id}`, relation: 'runs_on' as const, from: node.id, to: host.id,
  }))];
  const endpoints = { source: String(gateway.id), target: String(order.id) };

  renderCanvas({ mode: 'infra', nodes, edges });
  const initial = captureFlow.mock.lastCall![0];
  expect(initial.nodes?.map(node => node.id)).toEqual(expect.arrayContaining([endpoints.source, endpoints.target]));
  expect(initial.edges).not.toContainEqual(expect.objectContaining(endpoints));

  renderCanvas({ mode: 'infra', nodes, edges, selectedId: gateway.id });
  expect(captureFlow.mock.lastCall![0].edges).toContainEqual(expect.objectContaining(endpoints));
});
