import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { useMe } from '../../lib/session';
import { Button, EmptyState, PageHeader, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Switch, toast, ToggleChips, WarningBanner } from '../../ui';
import { useTimezone } from '../incidents/time';
import { useDiscovery, useGraph, useImpact, useInvalidateTopology, usePresenceWatch, useRunDiscovery, type Coded, type GraphQuery, type Layer, type NodeKind } from './api';
import { TopologyCanvas } from './Canvas';
import { codeText, formatAge, siteTime } from './format';
import { layerOrder, typeChips, type TypeChip } from './labels';
import { NewNodeDialog } from './NewNodeDialog';
import { NodePanel } from './NodePanel';
import { OfflinePanel } from './OfflinePanel';
import { RestartMarks } from '../restarts/RestartMark';
import { viewGraph, viewShows, type ViewMode } from './view';

const chipBase = 'motion-fast min-h-[30px] whitespace-nowrap rounded-full border px-3 text-[13px] font-medium transition-colors';
const chipOn = `${chipBase} border-accent bg-accent-soft text-accent-text`;
const chipOff = `${chipBase} border-line-strong text-muted hover:text-fg`;
const linkButton = 'motion-fast inline-flex h-[34px] items-center rounded-lg border border-line-strong bg-panel px-3 text-[13px] font-medium text-fg transition-colors hover:bg-panel-2';
const allApps = 'all';

/** The type chips that make sense in the call flow. */
const flowChips = typeChips.filter(chip => chip.kinds.some(kind => viewShows('flow', kind)));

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
 * ?view=infra (the deployment view; the call flow otherwise), ?app=<application id>, ?type=<chip>, ?unmanaged=only, ?interfaces=1, ?containers=1, ?incident=<id> (with
 * ?scope=all to look past it), ?collapsed=<layer,layer> and ?node=<selected node id>.
 */
export function TopologyPage() {
  const { t } = useTranslation('topology');
  const [params, setParams] = useSearchParams();
  const me = useMe();
  const timezone = useTimezone();
  const canOperate = me.data?.role === 'admin' || me.data?.role === 'operator';

  const app = positiveInt(params.get('app'));
  const type = (typeChips.find(chip => chip.key === params.get('type'))?.key ?? null) as TypeChip | null;
  const onlyUnmanaged = params.get('unmanaged') === 'only';
  const interfaces = params.get('interfaces') === '1';
  const containers = params.get('containers') === '1';
  const incident = positiveInt(params.get('incident'));
  const incidentScope = incident !== undefined && params.get('scope') !== 'all';
  const selectedId = positiveInt(params.get('node')) ?? null;
  const collapsedParam = params.get('collapsed') ?? '';
  const collapsed = useMemo(() => new Set(layerOrder.filter(layer => collapsedParam.split(',').includes(layer))), [collapsedParam]);

  const update = useCallback((change: (next: URLSearchParams) => void) => {
    setParams(previous => {
      const next = new URLSearchParams(previous);
      change(next);
      return next;
    }, { replace: true });
  }, [setParams]);
  const setParam = (key: string, value: string | null) => update(next => (value === null ? next.delete(key) : next.set(key, value)));
  const writeCollapsed = (next: URLSearchParams, layers: Set<Layer>) => {
    const list = layerOrder.filter(layer => layers.has(layer));
    if (list.length) next.set('collapsed', list.join(','));
    else next.delete('collapsed');
  };

  // The box selection is a passing look at a few nodes, so it stays out of the URL.
  const [boxIds, setBoxIds] = useState<number[]>([]);
  const select = useCallback((id: number | null) => {
    setBoxIds([]);
    update(next => (id === null ? next.delete('node') : next.set('node', String(id))));
  }, [update]);
  const boxSelect = useCallback((ids: number[]) => {
    setBoxIds(ids);
    if (ids.length > 0) update(next => next.delete('node'));
  }, [update]);
  const toggleLayer = useCallback((layer: Layer) => update(next => {
    const layers = new Set(layerOrder.filter(item => (next.get('collapsed') ?? '').split(',').includes(item)));
    if (layers.has(layer)) layers.delete(layer);
    else layers.add(layer);
    writeCollapsed(next, layers);
  }), [update]);

  // A node found with the search box: expand its layer if needed, select it, and center on it.
  const [locate, setLocate] = useState<{ id: number; seq: number } | null>(null);

  const query = useMemo<GraphQuery>(() => ({
    kinds: type ? [...(typeChips.find(chip => chip.key === type)?.kinds ?? [])] as NodeKind[] : undefined,
    app,
    incident: incidentScope ? incident : undefined,
    interfaces,
    containers,
  }), [type, app, incidentScope, incident, interfaces, containers]);
  const graph = useGraph(query);
  const impact = useImpact(selectedId);
  const data = graph.data;
  // A round that changed what is seen refreshes the page at once.
  usePresenceWatch(data?.presence_cursor);
  const hideOffline = params.get('offline') === 'hide';
  const [offlineOpen, setOfflineOpen] = useState(false);
  const waiting = data ? data.offline.nodes + data.offline.edges : 0;
  const anyGone = (data?.nodes ?? []).some(node => node.presence?.state === 'disconnected' || node.presence?.state === 'known_offline')
    || (data?.edges ?? []).some(edge => edge.presence?.state === 'disconnected' || edge.presence?.state === 'known_offline');

  // The call flow unless the deployment view is asked for, or the URL points at what only it shows
  // (a machine selected from elsewhere, a machine filter), or the call flow would have nothing to show.
  const shown = useMemo(() => {
    const allNodes = data?.nodes ?? [];
    const nodes = onlyUnmanaged ? allNodes.filter(node => node.discovered) : allNodes;
    const selectedKind = nodes.find(node => node.id === selectedId)?.kind;
    const flow = viewGraph('flow', nodes, data?.edges ?? []);
    const infra = params.get('view') === 'infra' || containers || interfaces || onlyUnmanaged || (type !== null && !flowChips.some(chip => chip.key === type))
      || (selectedKind !== undefined && !viewShows('flow', selectedKind)) || (flow.nodes.length === 0 && nodes.length > 0);
    return infra ? { mode: 'infra' as ViewMode, visible: viewGraph('infra', nodes, data?.edges ?? []) } : { mode: 'flow' as ViewMode, visible: flow };
  }, [data, onlyUnmanaged, params, containers, interfaces, type, selectedId]);
  const { mode, visible } = shown;
  const fitKey = JSON.stringify([mode, query, onlyUnmanaged, collapsedParam]);
  const boxSet = useMemo(() => new Set(boxIds), [boxIds]);
  const boxNodes = useMemo(() => visible.nodes.filter(node => boxSet.has(node.id)), [visible.nodes, boxSet]);

  const locateNode = useCallback((id: number) => {
    const target = visible.nodes.find(node => node.id === id);
    const layer = target?.layer;
    setBoxIds([]);
    update(next => {
      next.set('node', String(id));
      // Going to a node that is hidden as gone shows what is gone again.
      if (target?.presence && (target.presence.state === 'disconnected' || target.presence.state === 'known_offline')) next.delete('offline');
      const layers = new Set(layerOrder.filter(item => (next.get('collapsed') ?? '').split(',').includes(item)));
      if (layer && layers.delete(layer)) writeCollapsed(next, layers);
    });
    setLocate(previous => ({ id, seq: (previous?.seq ?? 0) + 1 }));
  }, [visible.nodes, update]);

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
  const showUnmanaged = () => update(next => { next.delete('type'); next.set('unmanaged', 'only'); });
  const setMode = (value: ViewMode) => update(next => {
    if (value === 'infra') return next.set('view', 'infra');
    // What only the deployment view shows goes with it.
    for (const key of ['view', 'unmanaged', 'containers', 'interfaces']) next.delete(key);
    if (!flowChips.some(chip => chip.key === next.get('type'))) next.delete('type');
    const selectedKind = data?.nodes?.find(node => node.id === selectedId)?.kind;
    if (selectedKind && !viewShows('flow', selectedKind)) next.delete('node');
  });
  const chips = mode === 'flow' ? flowChips : typeChips;
  const clearFilters = () => update(next => { for (const key of ['app', 'type', 'unmanaged', 'interfaces', 'containers']) next.delete(key); if (incident !== undefined) next.set('scope', 'all'); });

  const discoveryLine = data && (
    <span className="whitespace-nowrap text-[13px] text-muted">
      {data.discovery.last_finished_at
        ? <span title={siteTime(data.discovery.last_finished_at, timezone)}>{t('page.lastScan', { age: formatAge(data.discovery.last_finished_at, data.now) })}</span>
        : t('page.neverScanned')}
      {data.discovery.unmanaged > 0 && (
        <> · <button type="button" onClick={showUnmanaged} className="text-accent-fg hover:text-accent-text hover:underline">{t('page.unmanaged', { count: data.discovery.unmanaged })}</button></>
      )}
    </span>
  );
  // What waits for a person: quiet, one line; it only shows when there is something to decide.
  const offlineEntry = data && waiting > 0 && (
    <button
      type="button"
      onClick={() => setOfflineOpen(true)}
      className="topo-pop motion-fast inline-flex h-[30px] items-center gap-2 rounded-full border border-warn/35 bg-warn-soft/40 px-3 text-[13px] text-warn transition-colors hover:border-warn/60 hover:bg-warn-soft/70"
      data-shown="true"
    >
      <span aria-hidden className="size-1.5 rounded-full bg-warn" />
      {t('offline.entry', { count: waiting })}
    </button>
  );
  const incidentUnmatched = incidentScope && data?.incident && (data.incident.matched ?? []).length === 0 ? data.incident : null;
  const warnings = data?.warnings ?? [];

  return (
    <div className="flex h-full min-h-[640px] flex-col">
      <header className="flex flex-col gap-2.5 border-b border-panel-2 px-7 pb-3 pt-4">
        <PageHeader
          title={t('page.title')}
          actions={
            <>
              {offlineEntry}
              {discoveryLine}
              {/* Changing the topology is for operators and admins; a viewer gets no buttons that would only be refused. */}
              {canOperate && <Button disabled={scanning} onClick={rescan}>{t(scanning ? 'page.scanning' : 'page.rescan')}</Button>}
              {canOperate && <Button variant="primary" onClick={() => setCreating(true)}>{t('page.newNode')}</Button>}
            </>
          }
        />

        <div className="flex flex-wrap items-center gap-2">
          <ToggleChips<ViewMode>
            single
            aria-label={t('view.label')}
            options={[{ value: 'flow', label: t('view.flow') }, { value: 'infra', label: t('view.infra') }]}
            value={[mode]}
            onChange={([value]) => setMode(value)}
            className="mr-1"
          />
          <Select value={app ? String(app) : allApps} onValueChange={value => setParam('app', value === allApps ? null : value)}>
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
          <button type="button" aria-pressed={type === null} onClick={() => setParam('type', null)} className={type === null ? chipOn : chipOff}>{t('filter.all')}</button>
          {chips.map(chip => (
            <button key={chip.key} type="button" aria-pressed={type === chip.key} onClick={() => setParam('type', chip.key)} className={type === chip.key ? chipOn : chipOff}>{t(`chip.${chip.key}`)}</button>
          ))}
          {onlyUnmanaged && (
            <button type="button" aria-pressed="true" onClick={() => setParam('unmanaged', null)} className={chipOn} title={t('filter.clearUnmanaged')}>{t('filter.onlyUnmanaged')} ×</button>
          )}
          {data && <span className="text-xs text-dim">{t('filter.counts', { nodes: visible.nodes.length, edges: visible.edges.length, total: data.total_nodes })}</span>}
          <span className="ml-auto flex flex-wrap items-center gap-x-4">
            {incident !== undefined && (
              <FilterSwitch
                label={t('filter.incidentOnly')}
                checked={incidentScope}
                onChange={checked => setParam('scope', checked ? null : 'all')}
                title={data?.incident ? t('filter.incidentTitle', { id: data.incident.id, title: data.incident.title }) : undefined}
              />
            )}
            {anyGone && <FilterSwitch label={t('filter.showOffline')} checked={!hideOffline} onChange={checked => setParam('offline', checked ? null : 'hide')} />}
            {mode === 'infra' && (
              <>
                <FilterSwitch label={t('filter.containers')} checked={containers} onChange={checked => setParam('containers', checked ? '1' : null)} />
                <FilterSwitch label={t('filter.interfaces')} checked={interfaces} onChange={checked => setParam('interfaces', checked ? '1' : null)} />
              </>
            )}
          </span>
        </div>
      </header>

      <div className="flex min-h-0 flex-1 flex-col lg:flex-row">
        <section aria-label={t('canvas.label')} className="flex min-h-[480px] min-w-0 flex-1 flex-col">
          {data && (graph.isError || warnings.length > 0 || incidentUnmatched) && (
            <div className="flex flex-col gap-2 px-7 pt-3">
              {graph.isError && <WarningBanner title={t('state.refreshFailed')}>{graph.error.message}</WarningBanner>}
              {warnings.map((warning, index) => (
                <WarningBanner key={index} title={warningTitle(warning)}>{typeof warning.params?.detail === 'string' ? warning.params.detail : undefined}</WarningBanner>
              ))}
              {incidentUnmatched && (
                <WarningBanner title={t(incidentUnmatched.reason === 'not_found' ? 'warning.incidentNotFound' : 'warning.incidentNoMatch', { id: incidentUnmatched.id })}>
                  {incidentUnmatched.reason ? codeText('incidentReason', incidentUnmatched.reason) : undefined}
                </WarningBanner>
              )}
            </div>
          )}
          <div className="relative min-h-0 flex-1">
            {graph.isPending && <EmptyState title={t('state.loading')} />}
            {graph.isError && !data && (
              <EmptyState tone="bad" title={t('state.failed')} action={<Button onClick={() => void graph.refetch()}>{t('state.retry')}</Button>}>{graph.error.message}</EmptyState>
            )}
            {data && data.total_nodes === 0 && (
              <EmptyState
                title={t('state.emptyTitle')}
                action={
                  <span className="flex gap-2">
                    <Link to="/settings/edge" className={linkButton}>{t('state.emptyEdgeLink')}</Link>
                    <Link to="/settings/discovery" className={linkButton}>{t('state.emptySnmpLink')}</Link>
                  </span>
                }
              >
                {t('state.emptyHelp')}
              </EmptyState>
            )}
            {data && data.total_nodes > 0 && visible.nodes.length === 0 && (
              <EmptyState title={t('state.noMatchTitle')} action={<Button onClick={clearFilters}>{t('state.showAll')}</Button>} />
            )}
            {data && visible.nodes.length > 0 && (
              <div className="topo-fade-in absolute inset-0">
                <RestartMarks>
                  <TopologyCanvas
                    mode={mode}
                    nodes={visible.nodes}
                    edges={visible.edges}
                    selectedId={selectedId}
                    impact={impact.data}
                    onSelect={select}
                    boxSelected={boxSet}
                    onBoxSelect={boxSelect}
                    collapsed={collapsed}
                    onToggleLayer={toggleLayer}
                    locate={locate}
                    onLocate={locateNode}
                    fitKey={fitKey}
                    hideOffline={hideOffline}
                  />
                </RestartMarks>
              </div>
            )}
          </div>
        </section>
        <NodePanel selectedId={selectedId} impact={impact} boxSelected={boxNodes} onClearBox={() => setBoxIds([])} canOperate={canOperate} onSelect={select} />
      </div>

      <NewNodeDialog open={creating} onOpenChange={setCreating} onCreated={node => select(node.id)} />
      <OfflinePanel open={offlineOpen} onClose={() => setOfflineOpen(false)} canOperate={canOperate} onSelect={locateNode} />
    </div>
  );
}
