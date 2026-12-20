import { TrendScope } from '../telemetry/TrendScope';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { BellPlus, ChartLine, ChevronRight, Cpu, GitBranch, RotateCcw, ScrollText, Server, ShieldCheck, Waypoints } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useLocation, useParams, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { usePageSubject } from '../../lib/assistantDock';
import { DetailGrid, FactList } from '../../../packages/ui/src/detail.js';
import { AskAssistant, Badge, Button, buttonClass, EmptyState, InfoTip, Page, Panel, Popover, PopoverContent, PopoverTrigger, SearchBox, StaleStrip, StatusDot, Tabs, TabsContent, TabsList, TabsTrigger, Tooltip } from '../../ui';
import { ChangesPanel } from '../home/ChangesPanel';
import { HomePanel } from '../home/parts';
import { RestartsPanel } from '../restarts/RestartsPanel';
import { SilenceButton } from '../silences/SilenceButton';
import {
  fetchApmCoverage,
  fetchApmEndpoints,
  fetchApmLatency,
  fetchApmProfiles,
  hasEbpfInstrumentation,
  useApmCapabilities,
  type ApmCoverage,
  type ApmServiceSelector,
} from '../telemetry/apmApi';
import { defaultRangeSeconds, errorMessage, fixedRange, parseRangeSeconds, rangeToIso, TimeRangePicker, useTelemetryConfig, useTimeRange, type TimeRange } from '../telemetry/common';
import { FlamegraphPanel } from '../telemetry/FlamegraphPanel';
import { metricsHref, observationWindow, scopedLogsHref, serviceCallsQuery, tracesHref } from '../telemetry/links';
import { serviceContext, serviceTopologyHref } from '../telemetry/serviceContext';
import { reasonText } from '../topology/format';
import { statusTone } from '../topology/labels';
import { ResourceTrends } from '../topology/ResourceTrends';
import { useService, useServiceChanges, type AssetRelation, type ServiceDetail as Service } from './api';
import { AssetHeader, Crumbs, JumpLink, Missing, NodeStatus, ObservedTime, Rows, sourceText, TypeChip } from './blocks';
import { nodeHref } from './HostWorkloads';
import { RelatedIncidents } from './RelatedIncidents';
import {
  ApmAlertTemplatesDrawer,
  HeroSummaryStrip,
  ServiceDependenciesTab,
  ServiceEndpointsTab,
  ServiceInstancesTab,
  ServiceLatencyGrid,
  TopEndpointsPair,
} from './ServiceApmPanels';

type ServiceTab = 'overview' | 'endpoints' | 'instances' | 'dependencies' | 'profiling';

/** `/services/:id`: full-screen APM workbench for one service. */
export function ServiceDetail() {
  const { t } = useTranslation(['devices', 'topology']);
  const id = Number(useParams().id);
  const query = useService(id);
  const [params] = useSearchParams();
  const search = serviceContext(params).toString();
  const list = search ? `/services?${search}` : '/services';
  const crumbs = [{ label: t('service.list'), to: list }];

  if (query.data) {
    const { service, now } = query.data;
    const identity = JSON.stringify([id, service.name, service.namespace ?? '', service.environment ?? '']);
    return <ServiceView key={identity} service={service} now={now} crumbs={crumbs} stale={query.isError} onRetry={() => void query.refetch()} />;
  }
  const missing = query.error instanceof ApiError && query.error.status === 404;
  return (
    <Page>
      <Crumbs items={crumbs} />
      {query.isPending ? (
        <div role="status" aria-label={t('common:loading')} className="flex flex-col gap-4">
          <span aria-hidden className="ui-skeleton h-7 w-64 rounded-md" />
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 xl:grid-cols-6">
            {Array.from({ length: 6 }, (_, idx) => <span key={idx} aria-hidden className="ui-skeleton h-[86px] rounded-[10px]" />)}
          </div>
          <span aria-hidden className="ui-skeleton h-[340px] rounded-[10px]" />
        </div>
      ) : missing || !Number.isInteger(id) || id <= 0 ? (
        <Panel>
          <EmptyState icon={<Server size={18} strokeWidth={1.8} />} title={t('service.notFound')} action={<Link to={list} className={buttonClass()}>{t('service.backToList')}</Link>} />
        </Panel>
      ) : (
        <Panel>
          <EmptyState tone="bad" title={t('service.loadFailed', { reason: query.error?.message ?? '' })} action={<Button size="sm" onClick={() => void query.refetch()}>{t('list.retry')}</Button>} />
        </Panel>
      )}
    </Page>
  );
}

function ServiceMetadata({ service, now, coverage, coverageError, retry }: {
  service: Service; now: string; coverage?: ApmCoverage; coverageError: Error | null; retry: () => void;
}) {
  const { t } = useTranslation(['devices', 'topology', 'telemetry']);
  const sources = (service.sources ?? []).map(sourceText);
  const callerOnly = service.reason?.code === 'not_traced' && service.sources?.includes('traces');
  return (
    <HomePanel className="grow" title={t('service.overview')}>
      <DetailGrid className="px-4 py-3.5" missing={t('values.noData')} fields={[
        {
          label: t('service.status'), fullWidth: true,
          value: <NodeStatus status={service.status} reason={service.reason} />,
          note: service.reason && (callerOnly ? t('service.callerOnly') : reasonText(service.reason)),
        },
        { label: t('middleware.columns.sources'), value: sources.length ? sources.join(t('topology:list.separator')) : null },
        {
          label: t('history.traceSample'), fullWidth: true,
          value: coverageError ? (
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-warn">{errorMessage(coverageError)}</span>
              <Button size="sm" onClick={retry}>{t('list.retry')}</Button>
            </div>
          ) : coverage ? (
            <FactList layout="inline" facts={[
              { label: t('history.inspected'), value: coverage.traces_inspected },
              { label: t('history.incompleteTrace'), value: coverage.partial_traces },
              { label: t('history.unavailable'), value: coverage.traces_unavailable },
            ]} />
          ) : t('common:loading'),
          note: coverage && [
            coverage.source,
            t(coverage.search_limit_reached ? 'telemetry:apm.traceMatchesLimited' : 'telemetry:apm.traceMatches', { traces: coverage.traces_found }),
            t('telemetry:apm.samplingUnknown'),
          ].filter(Boolean).join(' · '),
        },
        {
          label: t('middleware.columns.lastSeen'), fullWidth: true,
          value: service.last_seen_at ? <ObservedTime at={service.last_seen_at} now={now} /> : service.sources?.includes('manual') ? t('middleware.manual') : null,
        },
      ]} />
    </HomePanel>
  );
}

function RelationRow({ relation }: { relation: AssetRelation }) {
  const { t } = useTranslation(['devices', 'topology']);
  const [params] = useSearchParams();
  const { node } = relation;
  return (
    <li className="border-t border-panel-2 first:border-t-0">
      <Link to={nodeHref(node, params)} data-quiet-focus className="group motion-fast flex items-center gap-3 px-4 py-2.5 text-[13px] transition-colors hover:bg-panel-2 focus-visible:bg-panel-2">
        <TypeChip node={node} />
        <span className="min-w-0 flex-1 truncate font-mono text-xs font-medium text-fg">{node.name}</span>
        {(relation.stale || node.stale) && <Badge tone="warn">{t('middleware.stale')}</Badge>}
        <NodeStatus status={node.status} reason={node.reason} />
        <ChevronRight size={14} aria-hidden className="motion-fast shrink-0 text-dim transition-transform group-hover:translate-x-0.5" />
      </Link>
    </li>
  );
}

function relationRank(relation: AssetRelation): number {
  const { status } = relation.node;
  if (status === 'bad') return 0;
  if (status === 'warn') return 1;
  if (relation.stale || relation.node.stale) return 2;
  if (status === 'offline') return 3;
  if (status === 'unknown') return 4;
  if (status === 'idle') return 5;
  return 6;
}

function RunsOnInline({ items }: { items: AssetRelation[] }) {
  const { t } = useTranslation('devices');
  const [params] = useSearchParams();
  const [search, setSearch] = useState('');
  const sorted = useMemo(() => [...items].sort((a, b) => relationRank(a) - relationRank(b)), [items]);
  const needle = search.trim().toLowerCase();
  const filtered = useMemo(
    () => (needle ? sorted.filter(item => item.node.name.toLowerCase().includes(needle)) : sorted),
    [sorted, needle],
  );
  if (sorted.length === 0) {
    return (
      <Tooltip content={t('service.noHost')}>
        <span className="cursor-default text-muted">{t('middleware.noHost')}</span>
      </Tooltip>
    );
  }
  const shown = sorted.slice(0, 2);
  const rest = sorted.length - shown.length;
  return (
    <span className="flex min-w-0 max-w-full flex-wrap items-center gap-1.5">
      {shown.map(relation => {
        const { node } = relation;
        const stale = relation.stale || node.stale;
        const tip = stale ? `${node.name} · ${t('middleware.stale')}` : node.name;
        return (
          <Tooltip key={node.id} content={tip}>
            <Link
              to={nodeHref(node, params)}
              className="motion-fast inline-flex min-w-0 max-w-full items-center gap-1.5 rounded-md border border-line bg-panel px-2 py-0.5 text-xs transition-colors hover:border-line-strong hover:bg-panel-2"
            >
              <StatusDot tone={statusTone[node.status]} size="xs" />
              <span className="max-w-[180px] truncate font-mono text-xs text-fg">{node.name}</span>
              {stale && <span aria-label={t('middleware.stale')} className="size-1.5 shrink-0 rounded-full bg-warn" />}
            </Link>
          </Tooltip>
        );
      })}
      {rest > 0 && (
        <Popover>
          <PopoverTrigger asChild>
            <button
              type="button"
              className="motion-fast inline-flex items-center rounded-md border border-line bg-panel px-1.5 py-0.5 font-mono text-xs text-muted transition-colors hover:border-line-strong hover:bg-panel-2 hover:text-fg"
            >
              +{rest}
            </button>
          </PopoverTrigger>
          <PopoverContent align="start" className="w-[min(22rem,calc(100vw-2rem))] p-0">
            {sorted.length > 8 && (
              <div className="border-b border-line p-2">
                <SearchBox
                  value={search}
                  onChange={setSearch}
                  label={t('history.search')}
                  placeholder={t('history.search')}
                  className="w-full"
                />
              </div>
            )}
            <ul className="ui-scroll max-h-[280px] overflow-y-auto">
              {filtered.map(item => <RelationRow key={item.node.id} relation={item} />)}
            </ul>
          </PopoverContent>
        </Popover>
      )}
    </span>
  );
}

function Changes({ id }: { id: number }) {
  const { t } = useTranslation(['devices', 'home']);
  const changes = useServiceChanges(id);
  if (changes.data?.state === 'no_managed_host') {
    return (
      <HomePanel title={t('home:changes.title')}>
        <Missing>{t('service.noManagedHost')}</Missing>
      </HomePanel>
    );
  }
  return <ChangesPanel query={changes} hint={t('service.changesHint')} scrollHeight="md" scrollAt="max"
    className="@[1040px]:min-h-60 @[1040px]:max-h-none @[1040px]:[contain:size]" />;
}

function Jumps({ service }: { service: Service }) {
  const { t } = useTranslation('devices');
  const [params] = useSearchParams();
  const traceMetrics = useTelemetryConfig().data?.trace_metrics;
  const traced = (service.sources ?? []).includes('traces');
  const { interval, seconds = defaultRangeSeconds } = observationWindow(params);
  const context = { service: service.name, namespace: service.namespace, environment: service.environment, ...interval };
  return (
    <div className="grid grid-cols-2 gap-2 @[480px]:flex @[480px]:flex-wrap max-[400px]:[&>*]:px-2">
      <JumpLink to={traced && traceMetrics ? metricsHref(serviceCallsQuery(traceMetrics, service.name, service.namespace, service.environment), seconds, context) : null} reason={t('service.jump.metricsNone')}>
        <ChartLine size={14} aria-hidden />{t('middleware.jump.metrics')}
      </JumpLink>
      <JumpLink to={scopedLogsHref(context, seconds)}>
        <ScrollText size={14} aria-hidden />{t('service.jump.logs')}
      </JumpLink>
      <JumpLink to={traced ? tracesHref(service.name, seconds, { ...context, serviceScope: true }) : null} reason={t('service.jump.tracesNone')}>
        <GitBranch size={14} aria-hidden />{t('service.jump.traces')}
      </JumpLink>
      <JumpLink to={serviceTopologyHref(service.id, params)}>
        <Waypoints size={14} aria-hidden />{t('middleware.jump.topology')}
      </JumpLink>
    </div>
  );
}

function ServiceView({ service, now, crumbs, stale, onRetry }: { service: Service; now: string; crumbs: { label: string; to?: string }[]; stale: boolean; onRetry: () => void }) {
  const { t } = useTranslation(['devices', 'topology', 'telemetry']);
  const { state } = useLocation();
  const [params, setParams] = useSearchParams();
  const zoomRange = fixedRange(params.get('from'), params.get('to'));
  const setZoomRange = (window?: TimeRange) => {
    const next = new URLSearchParams(params);
    if (window) {
      next.set('from', String(window.start));
      next.set('to', String(window.end));
    } else {
      next.delete('from');
      next.delete('to');
    }
    setParams(next, { replace: true, state });
  };
  const { range, seconds, setSeconds } = useTimeRange(parseRangeSeconds(params.get('range')), zoomRange);
  const [templateEndpoint, setTemplateEndpoint] = useState<string | undefined>(undefined);
  const [templatesOpen, setTemplatesOpen] = useState(false);
  const [pendingEndpoint, setPendingEndpoint] = useState<string | null>(null);
  const [profileType, setProfileType] = useState<string>();

  const selector = useMemo<ApmServiceSelector>(
    () => ({ service: service.name, namespace: service.namespace || undefined, environment: service.environment || undefined }),
    [service.name, service.namespace, service.environment],
  );

  const caps = useApmCapabilities(range, service.name);
  const telemetryCfg = useTelemetryConfig();
  const profilingProvider = caps.data?.profiling || telemetryCfg.data?.profiling || '';
  const hasProfiling = Boolean(profilingProvider);

  const rawTab = params.get('tab');
  const activeTab: ServiceTab =
    rawTab === 'endpoints' || rawTab === 'instances' || rawTab === 'dependencies' || (rawTab === 'profiling' && hasProfiling)
      ? rawTab
      : 'overview';

  const setTab = (nextTab: string) => {
    setParams(prev => {
      const next = new URLSearchParams(prev);
      if (nextTab === 'overview') next.delete('tab');
      else next.set('tab', nextTab);
      return next;
    }, { replace: true, state });
  };

  const coverageQuery = useQuery({
    queryKey: ['telemetry', 'apm', 'coverage', selector.service, selector.namespace ?? '', selector.environment ?? '', range.start, range.end],
    queryFn: () => fetchApmCoverage(selector, range),
    staleTime: 30_000,
    retry: false,
  });

  const sharedLatencyQuery = useQuery({
    queryKey: ['telemetry', 'apm', 'latency', 'grid', selector.service, selector.namespace ?? '', selector.environment ?? '', '', '', range.start, range.end],
    queryFn: () => fetchApmLatency({ kind: 'service', selector }, range, { summary: false, baseline: true }),
    placeholderData: keepPreviousData,
    staleTime: 20_000,
    retry: false,
  });

  const sharedEndpointsQuery = useQuery({
    queryKey: ['telemetry', 'apm', 'endpoints', 'full', selector.service, selector.namespace ?? '', selector.environment ?? '', range.start, range.end],
    queryFn: () => fetchApmEndpoints(selector, range, 'requests', 100),
    placeholderData: keepPreviousData,
    staleTime: 20_000,
    retry: false,
  });

  const profilesQuery = useQuery({
    queryKey: ['telemetry', 'apm', 'profiles', selector.service, selector.namespace ?? '', selector.environment ?? '', profilingProvider, profileType, range.start, range.end],
    queryFn: () => fetchApmProfiles(selector, range, { profileType, limit: 25 }),
    enabled: hasProfiling && activeTab === 'profiling',
    placeholderData: keepPreviousData,
    staleTime: 30_000,
    retry: false,
  });

  const coverage = coverageQuery.isError ? undefined : coverageQuery.data;
  const isEbpf = hasEbpfInstrumentation(coverage?.instrumentation);
  const callerOnly = service.reason?.code === 'not_traced' && service.sources?.includes('traces');
  const statusReason = service.reason ? (callerOnly ? t('service.callerOnly') : reasonText(service.reason)) : undefined;
  const runsOnItems = useMemo(() => [...(service.hosts ?? []), ...(service.workloads ?? [])], [service.hosts, service.workloads]);
  const headerFacts = [
    { label: t('service.runsOn'), value: <RunsOnInline items={runsOnItems} /> },
    ...(service.application ? [{
      label: t('service.application'),
      value: <Link to={serviceTopologyHref(service.application.id, params)} className="motion-fast font-mono text-xs text-accent-fg transition-colors hover:text-accent-text">{service.application.name}</Link>,
    }] : []),
    ...(service.namespace ? [{ label: t('service.namespace'), value: service.namespace }] : []),
    ...(service.environment ? [{ label: t('service.environment'), value: service.environment }] : []),
  ];

  const subject = { kind: 'service' as const, id: service.name, name: service.name, range: rangeToIso(range) };
  usePageSubject(subject);

  const handleRangeChange = (nextSeconds: number) => {
    setSeconds(nextSeconds);
    setParams(prev => {
      const next = new URLSearchParams(prev);
      next.delete('from');
      next.delete('to');
      if (nextSeconds === defaultRangeSeconds) next.delete('range');
      else next.set('range', String(nextSeconds));
      return next;
    }, { replace: true, state });
  };

  return (
    <Page className="@container/service gap-3">
      <AssetHeader
        crumbs={crumbs}
        now={now}
        name={service.name}
        badges={
          <>
            <TypeChip node={service} />
            <span className="inline-flex items-center gap-1.5">
              <span className="text-xs text-muted @max-[480px]:sr-only">{t('service.apm.currentStatus')}</span>
              {statusReason ? (
                <Tooltip content={statusReason}>
                  <span className="inline-flex"><NodeStatus status={service.status} reason={service.reason} /></span>
                </Tooltip>
              ) : (
                <NodeStatus status={service.status} reason={service.reason} />
              )}
            </span>
            {service.stale && <Badge tone="warn">{t('middleware.stale')}</Badge>}
            {isEbpf && (
              <Tooltip content={coverage?.instrumentation.join(', ')}>
                <Badge tone="info">
                  <span className="inline-flex items-center gap-1"><ShieldCheck size={11} aria-hidden />{t('telemetry:apm.ebpf')}</span>
                </Badge>
              </Tooltip>
            )}
            <InfoTip>
              {[
                coverage
                  ? t(coverage.search_limit_reached ? 'telemetry:apm.traceMatchesLimited' : 'telemetry:apm.traceMatches', { traces: coverage.traces_found })
                  : '',
                t('telemetry:apm.samplingUnknown'),
                t('telemetry:apm.redObserved'),
              ].filter(Boolean).join(' · ')}
            </InfoTip>
            <AskAssistant subject={subject} />
          </>
        }
        metadata={<FactList layout="inline" className="min-w-0 max-w-full" facts={headerFacts} />}
        actions={
          <>
            <TimeRangePicker seconds={seconds} onChange={handleRangeChange} fixed={zoomRange} />
            {zoomRange && (
              <Button variant="secondary" onClick={() => setZoomRange(undefined)}>
                <RotateCcw size={13} aria-hidden />
                {t('service.apm.resetZoom')}
              </Button>
            )}
            <Button
              variant="secondary"
              onClick={() => {
                setTemplateEndpoint(undefined);
                setTemplatesOpen(true);
              }}
            >
              <BellPlus size={14} aria-hidden />
              {t('service.apm.alertTemplates')}
            </Button>
            <SilenceButton seed={{ labels: { service: service.name }, picked: ['service'] }} subject={service.name} />
          </>
        }
      />
      <Jumps service={service} />

      {stale && <StaleStrip onRetry={onRetry} />}

      <HeroSummaryStrip selector={selector} range={range} currentInstances={service.figures?.instances ?? null} latencyQuery={sharedLatencyQuery} />

      <Tabs value={activeTab} onValueChange={setTab}>
        <TabsList className="sticky top-0 z-10 bg-bg">
          <TabsTrigger value="overview">{t('service.apm.tabs.overview')}</TabsTrigger>
          <TabsTrigger value="endpoints">{t('service.apm.tabs.endpoints')}</TabsTrigger>
          <TabsTrigger value="instances">{t('service.apm.tabs.instances')}</TabsTrigger>
          <TabsTrigger value="dependencies">{t('service.apm.tabs.dependencies')}</TabsTrigger>
          {hasProfiling && (
            <TabsTrigger value="profiling">
              <Cpu size={13} aria-hidden />
              {t('service.apm.tabs.profiling')}
            </TabsTrigger>
          )}
        </TabsList>

        <TabsContent value="overview" className="space-y-4">
          <ServiceLatencyGrid selector={selector} range={range} onZoom={setZoomRange} latencyQuery={sharedLatencyQuery} />
          <TrendScope key={service.id} title={service.name} nodeId={service.id}><ResourceTrends nodeId={service.id} /></TrendScope>

          <TopEndpointsPair
            selector={selector}
            range={range}
            endpointsQuery={sharedEndpointsQuery}
            onSelectEndpoint={ep => {
              setPendingEndpoint(ep);
              setTab('endpoints');
            }}
            onViewAll={() => {
              setPendingEndpoint(null);
              setTab('endpoints');
            }}
          />

          <div className="grid items-start gap-4 @[880px]:grid-cols-[minmax(0,1fr)_minmax(340px,40%)] @[1040px]:grid-cols-[minmax(0,1.25fr)_minmax(0,1fr)_minmax(0,1fr)] @[1040px]:items-stretch">
            <div className="flex min-w-0 flex-col gap-4 @[1040px]:contents">
              <RelatedIncidents path={`services/${service.id}`} scope="service" />
              <Changes id={service.id} />
            </div>
            <div className="flex min-w-0 flex-col gap-4">
              <ServiceMetadata service={service} now={now} coverage={coverage} coverageError={coverageQuery.error}
                retry={() => void coverageQuery.refetch()} />
              <RestartsPanel scope={{ nodeIds: [service.id, ...(service.workloads ?? []).map(item => item.node.id)] }} />
            </div>
          </div>
        </TabsContent>

        <TabsContent value="endpoints">
          <ServiceEndpointsTab
            selector={selector}
            range={range}
            onZoom={setZoomRange}
            endpointsQuery={sharedEndpointsQuery}
            initialEndpoint={pendingEndpoint}
            onClearInitialEndpoint={() => setPendingEndpoint(null)}
            onOpenTemplates={ep => {
              setTemplateEndpoint(ep);
              setTemplatesOpen(true);
            }}
          />
        </TabsContent>

        <TabsContent value="instances">
          <ServiceInstancesTab selector={selector} range={range} />
        </TabsContent>

        <TabsContent value="dependencies">
          <ServiceDependenciesTab service={service} range={range} />
        </TabsContent>

        {hasProfiling && (
          <TabsContent value="profiling">
            <Panel title={`${t('telemetry:apm.profiling.title')} · ${profilingProvider}`}>
              <div className="p-4">
                {profilesQuery.isPending && !profilesQuery.data ? (
                  <Rows count={5} />
                ) : profilesQuery.isError ? (
                  <EmptyState tone="bad" title={errorMessage(profilesQuery.error)} action={<Button size="sm" onClick={() => void profilesQuery.refetch()}>{t('list.retry')}</Button>} />
                ) : profilesQuery.data ? (
                  <FlamegraphPanel data={profilesQuery.data} selector={selector} onProfileTypeChange={setProfileType} />
                ) : null}
              </div>
            </Panel>
          </TabsContent>
        )}
      </Tabs>

      <ApmAlertTemplatesDrawer
        open={templatesOpen}
        onClose={() => setTemplatesOpen(false)}
        selector={templateEndpoint ? { ...selector, endpoint: templateEndpoint } : selector}
      />
    </Page>
  );
}
