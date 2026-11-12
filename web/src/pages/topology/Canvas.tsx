import { createContext, memo, useContext, useEffect, useId, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import {
  Background, BackgroundVariant, Handle, MiniMap, Position, ReactFlow, ReactFlowProvider, SelectionMode, useReactFlow,
  type Edge, type Node, type NodeChange, type NodeProps,
} from '@xyflow/react';
import '@xyflow/react/dist/base.css';
import { ChevronDown, ChevronRight, Search, X } from 'lucide-react';
import './topology.css';
import type { Impact, Layer, NodeStatus, TopoEdge, TopoNode } from './api';
import { subtitleOf, typeName } from './format';
import { severity } from './labels';
import { columnsFor, edgeFamily, edgeHandles, LABEL_X, layoutGraph, NODE_H, NODE_W, type LayoutItem } from './layout';
import { t } from './text';

/** Selection and highlight, passed by context so the node objects stay the same when they change. */
interface CanvasState {
  selectedId: number | null;
  /** Canvas keys (node ids, or a collapsed layer's group key) that stay lit; null when nothing is selected. */
  lit: Set<string> | null;
  onSelect: (id: number) => void;
  onToggleLayer: (layer: Layer) => void;
}

const CanvasContext = createContext<CanvasState>({ selectedId: null, lit: null, onSelect: () => undefined, onToggleLayer: () => undefined });

type TopoNodeData = { node: TopoNode };
type GroupData = { layer: Layer; count: number; abnormal: number; status: NodeStatus };
type LabelData = { layer: Layer; collapsed: boolean };
type FlowNode = Node<TopoNodeData, 'topo'> | Node<GroupData, 'group'> | Node<LabelData, 'layer'>;

const groupKey = (layer: Layer) => `group-${layer}`;

// Literal class names so Tailwind can see them.
const layerColors: Record<Layer, string> = {
  application: 'border-topo-app-line bg-topo-app-bg text-topo-app-fg',
  service: 'border-topo-svc-line bg-topo-svc-bg text-topo-svc-fg',
  middleware: 'border-topo-mw-line bg-topo-mw-bg text-topo-mw-fg',
  device: 'border-topo-dev-line bg-topo-dev-bg text-topo-dev-fg',
  network: 'border-topo-net-line bg-topo-net-bg text-topo-net-fg',
};
const rings: Partial<Record<NodeStatus, string>> = {
  bad: 'shadow-[0_0_0_2px_var(--color-bad)]',
  warn: 'shadow-[0_0_0_2px_var(--color-warn)]',
};
const selectedRings: Partial<Record<NodeStatus, string>> = {
  bad: 'shadow-[0_0_0_2px_var(--color-bad),0_0_0_5px_var(--color-accent)]',
  warn: 'shadow-[0_0_0_2px_var(--color-warn),0_0_0_5px_var(--color-accent)]',
};

const sides = [Position.Top, Position.Bottom, Position.Left, Position.Right];

function Handles() {
  return sides.flatMap(side => [
    <Handle key={`${side}-source`} id={`${side}-source`} type="source" position={side} isConnectable={false} className="topo-handle" />,
    <Handle key={`${side}-target`} id={`${side}-target`} type="target" position={side} isConnectable={false} className="topo-handle" />,
  ]);
}

const boxBase = 'relative box-border block h-full w-full cursor-pointer rounded-lg border px-2.5 py-[5px] text-left transition-opacity';

const TopoNodeView = memo(function TopoNodeView({ data, selected: boxed }: NodeProps<Node<TopoNodeData, 'topo'>>) {
  const { node } = data;
  const { selectedId, lit, onSelect } = useContext(CanvasContext);
  const selected = selectedId === node.id;
  const dim = lit !== null && !lit.has(String(node.id));
  const ring = selected ? (selectedRings[node.status] ?? 'shadow-[0_0_0_3px_var(--color-accent)]') : (rings[node.status] ?? '');
  const faded = node.status === 'offline' ? 'grayscale opacity-60' : node.stale ? 'opacity-55' : '';
  const subtitle = subtitleOf(node);
  return (
    <>
      <Handles />
      <button
        type="button"
        aria-pressed={selected}
        title={`${node.name}\n${subtitle}`}
        onClick={() => onSelect(node.id)}
        className={`${boxBase} ${layerColors[node.layer]} ${node.stale ? 'border-dashed' : ''} ${ring} ${boxed ? 'outline-2 outline-offset-2 outline-accent-fg' : ''} ${dim ? 'opacity-20' : faded}`}
      >
        <span className="block truncate font-mono text-[13px] font-medium leading-[18px]">{node.name}</span>
        <span className="block truncate text-[11px] leading-4 opacity-85">{subtitle}</span>
        {node.discovered && (
          <span className="absolute -top-2 right-1.5 rounded border border-line-strong bg-panel-2 px-1 text-[10px] leading-[14px] text-muted">{t('node.unmanagedBadge')}</span>
        )}
      </button>
    </>
  );
});

/** A collapsed layer: one box standing for all its nodes, ringed by the worst status among them. */
const GroupNodeView = memo(function GroupNodeView({ data }: NodeProps<Node<GroupData, 'group'>>) {
  const { lit, onToggleLayer } = useContext(CanvasContext);
  const layer = t(`layer.${data.layer}`);
  const dim = lit !== null && !lit.has(groupKey(data.layer));
  return (
    <>
      <Handles />
      <button
        type="button"
        title={t('group.expand', { layer })}
        onClick={() => onToggleLayer(data.layer)}
        className={`pointer-events-auto ${boxBase} border-double border-[3px] ${layerColors[data.layer]} ${rings[data.status] ?? ''} ${dim ? 'opacity-20' : ''}`}
      >
        <span className="block truncate text-[13px] font-semibold leading-[18px]">{t('group.summary', { layer, count: data.count })}</span>
        {data.abnormal > 0 && <span className="block truncate text-[11px] leading-4 opacity-85">{t('group.abnormal', { count: data.abnormal })}</span>}
      </button>
    </>
  );
});

/** A layer's name on the left; clicking it collapses or expands the layer. */
const LayerLabel = memo(function LayerLabel({ data }: NodeProps<Node<LabelData, 'layer'>>) {
  const { onToggleLayer } = useContext(CanvasContext);
  const layer = t(`layer.${data.layer}`);
  const Icon = data.collapsed ? ChevronRight : ChevronDown;
  return (
    <button
      type="button"
      aria-expanded={!data.collapsed}
      title={t(data.collapsed ? 'group.expand' : 'group.collapse', { layer })}
      onClick={() => onToggleLayer(data.layer)}
      className="pointer-events-auto flex w-[110px] items-center gap-1 rounded text-left text-xs leading-[18px] text-dim hover:text-fg"
    >
      <Icon size={12} aria-hidden className="shrink-0" />{layer}
    </button>
  );
});

const nodeTypes = { topo: TopoNodeView, group: GroupNodeView, layer: LayerLabel };

// The fitted graph keeps clear of what floats over the canvas: the search box and hint on top, the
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

/** The edges as drawn: rewired onto collapsed groups and de-duplicated, each keeping the ids it stands for. */
interface DrawnEdge {
  id: string;
  source: string;
  target: string;
  family: 'flow' | 'deploy' | 'link';
  stale: boolean;
  ids: string[];
}

function drawnEdges(edges: TopoEdge[], keyOf: (id: number) => string | undefined): DrawnEdge[] {
  const merged = new Map<string, DrawnEdge>();
  for (const edge of edges) {
    let source = keyOf(edge.from);
    let target = keyOf(edge.to);
    if (source === undefined || target === undefined || source === target) continue;
    const family = edgeFamily(edge.relation);
    // Network links have no direction, so A–B and B–A are the same line.
    if (family === 'link' && source > target) [source, target] = [target, source];
    const key = `${source}|${target}|${family}`;
    const found = merged.get(key);
    if (found) {
      found.ids.push(edge.id);
      found.stale &&= edge.stale;
    } else merged.set(key, { id: key, source, target, family, stale: edge.stale, ids: [edge.id] });
  }
  return [...merged.values()];
}

interface CanvasProps {
  nodes: TopoNode[];
  edges: TopoEdge[];
  selectedId: number | null;
  /** The impact of the selected node, once loaded. */
  impact: Impact | undefined;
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
}

export function TopologyCanvas(props: CanvasProps) {
  return (
    <ReactFlowProvider>
      <CanvasInner {...props} />
    </ReactFlowProvider>
  );
}

function CanvasInner({ nodes, edges, selectedId, impact, onSelect, boxSelected, onBoxSelect, collapsed, onToggleLayer, locate, onLocate, fitKey }: CanvasProps) {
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

  // Collapsed layers become one group each; everything below works on canvas keys.
  const view = useMemo(() => {
    const keyById = new Map<number, string>();
    const groups = new Map<Layer, GroupData>();
    const items: LayoutItem[] = [];
    for (const node of nodes) {
      if (collapsed.has(node.layer)) {
        keyById.set(node.id, groupKey(node.layer));
        const group = groups.get(node.layer) ?? { layer: node.layer, count: 0, abnormal: 0, status: 'ok' as NodeStatus };
        group.count += 1;
        if (node.status === 'bad' || node.status === 'warn') group.abnormal += 1;
        if (severity[node.status] > severity[group.status]) group.status = node.status;
        groups.set(node.layer, group);
      } else {
        keyById.set(node.id, String(node.id));
        items.push({ key: String(node.id), layer: node.layer, kind: node.kind, name: node.name });
      }
    }
    for (const group of groups.values()) items.push({ key: groupKey(group.layer), layer: group.layer, kind: '', name: '' });
    const drawn = drawnEdges(edges, id => keyById.get(id));
    // Depends on the graph data, the collapsed layers and the row width (which changes in steps) only:
    // TanStack Query keeps the same arrays when a refresh brings the same graph, so nothing moves.
    const layout = layoutGraph(items, drawn.map(edge => [edge.source, edge.target]), cols);
    return { keyById, groups, drawn, layout };
  }, [nodes, edges, collapsed, cols]);
  const { keyById, groups, drawn, layout } = view;

  const flowNodes = useMemo<FlowNode[]>(() => {
    const result: FlowNode[] = layout.layers.map(({ layer, y }) => ({
      id: `layer-${layer}`, type: 'layer', position: { x: LABEL_X, y: y + 14 }, data: { layer, collapsed: collapsed.has(layer) },
      selectable: false, focusable: false, width: 110, height: 18,
    }));
    for (const group of groups.values()) {
      const position = layout.positions.get(groupKey(group.layer));
      if (position) result.push({ id: groupKey(group.layer), type: 'group', position, data: group, selectable: false, focusable: false, width: NODE_W, height: NODE_H });
    }
    for (const node of nodes) {
      const position = layout.positions.get(String(node.id));
      if (!position) continue;
      result.push({ id: String(node.id), type: 'topo', position, data: { node }, selected: boxSelected.has(node.id), focusable: false, width: NODE_W, height: NODE_H });
    }
    return result;
  }, [layout, groups, nodes, collapsed, boxSelected]);

  const highlight = useMemo(() => (selectedId !== null && impact?.node_id === selectedId ? highlightOf(impact, edges) : null), [selectedId, impact, edges]);

  const flowEdges = useMemo<Edge[]>(() => drawn.flatMap(edge => {
    const from = layout.positions.get(edge.source);
    const to = layout.positions.get(edge.target);
    if (!from || !to) return [];
    let state = '';
    if (highlight) state = edge.ids.some(id => highlight.fault.has(id)) ? ' topo-fault' : edge.ids.some(id => highlight.onPath.has(id)) ? ' topo-impact' : ' topo-dim';
    return [{
      id: edge.id, source: edge.source, target: edge.target, ...edgeHandles(from, to), type: 'smoothstep',
      className: `topo-edge topo-${edge.family}${edge.stale ? ' topo-stale' : ''}${state}`,
      zIndex: state === ' topo-fault' ? 2 : state === ' topo-impact' ? 1 : 0,
    }];
  }), [drawn, layout, highlight]);

  const lit = useMemo(() => {
    if (selectedId === null) return null;
    const ids = highlight?.lit ?? new Set([selectedId]);
    return new Set([...ids].flatMap(id => { const key = keyById.get(id); return key ? [key] : []; }));
  }, [selectedId, highlight, keyById]);
  const context = useMemo<CanvasState>(() => ({ selectedId, lit, onSelect, onToggleLayer }), [selectedId, lit, onSelect, onToggleLayer]);

  // Shift-drag box selection. Only a box adds to the selection: a plain click on a node opens its
  // detail instead, which the page treats as leaving the box selection.
  const boxing = useRef(false);
  const onNodesChange = (changes: NodeChange<FlowNode>[]) => {
    let next: Set<number> | null = null;
    for (const change of changes) {
      if (change.type !== 'select') continue;
      const id = Number(change.id);
      if (!Number.isInteger(id) || (change.selected && !boxing.current) || change.selected === boxSelected.has(id)) continue;
      next ??= new Set(boxSelected);
      if (change.selected) next.add(id);
      else next.delete(id);
    }
    if (next) onBoxSelect([...next]);
  };

  // Fit the view when the filters change (and on the first graph), never on a refresh.
  const fitted = useRef<string | null>(null);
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
      const retry = () => {
        if (left > 0) timer = window.setTimeout(() => attempt(left - 1), 50);
      };
      if (flow.getNodes().length === 0) return retry();
      void flow.fitView({ ...fitOptions, duration: first ? 0 : 300 }).then(ok => {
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
    if (position) void flow.setCenter(position.x + NODE_W / 2, position.y + NODE_H / 2, { zoom, duration: 300 });
  };

  // A node picked in the search box goes to the middle of the view, close enough to read.
  const located = useRef(0);
  useEffect(() => {
    if (!locate || locate.seq === located.current || !layout.positions.has(String(locate.id))) return;
    located.current = locate.seq;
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
    <CanvasContext.Provider value={context}>
      <div ref={box} className="picus-topo relative h-full min-h-[420px] w-full">
        <ReactFlow<FlowNode, Edge>
          nodes={flowNodes}
          edges={flowEdges}
          nodeTypes={nodeTypes}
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
          attributionPosition="top-center"
          aria-label={t('canvas.label')}
        >
          <Background variant={BackgroundVariant.Dots} gap={20} size={1} />
          {nodes.length > 40 && (
            <MiniMap
              pannable
              zoomable
              ariaLabel={t('canvas.minimap')}
              nodeClassName={node => {
                const item = node as FlowNode;
                if (item.type === 'layer') return 'topo-mm-label';
                return `topo-mm-${item.type === 'topo' ? item.data.node.layer : item.data.layer}`;
              }}
            />
          )}
        </ReactFlow>
        <SearchBox nodes={nodes} onPick={onLocate} />
        <Hint />
        <ZoomButtons />
        <Legend besideMinimap={nodes.length > 40} />
      </div>
    </CanvasContext.Provider>
  );
}

const maxMatches = 8;

/** Find a node by name or type and jump to it, as in OrbitPact's topology canvas. */
function SearchBox({ nodes, onPick }: { nodes: TopoNode[]; onPick: (id: number) => void }) {
  const [query, setQuery] = useState('');
  const [active, setActive] = useState(0);
  const listId = useId();
  const text = query.trim().toLowerCase();
  const matches = useMemo(() => {
    if (!text) return [];
    const found: TopoNode[] = [];
    for (const node of nodes) {
      if (node.name.toLowerCase().includes(text) || node.subtype.toLowerCase().includes(text) || typeName(node.kind, node.subtype).toLowerCase().includes(text)) found.push(node);
      if (found.length === maxMatches) break;
    }
    return found;
  }, [nodes, text]);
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
  return (
    <div className="absolute left-4 top-4 z-20 w-[260px]">
      <label className="flex h-8 items-center gap-2 rounded-lg border border-line-strong bg-panel px-2.5">
        <Search size={14} strokeWidth={1.8} aria-hidden className="shrink-0 text-muted" />
        <span className="sr-only">{t('canvas.search')}</span>
        <input
          type="search"
          role="combobox"
          aria-expanded={matches.length > 0}
          aria-controls={listId}
          aria-activedescendant={matches[active] ? `${listId}-${matches[active].id}` : undefined}
          value={query}
          onChange={event => { setQuery(event.target.value); setActive(0); }}
          onKeyDown={onKeyDown}
          placeholder={t('canvas.searchPlaceholder')}
          className="min-w-0 flex-1 border-0 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim"
        />
      </label>
      {text && (
        <div className="mt-1 overflow-hidden rounded-lg border border-line-strong bg-panel shadow-lg">
          {matches.length === 0 ? (
            <p role="status" className="px-3 py-2 text-[13px] text-muted">{t('canvas.searchNone', { query: query.trim() })}</p>
          ) : (
            <ul id={listId} role="listbox" aria-label={t('canvas.search')}>
              {matches.map((node, index) => (
                <li
                  key={node.id}
                  id={`${listId}-${node.id}`}
                  role="option"
                  aria-selected={index === active}
                  onMouseEnter={() => setActive(index)}
                  onMouseDown={event => { event.preventDefault(); pick(node); }}
                  className={`flex cursor-pointer items-baseline justify-between gap-2 px-3 py-1.5 ${index === active ? 'bg-panel-2' : ''}`}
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

/** One line on how to drive the canvas; it can be put away. */
function Hint() {
  const [open, setOpen] = useState(true);
  if (!open) {
    return <button type="button" onClick={() => setOpen(true)} className="absolute right-4 top-4 z-10 rounded-lg border border-line bg-panel px-2.5 py-1 text-xs text-muted hover:text-fg">{t('canvas.showHint')}</button>;
  }
  return (
    <p className="absolute right-4 top-4 z-10 flex items-center gap-2 rounded-lg border border-line bg-panel py-1 pl-2.5 pr-1 text-xs text-muted">
      {t('canvas.hint')}
      <button type="button" aria-label={t('canvas.hideHint')} onClick={() => setOpen(false)} className="grid h-5 w-5 place-items-center rounded text-dim hover:bg-panel-2 hover:text-fg"><X size={12} aria-hidden /></button>
    </p>
  );
}

const zoomButton = 'grid h-8 w-8 place-items-center text-base text-fg hover:bg-panel-2';

function ZoomButtons() {
  const flow = useReactFlow();
  return (
    <div className="absolute bottom-4 left-4 z-10 flex flex-col overflow-hidden rounded-lg border border-line-strong bg-panel">
      <button type="button" aria-label={t('canvas.zoomIn')} className={`${zoomButton} border-b border-line`} onClick={() => void flow.zoomIn({ duration: 150 })}>+</button>
      <button type="button" aria-label={t('canvas.zoomOut')} className={`${zoomButton} border-b border-line`} onClick={() => void flow.zoomOut({ duration: 150 })}>−</button>
      <button type="button" aria-label={t('canvas.fit')} className={zoomButton} onClick={() => void flow.fitView({ ...fitOptions, duration: 300 })}>
        <svg aria-hidden="true" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"><path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5" /></svg>
      </button>
    </div>
  );
}

const legend = [
  { key: 'fault', line: 'border-t-[3px] border-bad' },
  { key: 'impact', line: 'border-t-2 border-warn' },
  { key: 'flow', line: 'border-t-2 border-topo-edge' },
  { key: 'deploy', line: 'border-t-2 border-dashed border-topo-edge' },
  { key: 'link', line: 'border-t-2 border-dotted border-topo-edge' },
  { key: 'stale', line: 'border-t-2 border-dotted border-dim opacity-50' },
];

function Legend({ besideMinimap }: { besideMinimap: boolean }) {
  // Leaves room for the minimap in the bottom-right corner when it is shown.
  return (
    <p className={`absolute bottom-4 left-16 z-10 flex flex-wrap gap-x-4 gap-y-1 rounded-lg border border-line bg-panel px-2.5 py-1.5 text-xs leading-[18px] text-muted ${besideMinimap ? 'max-w-[calc(100%-19rem)]' : 'max-w-[calc(100%-5rem)]'}`}>
      {legend.map(item => (
        <span key={item.key} className="inline-flex items-center gap-1.5">
          <span aria-hidden="true" className={`h-0 w-[18px] ${item.line}`} />{t(`legend.${item.key}`)}
        </span>
      ))}
    </p>
  );
}
