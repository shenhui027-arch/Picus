import { describe, expect, it } from 'vitest';
import { createInstance } from 'i18next';
import zhCN from '../../locales/zh-CN/topology.json';
import type { ActiveAlert } from '../incidents/api';
import type { TopoNode } from './api';
import { anomalySummaryText, computeAnomalySummary } from './anomaly';
import { buildHostView, homes, MAX_SECTION_ITEMS } from './hosts';
import { directCurvePath, HOST_CARD_W, INFRA_NODE_H, INFRA_NODE_W, layoutFlow, layoutHosts, NODE_H, NODE_W, orderRegions, PEER_H, placeRow, routePath, splitRows, type FlowLink, type HostSectionSpec, type Layout, type LayoutItem, type Placed } from './layout';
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

function overlaps(positions: Map<string, Placed>, sizeOf = (_key: string) => ({ w: NODE_W, h: NODE_H })): string[] {
  const list = [...positions].map(([key, position]) => ({ key, ...position, ...sizeOf(key) }));
  const found: string[] = [];
  for (let i = 0; i < list.length; i += 1) {
    for (let j = i + 1; j < list.length; j += 1) {
      const [p, q] = [list[i], list[j]];
      if (p.x < q.x + q.w && q.x < p.x + p.w && p.y < q.y + q.h && q.y < p.y + p.h) found.push(`${p.key}/${q.key}`);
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

  it('observes TCP edges from services and catalog proxies and leaves other middleware TCP edges out', () => {
    const { nodes, edges } = sampleGraph();
    const id = (name: string) => nodes.find(node => node.name === name)!.id;
    const proxy = nodes.find(node => node.name === 'nginx@edge-01:80')!;
    const talk = (edgeId: string, from: number, to: number) => ({
      ...edges[0], id: edgeId, from, to, relation: 'talks_to' as const, manual: false,
    });
    const sentinel = id('redis-sentinel-1');
    const replica = id('redis-replica-1');
    const zooKeeper = id('zookeeper-1');
    const { mainEdges, unobservedNodes } = partitionFlowGraph(nodes, [
      talk('service-tcp', id('order-service'), sentinel),
      talk('proxy-tcp', proxy.id, replica),
      talk('middleware-tcp', sentinel, replica),
      talk('unobserved-tcp', sentinel, zooKeeper),
    ], subtype => subtype === proxy.subtype ? 'proxy' : undefined);
    expect(mainEdges.map(edge => edge.id)).toEqual(['service-tcp', 'proxy-tcp']);
    expect(unobservedNodes.map(node => node.id)).toContain(zooKeeper);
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
function sampleHosts(scope: string | null = null, shuffle = false, showCrossLinks = false) {
  const graph = sampleGraph();
  const shown = viewGraph('infra', graph.nodes, graph.edges);
  const nodes = shuffle ? [...shown.nodes].reverse() : shown.nodes;
  const edges = shuffle ? [...shown.edges].reverse() : shown.edges;
  const byName = new Map(graph.nodes.map(node => [node.name, node.id]));
  const view = buildHostView(nodes, edges, new Set(), scope === null ? null : byName.get(scope) ?? null, { showCrossLinks });
  const cardSections = new Map<string, HostSectionSpec[]>(
    view.boxes.map(b => [b.key, b.sections.map(s => ({ key: s.key, layer: s.layer, total: s.total, hiddenCount: s.hidden.length, expanded: s.expanded }))]),
  );
  const layout = layoutHosts(view.items, view.links, view.boxes.map(box => box.key), view.peers.map(box => box.key), 10, 1.5, { gridCols: 3, cardSections });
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
  it('draws every active host in an equal-width grid holding its components without overlaps', () => {
    const { view, layout } = sampleHosts();
    const list = [...layout.positions];
    for (let i = 0; i < list.length; i += 1) {
      for (let j = i + 1; j < list.length; j += 1) {
        const [, p] = list[i];
        const [, q] = list[j];
        expect(Math.abs(p.x - q.x) < INFRA_NODE_W && Math.abs(p.y - q.y) < INFRA_NODE_H).toBe(false);
      }
    }
    const frames = new Map((layout.frames ?? []).map(frame => [frame.key, frame]));
    for (const box of view.boxes) {
      expect(frames.get(box.key)?.width).toBe(HOST_CARD_W);
    }
    for (const item of view.items) {
      const frame = frames.get(item.region)!;
      const at = at_(layout, item.key);
      expect(at.x).toBeGreaterThanOrEqual(frame.x);
      expect(at.x + INFRA_NODE_W).toBeLessThanOrEqual(frame.x + frame.width);
      expect(at.y).toBeGreaterThanOrEqual(frame.y);
      expect(at.y + INFRA_NODE_H).toBeLessThanOrEqual(frame.y + frame.height);
    }
    // Frames do not overlap and frames in the same row align top and height.
    const frameList = layout.frames ?? [];
    for (let i = 0; i < frameList.length; i += 1) {
      for (let j = i + 1; j < frameList.length; j += 1) {
        const [a, b] = [frameList[i], frameList[j]];
        expect(a.x + a.width <= b.x || b.x + b.width <= a.x || a.y + a.height <= b.y || b.y + b.height <= a.y).toBe(true);
        if (a.y === b.y) expect(a.height).toBe(b.height);
      }
    }
    // Unassigned / multi-host nodes move into the bottom dock instead of a big SHARED canvas frame.
    expect(view.dockShared.length).toBeGreaterThan(0);
    expect(frameList.some(f => f.key === 'shared')).toBe(false);
  });

  it('filters offline components upfront and moves stale or empty hosts into dockHosts', () => {
    const graph = sampleGraph();
    const hostA = graph.nodes.find(n => n.name === 'host-a')!;
    const hostAWorkloads = graph.edges.filter(e => e.relation === 'runs_on' && e.to === hostA.id).map(e => e.from);
    for (const n of graph.nodes) {
      if (hostAWorkloads.includes(n.id)) n.presence = { ...n.presence, state: 'disconnected' };
    }
    const hostB = graph.nodes.find(n => n.name === 'host-b')!;
    hostB.host = { ips: ['10.0.0.2'], primary_ip: '10.0.0.2', online: false, health: 'unknown', stale: true };

    const shown = viewGraph('infra', graph.nodes, graph.edges);
    const view = buildHostView(shown.nodes, shown.edges, new Set(), null, { hideOffline: true });

    // Offline components are completely excluded from host items and boxes.
    for (const id of hostAWorkloads) {
      expect(view.items.some(item => item.key === String(id))).toBe(false);
    }
    expect(view.boxes.some(b => b.host.id === hostA.id)).toBe(false);
    expect(view.boxes.some(b => b.host.id === hostB.id)).toBe(false);
    expect(view.dockHosts.map(h => h.id)).toEqual(expect.arrayContaining([hostA.id, hostB.id]));
  });

  it('folds same_machine_as child hosts into parent host k8s section with source host', () => {
    const graph = sampleGraph();
    const hostB = graph.nodes.find(n => n.name === 'host-b')!;
    const k3sHost: TopoNode = {
      ...hostB,
      id: 960,
      name: 'host-b-k3s',
      same_machine_as: hostB.id,
      host: { ips: ['10.0.0.2'], primary_ip: '10.0.0.2', edge_runtime: 'k8s', online: true, health: 'ok', stale: false },
    };
    const wl = graph.nodes.find(n => n.name === 'order-deploy')!;
    graph.nodes.push(k3sHost);
    graph.edges.push({ ...graph.edges[0], id: 'k3s-run', from: wl.id, to: k3sHost.id, relation: 'runs_on' });

    const shown = viewGraph('infra', graph.nodes, graph.edges);
    const view = buildHostView(shown.nodes, shown.edges, new Set(), null);

    expect(view.boxes.some(b => b.host.id === k3sHost.id)).toBe(false);
    expect(view.dockHosts.some(h => h.id === k3sHost.id)).toBe(false);
    const boxB = view.boxes.find(b => b.host.id === hostB.id)!;
    const k8sSec = boxB.sections.find(s => s.key === 'k8s');
    expect(k8sSec).toBeDefined();
    expect(k8sSec!.shown.some(n => n.id === wl.id)).toBe(true);
    expect(k8sSec!.sourceHosts?.map(h => h.name)).toEqual(['host-b-k3s']);
  });

  it('sorts abnormal components first, caps long sections, and expands on demand', () => {
    const graph = sampleGraph();
    const hostA = graph.nodes.find(n => n.name === 'host-a')!;
    const extra = MAX_SECTION_ITEMS + 4;
    for (let i = 0; i < extra; i += 1) {
      const id = 1100 + i;
      const status = i === extra - 2 ? 'bad' : i === extra - 1 ? 'warn' : 'ok';
      const node: TopoNode = { ...graph.nodes[1], id, kind: 'service', layer: 'service', name: `z-svc-${String(i).padStart(2, '0')}`, status };
      graph.nodes.push(node);
      graph.edges.push({ ...graph.edges[0], id: `extra-run-${i}`, from: id, to: hostA.id, relation: 'runs_on' });
    }

    const shown = viewGraph('infra', graph.nodes, graph.edges);
    const collapsedView = buildHostView(shown.nodes, shown.edges, new Set(), null);
    const boxA = collapsedView.boxes.find(b => b.host.id === hostA.id)!;
    const svcSec = boxA.sections.find(s => s.key === 'service')!;
    expect(svcSec.shown).toHaveLength(MAX_SECTION_ITEMS);
    expect(svcSec.hidden.length).toBe(svcSec.total - MAX_SECTION_ITEMS);
    // Bad and warn services appear at the very top of the section despite alphabetical name `z-svc-*`.
    expect(svcSec.shown[0].status).toBe('bad');
    expect(svcSec.shown[1].status).toBe('warn');

    const expandedView = buildHostView(shown.nodes, shown.edges, new Set(), null, {
      expandedSections: new Set([`${boxA.key}|service`]),
    });
    const expandedSec = expandedView.boxes.find(b => b.host.id === hostA.id)!.sections.find(s => s.key === 'service')!;
    expect(expandedSec.shown).toHaveLength(svcSec.total);
    expect(expandedSec.hidden).toHaveLength(0);
  });

  it('shows a section that is one over the cap in full instead of folding a single component', () => {
    const graph = sampleGraph();
    const hostA = graph.nodes.find(n => n.name === 'host-a')!;
    const existing = graph.edges.filter(e => e.relation === 'runs_on' && e.to === hostA.id && graph.nodes.find(n => n.id === e.from)?.layer === 'service').length;
    for (let i = 0; i < MAX_SECTION_ITEMS + 1 - existing; i += 1) {
      const id = 1300 + i;
      graph.nodes.push({ ...graph.nodes[1], id, kind: 'service', layer: 'service', name: `y-svc-${String(i).padStart(2, '0')}`, status: 'ok' });
      graph.edges.push({ ...graph.edges[0], id: `one-over-${i}`, from: id, to: hostA.id, relation: 'runs_on' });
    }
    const shown = viewGraph('infra', graph.nodes, graph.edges);
    const view = buildHostView(shown.nodes, shown.edges, new Set(), null);
    const svcSec = view.boxes.find(b => b.host.id === hostA.id)!.sections.find(s => s.key === 'service')!;
    expect(svcSec.total).toBe(MAX_SECTION_ITEMS + 1);
    expect(svcSec.hidden).toHaveLength(0);
    expect(svcSec.shown).toHaveLength(svcSec.total);
  });

  it('hides cross-host bundles by default, shows them when showCrossLinks is enabled, and builds direct component curves', () => {
    const defaultHost = sampleHosts(null, false, false);
    expect(defaultHost.view.drawn).toHaveLength(0);
    expect(defaultHost.view.directRelations.length).toBeGreaterThan(0);

    const linkedHost = sampleHosts(null, false, true);
    const bundles = linkedHost.view.drawn.filter(edge => edge.family === 'bundle');
    expect(bundles.length).toBeGreaterThan(0);
    expect(new Set(bundles.map(edge => edge.id)).size).toBe(bundles.length);
    for (const edge of bundles) expect(linkedHost.view.members.get(edge.id)?.length).toBeGreaterThan(0);

    const curve = directCurvePath({ x: 0, y: 0, w: INFRA_NODE_W, h: INFRA_NODE_H }, { x: 460, y: 80, w: INFRA_NODE_W, h: INFRA_NODE_H }, true);
    expect(curve.line).toMatch(/^M/);
    expect(curve.arrow).toMatch(/^M/);
  });

  it('gives every line a path when cross-host links are enabled', () => {
    const { view, layout } = sampleHosts(null, false, true);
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
    const peers = new Set(view.peers.map(peer => peer.key));
    expect(overlaps(layout.positions, key => peers.has(key)
      ? { w: NODE_W, h: PEER_H }
      : { w: INFRA_NODE_W, h: INFRA_NODE_H })).toEqual([]);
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
