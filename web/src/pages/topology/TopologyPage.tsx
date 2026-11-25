import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { incidentTitle } from '../incidents/parts';
import { useHomeIncidents } from '../home/api';
import { Link, useSearchParams } from 'react-router';
import { ScanSearch, SlidersHorizontal } from 'lucide-react';
import { ApiError } from '../../lib/api';
import { useMe } from '../../lib/session';
import { Button, buttonClass, EmptyState, InfoTip, PageHeader, Popover, PopoverContent, PopoverTrigger, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Switch, toast, WarningBanner } from '../../ui';
import { useTimezone } from '../incidents/time';
import { useDiscovery, useGraph, useImpact, useInvalidateTopology, usePresenceWatch, useRunDiscovery, type Coded, type GraphQuery, type Layer, type NodeKind, type TopoNode } from './api';
import { anomalySummaryText, computeAnomalySummary } from './anomaly';
import { homes } from './hosts';
import { TopologyCanvas } from './Canvas';
import { codeText, formatAge, siteTime, warningDetail } from './format';
import { goneState, kindLayer, layerOrder, typeChips, type TypeChip } from './labels';
import { NewNodeDialog } from './NewNodeDialog';
import { openComponents } from './rules/api';
import { ComponentsDrawer } from './rules/ComponentsDrawer';
import { ProfilesDrawer } from './rules/VendorProfiles';
import { DiscoveryOverview, NodePanel } from './NodePanel';
import { EdgePanel, type SelectedEdgeTarget } from './EdgePanel';
import { OfflinePanel } from './OfflinePanel';
import { RestartMarks } from '../restarts/RestartMark';
import { viewGraph, viewShows, type ViewMode } from './view';
import { useArchitecture } from './arch/api';
import { ArchDiagram } from './arch/ArchDiagram';
import { useTopologyMap } from './map/api';
import { FlowView } from './map/FlowView';

type PageViewMode = ViewMode | 'arch';

const chipBase = 'motion-fast inline-flex h-8 items-center whitespace-nowrap rounded-full border px-3 text-[13px] font-medium transition-colors';
const chipOn = `${chipBase} border-accent bg-accent-soft text-accent-text`;
const chipOff = `${chipBase} border-line-strong text-muted hover:text-fg`;
const allApps = 'all';
const allHosts = 'all';
const noNodes: TopoNode[] = [];

function ViewSwitch({ value, onChange, label, options }: { value: PageViewMode; onChange: (value: PageViewMode) => void; label: string; options: { value: PageViewMode; label: string }[] }) {
  return (
    <div role="radiogroup" aria-label={label} className="mr-1 inline-flex h-8 items-center gap-0.5 rounded-lg border border-line bg-panel p-0.5">
      {options.map(option => (
        <button
          key={option.value}
          type="button"
          role="radio"
          aria-checked={value === option.value}
          onClick={() => onChange(option.value)}
          className={`motion-fast h-full whitespace-nowrap rounded-md px-2.5 text-[13px] transition-colors ${
            value === option.value ? 'bg-panel-2 font-medium text-fg shadow-[inset_0_0_0_1px_var(--color-line-strong)]' : 'text-muted hover:text-fg'
          }`}
        >
          {option.label}
        </button>
      ))}
    </div>
  );
}

function ArchViewPane({
  app,
  appName,
  selectedId,
  onSelect,
  onClearApp,
}: {
  app: number | null;
  appName: string | null;
  selectedId: number | null;
  onSelect: (id: number | null) => void;
  onClearApp: () => void;
}) {
  const { t } = useTranslation('topology');
  const arch = useArchitecture(app);
  const hasTiers = Boolean(arch.data && arch.data.tiers.length > 0);

  return (
    <section aria-label={t('arch.diagramLabel')} className="flex min-h-[420px] min-w-0 flex-1 flex-col lg:min-h-0">
      {arch.data && arch.isError && (
        <div className="px-7 pt-3">
          <WarningBanner title={t('arch.refreshFailed')}>{arch.error.message}</WarningBanner>
        </div>
      )}
      <div className="relative flex-1 min-h-[420px] lg:min-h-0">
        {arch.isPending && <EmptyState title={t('arch.loading')} />}
        {arch.isError && !arch.data && (
          <EmptyState tone="bad" title={t('arch.failed')} action={<Button onClick={() => void arch.refetch()}>{t('state.retry')}</Button>}>
            {arch.error.message}
          </EmptyState>
        )}
        {arch.data && !hasTiers && (
          <EmptyState
            title={t('arch.emptyTitle')}
            action={app ? <Button onClick={onClearApp}>{t('arch.showGlobal')}</Button> : undefined}
          >
            {app ? t('arch.emptyAppHint') : undefined}
          </EmptyState>
        )}
        {arch.data && hasTiers && (
          <div className="topo-fade-in absolute inset-0">
            <ArchDiagram
              view={arch.data}
              appName={arch.data.app?.name ?? appName}
              selectedId={selectedId}
              onSelect={id => onSelect(id)}
            />
          </div>
        )}
      </div>
    </section>
  );
}

function FlowViewPane({
  app,
  onSelect,
  onClearApp,
}: {
  app: number | null;
  onSelect: (id: number | null) => void;
  onClearApp: () => void;
}) {
  const { t } = useTranslation('topology');
  const mapQuery = useTopologyMap(null);

  const scopedMap = useMemo(() => {
    const raw = mapQuery.data;
    if (!raw || !app) return raw;
    const sysId = `app:${app}`;
    if (!raw.systems.some(s => s.id === sysId)) return raw;
    const systems = raw.systems.filter(s => s.id === sysId);
    const compKeys = new Set(raw.components.filter(c => c.system_ids.includes(sysId)).map(c => c.key));
    const links = raw.links.filter(l => compKeys.has(l.from) || compKeys.has(l.to));
    for (const l of links) {
      compKeys.add(l.from);
      compKeys.add(l.to);
    }
    const components = raw.components.filter(c => compKeys.has(c.key));
    const orphans = raw.orphans.filter(o => compKeys.has(o.key));
    return { ...raw, systems, components, links, orphans };
  }, [mapQuery.data, app]);

  const hasContent = Boolean(scopedMap && (scopedMap.components.length > 0 || scopedMap.orphans.length > 0));

  return (
    <section aria-label={t('canvas.label')} className="flex min-h-[420px] min-w-0 flex-1 flex-col lg:min-h-0">
      {scopedMap && mapQuery.isError && (
        <div className="px-7 pt-3">
          <WarningBanner title={t('state.refreshFailed')}>{mapQuery.error.message}</WarningBanner>
        </div>
      )}
      <div className="relative min-h-[420px] flex-1 lg:min-h-0">
        {mapQuery.isPending && <EmptyState title={t('state.loading')} />}
        {mapQuery.isError && !scopedMap && (
          <EmptyState tone="bad" title={t('state.failed')} action={<Button onClick={() => void mapQuery.refetch()}>{t('state.retry')}</Button>}>
            {mapQuery.error.message}
          </EmptyState>
        )}
        {scopedMap && !hasContent && (
          <EmptyState
            title={app ? t('map.emptySystemTitle') : t('map.emptyTitle')}
            action={app ? <Button onClick={onClearApp}>{t('state.showAll')}</Button> : undefined}
          >
            {!app ? t('map.emptyHelp') : undefined}
          </EmptyState>
        )}
        {scopedMap && hasContent && (
          <div className="topo-fade-in absolute inset-0">
            <FlowView map={scopedMap} onSelectNode={id => onSelect(id)} />
          </div>
        )}
      </div>
    </section>
  );
}

function positiveInt(value: string | null): number | undefined {
  const number = Number(value);
  return Number.isInteger(number) && number > 0 ? number : undefined;
}

function warningTitle(warning: Coded): string {
  const source = warning.params?.source;
  return codeText('warning', warning.code, { source: typeof source === 'string' ? codeText('statusSource', source) : '' });
}

/** A labelled on/off filter in the filter bar. */
function FilterSwitch({ label, checked, onChange, title }: { label: string; checked: boolean; onChange: (checked: boolean) => void; title?: string }) {
  const id = useId();
  return (
    <span className="inline-flex min-h-8 items-center gap-2 text-[13px]" title={title}>
      <Switch id={id} checked={checked} onCheckedChange={onChange} />
      <label htmlFor={id} className="whitespace-nowrap">{label}</label>
    </span>
  );
}

/**
 * The topology page. Every filter lives in the URL so a reload or a shared link shows the same view:
 * ?view=flow (the call flow; the layered view by machine otherwise), ?host=<host id> (the layered view
 * of one machine), ?app=<application id>, ?type=<chip>, ?unmanaged=only, ?interfaces=1, ?containers=1,
 * ?monitors=1, ?incident=<id> (with ?scope=all to look past it), ?collapsed=<layer,layer> and
 * ?node=<selected node id>.
 */
export function TopologyPage() {
  const { t } = useTranslation(['topology', 'telemetry', 'topoRules', 'incidents']);
  const [params, setParams] = useSearchParams();
  const me = useMe();
  const timezone = useTimezone();
  const isAdmin = me.data?.role === 'admin';
  const canOperate = isAdmin || me.data?.role === 'operator';

  const app = positiveInt(params.get('app'));
  const type = (typeChips.find(chip => chip.key === params.get('type'))?.key ?? null) as TypeChip | null;
  const onlyUnmanaged = params.get('unmanaged') === 'only';
  const interfaces = params.get('interfaces') === '1';
  const containers = params.get('containers') === '1';
  const monitors = params.get('monitors') === '1';
  const showCrossLinks = params.get('links') === '1';
  const incident = positiveInt(params.get('incident'));
  const incidentScope = incident !== undefined && params.get('scope') !== 'all';
  const selectedId = positiveInt(params.get('node')) ?? null;
  const focusId = positiveInt(params.get('focus')) ?? null;
  const focusDepth = positiveInt(params.get('depth')) ?? 1;
  const hostParam = positiveInt(params.get('host')) ?? null;
  const collapsedParam = params.get('collapsed') ?? '';
  const collapsed = useMemo(() => new Set(layerOrder.filter(layer => collapsedParam.split(',').includes(layer))), [collapsedParam]);

  const update = useCallback((change: (next: URLSearchParams) => void) => {
    setParams(previous => {
      const next = new URLSearchParams(previous);
      change(next);
      return next;
    }, { replace: true });
  }, [setParams]);
  const writeCollapsed = (next: URLSearchParams, layers: Set<Layer>) => {
    const list = layerOrder.filter(layer => layers.has(layer));
    if (list.length) next.set('collapsed', list.join(','));
    else next.delete('collapsed');
  };

  // The box selection is a passing look at a few nodes, so it stays out of the URL.
  const [boxIds, setBoxIds] = useState<number[]>([]);
  const toggleLayer = useCallback((layer: Layer) => update(next => {
    const layers = new Set(layerOrder.filter(item => (next.get('collapsed') ?? '').split(',').includes(item)));
    if (layers.has(layer)) layers.delete(layer);
    else layers.add(layer);
    writeCollapsed(next, layers);
  }), [update]);

  // A node found with the search box: expand its layer if needed, select it, and center on it.
  const [locate, setLocate] = useState<{ id: number; seq: number } | null>(null);
  const [selectedEdge, setSelectedEdge] = useState<SelectedEdgeTarget | null>(null);

  const query = useMemo<GraphQuery>(() => ({
    kinds: type ? [...(typeChips.find(chip => chip.key === type)?.kinds ?? [])] as NodeKind[] : undefined,
    app,
    incident: incidentScope ? incident : undefined,
    interfaces,
    containers,
    // Always asked for: the switch decides whether those lines are drawn, and the nodes linked by them alone go with them.
    monitors: true,
    focus: focusId ?? undefined,
    depth: focusId ? focusDepth : undefined,
  }), [type, app, incidentScope, incident, interfaces, containers, focusId, focusDepth]);
  const graph = useGraph(query);
  const impact = useImpact(selectedId);
  const activeAlerts = useHomeIncidents().data;
  const data = graph.data;
  // A round that changed what is seen refreshes the page at once.
  usePresenceWatch(data?.presence_cursor);
  // Hide offline/disconnected entities by default unless user explicitly asks to show them (`?offline=show`).
  const hideOffline = params.get('offline') !== 'show';
  const [offlineOpen, setOfflineOpen] = useState(false);
  const waiting = data ? data.offline.nodes + data.offline.edges : 0;
  const knownOffline = data?.offline.known_offline ?? 0;
  const anyGone = (data?.nodes ?? []).some(node => goneState(node.presence?.state)) || (data?.edges ?? []).some(edge => goneState(edge.presence?.state));

  // Default view is always flow (链路), remembering only manual tab picks (no traffic/edge guessing).
  const viewParam = params.get('view');
  const resolvedView: PageViewMode = (() => {
    if (viewParam === 'flow' || viewParam === 'arch' || viewParam === 'infra') return viewParam;
    if (hostParam !== null || onlyUnmanaged) return 'infra';
    try {
      const saved = localStorage.getItem('picus:topo:view');
      if (saved === 'flow' || saved === 'arch' || saved === 'infra') return saved;
    } catch {
      // ignore storage errors
    }
    return 'flow';
  })();
  const isArch = resolvedView === 'arch';
  const isFlow = resolvedView === 'flow';
  const mode: ViewMode = isFlow ? 'flow' : 'infra';
  const pageMode: PageViewMode = resolvedView;
  const visible = useMemo(() => {
    const allNodes = data?.nodes ?? [];
    const nodes = onlyUnmanaged ? allNodes.filter(node => node.discovered) : allNodes;
    const allEdges = data?.edges ?? [];
    return viewGraph('infra', nodes, allEdges, monitors);
  }, [data, onlyUnmanaged, monitors]);
  const selectedAppName = useMemo(
    () => (app ? (data?.applications ?? []).find(item => item.id === app)?.name ?? null : null),
    [app, data?.applications],
  );
  const anomaly = useMemo(
    () => computeAnomalySummary(
      data?.nodes?.filter(node => !onlyUnmanaged || node.discovered) ?? [],
      data?.edges ?? [],
      activeAlerts?.active_alerts ?? [],
      data?.incident?.matched ?? null,
      activeAlerts?.active_alert_total,
    ),
    [data, onlyUnmanaged, activeAlerts],
  );
  const anomalyText = anomalySummaryText(anomaly, t);
  const [anomalyPref, setAnomalyPref] = useState<{ sig: string; mode: 'on' | 'off' } | null>(null);
  const seedSig = anomaly.seedIds.join(',');
  const activeOverride = anomalyPref && anomalyPref.sig === seedSig ? anomalyPref.mode : null;
  const anomalyHighlightActive = activeOverride === 'on'
    || (activeOverride !== 'off' && anomaly.fromIncident && anomaly.affectedNodeIds.size > 0);
  // The machines to look at one by one, and the one looked at (a machine no longer in the graph lets go).
  const hosts = useMemo(() => visible.nodes.filter(node => node.kind === 'host').sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : a.id - b.id)), [visible.nodes]);
  const duplicateHostNames = useMemo(() => {
    const counts = new Map<string, number>();
    for (const host of hosts) {
      const lower = host.name.toLowerCase();
      counts.set(lower, (counts.get(lower) ?? 0) + 1);
    }
    return new Set([...counts.entries()].filter(([, n]) => n > 1).map(([lower]) => lower));
  }, [hosts]);
  const displayOptionChanges = (containers ? 1 : 0) + (interfaces ? 1 : 0) + (monitors ? 1 : 0) + (mode === 'infra' && showCrossLinks ? 1 : 0) + (!hideOffline ? 1 : 0) + (incident !== undefined && !incidentScope ? 1 : 0);
  const hostScope = mode === 'infra' && hosts.some(host => host.id === hostParam) ? hostParam : null;
  const fitKey = JSON.stringify([mode, query, onlyUnmanaged, collapsedParam, monitors, hostScope, mode === 'infra' ? hideOffline : null]);
  const boxSet = useMemo(() => new Set(boxIds), [boxIds]);
  const boxNodes = useMemo(() => visible.nodes.filter(node => boxSet.has(node.id)), [visible.nodes, boxSet]);
  const shownCount = hideOffline ? visible.nodes.filter(node => !goneState(node.presence?.state)).length : visible.nodes.length;

  // Keep the active view mode pinned across selections and filter updates.
  const keepView = useCallback((next: URLSearchParams) => {
    if (pageMode === 'arch') next.set('view', 'arch');
    else if (pageMode === 'infra') next.set('view', 'infra');
    else if (!next.has('view')) next.set('view', 'flow');
  }, [pageMode]);
  const select = useCallback((id: number | null) => {
    if (id !== null) setSelectedEdge(null);
    setBoxIds([]);
    update(next => {
      keepView(next);
      if (id === null) next.delete('node');
      else next.set('node', String(id));
    });
  }, [update, keepView]);
  const selectEdge = useCallback((edge: SelectedEdgeTarget | null) => {
    setSelectedEdge(edge);
    if (edge) {
      setBoxIds([]);
      update(next => {
        keepView(next);
        next.delete('node');
      });
    }
  }, [update, keepView]);
  const boxSelect = useCallback((ids: number[]) => {
    if (ids.length > 0) setSelectedEdge(null);
    setBoxIds(ids);
    if (ids.length > 0) update(next => { keepView(next); next.delete('node'); });
  }, [update, keepView]);

  /**
   * Selects a node and brings it on screen: its view, its layer expanded, gone nodes shown again. A
   * node missing from this graph (`hint` says what it is) was left out by a filter or folded into its
   * owner, so what would leave it out goes.
   */
  const locateNode = useCallback((id: number, hint?: { kind: NodeKind; gone?: boolean }) => {
    const target = data?.nodes?.find(node => node.id === id);
    const kind = target?.kind ?? hint?.kind;
    setSelectedEdge(null);
    setBoxIds([]);
    update(next => {
      next.set('node', String(id));
      if (target) {
        if (goneState(target.presence?.state)) next.set('offline', 'show');
        if (!target.discovered) next.delete('unmanaged');
      } else if (kind) {
        if (hint?.gone) next.set('offline', 'show');
        if (!typeChips.find(chip => chip.key === next.get('type'))?.kinds.some(item => item === kind)) next.delete('type');
        for (const key of ['app', 'unmanaged']) next.delete(key);
        if (next.has('incident')) next.set('scope', 'all');
        if (kind === 'container') next.set('containers', '1');
        if (kind === 'interface') next.set('interfaces', '1');
      }
      if (isArch) next.set('view', 'arch');
      else if (kind && !viewShows('flow', kind)) next.set('view', 'infra');
      else keepView(next);
      // Looking at one machine, a node of another one (or of none) brings back all of them.
      const scoped = positiveInt(next.get('host'));
      if (scoped !== undefined && data && id !== scoped && homes(data.nodes ?? [], data.edges ?? []).get(id) !== scoped) next.delete('host');
      const layer = target?.layer ?? (kind && kindLayer[kind]);
      const layers = new Set(layerOrder.filter(item => (next.get('collapsed') ?? '').split(',').includes(item)));
      if (layer && layers.delete(layer)) writeCollapsed(next, layers);
    });
    setLocate(previous => ({ id, seq: (previous?.seq ?? 0) + 1 }));
  }, [data, update, keepView]);

  // Re-scan: start it, then poll the discovery state until the run is over and reload the graph.
  const run = useRunDiscovery();
  const invalidate = useInvalidateTopology();
  const [watchSince, setWatchSince] = useState<number | null>(null);
  const discovery = useDiscovery(watchSince !== null);
  const wasRunning = useRef(false);
  useEffect(() => {
    const state = discovery.data;
    if (!state) return;
    const finishedWatched = watchSince !== null && discovery.dataUpdatedAt > watchSince && !state.running;
    const finishedOther = wasRunning.current && !state.running;
    wasRunning.current = state.running;
    if (finishedWatched) setWatchSince(null);
    if (finishedWatched || finishedOther) void invalidate();
  }, [discovery.data, discovery.dataUpdatedAt, watchSince, invalidate]);
  // The state cannot be read while waiting for a scan: stop waiting and say why, so the button works again.
  useEffect(() => {
    if (watchSince === null || !discovery.isError || discovery.errorUpdatedAt <= watchSince) return;
    setWatchSince(null);
    toast({ title: discovery.error.message, tone: 'bad' });
  }, [watchSince, discovery.isError, discovery.errorUpdatedAt, discovery.error]);
  // The discovery state is polled more often than the graph, so it has the final word.
  const scanning = run.isPending || watchSince !== null || (discovery.data ? discovery.data.running : data?.discovery.running === true);
  const rescan = () => {
    run.mutate(undefined, {
      onSuccess: () => setWatchSince(Date.now()),
      onError: error => {
        // A scan already running (409) is not a failure: wait for that one instead.
        const busy = error instanceof ApiError && error.status === 409;
        if (busy) setWatchSince(Date.now());
        toast({ title: error.message, tone: busy ? 'neutral' : 'bad' });
      },
    });
  };

  const [creating, setCreating] = useState(false);
  // Across every layer: an unmanaged machine may be a host or a network device (an LLDP neighbor).
  const showUnmanaged = () => update(next => { next.delete('type'); next.set('unmanaged', 'only'); next.delete('view'); });
  const setMode = (value: PageViewMode) => {
    try {
      localStorage.setItem('picus:topo:view', value);
    } catch {
      // ignore storage errors
    }
    if (value !== 'infra') {
      setSelectedEdge(null);
      setBoxIds([]);
    }
    update(next => {
      if (value === 'arch') {
        next.set('view', 'arch');
        for (const key of ['unmanaged', 'containers', 'interfaces', 'host', 'links', 'type', 'focus', 'depth', 'monitors']) next.delete(key);
        return;
      }
      if (value === 'infra') {
        next.set('view', 'infra');
        return;
      }
      next.set('view', 'flow');
      // What only the layered view shows goes with it.
      for (const key of ['unmanaged', 'containers', 'interfaces', 'host', 'links', 'type', 'focus', 'depth']) next.delete(key);
      const selectedKind = data?.nodes?.find(node => node.id === selectedId)?.kind;
      if (selectedKind && !viewShows('flow', selectedKind)) next.delete('node');
    });
  };
  const chips = typeChips;
  const setFilter = (key: string, value: string | null) => update(next => {
    keepView(next);
    if (value === null) next.delete(key);
    else next.set(key, value);
  });
  const setFocusHops = useCallback((hops: number | null) => {
    update(next => {
      keepView(next);
      const targetId = selectedId ?? focusId;
      if (hops === null || !targetId) {
        next.delete('focus');
        next.delete('depth');
      } else {
        next.set('focus', String(targetId));
        next.set('depth', String(hops));
      }
    });
  }, [update, keepView, selectedId, focusId]);
  // Showing everything also lets go of an empty call flow picked by hand.
  const clearFilters = () => update(next => {
    for (const key of ['app', 'type', 'unmanaged', 'interfaces', 'containers', 'monitors', 'links', 'host', 'focus', 'depth']) next.delete(key);
    if (next.get('view') === 'flow') next.delete('view');
    if (incident !== undefined) next.set('scope', 'all');
  });
  // Looking at one machine, or at all of them again.
  const scopeHost = useCallback((id: number | null) => {
    setBoxIds([]);
    update(next => {
      if (id === null) next.delete('host');
      else next.set('host', String(id));
      next.set('view', 'infra');
    });
  }, [update]);
  // Hiding what is gone lets go of a selection that would vanish with it.
  const setHideOffline = (hide: boolean) => {
    if (!hide) return setFilter('offline', 'show');
    const gone = new Set((data?.nodes ?? []).filter(node => goneState(node.presence?.state)).map(node => node.id));
    setBoxIds(ids => (ids.some(id => gone.has(id)) ? ids.filter(id => !gone.has(id)) : ids));
    update(next => {
      keepView(next);
      next.delete('offline');
      if (selectedId !== null && gone.has(selectedId)) next.delete('node');
    });
  };

  // The last scan, and behind it how each source of discovery is doing (once the side panel's overview).
  const discoveryLine = data && (
    <span className="whitespace-nowrap text-[13px] text-muted">
      <Popover>
        <PopoverTrigger asChild>
          <button type="button" title={data.discovery.last_finished_at ? siteTime(data.discovery.last_finished_at, timezone) : undefined} className="motion-fast rounded-md px-1 py-0.5 transition-colors hover:bg-panel-2 hover:text-fg">
            {data.discovery.last_finished_at ? t('page.lastScan', { age: formatAge(data.discovery.last_finished_at, data.now) }) : t('page.neverScanned')}
          </button>
        </PopoverTrigger>
        <PopoverContent align="end" className="w-80">
          <DiscoveryOverview isAdmin={isAdmin} />
        </PopoverContent>
      </Popover>
      {data.discovery.unmanaged > 0 && (
        <> · <button type="button" onClick={showUnmanaged} className="text-accent-fg hover:text-accent-text hover:underline">{t('page.unmanaged', { count: data.discovery.unmanaged })}</button></>
      )}
    </span>
  );
  // What waits for a person: quiet, one line; once nothing waits, a fainter one for what is kept as known offline.
  const offlineEntry = data && (waiting > 0 ? (
    <button
      type="button"
      onClick={() => setOfflineOpen(true)}
      className="topo-pop motion-fast inline-flex h-[30px] items-center gap-2 rounded-full border border-warn/35 bg-warn-soft/40 px-3 text-[13px] text-warn transition-colors hover:border-warn/60 hover:bg-warn-soft/70"
      data-shown="true"
    >
      <span aria-hidden className="size-1.5 rounded-full bg-warn" />
      {t('offline.entry', { count: waiting })}
    </button>
  ) : knownOffline > 0 && (
    <button
      type="button"
      onClick={() => setOfflineOpen(true)}
      className="topo-pop motion-fast inline-flex h-[30px] items-center gap-2 rounded-full border border-line-strong px-3 text-[13px] text-muted transition-colors hover:bg-panel-2 hover:text-fg"
      data-shown="true"
    >
      <span aria-hidden className="size-1.5 rounded-full bg-dim" />
      {t('offline.entryKnown', { count: knownOffline })}
    </button>
  ));
  const incidentUnmatched = incidentScope && data?.incident && (data.incident.matched ?? []).length === 0 ? data.incident : null;
  const warnings = data?.warnings ?? [];
  const hasCanvas = !!data && visible.nodes.length > 0;

  return (
    <div className="flex min-h-full flex-col lg:h-full lg:min-h-[640px]">
      <header className="flex flex-col gap-2.5 border-b border-panel-2 px-7 pb-3 pt-4">
        <PageHeader
          title={t('page.title')}
          actions={
            <>
              {offlineEntry}
              {(discoveryLine || canOperate) && (
                <span className="inline-flex flex-wrap items-center gap-2.5">
                  {discoveryLine}
                  {/* Changing the topology is for operators and admins; a viewer gets no buttons that would only be refused. */}
                  {canOperate && <Button disabled={scanning} onClick={rescan}>{t(scanning ? 'page.scanning' : 'page.rescan')}</Button>}
                </span>
              )}
              <Button onClick={() => openComponents()}><ScanSearch size={15} aria-hidden />{t('topoRules:entry')}</Button>
              {canOperate && <Button variant="primary" onClick={() => setCreating(true)}>{t('page.newNode')}</Button>}
            </>
          }
        />

        <div className="flex flex-wrap items-center gap-2">
          <ViewSwitch
            label={t('view.label')}
            options={[
              { value: 'flow', label: t('view.flow') },
              { value: 'arch', label: t('view.arch') },
              { value: 'infra', label: t('view.infra') },
            ]}
            value={pageMode}
            onChange={setMode}
          />
          {!isArch && !isFlow && hosts.length > 0 && (
            <Select value={hostScope ? String(hostScope) : allHosts} onValueChange={value => scopeHost(value === allHosts ? null : Number(value))}>
              <SelectTrigger aria-label={t('host.label')} className="w-auto! max-w-[240px] border-line bg-panel">
                <span className="flex min-w-0 items-center gap-2">
                  <span className="shrink-0 text-dim">{t('host.label')}</span>
                  <span className="truncate"><SelectValue /></span>
                </span>
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={allHosts}>{t('filter.all')}</SelectItem>
                {hosts.map(host => (
                  <SelectItem key={host.id} value={String(host.id)}>
                    {host.name}{duplicateHostNames.has(host.name.toLowerCase()) ? ` (#${host.id})` : ''}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}
          {!isFlow && (
            <Select value={app ? String(app) : allApps} onValueChange={value => setFilter('app', value === allApps ? null : value)}>
              <SelectTrigger aria-label={t('filter.application')} className="w-auto! max-w-[260px] border-line bg-panel">
                <span className="flex min-w-0 items-center gap-2">
                  <span className="shrink-0 text-dim">{t('filter.application')}</span>
                  <span className="truncate"><SelectValue /></span>
                </span>
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={allApps}>{t('filter.all')}</SelectItem>
                {(data?.applications ?? []).map(item => <SelectItem key={item.id} value={String(item.id)}>{item.name}</SelectItem>)}
              </SelectContent>
            </Select>
          )}
          {!isArch && !isFlow && (
            <>
              <button type="button" aria-pressed={type === null} onClick={() => setFilter('type', null)} className={type === null ? chipOn : chipOff}>{t('filter.all')}</button>
              {chips.map(chip => (
                <button key={chip.key} type="button" aria-pressed={type === chip.key} onClick={() => setFilter('type', chip.key)} className={type === chip.key ? chipOn : chipOff}>{t(`chip.${chip.key}`)}</button>
              ))}
              {onlyUnmanaged && (
                <button type="button" aria-pressed="true" onClick={() => setFilter('unmanaged', null)} className={chipOn} title={t('filter.clearUnmanaged')}>{t('filter.onlyUnmanaged')} ×</button>
              )}
              {focusId !== null && (
                <button
                  type="button"
                  aria-pressed="true"
                  onClick={() => setFocusHops(null)}
                  className={chipOn}
                  title={t('focus.clear')}
                >
                  {t('focus.badge', {
                    name: data?.nodes?.find(n => n.id === focusId)?.name ?? `#${focusId}`,
                    depth: focusDepth,
                  })} ×
                </button>
              )}
              {data && <span className="text-xs text-dim">{t('filter.counts', { nodes: shownCount, edges: visible.edges.length, total: data.total_nodes })}</span>}
              {data && shownCount > 0 && !anomalyText && (
                <span className="inline-flex items-center gap-1.5 text-xs text-muted">
                  <span aria-hidden className="size-1.5 rounded-full bg-ok" />
                  {t('summaryBar.healthy')}
                </span>
              )}
              <div className="ml-auto flex items-center gap-2">
                <Popover>
                  <PopoverTrigger asChild>
                    <Button size="sm" variant="secondary">
                      <SlidersHorizontal size={14} aria-hidden />
                      {t('filter.displayOptions')}
                      {displayOptionChanges > 0 && (
                        <span className="rounded-full bg-accent-soft px-1.5 text-[11px] font-semibold tabular-nums text-accent-text">
                          {displayOptionChanges}
                        </span>
                      )}
                    </Button>
                  </PopoverTrigger>
                  <PopoverContent align="end" className="flex w-[236px] flex-col gap-2 p-3">
                    {incident !== undefined && (
                      <FilterSwitch
                        label={t('filter.incidentOnly')}
                        checked={incidentScope}
                        onChange={checked => setFilter('scope', checked ? null : 'all')}
                        title={data?.incident ? t('filter.incidentTitle', { id: data.incident.id, title: incidentTitle(data.incident, t) }) : undefined}
                      />
                    )}
                    {anyGone && (
                      <FilterSwitch
                        label={t('filter.showOffline')}
                        checked={!hideOffline}
                        onChange={checked => setHideOffline(!checked)}
                      />
                    )}
                    {mode === 'infra' && (
                      <>
                        <FilterSwitch label={t('filter.crossHostLinks')} checked={showCrossLinks} onChange={checked => setFilter('links', checked ? '1' : null)} />
                        <FilterSwitch label={t('filter.containers')} checked={containers} onChange={checked => setFilter('containers', checked ? '1' : null)} />
                        <FilterSwitch label={t('filter.interfaces')} checked={interfaces} onChange={checked => setFilter('interfaces', checked ? '1' : null)} />
                      </>
                    )}
                    <FilterSwitch label={t('filter.monitors')} checked={monitors} onChange={checked => setFilter('monitors', checked ? '1' : null)} />
                  </PopoverContent>
                </Popover>
              </div>
            </>
          )}
        </div>
        {!isArch && !isFlow && data && anomalyText && (() => {
          const hasBad = anomaly.unhealthyNodes.some(n => n.status === 'bad');
          const tone = hasBad
            ? 'border-bad-line bg-bad-soft/60 text-bad-text'
            : 'border-warn/40 bg-warn-soft/50 text-warn';
          return (
            <div className={`flex flex-wrap items-center gap-2 rounded-lg border px-3 py-1.5 text-[13px] leading-5 ${tone}`}>
              <button
                type="button"
                title={t('summaryBar.focusRoot')}
                onClick={() => {
                  if (anomaly.affectedNodeIds.size > 0) setAnomalyPref({ sig: seedSig, mode: 'on' });
                  if (anomaly.primaryNodeId !== null) locateNode(anomaly.primaryNodeId);
                }}
                className="motion-fast flex min-w-0 flex-1 items-center gap-2 text-left font-medium transition-opacity hover:opacity-85"
              >
                <span aria-hidden className={`home-pulse size-2 shrink-0 rounded-full ${hasBad ? 'bg-bad' : 'bg-warn'}`} />
                <span className="truncate">{anomalyText}</span>
              </button>
              <div className="ml-auto flex shrink-0 items-center gap-1.5">
                {anomalyHighlightActive ? (
                  <>
                    <span className="text-xs opacity-80">{t('summaryBar.highlightOn')}</span>
                    <button
                      type="button"
                      onClick={() => {
                        setAnomalyPref({ sig: seedSig, mode: 'off' });
                        select(null);
                      }}
                      className="motion-fast rounded-md border border-current/25 px-2 py-0.5 text-xs font-medium transition-colors hover:bg-panel/40"
                    >
                      {t('summaryBar.showFull')}
                    </button>
                  </>
                ) : anomaly.affectedNodeIds.size > 0 && (
                  <button
                    type="button"
                    onClick={() => {
                      select(null);
                      setAnomalyPref({ sig: seedSig, mode: 'on' });
                    }}
                    className="motion-fast rounded-md border border-current/25 px-2 py-0.5 text-xs font-medium transition-colors hover:bg-panel/40"
                  >
                    {t('summaryBar.highlightPath')}
                  </button>
                )}
              </div>
            </div>
          );
        })()}
      </header>

      <div className="relative flex flex-1 flex-col lg:min-h-0 lg:flex-row">
        {isArch ? (
          <ArchViewPane
            app={app ?? null}
            appName={selectedAppName}
            selectedId={selectedId}
            onSelect={select}
            onClearApp={() => setFilter('app', null)}
          />
        ) : isFlow ? (
          <FlowViewPane
            app={app ?? null}
            onSelect={select}
            onClearApp={() => setFilter('app', null)}
          />
        ) : (
        <section aria-label={t('canvas.label')} className={`flex min-w-0 flex-1 flex-col ${hasCanvas ? 'min-h-[420px] lg:min-h-0' : ''}`}>
          {data && (graph.isError || warnings.length > 0 || incidentUnmatched) && (
            <div className="flex flex-col gap-2 px-7 pt-3">
              {graph.isError && <WarningBanner title={t('state.refreshFailed')}>{graph.error.message}</WarningBanner>}
              {warnings.map((warning, index) => (
                <WarningBanner key={index} title={warningTitle(warning)}>{warningDetail(warning)}</WarningBanner>
              ))}
              {incidentUnmatched && (
                <WarningBanner title={t(incidentUnmatched.reason === 'not_found' ? 'warning.incidentNotFound' : 'warning.incidentNoMatch', { id: incidentUnmatched.id })}>
                  {incidentUnmatched.reason ? codeText('incidentReason', incidentUnmatched.reason) : undefined}
                </WarningBanner>
              )}
            </div>
          )}
          <div className={`relative flex-1 ${hasCanvas ? 'min-h-[420px] lg:min-h-0' : 'px-3'}`}>
            {graph.isPending && <EmptyState title={t('state.loading')} />}
            {graph.isError && !data && (
              <EmptyState tone="bad" title={t('state.failed')} action={<Button onClick={() => void graph.refetch()}>{t('state.retry')}</Button>}>{graph.error.message}</EmptyState>
            )}
            {data && data.total_nodes === 0 && (!data.discovery.last_finished_at ? (
              <EmptyState
                title={t('state.neverScannedTitle')}
                action={canOperate ? <Button disabled={scanning} onClick={rescan}>{t(scanning ? 'page.scanning' : 'state.scanNow')}</Button> : undefined}
              />
            ) : (
              <EmptyState
                title={t('state.emptyTitle')}
                action={(
                  <span className="flex flex-wrap items-center gap-2">
                    {isAdmin && (
                      <>
                        <Link to="/settings/edge" className={buttonClass()}>{t('state.emptyEdgeLink')}</Link>
                        <Link to="/settings/discovery" className={buttonClass()}>{t('state.emptySnmpLink')}</Link>
                      </>
                    )}
                    <InfoTip>{t('state.emptyHelp')}</InfoTip>
                  </span>
                )}
              />
            ))}
            {data && data.total_nodes > 0 && visible.nodes.length === 0 && (
              <EmptyState title={t('state.noMatchTitle')} action={<Button onClick={clearFilters}>{t('state.showAll')}</Button>} />
            )}
            {hasCanvas && (
              <div className="topo-fade-in absolute inset-0">
                <RestartMarks>
                  <TopologyCanvas
                    mode={mode}
                    nodes={visible.nodes}
                    edges={visible.edges}
                    selectedId={selectedId}
                    impact={impact.data}
                    impactPending={impact.isPending}
                    anomalyHighlight={anomalyHighlightActive ? anomaly : null}
                    now={data.now}
                    onSelect={select}
                    boxSelected={boxSet}
                    onBoxSelect={boxSelect}
                    collapsed={collapsed}
                    onToggleLayer={toggleLayer}
                    locate={locate}
                    onLocate={locateNode}
                    fitKey={fitKey}
                    hideOffline={hideOffline}
                    showCrossLinks={showCrossLinks}
                    hostScope={hostScope}
                    onScopeHost={scopeHost}
                    selectedEdgeId={selectedEdge?.drawnId ?? null}
                    onSelectEdge={selectEdge}
                  />
                </RestartMarks>
              </div>
            )}
          </div>
        </section>
        )}
        {selectedEdge ? (
          <EdgePanel
            target={selectedEdge}
            edgeById={new Map((data?.edges ?? []).map(edge => [edge.id, edge]))}
            nodeById={new Map((data?.nodes ?? []).map(node => [node.id, node]))}
            onClose={() => setSelectedEdge(null)}
          />
        ) : (
          <NodePanel
            selectedId={selectedId}
            impact={impact}
            boxSelected={boxNodes}
            onClearBox={() => setBoxIds([])}
            canOperate={canOperate}
            candidates={data?.nodes ?? noNodes}
            onSelect={select}
            onLocate={locateNode}
            onScopeHost={!isArch && mode === 'infra' ? scopeHost : undefined}
            scopedHost={hostScope}
            focusHops={focusId !== null && (selectedId === null || selectedId === focusId) ? focusDepth : null}
            onFocusHops={setFocusHops}
          />
        )}
      </div>

      <ComponentsDrawer />
      <ProfilesDrawer />
      <NewNodeDialog open={creating} onOpenChange={setCreating} onCreated={node => locateNode(node.id, { kind: node.kind })} />
      <OfflinePanel open={offlineOpen} onClose={() => setOfflineOpen(false)} canOperate={canOperate} defaultTab={waiting === 0 && knownOffline > 0 ? 'known_offline' : 'disconnected'} onSelect={locateNode} />
    </div>
  );
}
