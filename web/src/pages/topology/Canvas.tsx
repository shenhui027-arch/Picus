import { createContext, memo, useContext, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import { useTranslation } from 'react-i18next';
import type { TFunction } from 'i18next';
import {
  Background, BackgroundVariant, Handle, MiniMap, Position, ReactFlow, ReactFlowProvider, SelectionMode, useReactFlow,
  type Edge, type EdgeProps, type Node, type NodeChange, type NodeProps,
} from '@xyflow/react';
import '@xyflow/react/dist/base.css';
import { ChevronDown, ChevronRight, CircleHelp, Search } from 'lucide-react';
import { Tooltip } from '../../ui';
import { NodeMarks, RestartMark } from '../restarts/RestartMark';
import './topology.css';
import type { Impact, Layer, NodeStatus, PresenceState, TopoEdge, TopoNode } from './api';
import { formatAge, listText, subtitleOf, typeName } from './format';
import { goneState, layerOrder, severity } from './labels';
import { columnsFor, edgeHandles, layoutBands, layoutFlow, NODE_H, NODE_W, routePath, type Layout, type Placed } from './layout';
import { motionMs, usePresence, viewMotion } from './motion';
import { buildView, groupKey, type ViewMode } from './view';

/** Only stable callbacks travel by context; selection and highlight never do, so they re-render no node. */
interface CanvasActions {
  onSelect: (id: number) => void;
  onToggleLayer: (layer: Layer) => void;
}

const CanvasContext = createContext<CanvasActions>({ onSelect: () => undefined, onToggleLayer: () => undefined });

/** `enter` and `exit` are set only while a relayout animates. */
type Motion = {
  enter?: boolean;
  exit?: boolean;
};
/** `now` is the server clock the node's relative times are measured against. */
type TopoNodeData = Motion & { node: TopoNode; now: string };
type GroupData = Motion & { layer: Layer; count: number; abnormal: number; status: NodeStatus };
type LabelData = { layer: Layer; collapsed: boolean };
type FlowNode = Node<TopoNodeData, 'topo'> | Node<GroupData, 'group'> | Node<LabelData, 'layer'>;

const layerOf = (node: FlowNode): Layer => (node.type === 'topo' ? node.data.node.layer : node.data.layer);

// Literal class names so Tailwind can see them.
const layerColors: Record<Layer, string> = {
  application: 'border-topo-app-line bg-topo-app-bg text-topo-app-fg',
  service: 'border-topo-svc-line bg-topo-svc-bg text-topo-svc-fg',
  workload: 'border-topo-wl-line bg-topo-wl-bg text-topo-wl-fg',
  middleware: 'border-topo-mw-line bg-topo-mw-bg text-topo-mw-fg',
  device: 'border-topo-dev-line bg-topo-dev-bg text-topo-dev-fg',
  network: 'border-topo-net-line bg-topo-net-bg text-topo-net-fg',
};
const ringClass: Partial<Record<NodeStatus, string>> = { bad: 'topo-ring-bad', warn: 'topo-ring-warn' };

const sides = [Position.Top, Position.Bottom, Position.Left, Position.Right];

function Handles() {
  return sides.flatMap(side => [
    <Handle key={`${side}-source`} id={`${side}-source`} type="source" position={side} isConnectable={false} className="topo-handle" />,
    <Handle key={`${side}-target`} id={`${side}-target`} type="target" position={side} isConnectable={false} className="topo-handle" />,
  ]);
}

const boxBase = 'topo-node relative box-border block h-full w-full cursor-pointer rounded-lg border px-2.5 py-[5px] text-left outline-2 outline-offset-2';
const motionClass = (data: Motion) => (data.exit ? 'topo-node-exit pointer-events-none' : data.enter ? 'topo-node-enter' : '');

/**
 * An opaque card in the canvas color under each node. Faded, offline and expired nodes are
 * translucent; without it, the edges that pass behind them would show through their text.
 */
function Underlay({ data, offset = false }: { data: Motion; offset?: boolean }) {
  return <span aria-hidden className={`topo-underlay absolute inset-0 rounded-lg bg-bg ${offset ? 'translate-x-1 translate-y-1' : ''} ${motionClass(data)}`} />;
}

// A node no longer seen loses its layer's color: grey, so it reads as absent at a glance.
const goneColors = 'border-line-strong bg-panel text-muted';
const presenceClass: Partial<Record<PresenceState, string>> = {
  disconnected: 'topo-presence-off border-dashed',
  known_offline: 'topo-presence-kept border-dashed',
  unknown: 'topo-presence-unknown border-dotted',
};

/**
 * How a drawn line looks from the relations it stands for: as the liveliest of them. A relation
 * waiting for traffic after an end came back is dashed; one without traffic for long is faint.
 */
function edgeLook(states: (string | undefined)[]): string {
  if (states.some(state => state === 'online')) return '';
  if (states.some(state => state === 'pending')) return ' topo-pend';
  if (states.every(state => state === 'disconnected' || state === 'known_offline')) return ' topo-off';
  if (states.every(state => state === 'disconnected' || state === 'known_offline' || state === 'dormant')) return ' topo-dorm';
  return ' topo-unk';
}

/** The presence of a node in words, for its tooltip: since when it is gone and who last saw it. */
function presenceLine(node: TopoNode, now: string, t: TFunction<'topology'>): string {
  const p = node.presence;
  if (!p || p.state === 'online') return p?.new ? t('presence.new') : '';
  const seen = p.last_seen_at ? t('presence.lastSeen', { age: formatAge(p.last_seen_at, now) }) : t('presence.neverSeen');
  const by = listText((p.sources ?? []).map(source => t(`presence.source.${source}`)));
  const why = p.state === 'unknown' && p.reason ? t(`presence.reason.${p.reason}`) : '';
  return [t(`presence.state.${p.state}`), why, seen, by].filter(Boolean).join(' · ');
}

const TopoNodeView = memo(function TopoNodeView({ data, selected: boxed }: NodeProps<Node<TopoNodeData, 'topo'>>) {
  const { t } = useTranslation('topology');
  const { node, now } = data;
  const { onSelect } = useContext(CanvasContext);
  // Presence (gone, unknown) speaks louder than an older server's stale flag; health comes on top of either.
  const state = node.presence?.state ?? (node.stale ? 'disconnected' : 'online');
  const rest = node.status === 'offline' ? 'topo-rest-offline' : '';
  const subtitle = subtitleOf(node);
  const presence = presenceLine(node, now, t);
  const gone = goneState(state);
  return (
    <>
      <Handles />
      <Underlay data={data} />
      <button
        type="button"
        title={[node.name, subtitle, presence].filter(Boolean).join('\n')}
        onClick={() => onSelect(node.id)}
        className={`${boxBase} ${gone ? goneColors : layerColors[node.layer]} ${presenceClass[state] ?? ''} ${gone ? '' : `${ringClass[node.status] ?? ''} ${rest}`} ${boxed ? 'outline-accent-fg' : 'outline-transparent'} ${motionClass(data)}`}
      >
        <span className="block truncate font-mono text-[13px] font-medium leading-[18px]">{node.name}</span>
        <span className="block truncate text-[11px] leading-4 opacity-85">{subtitle}</span>
        {state !== 'online' ? (
          <span className={`absolute -top-2 right-1.5 inline-flex items-center gap-1 rounded border px-1 text-[10px] leading-[14px] ${state === 'unknown' ? 'border-line-strong bg-panel-2 text-muted' : 'border-line-strong bg-panel-2 text-dim'}`}>
            <span aria-hidden className={`size-1.5 rounded-full ${state === 'unknown' || state === 'known_offline' ? 'bg-dim' : 'bg-warn'}`} />
            {t(`presence.badge.${state}`)}
          </span>
        ) : node.presence?.new ? (
          <span className="absolute -top-2 right-1.5 rounded border border-accent/50 bg-accent-soft px-1 text-[10px] leading-[14px] text-accent-text">{t('presence.badge.new')}</span>
        ) : node.discovered && (
          <span className="absolute -top-2 right-1.5 rounded border border-line-strong bg-panel-2 px-1 text-[10px] leading-[14px] text-muted">{t('node.unmanagedBadge')}</span>
        )}
      </button>
      <NodeRestartMark id={node.id} motion={data} rest={`${presenceClass[state]?.split(' ')[0] ?? ''} ${gone ? '' : rest}`} />
    </>
  );
});

/** The node's "restarted lately" mark, on its lower right edge, outside the button so it has its own hover. */
function NodeRestartMark({ id, motion, rest }: { id: number; motion: Motion; /** The node's fading classes, so the mark fades with it. */ rest: string }) {
  const mark = useContext(NodeMarks).get(id);
  if (!mark) return null;
  return <RestartMark mark={mark} className={`topo-mark absolute -bottom-2 right-1.5 z-[1] ${rest} ${motionClass(motion)}`} />;
}

/** A collapsed layer: one box standing for all its nodes, ringed by the worst status among them. */
const GroupNodeView = memo(function GroupNodeView({ data }: NodeProps<Node<GroupData, 'group'>>) {
  const { t } = useTranslation('topology');
  const { onToggleLayer } = useContext(CanvasContext);
  const layer = t(`layer.${data.layer}`);
  return (
    <>
      <Handles />
      <Underlay data={data} offset />
      <Underlay data={data} />
      <span aria-hidden className={`topo-stack absolute inset-0 translate-x-1 translate-y-1 rounded-lg border ${layerColors[data.layer]} ${motionClass(data)}`} />
      <button
        type="button"
        title={t('group.expand', { layer })}
        onClick={() => onToggleLayer(data.layer)}
        className={`pointer-events-auto ${boxBase} outline-transparent ${layerColors[data.layer]} ${ringClass[data.status] ?? ''} ${motionClass(data)}`}
      >
        <span className="block truncate text-[13px] font-semibold leading-[18px]">{t('group.summary', { layer, count: data.count })}</span>
        {data.abnormal > 0 && <span className="block truncate text-[11px] leading-4 opacity-85">{t('group.abnormal', { count: data.abnormal })}</span>}
      </button>
    </>
  );
});

/** A layer's name on the left; clicking it collapses or expands the layer. */
const LayerLabel = memo(function LayerLabel({ data }: NodeProps<Node<LabelData, 'layer'>>) {
  const { t } = useTranslation('topology');
  const { onToggleLayer } = useContext(CanvasContext);
  const layer = t(`layer.${data.layer}`);
  const Icon = data.collapsed ? ChevronRight : ChevronDown;
  return (
    <button
      type="button"
      aria-expanded={!data.collapsed}
      title={t(data.collapsed ? 'group.expand' : 'group.collapse', { layer })}
      onClick={() => onToggleLayer(data.layer)}
      className="motion-fast pointer-events-auto flex w-[110px] items-center gap-1 rounded text-left text-xs leading-[18px] text-dim transition-colors hover:text-fg"
    >
      <Icon size={12} aria-hidden className="shrink-0" />{layer}
    </button>
  );
});

const nodeTypes = { topo: TopoNodeView, group: GroupNodeView, layer: LayerLabel };

/** A call-flow edge: the curve the layout routed, ending in an arrowhead. */
type RouteData = { line: string; arrow: string };
const RouteEdge = memo(function RouteEdge({ data }: EdgeProps<Edge<RouteData, 'route'>>) {
  if (!data) return null;
  return (
    <>
      <path d={data.line} fill="none" className="react-flow__edge-path" />
      <path d={data.arrow} className="topo-arrow" />
    </>
  );
});

const edgeTypes = { route: RouteEdge };

/** Nodes stack above every edge, the highlighted ones included (those reach z-index 2 among the edges). */
const nodeZ = 5;

// The fitted graph keeps clear of what floats over the canvas: the search box and help on top, the
// zoom buttons and legend at the bottom.
const fitOptions = { padding: { top: '64px', bottom: '72px', left: '24px', right: '24px' }, maxZoom: 1 } as const;

/** Splits the impact edges into the fault path (ends at a broken node) and the rest (affected). */
function highlightOf(impact: Impact, edges: TopoEdge[]) {
  const onPath = new Set(impact.edge_ids ?? []);
  const pairKey = (a: number, b: number) => (a < b ? `${a}-${b}` : `${b}-${a}`);
  const byPair = new Map<string, string[]>();
  for (const edge of edges) {
    if (!onPath.has(edge.id)) continue;
    const key = pairKey(edge.from, edge.to);
    byPair.set(key, [...(byPair.get(key) ?? []), edge.id]);
  }
  const fault = new Set<string>();
  const lit = new Set<number>([impact.node_id]);
  for (const item of impact.items ?? []) {
    for (const id of item.path) lit.add(id);
    if (item.node.status !== 'bad') continue;
    for (let index = 1; index < item.path.length; index += 1) {
      for (const id of byPair.get(pairKey(item.path[index - 1], item.path[index])) ?? []) fault.add(id);
    }
  }
  return { onPath, fault, lit };
}

/**
 * Keeps returning the first value seen for a key until the key changes. The graph is polled every
 * 30 seconds and every poll brings new `last_seen_at` stamps, so the arrays are always new; the
 * layout only cares about which nodes and edges exist, and this keeps it from being recomputed.
 */
function useStableBy<T>(value: T, key: string): T {
  const kept = useRef({ key, value });
  if (kept.current.key !== key) kept.current = { key, value };
  return kept.current.value;
}

/** What the drawing of a node depends on; a refresh that changes none of it leaves the node object (and its view) alone. */
function nodeLook(node: TopoNode, now: string): string {
  const p = node.presence;
  // The last sighting shows only once it stops moving (for an online node it changes with every refresh), as an age that grows.
  const seen = p && p.state !== 'online' && p.last_seen_at ? formatAge(p.last_seen_at, now) : '';
  const presence = p ? [p.state, p.reason ?? '', p.new ? 1 : 0, (p.sources ?? []).join(' '), seen].join(',') : '';
  return [node.name, node.kind, node.layer, node.subtype, node.namespace ?? '', node.status, node.stale, node.discovered, JSON.stringify(node.reason), JSON.stringify(node.hints ?? null), presence].join('\u0001');
}

/**
 * One relayout in flight. Phase 0 is painted first: nodes coming out of a group sit on the group,
 * nodes going into one sit where they were. Phase 1, a frame later, sends both to where they end,
 * and the CSS transform transition carries them there.
 */
interface Relayout {
  phase: 0 | 1;
  starts: Map<string, Placed>;
  enter: Set<string>;
  ghosts: { node: FlowNode; from: Placed; to: Placed }[];
}

/** Above this many appearing or vanishing nodes, they just appear and vanish: no per-node animation on a big graph. */
const maxAnimatedNodes = 80;

/** Whether two layouts put the same things in the same places. */
function samePlaces(a: Layout, b: Layout): boolean {
  if (a.positions.size !== b.positions.size) return false;
  for (const [key, place] of a.positions) {
    const other = b.positions.get(key);
    if (!other || other.x !== place.x || other.y !== place.y) return false;
  }
  return true;
}

function planRelayout(previous: Layout, previousNodes: Map<string, FlowNode>, next: Layout, layerOfKey: Map<string, Layer>): Relayout {
  const starts = new Map<string, Placed>();
  const enter = new Set<string>();
  for (const key of next.positions.keys()) {
    if (previous.positions.has(key)) continue;
    const layer = layerOfKey.get(key);
    const group = layer && previous.positions.get(groupKey(layer));
    if (group) starts.set(key, group);
    else enter.add(key);
  }
  const ghosts: Relayout['ghosts'] = [];
  for (const [key, from] of previous.positions) {
    const node = previousNodes.get(key);
    if (next.positions.has(key) || !node) continue;
    ghosts.push({ node, from, to: next.positions.get(groupKey(layerOf(node))) ?? from });
  }
  if (starts.size + enter.size + ghosts.length > maxAnimatedNodes) return { phase: 0, starts: new Map(), enter: new Set(), ghosts: [] };
  return { phase: 0, starts, enter, ghosts };
}

/** `[data-id="…"]` for a list of React Flow ids, ready to go inside `:is(...)`. */
const byIds = (ids: Iterable<string>) => [...ids].map(id => `[data-id="${CSS.escape(id)}"]`).join(',');

interface CanvasProps {
  mode: ViewMode;
  nodes: TopoNode[];
  edges: TopoEdge[];
  selectedId: number | null;
  /** The impact of the selected node, once loaded. */
  impact: Impact | undefined;
  /** The impact of a newly selected node is still on its way (not failed). */
  impactPending: boolean;
  /** The server clock of the graph. */
  now: string;
  onSelect: (id: number | null) => void;
  /** Nodes picked with a Shift-drag box. */
  boxSelected: Set<number>;
  onBoxSelect: (ids: number[]) => void;
  collapsed: Set<Layer>;
  onToggleLayer: (layer: Layer) => void;
  /** A request to center on a node (from the search box); `seq` makes a repeat request count. */
  locate: { id: number; seq: number } | null;
  onLocate: (id: number) => void;
  /** Changes when the filters change: the view is fitted again then, and only then. */
  fitKey: string;
  /** Hide what is no longer seen. It keeps its place: the rest of the layout does not move. */
  hideOffline: boolean;
}

export function TopologyCanvas(props: CanvasProps) {
  return (
    <ReactFlowProvider>
      <CanvasInner {...props} />
    </ReactFlowProvider>
  );
}

function CanvasInner({ mode, nodes, edges, selectedId, impact, impactPending, now, onSelect, boxSelected, onBoxSelect, collapsed, onToggleLayer, locate, onLocate, fitKey: filterKey, hideOffline }: CanvasProps) {
  const { t } = useTranslation('topology');
  const flow = useReactFlow<FlowNode, Edge>();
  const box = useRef<HTMLDivElement>(null);
  const [cols, setCols] = useState(() => columnsFor(0));
  useEffect(() => {
    const element = box.current;
    if (!element) return;
    const observer = new ResizeObserver(() => setCols(columnsFor(element.clientWidth)));
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  // The layout depends on which nodes and edges exist and where they belong, nothing else.
  const nodeShape = useMemo(() => nodes.map(node => `${node.id}\u0001${node.layer}\u0001${node.kind}\u0001${node.name}`).join('\u0002'), [nodes]);
  const edgeShape = useMemo(() => edges.map(edge => `${edge.id}\u0001${edge.from}\u0001${edge.to}\u0001${edge.relation}`).join('\u0002'), [edges]);
  const shapeNodes = useStableBy(nodes, nodeShape);
  const shapeEdges = useStableBy(edges, edgeShape);

  // Collapsed layers become one group each; everything below works on canvas keys.
  const view = useMemo(() => {
    const built = buildView(mode, shapeNodes, shapeEdges, collapsed);
    const layout = mode === 'flow' ? layoutFlow(built.items, built.drawn, cols) : layoutBands(built.items, built.drawn.map(edge => [edge.source, edge.target]), cols);
    return { ...built, layout };
  }, [mode, shapeNodes, shapeEdges, collapsed, cols]);
  const { keyById, layerOfKey, drawn, layout } = view;

  // A collapsed layer's count and worst status follow every refresh; the health of what is gone is of when it was last seen, so it does not count.
  const groups = useMemo(() => {
    const result = new Map<Layer, GroupData>();
    for (const node of nodes) {
      if (!collapsed.has(node.layer)) continue;
      const group = result.get(node.layer) ?? { layer: node.layer, count: 0, abnormal: 0, status: 'ok' as NodeStatus };
      group.count += 1;
      if (goneState(node.presence?.state)) {
        result.set(node.layer, group);
        continue;
      }
      if (node.status === 'bad' || node.status === 'warn') group.abnormal += 1;
      if (severity[node.status] > severity[group.status]) group.status = node.status;
      result.set(node.layer, group);
    }
    return result;
  }, [nodes, collapsed]);

  // React Flow re-renders a node when its object changes, so an unchanged node keeps last time's object.
  const nodeCache = useRef(new Map<string, { look: string; node: FlowNode }>());
  const baseNodes = useMemo<FlowNode[]>(() => {
    const next = new Map<string, { look: string; node: FlowNode }>();
    const result: FlowNode[] = [];
    const keep = (look: string, node: FlowNode) => {
      const old = nodeCache.current.get(node.id);
      const same = old && old.look === look && old.node.position.x === node.position.x && old.node.position.y === node.position.y && old.node.selected === node.selected;
      const chosen = same ? old.node : node;
      next.set(node.id, { look, node: chosen });
      result.push(chosen);
    };
    for (const { layer, x, y } of layout.labels) {
      keep(String(collapsed.has(layer)), {
        id: `layer-${layer}`, type: 'layer', position: { x, y }, data: { layer, collapsed: collapsed.has(layer) },
        selectable: false, focusable: false, width: 110, height: 18,
      });
    }
    for (const group of groups.values()) {
      const position = layout.positions.get(groupKey(group.layer));
      if (position) keep(`${group.count}|${group.abnormal}|${group.status}`, { id: groupKey(group.layer), type: 'group', position, data: group, selectable: false, focusable: false, width: NODE_W, height: NODE_H, zIndex: nodeZ });
    }
    for (const node of nodes) {
      const position = layout.positions.get(String(node.id));
      if (position) keep(nodeLook(node, now), { id: String(node.id), type: 'topo', position, data: { node, now }, selected: boxSelected.has(node.id), focusable: false, width: NODE_W, height: NODE_H, zIndex: nodeZ });
    }
    nodeCache.current = next;
    return result;
  }, [layout, groups, nodes, now, collapsed, boxSelected]);

  // Relayout animation. The plan is made before the browser paints the new layout, so the first
  // frame already shows the starting places and the edges are already out of sight.
  const fitted = useRef<string | null>(null);
  const shown = useRef<{ layout: Layout; nodes: Map<string, FlowNode> } | null>(null);
  const [relayout, setRelayout] = useState<Relayout | null>(null);
  // Only a new layout starts an animation.
  useLayoutEffect(() => {
    const previous = shown.current;
    shown.current = { layout, nodes: new Map(baseNodes.map(node => [node.id, node])) };
    // No animation for the first layout, or before the first fit (the canvas is still finding its width).
    if (!previous || samePlaces(previous.layout, layout) || fitted.current === null || motionMs('slow') === 0) return;
    setRelayout(planRelayout(previous.layout, previous.nodes, layout, layerOfKey));
  }, [layout]);
  useEffect(() => {
    if (shown.current) shown.current.nodes = new Map(baseNodes.map(node => [node.id, node]));
  }, [baseNodes]);
  useEffect(() => {
    if (!relayout) return;
    if (relayout.phase === 0) {
      let inner = 0;
      const outer = requestAnimationFrame(() => { inner = requestAnimationFrame(() => setRelayout({ ...relayout, phase: 1 })); });
      return () => { cancelAnimationFrame(outer); cancelAnimationFrame(inner); };
    }
    const timer = window.setTimeout(() => setRelayout(null), motionMs('slow') + 40);
    return () => window.clearTimeout(timer);
  }, [relayout]);

  const flowNodes = useMemo<FlowNode[]>(() => {
    if (!relayout) return baseNodes;
    const result = baseNodes.map(node => {
      const start = relayout.phase === 0 ? relayout.starts.get(node.id) : undefined;
      const enter = relayout.enter.has(node.id);
      if (!start && !enter) return node;
      return { ...node, position: start ?? node.position, data: enter ? { ...node.data, enter: true } : node.data } as FlowNode;
    });
    for (const ghost of relayout.ghosts) {
      result.push({
        ...ghost.node, id: `ghost-${ghost.node.id}`, selected: false, selectable: false,
        position: relayout.phase === 0 ? ghost.from : ghost.to,
        data: { ...ghost.node.data, exit: relayout.phase === 1 },
      } as FlowNode);
    }
    return result;
  }, [baseNodes, relayout]);

  // Edges keep their objects too unless their path or look changes.
  const presenceById = useMemo(() => new Map(edges.map(edge => [edge.id, edge.presence?.state ?? (edge.stale ? 'disconnected' : 'online')])), [edges]);
  const edgeCache = useRef(new Map<string, Edge>());
  const flowEdges = useMemo<Edge[]>(() => {
    const next = new Map<string, Edge>();
    const result = drawn.flatMap(edge => {
      const from = layout.positions.get(edge.source);
      const to = layout.positions.get(edge.target);
      if (!from || !to) return [];
      // A drawn line stands for one or more relations: gone when every one is, unknown when none is seen and one cannot be looked at.
      const states = edge.ids.map(id => presenceById.get(id));
      const className = `topo-edge topo-${edge.family}${edgeLook(states)}`;
      const route = layout.routes?.get(edge.id);
      const shape: Edge = route
        ? { id: edge.id, source: edge.source, target: edge.target, type: 'route', className, data: routePath(route) }
        : { id: edge.id, source: edge.source, target: edge.target, ...edgeHandles(from, to), type: 'smoothstep', className };
      const old = edgeCache.current.get(edge.id);
      const same = old && old.className === shape.className && old.sourceHandle === shape.sourceHandle && old.targetHandle === shape.targetHandle
        && old.source === shape.source && old.target === shape.target && old.type === shape.type && old.data?.line === shape.data?.line;
      const flowEdge = same ? old : shape;
      next.set(edge.id, flowEdge);
      return [flowEdge];
    });
    edgeCache.current = next;
    return result;
  }, [drawn, layout, presenceById]);

  // While the impact of a newly selected node is loading, the previous highlight stays, so the
  // canvas fades once from one highlight to the next instead of lighting up everything in between.
  // An impact that could not be read leaves no highlight: the old one belongs to another node.
  const lastHighlight = useRef<ReturnType<typeof highlightOf> | null>(null);
  const highlight = useMemo(() => {
    if (selectedId === null) return (lastHighlight.current = null);
    if (impact?.node_id === selectedId) lastHighlight.current = highlightOf(impact, edges);
    else if (!impactPending) lastHighlight.current = null;
    return lastHighlight.current;
  }, [selectedId, impact, impactPending, edges]);

  /**
   * Selection and impact as one small stylesheet: React Flow's node and edge wrappers carry
   * `data-id`, so the selected ring, the lit set and the impact paths are CSS rules, the browser
   * restyles the affected elements, and no node re-renders.
   */
  const highlightCss = useMemo(() => {
    if (selectedId === null) return '';
    const scope = '.picus-topo';
    const selected = keyById.get(selectedId);
    let css = selected
      ? `${scope} .react-flow__node[data-id="${CSS.escape(selected)}"] .topo-node{box-shadow:0 0 0 2px var(--topo-ring,var(--color-accent)),0 0 0 4px var(--color-accent)}`
      : '';
    if (!highlight) return css;
    const lit = new Set([...highlight.lit].flatMap(id => keyById.get(id) ?? []));
    if (selected) lit.add(selected);
    const fault = new Set<string>();
    const affected = new Set<string>();
    for (const edge of drawn) {
      if (edge.ids.some(id => highlight.fault.has(id))) fault.add(edge.id);
      else if (edge.ids.some(id => highlight.onPath.has(id))) affected.add(edge.id);
    }
    css += `${scope} .react-flow__node{--topo-dim:.2}${scope} .react-flow__edge{opacity:.12}`;
    css += `${scope} .react-flow__node:is(${byIds(lit)}){--topo-dim:1}`;
    const path = (ids: Set<string>, stroke: string, width: number, z: number) => (ids.size === 0 ? '' :
      `${scope} .react-flow__edge.topo-edge:is(${byIds(ids)}){opacity:1}` +
      `${scope} .react-flow__edge.topo-edge.topo-edge:is(${byIds(ids)}) .react-flow__edge-path{stroke:${stroke};stroke-width:${width};opacity:1}` +
      `${scope} .react-flow__edge.topo-edge.topo-edge:is(${byIds(ids)}) .topo-arrow{fill:${stroke};opacity:1}` +
      `${scope} .react-flow__edges svg:has(> :is(${byIds(ids)})){z-index:${z}!important}`);
    css += path(affected, 'var(--color-warn)', 2, 1) + path(fault, 'var(--color-bad)', 3, 2);
    return css;
  }, [selectedId, highlight, keyById, drawn]);

  // The nodes hidden while what is gone is hidden.
  const hiddenIds = useMemo(() => new Set(hideOffline ? nodes.filter(node => goneState(node.presence?.state)).map(node => node.id) : []), [hideOffline, nodes]);
  // What is no longer seen, hidden in place: a stylesheet fades it out and lets clicks through, and
  // the layout, made from every node, does not move.
  const hiddenCss = useMemo(() => {
    if (!hideOffline) return '';
    // A node folded into its layer's group is not hidden: the group stands for the rest of the layer too.
    const nodeKeys = new Set([...hiddenIds].flatMap(id => (keyById.get(id) === String(id) ? [String(id)] : [])));
    // A line goes with what it joins: gone itself, or ending at a hidden node.
    const edgeKeys = drawn.filter(edge => edge.ids.every(id => goneState(presenceById.get(id))) || nodeKeys.has(edge.source) || nodeKeys.has(edge.target)).map(edge => edge.id);
    const scope = '.picus-topo';
    let css = '';
    // visibility also takes it out of the tab order and the accessibility tree; it fades with opacity.
    const hide = 'opacity:0;visibility:hidden;pointer-events:none;transition:opacity var(--motion-base) var(--ease-smooth),visibility 0s linear var(--motion-base)';
    if (nodeKeys.size) css += `${scope} .react-flow__node:is(${byIds(nodeKeys)}){${hide}}`;
    // As specific as the highlight's edge rules, so a lit edge fades out too.
    if (edgeKeys.length) css += `${scope} .react-flow__edge.topo-edge.topo-edge:is(${byIds(edgeKeys)}){${hide}}`;
    return css;
  }, [hideOffline, hiddenIds, drawn, keyById, presenceById]);

  // The page's callbacks change identity with the URL; the nodes get fixed ones that forward to the latest.
  const latest = useRef({ onSelect, onToggleLayer });
  latest.current = { onSelect, onToggleLayer };
  const actions = useMemo<CanvasActions>(() => ({ onSelect: id => latest.current.onSelect(id), onToggleLayer: layer => latest.current.onToggleLayer(layer) }), []);

  // Shift-drag box selection. Only a box adds to the selection: a plain click on a node opens its
  // detail instead, which the page treats as leaving the box selection.
  const boxing = useRef(false);
  const onNodesChange = (changes: NodeChange<FlowNode>[]) => {
    let next: Set<number> | null = null;
    for (const change of changes) {
      if (change.type !== 'select') continue;
      const id = Number(change.id);
      // A hidden node is not picked up by a box drawn over its place.
      if (!Number.isInteger(id) || (change.selected && (!boxing.current || hiddenIds.has(id))) || change.selected === boxSelected.has(id)) continue;
      next ??= new Set(boxSelected);
      if (change.selected) next.add(id);
      else next.delete(id);
    }
    if (next) onBoxSelect([...next]);
  };

  // Fit the view when the filters change, when the canvas width changes the row length (and on the
  // first graph), never on a refresh.
  const fitKey = `${filterKey}|${cols}`;
  const hasNodes = nodes.length > 0;
  useEffect(() => {
    if (!hasNodes || fitted.current === fitKey) return;
    const first = fitted.current === null;
    let timer: number | undefined;
    let cancelled = false;
    // React Flow takes the nodes into its own store a moment after this render; fitting before
    // that fits nothing. The key is marked as fitted only once a fit really happened, so an effect
    // that is cleaned up before its fit ran tries again.
    const attempt = (left: number) => {
      // A node located in the meantime (its layer just expanded) took the view; the fit would undo that.
      if (fitted.current === fitKey) return;
      const retry = () => {
        if (left > 0) timer = window.setTimeout(() => attempt(left - 1), 50);
      };
      if (flow.getNodes().length === 0) return retry();
      void flow.fitView({ ...fitOptions, ...(first ? { duration: 0 } : viewMotion('slow')) }).then(ok => {
        if (cancelled) return;
        if (ok) fitted.current = fitKey;
        else retry();
      });
    };
    timer = window.setTimeout(() => attempt(20), 0);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [fitKey, hasNodes, flow]);

  const centerOn = (key: string, zoom: number) => {
    const position = layout.positions.get(key);
    if (position) void flow.setCenter(position.x + NODE_W / 2, position.y + NODE_H / 2, { zoom, ...viewMotion('slow') });
  };

  // A node picked in the search box goes to the middle of the view, close enough to read.
  const located = useRef(0);
  useEffect(() => {
    if (!locate || locate.seq === located.current || !layout.positions.has(String(locate.id))) return;
    located.current = locate.seq;
    if (fitted.current !== null) fitted.current = fitKey;
    centerOn(String(locate.id), Math.max(flow.getZoom(), 1));
    // Handled once its node is laid out: its layer may have just been expanded.
  }, [locate, layout]);

  // A node selected some other way (the impact list, a new node) is brought into view if it is off screen.
  useEffect(() => {
    if (selectedId === null || !box.current) return;
    const key = keyById.get(selectedId);
    const position = key && layout.positions.get(key);
    if (!key || !position) return;
    const { x, y, zoom } = flow.getViewport();
    const left = position.x * zoom + x;
    const top = position.y * zoom + y;
    const { clientWidth, clientHeight } = box.current;
    if (left >= 0 && top >= 0 && left + NODE_W * zoom <= clientWidth && top + NODE_H * zoom <= clientHeight) return;
    centerOn(key, zoom);
    // Only a change of selection moves the view; a relayout of the same selection does not.
  }, [selectedId]);

  return (
    <CanvasContext.Provider value={actions}>
      <div ref={box} className={`picus-topo relative h-full min-h-[420px] w-full ${relayout ? 'topo-moving' : ''}`}>
        <style>{highlightCss + hiddenCss}</style>
        <ReactFlow<FlowNode, Edge>
          nodes={flowNodes}
          edges={flowEdges}
          nodeTypes={nodeTypes}
          edgeTypes={edgeTypes}
          colorMode="dark"
          minZoom={0.1}
          maxZoom={2}
          nodesDraggable={false}
          nodesConnectable={false}
          nodesFocusable={false}
          edgesFocusable={false}
          selectionKeyCode="Shift"
          selectionMode={SelectionMode.Partial}
          multiSelectionKeyCode={null}
          onSelectionStart={() => { boxing.current = true; }}
          onSelectionEnd={() => { boxing.current = false; }}
          onNodesChange={onNodesChange}
          onlyRenderVisibleElements
          defaultEdgeOptions={{ interactionWidth: 0, selectable: false }}
          onPaneClick={() => onSelect(null)}
          proOptions={{ hideAttribution: true }}
          aria-label={t('canvas.label')}
        >
          <Background variant={BackgroundVariant.Dots} gap={20} size={1} />
          {nodes.length > 40 && (
            <MiniMap
              pannable
              zoomable
              className="max-sm:hidden"
              ariaLabel={t('canvas.minimap')}
              nodeClassName={node => {
                const shown = node as FlowNode;
                if (shown.type === 'layer') return 'topo-mm-label';
                return shown.type === 'topo' && hiddenIds.has(shown.data.node.id) ? 'topo-mm-hidden' : `topo-mm-${layerOf(shown)}`;
              }}
            />
          )}
        </ReactFlow>
        <SearchBox nodes={nodes} onPick={onLocate} />
        <div className="absolute right-4 top-4 z-20">
          <Tooltip content={t('canvas.help')} side="left">
            <button type="button" aria-label={t('canvas.help')} className="motion-fast grid size-8 place-items-center rounded-lg border border-line-strong bg-panel text-dim transition-colors hover:text-fg">
              <CircleHelp size={16} strokeWidth={1.8} aria-hidden />
            </button>
          </Tooltip>
        </div>
        <ZoomButtons />
        <Legend mode={mode} nodes={nodes} collapsed={collapsed} besideMinimap={nodes.length > 40} />
      </div>
    </CanvasContext.Provider>
  );
}

const maxMatches = 8;

/** Find a node by name or type and jump to it, as in OrbitPact's topology canvas. */
function SearchBox({ nodes, onPick }: { nodes: TopoNode[]; onPick: (id: number) => void }) {
  const { t } = useTranslation('topology');
  const [query, setQuery] = useState('');
  const [active, setActive] = useState(0);
  const listId = useId();
  const text = query.trim().toLowerCase();
  const matches = useMemo(() => {
    if (!text) return [];
    const found: TopoNode[] = [];
    for (const node of nodes) {
      if (node.name.toLowerCase().includes(text) || node.namespace?.toLowerCase().includes(text) || node.subtype.toLowerCase().includes(text) || typeName(node.kind, node.subtype).toLowerCase().includes(text)) found.push(node);
      if (found.length === maxMatches) break;
    }
    return found;
  }, [nodes, text]);
  // The list shows while the box has the focus, and keeps its last contents while it fades out after a pick.
  const [focused, setFocused] = useState(false);
  const open = focused && text !== '';
  const presence = usePresence(open);
  const shownList = useRef({ query, matches });
  if (text) shownList.current = { query, matches };
  const pick = (node: TopoNode) => {
    onPick(node.id);
    setQuery('');
    setActive(0);
  };
  const onKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'ArrowDown') { event.preventDefault(); setActive(index => Math.min(index + 1, matches.length - 1)); }
    if (event.key === 'ArrowUp') { event.preventDefault(); setActive(index => Math.max(index - 1, 0)); }
    if (event.key === 'Enter' && matches[active]) pick(matches[active]);
    if (event.key === 'Escape') setQuery('');
  };
  const list = shownList.current;
  return (
    <div className="absolute left-4 top-4 z-20 w-[min(260px,calc(100%-4.5rem))]">
      <label className="motion-fast flex h-8 items-center gap-2 rounded-lg border border-line-strong bg-panel px-2.5 transition-colors focus-within:border-accent-fg">
        <Search size={14} strokeWidth={1.8} aria-hidden className="shrink-0 text-muted" />
        <span className="sr-only">{t('canvas.search')}</span>
        <input
          type="search"
          role="combobox"
          data-topo-search=""
          data-quiet-focus=""
          aria-expanded={open && matches.length > 0}
          aria-controls={listId}
          aria-activedescendant={matches[active] ? `${listId}-${matches[active].id}` : undefined}
          value={query}
          onChange={event => { setQuery(event.target.value); setActive(0); }}
          onKeyDown={onKeyDown}
          onFocus={() => setFocused(true)}
          onBlur={() => setFocused(false)}
          placeholder={t('canvas.searchPlaceholder')}
          className="min-w-0 flex-1 border-0 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim focus-visible:outline-none [&::-webkit-search-cancel-button]:hidden"
        />
      </label>
      {presence.mounted && (
        <div data-shown={presence.shown && open} className="topo-pop mt-1 origin-top overflow-hidden rounded-lg border border-line-strong bg-panel shadow-lg">
          {list.matches.length === 0 ? (
            <p role="status" className="px-3 py-2 text-[13px] text-muted">{t('canvas.searchNone', { query: list.query.trim() })}</p>
          ) : (
            <ul id={listId} role="listbox" aria-label={t('canvas.search')}>
              {list.matches.map((node, index) => (
                <li
                  key={node.id}
                  id={`${listId}-${node.id}`}
                  role="option"
                  aria-selected={index === active}
                  onMouseEnter={() => setActive(index)}
                  onMouseDown={event => { event.preventDefault(); pick(node); }}
                  className={`motion-fast flex cursor-pointer items-baseline justify-between gap-2 px-3 py-1.5 transition-colors ${index === active ? 'bg-panel-2' : ''}`}
                >
                  <span className="truncate font-mono text-xs text-fg">{node.name}</span>
                  <span className="shrink-0 text-xs text-dim">{typeName(node.kind, node.subtype)}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  );
}

const zoomButton = 'motion-fast grid h-8 w-8 place-items-center text-base text-fg transition-colors hover:bg-panel-2';

function ZoomButtons() {
  const { t } = useTranslation('topology');
  const flow = useReactFlow();
  return (
    <div className="absolute bottom-4 left-4 z-10 flex flex-col overflow-hidden rounded-lg border border-line-strong bg-panel">
      <Tooltip content={t('canvas.zoomIn')} side="right">
        <button type="button" aria-label={t('canvas.zoomIn')} data-topo-zoom="in" className={`${zoomButton} border-b border-line`} onClick={() => void flow.zoomIn(viewMotion())}>+</button>
      </Tooltip>
      <Tooltip content={t('canvas.zoomOut')} side="right">
        <button type="button" aria-label={t('canvas.zoomOut')} data-topo-zoom="out" className={`${zoomButton} border-b border-line`} onClick={() => void flow.zoomOut(viewMotion())}>−</button>
      </Tooltip>
      <Tooltip content={t('canvas.fit')} side="right">
        <button type="button" aria-label={t('canvas.fit')} data-topo-zoom="fit" className={zoomButton} onClick={() => void flow.fitView({ ...fitOptions, ...viewMotion('slow') })}>
          <svg aria-hidden="true" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"><path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5" /></svg>
        </button>
      </Tooltip>
    </div>
  );
}

const lines: Record<string, string> = {
  fault: 'border-t-[3px] border-bad',
  impact: 'border-t-2 border-warn',
  flow: 'border-t-2 border-topo-edge',
  deploy: 'border-t-2 border-dashed border-topo-edge',
  link: 'border-t-2 border-dotted border-topo-edge',
  pending: 'border-t-2 border-dashed border-topo-edge',
  dormant: 'border-t-2 border-topo-edge opacity-30',
  offline: 'border-t-2 border-dashed border-dim opacity-60',
  unknown: 'border-t-2 border-dotted border-dim opacity-60',
};
const legendLines: Record<ViewMode, string[]> = { flow: ['flow', 'pending', 'dormant', 'fault', 'impact', 'offline', 'unknown'], infra: ['deploy', 'link', 'fault', 'impact', 'offline', 'unknown'] };

// Literal class names so Tailwind can see them.
const legendSwatch: Record<Layer, string> = {
  application: 'border-topo-app-line bg-topo-app-bg',
  service: 'border-topo-svc-line bg-topo-svc-bg',
  workload: 'border-topo-wl-line bg-topo-wl-bg',
  middleware: 'border-topo-mw-line bg-topo-mw-bg',
  device: 'border-topo-dev-line bg-topo-dev-bg',
  network: 'border-topo-net-line bg-topo-net-bg',
};

/** The layers on the canvas, each a switch that folds it into one box, then what the lines mean. */
function Legend({ mode, nodes, collapsed, besideMinimap }: { mode: ViewMode; nodes: TopoNode[]; collapsed: Set<Layer>; besideMinimap: boolean }) {
  const { t } = useTranslation('topology');
  const { onToggleLayer } = useContext(CanvasContext);
  const present = new Set(nodes.map(node => node.layer));
  // Leaves room for the minimap in the bottom-right corner when it is shown.
  return (
    <div className={`absolute bottom-4 left-16 z-10 flex flex-wrap items-center gap-x-4 gap-y-1 rounded-lg border border-line bg-panel px-2.5 py-1.5 text-xs leading-[18px] text-muted ${besideMinimap ? 'max-w-[calc(100%-5rem)] sm:max-w-[calc(100%-19rem)]' : 'max-w-[calc(100%-5rem)]'}`}>
      <span className="-mx-1.5 flex flex-wrap items-center gap-1">
        {layerOrder.filter(layer => present.has(layer)).map(layer => {
          const folded = collapsed.has(layer);
          const name = t(`layer.${layer}`);
          return (
            <button
              key={layer}
              type="button"
              aria-pressed={!folded}
              title={t(folded ? 'group.expand' : 'group.collapse', { layer: name })}
              onClick={() => onToggleLayer(layer)}
              className={`motion-fast inline-flex items-center gap-1.5 rounded px-1.5 transition-colors hover:bg-panel-2 hover:text-fg ${folded ? 'text-dim' : ''}`}
            >
              <span aria-hidden className={`size-2.5 rounded-[3px] border ${legendSwatch[layer]} ${folded ? 'opacity-40' : ''}`} />
              <span className={folded ? 'line-through decoration-dim' : ''}>{name}</span>
            </button>
          );
        })}
      </span>
      <span aria-hidden className="h-3.5 w-px bg-line" />
      {legendLines[mode].map(key => (
        <span key={key} className="inline-flex items-center gap-1.5">
          <span aria-hidden="true" className={`h-0 w-[18px] ${lines[key]}`} />{t(`legend.${key}`)}
        </span>
      ))}
    </div>
  );
}
