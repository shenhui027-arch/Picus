import { describe, expect, it } from 'vitest';
import { createInstance } from 'i18next';
import zhCN from '../../locales/zh-CN/topology.json';
import type { ActiveAlert } from '../incidents/api';
import type { TopoNode } from './api';
import { anomalySummaryText, computeAnomalySummary } from './anomaly';
import { buildHostView, homes } from './hosts';
import { layerOrder } from './labels';
import { layoutFlow, layoutHosts, NODE_H, NODE_W, orderRegions, placeRow, routePath, splitRows, type FlowLink, type Layout, type LayoutItem, type Placed } from './layout';
import { sampleGraph } from './testdata';
import { buildView, partitionFlowGraph, viewGraph } from './view';

const item = (key: string, layer: LayoutItem['layer'] = 'service'): LayoutItem => ({ key, layer, kind: layer, name: key });
const link = (source: string, target: string, kind: FlowLink['kind'] = 'call'): FlowLink => ({ id: `${source}>${target}`, source, target, kind });
const at = (layout: Layout, key: string): Placed => {
  const place = layout.positions.get(key);
  if (!place) throw new Error(`${key} not placed`);
  return place;
};
const at_ = at;

/** The sample estate's call flow, keyed by node name. */
function sampleFlow(cols = 10, shuffle = false) {
  const graph = sampleGraph();
  const shown = viewGraph('flow', graph.nodes, graph.edges);
  const nodes = shuffle ? [...shown.nodes].reverse() : shown.nodes;
  const edges = shuffle ? [...shown.edges].reverse() : shown.edges;
  const view = buildView(nodes, edges, new Set());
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

describe('partitionFlowGraph', () => {
  it('keeps traced call chains in the main graph and moves unobserved middleware/services aside', () => {
    const graph = sampleGraph();
    const shown = viewGraph('flow', graph.nodes, graph.edges);
    const { mainNodes, mainEdges, unobservedNodes } = partitionFlowGraph(shown.nodes, shown.edges);
    const mainNames = new Set(mainNodes.map(n => n.name));
    const unobservedNames = new Set(unobservedNodes.map(n => n.name));

    expect(mainNames.has('ingress-proxy')).toBe(true);
    expect(mainNames.has('order-service')).toBe(true);
    expect(mainNames.has('mysql-primary')).toBe(true);
    expect(mainNames.has('shop')).toBe(true);

    for (const name of ['redis-sentinel-1', 'redis-sentinel-2', 'zookeeper-1', 'zookeeper-3', 'legacy-cron', 'etcd-1', 'nginx@edge-01:80']) {
      expect(mainNames.has(name)).toBe(false);
      expect(unobservedNames.has(name)).toBe(true);
    }
    expect(mainEdges.every(e => mainNodes.some(n => n.id === e.from) && mainNodes.some(n => n.id === e.to))).toBe(true);
  });

  it('excludes middleware-only TCP/dependency clusters when service call chains exist, and falls back when no edges exist', () => {
    const graph = sampleGraph();
    const shown = viewGraph('flow', graph.nodes, graph.edges);
    const s1 = shown.nodes.find(n => n.name === 'redis-sentinel-1')!;
    const r1 = shown.nodes.find(n => n.name === 'redis-replica-1')!;
    const baseEdge = shown.edges[0];
    const withMwCluster = partitionFlowGraph(shown.nodes, [
      ...shown.edges,
      { ...baseEdge, id: 'mw-talk', from: s1.id, to: r1.id, relation: 'talks_to', manual: false },
    ]);
    expect(withMwCluster.unobservedNodes.some(n => n.id === s1.id)).toBe(true);

    const noEdges = partitionFlowGraph(shown.nodes, []);
    expect(noEdges.mainNodes).toHaveLength(shown.nodes.length);
    expect(noEdges.unobservedNodes).toHaveLength(0);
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
    // The layered view draws the calls too, between the machines they run on.
    expect(infra.edges.some(edge => edge.relation === 'calls')).toBe(true);
  });

  it('renders applications as non-overlapping swimlane containers wrapping their services', () => {
    const { view, layout } = sampleFlow();
    const frames = layout.appFrames ?? [];
    expect(frames.length).toBe(4);
    expect(view.drawn.some(edge => edge.family === 'member')).toBe(false);
    // Application swimlanes do not overlap each other.
    for (let i = 0; i < frames.length; i += 1) {
      for (let j = i + 1; j < frames.length; j += 1) {
        const [a, b] = [frames[i], frames[j]];
        expect(a.x + a.width <= b.x || b.x + b.width <= a.x || a.y + a.height <= b.y || b.y + b.height <= a.y).toBe(true);
      }
    }
    const frameByKey = new Map(frames.map(f => [f.key, f]));
    for (const group of view.appGroups) {
      const frame = frameByKey.get(group.key)!;
      expect(frame).toBeDefined();
      for (const mk of group.memberKeys) {
        const pos = layout.positions.get(mk)!;
        expect(pos.x).toBeGreaterThanOrEqual(frame.x);
        expect(pos.x + NODE_W).toBeLessThanOrEqual(frame.x + frame.width);
        expect(pos.y).toBeGreaterThanOrEqual(frame.y);
        expect(pos.y + NODE_H).toBeLessThanOrEqual(frame.y + frame.height);
      }
    }
  });

  it('keeps application swimlanes out of the call-flow endpoints', () => {
    const graph = sampleGraph();
    const app = graph.nodes.find(node => node.name === 'shop')!;
    const call = graph.edges.find(edge => edge.relation === 'calls')!;
    const shown = viewGraph('flow', graph.nodes, [
      ...graph.edges,
      { ...call, id: 'from-app', from: app.id },
      { ...call, id: 'to-app', to: app.id },
    ]);
    const view = buildView(shown.nodes, shown.edges, new Set());
    const layout = layoutFlow(view.items, view.drawn, 10);
    const key = view.keyById.get(app.id)!;

    expect(layout.appFrames?.some(frame => frame.key === key)).toBe(true);
    expect(layout.positions.has(String(app.id))).toBe(false);
    expect(layout.positions.has(key)).toBe(false);
    expect(view.drawn.some(edge => edge.source === key || edge.target === key)).toBe(false);
    expect(view.drawn.some(edge => edge.ids.includes(call.id))).toBe(true);
  });

  it('folds a collapsed layer into one box that keeps its edges', () => {
    const graph = sampleGraph();
    const shown = viewGraph('flow', graph.nodes, graph.edges);
    const view = buildView(shown.nodes, shown.edges, new Set(['middleware']));
    const layout = layoutFlow(view.items, view.drawn, 10);
    expect(layout.positions.has('group-middleware')).toBe(true);
    expect(view.drawn.some(edge => edge.target === 'group-middleware')).toBe(true);
    expect(overlaps(layout.positions)).toEqual([]);
  });
});

/** The sample estate's layered view (optionally of one machine), keyed by node name. */
function sampleHosts(scope: string | null = null, shuffle = false) {
  const graph = sampleGraph();
  const shown = viewGraph('infra', graph.nodes, graph.edges);
  const nodes = shuffle ? [...shown.nodes].reverse() : shown.nodes;
  const edges = shuffle ? [...shown.edges].reverse() : shown.edges;
  const byName = new Map(graph.nodes.map(node => [node.name, node.id]));
  const view = buildHostView(nodes, edges, new Set(), scope === null ? null : byName.get(scope) ?? null);
  const layout = layoutHosts(view.items, view.links, view.boxes.map(box => box.key), view.peers.map(box => box.key), 10);
  return { graph, view, layout, byName };
}

describe('homes', () => {
  it('puts a node on the one machine it runs on, through its container too', () => {
    const graph = sampleGraph();
    const home = homes(graph.nodes, graph.edges);
    const id = (name: string) => graph.nodes.find(node => node.name === name)!.id;
    expect(home.get(id('web-gateway'))).toBe(id('host-b'));
    expect(home.get(id('ct-kafka-1'))).toBe(id('host-d'));
    expect(home.get(id('host-a'))).toBe(id('host-a'));
    // An application whose services run on several machines, an external system and a switch run on none.
    for (const name of ['shop', 'payment-gateway', 'core-switch', 'k8s-main', 'legacy-cron']) expect(home.get(id(name))).toBeNull();
  });

  it('reads an instance’s machine from its name, and a group’s from where all its members are', () => {
    const graph = sampleGraph();
    const host = graph.nodes.find(node => node.name === 'host-c')!;
    const extra = { ...graph.nodes[0], kind: 'process' as const, layer: 'service' as const };
    graph.nodes.push({ ...extra, id: 900, name: 'node_exporter@host-c' }, { ...extra, id: 901, kind: 'middleware', layer: 'middleware', name: 'kafka-cluster' });
    graph.edges.push({ ...graph.edges[0], id: 'x1', from: 902, to: 901, relation: 'belongs_to' });
    graph.nodes.push({ ...extra, id: 902, kind: 'middleware', layer: 'middleware', name: 'broker' });
    graph.edges.push({ ...graph.edges[0], id: 'x2', from: 902, to: host.id, relation: 'runs_on' });
    const home = homes(graph.nodes, graph.edges);
    expect(home.get(900)).toBe(host.id);
    expect(home.get(901)).toBe(host.id);
  });
});

describe('layoutHosts', () => {
  it('draws every machine as a frame holding its nodes, and the rest beside them, without overlaps', () => {
    const { view, layout } = sampleHosts();
    expect(overlaps(layout.positions)).toEqual([]);
    const frames = new Map((layout.frames ?? []).map(frame => [frame.key, frame]));
    for (const item of view.items) {
      const frame = frames.get(item.region)!;
      const at = at_(layout, item.key);
      expect(at.x).toBeGreaterThanOrEqual(frame.x);
      expect(at.x + NODE_W).toBeLessThanOrEqual(frame.x + frame.width);
      expect(at.y).toBeGreaterThanOrEqual(frame.y);
      expect(at.y + NODE_H).toBeLessThanOrEqual(frame.y + frame.height);
    }
    // Frames do not overlap either.
    const list = layout.frames ?? [];
    for (let i = 0; i < list.length; i += 1) {
      for (let j = i + 1; j < list.length; j += 1) {
        const [a, b] = [list[i], list[j]];
        expect(a.x + a.width <= b.x || b.x + b.width <= a.x || a.y + a.height <= b.y || b.y + b.height <= a.y).toBe(true);
      }
    }
  });

  it('gives every frame its own bands, in layer order, each holding its layer’s nodes and no more room', () => {
    const { view, layout } = sampleHosts();
    const layerOf = new Map(view.items.map(item => [item.key, item.layer]));
    for (const frame of layout.frames ?? []) {
      const order = frame.bands.map(band => layerOrder.indexOf(band.layer));
      expect([...order].sort((a, b) => a - b)).toEqual(order);
      for (const band of frame.bands) {
        const inside = view.items.filter(item => item.region === frame.key && layerOf.get(item.key) === band.layer);
        expect(band.count).toBe(inside.length);
        const bottoms = inside.map(item => at_(layout, item.key).y + NODE_H - frame.y);
        for (const item of inside) expect(at_(layout, item.key).y - frame.y).toBeGreaterThanOrEqual(band.y);
        // The band ends just below its last row.
        expect(band.y + band.height - Math.max(...bottoms)).toBeLessThan(24);
      }
    }
  });

  it('hides intra-host call lines by default in a tidy grid and reveals them when selecting a service or host', () => {
    const { graph, view, layout } = sampleHosts();
    // Default layered view omits intra-region edges so host frames show a clean type-sorted grid.
    const sameRegionDrawn = view.drawn.filter(edge => view.regionOfKey.get(edge.source) === view.regionOfKey.get(edge.target));
    expect(sameRegionDrawn).toHaveLength(0);

    // Selecting a service reveals its intra-region edges without rearranging the cards in each frame.
    const order = graph.nodes.find(n => n.name === 'order-service')!;
    const shown = viewGraph('infra', graph.nodes, graph.edges);
    const expanded = buildHostView(shown.nodes, shown.edges, new Set(), null, order.id);
    const expandedIntra = expanded.drawn.filter(edge => expanded.expandedEdgeIds.has(edge.id) && expanded.regionOfKey.get(edge.source) === expanded.regionOfKey.get(edge.target));
    expect(expandedIntra.length).toBeGreaterThan(0);
    const expandedLayout = layoutHosts(expanded.items, expanded.links, expanded.boxes.map(box => box.key), expanded.peers.map(box => box.key), 10);
    for (const { key, region } of view.items) {
      const before = at(layout, key);
      const after = at(expandedLayout, key);
      const beforeFrame = layout.frames!.find(frame => frame.key === region)!;
      const afterFrame = expandedLayout.frames!.find(frame => frame.key === region)!;
      expect({ x: after.x - afterFrame.x, y: after.y - afterFrame.y })
        .toEqual({ x: before.x - beforeFrame.x, y: before.y - beforeFrame.y });
    }
  });

  it('merges the lines between two frames into one bundle that keeps every relation', () => {
    const { view } = sampleHosts();
    const bundles = view.drawn.filter(edge => edge.family === 'bundle');
    expect(bundles.length).toBeGreaterThan(0);
    expect(new Set(bundles.map(edge => edge.id)).size).toBe(bundles.length);
    for (const edge of bundles) expect(view.members.get(edge.id)?.length).toBeGreaterThan(0);
    const between = view.drawn.filter(edge => edge.source.startsWith('box-') && edge.target.startsWith('box-'));
    expect(between.every(edge => edge.family === 'bundle')).toBe(true);
  });

  it('bundles calls in both directions between two hosts by default and expands intra-host calls on selection', () => {
    const graph = sampleGraph();
    const [hostA, hostB, ingress, gateway, order] = ['host-a', 'host-b', 'ingress-proxy', 'web-gateway', 'order-service']
      .map(name => graph.nodes.find(node => node.name === name)!);
    const edge = graph.edges[0];
    const edges = [
      { ...edge, id: 'deploy-ingress', relation: 'runs_on' as const, from: ingress.id, to: hostA.id },
      { ...edge, id: 'deploy-gateway', relation: 'runs_on' as const, from: gateway.id, to: hostB.id },
      { ...edge, id: 'deploy-order', relation: 'runs_on' as const, from: order.id, to: hostB.id },
      { ...edge, id: 'outbound', relation: 'calls' as const, from: ingress.id, to: gateway.id },
      { ...edge, id: 'inbound', relation: 'calls' as const, from: order.id, to: ingress.id },
      { ...edge, id: 'local', relation: 'calls' as const, from: gateway.id, to: order.id },
    ];
    const view = buildHostView([hostA, hostB, ingress, gateway, order], edges, new Set(), null);

    expect(view.drawn).toHaveLength(1);
    const bundle = view.drawn[0];
    expect(bundle.family).toBe('bundle');
    expect([bundle.source, bundle.target].sort()).toEqual([`box-${hostA.id}`, `box-${hostB.id}`].sort());
    expect(view.links.find(link => link.id === bundle.id)).toMatchObject({ count: 2, forward: true, backward: true });
    expect(view.members.get(bundle.id)?.flatMap(member => member.ids).sort()).toEqual(['inbound', 'outbound']);

    const selectedView = buildHostView([hostA, hostB, ingress, gateway, order], edges, new Set(), null, gateway.id);
    const localEdge = selectedView.drawn.find(line => line.family === 'flow' && line.ids.includes('local'));
    expect(localEdge).toMatchObject({ source: String(gateway.id), target: String(order.id), ids: ['local'] });
    expect(selectedView.expandedEdgeIds.has(localEdge!.id)).toBe(true);
  });

  it('gives every line a path', () => {
    const { view, layout } = sampleHosts();
    for (const edge of view.drawn) expect(layout.paths?.get(edge.id)?.line).toMatch(/^M/);
  });

  it('draws the same graph the same way, whatever order it arrives in', () => {
    const first = sampleHosts();
    const again = sampleHosts(null, true);
    expect([...again.layout.positions].sort()).toEqual([...first.layout.positions].sort());
    expect(again.layout.frames).toEqual(first.layout.frames);
  });

  it('looking at one machine opens its frame alone and folds the others it talks to into chips', () => {
    const { view, layout, byName } = sampleHosts('host-b');
    expect(view.boxes.map(box => box.host.name)).toEqual(['host-b']);
    expect(view.peers.length).toBeGreaterThan(0);
    for (const peer of view.peers) expect(layout.positions.has(peer.key)).toBe(true);
    // Every bundle touches the machine looked at.
    for (const edge of view.drawn.filter(item => item.family === 'bundle')) expect([edge.source, edge.target].some(key => key === `box-${byName.get('host-b')}` || !key.startsWith('peer-'))).toBe(true);
    expect(overlaps(layout.positions)).toEqual([]);
  });

  it('folds multi-host deployment lines into per-host shared chips and expands on selection', () => {
    const graph = sampleGraph();
    const cart = graph.nodes.find(n => n.name === 'cart-service')!;
    const hostA = graph.nodes.find(n => n.name === 'host-a')!;
    const hostB = graph.nodes.find(n => n.name === 'host-b')!;
    const idleHost: TopoNode = { ...hostA, id: 950, name: 'idle-host-z' };
    graph.nodes.push(idleHost);
    // Keep the selection below the expansion cap while putting the service on multiple hosts.
    graph.edges.push({ ...graph.edges[0], id: 'multi-1', from: cart.id, to: hostA.id, relation: 'runs_on' });
    graph.edges.push({ ...graph.edges[0], id: 'multi-2', from: cart.id, to: hostB.id, relation: 'runs_on' });

    const shown = viewGraph('infra', graph.nodes, graph.edges);
    const defaultView = buildHostView(shown.nodes, shown.edges, new Set(), null, null);
    const boxA = defaultView.boxes.find(b => b.host.id === hostA.id)!;
    const boxIdle = defaultView.boxes.find(b => b.host.id === idleHost.id)!;
    expect(boxA.sharedNodes.some(n => n.id === cart.id)).toBe(true);
    expect(boxIdle.empty).toBe(true);
    expect(defaultView.expandedEdgeIds.size).toBe(0);
    expect(defaultView.drawn.flatMap(edge => edge.ids)).not.toContain('multi-1');

    const expandedView = buildHostView(shown.nodes, shown.edges, new Set(), null, cart.id);
    const expandedIds = expandedView.drawn.filter(edge => expandedView.expandedEdgeIds.has(edge.id)).flatMap(edge => edge.ids);
    expect(expandedIds).toEqual(expect.arrayContaining(['multi-1', 'multi-2']));

    const layout = layoutHosts(
      defaultView.items,
      defaultView.links,
      defaultView.boxes.map(b => b.key),
      defaultView.peers.map(b => b.key),
      10,
      1.5,
      { emptyBoxes: new Set(defaultView.boxes.filter(b => b.empty).map(b => b.key)) },
    );
    const idleFrame = layout.frames!.find(f => f.key === boxIdle.key)!;
    expect(idleFrame.height).toBeLessThanOrEqual(48);
  });
});

describe('computeAnomalySummary', () => {
  it('uses a host fault to highlight the same affected service chain in both views', () => {
    const { nodes, edges } = sampleGraph();
    const service = nodes.find(node => node.name === 'order-service')!;
    const deployment = edges.find(edge => edge.relation === 'runs_on' && edge.from === service.id)!;
    const hostId = deployment.to;
    const summary = computeAnomalySummary(nodes, edges, [], [hostId]);
    expect(summary.seedIds).toEqual([hostId]);
    expect(summary.impactedChains).toContain('shop');
    for (const mode of ['flow', 'infra'] as const) {
      const visible = viewGraph(mode, nodes, edges);
      expect(visible.nodes.some(node => node.id === hostId)).toBe(mode === 'infra');
      expect(visible.nodes.filter(node => summary.affectedNodeIds.has(node.id))).toContain(service);
    }
  });

  it('traces impacted upstream and downstream chains and prioritizes active alerts', () => {
    const graph = sampleGraph();
    const shown = viewGraph('flow', graph.nodes, graph.edges);
    const mysql = graph.nodes.find(n => n.name === 'mysql-primary')!;
    const order = graph.nodes.find(n => n.name === 'order-service')!;
    const web = graph.nodes.find(n => n.name === 'web-gateway')!;
    const shop = graph.nodes.find(n => n.name === 'shop')!;
    const alert: ActiveAlert = {
      id: 1,
      group_key: 'g1',
      title: 'MySQL down',
      description: '',
      severity: 'P1',
      status: 'firing',
      service: 'mysql-primary',
      assignee: '',
      assignee_name: '',
      labels: null,
      alert_count: 1,
      firing_count: 1,
      started_at: '2026-11-01T00:00:00Z',
      last_seen_at: '2026-11-01T00:00:00Z',
      resolved_at: null,
      closed_at: null,
      rule: 'down',
      object_kind: 'middleware',
      object: 'mysql-primary',
      group_id: 1,
      activity: { id: 1, status: 'firing', trigger_count: 1, opened_at: '2026-11-01T00:00:00Z', last_triggered_at: '2026-11-01T00:00:00Z', resolve_after: null, resolved_at: null },
    };

    const resolved: ActiveAlert = { ...alert, id: 2, status: 'resolved', activity: { ...alert.activity, status: 'resolving' } };
    const summary = computeAnomalySummary(shown.nodes, shown.edges, [alert, resolved], null);
    expect(summary.fromIncident).toBe(true);
    expect(summary.activeIncidentCount).toBe(1);
    expect(summary.primaryNodeId).toBe(mysql.id);
    expect(summary.affectedNodeIds.has(order.id)).toBe(true);
    expect(summary.affectedNodeIds.has(web.id)).toBe(true);
    expect(summary.affectedNodeIds.has(shop.id)).toBe(true);
    expect(summary.impactedChains).toContain('shop');
    expect(summary.faultEdgeIds.size).toBeGreaterThan(0);
  });

  it('uses the full firing total and keeps chain-only text complete', async () => {
    const graph = sampleGraph();
    const nodes = graph.nodes.map(node => ({ ...node, status: 'ok' as const }));
    const root = nodes.find(node => node.name === 'order-service')!;
    const summary = computeAnomalySummary(nodes, graph.edges, [], [root.id], 14);
    expect(summary.unhealthyNodes).toHaveLength(0);
    expect(summary.impactedChains).toContain('shop');
    const i18n = createInstance();
    await i18n.init({ lng: 'zh-CN', resources: { 'zh-CN': { topology: zhCN } } });
    const t = i18n.getFixedT('zh-CN', 'topology');
    expect(anomalySummaryText(summary, t)).toMatch(/^14 条活跃事件 · 影响 .*shop.*链路$/);
    expect(anomalySummaryText({ ...summary, activeIncidentCount: 0 }, t)).toMatch(/^影响 .*shop.*链路$/);
  });
});

describe('orderRegions', () => {
  it('puts the machines that talk most side by side', () => {
    const weights = new Map([
      ['a', new Map([['d', 9]])],
      ['d', new Map([['a', 9], ['b', 1]])],
      ['b', new Map([['d', 1], ['c', 5]])],
      ['c', new Map([['b', 5]])],
    ]);
    const order = orderRegions(['a', 'b', 'c', 'd'], weights);
    expect(Math.abs(order.indexOf('a') - order.indexOf('d'))).toBe(1);
    expect(Math.abs(order.indexOf('b') - order.indexOf('c'))).toBe(1);
    expect(orderRegions(['a', 'b', 'c', 'd'], weights)).toEqual(order);
  });
});

describe('placeRow', () => {
  it('keeps the gap and stays as close as it can to where each item wants to be', () => {
    expect(placeRow([0, 0, 0], 10)).toEqual([-10, 0, 10]);
    expect(placeRow([0, 100], 10)).toEqual([0, 100]);
  });
});

describe('splitRows', () => {
  it('splits in order, the widest row as narrow as it can be', () => {
    expect(splitRows([100, 100, 100, 100], 2, 0)).toEqual([[0, 1], [2, 3]]);
    expect(splitRows([300, 100, 100, 100], 2, 0)).toEqual([[0], [1, 2, 3]]);
    expect(splitRows([5, 5], 1, 0)).toEqual([[0, 1]]);
  });
});

describe('monitors', () => {
  it('without what collects what, leaves out the nodes linked by that alone', () => {
    const graph = sampleGraph();
    const base = { ...graph.nodes[0], kind: 'process' as const, layer: 'service' as const };
    graph.nodes.push({ ...base, id: 800, name: 'collector' }, { ...base, id: 801, name: 'exporter' });
    const watch = { ...graph.edges[0], relation: 'monitors' as const };
    graph.edges.push({ ...watch, id: 'm1', from: 800, to: 801 }, { ...watch, id: 'm2', from: 801, to: graph.nodes.find(node => node.name === 'mysql-primary')!.id });
    for (const mode of ['flow', 'infra'] as const) {
      const hidden = viewGraph(mode, graph.nodes, graph.edges);
      expect(hidden.nodes.some(node => node.id === 800 || node.id === 801)).toBe(false);
      expect(hidden.edges.some(edge => edge.relation === 'monitors')).toBe(false);
      // A node with no line at all stays.
      expect(hidden.nodes.some(node => node.name === 'legacy-cron')).toBe(true);
      const shown = viewGraph(mode, graph.nodes, graph.edges, true);
      expect(shown.nodes.some(node => node.id === 800)).toBe(true);
      expect(shown.edges.filter(edge => edge.relation === 'monitors')).toHaveLength(2);
    }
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
    const view = buildView(shown.nodes, shown.edges, new Set());
    const after = layoutFlow(view.items, view.drawn, 10);
    expect([...after.positions]).toEqual([...before.layout.positions]);
  });
});
