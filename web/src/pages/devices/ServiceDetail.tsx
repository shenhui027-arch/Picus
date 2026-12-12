import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { BellPlus, ChartLine, ChevronRight, Cpu, GitBranch, RotateCcw, ScrollText, Server, ShieldCheck, Waypoints } from 'lucide-react';
import { useMemo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useLocation, useParams, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { usePageSubject } from '../../lib/assistantDock';
import { formatAgo } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { AskAssistant, Badge, Button, buttonClass, EmptyState, InfoTip, Page, Panel, StaleStrip, Tabs, TabsContent, TabsList, TabsTrigger, Tooltip } from '../../ui';
import { ChangesPanel } from '../home/ChangesPanel';
import { HomePanel } from '../home/parts';
import { RestartsPanel } from '../restarts/RestartsPanel';
import { SilenceButton } from '../silences/SilenceButton';
import {
  fetchApmCoverage,
  fetchApmProfiles,
  hasEbpfInstrumentation,
  useApmCapabilities,
  type ApmServiceSelector,
} from '../telemetry/apmApi';
import { defaultRangeSeconds, errorMessage, parseRangeSeconds, rangeToIso, TimeRangePicker, useTelemetryConfig, useTimeRange, type TimeRange } from '../telemetry/common';
import { FlamegraphPanel } from '../telemetry/FlamegraphPanel';
import { metricsHref, scopedLogsHref, serviceCallsQuery, tracesHref } from '../telemetry/links';
import { reasonText, siteTime } from '../topology/format';
import { useService, useServiceChanges, type AssetRelation, type ServiceDetail as Service } from './api';
import { Crumbs, JumpLink, Missing, NodeStatus, Rows, sourceText, TypeChip } from './blocks';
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
  const crumbs = [{ label: t('service.list'), to: '/services' }];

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
          <EmptyState icon={<Server size={18} strokeWidth={1.8} />} title={t('service.notFound')} action={<Link to="/services" className={buttonClass()}>{t('service.backToList')}</Link>} />
        </Panel>
      ) : (
        <Panel>
          <EmptyState tone="bad" title={t('service.loadFailed', { reason: query.error?.message ?? '' })} action={<Button size="sm" onClick={() => void query.refetch()}>{t('list.retry')}</Button>} />
        </Panel>
      )}
    </Page>
  );
}

function Fact({ label, children, missing = false }: { label: string; children: ReactNode; missing?: boolean }) {
  return (
    <div className="contents">
      <dt className="text-muted">{label}</dt>
      <dd className={`min-w-0 break-words ${missing ? 'text-dim' : ''}`}>{children}</dd>
    </div>
  );
}

function ServiceMetadata({ service, now }: { service: Service; now: string }) {
  const { t } = useTranslation(['devices', 'topology']);
  const timezone = useTimezone();
  const none = t('middleware.none');
  const sources = (service.sources ?? []).map(sourceText);
  const identity = [service.namespace, service.environment].filter(Boolean).join(' · ');
  const callerOnly = service.reason?.code === 'not_traced' && (service.sources ?? []).includes('traces');
  return (
    <HomePanel title={t('middleware.overview')}>
      <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-6 gap-y-2 px-4 py-3.5 text-[13px] leading-5">
        <Fact label={t('service.status')}>
          <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <NodeStatus status={service.status} />
            {service.reason && <span className="text-muted">{callerOnly ? t('service.callerOnly') : reasonText(service.reason)}</span>}
          </span>
        </Fact>
        <Fact label={t('service.identity')} missing={!identity}>{identity ? <span className="font-mono text-xs">{identity}</span> : none}</Fact>
        <Fact label={t('service.application')} missing={!service.application}>
          {service.application ? <Link to={`/topology?node=${service.application.id}`} className="motion-fast font-mono text-xs text-fg transition-colors hover:text-accent-fg">{service.application.name}</Link> : none}
        </Fact>
        <Fact label={t('middleware.columns.sources')} missing={sources.length === 0}>{sources.length ? sources.join(t('topology:list.separator')) : none}</Fact>
        <Fact label={t('middleware.columns.lastSeen')} missing={!service.last_seen_at}>
          {service.last_seen_at ? (
            <span className="inline-flex items-center gap-2">
              <Tooltip content={siteTime(service.last_seen_at, timezone)}><span tabIndex={0} className="rounded-sm outline-offset-2">{formatAgo(service.last_seen_at, now)}</span></Tooltip>
              {service.stale && <Badge tone="warn">{t('middleware.stale')}</Badge>}
            </span>
          ) : t('middleware.manual')}
        </Fact>
      </dl>
    </HomePanel>
  );
}

function RelationRow({ relation }: { relation: AssetRelation }) {
  const { t } = useTranslation(['devices', 'topology']);
  const { node } = relation;
  return (
    <li className="border-t border-panel-2 first:border-t-0">
      <Link to={nodeHref(node)} data-quiet-focus className="group motion-fast flex items-center gap-3 px-4 py-2.5 text-[13px] transition-colors hover:bg-panel-2 focus-visible:bg-panel-2">
        <TypeChip node={node} />
        <span className="min-w-0 flex-1 truncate font-mono text-xs font-medium text-fg">{node.name}</span>
        {(relation.stale || node.stale) && <Badge tone="warn">{t('middleware.stale')}</Badge>}
        <NodeStatus status={node.status} />
        <ChevronRight size={14} aria-hidden className="motion-fast shrink-0 text-dim transition-transform group-hover:translate-x-0.5" />
      </Link>
    </li>
  );
}

function RunsOn({ service }: { service: Service }) {
  const { t } = useTranslation('devices');
  const items = [...(service.hosts ?? []), ...(service.workloads ?? [])];
  return (
    <HomePanel title={t('service.runsOn')} count={items.length}>
      {items.length === 0 ? <Missing>{t('service.noHost')}</Missing> : <ul>{items.map(item => <RelationRow key={item.node.id} relation={item} />)}</ul>}
    </HomePanel>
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
  return <ChangesPanel query={changes} hint={t('service.changesHint')} />;
}

function Jumps({ service, range }: { service: Service; range: TimeRange }) {
  const { t } = useTranslation('devices');
  const traceMetrics = useTelemetryConfig().data?.trace_metrics;
  const traced = (service.sources ?? []).includes('traces');
  const context = { namespace: service.namespace, environment: service.environment, from: range.start, to: range.end };
  return (
    <div className="flex flex-wrap gap-2">
      <JumpLink to={traced && traceMetrics ? metricsHref(serviceCallsQuery(traceMetrics, service.name, service.namespace, service.environment), undefined, { service: service.name, ...context }) : null} reason={t('service.jump.metricsNone')}>
        <ChartLine size={14} aria-hidden />{t('middleware.jump.metrics')}
      </JumpLink>
      <JumpLink to={scopedLogsHref({ service: service.name, ...context })}>
        <ScrollText size={14} aria-hidden />{t('service.jump.logs')}
      </JumpLink>
      <JumpLink to={traced ? tracesHref(service.name, undefined, { ...context, serviceScope: true }) : null} reason={t('service.jump.tracesNone')}>
        <GitBranch size={14} aria-hidden />{t('service.jump.traces')}
      </JumpLink>
      <JumpLink to={`/topology?node=${service.id}`}>
        <Waypoints size={14} aria-hidden />{t('middleware.jump.topology')}
      </JumpLink>
    </div>
  );
}

function ServiceView({ service, now, crumbs, stale, onRetry }: { service: Service; now: string; crumbs: { label: string; to?: string }[]; stale: boolean; onRetry: () => void }) {
  const { t } = useTranslation(['devices', 'topology', 'telemetry']);
  const { state } = useLocation();
  const [params, setParams] = useSearchParams();
  const [zoomRange, setZoomRange] = useState<TimeRange | undefined>(undefined);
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
    placeholderData: keepPreviousData,
    staleTime: 30_000,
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

  const coverage = coverageQuery.data;
  const isEbpf = hasEbpfInstrumentation(coverage?.instrumentation);

  const subject = { kind: 'service' as const, id: service.name, name: service.name, range: rangeToIso(range) };
  usePageSubject(subject);

  const handleRangeChange = (nextSeconds: number) => {
    setZoomRange(undefined);
    setSeconds(nextSeconds);
    setParams(prev => {
      const next = new URLSearchParams(prev);
      if (nextSeconds === defaultRangeSeconds) next.delete('range');
      else next.set('range', String(nextSeconds));
      return next;
    }, { replace: true, state });
  };

  return (
    <Page>
      <div className="flex flex-col gap-2.5">
        <Crumbs items={[...crumbs, { label: service.name }]} />
        <header className="flex flex-wrap items-center gap-x-3 gap-y-2.5">
          <div className="flex min-w-0 flex-[1_1_360px] flex-wrap items-center gap-x-2.5 gap-y-1">
            <h1 className="min-w-0 break-all font-mono text-xl font-semibold leading-7">{service.name}</h1>
            <TypeChip node={service} />
            <span className="inline-flex items-center gap-1.5">
              <span className="text-xs text-muted">{t('service.apm.currentStatus')}</span>
              <NodeStatus status={service.status} />
            </span>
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
          </div>
          <div className="flex flex-wrap items-center gap-2">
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
            <Jumps service={service} range={range} />
            <SilenceButton seed={{ labels: { service: service.name }, picked: ['service'] }} subject={service.name} />
          </div>
        </header>
      </div>

      {stale && <StaleStrip onRetry={onRetry} />}

      <HeroSummaryStrip selector={selector} range={range} currentInstances={service.figures?.instances ?? null} />

      <Tabs value={activeTab} onValueChange={setTab}>
        <TabsList>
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
          <ServiceLatencyGrid selector={selector} range={range} onZoom={setZoomRange} />

          <TopEndpointsPair
            selector={selector}
            range={range}
            onSelectEndpoint={ep => {
              setPendingEndpoint(ep);
              setTab('endpoints');
            }}
            onViewAll={() => {
              setPendingEndpoint(null);
              setTab('endpoints');
            }}
          />

          <div className="grid items-start gap-4 min-[1180px]:grid-cols-[minmax(0,1fr)_380px]">
            <div className="flex min-w-0 flex-col gap-4">
              <ServiceMetadata service={service} now={now} />
              <RunsOn service={service} />
            </div>
            <div className="flex min-w-0 flex-col gap-4">
              <RelatedIncidents path={`services/${service.id}`} scope="service" />
              <RestartsPanel scope={{ nodeIds: [service.id, ...(service.workloads ?? []).map(item => item.node.id)] }} />
              <Changes id={service.id} />
            </div>
          </div>
        </TabsContent>

        <TabsContent value="endpoints">
          <ServiceEndpointsTab
            selector={selector}
            range={range}
            onZoom={setZoomRange}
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
