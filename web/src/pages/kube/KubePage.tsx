import { useQueryClient } from '@tanstack/react-query';
import { RefreshCw, TriangleAlert } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Navigate, Route, Routes, useNavigate, useParams, useSearchParams } from 'react-router';
import { useIsAdmin } from '../../lib/session';
import {
  Button, EmptyState, IconButton, Page, PageHeader, Panel, PinnedPage, Select, SelectContent, SelectItem, SelectSeparator, SelectTrigger, SelectValue, StaleStrip, StatusDot, Tabs, TabsContent, TabsList, TabsTrigger, Tooltip, type Tone,
} from '../../ui';
import { cx } from '../../ui/cx';
import { kubeKey, useClusters, useNamespaces, useOverview, type Cluster } from './api';
import { EventsTab } from './EventsTab';
import { KubeDrawer } from './KubeDrawer';
import { NetworkTab } from './NetworkTab';
import { NodesTab } from './NodesTab';
import { OverviewTab } from './OverviewTab';
import { reasonOf, useReasonText } from './parts';
import { PodsTab } from './PodsTab';
import { WorkloadsTab } from './WorkloadsTab';

const tabs = ['overview', 'nodes', 'workloads', 'pods', 'network', 'events'] as const;
type Tab = (typeof tabs)[number];

/** Overview and nodes are the whole cluster's: the namespace filter reads "all" there, and comes back on the other tabs. */
const clusterWide: Tab[] = ['overview', 'nodes'];

const lastClusterKey = 'picus.kube.cluster';
function remembered(): number {
  try { return Number(window.localStorage.getItem(lastClusterKey)) || 0; } catch { return 0; }
}
function remember(id: number) {
  try { window.localStorage.setItem(lastClusterKey, String(id)); } catch { /* storage blocked: the first cluster is the default */ }
}

const clusterTone = (cluster: Pick<Cluster, 'status'>): Tone => (cluster.status === 'ok' ? 'ok' : cluster.status === '' ? 'neutral' : 'bad');

/** /kube, /kube/:cluster and /kube/:cluster/:tab. */
export function KubePage() {
  return (
    <Routes>
      <Route index element={<ClusterView />} />
      <Route path=":cluster" element={<ClusterView />} />
      <Route path=":cluster/:tab" element={<ClusterView />} />
      <Route path="*" element={<Navigate to="/kube" replace />} />
    </Routes>
  );
}

function ClusterView() {
  const { t } = useTranslation('kube');
  const params = useParams();
  const [search] = useSearchParams();
  const clusters = useClusters();
  const admin = useIsAdmin();
  const navigate = useNavigate();
  const items = clusters.data?.items ?? [];
  const id = Number(params.cluster) || 0;
  const cluster = items.find(item => item.id === id);
  const tab = tabs.find(value => value === params.tab);

  useEffect(() => { if (cluster) remember(cluster.id); }, [cluster]);

  if (clusters.isPending) return <HeaderSkeleton />;
  if (clusters.isError && !clusters.data) {
    return (
      <Page>
        <PageHeader title={t('title')} />
        <Panel>
          <EmptyState
            tone="bad"
            icon={<TriangleAlert size={18} strokeWidth={1.8} />}
            title={clusters.error.message}
            action={<Button size="sm" onClick={() => void clusters.refetch()}>{t('retry')}</Button>}
          />
        </Panel>
      </Page>
    );
  }
  if (items.length === 0) {
    return (
      <Page>
        <PageHeader title={t('title')} />
        <Panel>
          <EmptyState
            title={admin ? t('empty.admin') : t('empty.viewer')}
            action={admin ? <Button variant="primary" onClick={() => navigate('/settings/kubernetes')}>{t('empty.add')}</Button> : undefined}
          />
        </Panel>
      </Page>
    );
  }
  if (!cluster) {
    const fallback = items.find(item => item.id === remembered()) ?? items[0];
    return <Navigate to={`/kube/${fallback.id}/overview`} replace />;
  }
  if (!tab) {
    const namespace = search.get('namespace');
    return <Navigate to={`/kube/${cluster.id}/overview${namespace ? `?namespace=${encodeURIComponent(namespace)}` : ''}`} replace />;
  }
  return <ClusterPage cluster={cluster} clusters={items} clustersError={clusters.isError} onRetryClusters={() => void clusters.refetch()} tab={tab} />;
}

function ClusterPage({ cluster, clusters, clustersError, onRetryClusters, tab }: { cluster: Cluster; clusters: Cluster[]; clustersError: boolean; onRetryClusters: () => void; tab: Tab }) {
  const { t } = useTranslation('kube');
  const navigate = useNavigate();
  const [search, setSearch] = useSearchParams();
  const namespace = search.get('namespace') ?? '';
  const overview = useOverview(cluster.id);
  const liveReason = overview.isError && !overview.data ? reasonOf(overview.error) : null;
  const effectiveCluster: Cluster = liveReason
    ? { ...cluster, status: liveReason.code, status_params: liveReason.params }
    : cluster;
  const effectiveClusters = liveReason
    ? clusters.map(item => (item.id === cluster.id ? effectiveCluster : item))
    : clusters;
  // Another cluster or tab starts clean but for the namespace (dropped with the cluster).
  const go = (next: { cluster?: number; tab?: Tab }) => {
    const ns = next.cluster && next.cluster !== cluster.id ? '' : namespace;
    navigate(`/kube/${next.cluster ?? cluster.id}/${next.tab ?? tab}${ns ? `?namespace=${encodeURIComponent(ns)}` : ''}`);
  };
  // Another namespace keeps the tab's filters and starts again from the first page.
  const setNamespace = (value: string) => {
    const next = new URLSearchParams(search);
    if (value) next.set('namespace', value);
    else next.delete('namespace');
    next.delete('page');
    next.delete('ipage');
    setSearch(next);
  };

  const head = (
    <>
      <PageHeader
        title={t('title')}
        actions={(
          <div className="flex flex-wrap items-center gap-2">
            <ClusterSwitch cluster={effectiveCluster} clusters={effectiveClusters} onChange={id => go({ cluster: id, tab: 'overview' })} />
            <NamespaceSelect cluster={cluster.id} value={clusterWide.includes(tab) ? '' : namespace} disabled={clusterWide.includes(tab)} onChange={setNamespace} />
            <RefreshButton cluster={cluster.id} />
          </div>
        )}
      />
      <TabsList aria-label={t('tabs.label')}>
        {tabs.map(value => <TabsTrigger key={value} value={value} className="motion-fast whitespace-nowrap transition-colors">{t(`tabs.${value}`)}</TabsTrigger>)}
      </TabsList>
      {clustersError && <StaleStrip onRetry={onRetryClusters} />}
    </>
  );

  // The lists pin their own header and card; the overview is a board that scrolls as one, and so does the network tab (two lists).
  return (
    <Tabs activationMode="manual" value={tab} onValueChange={value => go({ tab: value as Tab })} className="flex min-h-0 flex-col md:h-full">
      {tab === 'overview' && (
        <PinnedPage header={head} scrollKey={tab}>
          <TabsContent value="overview" className="page-enter pt-0"><OverviewTab cluster={cluster} /></TabsContent>
        </PinnedPage>
      )}
      {tab === 'nodes' && <NodesTab cluster={cluster.id} head={head} />}
      {tab === 'workloads' && <WorkloadsTab cluster={cluster.id} head={head} />}
      {tab === 'pods' && <PodsTab cluster={cluster.id} head={head} />}
      {tab === 'network' && <NetworkTab cluster={cluster.id} head={head} />}
      {tab === 'events' && <EventsTab cluster={cluster.id} head={head} />}
      <KubeDrawer cluster={cluster.id} />
    </Tabs>
  );
}

function ClusterSwitch({ cluster, clusters, onChange }: { cluster: Cluster; clusters: Cluster[]; onChange: (id: number) => void }) {
  const { t } = useTranslation('kube');
  const reasonText = useReasonText();
  const statusText = cluster.status === 'ok' ? t('cluster.ok') : cluster.status === '' ? t('cluster.unchecked') : reasonText({ code: cluster.status, params: cluster.status_params });
  if (clusters.length === 1) {
    return (
      <Tooltip content={statusText}>
        <span tabIndex={0} className="inline-flex h-8 items-center gap-2 whitespace-nowrap rounded-lg border border-line bg-panel px-2.5 text-[13px] font-medium outline-offset-2">
          <StatusDot tone={clusterTone(cluster)} />{cluster.name}
        </span>
      </Tooltip>
    );
  }
  return (
    <div className="w-[min(200px,calc(50vw-2rem))]"><Select value={String(cluster.id)} onValueChange={value => onChange(Number(value))}>
      <SelectTrigger aria-label={t('cluster.label')} className="font-medium"><SelectValue /></SelectTrigger>
      <SelectContent>
        {clusters.map(item => (
          <SelectItem key={item.id} value={String(item.id)}>
            <span className="inline-flex items-center gap-2"><StatusDot tone={clusterTone(item)} />{item.name}</span>
          </SelectItem>
        ))}
      </SelectContent>
    </Select></div>
  );
}

/** Radix Select cannot hold an empty value, so "all namespaces" is this word in the control and nothing in the URL. */
const allNamespaces = '__all__';

function NamespaceSelect({ cluster, value, disabled, onChange }: { cluster: number; value: string; disabled: boolean; onChange: (value: string) => void }) {
  const { t } = useTranslation('kube');
  const namespaces = useNamespaces(cluster);
  const names = (namespaces.data?.items ?? []).map(item => item.name);
  if (value && !names.includes(value)) names.unshift(value);
  return (
    <div className="w-[min(200px,calc(50vw-2rem))]"><Select value={value || allNamespaces} onValueChange={next => onChange(next === allNamespaces ? '' : next)} disabled={disabled}>
      <SelectTrigger aria-label={t('namespace.label')}>
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        <SelectItem value={allNamespaces}>{t('namespace.all')}</SelectItem>
        {names.length > 0 && <SelectSeparator />}
        {names.map(name => <SelectItem key={name} value={name}><span className="font-mono text-xs">{name}</span></SelectItem>)}
      </SelectContent>
    </Select></div>
  );
}

/** Refreshes what is on screen; the arrows turn until the answers are in. */
function RefreshButton({ cluster }: { cluster: number }) {
  const { t } = useTranslation('kube');
  const client = useQueryClient();
  const [asked, setAsked] = useState(false);
  const timer = useRef<number>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  const refresh = async () => {
    setAsked(true);
    window.clearTimeout(timer.current);
    await client.refetchQueries({ queryKey: kubeKey(cluster), type: 'active' });
    // One full turn at least, so a fast answer still reads as "done".
    timer.current = window.setTimeout(() => setAsked(false), 500);
  };
  return (
    <IconButton label={t('refresh')} onClick={() => void refresh()} className="size-8 border border-line bg-panel">
      <RefreshCw size={15} aria-hidden className={cx(asked && 'animate-spin text-accent-fg')} />
    </IconButton>
  );
}

function HeaderSkeleton() {
  const { t } = useTranslation('kube');
  return (
    <Page>
      <PageHeader title={t('title')} actions={<span aria-hidden className="ui-skeleton h-8 w-72 max-w-full rounded-lg" />} />
      <div role="status" aria-label={t('loading')} className="flex flex-col gap-3">
        <span className="ui-skeleton h-[34px] w-[420px] max-w-full rounded-md" />
        <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
          {[0, 1, 2, 3].map(index => <span key={index} className="ui-skeleton h-[92px] rounded-[10px]" />)}
        </div>
      </div>
    </Page>
  );
}
