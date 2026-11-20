import { ChartLine, ChevronRight, GitBranch, ScrollText, Waypoints } from 'lucide-react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { usePageSubject } from '../../lib/assistantDock';
import { formatAgo, formatNumber } from '../../lib/format';
import { AskAssistant, Badge, Button, buttonClass, EmptyState, Page, Panel, Tooltip } from '../../ui';
import { ChangesPanel } from '../home/ChangesPanel';
import { SilenceButton } from '../silences/SilenceButton';
import { HomePanel } from '../home/parts';
import { useTimezone } from '../incidents/time';
import { formatDuration, formatPercent } from '../telemetry/common';
import { logsHref, metricsHref, serviceCallsQuery, serviceLogQuery, tracesHref } from '../telemetry/links';
import { reasonText, siteTime } from '../topology/format';
import { useService, useServiceChanges, type AssetRelation, type ServiceDetail as Service } from './api';
import { Crumbs, JumpLink, Missing, NodeStatus, sourceText, StaleStrip, TypeChip } from './blocks';
import { nodeHref } from './HostWorkloads';
import { RestartsPanel } from '../restarts/RestartsPanel';
import { RelatedIncidents } from './RelatedIncidents';

/** `/services/:id`: one service in depth; the id is its topology node. Every block reads on its own. */
export function ServiceDetail() {
  const { t } = useTranslation(['devices', 'topology']);
  const id = Number(useParams().id);
  const query = useService(id);
  const crumbs = [{ label: t('service.list'), to: '/services' }];

  if (query.data) return <ServiceView key={id} service={query.data.service} now={query.data.now} crumbs={crumbs} stale={query.isError} onRetry={() => void query.refetch()} />;
  const missing = query.error instanceof ApiError && query.error.status === 404;
  return (
    <Page>
      <Crumbs items={crumbs} />
      {query.isPending ? (
        <div role="status" aria-label={t('common:loading')} className="flex flex-col gap-4">
          <span aria-hidden className="ui-skeleton h-7 w-64 rounded-md" />
          <div className="grid gap-4 min-[1180px]:grid-cols-[minmax(0,1fr)_380px]">
            <span aria-hidden className="ui-skeleton h-[320px] rounded-[10px]" />
            <span aria-hidden className="ui-skeleton h-[320px] rounded-[10px]" />
          </div>
        </div>
      ) : missing || !Number.isInteger(id) || id <= 0 ? (
        <Panel>
          <EmptyState title={t('service.notFound')} action={<Link to="/services" className={buttonClass()}>{t('service.backToList')}</Link>} />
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

/** A figure the metrics store may not have: missing is said as missing, never as 0. */
function Figure({ label, value }: { label: string; value: string | null }) {
  const { t } = useTranslation('devices');
  return (
    <div className="min-w-0 rounded-lg border border-line px-3 py-2">
      <dt className="truncate text-xs text-muted">{label}</dt>
      <dd className={`truncate text-base font-semibold leading-6 tabular-nums ${value === null ? 'text-dim' : ''}`}>{value ?? t('service.missing')}</dd>
    </div>
  );
}

function Overview({ service, now }: { service: Service; now: string }) {
  const { t } = useTranslation(['devices', 'topology']);
  const timezone = useTimezone();
  const none = t('middleware.none');
  const figures = service.figures;
  const sources = (service.sources ?? []).map(sourceText);
  const identity = [service.namespace, service.environment].filter(Boolean).join(' · ');
  const rate = figures?.rps ?? null;
  // In the traces only as a caller: its own requests are not traced, so there is no verdict to give.
  const callerOnly = service.reason?.code === 'not_traced' && (service.sources ?? []).includes('traces');
  return (
    <HomePanel title={t('middleware.overview')} hint={figures ? undefined : t('service.noFigures')}>
      <dl className="grid grid-cols-2 gap-2 px-4 pt-3.5 @[560px]:grid-cols-4">
        <Figure label={t('service.figures.instances')} value={figures?.instances == null ? null : formatNumber(figures.instances)} />
        <Figure label={t('service.figures.rps')} value={rate === null ? null : t('service.perSecond', { value: formatNumber(rate, { maximumFractionDigits: rate < 0.1 ? 2 : 1 }) })} />
        <Figure label={t('service.figures.errorRate')} value={figures?.error_rate == null ? null : formatPercent(figures.error_rate)} />
        <Figure label={t('service.figures.p99')} value={figures?.p99_seconds == null ? null : formatDuration(figures.p99_seconds * 1000)} />
      </dl>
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

/** One node beside the service, going to its own page when it has one. */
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

function Group({ label, items }: { label: string; items: AssetRelation[] }) {
  if (items.length === 0) return null;
  return (
    <div className="flex flex-col">
      <h3 className="flex items-center gap-1.5 border-b border-panel-2 bg-panel-2/40 px-4 py-1.5 text-xs font-medium text-dim">
        {label}<span className="tabular-nums">{items.length}</span>
      </h3>
      <ul>{items.map(item => <RelationRow key={`${item.relation}:${item.node.id}`} relation={item} />)}</ul>
    </div>
  );
}

function Dependencies({ service }: { service: Service }) {
  const { t } = useTranslation('devices');
  const upstream = service.upstream ?? [];
  const downstream = service.downstream ?? [];
  return (
    <HomePanel title={t('service.dependencies')} count={upstream.length + downstream.length}>
      {upstream.length + downstream.length === 0 ? (
        <Missing>{t('service.noDependencies')}</Missing>
      ) : (
        <div className="flex flex-col">
          <Group label={t('service.upstream')} items={upstream} />
          <Group label={t('service.downstream')} items={downstream} />
        </div>
      )}
    </HomePanel>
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

function Jumps({ service }: { service: Service }) {
  const { t } = useTranslation('devices');
  const traced = (service.sources ?? []).includes('traces');
  return (
    <div className="flex flex-wrap gap-2">
      <JumpLink to={traced ? metricsHref(serviceCallsQuery(service.name, service.namespace, service.environment)) : null} reason={t('service.jump.metricsNone')}>
        <ChartLine size={14} aria-hidden />{t('middleware.jump.metrics')}
      </JumpLink>
      <JumpLink to={logsHref(serviceLogQuery(service.name))}>
        <ScrollText size={14} aria-hidden />{t('service.jump.logs')}
      </JumpLink>
      <JumpLink to={traced ? tracesHref(service.name) : null} reason={t('service.jump.tracesNone')}>
        <GitBranch size={14} aria-hidden />{t('service.jump.traces')}
      </JumpLink>
      <JumpLink to={`/topology?node=${service.id}`}>
        <Waypoints size={14} aria-hidden />{t('middleware.jump.topology')}
      </JumpLink>
    </div>
  );
}

function ServiceView({ service, now, crumbs, stale, onRetry }: { service: Service; now: string; crumbs: { label: string; to?: string }[]; stale: boolean; onRetry: () => void }) {
  // The topology namespace words the type chip and statuses below.
  useTranslation(['devices', 'topology']);
  const subject = { kind: 'service' as const, id: service.name, name: service.name };
  usePageSubject(subject);
  return (
    <Page>
      <div className="flex flex-col gap-2.5">
        <Crumbs items={[...crumbs, { label: service.name }]} />
        <header className="flex flex-wrap items-center gap-x-3 gap-y-2.5">
          <div className="flex min-w-0 flex-[1_1_320px] flex-wrap items-center gap-x-2.5 gap-y-1">
            <h1 className="min-w-0 break-all font-mono text-xl font-semibold leading-7">{service.name}</h1>
            <TypeChip node={service} />
            <NodeStatus status={service.status} />
            <AskAssistant subject={subject} />
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Jumps service={service} />
            <SilenceButton seed={{ labels: { service: service.name }, picked: ['service'] }} subject={service.name} />
          </div>
        </header>
      </div>

      {stale && <StaleStrip onRetry={onRetry} />}

      <div className="page-enter grid items-start gap-4 min-[1180px]:grid-cols-[minmax(0,1fr)_380px]">
        <div className="flex min-w-0 flex-col gap-4">
          <Overview service={service} now={now} />
          <Dependencies service={service} />
        </div>
        <div className="flex min-w-0 flex-col gap-4">
          <RunsOn service={service} />
          <RelatedIncidents path={`services/${service.id}`} scope="service" />
          <RestartsPanel scope={{ nodeIds: [service.id, ...(service.workloads ?? []).map(item => item.node.id)] }} />
          <Changes id={service.id} />
        </div>
      </div>
    </Page>
  );
}
