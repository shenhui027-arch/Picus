import {
  createContext,
  memo,
  useCallback,
  useContext,
  useDeferredValue,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type RefObject,
} from 'react';
import { useTranslation } from 'react-i18next';
import type { TFunction } from 'i18next';
import { Link } from 'react-router';
import {
  Handle,
  MiniMap,
  Position,
  ReactFlow,
  ReactFlowProvider,
  useReactFlow,
  useStore,
  type Edge,
  type Node,
  type NodeProps,
  type Viewport,
} from '@xyflow/react';
import '@xyflow/react/dist/base.css';
import { useColorMode } from '../../../ui/useColorMode';
import {
  Activity,
  Undo2,
  ChevronDown,
  ChevronRight,
  ChevronUp,
  EyeOff,
  GitBranch,
  Maximize2,
  Minus,
  Plus,
  Search,
  SlidersHorizontal,
  X,
} from 'lucide-react';
import {
  Button,
  IconButton,
  Popover,
  PopoverContent,
  PopoverTrigger,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  StatusDot,
  Switch,
  ToggleChips,
  Tooltip,
} from '../../../ui';
import { formatPercent } from '../../../lib/format';
import { useHomeIncidents } from '../../home/api';
import { useResetLayout, useSaveLayout, useTopologyLayout } from './api';
import { dropIntoOrder, flowLayoutScope, laneAt, layoutHints, positionsFromOrder } from './flowEdit';
import { observationWindow, tracesHref } from '../../telemetry/links';
import { codeText, formatCompactMs, formatCompactRps, reasonText } from '../format';
import { motionMs, viewMotion } from '../motion';
import '../topology.css';
import type { MapComponent, MapLink, MapOrphan, MapStatus, MapSystem, MapView } from './api';
import { UserBadge } from './ComponentBadge';
import { ComponentCard } from './ComponentCard';
import { FlowEdge, type FlowEdgeData } from './FlowEdge';
import { HostLegend } from './HostLegend';
import { layoutLayered, type LayeredLink, type LayeredNode } from './layoutLayered';
import { Pagination } from '../../../../packages/ui/src/data.js';
import { indexFlowLinks, pathCrumbs, pickDefaultIncidentFocus, pickIncidentFocus, pickPrimaryEntry, selectPath } from './pathMode';
import {
  CARD_HEIGHT,
  detectHubs,
  edgeWidthByTraffic,
  flowEdgeStyle,
  GROUP_GAP,
  GROUP_PAD,
  isMiddlewareInternalLink,
  measureCardWidth,
  NODE_GAP,
  RANK_GAP,
  STATUS_RANK,
  summarizeMapHealth,
  tierTokens,
  tierTone,
  USER_H,
  USER_W,
} from './visual';

type ComponentKind = MapComponent['kind'];
type OrphanReason = MapOrphan['reason'] | 'links_not_shown';

const ALL_KINDS: ComponentKind[] = ['service', 'middleware', 'external', 'workload'];
const ORPHAN_REASONS: OrphanReason[] = ['links_not_shown', 'not_traced', 'no_traffic', 'unresolved_peer', 'client_only', 'infra_only'];

interface FlowActions {
  onClickComponent: (key: string) => void;
  onClickUser: (entryKey: string) => void;
  onToggleCollapse: (systemId: string) => void;
}

const FlowActionsContext = createContext<FlowActions>({
  onClickComponent: () => undefined,
  onClickUser: () => undefined,
  onToggleCollapse: () => undefined,
});

type ComponentNodeData = {
  component: MapComponent;
  width: number;
  techLine?: string;
  traffic?: Pick<MapLink, 'rps' | 'p95_ms'>;
  selected: boolean;
  onPath: boolean;
  isNew: boolean;
  hubInCount: number;
  hubTone: 'ok' | 'warn' | 'bad';
  showDeployDots: boolean;
  hosts: { id: number; name: string }[];
};

type UserNodeData = {
  entryKey: string;
  selected: boolean;
  onPath: boolean;
};

type LaneNodeData = {
  system: MapSystem;
  entryName: string;
  componentCount: number;
  abnormalCount: number;
  worstStatus: MapStatus;
  collapsed: boolean;
  rpsText?: string;
};

type SharedFrameNodeData = {
  count: number;
};

type HubDividerNodeData = {
  label: string;
};

type FlowCanvasNode =
  | Node<ComponentNodeData, 'component'>
  | Node<UserNodeData, 'user'>
  | Node<LaneNodeData, 'lane'>
  | Node<SharedFrameNodeData, 'sharedFrame'>
  | Node<HubDividerNodeData, 'hubDivider'>;

type FlowCanvasEdge = Edge<FlowEdgeData, 'flow'>;

const miniMapStyle = { width: 176, height: 112 };
function miniMapColor(node: FlowCanvasNode) {
  if (node.type !== 'component') return 'transparent';
  if (node.data.component.status === 'bad') return 'var(--color-bad)';
  if (node.data.component.status === 'warn') return 'var(--color-warn)';
  return tierTokens(tierTone(node.data.component)).line;
}

// The layout already fixes both dimensions. Supply the same anchors used in the DOM so
// React Flow can cull offscreen cards before its first measurement, including after selection.
const anchors = [
  { id: 'out', type: 'source', position: Position.Right },
  { id: 'in', type: 'target', position: Position.Left },
] as const;

function cardHandles(width: number, height: number) {
  return anchors.map(handle => ({ ...handle, x: handle.position === Position.Right ? width : 0, y: height / 2 }));
}

function HiddenHandles() {
  return anchors.map(handle => <Handle key={handle.id} {...handle} isConnectable={false} className="topo-handle" />);
}

const FlowComponentNode = memo(function FlowComponentNode({ data }: NodeProps<Node<ComponentNodeData, 'component'>>) {
  const { t } = useTranslation('topology');
  const { onClickComponent } = useContext(FlowActionsContext);
  // Only format the secondary line for cards inside React Flow's viewport.
  const { component, traffic } = data;
  const reason = component.reason;
  return (
    <div className="flow-node-shell h-full w-full">
      <HiddenHandles />
      <ComponentCard
        component={data.component}
        width={data.width}
        techLine={data.techLine ?? componentTechLine(component, t)}
        metricText={traffic && linkMetricsText(traffic)}
        reasonLabel={reason ? reasonText(reason) : undefined}
        selected={data.selected}
        onPath={data.onPath}
        isNew={data.isNew}
        hubInCount={data.hubInCount}
        hubTone={data.hubTone}
        showDeployDots={data.showDeployDots}
        hosts={data.hosts}
        onClick={() => onClickComponent(data.component.key)}
      />
    </div>
  );
});

const FlowUserNode = memo(function FlowUserNode({ data }: NodeProps<Node<UserNodeData, 'user'>>) {
  const { t } = useTranslation('topology');
  const { onClickUser } = useContext(FlowActionsContext);
  return (
    <div className="flow-node-shell h-full w-full">
      <HiddenHandles />
      <button
        type="button"
        onClick={() => onClickUser(data.entryKey)}
        aria-pressed={data.selected}
        className={`flow-capsule ${data.selected || data.onPath ? 'flow-capsule-focus' : ''}`}
      >
        <UserBadge />
        <span>{t('map.userNode')}</span>
      </button>
    </div>
  );
});

const FlowLaneNode = memo(function FlowLaneNode({ data }: NodeProps<Node<LaneNodeData, 'lane'>>) {
  const { t } = useTranslation('topology');
  const { onToggleCollapse } = useContext(FlowActionsContext);
  const { system, entryName, componentCount, abnormalCount, worstStatus, collapsed, rpsText } = data;
  const toneCls = worstStatus === 'bad' ? 'flow-lane-bad' : worstStatus === 'warn' ? 'flow-lane-warn' : '';

  return (
    <div
      className={`flow-lane ${toneCls}`}
      onDoubleClick={() => onToggleCollapse(system.id)}
    >
      <div className="flex h-8 items-center gap-2 px-3">
        <Tooltip content={t(collapsed ? 'map.expandSystem' : 'map.collapseSystem')}>
          <button
            type="button"
            onClick={() => onToggleCollapse(system.id)}
            aria-expanded={!collapsed}
            className="motion-fast pointer-events-auto inline-flex min-w-0 items-center gap-1.5 rounded px-1 py-0.5 text-left transition-colors hover:bg-panel-2"
          >
            {collapsed
              ? <ChevronRight size={13} aria-hidden className="shrink-0 text-dim" />
              : <ChevronDown size={13} aria-hidden className="shrink-0 text-dim" />}
            <span className="truncate text-[12px] font-semibold text-fg">{system.name}</span>
          </button>
        </Tooltip>
        {entryName && !collapsed && (
          <span className="flow-lane-entry truncate text-[11px] text-topo-sub">
            {t('map.laneEntry', { name: entryName })}
          </span>
        )}
        <span className="shrink-0 text-[11px] text-topo-sub tabular-nums">
          {t('map.laneServices', { count: componentCount })}
        </span>
        {rpsText && (
          <span className="shrink-0 font-mono text-[11px] text-muted tabular-nums">{rpsText}</span>
        )}
        {abnormalCount > 0 && (
          <span className={`ml-auto inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-medium tabular-nums ${
            worstStatus === 'bad' ? 'bg-bad-soft text-bad-text' : 'bg-warn-soft text-warn'
          }`}>
            <span aria-hidden className={`size-1.5 rounded-full ${worstStatus === 'bad' ? 'bg-bad' : 'bg-warn'}`} />
            {t('map.laneAbnormal', { count: abnormalCount })}
          </span>
        )}
      </div>
    </div>
  );
});

const FlowSharedFrameNode = memo(function FlowSharedFrameNode({ data }: NodeProps<Node<SharedFrameNodeData, 'sharedFrame'>>) {
  const { t } = useTranslation('topology');
  return (
    <div className="flow-shared-frame pointer-events-none">
      <div className="flex h-8 items-center gap-2 px-3">
        <span className="text-[12px] font-semibold text-dim">{t('map.sharedColumn')}</span>
        <span className="font-mono text-[11px] text-dim tabular-nums">{data.count}</span>
      </div>
    </div>
  );
});

const FlowHubDividerNode = memo(function FlowHubDividerNode({ data }: NodeProps<Node<HubDividerNodeData, 'hubDivider'>>) {
  return (
    <div className="flow-hub-divider pointer-events-none">
      <span className="block text-[11px] font-medium text-dim">{data.label}</span>
    </div>
  );
});

const nodeTypes = {
  component: FlowComponentNode,
  user: FlowUserNode,
  lane: FlowLaneNode,
  sharedFrame: FlowSharedFrameNode,
  hubDivider: FlowHubDividerNode,
};

const edgeTypes = {
  flow: FlowEdge,
};

export const ZOOM_DETAIL_MID = 0.85;
export const ZOOM_DETAIL_FAR = 0.5;

/** Maps current canvas zoom to the three semantic card detail tiers (§4.2). Pure. */
/**
 * Path Bar step for a window-level arrow key: -1/1 for Left/Right, 0 otherwise. A key some control
 * already handled (e.g. a Segmented view switch) is skipped so it doesn't also move the path focus.
 */
export function pathBarArrowStep(e: Pick<KeyboardEvent, 'key' | 'defaultPrevented'>): -1 | 0 | 1 {
  if (e.defaultPrevented) return 0;
  return e.key === 'ArrowRight' ? 1 : e.key === 'ArrowLeft' ? -1 : 0;
}

export function zoomDetailTier(zoom: number): 'full' | 'mid' | 'far' {
  if (zoom < ZOOM_DETAIL_FAR) return 'far';
  if (zoom < ZOOM_DETAIL_MID) return 'mid';
  return 'full';
}

/** Three-tier zoom detail classes on the container (no inverse font scaling). */
function ZoomDetail({ target }: { target: RefObject<HTMLDivElement | null> }) {
  const zoom = useStore(state => Math.round(state.transform[2] * 20) / 20);
  const tier = zoomDetailTier(zoom);
  useLayoutEffect(() => {
    const el = target.current;
    if (!el) return;
    el.classList.toggle('flow-zoom-mid', tier === 'mid');
    el.classList.toggle('flow-zoom-far', tier === 'far');
  }, [tier, target]);
  return null;
}

function useStableBy<T>(value: T, key: string): T {
  const ref = useRef({ key, value });
  if (ref.current.key !== key) ref.current = { key, value };
  return ref.current.value;
}

const byIds = (ids: Iterable<string>) => [...ids].map(id => `[data-id="${CSS.escape(id)}"]`).join(',');
const compare = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);

export interface FlowBounds {
  minX: number;
  minY: number;
  width: number;
  height: number;
}

export const MIN_FIT_ZOOM = 0.85;
export const MAX_FIT_ZOOM = 1.0;
const PHONE_FIT_ZOOM = 0.6;
const CANVAS_MIN_ZOOM = 0.25;

/** Computes tight bounding box for a set of placed node keys. Pure. */
export function computeTargetBounds(
  keys: Iterable<string>,
  nodes: Map<string, { x: number; y: number; w: number; h: number }>,
): FlowBounds | null {
  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  for (const k of keys) {
    const b = nodes.get(k);
    if (!b) continue;
    minX = Math.min(minX, b.x);
    minY = Math.min(minY, b.y);
    maxX = Math.max(maxX, b.x + b.w);
    maxY = Math.max(maxY, b.y + b.h);
  }
  if (!Number.isFinite(minX) || !Number.isFinite(minY)) return null;
  return { minX, minY, width: Math.max(0, maxX - minX), height: Math.max(0, maxY - minY) };
}

/**
 * Computes the fit viewport inside `container` minus overlays (§4.2):
 * Keeps labels readable on entry, allows the middle detail tier on phones,
 * and pans just far enough to bring `focusBounds` (an active fault/path) into the entry-aligned view. Pure.
 */
export function computeFitViewport(
  container: { width: number; height: number },
  bounds: FlowBounds,
  padding: { x: number; top: number; bottom: number },
  zoomLimits?: { min: number; max: number },
  focusBounds?: FlowBounds | null,
): { x: number; y: number; zoom: number } | null {
  if (container.width <= 0 || container.height <= 0 || bounds.width <= 0 || bounds.height <= 0) {
    return null;
  }
  const availW = Math.max(120, container.width - padding.x * 2);
  const availH = Math.max(120, container.height - padding.top - padding.bottom);
  const rawZoom = Math.min(availW / bounds.width, availH / bounds.height);
  const minZoom = zoomLimits?.min ?? (container.width < 640 && !focusBounds ? PHONE_FIT_ZOOM : MIN_FIT_ZOOM);
  const zoom = Math.min(zoomLimits?.max ?? MAX_FIT_ZOOM, Math.max(minZoom, rawZoom));
  const scaledW = bounds.width * zoom;
  const scaledH = bounds.height * zoom;

  const entryX = padding.x - bounds.minX * zoom;
  const minPanX = container.width - padding.x - (bounds.minX + bounds.width) * zoom;
  let x = scaledW <= availW ? padding.x + (availW - scaledW) / 2 - bounds.minX * zoom : entryX;

  const topY = padding.top - bounds.minY * zoom;
  const minPanY = container.height - padding.bottom - (bounds.minY + bounds.height) * zoom;
  const offsetY = container.width < 640 && !zoomLimits ? (availH - scaledH) / 2 : Math.min(36, (availH - scaledH) / 3);
  let y = topY + Math.max(0, offsetY);

  if (focusBounds && focusBounds.width > 0 && focusBounds.height > 0) {
    if (scaledW > availW) {
      const fLeft = focusBounds.minX * zoom + x;
      const fRight = (focusBounds.minX + focusBounds.width) * zoom + x;
      const right = container.width - padding.x;
      if (fRight > right && focusBounds.width * zoom <= availW) {
        // Pan only as far as the fault needs, so as much of the entry side as possible stays in view.
        x = Math.min(entryX, Math.max(minPanX, x - (fRight - right)));
      } else if (fLeft < padding.x || fRight > right) {
        const focusCenterX = (focusBounds.minX + focusBounds.width / 2) * zoom;
        const centeredX = container.width / 2 - focusCenterX;
        x = Math.min(entryX, Math.max(minPanX, centeredX));
      }
    }
    if (scaledH > availH) {
      const fTop = focusBounds.minY * zoom + y;
      const fBottom = (focusBounds.minY + focusBounds.height) * zoom + y;
      if (fTop < padding.top || fBottom > container.height - padding.bottom) {
        const focusCenterY = (focusBounds.minY + focusBounds.height / 2) * zoom;
        const centeredY = padding.top + availH / 2 - focusCenterY;
        y = Math.min(topY, Math.max(minPanY, centeredY));
      }
    }
  }

  return { x, y, zoom };
}

function fitFlowViewport(
  flow: ReturnType<typeof useReactFlow<FlowCanvasNode, FlowCanvasEdge>>,
  size: { width: number; height: number },
  bounds: FlowBounds,
  padding: { x: number; top: number; bottom: number },
  duration: number,
  focusBounds?: FlowBounds | null,
  overview = false,
): boolean {
  if (!flow.viewportInitialized) return false;
  const vp = computeFitViewport(
    size,
    bounds,
    padding,
    overview ? { min: CANVAS_MIN_ZOOM, max: MAX_FIT_ZOOM } : undefined,
    focusBounds,
  );
  if (!vp) return false;
  void flow.setViewport(vp, { duration });
  return true;
}

export interface FlowProjection {
  systems: MapSystem[];
  sysEntrySet: Set<string>;
  primaryEntryBySys: Map<string, string>;
  entryTrafficBySys: Map<string, number>;
  connectedComps: MapComponent[];
  visibleLinks: MapLink[];
  linkIndex: ReturnType<typeof indexFlowLinks>;
  sharedKeys: Set<string>;
  laneMembers: Map<string, MapComponent[]>;
  hubKeys: Set<string>;
  outDegree: Map<string, number>;
  trayGroups: Map<OrphanReason, MapComponent[]>;
  tcpOnlyGraph: boolean;
}

/** Projects raw MapView data into visible swimlane members, shared middlewares, hubs, and orphans. Pure. */
export function projectFlowMap(
  map: MapView,
  options: {
    selectedSystem: string;
    enabledKinds: ReadonlySet<ComponentKind>;
    showWeak: boolean;
  },
  compByKey = new Map(map.components.map(c => [c.key, c])),
): FlowProjection {
  const { selectedSystem, enabledKinds, showWeak } = options;
  const systems = selectedSystem === 'all'
    ? map.systems
    : map.systems.filter(s => s.id === selectedSystem);

  const kindFiltered = map.components.filter(c => enabledKinds.has(c.kind));
  const kindKeys = new Set(kindFiltered.map(c => c.key));

  // When scoped to one system, include its members + any shared component linked directly to them.
  const rawVisibleLinks = map.links.filter(l => {
    if (!kindKeys.has(l.from) || !kindKeys.has(l.to)) return false;
    if (isMiddlewareInternalLink(l, compByKey)) return false;
    if (!showWeak && l.evidence === 'tcp') return false;
    return true;
  });

  const inScopeKeys = selectedSystem === 'all' ? kindKeys : new Set<string>();
  if (selectedSystem !== 'all') {
    for (const c of kindFiltered) {
      if (systems.length > 0 && c.system_ids.includes(selectedSystem)) inScopeKeys.add(c.key);
    }
    for (const l of rawVisibleLinks) {
      if (inScopeKeys.has(l.from) && compByKey.get(l.to)?.role === 'shared') inScopeKeys.add(l.to);
      if (inScopeKeys.has(l.to) && compByKey.get(l.from)?.role === 'shared') inScopeKeys.add(l.from);
    }
  }

  const visibleLinks = selectedSystem === 'all' ? rawVisibleLinks : rawVisibleLinks.filter(l => inScopeKeys.has(l.from) && inScopeKeys.has(l.to));
  const linkIndex = indexFlowLinks(visibleLinks);
  const connectedKeys = new Set<string>();
  const outDegree = new Map<string, number>();
  for (const l of visibleLinks) {
    connectedKeys.add(l.from);
    connectedKeys.add(l.to);
    outDegree.set(l.from, (outDegree.get(l.from) ?? 0) + 1);
  }

  const orphanReasonByKey = new Map<string, OrphanReason>(map.orphans.map(o => [o.key, o.reason]));
  const trayGroups = new Map<OrphanReason, MapComponent[]>();
  for (const r of ORPHAN_REASONS) trayGroups.set(r, []);

  const connectedComps: MapComponent[] = [];
  for (const comp of kindFiltered) {
    if (!inScopeKeys.has(comp.key)) continue;
    if (!connectedKeys.has(comp.key) || orphanReasonByKey.has(comp.key)) {
      // Internal links and links outside the current filters say nothing about traffic.
      const reason = orphanReasonByKey.get(comp.key) ?? 'links_not_shown';
      const group = trayGroups.get(reason) ?? trayGroups.get('links_not_shown')!;
      group.push(comp);
    } else {
      connectedComps.push(comp);
    }
  }

  // Shared middleware column (when showing multiple systems and component serves >=2 systems or has role==='shared').
  const multiSystem = selectedSystem === 'all' && systems.length > 1;
  const sharedKeys = new Set<string>();
  if (multiSystem) {
    for (const comp of connectedComps) {
      if (comp.kind === 'middleware' && (comp.role === 'shared' || comp.system_ids.length === 0 || comp.system_ids.length > 1)) {
        sharedKeys.add(comp.key);
      }
    }
  }

  // Index memberships once. The lane order uses all members, including shared components,
  // and stays independent of traffic changes on each refresh.
  const memberKeys = new Map(systems.map(sys => [sys.id, new Set<string>()]));
  for (const comp of connectedComps) {
    for (const id of comp.system_ids) memberKeys.get(id)?.add(comp.key);
  }
  const orderedSystems = [...systems].sort((a, b) =>
    memberKeys.get(b.id)!.size - memberKeys.get(a.id)!.size || compare(a.id, b.id),
  );

  const entryTrafficBySys = new Map<string, number>();
  const systemsByEntry = new Map<string, string[]>();
  for (const sys of systems) {
    entryTrafficBySys.set(sys.id, 0);
    for (const key of new Set(sys.entry_ids)) {
      const ids = systemsByEntry.get(key);
      if (ids) ids.push(sys.id);
      else systemsByEntry.set(key, [sys.id]);
    }
  }
  for (const link of visibleLinks) {
    if (link.rps === undefined) continue;
    for (const id of systemsByEntry.get(link.from) ?? []) {
      entryTrafficBySys.set(id, entryTrafficBySys.get(id)! + link.rps);
    }
  }

  // Assign each non-shared connected component to its primary swimlane system.
  const laneMembers = new Map<string, MapComponent[]>();
  for (const sys of orderedSystems) laneMembers.set(sys.id, []);
  const fallbackSysId = orderedSystems[0]?.id;
  for (const comp of connectedComps) {
    if (sharedKeys.has(comp.key)) continue;
    const ownerId = comp.system_ids.find(sid => laneMembers.has(sid)) ?? fallbackSysId;
    if (ownerId) laneMembers.get(ownerId)!.push(comp);
  }

  const primaryEntryBySys = new Map<string, string>();
  for (const sys of orderedSystems) {
    const sysMemberKeys = memberKeys.get(sys.id)!;
    for (const member of laneMembers.get(sys.id)!) sysMemberKeys.add(member.key);
    const candidates = sys.entry_ids.filter(eid => sysMemberKeys.has(eid));
    const preferred =
      sys.derived && sys.id.startsWith('derived:')
        ? new Set([sys.id.slice('derived:'.length)])
        : undefined;
    const primary = pickPrimaryEntry(linkIndex, candidates, sysMemberKeys, preferred);
    if (primary) primaryEntryBySys.set(sys.id, primary);
  }

  // Hubs: components with >=4 incoming links and 0 outgoing links (not in shared column).
  const hubCandidates = connectedComps.filter(c => !sharedKeys.has(c.key));
  const hubKeys = detectHubs(hubCandidates, visibleLinks);

  return {
    systems: orderedSystems,
    sysEntrySet: new Set(systemsByEntry.keys()),
    primaryEntryBySys,
    entryTrafficBySys,
    connectedComps,
    visibleLinks,
    linkIndex,
    sharedKeys,
    laneMembers,
    hubKeys,
    outDegree,
    trayGroups,
    tcpOnlyGraph: visibleLinks.length > 0 && visibleLinks.every(l => l.evidence === 'tcp'),
  };
}

const collapsedCardWidth = 232;

/** Computes stable layered geometry and tight graph bounds from a FlowProjection. Pure. */
export function buildFlowLayout(
  structure: FlowProjection,
  options: {
    collapsedSystems: ReadonlySet<string>;
    orderMemory?: Map<number, string[]>;
    /** Auto-fold probes use the same cards as the expanded layout. */
    measured?: ReadonlyMap<string, { w: number }>;
    /** Columns the user placed components in (edit mode); they win over call depth. */
    rankHints?: ReadonlyMap<string, number>;
  },
) {
  const { collapsedSystems, orderMemory, rankHints } = options;
  const layeredNodes: LayeredNode[] = [];
  const layeredLinks: LayeredLink[] = [];
  const userNodes: { id: string; entryKey: string; groupKey: string }[] = [];
  const collapsedNodes: { id: string; sys: MapSystem; groupKey: string }[] = [];
  const laneGroupMeta = new Map<string, { sys: MapSystem; members: MapComponent[]; hubKeys: string[] }>();

  const collapsedMemberToNode = new Map<string, string>();
  const activeLanes = structure.systems.filter(s => (structure.laneMembers.get(s.id)?.length ?? 0) > 0);
  let globalMaxRank = 0;

  activeLanes.forEach((sys, laneIdx) => {
    const groupKey = `lane:${String(laneIdx).padStart(4, '0')}:${sys.id}`;
    const members = structure.laneMembers.get(sys.id) ?? [];
    if (collapsedSystems.has(sys.id)) {
      const colId = `collapsed:${sys.id}`;
      collapsedNodes.push({ id: colId, sys, groupKey });
      layeredNodes.push({ key: colId, w: collapsedCardWidth, h: 48, rank: 0, group: groupKey });
      for (const m of members) collapsedMemberToNode.set(m.key, colId);
      laneGroupMeta.set(groupKey, { sys, members, hubKeys: [] });
      return;
    }

    const memberSet = new Set(members.map(m => m.key));
    const nonHubs = members.filter(m => !structure.hubKeys.has(m.key));
    const laneHubComps = members.filter(m => structure.hubKeys.has(m.key));
    const laneHubs = laneHubComps.map(m => m.key);
    const minDepth = nonHubs.length > 0 ? Math.min(...nonHubs.map(m => m.depth)) : 0;

    const rawRanks = new Map<string, number>();
    let maxServiceRank = 0;
    for (const m of nonHubs) {
      const d = Math.max(0, m.depth - minDepth);
      rawRanks.set(m.key, d);
      const isLeafStore =
        m.role !== 'gateway' &&
        m.tier !== 'access' &&
        (m.tier === 'data' || m.kind === 'middleware') &&
        (structure.outDegree.get(m.key) ?? 0) === 0;
      if (!isLeafStore) maxServiceRank = Math.max(maxServiceRank, d);
    }

    let laneMaxRank = 0;
    for (const m of nonHubs) {
      const isLeafStore =
        m.role !== 'gateway' &&
        m.tier !== 'access' &&
        (m.tier === 'data' || m.kind === 'middleware') &&
        (structure.outDegree.get(m.key) ?? 0) === 0;
      const hinted = rankHints?.get(m.key);
      const auto = isLeafStore ? Math.max(rawRanks.get(m.key) ?? 0, maxServiceRank + 1) : (rawRanks.get(m.key) ?? 0);
      const r = hinted !== undefined && hinted >= 0 ? hinted : auto;
      laneMaxRank = Math.max(laneMaxRank, r);
      globalMaxRank = Math.max(globalMaxRank, r);
      const w = options.measured?.get(m.key)?.w ?? measureCardWidth(m.name, { isEntry: m.role === 'entry' });
      layeredNodes.push({ key: m.key, w, h: CARD_HEIGHT, rank: r, group: groupKey });
    }

    const hubRank = laneMaxRank + 1;
    if (laneHubComps.length > 0) {
      globalMaxRank = Math.max(globalMaxRank, hubRank);
      for (const m of laneHubComps) {
        const w = options.measured?.get(m.key)?.w ?? measureCardWidth(m.name, { isEntry: false });
        layeredNodes.push({ key: m.key, w, h: CARD_HEIGHT, rank: hubRank, group: groupKey });
      }
    }

    // Entry user capsules at rank = -1.
    const entries = sys.entry_ids.filter(eid => memberSet.has(eid));
    const fallbackEntries = entries.length > 0
      ? entries
      : nonHubs.filter(m => m.role === 'entry' || (rawRanks.get(m.key) ?? 0) === 0).slice(0, 1).map(m => m.key);

    for (const eid of fallbackEntries) {
      const uid = `user:${sys.id}:${eid}`;
      userNodes.push({ id: uid, entryKey: eid, groupKey });
      layeredNodes.push({ key: uid, w: USER_W, h: USER_H, rank: -1, group: groupKey });
      layeredLinks.push({ from: uid, to: eid, weight: 10 });
    }

    laneGroupMeta.set(groupKey, { sys, members, hubKeys: laneHubs });
  });

  // Shared middleware column on the far right.
  const sharedRank = globalMaxRank + 1;
  const sharedList = structure.connectedComps.filter(c => structure.sharedKeys.has(c.key));
  for (const comp of sharedList) {
    const w = options.measured?.get(comp.key)?.w ?? measureCardWidth(comp.name, { isEntry: false });
    layeredNodes.push({ key: comp.key, w, h: CARD_HEIGHT, rank: sharedRank });
  }

  // Add layout links (mapping collapsed lanes to their collapsed summary node).
  const foldedHubLinks = new Map<string, MapLink[]>();
  for (const link of structure.visibleLinks) {
    const fromKey = collapsedMemberToNode.get(link.from) ?? link.from;
    const toKey = collapsedMemberToNode.get(link.to) ?? link.to;
    if (fromKey === toKey) continue;
    if (structure.hubKeys.has(link.to) && !collapsedMemberToNode.has(link.to)) {
      const list = foldedHubLinks.get(link.to) ?? [];
      list.push(link);
      foldedHubLinks.set(link.to, list);
      layeredLinks.push({ from: fromKey, to: toKey, weight: 0.1 });
    } else {
      const isCollapsedEnd =
        collapsedMemberToNode.has(link.from) || collapsedMemberToNode.has(link.to);
      const collapsible =
        !isCollapsedEnd &&
        link.evidence !== 'manual' &&
        (link.mode === 'async' || link.evidence === 'tcp');
      layeredLinks.push({
        from: fromKey,
        to: toKey,
        weight: Math.max(1, (link.rps ?? 1) + (link.evidence === 'tcp' ? 0.5 : 2)),
        collapsible,
      });
    }
  }

  const result = layoutLayered(layeredNodes, layeredLinks, {
    direction: 'LR',
    rankGap: RANK_GAP,
    nodeGap: NODE_GAP,
    groupGap: GROUP_GAP,
    groupPad: GROUP_PAD,
    memory: orderMemory,
  });

  // Compute hub divider bounds per lane and shared column frame bounds.
  const hubDividers: { id: string; x: number; y: number; h: number }[] = [];
  for (const [groupKey, meta] of laneGroupMeta) {
    if (meta.hubKeys.length === 0) continue;
    const laneBox = result.groups.get(groupKey);
    if (!laneBox) continue;
    const placedHubXs = meta.hubKeys.map(k => result.nodes.get(k)?.x).filter((v): v is number => v !== undefined);
    if (placedHubXs.length === 0) continue;
    const minHubX = Math.min(...placedHubXs);
    hubDividers.push({
      id: `hubdiv:${meta.sys.id}`,
      x: minHubX - Math.max(40, RANK_GAP - 4),
      y: laneBox.y + 34,
      h: Math.max(40, laneBox.h - 44),
    });
  }

  let sharedFrame: { x: number; y: number; w: number; h: number } | null = null;
  if (sharedList.length > 0) {
    const boxes = sharedList.map(c => result.nodes.get(c.key)).filter((b): b is NonNullable<typeof b> => Boolean(b));
    if (boxes.length > 0) {
      const minX = Math.min(...boxes.map(b => b.x)) - 14;
      const minY = Math.min(...boxes.map(b => b.y)) - 36;
      const maxX = Math.max(...boxes.map(b => b.x + b.w)) + 14;
      const maxY = Math.max(...boxes.map(b => b.y + b.h)) + 14;
      sharedFrame = { x: minX, y: minY, w: maxX - minX, h: maxY - minY };
    }
  }

  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  const includeRect = (r: { x: number; y: number; w: number; h: number }) => {
    minX = Math.min(minX, r.x);
    minY = Math.min(minY, r.y);
    maxX = Math.max(maxX, r.x + r.w);
    maxY = Math.max(maxY, r.y + r.h);
  };
  for (const b of result.nodes.values()) includeRect(b);
  for (const g of result.groups.values()) includeRect(g);
  if (sharedFrame) includeRect(sharedFrame);
  for (const route of result.routes.values()) {
    for (const p of route.points) {
      minX = Math.min(minX, p.x);
      minY = Math.min(minY, p.y);
      maxX = Math.max(maxX, p.x);
      maxY = Math.max(maxY, p.y);
    }
  }
  for (const stub of result.stubs.values()) {
    maxX = Math.max(maxX, stub.labelAnchor.x + 84);
    maxY = Math.max(maxY, stub.labelAnchor.y + 8);
  }
  const bounds: FlowBounds =
    Number.isFinite(minX) && Number.isFinite(minY)
      ? { minX, minY, width: Math.max(0, maxX - minX), height: Math.max(0, maxY - minY) }
      : { minX: 0, minY: 0, width: result.width, height: result.height };

  return {
    result,
    bounds,
    userNodes,
    collapsedNodes,
    collapsedMemberToNode,
    laneGroupMeta,
    foldedHubLinks,
    hubDividers,
    sharedFrame,
    sharedCount: sharedList.length,
  };
}

/**
 * Picks lowest-traffic secondary systems to auto-collapse on initial mount when the full graph
 * cannot fit horizontally at `minZoom` (§4.2, §5.4). Skips the primary system and any lane
 * containing abnormal components or the current focus key; keeps only folds that shrink width. Pure.
 */
export function pickAutoCollapsedSystems(
  structure: FlowProjection,
  container: { width: number; height: number },
  padding: { x: number; top: number; bottom: number },
  focusKey: string | null = null,
  minZoom: number = MIN_FIT_ZOOM,
  initial?: ReturnType<typeof buildFlowLayout>,
): Set<string> {
  const activeLanes = structure.systems.filter(s => (structure.laneMembers.get(s.id)?.length ?? 0) > 0);
  if (activeLanes.length <= 1 || container.width <= 0) return new Set();

  const availW = Math.max(120, container.width - padding.x * 2);
  const expanded = initial ?? buildFlowLayout(structure, { collapsedSystems: new Set() });
  let bestW = expanded.bounds.width;
  if (bestW * minZoom <= availW) return new Set();

  // Secondary lanes ordered from lowest traffic to highest (primary lane stays expanded).
  // Lanes themselves are ordered stably; only the collapse choice looks at traffic.
  const traffic = (id: string) => structure.entryTrafficBySys.get(id) ?? 0;
  const byTraffic = [...activeLanes].sort((x, y) => traffic(y.id) - traffic(x.id) || compare(x.id, y.id));
  const candidates = byTraffic.slice(1).reverse().filter(sys =>
    !structure.laneMembers.get(sys.id)?.some(m => m.status === 'bad' || m.status === 'warn' || m.key === focusKey));
  let bestSet = new Set<string>();
  const working = new Set<string>();

  // Every surviving rank must fit its widest card. If even this lower bound cannot
  // improve the current fit, skip routing the entire graph. Stubs and shared frames
  // may add width, so still measure any potentially winning fold with the real layout.
  if (!candidates.length) return bestSet;
  const owner = new Map<string, string>();
  for (const { sys, members } of expanded.laneGroupMeta.values()) {
    for (const member of members) owner.set(member.key, sys.id);
  }
  for (const user of expanded.userNodes) owner.set(user.id, expanded.laneGroupMeta.get(user.groupKey)!.sys.id);
  const canShrink = () => {
    let width = GROUP_PAD.left + GROUP_PAD.right - RANK_GAP;
    for (const [rank, keys] of expanded.result.order) {
      let widest = rank === 0 ? collapsedCardWidth : 0;
      for (const key of keys) {
        const system = owner.get(key);
        if (!system || !working.has(system)) widest = Math.max(widest, expanded.result.nodes.get(key)!.w);
      }
      if (widest) width += widest + RANK_GAP;
    }
    return width < bestW;
  };

  // Test the quietest lane first. On large maps, group subsequent probes so opening
  // the page never runs a full graph layout once per system.
  const stride = Math.max(1, Math.ceil((candidates.length - 1) / 7));
  for (let i = 0; i < candidates.length; i++) {
    working.add(candidates[i].id);
    if (i % stride !== 0 && i + 1 < candidates.length) continue;
    if (!canShrink()) continue;
    // Collapsing a lane doesn't change the order within any remaining lane.
    const nextW = buildFlowLayout(structure, {
      collapsedSystems: working, orderMemory: expanded.result.order, measured: expanded.result.nodes,
    }).bounds.width;
    if (nextW < bestW) {
      bestW = nextW;
      bestSet = new Set(working);
      if (bestW * minZoom <= availW) break;
    }
  }
  return bestSet;
}

function linkMetricsText(link: Pick<MapLink, 'rps' | 'p95_ms'>): string {
  return [
    link.rps !== undefined ? formatCompactRps(link.rps) : null,
    link.p95_ms !== undefined ? `P95 ${formatCompactMs(link.p95_ms)}` : null,
  ]
    .filter(Boolean)
    .join(' · ');
}

function componentTechLine(
  comp: MapComponent,
  t: TFunction<'topology'>,
): string {
  const familyLabel = comp.family
    ? codeText('subtype', comp.family)
    : t(`kind.${comp.kind}`);
  const parts = [familyLabel];
  if (comp.instances > 1) parts.push(`×${comp.instances}`);
  if (comp.topology && comp.topology !== 'single') {
    parts.push(t(`map.topology.${comp.topology}`, { defaultValue: comp.topology }));
  }
  return parts.join(' · ');
}

// Radix registers closed options too. Populate the full list on first focus for
// keyboard typeahead, or on open for pointer users. Keep it mounted thereafter.
const SystemPicker = memo(function SystemPicker({ systems, value, onChange }: {
  systems: MapSystem[]; value: string; onChange: (value: string) => void;
}) {
  const { t } = useTranslation('topology');
  const [ready, setReady] = useState(false);
  const options = ready ? systems : systems.filter(sys => sys.id === value);
  return (
    <Select value={value} onValueChange={onChange} onOpenChange={open => { if (open) setReady(true); }}>
      <SelectTrigger onFocus={() => setReady(true)} aria-label={t('filter.application')} className="w-auto! max-w-[220px] border-line bg-panel">
        <span className="flex min-w-0 items-center gap-1.5">
          <span className="shrink-0 text-dim">{t('map.systemLabel')}</span>
          <span className="truncate"><SelectValue /></span>
        </span>
      </SelectTrigger>
      <SelectContent>
        <SelectItem value="all">{t('filter.all')}</SelectItem>
        {options.map(sys => (
          <SelectItem key={sys.id} value={sys.id}>{sys.name}</SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
});

const COMPONENT_PAGE_SIZE = 20;

function ComponentList({ items, label, detail, onSelect, scroll }: {
  items: MapComponent[];
  label: string;
  detail: (comp: MapComponent) => string | undefined;
  onSelect: (comp: MapComponent) => void;
  scroll?: boolean;
}) {
  const { t } = useTranslation('ui');
  const [requested, setRequested] = useState(1);
  const pages = Math.ceil(items.length / COMPONENT_PAGE_SIZE);
  const page = Math.min(requested, pages);
  const first = useRef<HTMLButtonElement>(null);
  const focusFirst = useRef(false);
  useLayoutEffect(() => {
    if (focusFirst.current) {
      focusFirst.current = false;
      first.current?.focus();
    }
  }, [page]);
  return (
    <>
      <ul className={scroll ? 'm-0 flex max-h-60 list-none flex-col gap-1 overflow-y-auto p-0' : 'm-0 flex list-none flex-col gap-0.5 p-0'}>
        {items.slice((page - 1) * COMPONENT_PAGE_SIZE, page * COMPONENT_PAGE_SIZE).map((comp, i) => (
          <li key={comp.key}>
            <button
              ref={i === 0 ? first : undefined}
              type="button"
              title={comp.fullName ?? comp.name}
              onClick={() => onSelect(comp)}
              className="motion-fast flex w-full items-center justify-between gap-2 rounded-md px-2 py-1 text-left text-xs transition-colors hover:bg-panel-2"
            >
              <span className="min-w-0 flex-1 truncate text-fg">{comp.name}</span>
              <span className="max-w-1/2 truncate text-[11px] text-dim">{detail(comp)}</span>
            </button>
          </li>
        ))}
      </ul>
      {pages > 1 && (
        <Pagination
          aria-label={label}
          page={page}
          pageCount={pages}
          previousLabel={t('pagination.previous')}
          nextLabel={t('pagination.next')}
          onPageChange={next => {
            focusFirst.current = true;
            setRequested(next);
          }}
        />
      )}
    </>
  );
}

const CoverageList = memo(function CoverageList({ components, onSelect }: { components: MapComponent[]; onSelect: (key: string) => void }) {
  const { t } = useTranslation('topology');
  const unknownComps = useMemo(() => components.filter(c => c.status === 'unknown').sort((a, b) => compare(a.name, b.name)), [components]);
  return unknownComps.length === 0 ? (
    <p className="text-xs text-muted">{t('map.coverageAllKnown')}</p>
  ) : (
    <ComponentList
      scroll
      items={unknownComps}
      label={t('map.coverageTitle')}
      onSelect={comp => onSelect(comp.key)}
      detail={comp => comp.reason ? reasonText(comp.reason) : t('map.coverageUnknown')}
    />
  );
});

// Rank before limiting so an exact hit cannot disappear behind partial matches.
export function matchFlowComponents(
  components: MapComponent[], query: string, visible: { has: (key: string) => boolean },
  hosts: ReadonlyMap<number, { name: string }>,
) {
  const term = query.trim().toLowerCase();
  if (!term) return [];
  const hits: { component: MapComponent; rank: number; host: string | undefined; onMap: boolean }[] = [];
  for (const component of components) {
    const name = component.name.toLowerCase();
    const fullName = component.fullName?.toLowerCase();
    let host: string | undefined;
    for (const id of component.host_ids) {
      const name = hosts.get(id)?.name;
      if (name?.toLowerCase().includes(term)) {
        host = name;
        break;
      }
    }
    const rank = name === term || fullName === term ? 0 : name.startsWith(term) || fullName?.startsWith(term) ? 1
      : name.includes(term) || fullName?.includes(term) ? 2
      : component.family.toLowerCase().includes(term) || component.abbr.toLowerCase().includes(term) ? 3 : host ? 4 : -1;
    if (rank < 0) continue;
    const onMap = visible.has(component.key);
    // Keep only the best eight, preserving source order within each priority.
    let index = hits.length;
    while (index > 0) {
      const previous = hits[index - 1];
      if (previous.rank < rank || (previous.rank === rank && (previous.onMap || !onMap))) break;
      index--;
    }
    if (index >= 8) continue;
    hits.splice(index, 0, { component, rank, host: host ?? hosts.get(component.host_ids[0])?.name, onMap });
    if (hits.length > 8) hits.pop();
  }
  return hits;
}

const OrphanList = memo(function OrphanList({ items, reason, onSelectNode }: {
  items: MapComponent[];
  reason: OrphanReason;
  onSelectNode: (id: number) => void;
}) {
  const { t } = useTranslation('topology');
  const sorted = useMemo(() => [...items].sort((a, b) => STATUS_RANK[b.status] - STATUS_RANK[a.status] || compare(a.name, b.name)), [items]);
  return (
    <ComponentList
      items={sorted}
      label={t(`map.orphanReason.${reason}`)}
      detail={comp => comp.family || t(`kind.${comp.kind}`)}
      onSelect={comp => {
        if (comp.node_ids.length > 0) onSelectNode(comp.node_ids[0]);
      }}
    />
  );
});

/**
 * The flow view (链路, ?view=flow, the default): one swimlane per system, a "users" start per entry,
 * shared middleware in a column on the right, hubs folded to a badge, orphans in a tray, path mode
 * on click (§5.4). Reads only the component map; instance details stay in the existing node panel.
 */
interface FlowViewProps {
  historyKey?: string;
  search?: string;
  map: MapView;
  onSelectNode: (nodeId: number | null) => void;
  selectedId?: number | null;
  incidentNodes?: readonly number[];
  autoFocus?: boolean;
  /** Edit mode: cards can be dragged and a click opens the correction panel instead of the node. */
  editing?: boolean;
  onEditComponent?: (key: string) => void;
  /** A card dropped into another system's lane. */
  onAssignSystem?: (key: string, systemName: string) => void;
}

export const FlowView = memo(function FlowView(props: FlowViewProps) {
  return (
    <ReactFlowProvider>
      <FlowViewInner {...props} />
    </ReactFlowProvider>
  );
});

// Retain only the last canvas, scoped to its history entry. A new deep link starts fresh.
let lastCanvas: {
  key: string; signature: string; viewport: Viewport; width: number; height: number;
  selectedSystem: string; enabledKinds: Set<ComponentKind>; showWeak: boolean; showDeployDots: boolean;
  collapsedSystems: Set<string>; focusKey: string | null; forkChoices: Map<string, string>;
} | undefined;

function FlowViewInner({ map, onSelectNode, selectedId = null, incidentNodes, autoFocus = true, editing = false, onEditComponent, onAssignSystem, historyKey, search }: FlowViewProps) {
  const { t } = useTranslation('topology');
  const { seconds, interval } = useMemo(() => observationWindow(new URLSearchParams(search)), [search]);
  const flow = useReactFlow<FlowCanvasNode, FlowCanvasEdge>();
  const colorMode = useColorMode();
  const containerRef = useRef<HTMLDivElement>(null);
  const weakSwitchId = useId();
  const searchListId = useId();
  const deploySwitchId = useId();

  const [saved] = useState(() => historyKey && historyKey === lastCanvas?.key ? lastCanvas : undefined);
  const [selectedSystem, setSelectedSystem] = useState(saved?.selectedSystem ?? 'all');
  const [enabledKinds, setEnabledKinds] = useState(() => saved?.enabledKinds ?? new Set(ALL_KINDS));
  const [showWeak, setShowWeak] = useState(saved?.showWeak ?? true);
  const [showDeployDots, setShowDeployDots] = useState(saved?.showDeployDots ?? false);
  const [collapsedSystems, setCollapsedSystems] = useState(() => saved?.collapsedSystems ?? new Set<string>());
  const [focusKey, setFocusKey] = useState<string | null>(() => {
    if (saved) return saved.focusKey;
    if (selectedId === null || incidentNodes) return null;
    const key = map.components.find(c => c.node_ids.includes(selectedId))?.key;
    return key && map.links.some(l => l.from === key || l.to === key) ? key : null;
  });
  const [forkChoices, setForkChoices] = useState(() => saved?.forkChoices ?? new Map<string, string>());
  const [dismissedAutoIncident, setDismissedAutoIncident] = useState(Boolean(saved || (selectedId !== null && !incidentNodes)));
  const [hovered, setHovered] = useState<
    | { kind: 'node'; key: string; x: number; y: number }
    | { kind: 'edge'; edgeId: string; x: number; y: number }
    | null
  >(null);
  const [trayOpen, setTrayOpen] = useState(false);
  const [searchQuery, setSearchQuery] = useState('');
  const [searchFocused, setSearchFocused] = useState(false);
  const [searchActiveIdx, setSearchActiveIdx] = useState(0);
  // React Flow already observes the canvas and publishes the dimensions it uses for culling.
  const width = useStore(state => state.width);
  const height = useStore(state => state.height);
  const viewportSize = useMemo(() => ({ width, height }), [width, height]);
  const flowReady = flow.viewportInitialized;
  const [moving, setMoving] = useState(false);

  // Reset system filter if selected system disappears.
  useEffect(() => {
    if (selectedSystem !== 'all' && !map.systems.some(s => s.id === selectedSystem)) {
      setSelectedSystem('all');
    }
  }, [map.systems, selectedSystem]);

  const rawCompByKey = useMemo(() => new Map(map.components.map(c => [c.key, c])), [map.components]);
  const hostById = useMemo(() => new Map(map.hosts.map(h => [h.id, h])), [map.hosts]);

  // 1. Project map data into visible components, links, hubs, shared middleware, and orphans.
  const projection = useMemo(
    () => projectFlowMap(map, { selectedSystem, enabledKinds, showWeak }, rawCompByKey),
    [map.systems, map.components, map.links, map.orphans, selectedSystem, enabledKinds, showWeak, rawCompByKey],
  );

  // Collapse affects layout, not projection. Keep the projected graph stable across folds and metric polls.
  const structSig = useMemo(() => {
    const compSig = projection.connectedComps
      .map(c => `${c.key}:${c.name}:${c.role}:${c.depth}:${c.system_ids.join(',')}`)
      .sort(compare)
      .join('|');
    const linkSig = projection.visibleLinks
      .map(l => `${l.from}>${l.to}:${l.mode}:${l.evidence}`)
      .sort(compare)
      .join('|');
    const sysSig = [...projection.systems].map(s => s.id).sort(compare).join(',');
    return `${sysSig}##${compSig}##${linkSig}`;
  }, [projection]);

  const stableStructure = useStableBy(projection, structSig);
  // Let initial fitting and auto-folding settle before mounting a minimap node
  // for every card in what may be a much larger, temporary expanded graph.
  const needsMiniMap = stableStructure.connectedComps.length > 36;
  const miniMapReady = useDeferredValue(flowReady && needsMiniMap);

  // Track newly arrived component keys across structural updates.
  const prevKeysRef = useRef<Set<string> | null>(null);
  const newKeys = useMemo(() => {
    const cur = new Set(stableStructure.connectedComps.map(c => c.key));
    const prev = prevKeysRef.current;
    const added = new Set<string>();
    if (prev) {
      for (const k of cur) if (!prev.has(k)) added.add(k);
    }
    prevKeysRef.current = cur;
    return added;
  }, [stableStructure]);

  // Persistent order memory per scope (system filter + collapsed set).
  const scopeKey = `${selectedSystem}|${[...collapsedSystems].sort(compare).join(',')}`;
  const orderMemoryRef = useRef(new Map<string, Map<number, string[]>>());

  // The arrangement saved for this system filter, if the user made one.
  const layoutScope = flowLayoutScope(selectedSystem);
  const savedLayout = useTopologyLayout(layoutScope);
  const saveLayout = useSaveLayout(layoutScope);
  const resetLayout = useResetLayout(layoutScope);
  // An empty saved layout is equivalent to the default arrangement already on screen.
  const positions = savedLayout.data && Object.keys(savedLayout.data).length ? savedLayout.data : undefined;
  const hints = useMemo(() => layoutHints(positions), [positions]);

  // 2. Compute stable layered geometry from `stableStructure`.
  const layoutPlan = useMemo(() => {
    const plan = buildFlowLayout(stableStructure, {
      collapsedSystems,
      // A new fold keeps the order of surviving lanes, just like its width calculation.
      orderMemory: hints.memory.size > 0 ? hints.memory : orderMemoryRef.current.get(scopeKey) ?? orderMemoryRef.current.get(`${selectedSystem}|`),
      rankHints: hints.ranks,
    });
    orderMemoryRef.current.set(scopeKey, plan.result.order);
    return plan;
  }, [stableStructure, collapsedSystems, scopeKey, hints, selectedSystem]);

  // Dragging in edit mode: the card follows the pointer; on release it takes a column and a place.
  const [drag, setDrag] = useState<{ id: string; x: number; y: number } | null>(null);
  const dropCard = (key: string, position: { x: number; y: number }) => {
    setDrag(null);
    const box = layoutPlan.result.nodes.get(key);
    if (!box) return;
    const center = { x: position.x + box.w / 2, y: position.y + box.h / 2 };
    const comp = rawCompByKey.get(key);
    const lane = laneAt(layoutPlan.result.groups, center);
    const meta = lane ? layoutPlan.laneGroupMeta.get(lane) : undefined;
    if (meta && comp && !meta.members.some(m => m.key === key) && onAssignSystem) {
      onAssignSystem(key, meta.sys.name);
      return;
    }
    const movableKeys = new Set(stableStructure.connectedComps.map(c => c.key));
    const movable = (k: string) => movableKeys.has(k);
    const order = new Map<number, string[]>();
    for (const [rank, keys] of layoutPlan.result.order) order.set(rank, keys.filter(movable));
    const next = dropIntoOrder(order, layoutPlan.result.nodes, key, center);
    saveLayout.mutate(positionsFromOrder(next, movable));
  };

  // Trigger smooth relayout transition when geometry changes after first mount.
  const prevLayoutRef = useRef(layoutPlan.result);
  useEffect(() => {
    if (prevLayoutRef.current === layoutPlan.result) return;
    prevLayoutRef.current = layoutPlan.result;
    const ms = motionMs('slow');
    if (ms === 0) return;
    setMoving(true);
    const timer = window.setTimeout(() => setMoving(false), ms + 30);
    return () => window.clearTimeout(timer);
  }, [layoutPlan.result]);

  // Active incident auto-entry into Path Mode (§5.4).
  const homeIncidents = useHomeIncidents(autoFocus && !incidentNodes && !dismissedAutoIncident && focusKey === null);
  useEffect(() => {
    if (focusKey !== null || dismissedAutoIncident) return;
    if (incidentNodes) {
      const target = pickIncidentFocus(map.components, incidentNodes);
      if (target) setFocusKey(target);
      return;
    }
    if (!autoFocus) return;
    const activeAlerts = homeIncidents.data?.active_alerts ?? [];
    const activeItems = homeIncidents.data?.items ?? [];
    const firing = [
      ...activeAlerts.filter(a => a.status === 'firing' || a.status === 'acknowledged'),
      ...activeItems.filter(a => a.status === 'firing' || a.status === 'acknowledged'),
    ];
    const hasActiveIncident = firing.length > 0 || (homeIncidents.data?.firing_alerts ?? 0) > 0;
    const targetKey = pickDefaultIncidentFocus(projection.connectedComps, firing, hasActiveIncident);
    if (targetKey) {
      setFocusKey(targetKey);
    }
  }, [homeIncidents.data, projection.connectedComps, focusKey, dismissedAutoIncident, autoFocus, incidentNodes, map.components]);

  // Keep focusKey valid if filters remove it.
  useEffect(() => {
    if (focusKey && !rawCompByKey.has(focusKey)) {
      setFocusKey(null);
      setForkChoices(new Map());
    }
  }, [focusKey, rawCompByKey]);

  // Path mode selection & breadcrumbs.
  const pathSelection = useMemo(() => {
    if (!focusKey) return null;
    return selectPath(projection.linkIndex, focusKey);
  }, [focusKey, projection.linkIndex]);

  const activeEntry = useMemo(() => {
    if (!focusKey || !pathSelection) return null;
    const focusComp = rawCompByKey.get(focusKey);
    if (focusComp?.role === 'entry') return focusKey;
    const scope = new Set<string>([
      focusKey,
      ...pathSelection.upstream,
      ...pathSelection.downstream,
    ]);
    const preferred = new Set(
      projection.systems
        .map(s => projection.primaryEntryBySys.get(s.id))
        .filter((v): v is string => Boolean(v)),
    );
    const upstreamEntries = [...pathSelection.upstream].filter(k => {
      const c = rawCompByKey.get(k);
      return c?.role === 'entry' || projection.sysEntrySet.has(k);
    });
    if (upstreamEntries.length > 0) {
      return pickPrimaryEntry(projection.linkIndex, upstreamEntries, scope, preferred) ?? upstreamEntries[0];
    }
    // Fall back to any upstream root with 0 incoming links.
    const hasIncoming = new Set(projection.visibleLinks.map(l => l.to));
    const roots = [...pathSelection.upstream].filter(k => !hasIncoming.has(k));
    return pickPrimaryEntry(projection.linkIndex, roots, scope, preferred) ?? focusKey;
  }, [focusKey, pathSelection, rawCompByKey, projection]);

  const crumbs = useMemo(() => {
    if (!focusKey || !activeEntry) return [];
    return pathCrumbs(projection.linkIndex, activeEntry, focusKey, forkChoices);
  }, [focusKey, activeEntry, projection.linkIndex, forkChoices]);

  // The summary always includes abnormal links, even if all components look healthy.
  const healthSummary = useMemo(
    () => summarizeMapHealth(map.components, map.links, map.coverage),
    [map.components, map.links, map.coverage],
  );
  const summaryFocusKey = healthSummary.primaryCompKey
    ?? (healthSummary.primaryLink
      ? (rawCompByKey.has(healthSummary.primaryLink.to) ? healthSummary.primaryLink.to : healthSummary.primaryLink.from)
      : null);
  const summaryFocusName = healthSummary.primaryCompName
    ?? (healthSummary.primaryLink
      ? `${rawCompByKey.get(healthSummary.primaryLink.from)?.name ?? healthSummary.primaryLink.from} → ${rawCompByKey.get(healthSummary.primaryLink.to)?.name ?? healthSummary.primaryLink.to}`
      : null);

  const totalOrphans = useMemo(
    () => [...projection.trayGroups.values()].reduce((sum, list) => sum + list.length, 0),
    [projection.trayGroups],
  );
  const hasPathBar = Boolean(focusKey && crumbs.length > 0);
  const compactTray = viewportSize.width < 1024;
  // Budget a label, per-hop metrics and separator per hop. Stack metrics under
  // their destination before falling back to horizontal scrolling on long paths.
  const stackPathMetrics = viewportSize.width < 170 + crumbs.length * 206;
  const fitPadding = useMemo(
    () => ({
      x: viewportSize.width < 640 ? 12 : 20,
      top: hasPathBar ? (stackPathMetrics ? 114 : 96) : 22,
      bottom: totalOrphans > 0 && viewportSize.width < 640 ? 100 : 56,
    }),
    [hasPathBar, stackPathMetrics, totalOrphans, viewportSize.width],
  );

  const fitScope = useMemo(() => `${selectedSystem}|${map.systems.map(s => s.id).sort(compare).join(',')}`, [selectedSystem, map.systems]);
  const autoFittedScopeRef = useRef<string | null>(null);
  const autoCollapsedScopeRef = useRef<string | null>(null);
  const manualCollapseScopeRef = useRef<string | null>(null);
  const userInteractedRef = useRef(false);
  const lastFitRef = useRef<{ width: number; height: number; hasPathBar: boolean } | null>(null);

  useLayoutEffect(() => {
    if (!historyKey || !flowReady || !viewportSize.width || !viewportSize.height) return;
    return () => {
      lastCanvas = {
        key: historyKey, signature: structSig, viewport: flow.getViewport(), ...viewportSize,
        selectedSystem, enabledKinds, showWeak, showDeployDots, collapsedSystems, focusKey, forkChoices,
      };
    };
  }, [historyKey, flowReady, flow, viewportSize, structSig, selectedSystem, enabledKinds, showWeak, showDeployDots, collapsedSystems, focusKey, forkChoices]);

  useEffect(() => {
    userInteractedRef.current = false;
  }, [fitScope]);

  const initialFocusBounds = useMemo(() => {
    if (pathSelection) {
      const pathKeys = [pathSelection.focus, ...pathSelection.upstream, ...pathSelection.downstream];
      const fullPathBounds = computeTargetBounds(pathKeys, layoutPlan.result.nodes);
      const availW = Math.max(120, (viewportSize.width || 1200) - fitPadding.x * 2);
      if (fullPathBounds && fullPathBounds.width * MIN_FIT_ZOOM <= availW) {
        return fullPathBounds;
      }
      return computeTargetBounds([pathSelection.focus], layoutPlan.result.nodes) ?? fullPathBounds;
    }
    if ((healthSummary.tone === 'bad' || healthSummary.tone === 'warn') && summaryFocusKey) {
      return computeTargetBounds([summaryFocusKey], layoutPlan.result.nodes);
    }
    return null;
  }, [pathSelection, layoutPlan.result.nodes, viewportSize.width, fitPadding.x, healthSummary.tone, summaryFocusKey]);

  useEffect(() => {
    if (!flowReady || viewportSize.width <= 0 || viewportSize.height <= 0 || layoutPlan.bounds.width <= 0) {
      return;
    }
    // Fit the final geometry directly. A fold needs a new layout before it can be framed.
    const restore = saved?.signature === structSig && saved.width === viewportSize.width && saved.height === viewportSize.height;
    if (selectedSystem === 'all' && autoCollapsedScopeRef.current !== fitScope) {
      autoCollapsedScopeRef.current = fitScope;
      if (!(restore && saved.collapsedSystems === collapsedSystems) && manualCollapseScopeRef.current !== fitScope) {
        const initial = collapsedSystems.size === 0 && hints.ranks.size === 0 ? layoutPlan : undefined;
        const autoSet = pickAutoCollapsedSystems(stableStructure, viewportSize, fitPadding, focusKey, MIN_FIT_ZOOM, initial);
        if (autoSet.size > 0) {
          setCollapsedSystems(autoSet);
          return;
        }
      }
    }
    const alreadyFittedScope = autoFittedScopeRef.current === fitScope;
    // Keep a deliberate pan or zoom. Until then, reframe on rotation and panel resize.
    const last = lastFitRef.current;
    const unchanged = last?.width === viewportSize.width && last.height === viewportSize.height && last.hasPathBar === hasPathBar;
    if (alreadyFittedScope && (userInteractedRef.current || unchanged)) return;

    if (!last && restore) {
      void flow.setViewport(saved.viewport);
    } else {
      // A clipped shared column can push the entry lanes below the fold. Fit the lanes first on phones.
      const { bounds, sharedFrame, result } = layoutPlan;
      const lanesOnly = viewportSize.width < 640 && !initialFocusBounds && sharedFrame &&
        bounds.width * PHONE_FIT_ZOOM > viewportSize.width - fitPadding.x * 2;
      const frame = lanesOnly ? computeTargetBounds(result.groups.keys(), result.groups) ?? bounds : bounds;
      if (!fitFlowViewport(
        flow, viewportSize, frame, fitPadding,
        alreadyFittedScope ? motionMs('base') : 0, initialFocusBounds,
      )) return;
    }
    autoFittedScopeRef.current = fitScope;
    lastFitRef.current = { ...viewportSize, hasPathBar };
  }, [flowReady, viewportSize, layoutPlan, fitScope, fitPadding, hasPathBar, initialFocusBounds, flow, saved, structSig,
    selectedSystem, stableStructure, focusKey, collapsedSystems, hints]);

  const hasPathEntry = useMemo(() => {
    if (activeEntry === null || crumbs[0]?.key !== activeEntry) return false;
    if (rawCompByKey.get(activeEntry)?.role === 'entry' || projection.sysEntrySet.has(activeEntry)) return true;
    // An inferred root can be the start of a partial path if filtering hid its incoming link.
    return crumbs.length > 1 && !map.links.some(l => l.to === activeEntry && l.from !== activeEntry);
  }, [activeEntry, crumbs, rawCompByKey, projection.sysEntrySet, map.links]);

  // Build React Flow nodes using latest live `map` status/metrics without changing positions.
  const baseNodes = useMemo<FlowCanvasNode[]>(() => {
    const out: FlowCanvasNode[] = [];

    for (const [groupKey, meta] of layoutPlan.laneGroupMeta) {
      const box = layoutPlan.result.groups.get(groupKey);
      if (!box) continue;
      let abnormalCount = 0;
      let worstStatus: MapStatus = 'unknown';
      for (const m of meta.members) {
        const live = rawCompByKey.get(m.key) ?? m;
        if (live.status === 'bad' || live.status === 'warn') abnormalCount += 1;
        if (STATUS_RANK[live.status] > STATUS_RANK[worstStatus]) worstStatus = live.status;
      }
      const primaryEntryKey = projection.primaryEntryBySys.get(meta.sys.id) ?? meta.sys.entry_ids[0];
      const entryName = primaryEntryKey ? (rawCompByKey.get(primaryEntryKey)?.name ?? '') : '';
      const rps = projection.entryTrafficBySys.get(meta.sys.id) ?? 0;
      out.push({
        id: groupKey,
        type: 'lane',
        handles: [],
        position: { x: box.x, y: box.y },
        width: box.w,
        height: box.h,
        zIndex: -2,
        selectable: false,
        focusable: false,
        data: {
          system: meta.sys,
          entryName,
          componentCount: meta.members.length,
          abnormalCount,
          worstStatus,
          collapsed: collapsedSystems.has(meta.sys.id),
          rpsText: rps > 0 ? formatCompactRps(rps) : undefined,
        },
      });
    }

    if (layoutPlan.sharedFrame) {
      out.push({
        id: 'shared-frame',
        type: 'sharedFrame',
        handles: [],
        position: { x: layoutPlan.sharedFrame.x, y: layoutPlan.sharedFrame.y },
        width: layoutPlan.sharedFrame.w,
        height: layoutPlan.sharedFrame.h,
        zIndex: -2,
        selectable: false,
        focusable: false,
        data: { count: layoutPlan.sharedCount },
      });
    }

    for (const div of layoutPlan.hubDividers) {
      out.push({
        id: div.id,
        type: 'hubDivider',
        handles: [],
        position: { x: div.x, y: div.y },
        width: 96,
        height: div.h,
        zIndex: -1,
        selectable: false,
        focusable: false,
        data: { label: t('map.publicDeps') },
      });
    }

    for (const u of layoutPlan.userNodes) {
      const box = layoutPlan.result.nodes.get(u.id);
      if (!box) continue;
      out.push({
        id: u.id,
        type: 'user',
        position: { x: box.x, y: box.y },
        width: box.w,
        height: box.h,
        handles: cardHandles(box.w, box.h),
        zIndex: 4,
        selectable: false,
        focusable: false,
        data: {
          entryKey: u.entryKey,
          selected: false,
          onPath: false,
        },
      });
    }

    for (const col of layoutPlan.collapsedNodes) {
      const box = layoutPlan.result.nodes.get(col.id);
      if (!box) continue;
      const meta = layoutPlan.laneGroupMeta.get(col.groupKey);
      const members = meta?.members ?? [];
      let badOrWarn = 0;
      let worst: MapStatus = 'unknown';
      for (const m of members) {
        const live = rawCompByKey.get(m.key) ?? m;
        if (live.status === 'bad' || live.status === 'warn') badOrWarn += 1;
        if (STATUS_RANK[live.status] > STATUS_RANK[worst]) worst = live.status;
      }
      const proxyComp: MapComponent = {
        key: col.id,
        name: col.sys.name,
        kind: 'service',
        family: '',
        abbr: '',
        tier: 'app',
        role: '',
        system_ids: [col.sys.id],
        depth: 0,
        instances: members.length,
        topology: 'single',
        host_ids: [],
        node_ids: [],
        status: worst,
      };
      out.push({
        id: col.id,
        type: 'component',
        position: { x: box.x, y: box.y },
        width: box.w,
        height: box.h,
        handles: cardHandles(box.w, box.h),
        zIndex: 5,
        selectable: false,
        focusable: false,
        data: {
          component: proxyComp,
          width: box.w,
          techLine: badOrWarn > 0
            ? `${t('map.laneServices', { count: members.length })} · ${t('map.laneAbnormal', { count: badOrWarn })}`
            : t('map.laneServices', { count: members.length }),
          selected: false,
          onPath: false,
          isNew: false,
          hubInCount: 0,
          hubTone: 'ok',
          showDeployDots: false,
          hosts: [],
        },
      });
    }

    // Aggregate incoming/outgoing traffic metrics per component from live links.
    const compTraffic = new Map<string, Pick<MapLink, 'rps' | 'p95_ms'>>();
    for (const l of projection.visibleLinks) {
      if (l.rps !== undefined) {
        const prev = compTraffic.get(l.to) ?? {};
        compTraffic.set(l.to, { rps: (prev.rps ?? 0) + l.rps, p95_ms: prev.p95_ms ?? l.p95_ms });
        if (rawCompByKey.get(l.from)?.role === 'entry') {
          const prevEntry = compTraffic.get(l.from) ?? {};
          compTraffic.set(l.from, { rps: (prevEntry.rps ?? 0) + l.rps, p95_ms: prevEntry.p95_ms ?? l.p95_ms });
        }
      }
    }

    const hubStatus = new Map(projection.visibleLinks.map(link => [`${link.from}>${link.to}`, link.status]));
    for (const comp of stableStructure.connectedComps) {
      if (layoutPlan.collapsedMemberToNode.has(comp.key)) continue;
      const box = layoutPlan.result.nodes.get(comp.key);
      if (!box) continue;
      const live = rawCompByKey.get(comp.key) ?? comp;
      const hubLinks = layoutPlan.foldedHubLinks.get(comp.key) ?? [];
      let hubTone: 'ok' | 'warn' | 'bad' = 'ok';
      for (const hl of hubLinks) {
        const ls = hubStatus.get(`${hl.from}>${hl.to}`) ?? hl.status;
        if (ls === 'bad') { hubTone = 'bad'; break; }
        if (ls === 'warn') hubTone = 'warn';
      }

      out.push({
        id: comp.key,
        type: 'component',
        position: { x: box.x, y: box.y },
        width: box.w,
        height: box.h,
        handles: cardHandles(box.w, box.h),
        zIndex: 5,
        selectable: false,
        focusable: false,
        data: {
          component: live,
          width: box.w,
          traffic: compTraffic.get(comp.key),
          selected: false,
          onPath: false,
          isNew: newKeys.has(comp.key),
          hubInCount: hubLinks.length,
          hubTone,
          showDeployDots: showDeployDots,
          hosts: map.hosts,
        },
      });
    }

    return out;
  }, [
    layoutPlan,
    rawCompByKey,
    projection.entryTrafficBySys,
    projection.primaryEntryBySys,
    projection.visibleLinks,
    collapsedSystems,
    t,
    stableStructure.connectedComps,
    newKeys,
    showDeployDots,
    map.hosts,
  ]);

  // Selection changes only the cards on the path. Keep the other identities and computed labels.
  const flowNodes = useMemo<FlowCanvasNode[]>(() => {
    if (!pathSelection) return baseNodes;
    const { focus, upstream, downstream } = pathSelection;
    return baseNodes.map(node => {
      if (node.type === 'user') {
        const selected = node.data.entryKey === focus;
        if (!selected && !upstream.has(node.data.entryKey)) return node;
        return { ...node, data: { ...node.data, selected, onPath: true } };
      }
      if (node.type !== 'component') return node;
      const selected = node.id === focus;
      const onPath = upstream.has(node.id) || downstream.has(node.id);
      return selected || onPath ? { ...node, data: { ...node.data, selected, onPath } } : node;
    });
  }, [baseNodes, pathSelection]);

  // Build React Flow edges (folded hub edges appear only on hover or when in active path mode).
  const { baseEdges, linkByEdgeId, reveals } = useMemo(() => {
    const reveals = new Map<string, FlowCanvasEdge[]>();
    const edges: FlowCanvasEdge[] = [];
    const byId = new Map<string, MapLink>();

    // Synthetic user -> entry edges.
    for (const u of layoutPlan.userNodes) {
      const route = layoutPlan.result.routes.get(`${u.id}>${u.entryKey}`);
      if (!route) continue;
      const onPath = Boolean(pathSelection && (u.entryKey === focusKey || pathSelection.upstream.has(u.entryKey)));
      const entryComp = rawCompByKey.get(u.entryKey);
      const status: MapStatus = entryComp?.status ?? 'unknown';
      const edgeId = `${u.id}>${u.entryKey}`;
      edges.push({
        id: edgeId,
        source: u.id,
        target: u.entryKey,
        type: 'flow',
        zIndex: onPath ? 3 : 1,
        className: `flow-edge ${onPath ? 'flow-edge-active' : ''}`,
        data: {
          points: route.points,
          style: 'sync',
          tone: 'normal',
          strokeWidth: 1.5,
          status,
          onPath,
        },
      });
    }

    // Aggregate links (handling collapsed lanes).
    const aggMap = new Map<string, { from: string; to: string; items: MapLink[]; isHub: boolean }>();
    for (const link of projection.visibleLinks) {
      const fromKey = layoutPlan.collapsedMemberToNode.get(link.from) ?? link.from;
      const toKey = layoutPlan.collapsedMemberToNode.get(link.to) ?? link.to;
      if (fromKey === toKey) continue;
      const isHub = stableStructure.hubKeys.has(link.to) && !layoutPlan.collapsedMemberToNode.has(link.to);
      const id = `${fromKey}>${toKey}`;
      const existing = aggMap.get(id);
      if (existing) existing.items.push(link);
      else aggMap.set(id, { from: fromKey, to: toKey, items: [link], isHub });
    }

    for (const [id, agg] of aggMap) {
      const route = layoutPlan.result.routes.get(id);
      if (!route) continue;
      const livePrimary = agg.items[0];

      const onPath = agg.items.some(item => pathSelection?.links.has(`${item.from}>${item.to}`));
      let totalRps: number | undefined;
      let worstStatus: MapStatus = 'unknown';
      let maxErr: number | undefined;
      for (const live of agg.items) {
        if (live.rps !== undefined) totalRps = (totalRps ?? 0) + live.rps;
        if (live.err_rate !== undefined && (maxErr === undefined || live.err_rate > maxErr)) {
          maxErr = live.err_rate;
        }
        if (STATUS_RANK[live.status] > STATUS_RANK[worstStatus]) worstStatus = live.status;
      }

      const style = flowEdgeStyle(livePrimary);
      const { width: strokeWidth, tone: edgeTone } = edgeWidthByTraffic(totalRps, style === 'tcp');
      const toneCls = edgeTone === 'strong' ? 'flow-edge-strong' : edgeTone === 'weak' ? 'flow-edge-weak' : '';
      const statusCls = worstStatus === 'bad' ? 'flow-edge-bad' : worstStatus === 'warn' ? 'flow-edge-warn' : '';
      const activeCls = onPath ? 'flow-edge-active' : '';
      const errorLabel = (worstStatus === 'bad' || worstStatus === 'warn') && maxErr !== undefined && maxErr >= 0.005
        ? formatPercent(maxErr)
        : undefined;
      const metricLabel = onPath && agg.items.length === 1 ? linkMetricsText({ rps: totalRps, p95_ms: livePrimary.p95_ms }) : '';
      const stubGeom = layoutPlan.result.stubs.get(id);
      const revealFull = !stubGeom || onPath || focusKey === agg.from || focusKey === agg.to;
      const stubData = !revealFull && stubGeom
        ? {
            points: stubGeom.points,
            labelAnchor: stubGeom.labelAnchor,
            targetLabel: rawCompByKey.get(agg.to)?.name ?? agg.to,
          }
        : undefined;

      byId.set(id, { ...livePrimary, rps: totalRps, err_rate: maxErr, status: worstStatus });
      const edge: FlowCanvasEdge = {
        id,
        source: agg.from,
        target: agg.to,
        type: 'flow',
        zIndex: onPath ? 3 : worstStatus === 'bad' || worstStatus === 'warn' ? 2 : style === 'sync' || style === 'manual' ? 1 : 0,
        className: `flow-edge flow-edge-${style} ${toneCls} ${statusCls} ${activeCls}`,
        data: {
          points: route.points,
          style,
          tone: edgeTone,
          strokeWidth,
          status: worstStatus,
          onPath,
          label: metricLabel || undefined,
          errorLabel,
          aggregateCount: agg.items.length > 1 ? agg.items.length : undefined,
        },
      };
      if ((agg.isHub && !onPath) || stubData) {
        for (const key of [agg.from, agg.to]) {
          const list = reveals.get(key);
          if (list) list.push(edge);
          else reveals.set(key, [edge]);
        }
        if (agg.isHub && !onPath) continue;
      }
      edges.push(stubData ? { ...edge, zIndex: 2, data: { ...edge.data!, stub: stubData } } : edge);
    }

    return { baseEdges: edges, linkByEdgeId: byId, reveals };
  }, [projection.visibleLinks, layoutPlan, pathSelection, focusKey, rawCompByKey, stableStructure.hubKeys]);

  // Only replace short stubs and add folded links touching the hovered card.
  const revealed = hovered?.kind === 'node' ? reveals.get(hovered.key) : undefined;
  const flowEdges = useMemo(() => {
    if (!revealed) return baseEdges;
    const full = new Map(revealed.map(edge => [edge.id, edge]));
    const edges = baseEdges.map(edge => {
      const replacement = full.get(edge.id);
      if (!replacement) return edge;
      full.delete(edge.id);
      return replacement;
    });
    return edges.concat([...full.values()]);
  }, [baseEdges, revealed]);

  // Highlight stylesheet: hover (direct neighbours) or Path Mode (upstream + downstream), dimming rest to 0.25.
  const highlightCss = useMemo(() => {
    const scope = '.picus-flow';
    if (hovered?.kind === 'node') {
      const litNodes = new Set<string>([hovered.key]);
      const litEdges = new Set<string>();
      for (const edge of flowEdges) {
        if (edge.source === hovered.key || edge.target === hovered.key) {
          litEdges.add(edge.id);
          litNodes.add(edge.source);
          litNodes.add(edge.target);
        }
      }
      // Keep the lane frame of any lit node un-dimmed.
      for (const u of layoutPlan.userNodes) {
        if (litNodes.has(u.id)) litNodes.add(u.groupKey);
      }
      for (const [gk, meta] of layoutPlan.laneGroupMeta) {
        if (meta.members.some(m => litNodes.has(m.key))) litNodes.add(gk);
      }
      return (
        `${scope} .react-flow__node{--flow-dim:.25}` +
        `${scope} .react-flow__edge{opacity:.25}` +
        `${scope} .react-flow__node:is(${byIds(litNodes)}){--flow-dim:1}` +
        (litEdges.size > 0 ? `${scope} .react-flow__edge:is(${byIds(litEdges)}){opacity:1}` : '')
      );
    }
    if (hovered?.kind === 'edge') {
      const edge = flowEdges.find(e => e.id === hovered.edgeId);
      if (!edge) return '';
      const litNodes = new Set([edge.source, edge.target]);
      return (
        `${scope} .react-flow__node{--flow-dim:.25}` +
        `${scope} .react-flow__edge{opacity:.25}` +
        `${scope} .react-flow__node:is(${byIds(litNodes)}){--flow-dim:1}` +
        `${scope} .react-flow__edge:is(${byIds([edge.id])}){opacity:1}`
      );
    }
    if (pathSelection) {
      const litNodes = new Set<string>([
        pathSelection.focus,
        ...pathSelection.upstream,
        ...pathSelection.downstream,
      ]);
      for (const u of layoutPlan.userNodes) {
        if (u.entryKey === pathSelection.focus || pathSelection.upstream.has(u.entryKey)) {
          litNodes.add(u.id);
        }
      }
      for (const [gk, meta] of layoutPlan.laneGroupMeta) {
        if (meta.members.some(m => litNodes.has(m.key))) litNodes.add(gk);
      }
      const litEdges = new Set<string>();
      for (const edge of flowEdges) {
        if (edge.data?.onPath) litEdges.add(edge.id);
      }
      return (
        `${scope} .react-flow__node{--flow-dim:.25}` +
        `${scope} .react-flow__edge{opacity:.25}` +
        `${scope} .react-flow__node:is(${byIds(litNodes)}){--flow-dim:1}` +
        (litEdges.size > 0 ? `${scope} .react-flow__edge:is(${byIds(litEdges)}){opacity:1}` : '')
      );
    }
    return '';
  }, [hovered, pathSelection, flowEdges, layoutPlan]);

  // Actions passed through context so component nodes remain memoized.
  const canvasNodes = useMemo(() => {
    if (!editing) return flowNodes;
    return flowNodes.map(n => {
      if (n.type !== 'component' || n.id.startsWith('collapsed:')) return { ...n, draggable: false };
      if (drag?.id === n.id) return { ...n, position: { x: drag.x, y: drag.y }, zIndex: 50, className: 'topo-dragging' };
      return n;
    });
  }, [editing, flowNodes, drag]);

  const [locatedKey, setLocatedKey] = useState<string | null>(null);
  const handleSelectKey = useCallback((key: string) => {
    if (key.startsWith('collapsed:')) {
      const sysId = key.slice('collapsed:'.length);
      manualCollapseScopeRef.current = fitScope;
      setCollapsedSystems(prev => {
        const next = new Set(prev);
        next.delete(sysId);
        return next;
      });
      return;
    }
    setFocusKey(key);
    setForkChoices(new Map());
    if (editing && onEditComponent) {
      onEditComponent(key);
      return;
    }
    const comp = rawCompByKey.get(key);
    if (comp && comp.node_ids.length > 0) {
      // Keep the clicked node in frame as the inspector takes space from the canvas.
      userInteractedRef.current = true;
      setLocatedKey(key);
      setHovered(null);
      onSelectNode(comp.node_ids[0]);
    }
  }, [rawCompByKey, onSelectNode, fitScope, editing, onEditComponent]);

  const handleToggleCollapse = useCallback((systemId: string) => {
    manualCollapseScopeRef.current = fitScope;
    setCollapsedSystems(prev => {
      const next = new Set(prev);
      if (next.has(systemId)) next.delete(systemId);
      else next.add(systemId);
      return next;
    });
  }, [fitScope]);

  const latestRef = useRef({ handleSelectKey, handleToggleCollapse });
  latestRef.current = { handleSelectKey, handleToggleCollapse };
  const actions = useMemo<FlowActions>(() => ({
    onClickComponent: key => latestRef.current.handleSelectKey(key),
    onClickUser: entryKey => latestRef.current.handleSelectKey(entryKey),
    onToggleCollapse: sysId => latestRef.current.handleToggleCollapse(sysId),
  }), []);

  // Keep the first vantage point while inspecting several matches. Recenter only
  // when the panel changes the available canvas, never after a manual pan.
  const [origin, setOrigin] = useState<{
    viewport: Viewport; focus: string | null; forks: Map<string, string>; node: number | null;
  } | null>(null);
  const searchInput = useRef<HTMLInputElement>(null);

  // Following a relation changes the selected ID outside the canvas. Clear the old
  // path even when the new node has no visible component in the current filters.
  const previousId = useRef(selectedId);
  useLayoutEffect(() => {
    if (previousId.current === selectedId) return;
    previousId.current = selectedId;
    if (selectedId === null || editing) return;
    const key = map.components.find(c => c.node_ids.includes(selectedId))?.key;
    const visible = key && layoutPlan.result.nodes.has(key) ? key : null;
    if (visible === focusKey) return;
    setDismissedAutoIncident(true);
    setFocusKey(visible);
    setForkChoices(new Map());
    setLocatedKey(visible);
  }, [selectedId, editing, focusKey, map.components, layoutPlan.result.nodes]);

  useEffect(() => {
    setOrigin(null);
    setLocatedKey(null);
  }, [structSig, editing]);

  useLayoutEffect(() => {
    if (!locatedKey || locatedKey !== focusKey || !flow.viewportInitialized) return;
    const box = layoutPlan.result.nodes.get(locatedKey);
    if (!box || !viewportSize.width || !viewportSize.height) return;
    const zoom = Math.max(flow.getZoom(), 1);
    const x = viewportSize.width / 2 - (box.x + box.w / 2) * zoom;
    const y = (viewportSize.height + fitPadding.top - fitPadding.bottom) / 2 - (box.y + box.h / 2) * zoom;
    void flow.setViewport({ x, y, zoom }, viewMotion());
  }, [locatedKey, focusKey, flow, layoutPlan.result.nodes, viewportSize, fitPadding]);

  const restoreView = () => {
    if (!origin) return;
    setLocatedKey(null);
    setFocusKey(origin.focus);
    setForkChoices(origin.forks);
    onSelectNode(origin.node);
    void flow.setViewport(origin.viewport, viewMotion());
    setOrigin(null);
    searchInput.current?.focus({ preventScroll: true });
  };

  // Keyboard navigation along the Path Bar (§5.4).
  useEffect(() => {
    if (!focusKey || crumbs.length === 0) return;
    const onKeyDown = (e: globalThis.KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.isContentEditable)) return;
      if (e.key === 'Escape') {
        setFocusKey(null);
        setForkChoices(new Map());
        setDismissedAutoIncident(true);
        return;
      }
      const step = pathBarArrowStep(e);
      if (!step) return;
      const idx = crumbs.findIndex(c => c.key === focusKey);
      if (idx < 0) return;
      const nextIdx = Math.min(crumbs.length - 1, Math.max(0, idx + step));
      if (nextIdx !== idx) {
        e.preventDefault();
        const nextKey = crumbs[nextIdx].key;
        setFocusKey(nextKey);
        const comp = rawCompByKey.get(nextKey);
        if (comp && comp.node_ids.length > 0) {
          setLocatedKey(nextKey);
          onSelectNode(comp.node_ids[0]);
        }
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [focusKey, crumbs, rawCompByKey, onSelectNode]);

  // Search box filtering over all components (including orphans).
  const trimmedSearch = searchQuery.trim().toLowerCase();
  const searchMatches = useMemo(
    () => matchFlowComponents(map.components, trimmedSearch, layoutPlan.result.nodes, hostById),
    [map.components, trimmedSearch, layoutPlan.result.nodes, hostById],
  );
  const searchOpen = searchFocused && trimmedSearch !== '';
  useLayoutEffect(() => {
    if (searchOpen) document.getElementById(`${searchListId}-${searchActiveIdx}`)?.scrollIntoView({ block: 'nearest' });
  }, [searchOpen, searchListId, searchActiveIdx]);

  const pickSearchComp = (comp: MapComponent) => {
    setSearchQuery('');
    setSearchActiveIdx(0);
    searchInput.current?.blur();
    if (layoutPlan.result.nodes.has(comp.key)) {
      if (!origin) setOrigin({ viewport: flow.getViewport(), focus: focusKey, forks: forkChoices, node: selectedId });
      userInteractedRef.current = true;
      setLocatedKey(comp.key);
      handleSelectKey(comp.key);
    } else if (comp.node_ids.length) {
      setLocatedKey(null);
      onSelectNode(comp.node_ids[0]);
    }
  };

  const onSearchKeyDown = (e: ReactKeyboardEvent<HTMLInputElement>) => {
    // Enter and the arrows belong to the input method while it is composing.
    if (e.nativeEvent.isComposing || e.key === 'Process') return;
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      setSearchActiveIdx(i => Math.min(i + 1, Math.max(0, searchMatches.length - 1)));
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      setSearchActiveIdx(i => Math.max(i - 1, 0));
    } else if (e.key === 'Enter' && searchMatches[searchActiveIdx]) {
      e.preventDefault();
      pickSearchComp(searchMatches[searchActiveIdx].component);
    } else if (e.key === 'Escape') {
      setSearchQuery('');
    }
  };

  // Hover tooltip positioning & data.
  const tooltipRef = useRef<HTMLDivElement>(null);
  const hoverNodeComp = hovered?.kind === 'node' ? rawCompByKey.get(hovered.key) : undefined;
  const hoverEdgeLink = hovered?.kind === 'edge' ? linkByEdgeId.get(hovered.edgeId) : undefined;
  const endpointName = (key: string) => {
    const comp = rawCompByKey.get(key);
    return comp?.fullName ?? comp?.name ?? key;
  };
  const where = (e: { clientX: number; clientY: number }) => {
    const rect = containerRef.current?.getBoundingClientRect();
    return { x: e.clientX - (rect?.left ?? 0), y: e.clientY - (rect?.top ?? 0) };
  };
  const tooltipPosition = ({ x, y }: { x: number; y: number }) => ({
    translate: `${Math.min(x + 14, Math.max(8, viewportSize.width - 356))}px ${y}px`,
    transform: y > viewportSize.height / 2 ? 'translateY(calc(-100% - 14px))' : 'translateY(14px)',
  });

  const displayOverrides = (ALL_KINDS.length - enabledKinds.size) + (!showWeak ? 1 : 0) + (showDeployDots ? 1 : 0);
  const activeForkCrumb = useMemo(() => {
    const atFocus = crumbs.find(c => c.key === focusKey && c.forks.length >= 2);
    return atFocus ?? crumbs.find(c => c.forks.length >= 2) ?? null;
  }, [crumbs, focusKey]);

  // Keep the active hop in view when the inspector resizes the map. Scroll only
  // the path strip, so selecting a node never shifts the canvas or the page.
  const pathStrip = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const strip = pathStrip.current;
    const current = strip?.querySelector<HTMLElement>('[aria-current="step"]');
    if (!strip || !current) return;
    const left = current.offsetLeft;
    const right = left + current.offsetWidth;
    if (left < strip.scrollLeft) strip.scrollLeft = left;
    else if (right > strip.scrollLeft + strip.clientWidth) strip.scrollLeft = right - strip.clientWidth;
  }, [focusKey, viewportSize.width, crumbs.length, forkChoices]);

  const entry = activeEntry ? rawCompByKey.get(activeEntry) : undefined;
  const entryServiceName = entry?.fullName ?? entry?.name;

  return (
    <FlowActionsContext.Provider value={actions}>
      <div className="flex h-full min-h-[420px] w-full min-w-0 flex-col overflow-hidden">
        {/* Unified Flow Toolbar (§5.1) */}
        <div className="flex flex-wrap items-center gap-2 border-b border-line bg-panel px-4 py-2.5">
          <SystemPicker systems={map.systems} value={selectedSystem} onChange={setSelectedSystem} />

          {/* Component search combobox */}
          <div className="relative w-[210px] max-sm:min-w-0 max-sm:flex-[1_1_116px]">
            <label className="motion-fast flex h-8 items-center gap-2 rounded-lg border border-line bg-panel px-2.5 transition-colors focus-within:border-accent-fg">
              <Search size={13} strokeWidth={1.8} aria-hidden className="shrink-0 text-muted" />
              <span className="sr-only">{t('map.searchPlaceholder')}</span>
              <input
                ref={searchInput}
                type="search"
                value={searchQuery}
                onChange={e => { setSearchQuery(e.target.value); setSearchActiveIdx(0); }}
                onFocus={() => setSearchFocused(true)}
                onBlur={() => setSearchFocused(false)}
                onKeyDown={onSearchKeyDown}
                role="combobox"
                aria-autocomplete="list"
                aria-expanded={searchOpen}
                aria-controls={searchOpen && searchMatches.length > 0 ? searchListId : undefined}
                aria-activedescendant={searchOpen && searchMatches[searchActiveIdx] ? `${searchListId}-${searchActiveIdx}` : undefined}
                placeholder={t('map.searchPlaceholder')}
                className="min-w-0 flex-1 border-0 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim focus-visible:outline-none [&::-webkit-search-cancel-button]:hidden"
              />
            </label>
            {searchOpen && (
              <div className="absolute left-0 top-9 z-40 max-sm:left-auto max-sm:right-0 max-sm:max-w-[calc(100vw-6rem)] w-[320px] max-h-[min(404px,48dvh)] overflow-y-auto overscroll-contain rounded-lg border border-line-strong bg-panel shadow-float">
                {searchMatches.length === 0 ? (
                  <p role="status" className="px-3 py-2 text-xs text-muted">{t('canvas.searchNone', { query: searchQuery.trim() })}</p>
                ) : (
                  <ul id={searchListId} role="listbox" aria-label={t('map.searchPlaceholder')} className="m-0 list-none p-1">
                    {searchMatches.map(({ component: comp, onMap, host }, idx) => (
                      <li
                        key={comp.key}
                        id={`${searchListId}-${idx}`}
                        role="option"
                        aria-selected={idx === searchActiveIdx}
                        onMouseMove={() => setSearchActiveIdx(idx)}
                        onMouseDown={e => e.preventDefault()}
                        onClick={() => pickSearchComp(comp)}
                        className={`flex w-full cursor-pointer items-center justify-between gap-2 rounded-md px-2.5 py-1.5 text-left text-xs transition-colors ${
                          idx === searchActiveIdx ? 'bg-accent-soft text-accent-text' : 'text-fg hover:bg-panel-2'
                        }`}
                      >
                        <span className="min-w-0 flex-1">
                          <span className="block truncate text-[13px] font-medium" title={comp.fullName ?? comp.name}>{comp.name}</span>
                          <span className="block truncate text-xs text-muted">
                            {[host && !comp.name.includes(host) ? host : null, comp.family && comp.family.toLowerCase() !== comp.name.toLowerCase() ? comp.family : t(`kind.${comp.kind}`),
                              comp.node_ids.length ? `#${comp.node_ids[0]}` : null].filter(Boolean).join(' · ')}
                          </span>
                        </span>
                        <span className={`shrink-0 text-xs ${onMap ? 'text-accent-fg' : 'text-muted'}`}>{t(onMap ? 'canvas.locate' : 'canvas.details')}</span>
                      </li>
                    ))}
                  </ul>
                )}
              </div>
            )}
          </div>

          {/* Status summary pill */}
          {summaryFocusKey && summaryFocusName ? (
            <Tooltip content={t('summaryBar.focusRoot')}>
              <button
                type="button"
                onClick={() => handleSelectKey(summaryFocusKey)}
                className={`motion-fast inline-flex h-8 min-w-0 items-center gap-1.5 rounded-full border px-3 text-xs font-medium transition-colors max-sm:order-1 max-sm:flex-[1_1_120px] max-sm:whitespace-nowrap ${
                  healthSummary.tone === 'bad'
                    ? 'border-bad-line bg-bad-soft/75 text-bad-text hover:bg-bad-soft'
                    : 'border-warn/40 bg-warn-soft/60 text-warn hover:bg-warn-soft'
                }`}
              >
                <span aria-hidden className={healthSummary.tone === 'bad' ? 'flow-dot-bad' : 'flow-dot-warn'} />
                <span>
                  {healthSummary.abnormalCompCount > 0
                    ? t('map.abnormalCapsule', { count: healthSummary.abnormalCompCount })
                    : t('map.abnormalLinkCapsule', { count: healthSummary.abnormalLinkCount })}
                </span>
                <span className="text-dim">·</span>
                <span className="max-w-[160px] truncate">{summaryFocusName}</span>
              </button>
            </Tooltip>
          ) : (
            <span className="inline-flex h-8 items-center gap-1.5 px-1.5 text-xs text-muted">
              <span
                aria-hidden
                className={
                  map.coverage.total > 0 && map.coverage.with_health === 0
                    ? 'flow-dot-unknown'
                    : healthSummary.tone === 'ok'
                      ? 'flow-dot-ok'
                      : 'flow-dot-unknown'
                }
              />
              <span>
                {map.coverage.total > 0 && map.coverage.with_health === 0
                  ? t('map.summaryNoHealthData')
                  : map.coverage.total > 0 && map.coverage.with_health < map.coverage.total
                    ? t('map.summaryPartialCoverage', { withHealth: map.coverage.with_health, total: map.coverage.total })
                    : t('map.summaryNoIssues')}
              </span>
            </span>
          )}

          {/* Health coverage indicator (§4.5) */}
          <Popover>
            <PopoverTrigger asChild>
              <button
                type="button"
                className="motion-fast inline-flex h-8 items-center gap-1.5 rounded-lg border border-line bg-panel px-2.5 text-xs text-muted transition-colors hover:border-line-strong hover:text-fg max-sm:order-2"
              >
                <Activity size={13} aria-hidden className="text-dim" />
                <span className="tabular-nums">
                  {t('map.coverage', { withHealth: map.coverage.with_health, total: map.coverage.total })}
                </span>
              </button>
            </PopoverTrigger>
            <PopoverContent align="end" className="w-80 p-3">
              <div className="mb-2 flex items-center justify-between gap-2">
                <span className="text-xs font-semibold text-fg">{t('map.coverageTitle')}</span>
                <span className="font-mono text-[11px] tabular-nums text-dim">
                  {map.coverage.with_health}/{map.coverage.total}
                </span>
              </div>
              <CoverageList components={map.components} onSelect={handleSelectKey} />
            </PopoverContent>
          </Popover>

          {/* Display options */}
          <div className="ml-auto flex items-center gap-2">
            <Popover>
              <PopoverTrigger asChild>
                <Button variant="secondary">
                  <SlidersHorizontal size={14} aria-hidden />
                  <span className="max-sm:sr-only">{t('filter.displayOptions')}</span>
                  {displayOverrides > 0 && (
                    <span className="rounded-full bg-accent-soft px-1.5 text-[11px] font-semibold tabular-nums text-accent-text">
                      {displayOverrides}
                    </span>
                  )}
                </Button>
              </PopoverTrigger>
              <PopoverContent align="end" className="flex w-[240px] flex-col gap-2.5 p-3">
                <div className="text-[11px] font-medium text-dim">{t('map.kindFilter')}</div>
                <ToggleChips<ComponentKind>
                  size="sm"
                  aria-label={t('map.kindFilter')}
                  value={[...enabledKinds]}
                  onChange={next => {
                    if (next.length > 0) setEnabledKinds(new Set(next));
                  }}
                  options={ALL_KINDS.map(kind => ({
                    value: kind,
                    label: t(`kind.${kind}`),
                  }))}
                />
                <div className="h-px bg-line" />
                <span className="inline-flex items-center justify-between gap-2 text-[13px]">
                  <label htmlFor={weakSwitchId} className="cursor-pointer select-none text-fg">
                    {t('map.showWeakLinks')}
                  </label>
                  <Switch id={weakSwitchId} checked={showWeak} onCheckedChange={setShowWeak} />
                </span>
                <span className="inline-flex items-center justify-between gap-2 text-[13px]">
                  <label htmlFor={deploySwitchId} className="cursor-pointer select-none text-fg">
                    {t('map.showDeployDots')}
                  </label>
                  <Switch id={deploySwitchId} checked={showDeployDots} onCheckedChange={setShowDeployDots} />
                </span>
              </PopoverContent>
            </Popover>
          </div>
        </div>

        {editing && (
          <div className="topo-fade-in flex shrink-0 items-center justify-center gap-2 border-b border-line bg-panel px-4 py-1 text-xs">
            <span className="font-medium text-accent-fg">{t('edit.dragHint')}</span>
            <Button
              size="sm"
              variant="ghost"
              disabled={Object.keys(savedLayout.data ?? {}).length === 0 || resetLayout.isPending}
              onClick={() => resetLayout.mutate()}
            >
              {t('edit.resetLayout')}
            </Button>
          </div>
        )}

        {/* Flow Canvas */}
        <div
          ref={containerRef}
          className={`picus-flow relative min-h-0 flex-1 overflow-hidden ${moving ? 'flow-moving' : ''}`}
        >
          <style>{highlightCss}</style>

          {stableStructure.tcpOnlyGraph && (
            <div className="absolute left-4 top-3 z-20 inline-flex items-center gap-2 rounded-lg border border-line-strong bg-panel/95 px-3 py-1.5 text-xs text-muted shadow-float">
              <span>{t('map.tcpOnlyHint')}</span>
              <Link to="/settings/edge" className="font-medium text-accent-fg hover:underline">
                {t('map.setupTracing')}
              </Link>
            </div>
          )}

          {/* Path Mode Breadcrumb Bar (§5.4) */}
          {focusKey && crumbs.length > 0 && (
            <div
              className={`topo-fade-in absolute left-4 right-4 z-30 flex flex-col gap-1.5 rounded-xl border border-line-strong bg-panel/95 px-3.5 py-2 shadow-float backdrop-blur-sm ${
                stableStructure.tcpOnlyGraph ? 'top-12' : 'top-3'
              }`}
            >
              <div className="flex min-w-0 items-center gap-2">
                <span className="shrink-0 rounded bg-accent-soft px-1.5 py-0.5 text-[11px] font-semibold text-accent-text">
                  {t('map.pathLabel')}
                </span>
                <div ref={pathStrip} className="relative flex min-w-0 flex-1 items-center gap-2 overflow-x-auto">
                  {hasPathEntry ? (
                    <span className="inline-flex shrink-0 items-center gap-1 rounded-full border border-dashed border-line-strong px-2 py-0.5 text-[11px] text-muted">
                      <UserBadge />
                      {t('map.userNode')}
                    </span>
                  ) : (
                    <span className="shrink-0 text-[11px] text-muted">{t('map.entryPathMissing')}</span>
                  )}
                  {crumbs.map((crumb, idx) => {
                    const comp = rawCompByKey.get(crumb.key);
                    const isCur = crumb.key === focusKey;
                    const hopMetric = crumb.rps !== undefined
                      ? linkMetricsText({ rps: crumb.rps, p95_ms: crumb.p95Ms })
                      : idx > 0
                        ? t('map.hopConnected')
                        : '';
                    return (
                      <div key={crumb.key} className={stackPathMetrics && hopMetric ? 'grid shrink-0 grid-cols-[auto_auto] items-center justify-items-center gap-x-1.5' : 'flex shrink-0 items-center gap-1.5'}>
                        {(idx > 0 || hasPathEntry) && <span aria-hidden className="row-span-2 text-dim">›</span>}
                        {hopMetric && (
                          <span className="col-start-2 row-start-2 font-mono text-[11px] tabular-nums text-dim">{hopMetric}</span>
                        )}
                        <button
                          type="button"
                          aria-current={isCur ? 'step' : undefined}
                          title={comp?.fullName}
                          onClick={() => handleSelectKey(crumb.key)}
                          className={`motion-fast col-start-2 row-start-1 inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-xs font-medium transition-colors ${
                            isCur
                              ? 'border-accent bg-accent-soft text-accent-text'
                              : 'border-line bg-panel-2/60 text-fg hover:border-line-strong'
                          }`}
                        >
                          {(comp?.status === 'bad' || comp?.status === 'warn') && (
                            <StatusDot tone={comp.status} size="xs" />
                          )}
                          <span>{comp?.name ?? crumb.key}</span>
                        </button>
                      </div>
                    );
                  })}
                </div>
                <IconButton
                  size="sm"
                  label={t('map.exitPathMode')}
                  onClick={() => {
                    setFocusKey(null);
                    setForkChoices(new Map());
                    setDismissedAutoIncident(true);
                  }}
                  className="shrink-0"
                >
                  <X size={14} aria-hidden />
                </IconButton>
              </div>

              {(activeForkCrumb || entryServiceName) && (
                <div className="flex flex-wrap items-center gap-2 border-t border-panel-2 pt-1.5 text-xs">
                  {activeForkCrumb && (
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="text-[11px] text-dim">
                        {t('map.forkAfter', { name: rawCompByKey.get(activeForkCrumb.key)?.name ?? activeForkCrumb.key })}
                      </span>
                      {activeForkCrumb.forks.map(targetKey => {
                        const targetComp = rawCompByKey.get(targetKey);
                        const chosen = crumbs.some(c => c.key === targetKey);
                        return (
                          <button
                            key={targetKey}
                            type="button"
                            title={targetComp?.fullName}
                            onClick={() => {
                              setForkChoices(prev => {
                                const next = new Map(prev);
                                next.set(activeForkCrumb.key, targetKey);
                                return next;
                              });
                            }}
                            className={`motion-fast rounded-md border px-2 py-0.5 text-[11px] transition-colors ${
                              chosen
                                ? 'border-accent bg-accent-soft text-accent-text'
                                : 'border-line text-muted hover:border-line-strong hover:text-fg'
                            }`}
                          >
                            {targetComp?.name ?? targetKey}
                          </button>
                        );
                      })}
                    </div>
                  )}
                  {entryServiceName && (
                    <Link
                      to={tracesHref(entryServiceName, seconds, interval)}
                      className="motion-fast ml-auto inline-flex items-center gap-1 rounded-md border border-line-strong bg-panel-2/70 px-2 py-0.5 text-[11px] font-medium text-fg transition-colors hover:bg-panel-2"
                    >
                      <GitBranch size={12} aria-hidden />
                      {t('map.viewPathTrace')}
                    </Link>
                  )}
                </div>
              )}
            </div>
          )}

          <ReactFlow<FlowCanvasNode, FlowCanvasEdge>
            nodes={canvasNodes}
            edges={flowEdges}
            nodeTypes={nodeTypes}
            edgeTypes={edgeTypes}
            colorMode={colorMode}
            minZoom={CANVAS_MIN_ZOOM}
            maxZoom={2}
            nodesDraggable={editing}
            onNodeDrag={(_, node) => {
              if (editing && node.type === 'component' && !node.id.startsWith('collapsed:')) setDrag({ id: node.id, ...node.position });
            }}
            onNodeDragStop={(_, node) => {
              if (editing && node.type === 'component' && !node.id.startsWith('collapsed:')) dropCard(node.id, node.position);
            }}
            nodesConnectable={false}
            nodesFocusable={false}
            edgesFocusable={false}
            onlyRenderVisibleElements
            proOptions={{ hideAttribution: true }}
            onNodeMouseEnter={(event, node) => {
              if (node.type === 'component') {
                setHovered({ kind: 'node', key: node.id, ...where(event) });
              }
            }}
            onNodeMouseLeave={() => setHovered(null)}
            onEdgeMouseEnter={(event, edge) => {
              setHovered({ kind: 'edge', edgeId: edge.id, ...where(event) });
            }}
            onEdgeMouseMove={event => {
              // Moving along the same edge changes only the tooltip position.
              if (!tooltipRef.current || hovered?.kind !== 'edge') return;
              Object.assign(tooltipRef.current.style, tooltipPosition(where(event)));
            }}
            onEdgeMouseLeave={() => setHovered(null)}
            onMoveStart={event => {
              if (event) {
                userInteractedRef.current = true;
                setLocatedKey(null);
              }
              setHovered(null);
            }}
            onPaneClick={() => {
              setHovered(null);
              if (focusKey) {
                setFocusKey(null);
                setForkChoices(new Map());
                setDismissedAutoIncident(true);
              }
            }}
            aria-label={t('canvas.label')}
          >
            <ZoomDetail target={containerRef} />
            {needsMiniMap && miniMapReady && (
              <MiniMap<FlowCanvasNode>
                pannable
                zoomable
                className="max-sm:hidden"
                style={miniMapStyle}
                ariaLabel={t('canvas.minimap')}
                nodeColor={miniMapColor}
              />
            )}
          </ReactFlow>

          {/* Hover Tooltip */}
          {hovered && (hoverNodeComp || hoverEdgeLink) && (
            <div
              key={hovered.kind === 'edge' ? hovered.edgeId : hovered.key}
              ref={tooltipRef}
              role="tooltip"
              className="pointer-events-none absolute left-0 top-0 z-40 w-max max-w-[min(340px,calc(100%-1rem))] rounded-lg border border-line-strong bg-panel px-3 py-2 shadow-float [overflow-wrap:anywhere]"
              style={tooltipPosition(hovered)}
            >
              {hoverNodeComp ? (
                <div className="flex flex-col gap-1">
                  <div className="flex items-center justify-between gap-3">
                    <span className="text-[13px] font-semibold text-fg">{hoverNodeComp.fullName ?? hoverNodeComp.name}</span>
                    <span className="shrink-0 text-[11px] text-muted">{t(`status.${hoverNodeComp.status}`)}</span>
                  </div>
                  <p className="text-xs text-dim">{componentTechLine(hoverNodeComp, t)}</p>
                  {hoverNodeComp.reason && (
                    <p className="text-xs text-muted">
                      {reasonText(hoverNodeComp.reason)}
                    </p>
                  )}
                  {!hoverNodeComp.fullName && hoverNodeComp.host_ids.length > 0 && (
                    <p className="font-mono text-[11px] text-dim">
                      {hoverNodeComp.host_ids.map(hid => hostById.get(hid)?.name ?? `#${hid}`).join(', ')}
                    </p>
                  )}
                </div>
              ) : hoverEdgeLink ? (
                <div className="flex flex-col gap-1">
                  <p className="text-xs font-medium text-fg">
                    {endpointName(hoverEdgeLink.from)} → {endpointName(hoverEdgeLink.to)}
                  </p>
                  <p className="text-[11px] text-muted">
                    {t(`map.edgeEvidence.${hoverEdgeLink.evidence}`)}
                    {hoverEdgeLink.protocol ? ` · ${hoverEdgeLink.protocol.toUpperCase()}` : ''}
                    {hoverEdgeLink.port ? ` :${hoverEdgeLink.port}` : ''}
                  </p>
                  {(hoverEdgeLink.rps !== undefined || hoverEdgeLink.p95_ms !== undefined || hoverEdgeLink.err_rate !== undefined) && (
                    <p className="font-mono text-[11px] tabular-nums text-fg">
                      {[
                        hoverEdgeLink.rps !== undefined ? formatCompactRps(hoverEdgeLink.rps) : null,
                        hoverEdgeLink.p95_ms !== undefined ? `P95 ${formatCompactMs(hoverEdgeLink.p95_ms)}` : null,
                        hoverEdgeLink.err_rate !== undefined && hoverEdgeLink.err_rate >= 0.005
                          ? t('node.metricErr', { value: formatPercent(hoverEdgeLink.err_rate) })
                          : null,
                      ]
                        .filter(Boolean)
                        .join(' · ')}
                    </p>
                  )}
                </div>
              ) : null}
            </div>
          )}

          {/* Unconnected Orphans Tray grouped by reason (§5.4) */}
          {totalOrphans > 0 && (
            <div className={`absolute left-4 flex max-h-[calc(100%-5rem)] flex-col ${viewportSize.width < 640 ? 'bottom-14' : 'bottom-4'} ${compactTray || trayOpen ? 'max-w-[calc(100%-2rem)]' : 'max-w-[calc(100%-22rem)]'} ${trayOpen ? 'z-30' : 'z-20'}`}>
              {!trayOpen ? (
                <div className="flex items-center gap-1.5 rounded-xl border border-line-strong bg-panel/95 px-2.5 py-1.5 shadow-float backdrop-blur-sm">
                  <button
                    type="button"
                    aria-expanded={false}
                    onClick={() => setTrayOpen(true)}
                    className="motion-fast inline-flex items-center gap-1.5 rounded-md px-1 py-0.5 text-xs font-medium text-fg transition-colors hover:bg-panel-2"
                  >
                    <EyeOff size={13} aria-hidden className="text-muted" />
                    <span>{t('map.orphanTitle')}</span>
                    <span className="rounded bg-panel-2 px-1.5 py-px font-mono text-[11px] font-semibold tabular-nums text-fg">
                      {totalOrphans}
                    </span>
                  </button>
                  <span aria-hidden className={compactTray ? 'hidden' : 'h-3.5 w-px bg-line'} />
                  <div className={compactTray ? 'hidden' : 'flex flex-wrap items-center gap-1'}>
                    {ORPHAN_REASONS.map(reason => {
                      const items = projection.trayGroups.get(reason) ?? [];
                      if (items.length === 0) return null;
                      return (
                        <button
                          key={reason}
                          type="button"
                          onClick={() => setTrayOpen(true)}
                          className="motion-fast inline-flex items-center gap-1 rounded-md border border-line bg-bg/60 px-2 py-0.5 text-[11px] text-muted transition-colors hover:border-line-strong hover:text-fg"
                        >
                          <span>{t(`map.orphanReason.${reason}`)}</span>
                          <span className="font-mono tabular-nums text-dim">{items.length}</span>
                        </button>
                      );
                    })}
                  </div>
                  <IconButton
                    size="sm"
                    label={t('flow.unobservedExpand')}
                    onClick={() => setTrayOpen(true)}
                  >
                    <ChevronUp size={14} aria-hidden />
                  </IconButton>
                </div>
              ) : (
                <div className="topo-fade-in flex max-h-[min(400px,52vh)] w-[390px] max-w-full flex-col overflow-hidden rounded-xl border border-line-strong bg-panel shadow-modal">
                  <div className="flex items-center justify-between gap-2 border-b border-line px-3 py-2">
                    <div className="flex items-center gap-2">
                      <EyeOff size={14} aria-hidden className="text-muted" />
                      <span className="text-xs font-semibold text-fg">{t('map.orphanTitle')}</span>
                      <span className="rounded bg-panel-2 px-1.5 py-px font-mono text-[11px] font-semibold tabular-nums text-fg">
                        {totalOrphans}
                      </span>
                    </div>
                    <IconButton
                      size="sm"
                      aria-expanded={true}
                      label={t('flow.unobservedCollapse')}
                      onClick={() => setTrayOpen(false)}
                    >
                      <ChevronDown size={14} aria-hidden />
                    </IconButton>
                  </div>
                  <div className="min-h-0 flex-1 space-y-2.5 overflow-y-auto p-2.5">
                    {ORPHAN_REASONS.map(reason => {
                      const items = projection.trayGroups.get(reason) ?? [];
                      if (items.length === 0) return null;
                      return (
                        <div key={reason}>
                          <div className="mb-1 flex items-center justify-between gap-2 px-1">
                            <span className="text-[11px] font-semibold text-muted">
                              {t(`map.orphanReason.${reason}`)} ({items.length})
                            </span>
                            {reason === 'not_traced' && (
                              <Link to="/settings/edge" className="text-[11px] text-accent-fg hover:underline">
                                {t('map.orphanActionTrace')}
                              </Link>
                            )}
                          </div>
                          <OrphanList reason={reason} items={items} onSelectNode={onSelectNode} />
                        </div>
                      );
                    })}
                  </div>
                </div>
              )}
            </div>
          )}

          {/* Legend & Zoom Buttons (§4.4, §5.4) */}
          <div className="absolute bottom-4 right-4 z-20 flex items-center gap-2">
            {origin && (
              <button
                type="button"
                className="motion-fast inline-flex h-8 items-center gap-1.5 rounded-lg border border-line-strong bg-panel px-2.5 text-xs text-fg transition-colors hover:bg-panel-2"
                onClick={restoreView}
                aria-label={t('canvas.restoreView')}
                title={t('canvas.restoreView')}
              >
                <Undo2 size={14} aria-hidden />
                <span className="max-[460px]:sr-only">{t('canvas.restoreView')}</span>
              </button>
            )}
            <Popover>
              <PopoverTrigger asChild>
                <button
                  type="button"
                  className="motion-fast inline-flex h-8 items-center gap-1.5 rounded-lg border border-line-strong bg-panel px-2.5 text-xs text-muted transition-colors hover:text-fg data-[state=open]:bg-panel-2 data-[state=open]:text-fg"
                >
                  <SlidersHorizontal size={13} aria-hidden />
                  <span>{t('legend.title')}</span>
                </button>
              </PopoverTrigger>
              <PopoverContent align="end" side="top" className="max-h-[min(70dvh,var(--radix-popover-content-available-height))] w-[264px] overflow-y-auto overscroll-contain p-3">
                <div className="mb-2 grid grid-cols-2 gap-1.5 text-xs text-muted">
                  <span className="inline-flex items-center gap-1.5"><span aria-hidden className="flow-dot-ok" />{t('legend.healthOk')}</span>
                  <span className="inline-flex items-center gap-1.5"><span aria-hidden className="flow-dot-warn" />{t('legend.healthWarn')}</span>
                  <span className="inline-flex items-center gap-1.5"><span aria-hidden className="flow-dot-bad" />{t('legend.healthBad')}</span>
                  <span className="inline-flex items-center gap-1.5"><span aria-hidden className="flow-dot-unknown" />{t('map.legendUnknown')}</span>
                </div>
                <div className="mb-2 h-px bg-line" />
                <ul className="m-0 flex list-none flex-col gap-1.5 p-0 text-xs text-muted">
                  <li className="flex items-center gap-2.5">
                    <svg aria-hidden width="28" height="10"><line x1="1" y1="5" x2="27" y2="5" stroke="var(--color-topo-edge)" strokeWidth="1.6" /></svg>
                    <span>{t('map.legendSync')}</span>
                  </li>
                  <li className="flex items-center gap-2.5">
                    <svg aria-hidden width="28" height="10"><line x1="1" y1="5" x2="27" y2="5" stroke="var(--color-topo-edge)" strokeWidth="1.6" strokeDasharray="8 4" /></svg>
                    <span>{t('map.legendAsync')}</span>
                  </li>
                  <li className="flex items-center gap-2.5">
                    <svg aria-hidden width="28" height="10"><line x1="1" y1="5" x2="27" y2="5" stroke="var(--color-topo-edge-weak)" strokeWidth="1.4" strokeDasharray="2 4" /></svg>
                    <span>{t('map.legendTcp')}</span>
                  </li>
                  <li className="flex items-center gap-2.5">
                    <span className="inline-flex w-[28px] justify-center font-mono text-[11px] font-semibold text-muted">◀ 5</span>
                    <span>{t('map.legendHub')}</span>
                  </li>
                </ul>
                <div className="my-2 h-px bg-line" />
                <div className="grid grid-cols-2 gap-1.5 text-xs text-muted not-last:mb-2">
                  {([
                    ['access', 'access'],
                    ['app', 'app'],
                    ['mw', 'middleware'],
                    ['data', 'data'],
                  ] as const).map(([tone, rowKey]) => (
                    <span key={tone} className="inline-flex items-center gap-1.5">
                      <span
                        aria-hidden
                        className="size-2.5 shrink-0 rounded-[3px] border-[1.5px]"
                        style={{
                          borderColor: `var(--color-topo-tier-${tone}-fg)`,
                          backgroundColor: `var(--color-topo-tier-${tone}-soft)`,
                        }}
                      />
                      <span>{t(`arch.tiers.${rowKey}`)}</span>
                    </span>
                  ))}
                </div>
                <HostLegend hosts={map.hosts} />
              </PopoverContent>
            </Popover>

            <div className="flex h-8 overflow-hidden rounded-lg border border-line-strong bg-panel">
              <Tooltip content={t('canvas.zoomOut')}>
                <button
                  type="button"
                  aria-label={t('canvas.zoomOut')}
                  onClick={() => {
                    userInteractedRef.current = true;
                    setLocatedKey(null);
                    void flow.zoomOut(viewMotion());
                  }}
                  className="motion-fast grid h-full w-8 place-items-center border-r border-line text-fg transition-colors hover:bg-panel-2"
                >
                  <Minus size={14} aria-hidden />
                </button>
              </Tooltip>
              <Tooltip content={t('canvas.fit')}>
                <button
                  type="button"
                  aria-label={t('canvas.fit')}
                  onClick={() => {
                    userInteractedRef.current = true;
                    setLocatedKey(null);
                    fitFlowViewport(
                      flow,
                      viewportSize,
                      layoutPlan.bounds,
                      fitPadding,
                      motionMs('slow'),
                      null,
                      true,
                    );
                  }}
                  className="motion-fast grid h-full w-8 place-items-center border-r border-line text-fg transition-colors hover:bg-panel-2"
                >
                  <Maximize2 size={13} aria-hidden />
                </button>
              </Tooltip>
              <Tooltip content={t('canvas.zoomIn')}>
                <button
                  type="button"
                  aria-label={t('canvas.zoomIn')}
                  onClick={() => {
                    userInteractedRef.current = true;
                    setLocatedKey(null);
                    void flow.zoomIn(viewMotion());
                  }}
                  className="motion-fast grid h-full w-8 place-items-center text-fg transition-colors hover:bg-panel-2"
                >
                  <Plus size={14} aria-hidden />
                </button>
              </Tooltip>
            </div>
          </div>
        </div>
      </div>
    </FlowActionsContext.Provider>
  );
}
