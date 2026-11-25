import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown, Download, FileCode2, FileImage, Maximize2, Minus, Plus, Shapes } from 'lucide-react';
import {
  Button,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
  Switch,
  toast,
} from '../../../ui';
import type { NodeKind } from '../api';
import { useCatalog } from '../catalog';
import { iconForKey, iconOf } from '../icons';
import type { ArchComponent, ArchTierKey, ArchView } from './api';
import {
  buildArchFilename,
  exportDrawio,
  exportPng,
  exportSvg,
  triggerDownload,
  type ArchExportOptions,
} from './export';
import {
  ARCH_LABEL_W,
  estimateTextWidth,
  formatArchHosts,
  formatArchRps,
  layoutArchitecture,
  type ArchBox,
  type ArchLayout,
} from './layout';

export interface ArchDiagramProps {
  view: ArchView;
  appName: string | null;
  selectedId?: number | null;
  onSelect?: (id: number) => void;
}

const MIN_ZOOM = 0.3;
const MAX_ZOOM = 2.0;

/**
 * The architecture view of the topology page (?view=arch): the diagram drawn from layoutArchitecture
 * as SVG, showing tier-level summary arrows by default and expanding direct upstream/downstream
 * component links through inter-tier gaps when hovering or selecting a component.
 */
export function ArchDiagram({ view, appName, selectedId = null, onSelect }: ArchDiagramProps) {
  const { t } = useTranslation('topology');
  // Ensures catalog-backed icon lookup re-renders once the catalog finishes loading.
  useCatalog();

  const statusSwitchId = useId();
  const exportLinksSwitchId = useId();
  const stageRef = useRef<HTMLDivElement>(null);
  const [viewport, setViewport] = useState<{ w: number; h: number }>({ w: 0, h: 0 });
  const [showStatus, setShowStatus] = useState(true);
  const [exportComponentLinks, setExportComponentLinks] = useState(false);
  const [exporting, setExporting] = useState(false);
  const [hoveredKey, setHoveredKey] = useState<string | null>(null);
  const [clickedKey, setClickedKey] = useState<string | null>(null);
  const [transform, setTransform] = useState<{ x: number; y: number; zoom: number }>({ x: 0, y: 0, zoom: 1 });
  const panRef = useRef<{ startX: number; startY: number; origX: number; origY: number; moved: boolean } | null>(null);

  useEffect(() => {
    const el = stageRef.current;
    if (!el) return;
    const update = () => {
      const rect = el.getBoundingClientRect();
      if (rect.width > 0 && rect.height > 0) {
        setViewport({ w: rect.width, h: rect.height });
      }
    };
    update();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(update);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  const basePlan = useMemo<{ layout: ArchLayout; inputWidth: number }>(() => {
    const baseWidth = Math.max(720, Math.round(viewport.w || 1200));
    const first = layoutArchitecture(view, baseWidth);
    if (viewport.w > 0 && viewport.h > 0 && first.height > viewport.h) {
      const neededW = Math.min(
        Math.round(baseWidth * 1.5),
        Math.round(first.width * (first.height / viewport.h)),
      );
      if (neededW > baseWidth + 40) {
        const wider = layoutArchitecture(view, neededW);
        const firstZoom = Math.min(1, viewport.w / first.width, viewport.h / first.height);
        const widerZoom = Math.min(1, viewport.w / wider.width, viewport.h / wider.height);
        if (widerZoom >= firstZoom) {
          return { layout: wider, inputWidth: neededW };
        }
      }
    }
    return { layout: first, inputWidth: baseWidth };
  }, [view, viewport.w, viewport.h]);

  const lookups = useMemo(() => {
    const compByKey = new Map<string, ArchComponent>();
    const tierByBoxKey = new Map<string, ArchTierKey>();
    const groupTitleByBoxKey = new Map<string, string>();
    for (const tier of view.tiers) {
      tierByBoxKey.set(`tier:${tier.key}`, tier.key);
      for (const group of tier.groups) {
        groupTitleByBoxKey.set(`group:${group.key}`, group.title);
        for (const comp of group.components) {
          compByKey.set(comp.key, comp);
        }
      }
    }
    return { compByKey, tierByBoxKey, groupTitleByBoxKey };
  }, [view]);

  const selectedKey = useMemo(() => {
    if (selectedId === null) return null;
    if (clickedKey && lookups.compByKey.get(clickedKey)?.node_ids.includes(selectedId)) return clickedKey;
    // A node selected outside the diagram may occur on several cards.
    let key: string | null = null;
    for (const comp of lookups.compByKey.values()) {
      if (comp.node_ids.includes(selectedId) && (key === null || comp.key < key)) key = comp.key;
    }
    return key;
  }, [selectedId, clickedKey, lookups.compByKey]);

  const focusedKey = hoveredKey ?? selectedKey;

  const layout = useMemo(
    () => (focusedKey ? layoutArchitecture(view, basePlan.inputWidth, { focusKey: focusedKey }) : basePlan.layout),
    [view, basePlan, focusedKey],
  );

  const fitToViewport = useCallback(
    (targetLayout = basePlan.layout, targetVp = viewport) => {
      if (targetLayout.width <= 0 || targetLayout.height <= 0 || targetVp.w <= 0 || targetVp.h <= 0) {
        setTransform({ x: 0, y: 0, zoom: 1 });
        return;
      }
      const sx = targetVp.w / targetLayout.width;
      const sy = targetVp.h / targetLayout.height;
      const zoom = Math.max(MIN_ZOOM, Math.min(1, sx, sy));
      const x = Math.round((targetVp.w - targetLayout.width * zoom) / 2);
      const y = Math.max(0, Math.round((targetVp.h - targetLayout.height * zoom) / 2));
      setTransform({ x, y, zoom });
    },
    [basePlan.layout, viewport],
  );

  // Re-fit when the diagram content or app scope changes so the first screen fills the canvas cleanly.
  const viewKey = useMemo(
    () =>
      `${view.app?.id ?? 'all'}:${view.tiers.map(tier => `${tier.key}:${tier.groups.reduce((n, g) => n + g.components.length, 0)}`).join(',')}:${view.links.length}`,
    [view],
  );
  const lastFittedKey = useRef<string>('');
  useEffect(() => {
    if (lastFittedKey.current !== viewKey && viewport.w > 0 && viewport.h > 0 && basePlan.layout.width > 0) {
      lastFittedKey.current = viewKey;
      fitToViewport(basePlan.layout, viewport);
    }
  }, [viewKey, basePlan.layout, viewport, fitToViewport]);

  const connectedKeys = useMemo(() => {
    if (!focusedKey) return null;
    const set = new Set<string>([focusedKey]);
    for (const route of layout.routes) {
      if (route.link.from === focusedKey) set.add(route.link.to);
      if (route.link.to === focusedKey) set.add(route.link.from);
    }
    return set;
  }, [focusedKey, layout.routes]);

  const counts = useMemo(() => {
    let bad = 0;
    let warn = 0;
    for (const c of lookups.compByKey.values()) {
      if (c.status === 'bad') bad += 1;
      else if (c.status === 'warn') warn += 1;
    }
    return {
      components: lookups.compByKey.size,
      links: basePlan.layout.totalLinks,
      bad,
      warn,
    };
  }, [lookups.compByKey, basePlan.layout.totalLinks]);

  const tierLabels = useMemo<Record<ArchTierKey, string>>(
    () => ({
      entry: t('arch.tiers.entry'),
      access: t('arch.tiers.access'),
      app: t('arch.tiers.app'),
      middleware: t('arch.tiers.middleware'),
      data: t('arch.tiers.data'),
      observability: t('arch.tiers.observability'),
      infra: t('arch.tiers.infra'),
    }),
    [t],
  );

  const formatHostsLabel = useCallback(
    (hosts: string[]) =>
      formatArchHosts(hosts, (shown, count) => t('arch.hostsMore', { hosts: shown, count })),
    [t],
  );

  const handleExport = async (format: 'svg' | 'png' | 'drawio') => {
    if (exporting) return;
    setExporting(true);
    try {
      const scope = appName || view.app?.name || t('arch.exportGlobal');
      const title = t('arch.exportTitle', { scope });
      const filename = buildArchFilename(t('arch.exportFilePrefix'), scope, format);
      const exportWidth = Math.max(1200, basePlan.layout.width);
      const exportLayout = layoutArchitecture(view, exportWidth, {
        includeComponentLinks: exportComponentLinks,
      });
      const exportOpts: ArchExportOptions = {
        title,
        showStatus,
        tierLabels,
        formatHosts: formatHostsLabel,
        formatTierCalls: count => t('arch.tierCalls', { count }),
      };

      if (format === 'svg') {
        const svg = exportSvg(view, exportLayout, exportOpts);
        triggerDownload(new Blob([svg], { type: 'image/svg+xml;charset=utf-8' }), filename);
        toast({ title: t('arch.exportSuccess', { format: 'SVG' }), tone: 'ok' });
      } else if (format === 'png') {
        const svg = exportSvg(view, exportLayout, exportOpts);
        const png = await exportPng(svg, 2);
        triggerDownload(png, filename);
        toast({ title: t('arch.exportSuccess', { format: 'PNG' }), tone: 'ok' });
      } else {
        const xml = exportDrawio(view, exportLayout, exportOpts);
        triggerDownload(new Blob([xml], { type: 'application/xml;charset=utf-8' }), filename);
        toast({ title: t('arch.exportSuccess', { format: 'draw.io' }), tone: 'ok' });
      }
    } catch {
      toast({ title: t('arch.exportFailed'), tone: 'bad' });
    } finally {
      setExporting(false);
    }
  };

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

  const handleWheel = (event: React.WheelEvent<HTMLDivElement>) => {
    event.preventDefault();
    const el = stageRef.current;
    if (!el) return;
    const rect = el.getBoundingClientRect();
    const px = event.clientX - rect.left;
    const py = event.clientY - rect.top;
    const factor = event.deltaY < 0 ? 1.1 : 0.91;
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

  const handlePointerDown = (event: React.PointerEvent<HTMLDivElement>) => {
    if (event.button !== 0) return;
    if ((event.target as Element).closest('[data-arch-card]')) return;
    panRef.current = {
      startX: event.clientX,
      startY: event.clientY,
      origX: transform.x,
      origY: transform.y,
      moved: false,
    };
    event.currentTarget.setPointerCapture(event.pointerId);
  };

  const handlePointerMove = (event: React.PointerEvent<HTMLDivElement>) => {
    const pan = panRef.current;
    if (!pan) return;
    const dx = event.clientX - pan.startX;
    const dy = event.clientY - pan.startY;
    if (Math.abs(dx) > 3 || Math.abs(dy) > 3) pan.moved = true;
    setTransform(prev => ({ ...prev, x: pan.origX + dx, y: pan.origY + dy }));
  };

  const handlePointerUp = (event: React.PointerEvent<HTMLDivElement>) => {
    if (!panRef.current) return;
    panRef.current = null;
    if (event.currentTarget.hasPointerCapture(event.pointerId)) {
      event.currentTarget.releasePointerCapture(event.pointerId);
    }
  };

  const renderTierBox = (box: ArchBox) => {
    const tierKey = lookups.tierByBoxKey.get(box.key) ?? 'middleware';
    const label = tierLabels[tierKey];
    return (
      <g key={box.key} className={`arch-tier arch-tier-${tierKey}`}>
        <rect className="arch-tier-bg" x={box.x} y={box.y} width={box.w} height={box.h} rx={12} />
        <rect className="arch-tier-bar" x={box.x} y={box.y} width={4} height={box.h} rx={2} />
        <text className="arch-tier-label" x={box.x + 18} y={box.y + box.h / 2 + 4}>
          {label}
        </text>
        <line
          className="arch-tier-divider"
          x1={box.x + ARCH_LABEL_W}
          y1={box.y + 10}
          x2={box.x + ARCH_LABEL_W}
          y2={box.y + box.h - 10}
        />
      </g>
    );
  };

  const renderGroupBox = (box: ArchBox) => {
    const title = lookups.groupTitleByBoxKey.get(box.key) ?? '';
    return (
      <g key={box.key}>
        <rect className="arch-group-bg" x={box.x} y={box.y} width={box.w} height={box.h} rx={10} />
        {title && (
          <text className="arch-group-title" x={box.x + 12} y={box.y + 19}>
            {title}
          </text>
        )}
      </g>
    );
  };

  const renderComponentBox = (box: ArchBox) => {
    const comp = lookups.compByKey.get(box.key);
    if (!comp) return null;
    const Icon = comp.icon
      ? iconForKey(comp.icon)
      : iconOf(comp.kind as NodeKind, comp.family);
    const hostsLine = formatHostsLabel(comp.hosts);
    const hasHosts = hostsLine.length > 0;
    const iconX = box.x + 11;
    const iconY = hasHosts ? box.y + 10 : box.y + Math.round((box.h - 28) / 2);
    const textX = iconX + 28 + 10;
    const titleY = hasHosts ? box.y + 23 : box.y + Math.round(box.h / 2) + 4.5;

    const isSelected = selectedKey === comp.key;
    const isHovered = hoveredKey === comp.key;
    const isConnected = connectedKeys ? connectedKeys.has(comp.key) : true;
    const statusCls =
      showStatus && comp.status === 'bad'
        ? 'arch-card-bad'
        : showStatus && comp.status === 'warn'
          ? 'arch-card-warn'
          : '';
    const stateCls = [
      'arch-card',
      statusCls,
      isSelected ? 'arch-card-selected' : '',
      isHovered ? 'arch-card-active' : '',
      focusedKey && !isConnected ? 'arch-card-dim' : '',
    ]
      .filter(Boolean)
      .join(' ');

    const countText = comp.instances > 1 ? `×${comp.instances}` : '';
    const countW = countText ? Math.max(26, estimateTextWidth(countText, 11) + 8) : 0;
    const countX = box.x + box.w - 10 - countW;
    const countY = titleY - 12;
    const canSelect = comp.node_ids.length > 0 && Boolean(onSelect);
    const selectCard = () => {
      setClickedKey(comp.key);
      onSelect?.(comp.node_ids[0]);
    };
    const fullTooltip = [
      comp.name,
      comp.instances > 1 ? `×${comp.instances}` : '',
      comp.hosts.length > 0 ? comp.hosts.join(', ') : '',
    ]
      .filter(Boolean)
      .join(' · ');

    return (
      <g
        key={box.key}
        data-arch-card=""
        role={canSelect ? 'button' : undefined}
        tabIndex={canSelect ? 0 : undefined}
        aria-label={canSelect ? comp.name : undefined}
        className={stateCls}
        onMouseEnter={() => setHoveredKey(comp.key)}
        onMouseLeave={() => setHoveredKey(prev => (prev === comp.key ? null : prev))}
        onClick={canSelect ? selectCard : undefined}
        onKeyDown={e => {
          if (canSelect && (e.key === 'Enter' || e.key === ' ')) {
            e.preventDefault();
            selectCard();
          }
        }}
      >
        <title>{fullTooltip}</title>
        <rect className="arch-card-bg" x={box.x} y={box.y} width={box.w} height={box.h} rx={9} />
        <rect className="arch-icon-bg" x={iconX} y={iconY} width={28} height={28} rx={7} />
        <Icon className="arch-icon-fg" x={iconX + 6.5} y={iconY + 6.5} width={15} height={15} />
        <text className="arch-name" x={textX} y={titleY}>
          {comp.name}
        </text>
        {countText && (
          <>
            <rect className="arch-count-bg" x={countX} y={countY} width={countW} height={17} rx={8.5} />
            <text className="arch-count-fg" x={countX + countW / 2} y={countY + 12} textAnchor="middle">
              {countText}
            </text>
          </>
        )}
        {hasHosts && (
          <text className="arch-hosts" x={textX} y={box.y + 42}>
            {hostsLine}
          </text>
        )}
      </g>
    );
  };

  return (
    <div className="arch-canvas flex h-full w-full flex-col">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-panel-2 px-5 py-2">
        <div className="flex flex-wrap items-center gap-3 text-xs text-muted">
          <span>{t('arch.counts', { components: counts.components, links: counts.links })}</span>
          {showStatus && counts.bad > 0 && (
            <span className="inline-flex items-center gap-1.5 text-bad-text">
              <span aria-hidden className="size-1.5 rounded-full bg-bad" />
              {t('arch.badCount', { count: counts.bad })}
            </span>
          )}
          {showStatus && counts.warn > 0 && (
            <span className="inline-flex items-center gap-1.5 text-warn">
              <span aria-hidden className="size-1.5 rounded-full bg-warn" />
              {t('arch.warnCount', { count: counts.warn })}
            </span>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-3">
          <span className="inline-flex items-center gap-2 text-[13px] text-fg">
            <Switch id={statusSwitchId} checked={showStatus} onCheckedChange={setShowStatus} />
            <label htmlFor={statusSwitchId} className="cursor-pointer select-none whitespace-nowrap">
              {t('arch.showStatus')}
            </label>
          </span>

          <span className="inline-flex items-center gap-2 text-[13px] text-fg">
            <Switch
              id={exportLinksSwitchId}
              checked={exportComponentLinks}
              onCheckedChange={setExportComponentLinks}
            />
            <label htmlFor={exportLinksSwitchId} className="cursor-pointer select-none whitespace-nowrap">
              {t('arch.exportIncludeLinks')}
            </label>
          </span>

          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button size="sm" variant="secondary" disabled={exporting}>
                <Download size={14} aria-hidden />
                <span>{t('arch.export')}</span>
                <ChevronDown size={13} aria-hidden />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-52">
              <DropdownMenuItem onSelect={() => void handleExport('svg')}>
                <FileCode2 size={14} aria-hidden className="text-muted" />
                <span>{t('arch.exportSvg')}</span>
              </DropdownMenuItem>
              <DropdownMenuItem onSelect={() => void handleExport('png')}>
                <FileImage size={14} aria-hidden className="text-muted" />
                <span>{t('arch.exportPng')}</span>
              </DropdownMenuItem>
              <DropdownMenuItem onSelect={() => void handleExport('drawio')}>
                <Shapes size={14} aria-hidden className="text-muted" />
                <span>{t('arch.exportDrawio')}</span>
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </div>

      <div
        ref={stageRef}
        className="arch-stage relative min-h-0 flex-1 overflow-hidden select-none"
        onWheel={handleWheel}
        onPointerDown={handlePointerDown}
        onPointerMove={handlePointerMove}
        onPointerUp={handlePointerUp}
        onPointerCancel={handlePointerUp}
      >
        <svg
          className="h-full w-full"
          role="img"
          aria-label={t('arch.diagramLabel')}
        >
          <g transform={`translate(${transform.x},${transform.y}) scale(${transform.zoom})`}>
            {layout.boxes.filter(b => b.kind === 'tier').map(renderTierBox)}
            {layout.boxes.filter(b => b.kind === 'group').map(renderGroupBox)}

            {layout.tierRoutes.map(tr => {
              const statusCls =
                showStatus && tr.status === 'bad'
                  ? 'arch-link-bad'
                  : showStatus && tr.status === 'warn'
                    ? 'arch-link-warn'
                    : '';
              const linkCls = [
                'arch-link',
                statusCls,
                focusedKey ? 'arch-link-dim' : '',
              ]
                .filter(Boolean)
                .join(' ');
              const callsText = t('arch.tierCalls', { count: tr.count });
              const pillW = Math.max(54, estimateTextWidth(callsText, 10.5) + 12);

              return (
                <g key={`${tr.fromTier}>${tr.toTier}`} className={linkCls}>
                  <title>{`${tierLabels[tr.fromTier]} → ${tierLabels[tr.toTier]} · ${callsText}`}</title>
                  <circle className="arch-link-arrow" cx={tr.origin.x} cy={tr.origin.y} r={3} />
                  <path className="arch-link-path" d={tr.path} />
                  <path className="arch-link-arrow" d={tr.arrow} />
                  <rect
                    className="arch-pill-bg"
                    x={tr.label.x - pillW / 2}
                    y={tr.label.y - 10}
                    width={pillW}
                    height={20}
                    rx={10}
                  />
                  <text
                    className="arch-pill-text"
                    x={tr.label.x}
                    y={tr.label.y + 3.5}
                    textAnchor="middle"
                  >
                    {callsText}
                  </text>
                </g>
              );
            })}

            {layout.boxes
              .filter(b => b.kind === 'component')
              .map(renderComponentBox)}

            {layout.routes.length > 0 && (
              <g pointerEvents="none">
                {layout.routes.map((route, idx) => {
                  const statusCls =
                    showStatus && route.link.status === 'bad'
                      ? 'arch-link-bad'
                      : showStatus && route.link.status === 'warn'
                        ? 'arch-link-warn'
                        : '';
                  const linkCls = ['arch-link', 'arch-link-active', statusCls]
                    .filter(Boolean)
                    .join(' ');
                  const rpsText =
                    route.label && route.link.rps !== undefined ? formatArchRps(route.link.rps) : '';
                  const pillW = rpsText ? Math.max(36, estimateTextWidth(rpsText, 10) + 10) : 0;

                  return (
                    <g key={`${route.link.from}>${route.link.to}:${idx}`} className={linkCls}>
                      <path className="arch-link-path" d={route.path} />
                      <path className="arch-link-arrow" d={route.arrow} />
                      {route.label && rpsText && (
                        <g>
                          <rect
                            className="arch-pill-bg"
                            x={route.label.x - pillW / 2}
                            y={route.label.y - 9}
                            width={pillW}
                            height={18}
                            rx={9}
                          />
                          <text
                            className="arch-pill-text"
                            x={route.label.x}
                            y={route.label.y + 3.5}
                            textAnchor="middle"
                          >
                            {rpsText}
                          </text>
                        </g>
                      )}
                    </g>
                  );
                })}
              </g>
            )}
          </g>
        </svg>

        <div className="absolute bottom-3 right-3 flex items-center gap-1 rounded-lg border border-line bg-panel/90 p-1 shadow-sm backdrop-blur-xs">
          <button
            type="button"
            onClick={() => adjustZoom(1 / 1.15)}
            aria-label={t('canvas.zoomOut')}
            title={t('canvas.zoomOut')}
            className="motion-fast grid size-7 place-items-center rounded-md text-muted transition-colors hover:bg-panel-2 hover:text-fg"
          >
            <Minus size={14} aria-hidden />
          </button>
          <button
            type="button"
            onClick={() => fitToViewport()}
            aria-label={t('canvas.fit')}
            title={t('canvas.fit')}
            className="motion-fast grid size-7 place-items-center rounded-md text-muted transition-colors hover:bg-panel-2 hover:text-fg"
          >
            <Maximize2 size={13} aria-hidden />
          </button>
          <button
            type="button"
            onClick={() => adjustZoom(1.15)}
            aria-label={t('canvas.zoomIn')}
            title={t('canvas.zoomIn')}
            className="motion-fast grid size-7 place-items-center rounded-md text-muted transition-colors hover:bg-panel-2 hover:text-fg"
          >
            <Plus size={14} aria-hidden />
          </button>
        </div>
      </div>
    </div>
  );
}
