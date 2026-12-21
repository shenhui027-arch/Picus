import {
  Suspense,
  lazy,
  useCallback,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
  type WheelEvent as ReactWheelEvent,
} from 'react';
import { useTranslation } from 'react-i18next';
import { Download, SlidersHorizontal } from 'lucide-react';
import {
  Button,
  EmptyState,
  Popover,
  PopoverContent,
  PopoverTrigger,
  Switch,
  useKept,
} from '../../../ui';
import { reasonText } from '../format';
import type { MapView } from './api';
import { buildArchModel, type ArchChipItem } from './archModel';
import { layoutArch } from './archLayout';
import { ArchSvg } from './ArchSvg';
import {
  ARCH_MIN_FIT_ZOOM,
  ArchLabelsContext,
  foldedOverflowMembers,
  layoutBandItems,
  layoutFoldedChips,
  type PlacedChipRect,
} from './archTheme';
import { useEdgeSelection } from './edgeSelection';
import { computeFitViewport } from './mapViewport';
import { MapLegend, MapZoom } from './MapControls';
import { CoveragePopover } from './CoveragePopover';
import { SystemPicker } from './MapFilters';
import { HealthFocus } from './HealthFocus';
import { statusDotClass, statusDotShape, summarizeMapHealth } from './visual';

const ArchExportDialog = lazy(() => import('./ArchExportDialog').then(m => ({ default: m.ArchExportDialog })));

const MIN_ZOOM = 0.35;
const MAX_ZOOM = 2.0;
const FIT_PADDING = { x: 24, top: 20, bottom: 24 };

/** Translate the selected card into the usable stage without undoing the user's zoom. */
export function revealArchSelection(
  view: { x: number; y: number; zoom: number },
  rect: Pick<PlacedChipRect, 'x' | 'y' | 'w' | 'h'>,
  stage: { w: number; h: number },
  controls?: { x: number; y: number },
) {
  const inset = 16;
  const shift = (start: number, length: number, end: number) => {
    if (length > end - 2 * inset) return (end - length) / 2 - start;
    return Math.max(inset - start, Math.min(0, end - inset - start - length));
  };
  const left = view.x + rect.x * view.zoom;
  const width = rect.w * view.zoom;
  const dx = shift(left, width, stage.w);
  const bottom = controls && left + dx + width + inset > controls.x ? controls.y : stage.h;
  const dy = shift(view.y + rect.y * view.zoom, rect.h * view.zoom, bottom);
  return dx || dy ? { ...view, x: view.x + dx, y: view.y + dy } : view;
}

export const OVERFLOW_PREVIEW_LIMIT = 12;

export function sliceOverflowPreview(
  members: ArchChipItem[],
  limit = OVERFLOW_PREVIEW_LIMIT,
): { visible: ArchChipItem[]; remaining: number } {
  const visible = members.slice(0, limit);
  return { visible, remaining: Math.max(0, members.length - visible.length) };
}

export function fitArchViewport(
  viewport: { width: number; height: number },
  size: { width: number; height: number },
) {
  const bounds = { minX: 0, minY: 0, width: size.width, height: size.height };
  const fit = computeFitViewport(viewport, bounds, FIT_PADDING, { min: 0, max: 1 });
  if (!fit || fit.zoom >= ARCH_MIN_FIT_ZOOM) return fit;

  const widthFit = (viewport.width - FIT_PADDING.x * 2) / size.width;
  const zoom = Math.min(1, Math.max(ARCH_MIN_FIT_ZOOM, widthFit));
  return computeFitViewport(viewport, bounds, FIT_PADDING, { min: zoom, max: 1 });
}

/**
 * The architecture view (?view=arch): toolbar (system filter, status toggle, export button), the
 * ArchSvg canvas with pan and zoom, hover lists, double-click to expand a system, and the export panel.
 */
export function ArchView({ map, onSelectNode, selectedId }: { map: MapView; selectedId?: number | null; onSelectNode: (nodeId: number) => void }) {
  const { t } = useTranslation('topology');
  const stageRef = useRef<HTMLDivElement>(null);
  const statusSwitchId = useId();
  const protoSwitchId = useId();
  const overflowTooltipId = useId();

  const [selectedSystem, setSelectedSystem] = useState<string>('all');
  const [showStatus, setShowStatus] = useState(true);
  const [showProtocols, setShowProtocols] = useState(false);
  const [expandedOverrides, setExpandedOverrides] = useState<Map<string, boolean>>(() => new Map());
  const [hoveredKey, setHoveredKey] = useState<string | null>(null);
  const [focusedKey, setFocusedKey] = useState<string | null>(null);
  const [pointerPos, setPointerPos] = useState<{ x: number; y: number }>({ x: 0, y: 0 });
  const [exportOpen, setExportOpen] = useState(false);
  const controlsRef = useRef<HTMLDivElement>(null);
  const [viewport, setViewport] = useState({ w: 0, h: 0, controlX: 0, controlY: 0 });
  const [transform, setTransform] = useState<{ x: number; y: number; zoom: number }>({ x: 0, y: 0, zoom: 1 });
  const panRef = useRef<{ startX: number; startY: number; origX: number; origY: number } | null>(null);

  const edgeSelection = useEdgeSelection(map);
  const compByKey = useMemo(() => new Map(map.components.map(c => [c.key, c])), [map.components]);
  const orphanKeys = useMemo(() => new Set(map.orphans.map(o => o.key)), [map.orphans]);

  // Compute effective expanded system IDs (default: <= 8 app members when scale is normal).
  const appMemberCountBySys = useMemo(() => {
    const counts = new Map<string, number>();
    for (const c of map.components) {
      if (c.tier !== 'app' || orphanKeys.has(c.key)) continue;
      for (const sid of c.system_ids) {
        counts.set(sid, (counts.get(sid) ?? 0) + 1);
      }
    }
    return counts;
  }, [map.components, orphanKeys]);

  const effectiveExpanded = useMemo(() => {
    const activeCount = map.components.filter(c => c.tier !== 'observability' && !orphanKeys.has(c.key)).length;
    const isLarge = selectedSystem === 'all' && activeCount > 100;
    const set = new Set<string>();
    for (const sys of map.systems) {
      const override = expandedOverrides.get(sys.id);
      if (override !== undefined) {
        if (override) set.add(sys.id);
      } else if (!isLarge && (appMemberCountBySys.get(sys.id) ?? 0) <= 8) {
        set.add(sys.id);
      }
    }
    return set;
  }, [map.systems, map.components, selectedSystem, expandedOverrides, appMemberCountBySys, orphanKeys]);

  const arch = useMemo(() => {
    const model = buildArchModel(map, {
      system: selectedSystem,
      expanded: effectiveExpanded,
      showStatus: true,
      showProtocols: true,
    });
    return layoutArch(model);
  }, [map, selectedSystem, effectiveExpanded]);

  const hostByKey = useMemo(
    () => new Map(arch.model.bands.find(b => b.row === 'infra')?.items.map(item => [item.key, item])),
    [arch.model.bands],
  );

  const labels = useMemo(
    () => ({
      rows: {
        users: t('arch.tiers.users'),
        access: t('arch.tiers.access'),
        app: t('arch.tiers.app'),
        middleware: t('arch.tiers.middleware'),
        data: t('arch.tiers.data'),
        observability: t('arch.tiers.observability'),
        infra: t('arch.tiers.infra'),
      },
      usersLabel: t('map.userNode'),
      topology: {
        primary_replica: t('map.topology.primary_replica'),
        cluster: t('map.topology.cluster'),
        split: t('map.topology.split'),
      },
      legendSync: t('map.legendSync'),
      legendAsync: t('map.legendAsync'),
      legendTcp: t('map.legendTcp'),
      legendManual: t('legend.manual'),
      legendInstances: t('arch.legendInstances'),
      legendOk: t('legend.healthOk'),
      legendWarn: t('legend.healthWarn'),
      legendBad: t('legend.healthBad'),
      legendUnknown: t('map.legendUnknown'),
      moreUnits: (count: number) => t('arch.moreUnits', { count }),
      orphanCount: (count: number) => t('arch.orphanCount', { count }),
      observabilityCount: (count: number) => t('arch.observabilityCount', { count }),
    }),
    [t],
  );

  // Measure canvas stage viewport.
  useLayoutEffect(() => {
    const el = stageRef.current;
    const controls = controlsRef.current;
    if (!el || !controls) return;
    const measure = () => setViewport({
      w: el.clientWidth, h: el.clientHeight, controlX: controls.offsetLeft, controlY: controls.offsetTop,
    });
    measure();
    if (typeof ResizeObserver === 'undefined') return;
    const obs = new ResizeObserver(measure);
    obs.observe(el);
    obs.observe(controls);
    return () => obs.disconnect();
  }, []);

  // Compute opacity highlight set on hover or keyboard focus (never triggers layout).
  const blockByKey = useMemo(() => new Map(arch.model.blocks.map(b => [b.key, b])), [arch.model.blocks]);
  const linkById = useMemo(
    () => new Map(arch.model.links.map(l => [`${l.from}>${l.to}`, l])),
    [arch.model.links],
  );

  const overflowByKey = useMemo(() => {
    const entryMap = new Map<
      string,
      {
        title: string;
        sysKey: string | null;
        members: ArchChipItem[];
        rect: Pick<PlacedChipRect, 'x' | 'y' | 'w' | 'h'>;
      }
    >();
    for (const block of arch.model.blocks) {
      if (block.kind === 'system' && (!block.members || block.members.length === 0)) {
        const box = arch.layout.nodes.get(block.key);
        if (!box) continue;
        const chips = layoutFoldedChips(block, box);
        const moreChip = chips.find(c => c.isMore);
        if (!moreChip) continue;
        const members = foldedOverflowMembers(block, chips);
        if (members.length === 0) continue;
        entryMap.set(moreChip.key, {
          title: block.label,
          sysKey: block.key,
          members,
          rect: moreChip,
        });
      } else if (block.more && block.more > 0 && block.hiddenChips?.length) {
        const box = arch.layout.nodes.get(block.key);
        if (!box) continue;
        entryMap.set(block.key, {
          title: block.label || labels.moreUnits(block.more),
          sysKey: null,
          members: block.hiddenChips,
          rect: box,
        });
      }
    }
    return entryMap;
  }, [arch, labels]);

  const selection = useMemo(() => {
    if (selectedId == null) return;
    const component = map.components.find(item => item.node_ids.includes(selectedId));
    const key = component?.key ?? [...hostByKey].find(([, host]) => host.hostIds?.includes(selectedId))?.[0];
    if (!key) return;
    const node = arch.layout.nodes.get(key);
    if (node) return { key, rect: node };
    for (const [overflow, entry] of overflowByKey) {
      if (entry.members.some(item => item.key === key)) return { key: overflow, rect: entry.rect };
    }
    const owner = arch.model.blocks.find(block => block.chips?.some(chip => chip.key === key));
    const box = owner && arch.layout.nodes.get(owner.key);
    if (owner && box) return { key, rect: layoutFoldedChips(owner, box).find(chip => chip.key === key) ?? box };
    for (const band of arch.model.bands) {
      const bandBox = arch.layout.groups.get(`band:${band.row}`);
      if (!bandBox) continue;
      const item = layoutBandItems(band, bandBox).find(item => item.key === key);
      if (item) return { key, rect: item };
    }
  }, [selectedId, map.components, arch, hostByKey, overflowByKey]);
  const selectedKey = selection?.key;
  const scopeSig = `${selectedSystem}:${[...effectiveExpanded].sort().join(',')}:${arch.model.blocks.length}:${arch.model.links.length}`;
  const lastView = useRef<{ scope: string; size: string; focus: string } | null>(null);
  const fitToViewport = useCallback((manual = true) => {
    if (!viewport.w || !viewport.h || !arch.width) return;
    const size = `${viewport.w}x${viewport.h}`;
    const focus = selection
      ? [selectedId, selection.key, selection.rect.x, selection.rect.y, selection.rect.w, selection.rect.h, viewport.controlX, viewport.controlY].join(':')
      : '';
    const last = lastView.current;
    // Background polling must not pull the camera back while the operator is panning.
    if (!manual && last?.scope === scopeSig && last.size === size && last.focus === focus) return;
    lastView.current = { scope: scopeSig, size, focus };
    const fit = manual || !last || last.scope !== scopeSig || (!selection && last.size !== size)
      ? fitArchViewport({ width: viewport.w, height: viewport.h }, arch) : null;
    setTransform(previous => selection
      ? revealArchSelection(fit ?? previous, selection.rect, viewport, { x: viewport.controlX, y: viewport.controlY })
      : fit ?? previous);
  }, [arch, viewport, scopeSig, selectedId, selection]);
  useLayoutEffect(() => fitToViewport(false), [fitToViewport]);
  const highlight = useMemo<Set<string> | undefined>(() => {
    const activeKey = hoveredKey ?? focusedKey ?? selectedKey;
    if (!activeKey) return undefined;
    const set = new Set<string>();

    const overflowEntry = overflowByKey.get(activeKey);
    if (overflowEntry) {
      set.add(activeKey);
      if (overflowEntry.sysKey) set.add(overflowEntry.sysKey);
      const hiddenKeySet = new Set(overflowEntry.members.map(m => m.key));
      for (const l of arch.model.links) {
        if (
          l.via.some(v => hiddenKeySet.has(v.from) || hiddenKeySet.has(v.to))
          || l.from === activeKey
          || l.to === activeKey
        ) {
          set.add(`link:${l.from}>${l.to}`);
          set.add(l.from);
          set.add(l.to);
        }
      }
      return set;
    }

    if (activeKey.startsWith('host:')) {
      const ids = new Set(hostByKey.get(activeKey)?.hostIds);
      set.add(activeKey);
      for (const b of arch.model.blocks) {
        if (b.hostIds.some(id => ids.has(id))) set.add(b.key);
        for (const chip of b.chips ?? []) {
          const c = compByKey.get(chip.key);
          if (c?.host_ids.some(id => ids.has(id))) {
            set.add(chip.key);
            set.add(b.key);
          }
        }
      }
      for (const item of arch.model.bands.find(b => b.row === 'observability')?.items ?? []) {
        if (item.hostIds?.some(id => ids.has(id))) set.add(item.key);
      }
      return set;
    }

    if (activeKey.startsWith('link:')) {
      const id = activeKey.slice('link:'.length);
      const l = linkById.get(id);
      if (l) {
        set.add(activeKey);
        set.add(l.from);
        set.add(l.to);
      }
      return set;
    }

    // Check if activeKey is a chip inside a folded system box.
    const ownerSys = arch.model.blocks.find(b => b.chips?.some(c => c.key === activeKey));
    if (ownerSys) {
      set.add(activeKey);
      set.add(ownerSys.key);
      for (const l of arch.model.links) {
        if (l.via.some(v => v.from === activeKey || v.to === activeKey)) {
          set.add(`link:${l.from}>${l.to}`);
          set.add(l.from);
          set.add(l.to);
        }
      }
      return set;
    }

    // Standard block (unit, system, users, or observability item).
    set.add(activeKey);
    for (const l of arch.model.links) {
      if (l.from === activeKey || l.to === activeKey) {
        set.add(`link:${l.from}>${l.to}`);
        set.add(l.from);
        set.add(l.to);
      }
    }
    return set;
  }, [hoveredKey, focusedKey, selectedKey, arch.model, compByKey, hostByKey, linkById, overflowByKey]);

  const handleSelectKey = useCallback(
    (key: string) => {
      if (key.startsWith('host:')) {
        const id = hostByKey.get(key)?.hostIds?.[0];
        if (id !== undefined) onSelectNode(id);
        return;
      }
      const comp = compByKey.get(key);
      if (comp && comp.node_ids.length > 0) {
        onSelectNode(comp.node_ids[0]);
      }
    },
    [compByKey, hostByKey, onSelectNode],
  );

  const toggleSystemExpand = useCallback(
    (sysId: string) => {
      setExpandedOverrides(prev => {
        const next = new Map(prev);
        next.set(sysId, !effectiveExpanded.has(sysId));
        return next;
      });
    },
    [effectiveExpanded],
  );

  const adjustZoom = (factor: number) => {
    setTransform(prev => {
      const nextZoom = Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, prev.zoom * factor));
      if (nextZoom === prev.zoom) return prev;
      const cx = viewport.w / 2;
      const cy = viewport.h / 2;
      const ratio = nextZoom / prev.zoom;
      return {
        zoom: nextZoom,
        x: Math.round(cx - (cx - prev.x) * ratio),
        y: Math.round(cy - (cy - prev.y) * ratio),
      };
    });
  };

  const handleWheel = (e: ReactWheelEvent<HTMLDivElement>) => {
    const el = stageRef.current;
    if (!el) return;
    const rect = el.getBoundingClientRect();
    const px = e.clientX - rect.left;
    const py = e.clientY - rect.top;
    const factor = e.deltaY < 0 ? 1.1 : 0.91;
    setTransform(prev => {
      const nextZoom = Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, prev.zoom * factor));
      if (nextZoom === prev.zoom) return prev;
      const ratio = nextZoom / prev.zoom;
      return {
        zoom: nextZoom,
        x: Math.round(px - (px - prev.x) * ratio),
        y: Math.round(py - (py - prev.y) * ratio),
      };
    });
  };

  const handlePointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (e.button !== 0 || (e.target as Element).closest('button')) return;
    panRef.current = {
      startX: e.clientX,
      startY: e.clientY,
      origX: transform.x,
      origY: transform.y,
    };
  };

  const handlePointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const rect = stageRef.current?.getBoundingClientRect();
    if (rect) {
      setPointerPos({ x: e.clientX - rect.left, y: e.clientY - rect.top });
    }
    const pan = panRef.current;
    if (!pan) return;
    if (!e.currentTarget.hasPointerCapture(e.pointerId)) {
      if (Math.hypot(e.clientX - pan.startX, e.clientY - pan.startY) < 4) return;
      e.currentTarget.setPointerCapture(e.pointerId);
    }
    setTransform(prev => ({
      ...prev,
      x: pan.origX + (e.clientX - pan.startX),
      y: pan.origY + (e.clientY - pan.startY),
    }));
  };

  const handlePointerUp = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (!panRef.current) return;
    panRef.current = null;
    if (e.currentTarget.hasPointerCapture(e.pointerId)) {
      e.currentTarget.releasePointerCapture(e.pointerId);
    }
  };

  // Summarize abnormal components and links, excluding orphans.
  const healthSummary = useMemo(
    () =>
      summarizeMapHealth(
        map.components.filter(c => !orphanKeys.has(c.key)),
        map.links.filter(l => !orphanKeys.has(l.from) && !orphanKeys.has(l.to)),
        map.coverage,
      ),
    [map.components, map.links, map.coverage, orphanKeys],
  );
  const summaryFocusKey = healthSummary.primaryCompKey
    ?? (healthSummary.primaryLink
      ? (compByKey.has(healthSummary.primaryLink.to) ? healthSummary.primaryLink.to : healthSummary.primaryLink.from)
      : null);
  const summaryFocusName = healthSummary.primaryCompName
    ?? (healthSummary.primaryLink
      ? `${compByKey.get(healthSummary.primaryLink.from)?.name ?? healthSummary.primaryLink.from} → ${compByKey.get(healthSummary.primaryLink.to)?.name ?? healthSummary.primaryLink.to}`
      : null);

  // Hover / keyboard-focus tooltip summary.
  const activeKey = hoveredKey ?? focusedKey;
  const tooltipInfo = useMemo(() => {
    if (!activeKey) return null;
    const overflowEntry = overflowByKey.get(activeKey);
    if (overflowEntry) {
      return {
        kind: 'overflow' as const,
        title: overflowEntry.title,
        members: overflowEntry.members,
        rect: overflowEntry.rect,
      };
    }
    if (activeKey.startsWith('link:')) {
      const link = linkById.get(activeKey.slice('link:'.length));
      if (!link) return null;
      const fromName = arch.model.fullNames?.get(link.from) || blockByKey.get(link.from)?.label || labels.usersLabel;
      const toName = arch.model.fullNames?.get(link.to) || blockByKey.get(link.to)?.label || link.to;
      const viaLines = link.via.slice(0, 8).map(v => ({
        from: arch.model.fullNames?.get(v.from) ?? compByKey.get(v.from)?.name ?? (v.from.startsWith('users:') ? labels.usersLabel : v.from),
        to: arch.model.fullNames?.get(v.to) ?? compByKey.get(v.to)?.name ?? v.to,
      }));
      return { kind: 'link' as const, link, fromName, toName, viaLines };
    }
    if (activeKey.startsWith('host:')) {
      const host = hostByKey.get(activeKey);
      return host ? { kind: 'host' as const, name: host.label, count: host.count ?? 0 } : null;
    }
    const comp = compByKey.get(activeKey);
    if (comp) {
      const relatedLinks = arch.model.links.filter(l =>
        l.via.some(v => v.from === activeKey || v.to === activeKey),
      );
      return { kind: 'comp' as const, comp, relatedLinks };
    }
    const blk = blockByKey.get(activeKey);
    if (blk && blk.kind === 'system') {
      return { kind: 'system' as const, block: blk };
    }
    return null;
  }, [activeKey, overflowByKey, linkById, blockByKey, compByKey, hostByKey, arch.model, labels.usersLabel]);

  const currentScopeLabel =
    selectedSystem === 'all'
      ? t('arch.exportGlobal')
      : (map.systems.find(s => s.id === selectedSystem)?.name ?? t('arch.exportGlobal'));
  const exportMounted = useKept(exportOpen || null);

  return (
    <ArchLabelsContext.Provider value={labels}>
      <div className="picus-arch flex h-full min-h-[420px] w-full min-w-0 flex-col overflow-hidden">
        {/* Toolbar */}
        <div className="flex flex-wrap items-center gap-2 border-b border-line bg-panel px-4 py-2.5">
          <SystemPicker systems={map.systems} value={selectedSystem} onChange={setSelectedSystem} />

          {showStatus && summaryFocusKey && summaryFocusName ? (
            <HealthFocus summary={healthSummary} name={summaryFocusName} onClick={() => handleSelectKey(summaryFocusKey)} />
          ) : showStatus ? (
            <span className="inline-flex h-8 items-center gap-1.5 px-1.5 text-xs text-muted">
              <span aria-hidden className={healthSummary.tone === 'ok' ? 'flow-dot-ok' : 'flow-dot-unknown'} />
              <span>{t('map.summaryNoIssues')}</span>
            </span>
          ) : null}

          <CoveragePopover view="arch" coverage={map.coverage} components={map.components} onSelect={handleSelectKey} />

          {arch.model.orphanCount > 0 && (
            <span className="text-xs text-muted">{labels.orphanCount(arch.model.orphanCount)}</span>
          )}

          <div className="ml-auto flex flex-wrap items-center gap-2">
            <Popover>
              <PopoverTrigger asChild>
                <Button variant="secondary">
                  <SlidersHorizontal size={13} aria-hidden />
                  <span className="max-sm:sr-only">{t('filter.displayOptions')}</span>
                </Button>
              </PopoverTrigger>
              <PopoverContent align="end" className="w-56 space-y-2.5 p-3">
                <div className="flex items-center justify-between gap-2 text-[13px] text-fg">
                  <label htmlFor={statusSwitchId} className="cursor-pointer select-none">
                    {t('arch.showStatus')}
                  </label>
                  <Switch id={statusSwitchId} checked={showStatus} onCheckedChange={setShowStatus} />
                </div>
                <div className="flex items-center justify-between gap-2 text-[13px] text-fg">
                  <label htmlFor={protoSwitchId} className="cursor-pointer select-none">
                    {t('arch.showProtocols')}
                  </label>
                  <Switch id={protoSwitchId} checked={showProtocols} onCheckedChange={setShowProtocols} />
                </div>
              </PopoverContent>
            </Popover>

            <Button variant="secondary" onClick={() => setExportOpen(true)}>
              <Download size={14} aria-hidden />
              <span>{t('arch.export')}</span>
            </Button>
          </div>
        </div>

        {/* Canvas stage */}
        <div
          ref={stageRef}
          className="arch-stage relative min-h-0 flex-1 overflow-hidden select-none"
          onWheel={handleWheel}
          onPointerDown={handlePointerDown}
          onPointerMove={handlePointerMove}
          onPointerUp={handlePointerUp}
          onPointerCancel={handlePointerUp}
          onPointerLeave={e => {
            if (!e.currentTarget.hasPointerCapture(e.pointerId)) panRef.current = null;
          }}
          onDoubleClick={e => {
            const sysEl = (e.target as Element).closest('[data-arch-system]');
            const sysId = sysEl?.getAttribute('data-arch-system');
            if (sysId) toggleSystemExpand(sysId);
          }}
        >
          {arch.model.blocks.length === 0 && arch.model.bands.length === 0 ? (
            <div className="flex h-full items-center justify-center p-6">
              <EmptyState
                title={t('arch.emptyTitle')}
                action={
                  selectedSystem !== 'all' ? (
                    <Button size="sm" onClick={() => setSelectedSystem('all')}>
                      {t('arch.showGlobal')}
                    </Button>
                  ) : undefined
                }
              >
                {selectedSystem !== 'all' ? t('arch.emptyAppHint') : undefined}
              </EmptyState>
            </div>
          ) : (
            <div
              style={{
                transform: `translate(${transform.x}px, ${transform.y}px) scale(${transform.zoom})`,
                transformOrigin: '0 0',
                width: arch.width,
                height: arch.height,
              }}
            >
              <ArchSvg
                arch={arch}
                edgeSelection={edgeSelection}
                theme="screen"
                showStatus={showStatus}
                showProtocols={showProtocols}
                highlight={highlight}
                focusedKey={focusedKey}
                overflowTooltipId={overflowTooltipId}
                onHover={setHoveredKey}
                onFocusKey={setFocusedKey}
                onSelect={handleSelectKey}
              />
            </div>
          )}

          {/* Hover / Focus Tooltip */}
          {tooltipInfo && (() => {
            const overflowPreview = tooltipInfo.kind === 'overflow'
              ? sliceOverflowPreview(tooltipInfo.members)
              : null;
            const tooltipStyle: { left: number; top?: number; bottom?: number } = (() => {
              if (tooltipInfo.kind !== 'overflow') {
                return {
                  left: Math.min(pointerPos.x + 14, Math.max(8, (viewport.w || 900) - 336)),
                  top: pointerPos.y + 14,
                };
              }
              const r = tooltipInfo.rect;
              const chipCenterX = transform.x + (r.x + r.w / 2) * transform.zoom;
              const chipTopY = transform.y + r.y * transform.zoom;
              const chipBottomY = transform.y + (r.y + r.h) * transform.zoom;
              const left = Math.max(8, Math.min(Math.round(chipCenterX - 120), Math.max(8, (viewport.w || 900) - 272)));
              if (viewport.h > 0 && chipBottomY + 260 > viewport.h && chipTopY > 180) {
                return { left, bottom: Math.max(8, Math.round(viewport.h - chipTopY + 8)) };
              }
              return { left, top: Math.max(8, Math.round(chipBottomY + 8)) };
            })();

            return (
              <div
                id={tooltipInfo.kind === 'overflow' ? overflowTooltipId : undefined}
                role="tooltip"
                className="pointer-events-none absolute z-40 w-max max-w-[320px] rounded-lg border border-line-strong bg-panel px-3 py-2 shadow-float [overflow-wrap:anywhere]"
                style={tooltipStyle}
              >
                {tooltipInfo.kind === 'overflow' && overflowPreview ? (
                  <div className="flex min-w-[200px] max-w-[260px] flex-col gap-1.5">
                    <div className="flex items-center justify-between gap-3">
                      <span className="truncate text-xs font-semibold text-fg">{tooltipInfo.title}</span>
                      <span className="shrink-0 text-[11px] tabular-nums text-dim">
                        {t('arch.foldedMembers', { count: tooltipInfo.members.length })}
                      </span>
                    </div>
                    <ul className="m-0 flex list-none flex-col gap-1 border-t border-line pt-1.5 p-0">
                      {overflowPreview.visible.map(member => (
                        <li key={member.key} className="flex items-center gap-2">
                          <span
                            aria-hidden
                            data-status-shape={statusDotShape(member.status)}
                            className={`shrink-0 ${statusDotClass(member.status)}`}
                          />
                          <span className="min-w-0 flex-1 truncate font-mono text-xs text-fg">
                            {arch.model.fullNames?.get(member.key) ?? member.label}
                          </span>
                          <span className="sr-only">{t(`status.${member.status}`)}</span>
                        </li>
                      ))}
                    </ul>
                    {overflowPreview.remaining > 0 && (
                      <p className="m-0 border-t border-line pt-1 text-[11px] tabular-nums text-muted">
                        {t('arch.moreOverflow', { count: overflowPreview.remaining })}
                      </p>
                    )}
                  </div>
                ) : tooltipInfo.kind === 'link' ? (
                  <div className="flex flex-col gap-1">
                    <p className="font-mono text-xs font-semibold text-fg">
                      {tooltipInfo.fromName} → {tooltipInfo.toName}
                    </p>
                    <p className="text-[11px] text-muted">
                      {t(`map.edgeEvidence.${tooltipInfo.link.evidence}`)}
                      {tooltipInfo.link.protocol ? ` · ${tooltipInfo.link.protocol}` : ''}
                    </p>
                    {tooltipInfo.viaLines.length > 0 && (
                      <ul className="m-0 flex list-none flex-col gap-0.5 border-t border-line pt-1 p-0 font-mono text-[11px] text-dim">
                        {tooltipInfo.viaLines.map((v, i) => (
                          <li key={i}>{v.from} → {v.to}</li>
                        ))}
                        {tooltipInfo.link.via.length > tooltipInfo.viaLines.length && (
                          <li>+{tooltipInfo.link.via.length - tooltipInfo.viaLines.length}</li>
                        )}
                      </ul>
                    )}
                  </div>
                ) : tooltipInfo.kind === 'host' ? (
                  <div className="flex flex-col gap-0.5">
                    <p className="font-mono text-xs font-semibold text-fg">{tooltipInfo.name}</p>
                    <p className="text-[11px] text-muted">
                      {t('arch.hostComponents', { count: tooltipInfo.count })}
                    </p>
                  </div>
                ) : tooltipInfo.kind === 'system' ? (
                  <div className="flex flex-col gap-0.5">
                    <p className="text-xs font-semibold text-fg">
                      {tooltipInfo.block.label} · {tooltipInfo.block.instances ?? 0}
                    </p>
                    <p className="text-[11px] text-dim">{t('arch.expandHint')}</p>
                  </div>
                ) : tooltipInfo.kind === 'comp' ? (
                  <div className="flex flex-col gap-1">
                    <div className="flex items-center justify-between gap-3">
                      <span className="min-w-0 font-mono text-xs font-semibold text-fg">{tooltipInfo.comp.fullName ?? tooltipInfo.comp.name}</span>
                      <span className="shrink-0 text-[11px] text-muted">{t(`status.${tooltipInfo.comp.status}`)}</span>
                    </div>
                    {tooltipInfo.comp.reason && (
                      <p className="text-[11px] text-muted">
                        {reasonText(tooltipInfo.comp.reason)}
                      </p>
                    )}
                    {tooltipInfo.relatedLinks.length > 0 && (
                      <p className="text-[11px] text-dim">
                        {t('arch.hoverChipRelations', {
                          targets: tooltipInfo.relatedLinks
                            .map(l => blockByKey.get(l.to)?.label ?? l.to)
                            .slice(0, 5)
                            .join(', '),
                        })}
                      </p>
                    )}
                  </div>
                ) : null}
              </div>
            );
          })()}

          {/* Legend & Zoom Controls */}
          <div ref={controlsRef} className="absolute bottom-4 right-4 z-20 flex items-center gap-2">
            <MapLegend view="arch" hosts={map.hosts} />
            <MapZoom onZoomOut={() => adjustZoom(1 / 1.15)} onFit={() => fitToViewport()} onZoomIn={() => adjustZoom(1.15)} />
          </div>
        </div>

        {exportMounted && (
          <Suspense fallback={null}>
            <ArchExportDialog
              open={exportOpen}
              onOpenChange={setExportOpen}
              map={map}
              selectedSystem={selectedSystem}
              scopeLabel={currentScopeLabel}
              initialStatus={showStatus}
              initialProtocols={showProtocols}
            />
          </Suspense>
        )}
      </div>
    </ArchLabelsContext.Provider>
  );
}
