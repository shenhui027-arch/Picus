import { describe, expect, it } from 'vitest';
import type { TopoNode } from './api';
import { layoutBands, layoutFlow, NODE_H, NODE_W, routePath, type FlowLink, type Layout, type LayoutItem, type Placed } from './layout';
import { sampleGraph } from './testdata';
import { buildView, viewGraph } from './view';

const item = (key: string, layer: LayoutItem['layer'] = 'service'): LayoutItem => ({ key, layer, kind: layer, name: key });
const link = (source: string, target: string, kind: FlowLink['kind'] = 'call'): FlowLink => ({ id: `${source}>${target}`, source, target, kind });
const at = (layout: Layout, key: string): Placed => {
  const place = layout.positions.get(key);
  if (!place) throw new Error(`${key} not placed`);
  return place;
};

/** The sample estate's call flow, keyed by node name. */
function sampleFlow(cols = 10, shuffle = false) {
  const graph = sampleGraph();
  const shown = viewGraph('flow', graph.nodes, graph.edges);
  const nodes = shuffle ? [...shown.nodes].reverse() : shown.nodes;
  const edges = shuffle ? [...shown.edges].reverse() : shown.edges;
  const view = buildView('flow', nodes, edges, new Set());
  const layout = layoutFlow(view.items, view.drawn, cols);
  const byName = new Map(graph.nodes.map(node => [node.name, String(node.id)]));
  const place = (name: string) => at(layout, byName.get(name) ?? name);
  return { graph, view, layout, place, byName };
}

function overlaps(positions: Map<string, Placed>): string[] {
  const list = [...positions];
  const found: string[] = [];
  for (let i = 0; i < list.length; i += 1) {
    for (let j = i + 1; j < list.length; j += 1) {
      const [a, p] = list[i];
      const [b, q] = list[j];
      if (Math.abs(p.x - q.x) < NODE_W && Math.abs(p.y - q.y) < NODE_H) found.push(`${a}/${b}`);
    }
  }
  return found;
}

describe('layoutFlow', () => {
  it('puts each hop of a chain one column further right', () => {
    const layout = layoutFlow(['a', 'b', 'c'].map(key => item(key)), [link('a', 'b'), link('b', 'c')], 10);
    const [a, b, c] = ['a', 'b', 'c'].map(key => at(layout, key));
    expect(b.x - a.x).toBeGreaterThan(NODE_W);
    expect(c.x - b.x).toBe(b.x - a.x);
    expect(new Set([a.y, b.y, c.y]).size).toBe(1);
  });

  it('puts the targets of a fan-out in one column, one above the other', () => {
    const layout = layoutFlow(['a', 'b', 'c', 'd'].map(key => item(key)), [link('a', 'b'), link('a', 'c'), link('a', 'd')], 10);
    const targets = ['b', 'c', 'd'].map(key => at(layout, key));
    expect(new Set(targets.map(place => place.x)).size).toBe(1);
    expect(targets[0].x).toBeGreaterThan(at(layout, 'a').x);
    expect(overlaps(layout.positions)).toEqual([]);
  });

  it('survives a cycle and still reads left to right', () => {
    const layout = layoutFlow(['a', 'b', 'c'].map(key => item(key)), [link('a', 'b'), link('b', 'c'), link('c', 'a')], 10);
    const xs = ['a', 'b', 'c'].map(key => at(layout, key).x);
    expect(xs.every(Number.isFinite)).toBe(true);
    expect(new Set(xs).size).toBe(3);
    // The edge closing the cycle runs back, from its source's left side to its target's right side.
    const back = layout.routes?.get('c>a') ?? [];
    expect(back[0].x).toBe(at(layout, 'c').x);
    expect(back[back.length - 1].x).toBe(at(layout, 'a').x + NODE_W);
  });

  it('lays the sample estate out downstream to the right, without overlaps', () => {
    const { graph, view, layout, place } = sampleFlow();
    expect(overlaps(layout.positions)).toEqual([]);
    expect(place('shop').x).toBeLessThan(place('ingress-proxy').x);
    expect(place('ingress-proxy').x).toBeLessThan(place('web-gateway').x);
    expect(place('web-gateway').x).toBeLessThan(place('order-service').x);
    // The fan-out of the gateway shares a column.
    expect(place('cart-service').x).toBe(place('recommend-service').x);
    // Every edge runs left to right but the one that closes the order ⇄ inventory cycle.
    const backwards = view.drawn.filter(edge => at(layout, edge.target).x <= at(layout, edge.source).x);
    const names = new Map(graph.nodes.map(node => [String(node.id), node.name]));
    expect(backwards.map(edge => `${names.get(edge.source)}>${names.get(edge.target)}`)).toEqual(['inventory-service>order-service']);
  });

  it('lines the stores up in the last column of their chain', () => {
    const { place } = sampleFlow();
    const stores = ['mysql-primary', 'mysql-replica', 'redis-master', 'kafka-1', 'clickhouse-1', 'payment-gateway', 'object-storage'].map(place);
    expect(new Set(stores.map(store => store.x)).size).toBe(1);
    for (const name of ['order-service', 'notification-service', 'audit-service']) expect(place(name).x).toBeLessThan(stores[0].x);
  });

  it('keeps nodes no edge reaches out of the chains, in a grid below them', () => {
    const { layout, view, place } = sampleFlow();
    const linked = new Set(view.drawn.flatMap(edge => [edge.source, edge.target]));
    const bottom = Math.max(...[...linked].map(key => at(layout, key).y));
    for (const name of ['redis-sentinel-1', 'zookeeper-3', 'legacy-cron', 'etcd-1', 'nginx@edge-01:80']) expect(place(name).y).toBeGreaterThan(bottom + NODE_H);
    expect(layout.labels.map(label => label.layer)).toEqual(['service', 'middleware']);
  });

  it('draws the same graph the same way, whatever order it arrives in', () => {
    const first = sampleFlow();
    const again = sampleFlow(10, true);
    expect([...again.layout.positions].sort()).toEqual([...first.layout.positions].sort());
    expect([...(again.layout.routes ?? [])].sort()).toEqual([...(first.layout.routes ?? [])].sort());
  });

  it('routes every edge between the sides of its two nodes', () => {
    const { layout, view } = sampleFlow();
    for (const edge of view.drawn) {
      const route = layout.routes?.get(edge.id) ?? [];
      expect(route.length).toBeGreaterThanOrEqual(2);
      const from = at(layout, edge.source);
      const to = at(layout, edge.target);
      expect(route[0].y).toBeGreaterThanOrEqual(from.y);
      expect(route[0].y).toBeLessThanOrEqual(from.y + NODE_H);
      expect(route[route.length - 1].y).toBeGreaterThanOrEqual(to.y);
      expect(route[route.length - 1].y).toBeLessThanOrEqual(to.y + NODE_H);
    }
  });
});

describe('views', () => {
  it('leaves machines and deployment edges out of the call flow', () => {
    const { graph } = sampleFlow();
    const flow = viewGraph('flow', graph.nodes, graph.edges);
    expect(flow.nodes.some(node => node.kind === 'host' || node.kind === 'container' || node.kind === 'network_device')).toBe(false);
    expect(flow.edges.some(edge => edge.relation === 'runs_on' || edge.relation === 'connects')).toBe(false);
    const infra = viewGraph('infra', graph.nodes, graph.edges);
    expect(infra.nodes).toHaveLength(graph.nodes.length);
    expect(infra.edges.some(edge => edge.relation === 'calls')).toBe(false);
  });

  it('points an application at the services it is entered by', () => {
    const { view, graph, byName } = sampleFlow();
    const names = new Map(graph.nodes.map((node: TopoNode) => [String(node.id), node.name]));
    const ways = view.drawn.filter(edge => edge.family === 'member').map(edge => `${names.get(edge.source)}>${names.get(edge.target)}`).sort();
    expect(ways).toEqual(['back-office>report-batch', 'data>etl-scheduler', 'data>metrics-api', 'portal>portal-web', 'shop>ingress-proxy']);
    expect(byName.size).toBe(graph.nodes.length);
  });

  it('folds a collapsed layer into one box that keeps its edges', () => {
    const graph = sampleGraph();
    const shown = viewGraph('flow', graph.nodes, graph.edges);
    const view = buildView('flow', shown.nodes, shown.edges, new Set(['middleware']));
    const layout = layoutFlow(view.items, view.drawn, 10);
    expect(layout.positions.has('group-middleware')).toBe(true);
    expect(view.drawn.some(edge => edge.target === 'group-middleware')).toBe(true);
    expect(overlaps(layout.positions)).toEqual([]);
  });
});

describe('layoutBands', () => {
  it('keeps the deployment view in its bands without overlaps', () => {
    const graph = sampleGraph();
    const view = buildView('infra', graph.nodes, graph.edges, new Set());
    const layout = layoutBands(view.items, view.drawn.map(edge => [edge.source, edge.target]), 8);
    expect(overlaps(layout.positions)).toEqual([]);
    expect(layout.labels.map(label => label.layer)).toEqual(['application', 'service', 'workload', 'middleware', 'device', 'network']);
  });
});

describe('routePath', () => {
  it('ends in an arrowhead pointing the way the edge runs', () => {
    expect(routePath([{ x: 0, y: 0 }, { x: 100, y: 40 }])).toEqual({ line: 'M0,0C46.5,0 46.5,40 93,40', arrow: 'M100,40L93,36.5L93,43.5Z' });
    expect(routePath([{ x: 100, y: 0 }, { x: 0, y: 0 }]).arrow).toBe('M0,0L7,-3.5L7,3.5Z');
  });
});

describe('presence', () => {
  // A node or relation that goes offline (or is hidden as such) stays where it is, and so does everything else.
  it('does not move anything', () => {
    const before = sampleFlow();
    const graph = sampleGraph();
    for (const node of graph.nodes.filter((_, index) => index % 3 === 0)) node.presence = { ...node.presence, state: 'disconnected', last_seen_at: '2026-11-01T00:00:00Z' };
    for (const edge of graph.edges.filter((_, index) => index % 4 === 0)) edge.presence = { ...edge.presence, state: 'unknown', reason: 'edge_offline' };
    const shown = viewGraph('flow', graph.nodes, graph.edges);
    const view = buildView('flow', shown.nodes, shown.edges, new Set());
    const after = layoutFlow(view.items, view.drawn, 10);
    expect([...after.positions]).toEqual([...before.layout.positions]);
  });
});
