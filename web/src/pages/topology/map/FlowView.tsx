import {
  memo,
  useCallback,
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
import { Link } from 'react-router';
import {
  MiniMap,
  ReactFlow,
  ReactFlowProvider,
  useReactFlow,
  useStore,
  type Viewport,
} from '@xyflow/react';
import '@xyflow/react/dist/base.css';
import { useColorMode } from '../../../ui/useColorMode';
import {
  Undo2,
  ChevronDown,
  ChevronUp,
  EyeOff,
  GitBranch,
  Search,
  X,
} from 'lucide-react';
import {
  Button,
  IconButton,
  StatusDot,
  Switch,
} from '../../../ui';
import { formatPercent } from '../../../lib/format';
import { useHomeIncidents } from '../../home/api';
import { useResetLayout, useSaveLayout, useTopologyLayout } from './api';
import { dropIntoOrder, flowLayoutScope, laneAt, layoutHints, positionsFromOrder } from './flowEdit';
import { observationWindow, tracesHref } from '../../telemetry/links';
import { formatCompactMs, formatCompactRps, reasonText } from '../format';
import { motionMs, viewMotion } from '../motion';
import '../topology.css';
import type { MapComponent, MapView } from './api';
import { UserBadge } from './ComponentBadge';
import { MapLegend, MapZoom } from './MapControls';
import { CoveragePopover } from './CoveragePopover';
import { ALL_KINDS, DisplayOptions, type ComponentKind, SystemPicker } from './MapFilters';
import { HealthFocus } from './HealthFocus';
import { ComponentList } from './ComponentList';
import { pathCrumbs, pickDefaultIncidentFocus, pickIncidentFocus, pickPrimaryEntry, selectPath } from './pathMode';
import { STATUS_RANK, summarizeMapHealth } from './visual';
import { computeFitViewport, computeTargetBounds, MAX_FIT_ZOOM, MIN_FIT_ZOOM, PHONE_FIT_ZOOM, type FlowBounds } from './mapViewport';
import {
  buildFlowLayout,
  compare,
  matchFlowComponents,
  ORPHAN_REASONS,
  pickAutoCollapsedSystems,
  projectFlowMap,
  type OrphanReason,
} from './flowModel';
import {
  componentTechLine,
  edgeTypes,
  FlowActionsContext,
  linkMetricsText,
  miniMapColor,
  miniMapStyle,
  nodeTypes,
  type FlowActions,
  type FlowCanvasEdge,
  type FlowCanvasNode,
} from './FlowNodes';
import { useEdgeSelection } from './edgeSelection';
import { useFlowElements } from './useFlowElements';

export const ZOOM_DETAIL_MID = 0.85;
export const ZOOM_DETAIL_FAR = 0.5;

/**
 * Path Bar step for a window-level arrow key: -1/1 for Left/Right, 0 otherwise. A key some control
 * already handled (e.g. a Segmented view switch) is skipped so it doesn't also move the path focus.
 */
export function pathBarArrowStep(e: Pick<KeyboardEvent, 'key' | 'defaultPrevented'>): -1 | 0 | 1 {
  if (e.defaultPrevented) return 0;
  return e.key === 'ArrowRight' ? 1 : e.key === 'ArrowLeft' ? -1 : 0;
}

/** Maps current canvas zoom to the three semantic card detail tiers (§4.2). Pure. */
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
const CANVAS_MIN_ZOOM = 0.25;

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
  const currentKeys = useMemo(
    () => new Set(stableStructure.connectedComps.map(c => c.key)),
    [stableStructure],
  );
  const newKeys = useMemo(() => {
    const prev = prevKeysRef.current;
    const added = new Set<string>();
    if (prev) {
      for (const k of currentKeys) if (!prev.has(k)) added.add(k);
    }
    return added;
  }, [currentKeys]);
  useEffect(() => {
    prevKeysRef.current = currentKeys;
  }, [currentKeys]);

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
  const pathBarRef = useRef<HTMLDivElement>(null);
  const [pathBarHeight, setPathBarHeight] = useState(0);
  useLayoutEffect(() => {
    const el = pathBarRef.current;
    if (!hasPathBar || !el) {
      setPathBarHeight(0);
      return;
    }
    const measure = () => setPathBarHeight(Math.ceil(el.getBoundingClientRect().height));
    measure();
    const obs = new ResizeObserver(measure);
    obs.observe(el);
    return () => obs.disconnect();
  }, [hasPathBar, viewportSize.width, crumbs.length]);
  // Budget a label, per-hop metrics and separator per hop. Stack metrics under
  // their destination before falling back to horizontal scrolling on long paths.
  const stackPathMetrics = viewportSize.width >= 640 && viewportSize.width < 170 + crumbs.length * 206;
  const fitPadding = useMemo(
    () => ({
      x: viewportSize.width < 640 ? 12 : 20,
      top: hasPathBar
        ? Math.max(pathBarHeight > 0 ? pathBarHeight + (stableStructure.tcpOnlyGraph ? 56 : 20) : 0, viewportSize.width < 640 ? 74 : stackPathMetrics ? 114 : 96)
        : 22,
      bottom: totalOrphans > 0 ? (viewportSize.width < 640 ? 96 : 74) : 64,
    }),
    [hasPathBar, pathBarHeight, stableStructure.tcpOnlyGraph, stackPathMetrics, totalOrphans, viewportSize.width],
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

  const edgeSelection = useEdgeSelection(map, editing);
  const { flowNodes, flowEdges, linkByEdgeId } = useFlowElements({
    edgeSelection,
    layoutPlan, rawCompByKey, projection, stableStructure, collapsedSystems, newKeys,
    showDeployDots, hosts: map.hosts, pathSelection, focusKey,
    hoveredNodeKey: hovered?.kind === 'node' ? hovered.key : undefined,
  });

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
      <div className="flex h-full min-h-[420px] w-full min-w-0 flex-col">
        {/* Unified Flow Toolbar (§5.1) */}
        <div className="relative z-30 flex flex-wrap items-center gap-2 border-b border-line bg-panel px-4 py-2.5">
          <SystemPicker systems={map.systems} value={selectedSystem} onChange={setSelectedSystem} deferOptions />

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
            <HealthFocus summary={healthSummary} name={summaryFocusName} onClick={() => handleSelectKey(summaryFocusKey)} />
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
          <CoveragePopover view="flow" coverage={map.coverage} components={map.components} onSelect={handleSelectKey} />

          {/* Display options */}
          <div className="ml-auto flex items-center gap-2">
            <DisplayOptions
              enabledKinds={enabledKinds}
              setEnabledKinds={setEnabledKinds}
              displayOverrides={displayOverrides}
              width="w-[240px]"
            >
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
            </DisplayOptions>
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
              ref={pathBarRef}
              className={`topo-fade-in absolute left-4 right-4 z-30 flex flex-col gap-1 rounded-xl border border-line-strong bg-panel/95 px-3 py-1.5 sm:px-3.5 sm:py-2 shadow-float backdrop-blur-sm ${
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
            <MapLegend view="flow" hosts={map.hosts} />
            <MapZoom
              onZoomOut={() => {
                userInteractedRef.current = true;
                setLocatedKey(null);
                void flow.zoomOut(viewMotion());
              }}
              onFit={() => {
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
              onZoomIn={() => {
                userInteractedRef.current = true;
                setLocatedKey(null);
                void flow.zoomIn(viewMotion());
              }}
            />
          </div>
        </div>
      </div>
    </FlowActionsContext.Provider>
  );
}
