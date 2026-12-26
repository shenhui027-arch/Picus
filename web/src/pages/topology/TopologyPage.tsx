import { Suspense, useCallback, useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useLocation, useSearchParams } from 'react-router';
import { ArrowRight, Ellipsis, PencilRuler, ScanSearch } from 'lucide-react';
import { ApiError } from '../../lib/api';
import { useCanOperate, useIsAdmin, useTimezone } from '../../lib/session';
import { Button, EmptyState, Popover, PopoverContent, PopoverTrigger, Segmented, Spinner, toast, Tooltip, useKept, WarningBanner } from '../../ui';
import { useDiscovery, useGraph, useImpact, useInvalidateTopology, useMiddlewareSnapshot, usePresenceWatch, useRunDiscovery, type GraphQuery, type TopoNode } from './api';
import { formatAge, siteTime } from './format';
import { openComponents, useComponentsRequest, useProfilesRequest } from './rules/api';
import { InstanceNames, instanceNames } from './map/instanceNames';
import { useSaveOverride, useTopologyMap, type MapView } from './map/api';
import { lazyRetry } from '../../app/ErrorBoundary';
import { RestartMarks } from '../restarts/RestartMark';
import { FlowView } from './map/FlowView';
import { pickIncidentHit } from './map/pathMode';
import './topology.css';

const namespaces = ['topology', 'topoRules'];

const NewNodeDialog = lazyRetry(async () => ({ default: (await import('./NewNodeDialog')).NewNodeDialog }));
const ComponentsDrawer = lazyRetry(async () => ({ default: (await import('./rules/ComponentsDrawer')).ComponentsDrawer }));
const ProfilesDrawer = lazyRetry(async () => ({ default: (await import('./rules/VendorProfiles')).ProfilesDrawer }));
const DiscoveryOverview = lazyRetry(async () => ({ default: (await import('./NodePanel')).DiscoveryOverview }));
const NodePanel = lazyRetry(async () => ({ default: (await import('./NodePanel')).NodePanel }));
const OfflinePanel = lazyRetry(async () => ({ default: (await import('./OfflinePanel')).OfflinePanel }));
const EditPanel = lazyRetry(async () => ({ default: (await import('./EditPanel')).EditPanel }));
const ArchView = lazyRetry(async () => ({ default: (await import('./map/ArchView')).ArchView }));
const DeployView = lazyRetry(async () => ({ default: (await import('./map/DeployView')).DeployView }));

// Keep each panel mounted after first use so its state and exit animation survive closing.
function OnFirstOpen({ open, children }: { open: boolean; children: ReactNode }) {
  const mounted = useKept(open || null);
  if (!mounted) return null;
  return (
    <Suspense fallback={open ? <span className="absolute right-4 top-4 z-30"><Spinner size={18} /></span> : null}>
      {children}
    </Suspense>
  );
}

type PageViewMode = 'flow' | 'arch' | 'deploy';

const noNodes: TopoNode[] = [];
const emptyGraphQuery: GraphQuery = {};

/** Unified header pill for pending topology items requiring attention (disconnected or unmanaged). */
export function PendingPill({
  tone = 'warn',
  onClick,
  children,
}: {
  tone?: 'warn' | 'muted';
  onClick: () => void;
  children: ReactNode;
}) {
  const toneCls =
    tone === 'warn'
      ? 'border-warn/35 bg-warn-soft/40 text-warn hover:border-warn/60 hover:bg-warn-soft/70'
      : 'border-line-strong text-muted hover:bg-panel-2 hover:text-fg';
  const dotCls = tone === 'warn' ? 'bg-warn' : 'bg-dim';
  return (
    <button
      type="button"
      onClick={onClick}
      className={`topo-pop motion-fast inline-flex h-8 items-center gap-2 whitespace-nowrap rounded-full border px-3 text-[13px] transition-colors ${toneCls}`}
      data-shown="true"
    >
      <span aria-hidden className={`size-1.5 shrink-0 rounded-full ${dotCls}`} />
      <span>{children}</span>
    </button>
  );
}

function scopeMapByApp(raw: MapView | undefined, app: number | null): MapView | undefined {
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
}

function TopologyCanvasSkeleton({ label }: { label: string }) {
  return (
    <div role="status" aria-label={label} className="absolute inset-0 flex flex-col gap-3 rounded-xl border border-line bg-panel p-4">
      <div className="flex items-center gap-2 border-b border-line pb-3">
        <span className="ui-skeleton h-7 w-28 rounded-lg" />
        <span className="ui-skeleton h-7 w-24 rounded-lg" />
        <span className="ui-skeleton ml-auto h-7 w-20 rounded-lg" />
      </div>
      <div className="ui-skeleton min-h-0 flex-1 rounded-lg" />
    </div>
  );
}

function ArchViewPane({
  selectedId,
  mapQuery,
  scopedMap,
  app,
  onSelect,
  onClearApp,
}: {
  selectedId: number | null;
  mapQuery: ReturnType<typeof useTopologyMap>;
  scopedMap: MapView | undefined;
  app: number | null;
  onSelect: (id: number | null) => void;
  onClearApp: () => void;
}) {
  const { t } = useTranslation('topology');
  const hasContent = Boolean(scopedMap && (scopedMap.components.length > 0 || scopedMap.hosts.length > 0));

  return (
    <section aria-label={t('arch.diagramLabel')} className="flex min-h-[420px] min-w-0 flex-1 flex-col lg:min-h-0">
      {scopedMap && mapQuery.isError && (
        <div className="px-4 pt-3 md:px-7">
          <WarningBanner title={t('arch.refreshFailed')}>{mapQuery.error.message}</WarningBanner>
        </div>
      )}
      <div className="relative flex-1 min-h-[420px] lg:min-h-0">
        {mapQuery.isPending && <TopologyCanvasSkeleton label={t('arch.loading')} />}
        {mapQuery.isError && !scopedMap && (
          <EmptyState tone="bad" title={t('arch.failed')} action={<Button onClick={() => void mapQuery.refetch()}>{t('state.retry')}</Button>}>
            {mapQuery.error.message}
          </EmptyState>
        )}
        {scopedMap && !hasContent && (
          <EmptyState
            title={t('arch.emptyTitle')}
            action={app ? <Button onClick={onClearApp}>{t('arch.showGlobal')}</Button> : undefined}
          >
            {app ? t('arch.emptyAppHint') : undefined}
          </EmptyState>
        )}
        {scopedMap && hasContent && (
          <div className="topo-fade-in absolute inset-0">
            <ArchView selectedId={selectedId} map={scopedMap} onSelectNode={onSelect} />
          </div>
        )}
      </div>
    </section>
  );
}

function FlowViewPane({
  selectedId,
  mapQuery,
  scopedMap,
  app,
  incidentNodes,
  autoFocus,
  onSelect,
  onClearApp,
  editing,
  onEditComponent,
}: {
  selectedId: number | null;
  mapQuery: ReturnType<typeof useTopologyMap>;
  scopedMap: MapView | undefined;
  app: number | null;
  incidentNodes?: readonly number[];
  autoFocus: boolean;
  onSelect: (id: number | null) => void;
  onClearApp: () => void;
  editing: boolean;
  onEditComponent: (key: string) => void;
}) {
  const { t } = useTranslation('topology');
  const location = useLocation();
  const saveOverride = useSaveOverride();
  const assignSystem = (key: string, systemName: string) =>
    saveOverride.mutate(
      { component_key: key, action: 'set_system', value: systemName },
      {
        onSuccess: () => toast({ title: t('edit.moved', { name: systemName }), tone: 'ok' }),
        onError: error => toast({ title: t('edit.failed'), description: error.message, tone: 'bad' }),
      },
    );

  const hasContent = Boolean(scopedMap && (scopedMap.components.length > 0 || scopedMap.orphans.length > 0));

  return (
    <section aria-label={t('canvas.label')} className="flex min-h-[420px] min-w-0 flex-1 flex-col lg:min-h-0">
      {scopedMap && mapQuery.isError && (
        <div className="px-4 pt-3 md:px-7">
          <WarningBanner title={t('state.refreshFailed')}>{mapQuery.error.message}</WarningBanner>
        </div>
      )}
      <div className="relative min-h-[420px] flex-1 lg:min-h-0">
        {mapQuery.isPending && <TopologyCanvasSkeleton label={t('state.loading')} />}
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
            <FlowView
              historyKey={location.key}
              search={location.search}
              selectedId={selectedId}
              map={scopedMap}
              incidentNodes={incidentNodes}
              autoFocus={autoFocus}
              onSelectNode={onSelect}
              editing={editing}
              onEditComponent={onEditComponent}
              onAssignSystem={editing ? assignSystem : undefined}
            />
          </div>
        )}
      </div>
    </section>
  );
}

function DeployViewPane({
  mapQuery,
  scopedMap,
  app,
  selectedId,
  selectedCompKey,
  onSelect,
  onClearApp,
}: {
  mapQuery: ReturnType<typeof useTopologyMap>;
  scopedMap: MapView | undefined;
  app: number | null;
  selectedId: number | null;
  selectedCompKey: string | null;
  onSelect: (key: string | null, nodeId?: number) => void;
  onClearApp: () => void;
}) {
  const { t } = useTranslation('topology');
  const hasContent = Boolean(scopedMap && (scopedMap.components.length > 0 || scopedMap.hosts.length > 0));

  const effectiveSelectedKey = useMemo(() => {
    if (selectedId !== null && scopedMap) {
      const matchedComp = scopedMap.components.find(c => c.node_ids.includes(selectedId));
      if (matchedComp) return matchedComp.key;
      if (scopedMap.hosts.some(h => h.id === selectedId)) return `host:${selectedId}`;
    }
    return selectedCompKey;
  }, [selectedId, scopedMap, selectedCompKey]);

  return (
    <section aria-label={t('deploy.label')} className="flex min-w-0 flex-1 flex-col lg:min-h-0">
      {scopedMap && mapQuery.isError && (
        <div className="px-4 pt-3 md:px-7">
          <WarningBanner title={t('state.refreshFailed')}>{mapQuery.error.message}</WarningBanner>
        </div>
      )}
      <div className={`relative flex-1 lg:min-h-0 ${mapQuery.isPending ? 'min-h-[420px]' : ''}`}>
        {mapQuery.isPending && <TopologyCanvasSkeleton label={t('state.loading')} />}
        {mapQuery.isError && !scopedMap && (
          <EmptyState tone="bad" title={t('state.failed')} action={<Button onClick={() => void mapQuery.refetch()}>{t('state.retry')}</Button>}>
            {mapQuery.error.message}
          </EmptyState>
        )}
        {scopedMap && !hasContent && (
          <EmptyState
            title={app ? t('map.emptySystemTitle') : t('deploy.emptyTitle')}
            action={app ? <Button onClick={onClearApp}>{t('state.showAll')}</Button> : undefined}
          >
            {!app ? t('deploy.emptyHelp') : undefined}
          </EmptyState>
        )}
        {scopedMap && hasContent && (
          <div className="topo-fade-in lg:absolute lg:inset-0">
            <DeployView map={scopedMap} selectedKey={effectiveSelectedKey} onSelect={onSelect} />
          </div>
        )}
      </div>
    </section>
  );
}

/** Arriving from an incident whose nodes the topology does not hold: say so instead of focusing anything else. */
export function IncidentNotice({ id, failed, onRetry, onShowAll }: { id: number; failed: boolean; onRetry: () => void; onShowAll: () => void }) {
  const { t } = useTranslation('topology');
  return (
    <div className="ui-reveal px-7 pt-3">
      <WarningBanner
        title={t(failed ? 'incident.loadFailed' : 'incident.noMatch', { id })}
        actions={
          <>
            {failed && <Button size="sm" onClick={onRetry}>{t('state.retry')}</Button>}
            <Button size="sm" onClick={onShowAll}>{t('incident.showAll')}</Button>
          </>
        }
      />
    </div>
  );
}

/** The incident matched only nodes the flow has no component for (a host, a device, a container): name one and offer the deployment view. */
export function IncidentOffFlowNotice({ id, node, onOpenDeploy }: { id: number; node: { kind: TopoNode['kind']; name: string } | null; onOpenDeploy: () => void }) {
  const { t } = useTranslation('topology');
  return (
    <div role="status" className="ui-reveal flex flex-wrap items-center gap-x-2 gap-y-1 px-7 pt-3 text-[13px] text-muted">
      <span className="min-w-0 break-words">
        {node ? t('incident.offFlow', { id, kind: t(`kind.${node.kind}`), name: node.name }) : t('incident.offFlowUnnamed', { id })}
      </span>
      <Button size="sm" variant="ghost" onClick={onOpenDeploy}>{t('incident.openDeploy')}<ArrowRight size={14} aria-hidden /></Button>
    </div>
  );
}

/**
 * "View full map" quiets the automatic focus only for the plain map it opened from incident `from`;
 * arriving with another incident brings it back (leaving the page resets it anyway).
 */
export function showAllAfter(from: number | null, incident: number | undefined): number | null {
  return incident !== undefined && incident !== from ? null : from;
}

function positiveInt(value: string | null): number | undefined {
  const number = Number(value);
  return Number.isInteger(number) && number > 0 ? number : undefined;
}

/**
 * The topology page: flow (?view=flow, default), architecture (?view=arch), and deployment
 * (?view=deploy; legacy ?view=infra redirects here). Selection (?node=) carries across views.
 */
export function TopologyPage() {
  return <RestartMarks><TopologyContent /></RestartMarks>;
}

function TopologyContent() {
  // Start data reads while the locale chunks load, instead of suspending the page before queries mount.
  const { t, ready } = useTranslation(namespaces, { useSuspense: false });
  const actionsId = useId();
  const [showActions, setShowActions] = useState(false);
  const [params, setParams] = useSearchParams();
  const timezone = useTimezone();
  const isAdmin = useIsAdmin();
  const canOperate = useCanOperate();

  const app = positiveInt(params.get('app')) ?? null;
  const incident = positiveInt(params.get('incident'));
  const [shownAllFrom, setShownAllFrom] = useState<number | null>(null);
  const shownAll = showAllAfter(shownAllFrom, incident);
  if (shownAll !== shownAllFrom) setShownAllFrom(shownAll);
  const incidentGraph = useGraph(incident ? { incident } : emptyGraphQuery, incident !== undefined);
  const incidentMatch = incident !== undefined && incidentGraph.data?.incident?.id === incident ? incidentGraph.data.incident : undefined;
  const matched = incidentMatch?.matched?.length ? incidentMatch.matched : null;
  // One request serves all views, node selection and the editor, including when data arrives before translations.
  const mapQuery = useTopologyMap(null);
  const display = useMemo(() => mapQuery.data && instanceNames(mapQuery.data), [mapQuery.data]);
  const scopedMap = useMemo(() => scopeMapByApp(display?.map, app), [display, app]);
  const incidentHit = useMemo(() => {
    const components = scopedMap?.components;
    return matched && components ? pickIncidentHit(components, matched) : null;
  }, [scopedMap, matched]);
  const flowKnown = mapQuery.data !== undefined || mapQuery.isError;
  const incidentNode = matched ? incidentHit?.node ?? (flowKnown ? matched[0] : null) : null;
  const selectedId = params.has('node') ? positiveInt(params.get('node')) ?? null : incidentNode;
  const [selectedCompKey, setSelectedCompKey] = useState<string | null>(null);

  const update = useCallback((change: (next: URLSearchParams) => void) => {
    setParams(previous => {
      const next = new URLSearchParams(previous);
      change(next);
      return next;
    }, { replace: true });
  }, [setParams]);

  // Redirect legacy ?view=infra to ?view=deploy cleanly.
  useEffect(() => {
    if (params.get('view') === 'infra') {
      update(next => {
        next.set('view', 'deploy');
      });
    }
  }, [params, update]);

  const impact = useImpact(selectedId);
  const data = mapQuery.data?.summary;
  useMiddlewareSnapshot(mapQuery.isSuccess && !mapQuery.isPlaceholderData ? data : undefined);
  usePresenceWatch(data?.presence_cursor, selectedId);

  const [discoveryOpen, setDiscoveryOpen] = useState(false);

  const [offlineOpen, setOfflineOpen] = useState(false);
  const waiting = data ? data.offline.nodes + data.offline.edges : 0;
  const knownOffline = data?.offline.known_offline ?? 0;

  // Default view is always flow (链路), remembering only manual tab picks.
  const viewParam = params.get('view');
  const resolvedView: PageViewMode = (() => {
    if (viewParam === 'flow' || viewParam === 'arch' || viewParam === 'deploy') return viewParam;
    if (viewParam === 'infra') return 'deploy';
    if (incident) return 'flow';
    if (positiveInt(params.get('host')) !== undefined || params.get('unmanaged') === 'only') return 'deploy';
    try {
      const saved = localStorage.getItem('picus:topo:view');
      if (saved === 'flow' || saved === 'arch' || saved === 'deploy') return saved;
      if (saved === 'infra') return 'deploy';
    } catch {
      // ignore storage errors
    }
    return 'flow';
  })();

  const keepView = useCallback((next: URLSearchParams) => {
    if (resolvedView === 'arch') next.set('view', 'arch');
    else if (resolvedView === 'deploy') next.set('view', 'deploy');
    else if (!next.has('view')) next.set('view', 'flow');
  }, [resolvedView]);

  const select = useCallback((id: number | null) => {
    update(next => {
      keepView(next);
      if (id === null && incident) next.set('node', '');
      else if (id === null) next.delete('node');
      else next.set('node', String(id));
    });
  }, [update, keepView, incident]);

  const handleSelectFromMap = useCallback((id: number | null) => {
    setSelectedCompKey(null);
    select(id);
  }, [select]);

  const handleSelectDeploy = useCallback((key: string | null, nodeId?: number) => {
    setSelectedCompKey(key);
    if (key === null) {
      select(null);
      return;
    }
    if (nodeId !== undefined) {
      select(nodeId);
    } else {
      select(null);
    }
  }, [select]);

  // Re-scan: start it, then poll the discovery state until the run is over and reload the graph.
  const run = useRunDiscovery();
  const invalidate = useInvalidateTopology();
  const [watchSince, setWatchSince] = useState<number | null>(null);
  const discovery = useDiscovery(watchSince !== null, watchSince !== null || data?.discovery.running === true || discoveryOpen);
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

  useEffect(() => {
    if (watchSince === null || !discovery.isError || discovery.errorUpdatedAt <= watchSince) return;
    setWatchSince(null);
    toast({ title: discovery.error.message, tone: 'bad' });
  }, [watchSince, discovery.isError, discovery.errorUpdatedAt, discovery.error]);

  const scanning = run.isPending || watchSince !== null || (discovery.data ? discovery.data.running : data?.discovery.running === true);
  const rescan = () => {
    run.mutate(undefined, {
      onSuccess: () => setWatchSince(Date.now()),
      onError: error => {
        const busy = error instanceof ApiError && error.status === 409;
        if (busy) setWatchSince(Date.now());
        toast({ title: error.message, tone: busy ? 'neutral' : 'bad' });
      },
    });
  };

  const componentsRequest = useComponentsRequest();
  const profilesRequest = useProfilesRequest();
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState(false);
  const [editKey, setEditKey] = useState<string | null>(null);
  // Deploy needs host metrics. In the other views only relation editors need the full node list.
  const graph = useGraph(emptyGraphQuery, resolvedView === 'deploy' || (canOperate && (editing || selectedId !== null)));
  const setMode = (value: PageViewMode) => {
    try {
      localStorage.setItem('picus:topo:view', value);
    } catch {
      // ignore storage errors
    }
    update(next => {
      next.set('view', value);
      for (const key of ['unmanaged', 'containers', 'interfaces', 'host', 'links', 'type', 'focus', 'depth', 'monitors']) {
        next.delete(key);
      }
    });
  };

  const clearApp = useCallback(() => {
    update(next => {
      keepView(next);
      next.delete('app');
    });
  }, [update, keepView]);

  const initialized = useKept(ready || null);
  if (!initialized) {
    return (
      <div role="status" aria-label={t('common:loading')} className="flex min-h-full flex-col lg:h-full lg:min-h-[640px]">
        <div className="flex items-center gap-3 px-(--page-gutter) py-4">
          <span className="ui-skeleton h-7 w-28 rounded-lg" />
          <span className="ui-skeleton h-8 w-44 rounded-lg" />
          <span className="ui-skeleton ml-auto h-8 w-36 rounded-lg" />
        </div>
        <div className="relative mx-(--page-gutter) mb-4 flex-1">
          <TopologyCanvasSkeleton label={t('common:loading')} />
        </div>
      </div>
    );
  }

  const discoveryLine = data && (
    <span className="whitespace-nowrap text-[13px] text-muted">
      <Popover open={discoveryOpen} onOpenChange={setDiscoveryOpen}>
        <Tooltip content={data.discovery.last_finished_at ? siteTime(data.discovery.last_finished_at, timezone) : ''} disabled={!data.discovery.last_finished_at}>
          <PopoverTrigger asChild>
            <button type="button" className="motion-fast rounded-md px-1 py-0.5 transition-colors hover:bg-panel-2 hover:text-fg">
              {data.discovery.last_finished_at ? t('page.lastScan', { age: formatAge(data.discovery.last_finished_at, data.now) }) : t('page.neverScanned')}
            </button>
          </PopoverTrigger>
        </Tooltip>
        <PopoverContent align="end" className="w-80">
          <Suspense fallback={<Spinner />}><DiscoveryOverview isAdmin={isAdmin} /></Suspense>
        </PopoverContent>
      </Popover>
    </span>
  );

  const offlineEntry = data && (waiting > 0 ? (
    <PendingPill tone="warn" onClick={() => setOfflineOpen(true)}>
      {t('offline.entry', { count: waiting })}
    </PendingPill>
  ) : knownOffline > 0 ? (
    <PendingPill tone="muted" onClick={() => setOfflineOpen(true)}>
      {t('offline.entryKnown', { count: knownOffline })}
    </PendingPill>
  ) : null);

  const unmanagedEntry = data && data.discovery.unmanaged > 0 ? (
    <PendingPill tone="warn" onClick={() => setMode('deploy')}>
      {t('page.unmanaged', { count: data.discovery.unmanaged })}
    </PendingPill>
  ) : null;

  return (
    <div className="flex min-h-full flex-col lg:h-full lg:min-h-[640px]">
      <header className="flex flex-col gap-2.5 px-(--page-gutter) py-4">
        {/* Title, view switch and actions share one row so the canvas keeps the height. */}
        <div className="flex flex-wrap items-center gap-x-2 gap-y-2.5 md:gap-x-4">
          <h1 className="ui-page-heading">{t('page.title')}</h1>
          <Segmented<PageViewMode>
            label={t('view.label')}
            options={[
              { value: 'flow', label: t('view.flow') },
              { value: 'arch', label: t('view.arch') },
              { value: 'deploy', label: t('view.deploy') },
            ]}
            value={resolvedView}
            onChange={setMode}
          />
          <Button
            className="ml-auto md:hidden"
            size="sm"
            aria-label={t('page.actions')}
            aria-controls={actionsId}
            aria-expanded={showActions}
            onClick={() => setShowActions(open => !open)}
          >
            <Ellipsis size={16} aria-hidden />
          </Button>
          {(offlineEntry || unmanagedEntry) && (
            <span className="inline-flex flex-wrap items-center gap-2 max-md:basis-full md:ml-auto">
              {offlineEntry}
              {unmanagedEntry}
            </span>
          )}
          <div id={actionsId} className={`flex flex-wrap items-center gap-2 max-md:basis-full md:ml-auto md:gap-x-3 ${showActions ? '' : 'max-md:hidden'}`}>
            {(discoveryLine || canOperate) && (
              <span className="inline-flex flex-wrap items-center gap-2.5">
                {discoveryLine}
                {canOperate && <Button disabled={scanning} onClick={rescan}>{t(scanning ? 'page.scanning' : 'page.rescan')}</Button>}
              </span>
            )}
            <Button onClick={() => openComponents()}><ScanSearch size={15} aria-hidden />{t('topoRules:entry')}</Button>
            {canOperate && resolvedView === 'flow' && (
              <Button
                aria-pressed={editing}
                variant={editing ? 'primary' : undefined}
                onClick={() => {
                  setEditing(!editing);
                  setEditKey(null);
                  handleSelectFromMap(null);
                }}
              >
                <PencilRuler size={15} aria-hidden />{t(editing ? 'edit.done' : 'edit.enter')}
              </Button>
            )}
            {canOperate && !editing && <Button variant="primary" onClick={() => setCreating(true)}>{t('page.newNode')}</Button>}
          </div>
        </div>
      </header>

      {incident && (incidentMatch ? !incidentMatch.matched?.length : incidentGraph.isError) && (
        <IncidentNotice
          id={incident}
          failed={!incidentMatch}
          onRetry={() => void incidentGraph.refetch()}
          onShowAll={() => {
            setShownAllFrom(incident);
            update(next => {
              next.delete('incident');
              next.delete('app');
              next.delete('node');
              next.set('view', 'flow');
            });
          }}
        />
      )}

      {incident && resolvedView === 'flow' && matched && mapQuery.data && !incidentHit && (
        <IncidentOffFlowNotice
          id={incident}
          node={(incidentGraph.data?.nodes ?? graph.data?.nodes)?.find(node => node.id === matched[0]) ?? null}
          onOpenDeploy={() => update(next => { next.set('view', 'deploy'); })}
        />
      )}

      <div className="topo-workspace relative mx-(--page-gutter) mb-4 flex flex-1 flex-col gap-3.5 lg:min-h-0 lg:flex-row" data-inspecting={selectedId !== null || (editing && resolvedView === 'flow')}>
        {resolvedView === 'arch' ? (
          <ArchViewPane
            selectedId={selectedId}
            mapQuery={mapQuery}
            scopedMap={scopedMap}
            app={app}
            onSelect={handleSelectFromMap}
            onClearApp={clearApp}
          />
        ) : resolvedView === 'flow' ? (
          <FlowViewPane
            selectedId={selectedId}
            mapQuery={mapQuery}
            scopedMap={scopedMap}
            key={incident ?? 'all'}
            app={app}
            incidentNodes={incidentMatch?.matched ?? undefined}
            autoFocus={!incident && shownAll === null}
            onSelect={handleSelectFromMap}
            onClearApp={clearApp}
            editing={editing}
            onEditComponent={setEditKey}
          />
        ) : (
          <DeployViewPane
            mapQuery={mapQuery}
            scopedMap={scopedMap}
            app={app}
            selectedId={selectedId}
            selectedCompKey={selectedCompKey}
            onSelect={handleSelectDeploy}
            onClearApp={clearApp}
          />
        )}

        {editing && resolvedView === 'flow' ? (
          <Suspense fallback={<Spinner />}>
            <EditPanel
              map={mapQuery.data}
              selectedKey={editKey}
              nodes={graph.data?.nodes ?? noNodes}
              onDeselect={() => setEditKey(null)}
              onClose={() => {
                setEditing(false);
                setEditKey(null);
              }}
            />
          </Suspense>
        ) : (
          <OnFirstOpen open={selectedId !== null}>
            <InstanceNames.Provider value={display?.nodes ?? new Map()}>
              <NodePanel
                selectedId={selectedId}
                impact={impact}
                boxSelected={noNodes}
                onClearBox={() => undefined}
                canOperate={canOperate}
                candidates={graph.data?.nodes ?? noNodes}
                onSelect={handleSelectFromMap}
                onLocate={id => handleSelectFromMap(id)}
              />
            </InstanceNames.Provider>
          </OnFirstOpen>
        )}
      </div>

      <OnFirstOpen open={componentsRequest !== null}>
        <ComponentsDrawer />
      </OnFirstOpen>
      <OnFirstOpen open={profilesRequest !== null}>
        <ProfilesDrawer />
      </OnFirstOpen>
      <OnFirstOpen open={creating}>
        <NewNodeDialog open={creating} onOpenChange={setCreating} onCreated={node => handleSelectFromMap(node.id)} />
      </OnFirstOpen>
      <OnFirstOpen open={offlineOpen}>
        <OfflinePanel open={offlineOpen} onClose={() => setOfflineOpen(false)} canOperate={canOperate} defaultTab={waiting === 0 && knownOffline > 0 ? 'known_offline' : 'disconnected'} onSelect={id => handleSelectFromMap(id)} />
      </OnFirstOpen>
    </div>
  );
}
