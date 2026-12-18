import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
} from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import {
  Activity,
  ChevronDown,
  ChevronUp,
  EyeOff,
  Search,
  Server,
  SlidersHorizontal,
} from 'lucide-react';
import {
  Button,
  EmptyState,
  IconButton,
  Popover,
  PopoverContent,
  PopoverTrigger,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Switch,
  ToggleChips,
  Tooltip,
} from '../../../ui';
import { useGraph } from '../api';
import { reasonText } from '../format';
import { goneState } from '../labels';
import '../topology.css';
import type { MapComponent, MapStatus, MapView } from './api';
import { DeployHostCard } from './DeployHostCard';
import { HostLegend } from './HostLegend';
import {
  routeDeployUnitLinks,
  type DeployGapRoute,
  type DeployMemberAnchor,
  type Rect,
} from './deployLinks';
import {
  buildDeployModel,
  placeColumns,
  unitMembers,
  type DeployCard,
  type DeployChip,
  type DeployHostInfo,
} from './deployModel';
import { STATUS_RANK, summarizeMapHealth } from './visual';

type ComponentKind = MapComponent['kind'];

const ALL_KINDS: ComponentKind[] = ['service', 'middleware', 'external', 'workload'];
const compare = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);

function toMapStatus(raw: string | undefined): MapStatus {
  if (raw === 'ok' || raw === 'warn' || raw === 'bad' || raw === 'unknown') return raw;
  return 'unknown';
}

/**
 * The deployment view (?view=deploy): a scrollable multi-column grid of host cards at 100% type
 * size (no zoomable canvas), sections per business system with member chips, the unified toolbar,
 * hover lighting the same unit on every host (lines on an overlay SVG through the gaps between
 * cards), selection shared with the other views, and the tray for offline / empty hosts.
 */
export function DeployView({
  map,
  selectedKey,
  onSelect,
}: {
  map: MapView;
  selectedKey: string | null;
  onSelect: (key: string | null, nodeId?: number) => void;
}) {
  const { t, i18n } = useTranslation('topology');
  const scrollRef = useRef<HTMLDivElement>(null);
  const gridRef = useRef<HTMLDivElement>(null);
  const offlineSwitchId = useId();
  const abnormalSwitchId = useId();
  const hoverLinksSwitchId = useId();

  const [selectedSystem, setSelectedSystem] = useState<string>('all');
  const [enabledKinds, setEnabledKinds] = useState<Set<ComponentKind>>(() => new Set(ALL_KINDS));
  const [showOfflineHosts, setShowOfflineHosts] = useState(false);
  const [onlyAbnormal, setOnlyAbnormal] = useState(false);
  const [showHoverLinks, setShowHoverLinks] = useState(true);
  const [expandedSections, setExpandedSections] = useState<Set<string>>(() => new Set());
  const [trayOpen, setTrayOpen] = useState(false);
  const [searchQuery, setSearchQuery] = useState('');
  const [searchFocused, setSearchFocused] = useState(false);
  const [searchActiveIdx, setSearchActiveIdx] = useState(0);
  const [containerWidth, setContainerWidth] = useState(1180);
  const [hovered, setHovered] = useState<{
    chip: DeployChip;
    host: DeployHostInfo;
    x: number;
    y: number;
    above: boolean;
  } | null>(null);
  const [hoverOverlay, setHoverOverlay] = useState<{
    width: number;
    height: number;
    routes: DeployGapRoute[];
  }>({ width: 0, height: 0, routes: [] });

  // Reuse the shared /topology/graph query cache to read host metrics, IPs, online/health states.
  const graphQuery = useGraph({});

  useEffect(() => {
    if (selectedSystem !== 'all' && !map.systems.some(s => s.id === selectedSystem)) {
      setSelectedSystem('all');
    }
  }, [map.systems, selectedSystem]);

  useEffect(() => {
    const el = scrollRef.current;
    if (!el) return;
    const measure = () => {
      if (el.clientWidth > 0) setContainerWidth(el.clientWidth);
    };
    measure();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  // Build DeployHostInfo[] from graph host nodes (CPU/memory/disk metrics, IP, health) + map.hosts fallback.
  const hosts = useMemo<DeployHostInfo[]>(() => {
    const graphNodes = graphQuery.data?.nodes ?? [];
    const hostNodes = graphNodes.filter(n => n.kind === 'host');
    const hostNodeById = new Map(hostNodes.map(n => [n.id, n]));
    const out: DeployHostInfo[] = [];
    const seenIds = new Set<number>();

    for (const n of hostNodes) {
      if (n.same_machine_as && hostNodeById.has(n.same_machine_as)) continue;
      seenIds.add(n.id);
      const rawM = n.host?.metrics;
      const cpu =
        typeof rawM?.cpu_percent === 'number' && Number.isFinite(rawM.cpu_percent)
          ? rawM.cpu_percent
          : undefined;
      const memory =
        typeof rawM?.memory_percent === 'number' && Number.isFinite(rawM.memory_percent)
          ? rawM.memory_percent
          : undefined;
      const disk =
        typeof rawM?.disk_percent === 'number' && Number.isFinite(rawM.disk_percent)
          ? rawM.disk_percent
          : undefined;
      const metrics =
        cpu !== undefined || memory !== undefined || disk !== undefined
          ? { cpu, memory, disk }
          : undefined;
      const online = !goneState(n.presence?.state) && !n.host?.stale && n.status !== 'offline';
      const status = toMapStatus(n.host?.health ?? n.status);
      out.push({
        id: n.id,
        name: n.name,
        address: n.host?.primary_ip || n.host?.ips?.[0] || undefined,
        status,
        online,
        group: n.namespace || undefined,
        ...(n.host?.edge_runtimes?.length ? { edgeRuntimes: n.host.edge_runtimes } : {}),
        ...(metrics ? { metrics } : {}),
      });
    }

    for (const mh of map.hosts) {
      if (seenIds.has(mh.id)) continue;
      const alias = hostNodeById.get(mh.id);
      if (alias?.same_machine_as && seenIds.has(alias.same_machine_as)) continue;
      seenIds.add(mh.id);
      out.push({
        id: mh.id,
        name: mh.name,
        status: 'unknown',
        online: true,
      });
    }

    return out;
  }, [graphQuery.data?.nodes, map.hosts]);

  // Filter MapView by system and enabled component kinds.
  const filteredMap = useMemo<MapView>(() => {
    const kindMatched = map.components.filter(c => enabledKinds.has(c.kind));
    if (selectedSystem === 'all') {
      const keys = new Set(kindMatched.map(c => c.key));
      return {
        ...map,
        components: kindMatched,
        links: map.links.filter(l => keys.has(l.from) && keys.has(l.to)),
      };
    }

    const compByKey = new Map(kindMatched.map(c => [c.key, c]));
    const inScope = new Set(
      kindMatched.filter(c => c.system_ids.includes(selectedSystem)).map(c => c.key),
    );
    for (const l of map.links) {
      if (inScope.has(l.from) && compByKey.has(l.to)) {
        const target = compByKey.get(l.to)!;
        if (target.kind === 'middleware' || target.kind === 'external') inScope.add(target.key);
      }
      if (inScope.has(l.to) && compByKey.has(l.from)) {
        const src = compByKey.get(l.from)!;
        if (src.kind === 'middleware' || src.kind === 'external') inScope.add(src.key);
      }
    }
    const components = kindMatched.filter(c => inScope.has(c.key));
    return {
      ...map,
      systems: map.systems.filter(s => s.id === selectedSystem),
      components,
      links: map.links.filter(l => inScope.has(l.from) && inScope.has(l.to)),
    };
  }, [map, selectedSystem, enabledKinds]);

  const maxColumns = containerWidth < 660 ? 1 : containerWidth < 1020 ? 2 : 3;
  const chipsPerSection = maxColumns === 1 ? 8 : maxColumns === 2 ? 6 : 6;

  const baseModel = useMemo(
    () => buildDeployModel(filteredMap, hosts, { chipsPerSection, language: i18n.language }),
    [filteredMap, hosts, chipsPerSection, i18n.language],
  );

  const fullBaseModel = useMemo(
    () =>
      buildDeployModel(filteredMap, hosts, {
        chipsPerSection: Number.POSITIVE_INFINITY,
        language: i18n.language,
      }),
    [filteredMap, hosts, i18n.language],
  );

  // When "Show offline hosts" is enabled, include offline hosts in the grid with their original online=false flag.
  const { activeModel, fullActiveModel } = useMemo(() => {
    if (!showOfflineHosts || baseModel.tray.offline.length === 0) {
      return { activeModel: baseModel, fullActiveModel: fullBaseModel };
    }
    const origById = new Map(hosts.map(h => [h.id, h]));
    const allOnlineHosts = hosts.map(h => ({ ...h, online: true }));
    const restoreHost = (c: DeployCard): DeployCard => ({
      ...c,
      host: origById.get(c.host.id) ?? c.host,
    });
    const shown = buildDeployModel(filteredMap, allOnlineHosts, {
      chipsPerSection,
      language: i18n.language,
    });
    const fullShown = buildDeployModel(filteredMap, allOnlineHosts, {
      chipsPerSection: Number.POSITIVE_INFINITY,
      language: i18n.language,
    });
    return {
      activeModel: {
        cards: shown.cards.map(restoreHost),
        tray: baseModel.tray,
      },
      fullActiveModel: {
        cards: fullShown.cards.map(restoreHost),
        tray: fullBaseModel.tray,
      },
    };
  }, [showOfflineHosts, baseModel, fullBaseModel, hosts, filteredMap, chipsPerSection, i18n.language]);

  const displayCards = useMemo(() => {
    if (!onlyAbnormal) return activeModel.cards;
    return activeModel.cards.filter(
      card =>
        card.host.status === 'bad' ||
        card.host.status === 'warn' ||
        card.sections.some(s => s.abnormal > 0),
    );
  }, [activeModel.cards, onlyAbnormal]);

  const effectiveCols = Math.min(maxColumns, Math.max(1, displayCards.length));
  const columns = useMemo(
    () => placeColumns(displayCards, effectiveCols),
    [displayCards, effectiveCols],
  );

  const fullCardByHostId = useMemo(
    () => new Map(fullActiveModel.cards.map(c => [c.host.id, c])),
    [fullActiveModel.cards],
  );
  const compByKey = useMemo(
    () => new Map(map.components.map(c => [c.key, c])),
    [map.components],
  );

  // Auto-expand any folded section that contains the active selectedKey so cross-view selection stays visible.
  useEffect(() => {
    if (!selectedKey || selectedKey.startsWith('host:')) return;
    const toExpand: string[] = [];
    for (const card of activeModel.cards) {
      const fullCard = fullCardByHostId.get(card.host.id);
      if (!fullCard) continue;
      for (const sec of card.sections) {
        if (sec.more <= 0) continue;
        if (sec.chips.some(ch => ch.key === selectedKey)) continue;
        const fullSec = fullCard.sections.find(fs => fs.key === sec.key);
        if (fullSec?.chips.some(ch => ch.key === selectedKey)) {
          toExpand.push(`${card.host.id}:${sec.key}`);
        }
      }
    }
    if (toExpand.length > 0) {
      setExpandedSections(prev => {
        if (toExpand.every(id => prev.has(id))) return prev;
        const next = new Set(prev);
        for (const id of toExpand) next.add(id);
        return next;
      });
    }
  }, [selectedKey, activeModel.cards, fullCardByHostId]);

  // Opening the inspector can move a card to another column. Keep the actual
  // host instance in view without scrolling the page or a neighbouring panel.
  const pickedHost = useRef<number | null>(null);
  useLayoutEffect(() => {
    const scroller = scrollRef.current;
    if (!scroller || !selectedKey) return;
    const selected = scroller.querySelectorAll<HTMLElement>('button[aria-pressed="true"]');
    const target = [...selected].find(el => el.dataset.deployHost === String(pickedHost.current)) ?? selected[0];
    if (!target) return;
    const bounds = scroller.getBoundingClientRect();
    const rect = target.getBoundingClientRect();
    const visibleHeight = bounds.height - parseFloat(getComputedStyle(scroller).paddingBottom);
    if (rect.top < bounds.top || rect.bottom > bounds.top + visibleHeight) {
      scroller.scrollTop += rect.top - bounds.top - (visibleHeight - rect.height) / 2;
    }
  }, [selectedKey, containerWidth, expandedSections]);

  const hoveredKey = hovered?.chip.key ?? null;
  const hoveredMembers = useMemo(() => {
    if (!hoveredKey) return null;
    const members = unitMembers(fullActiveModel, hoveredKey);
    return members.size > 0 ? members : new Set([hoveredKey]);
  }, [hoveredKey, fullActiveModel]);

  // Measure DOM card & chip positions to draw orthogonal hover links exclusively through column gutters.
  useLayoutEffect(() => {
    const gridEl = gridRef.current;
    if (!gridEl || !hoveredKey || !showHoverLinks) {
      setHoverOverlay(prev => (prev.routes.length === 0 ? prev : { width: 0, height: 0, routes: [] }));
      return;
    }

    const containerRect = gridEl.getBoundingClientRect();
    const cardEls = [...gridEl.querySelectorAll<HTMLElement>('[data-deploy-card]')];
    const cardMap = new Map<number, { col: number; rect: Rect }>();
    const colBoundsMap = new Map<number, { left: number; right: number }>();

    for (const cardEl of cardEls) {
      const hostId = Number(cardEl.dataset.deployCard);
      const col = Number(cardEl.dataset.deployCol ?? 0);
      if (!Number.isFinite(hostId)) continue;
      const r = cardEl.getBoundingClientRect();
      const rect: Rect = {
        left: r.left - containerRect.left,
        top: r.top - containerRect.top,
        right: r.right - containerRect.left,
        bottom: r.bottom - containerRect.top,
      };
      cardMap.set(hostId, { col, rect });
      const prevCol = colBoundsMap.get(col);
      if (prevCol) {
        prevCol.left = Math.min(prevCol.left, rect.left);
        prevCol.right = Math.max(prevCol.right, rect.right);
      } else {
        colBoundsMap.set(col, { left: rect.left, right: rect.right });
      }
    }

    const maxCol = Math.max(0, ...colBoundsMap.keys());
    const colBounds: { left: number; right: number }[] = [];
    for (let c = 0; c <= maxCol; c += 1) {
      colBounds.push(colBoundsMap.get(c) ?? { left: 0, right: 0 });
    }

    const chipEls = [...gridEl.querySelectorAll<HTMLElement>(`[data-deploy-chip="${CSS.escape(hoveredKey)}"]`)];
    const anchors: DeployMemberAnchor[] = [];
    const seenHosts = new Set<number>();

    for (const chipEl of chipEls) {
      const hostId = Number(chipEl.dataset.deployHost);
      if (!Number.isFinite(hostId) || seenHosts.has(hostId)) continue;
      const cardInfo = cardMap.get(hostId);
      if (!cardInfo) continue;
      seenHosts.add(hostId);
      const cr = chipEl.getBoundingClientRect();
      anchors.push({
        hostId,
        col: cardInfo.col,
        card: cardInfo.rect,
        chipY: cr.top - containerRect.top + cr.height / 2,
      });
    }

    const routes = routeDeployUnitLinks(anchors, colBounds, 10);
    setHoverOverlay({
      width: gridEl.scrollWidth,
      height: gridEl.scrollHeight,
      routes,
    });
  }, [hoveredKey, showHoverLinks, columns, expandedSections, containerWidth]);

  // Unified status summary & coverage popover (aligned with FlowView & ArchView).
  const healthSummary = useMemo(() => {
    const base = summarizeMapHealth(map.components, map.links, map.coverage);
    const badHosts = hosts.filter(h => h.status === 'bad' || h.status === 'warn').sort(
      (a, b) => STATUS_RANK[b.status] - STATUS_RANK[a.status] || compare(a.name, b.name),
    );
    if (base.primaryCompKey || badHosts.length === 0) return { ...base, primaryHost: null as DeployHostInfo | null };
    const topHost = badHosts[0];
    const tone: MapStatus =
      base.tone === 'bad' || topHost.status === 'bad' ? 'bad' : 'warn';
    return {
      ...base,
      tone,
      abnormalCompCount: base.abnormalCompCount + badHosts.length,
      primaryHost: topHost,
    };
  }, [map.components, map.links, map.coverage, hosts]);

  const unknownComps = useMemo(
    () => map.components.filter(c => c.status === 'unknown').sort((a, b) => compare(a.name, b.name)),
    [map.components],
  );

  const summaryFocusCompKey = healthSummary.primaryCompKey
    ?? (healthSummary.primaryLink
      ? (compByKey.has(healthSummary.primaryLink.to) ? healthSummary.primaryLink.to : healthSummary.primaryLink.from)
      : null);
  const summaryFocusName = healthSummary.primaryCompName
    ?? healthSummary.primaryHost?.name
    ?? (healthSummary.primaryLink
      ? `${compByKey.get(healthSummary.primaryLink.from)?.name ?? healthSummary.primaryLink.from} → ${compByKey.get(healthSummary.primaryLink.to)?.name ?? healthSummary.primaryLink.to}`
      : null);

  const handleToggleSection = useCallback((sectionId: string) => {
    setExpandedSections(prev => {
      const next = new Set(prev);
      if (next.has(sectionId)) next.delete(sectionId);
      else next.add(sectionId);
      return next;
    });
  }, []);

  const handleSelectCompKey = useCallback(
    (key: string, hostId?: number) => {
      pickedHost.current = hostId ?? null;
      setHovered(null);
      const comp = compByKey.get(key);
      onSelect(key, comp?.node_ids[0]);
    },
    [compByKey, onSelect],
  );

  const handleSelectHost = useCallback(
    (host: DeployHostInfo) => {
      onSelect(`host:${host.id}`, host.id);
    },
    [onSelect],
  );

  const handleHoverChip = useCallback(
    (info: { chip: DeployChip; host: DeployHostInfo; event: ReactMouseEvent<HTMLButtonElement> } | null) => {
      if (!info) {
        setHovered(null);
        return;
      }
      const rect = scrollRef.current?.getBoundingClientRect();
      setHovered({
        chip: info.chip,
        host: info.host,
        x: info.event.clientX - (rect?.left ?? 0),
        y: info.event.clientY - (rect?.top ?? 0),
        above: !!rect && info.event.clientY > rect.top + rect.height / 2,
      });
    },
    [],
  );

  // Search combobox over hosts and components.
  type SearchItem =
    | { kind: 'host'; host: DeployHostInfo; label: string; sub: string }
    | { kind: 'comp'; comp: MapComponent; label: string; sub: string };

  const trimmedSearch = searchQuery.trim().toLowerCase();
  const searchMatches = useMemo<SearchItem[]>(() => {
    if (!trimmedSearch) return [];
    const hostHits: SearchItem[] = hosts
      .filter(
        h =>
          h.name.toLowerCase().includes(trimmedSearch) ||
          (h.address?.toLowerCase().includes(trimmedSearch) ?? false),
      )
      .slice(0, 4)
      .map(h => ({
        kind: 'host',
        host: h,
        label: h.name,
        sub: h.address || t('kind.host'),
      }));
    const compHits: SearchItem[] = map.components
      .filter(
        c =>
          c.name.toLowerCase().includes(trimmedSearch) ||
          c.fullName?.toLowerCase().includes(trimmedSearch) ||
          c.family.toLowerCase().includes(trimmedSearch) ||
          c.abbr.toLowerCase().includes(trimmedSearch),
      )
      .slice(0, Math.max(4, 8 - hostHits.length))
      .map(c => ({
        kind: 'comp',
        comp: c,
        label: c.name,
        sub: c.family || t(`kind.${c.kind}`),
      }));
    return [...hostHits, ...compHits].slice(0, 8);
  }, [trimmedSearch, hosts, map.components, t]);

  const pickSearchItem = (item: SearchItem) => {
    setSearchQuery('');
    setSearchActiveIdx(0);
    setSearchFocused(false);
    if (item.kind === 'host') {
      if (!item.host.online) setShowOfflineHosts(true);
      handleSelectHost(item.host);
      window.requestAnimationFrame(() => {
        scrollRef.current
          ?.querySelector<HTMLElement>(`[data-deploy-card="${item.host.id}"]`)
          ?.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
      });
      return;
    }
    handleSelectCompKey(item.comp.key);
    window.requestAnimationFrame(() => {
      scrollRef.current
        ?.querySelector<HTMLElement>(`[data-deploy-chip="${CSS.escape(item.comp.key)}"]`)
        ?.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
    });
  };

  const onSearchKeyDown = (e: ReactKeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      setSearchActiveIdx(i => Math.min(i + 1, Math.max(0, searchMatches.length - 1)));
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      setSearchActiveIdx(i => Math.max(i - 1, 0));
    } else if (e.key === 'Enter' && searchMatches[searchActiveIdx]) {
      pickSearchItem(searchMatches[searchActiveIdx]);
    } else if (e.key === 'Escape') {
      setSearchQuery('');
    }
  };

  const trayOffline = showOfflineHosts ? [] : activeModel.tray.offline;
  const trayEmpty = activeModel.tray.empty;
  const trayUnassigned = activeModel.tray.unassigned;
  const trayTotal = trayOffline.length + trayEmpty.length + trayUnassigned.length;

  const displayOverrides =
    (ALL_KINDS.length - enabledKinds.size) +
    (showOfflineHosts ? 1 : 0) +
    (onlyAbnormal ? 1 : 0) +
    (!showHoverLinks ? 1 : 0);

  const hoverComp = hovered ? compByKey.get(hovered.chip.key) : undefined;
  const hoverStatus = hovered?.chip.status ?? 'unknown';

  return (
    <div className="picus-deploy flex h-full min-h-[420px] w-full min-w-0 flex-col overflow-hidden">
      {/* Unified Toolbar (§5.1) */}
      <div className="flex flex-wrap items-center gap-2 border-b border-line bg-panel px-4 py-2.5">
        <Select value={selectedSystem} onValueChange={setSelectedSystem}>
          <SelectTrigger aria-label={t('filter.application')} className="w-auto! max-w-[220px] border-line bg-panel">
            <span className="flex min-w-0 items-center gap-1.5">
              <span className="shrink-0 text-dim">{t('map.systemLabel')}</span>
              <span className="truncate"><SelectValue /></span>
            </span>
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">{t('filter.all')}</SelectItem>
            {map.systems.map(sys => (
              <SelectItem key={sys.id} value={sys.id}>{sys.name}</SelectItem>
            ))}
          </SelectContent>
        </Select>

        {/* Host & component search combobox */}
        <div className="relative w-[220px] max-sm:min-w-0 max-sm:flex-[1_1_140px]">
          <label className="motion-fast flex h-8 items-center gap-2 rounded-lg border border-line bg-panel px-2.5 transition-colors focus-within:border-accent-fg">
            <Search size={13} strokeWidth={1.8} aria-hidden className="shrink-0 text-muted" />
            <span className="sr-only">{t('deploy.searchPlaceholder')}</span>
            <input
              type="search"
              value={searchQuery}
              onChange={e => { setSearchQuery(e.target.value); setSearchActiveIdx(0); }}
              onFocus={() => setSearchFocused(true)}
              onBlur={() => setSearchFocused(false)}
              onKeyDown={onSearchKeyDown}
              placeholder={t('deploy.searchPlaceholder')}
              className="min-w-0 flex-1 border-0 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim focus-visible:outline-none [&::-webkit-search-cancel-button]:hidden"
            />
          </label>
          {searchFocused && trimmedSearch !== '' && (
            <div className="absolute left-0 top-9 z-40 max-sm:left-auto max-sm:right-0 max-sm:max-w-[calc(100vw-3rem)] w-[270px] max-h-[min(404px,48dvh)] overflow-y-auto overscroll-contain rounded-lg border border-line-strong bg-panel shadow-float">
              {searchMatches.length === 0 ? (
                <p className="px-3 py-2 text-xs text-muted">
                  {t('canvas.searchNone', { query: searchQuery.trim() })}
                </p>
              ) : (
                <ul className="m-0 list-none p-1">
                  {searchMatches.map((item, idx) => (
                    <li key={item.kind === 'host' ? `h:${item.host.id}` : `c:${item.comp.key}`}>
                      <button
                        type="button"
                        onMouseEnter={() => setSearchActiveIdx(idx)}
                        onMouseDown={e => { e.preventDefault(); pickSearchItem(item); }}
                        className={`flex w-full items-center justify-between gap-2 rounded-md px-2.5 py-1.5 text-left text-xs transition-colors ${
                          idx === searchActiveIdx ? 'bg-accent-soft text-accent-text' : 'text-muted hover:text-fg'
                        }`}
                      >
                        <span className="flex min-w-0 flex-1 items-center gap-1.5">
                          {item.kind === 'host' && <Server size={12} aria-hidden className="shrink-0 text-dim" />}
                          <span className="min-w-0 flex-1 truncate font-mono" title={item.kind === 'comp' ? item.comp.fullName : undefined}>{item.label}</span>
                        </span>
                        <span className="shrink-0 text-[11px] text-dim">{item.sub}</span>
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          )}
        </div>

        {/* Status summary pill */}
        {(summaryFocusCompKey || healthSummary.primaryHost) && summaryFocusName ? (
          <Tooltip content={t('summaryBar.focusRoot')}>
            <button
              type="button"
              onClick={() => {
                if (summaryFocusCompKey) handleSelectCompKey(summaryFocusCompKey);
                else if (healthSummary.primaryHost) handleSelectHost(healthSummary.primaryHost);
              }}
              className={`motion-fast inline-flex h-8 items-center gap-1.5 rounded-full border px-3 text-xs font-medium transition-colors ${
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
              <span className="max-w-[160px] truncate font-mono">{summaryFocusName}</span>
            </button>
          </Tooltip>
        ) : (
          <span className="inline-flex h-8 items-center gap-1.5 px-1.5 text-xs text-muted">
            <span aria-hidden className={healthSummary.tone === 'ok' ? 'flow-dot-ok' : 'flow-dot-unknown'} />
            <span>{t('map.summaryNoIssues')}</span>
          </span>
        )}

        {/* Health coverage indicator (§4.5) */}
        <Popover>
          <PopoverTrigger asChild>
            <button
              type="button"
              className="motion-fast inline-flex h-8 items-center gap-1.5 rounded-lg border border-line bg-panel px-2.5 text-xs text-muted transition-colors hover:border-line-strong hover:text-fg"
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
            {unknownComps.length === 0 ? (
              <p className="text-xs text-muted">{t('map.coverageAllKnown')}</p>
            ) : (
              <ul className="m-0 flex max-h-60 list-none flex-col gap-1 overflow-y-auto p-0">
                {unknownComps.map(comp => (
                  <li key={comp.key}>
                    <button
                      type="button"
                      onClick={() => handleSelectCompKey(comp.key)}
                      className="flex w-full items-center justify-between gap-2 rounded-md px-2 py-1 text-left text-xs transition-colors hover:bg-panel-2"
                    >
                      <span className="min-w-0 flex-1 truncate font-mono text-fg" title={comp.fullName}>{comp.name}</span>
                      <span className="shrink-0 text-[11px] text-dim">
                        {comp.reason
                          ? reasonText(comp.reason)
                          : t('map.coverageUnknown')}
                      </span>
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </PopoverContent>
        </Popover>

        {/* Display options (kind filters folded inside) */}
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
            <PopoverContent align="end" className="flex w-[248px] flex-col gap-2.5 p-3">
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
                <label htmlFor={offlineSwitchId} className="cursor-pointer select-none text-fg">
                  {t('deploy.showOfflineHosts')}
                </label>
                <Switch
                  id={offlineSwitchId}
                  checked={showOfflineHosts}
                  onCheckedChange={setShowOfflineHosts}
                />
              </span>
              <span className="inline-flex items-center justify-between gap-2 text-[13px]">
                <label htmlFor={abnormalSwitchId} className="cursor-pointer select-none text-fg">
                  {t('deploy.onlyAbnormal')}
                </label>
                <Switch
                  id={abnormalSwitchId}
                  checked={onlyAbnormal}
                  onCheckedChange={setOnlyAbnormal}
                />
              </span>
              <span className="inline-flex items-center justify-between gap-2 text-[13px]">
                <label htmlFor={hoverLinksSwitchId} className="cursor-pointer select-none text-fg">
                  {t('deploy.showHoverLinks')}
                </label>
                <Switch
                  id={hoverLinksSwitchId}
                  checked={showHoverLinks}
                  onCheckedChange={setShowHoverLinks}
                />
              </span>
            </PopoverContent>
          </Popover>
        </div>
      </div>

      {/* Scrollable multi-column grid (100% font size, no zoomable canvas) */}
      <div className="relative min-h-0 flex-1 overflow-hidden">
        <div
          ref={scrollRef}
          onClick={e => {
            if (e.target === e.currentTarget || (e.target as HTMLElement).dataset.deployBackdrop === '1') {
              onSelect(null);
            }
          }}
          className="h-full overflow-y-auto overscroll-contain px-5 pb-20 pt-5"
        >
          {displayCards.length === 0 ? (
            <div data-deploy-backdrop="1" className="flex min-h-[260px] items-center justify-center">
              <EmptyState
                title={t('deploy.emptyGrid')}
                action={
                  (onlyAbnormal || selectedSystem !== 'all' || enabledKinds.size < ALL_KINDS.length) ? (
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() => {
                        setOnlyAbnormal(false);
                        setSelectedSystem('all');
                        setEnabledKinds(new Set(ALL_KINDS));
                      }}
                    >
                      {t('state.showAll')}
                    </Button>
                  ) : undefined
                }
              >
                {t('deploy.emptyGridHint')}
              </EmptyState>
            </div>
          ) : (
            <div ref={gridRef} data-deploy-backdrop="1" className="relative mx-auto max-w-[1520px]">
              {/* Gap-routed unit member link overlay SVG */}
              {showHoverLinks && hoverOverlay.routes.length > 0 && (
                <svg
                  aria-hidden
                  width={hoverOverlay.width}
                  height={hoverOverlay.height}
                  className="pointer-events-none absolute inset-0 z-10 overflow-visible"
                >
                  {hoverOverlay.routes.map(route => (
                    <g key={route.id}>
                      <path d={route.path} className="deploy-hover-link-halo" />
                      <path d={route.path} className="deploy-hover-link" />
                      <circle cx={route.from.x} cy={route.from.y} r={3} className="deploy-hover-anchor" />
                      <circle cx={route.to.x} cy={route.to.y} r={3} className="deploy-hover-anchor" />
                    </g>
                  ))}
                </svg>
              )}

              <div
                data-deploy-backdrop="1"
                className="grid items-start gap-5"
                style={{ gridTemplateColumns: `repeat(${effectiveCols}, minmax(0, 1fr))` }}
              >
                {columns.map((colCards, colIndex) => (
                  <div key={colIndex} data-deploy-backdrop="1" className="flex min-w-0 flex-col gap-5">
                    {colCards.map(card => (
                      <DeployHostCard
                        key={card.host.id}
                        card={card}
                        fullCard={fullCardByHostId.get(card.host.id)}
                        colIndex={colIndex}
                        expandedSections={expandedSections}
                        selectedKey={selectedKey}
                        hoveredKey={hoveredKey}
                        hoveredMembers={hoveredMembers}
                        onToggleSection={handleToggleSection}
                        onSelectHost={handleSelectHost}
                        onSelectChip={chip => handleSelectCompKey(chip.key, card.host.id)}
                        onHoverChip={handleHoverChip}
                      />
                    ))}
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>

        {/* Hover tooltip */}
        {hovered && (
          <div
            role="tooltip"
            className="pointer-events-none absolute z-40 w-max max-w-[min(320px,calc(100%-1rem))] rounded-lg border border-line-strong bg-panel px-3 py-2 shadow-float [overflow-wrap:anywhere]"
            style={{
              left: Math.min(hovered.x + 14, Math.max(8, containerWidth - 336)),
              ...(hovered.above ? { bottom: `calc(100% - ${hovered.y - 14}px)` } : { top: hovered.y + 14 }),
            }}
          >
            <div className="flex flex-col gap-1">
              <div className="flex items-center justify-between gap-3">
                <span className="font-mono text-[13px] font-semibold text-fg">
                  {hovered.chip.fullName}
                </span>
                <span className="shrink-0 text-[11px] text-muted">{t(`status.${hoverStatus}`)}</span>
              </div>
              {hovered.chip.member && (
                <p className="text-xs text-muted">
                  {t('deploy.unitMemberTip', {
                    index: hovered.chip.member.index,
                    total: hovered.chip.member.total,
                  })}
                  {hovered.chip.member.role === 'primary'
                    ? ` · ${t('deploy.rolePrimary')}`
                    : hovered.chip.member.role === 'replica'
                      ? ` · ${t('deploy.roleReplica')}`
                      : ''}
                </p>
              )}
              {hoverComp?.reason && (
                <p className="text-xs text-muted">
                  {reasonText(hoverComp.reason)}
                </p>
              )}
            </div>
          </div>
        )}

        {/* Tray for offline hosts, empty hosts, and unassigned components */}
        {trayTotal > 0 && (
          <div className={`absolute bottom-4 left-4 flex max-h-[calc(100%-2rem)] flex-col ${trayOpen ? 'z-30 max-w-[calc(100%-2rem)]' : 'z-20 max-w-[calc(100%-7rem)]'}`}>
            {!trayOpen ? (
              <div className="flex flex-wrap items-center gap-1.5 rounded-xl border border-line-strong bg-panel/95 px-2.5 py-1.5 shadow-float backdrop-blur-sm">
                <button
                  type="button"
                  aria-expanded={false}
                  onClick={() => setTrayOpen(true)}
                  className="motion-fast inline-flex items-center gap-1.5 rounded-md px-1 py-0.5 text-xs font-medium text-fg transition-colors hover:bg-panel-2"
                >
                  <EyeOff size={13} aria-hidden className="text-muted" />
                  <span>{t('host.dockTitle')}</span>
                  <span className="rounded bg-panel-2 px-1.5 py-px font-mono text-[11px] font-semibold tabular-nums text-fg">
                    {trayTotal}
                  </span>
                </button>
                <span aria-hidden className={containerWidth < 660 ? 'hidden' : 'h-3.5 w-px bg-line'} />
                <div className={containerWidth < 660 ? 'hidden' : 'flex flex-wrap items-center gap-1'}>
                  {trayOffline.length > 0 && (
                    <button
                      type="button"
                      onClick={() => setTrayOpen(true)}
                      className="motion-fast inline-flex items-center gap-1 rounded-md border border-line bg-bg/60 px-2 py-0.5 text-[11px] text-muted transition-colors hover:border-line-strong hover:text-fg"
                    >
                      <span>{t('deploy.trayOffline')}</span>
                      <span className="font-mono tabular-nums text-dim">{trayOffline.length}</span>
                    </button>
                  )}
                  {trayEmpty.length > 0 && (
                    <button
                      type="button"
                      onClick={() => setTrayOpen(true)}
                      className="motion-fast inline-flex items-center gap-1 rounded-md border border-line bg-bg/60 px-2 py-0.5 text-[11px] text-muted transition-colors hover:border-line-strong hover:text-fg"
                    >
                      <span>{t('deploy.trayEmpty')}</span>
                      <span className="font-mono tabular-nums text-dim">{trayEmpty.length}</span>
                    </button>
                  )}
                  {trayUnassigned.length > 0 && (
                    <button
                      type="button"
                      onClick={() => setTrayOpen(true)}
                      className="motion-fast inline-flex items-center gap-1 rounded-md border border-line bg-bg/60 px-2 py-0.5 text-[11px] text-muted transition-colors hover:border-line-strong hover:text-fg"
                    >
                      <span>{t('deploy.trayUnassigned')}</span>
                      <span className="font-mono tabular-nums text-dim">{trayUnassigned.length}</span>
                    </button>
                  )}
                </div>
                <IconButton
                  size="sm"
                  label={t('host.dockExpand')}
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
                    <span className="text-xs font-semibold text-fg">{t('host.dockTitle')}</span>
                    <span className="rounded bg-panel-2 px-1.5 py-px font-mono text-[11px] font-semibold tabular-nums text-fg">
                      {trayTotal}
                    </span>
                  </div>
                  <IconButton
                    size="sm"
                    aria-expanded={true}
                    label={t('host.dockCollapse')}
                    onClick={() => setTrayOpen(false)}
                  >
                    <ChevronDown size={14} aria-hidden />
                  </IconButton>
                </div>
                <div className="min-h-0 flex-1 space-y-2.5 overflow-y-auto p-2.5">
                  {trayOffline.length > 0 && (
                    <div>
                      <div className="mb-1 flex items-center justify-between gap-2 px-1">
                        <span className="text-[11px] font-semibold text-muted">
                          {t('deploy.trayOffline')} ({trayOffline.length})
                        </span>
                        <button
                          type="button"
                          onClick={() => {
                            setShowOfflineHosts(true);
                            setTrayOpen(false);
                          }}
                          className="text-[11px] text-accent-fg hover:underline"
                        >
                          {t('deploy.showOnGrid')}
                        </button>
                      </div>
                      <ul className="m-0 flex list-none flex-col gap-0.5 p-0">
                        {trayOffline.map(h => (
                          <li key={h.id}>
                            <button
                              type="button"
                              onClick={() => handleSelectHost(h)}
                              className="motion-fast flex w-full items-center justify-between gap-2 rounded-md px-2 py-1 text-left text-xs text-muted transition-colors hover:bg-panel-2/70 hover:text-fg"
                            >
                              <span className="min-w-0 flex-1 truncate font-mono">{h.name}</span>
                              <span className="shrink-0 text-[11px] text-dim">{h.address || t('host.dockStale')}</span>
                            </button>
                          </li>
                        ))}
                      </ul>
                    </div>
                  )}

                  {trayEmpty.length > 0 && (
                    <div>
                      <div className="mb-1 px-1 text-[11px] font-semibold text-muted">
                        {t('deploy.trayEmpty')} ({trayEmpty.length})
                      </div>
                      <ul className="m-0 flex list-none flex-col gap-0.5 p-0">
                        {trayEmpty.map(h => (
                          <li key={h.id}>
                            <button
                              type="button"
                              onClick={() => handleSelectHost(h)}
                              className="motion-fast flex w-full items-center justify-between gap-2 rounded-md px-2 py-1 text-left text-xs text-muted transition-colors hover:bg-panel-2/70 hover:text-fg"
                            >
                              <span className="min-w-0 flex-1 truncate font-mono">{h.name}</span>
                              <span className="shrink-0 text-[11px] text-dim">{t('host.dockEmpty')}</span>
                            </button>
                          </li>
                        ))}
                      </ul>
                    </div>
                  )}

                  {trayUnassigned.length > 0 && (
                    <div>
                      <div className="mb-1 flex items-center justify-between gap-2 px-1">
                        <span className="text-[11px] font-semibold text-muted">
                          {t('deploy.trayUnassigned')} ({trayUnassigned.length})
                        </span>
                        <Link to="/settings/edge" className="text-[11px] text-accent-fg hover:underline">
                          {t('state.emptyEdgeLink')}
                        </Link>
                      </div>
                      <ul className="m-0 flex list-none flex-col gap-0.5 p-0">
                        {trayUnassigned.map(key => {
                          const comp = compByKey.get(key);
                          return (
                            <li key={key}>
                              <button
                                type="button"
                                onClick={() => handleSelectCompKey(key)}
                                className="motion-fast flex w-full items-center justify-between gap-2 rounded-md px-2 py-1 text-left text-xs text-muted transition-colors hover:bg-panel-2/70 hover:text-fg"
                              >
                                <span className="min-w-0 flex-1 truncate font-mono" title={comp?.fullName}>{comp?.name ?? key}</span>
                                <span className="shrink-0 text-[11px] text-dim">
                                  {comp ? (comp.family || t(`kind.${comp.kind}`)) : ''}
                                </span>
                              </button>
                            </li>
                          );
                        })}
                      </ul>
                    </div>
                  )}
                </div>
              </div>
            )}
          </div>
        )}

        {/* Legend popover (bottom-right) */}
        <div className="absolute bottom-4 right-4 z-20">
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
            <PopoverContent align="end" side="top" className="max-h-[min(70dvh,var(--radix-popover-content-available-height))] w-[256px] overflow-y-auto overscroll-contain p-3">
              <div className="mb-2 grid grid-cols-2 gap-1.5 text-xs text-muted">
                <span className="inline-flex items-center gap-1.5"><span aria-hidden className="flow-dot-ok" />{t('legend.healthOk')}</span>
                <span className="inline-flex items-center gap-1.5"><span aria-hidden className="flow-dot-warn" />{t('legend.healthWarn')}</span>
                <span className="inline-flex items-center gap-1.5"><span aria-hidden className="flow-dot-bad" />{t('legend.healthBad')}</span>
                <span className="inline-flex items-center gap-1.5"><span aria-hidden className="flow-dot-unknown" />{t('map.legendUnknown')}</span>
              </div>
              <div className="mb-2 h-px bg-line" />
              <div className="mb-2 flex items-center gap-2 text-xs text-muted">
                <span aria-hidden className="h-3.5 w-[3px] shrink-0 rounded-r bg-ok" />
                <span>{t('deploy.legendHostHealth')}</span>
              </div>
              <div className="mb-2 h-px bg-line" />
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
        </div>
      </div>
    </div>
  );
}
