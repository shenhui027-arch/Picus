import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import type { ApmRedRow } from '../telemetry/apmApi';
import { useTopologyApmOverlay } from './apmOverlay';
import { sampleGraph } from './testdata';
import type { DrawnEdge } from './view';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));

it('maps bundled edge metrics by the full selector and counts a matching series once', () => {
  const { nodes, edges } = sampleGraph();
  const edge = edges.find(item => item.relation === 'calls')!;
  const client = nodes.find(node => node.id === edge.from)!.name;
  const server = nodes.find(node => node.id === edge.to)!.name;
  const prod = { client, server, client_deployment_environment: 'prod', connection_type: '' };
  const messaging = { ...prod, connection_type: 'messaging' };
  const row = (labels: Record<string, string>, rps: number, error_rate: number, p95_ms: number): ApmRedRow =>
    ({ labels, rps, error_rate, p95_ms, requests: null, p50_ms: null, p99_ms: null });
  const queryClient = new QueryClient();
  queryClient.setQueryData(['topology', 'apm-edges'], { items: [
    row(prod, 8, 0.125, 50),
    row(messaging, 8, 0.25, 90),
    row({ ...prod, client_deployment_environment: 'staging' }, 200, 0.9, 900),
  ] });
  const edgeById = new Map([
    [edge.id, { ...edge, apm_selectors: [prod, messaging] }],
    ['other', { ...edge, id: 'other', apm_selectors: [prod, { ...prod, connection_type: 'database' }] }],
  ]);
  const drawn: DrawnEdge = {
    id: 'bundle', source: String(edge.from), target: String(edge.to), kind: 'call', family: 'bundle', ids: [edge.id, 'other'],
  };

  function Probe() {
    const { resolveDrawnEdge } = useTopologyApmOverlay();
    expect(resolveDrawnEdge(drawn, edgeById, new Map(nodes.map(node => [node.id, node])))).toEqual({
      rps: 16, p95Ms: 90, errorRate: 0.1875, selector: prod,
    });
    return null;
  }

  renderToStaticMarkup(<QueryClientProvider client={queryClient}><Probe /></QueryClientProvider>);
});
