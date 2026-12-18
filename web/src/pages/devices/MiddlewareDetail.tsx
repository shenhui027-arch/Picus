import { ChartLine, Database, GitBranch, ScrollText, TriangleAlert, Waypoints } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link, Navigate, useParams } from 'react-router';
import { DetailGrid, FactList, type DetailField } from '../../../packages/ui/src/detail.js';
import { ApiError } from '../../lib/api';
import { usePageSubject } from '../../lib/assistantDock';
import { AskAssistant, Badge, Button, buttonClass, EmptyState, gridRow, Page, Panel, StaleStrip } from '../../ui';
import { HomePanel } from '../home/parts';
import { useTelemetryConfig } from '../telemetry/common';
import { instanceCallsQuery, metricsHref, scopedLogsHref, tracesHref } from '../telemetry/links';
import { nodeDisplayName, reasonText } from '../topology/format';
import { endpointText, useDevices, useMiddlewareInstance, type MiddlewareInstance } from './api';
import { AssetHeader, Crumbs, IconLink, JumpLink, livenessReason, LivenessBadge, Missing, NodeStatus, ObservedTime, sourceText, TypeChip } from './blocks';
import { hostNameOf } from './HostSections';
import { nodeHref } from './HostWorkloads';
import { RestartsPanel } from '../restarts/RestartsPanel';
import { RelatedIncidents } from './RelatedIncidents';

/** `/devices/middleware/:id`: one database or middleware instance; the id is its topology node. */
export function MiddlewareDetail() {
  const { t } = useTranslation(['devices', 'topology']);
  const id = Number(useParams().id);
  const query = useMiddlewareInstance(id);
  const crumbs = [{ label: t('title'), to: '/devices' }, { label: t('tabs.middleware'), to: '/devices/middleware' }];

  // A traced instance joined to the one an Edge found answers as that one: show it under its own id.
  if (query.data && query.data.instance.id !== id) return <Navigate to={`/devices/middleware/${query.data.instance.id}`} replace />;
  if (query.data) return <Instance key={id} instance={query.data.instance} now={query.data.now} crumbs={crumbs} stale={query.isError} onRetry={() => void query.refetch()} />;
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
          <EmptyState icon={<Database size={18} strokeWidth={1.8} />} title={t('middleware.notFound')} action={<Link to="/devices/middleware" className={buttonClass()}>{t('middleware.backToList')}</Link>} />
        </Panel>
      ) : (
        <Panel>
          <EmptyState tone="bad" icon={<TriangleAlert size={18} strokeWidth={1.8} />} title={t('middleware.loadFailed', { reason: query.error?.message ?? '' })} action={<Button size="sm" onClick={() => void query.refetch()}>{t('list.retry')}</Button>} />
        </Panel>
      )}
    </Page>
  );
}

/** Which source a fact of a joined instance comes from. */
function Origin({ instance, fact }: { instance: MiddlewareInstance; fact: 'host' | 'liveness' | 'dependents' | 'calls' }) {
  const { t } = useTranslation('devices');
  const source = instance.origins?.[fact];
  if (!source) return null;
  return <span className="text-xs text-muted">{t('middleware.from', { source: sourceText(source) })}</span>;
}

function Overview({ instance }: { instance: MiddlewareInstance }) {
  const { t } = useTranslation(['devices', 'topology']);
  const { host, address, process, port, protocol } = instance;
  const sources = (instance.sources ?? []).map(sourceText);
  const peer = (instance.peer_endpoints ?? []).map(endpointText).join(t('middleware.separator'));
  const endpoint = address || peer || (port > 0 ? `:${port}` : '');
  const joined = instance.joined ?? [];
  const fields: DetailField[] = [
    {
      label: t('middleware.host'),
      value: host ? (
        <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <Link to={nodeHref(host)} className="motion-fast min-w-0 break-all font-mono font-medium text-accent-fg transition-colors hover:text-accent-text">{host.name}</Link>
          {host.stale && <Badge tone="warn">{t('middleware.stale')}</Badge>}
          <NodeStatus status={host.status} />
          <Origin instance={instance} fact="host" />
        </span>
      ) : <span className="text-muted">{t('middleware.noHost')}</span>,
    },
    {
      label: t('middleware.endpoint'),
      value: endpoint ? (
        <span className="flex flex-wrap items-baseline gap-x-2">
          <span className="min-w-0 font-mono">{endpoint}</span>
          {protocol && <span className="text-xs text-muted">{protocol}</span>}
          {!address && peer && <span className="text-xs text-muted">{t('middleware.peerFromTraces')}</span>}
        </span>
      ) : <span className="text-muted">{t('middleware.noAddress')}</span>,
    },
    {
      label: t('middleware.process'),
      value: process ? <span className="font-mono">{process}</span> : null,
    },
    {
      label: t('middleware.columns.sources'),
      value: sources.length ? sources.join(t('topology:list.separator')) : null,
    },
    {
      label: t('middleware.calls'),
      fullWidth: true,
      value: (
        <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
          {(instance.status !== 'unknown' || !instance.reason) && <NodeStatus status={instance.status} />}
          {instance.reason && <span className="text-muted">{reasonText(instance.reason)}</span>}
          <Origin instance={instance} fact="calls" />
        </span>
      ),
    },
  ];
  if (joined.length) {
    fields.push({
      label: t('middleware.tracedAs'),
      fullWidth: true,
      value: joined.map(item => {
        const endpoints = (item.peer_endpoints ?? []).map(endpointText).join(t('middleware.separator'));
        return (
          <span key={item.id} className="flex flex-wrap items-baseline gap-x-2">
            <span className="font-mono">{item.name}</span>
            {endpoints && <span className="text-xs text-muted">{t('middleware.joinedBy', { endpoint: endpoints })}</span>}
          </span>
        );
      }),
    });
  }
  return (
    <HomePanel title={t('middleware.overview')}>
      <DetailGrid className="px-4 py-3.5" fields={fields} missing={t('values.noData')} />
    </HomePanel>
  );
}

function Dependents({ instance }: { instance: MiddlewareInstance }) {
  const { t } = useTranslation(['devices', 'topology']);
  const items = instance.dependents ?? [];
  return (
    <HomePanel title={t('middleware.columns.dependents')} hint={t('middleware.dependentsHint')} count={items.length} action={<Origin instance={instance} fact="dependents" />}>
      {items.length === 0 ? (
        <Missing>{(instance.sources ?? []).includes('traces') ? t('middleware.noDependents') : t('middleware.noDependentsUntraced')}</Missing>
      ) : (
        <ul className="grid grid-cols-[minmax(0,1fr)_auto] gap-x-3 @[480px]:grid-cols-[minmax(0,1fr)_minmax(0,40%)_auto]">
          {items.map(service => (
            <li key={service.id} className={`${gridRow} gap-y-1 border-t border-panel-2 py-2 pl-4 pr-2 text-[13px] first:border-t-0`}>
              <Link to={nodeHref(service)} className="motion-fast min-w-0 break-all font-mono font-medium text-fg transition-colors hover:text-accent-fg">{service.name}</Link>
              <span className="flex min-w-0 flex-wrap items-center gap-2 [overflow-wrap:anywhere]">
                {service.stale && <Badge tone="warn">{t('middleware.stale')}</Badge>}
                {service.status === 'unknown' && service.reason
                  ? <span className="text-xs text-muted">{reasonText(service.reason)}</span>
                  : <NodeStatus status={service.status} />}
              </span>
              <span className="col-start-2 row-span-2 row-start-1 flex items-center @[480px]:col-start-3 @[480px]:row-span-1">
                <IconLink to={scopedLogsHref({ service: service.name })} label={t('middleware.serviceLogs', { name: service.name })}><ScrollText size={14} aria-hidden /></IconLink>
                <IconLink to={tracesHref(service.name)} label={t('middleware.serviceTraces', { name: service.name })}><GitBranch size={14} aria-hidden /></IconLink>
              </span>
            </li>
          ))}
        </ul>
      )}
    </HomePanel>
  );
}

/** Metrics (traced instances only), the host's logs, the topology: each disabled with its reason when there is nothing behind it. */
function Jumps({ instance }: { instance: MiddlewareInstance }) {
  const { t } = useTranslation('devices');
  const config = useTelemetryConfig();
  const traceMetrics = config.data?.trace_metrics;
  const devices = useDevices();
  const traced = (instance.sources ?? []).includes('traces');
  // Logs carry the hostname the machine reports, which only its device record knows; a host without an Edge goes by its node name.
  const device = instance.host?.device_id ? devices.data?.items.find(item => item.id === instance.host?.device_id) : undefined;
  const hostName = instance.host ? (device ? hostNameOf(device) : instance.host.name) : '';
  // The service graph knows the instance by its traced name (in its callers' environment when the series carry it); a joined one by the names of the traced nodes it stands for.
  const joined = instance.joined ?? [];
  const unavailable = !traced ? t('middleware.jump.metricsNone')
    : config.isPending ? t('common:loading') : t('middleware.jump.metricsUnavailable');
  // Several kinds of peer can share a name (one address in front of a database and a cache): the kind tells their calls apart.
  const targets = (joined.length > 0 ? joined : [instance]).map(item => ({
    name: item.name, environment: item.environment, system: item.subtype === 'database' || item.subtype === 'messaging' ? '' : item.subtype,
  }));
  return (
    <>
      <Link to={`/topology?node=${instance.id}`} className={buttonClass({ variant: 'primary' })}>
        <Waypoints size={14} aria-hidden />{t('middleware.jump.topology')}
      </Link>
      <JumpLink to={traced && traceMetrics ? metricsHref(instanceCallsQuery(traceMetrics, targets)) : null} reason={unavailable}>
        <ChartLine size={14} aria-hidden />{t('middleware.jump.metrics')}
      </JumpLink>
      <JumpLink to={hostName ? scopedLogsHref({ host: hostName }) : null} reason={t('middleware.jump.logsNone')}>
        <ScrollText size={14} aria-hidden />{t('middleware.jump.logs')}
      </JumpLink>
    </>
  );
}

function Instance({ instance, now, crumbs, stale, onRetry }: { instance: MiddlewareInstance; now: string; crumbs: { label: string; to?: string }[]; stale: boolean; onRetry: () => void }) {
  // The topology namespace words the type chip and statuses below.
  const { t } = useTranslation(['devices', 'topology']);
  // A missing host is already explicit in the overview. Keep the reason on the listening badge.
  const hostMissing = !instance.host && instance.liveness_reason === 'no_host';
  const subject = { kind: 'middleware' as const, id: String(instance.id), name: instance.name };
  usePageSubject(subject);
  return (
    <Page>
      <AssetHeader
        crumbs={crumbs}
        now={now}
        name={nodeDisplayName(instance)}
        badges={<><TypeChip node={instance} /><AskAssistant subject={subject} /></>}
        metadata={
          <FactList layout="inline" className="text-[13px] leading-5" facts={[
            {
              label: t('middleware.columns.liveness'),
              value: (
                <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
                  <LivenessBadge liveness={instance.liveness} reason={hostMissing ? instance.liveness_reason : ''} />
                  {!hostMissing && instance.liveness_reason && <span className="text-muted">{livenessReason(instance.liveness_reason, t)}</span>}
                  <Origin instance={instance} fact="liveness" />
                </span>
              ),
            },
            {
              label: t('middleware.columns.lastSeen'),
              value: (
                <span className="inline-flex flex-wrap items-center gap-2">
                  {instance.last_seen_at ? <ObservedTime at={instance.last_seen_at} now={now} /> : instance.sources?.includes('manual') ? t('middleware.manual') : t('values.noData')}
                  {instance.stale && <Badge tone="warn">{t('middleware.stale')}</Badge>}
                </span>
              ),
            },
          ]} />
        }
        actions={<Jumps instance={instance} />}
      />

      {stale && <StaleStrip onRetry={onRetry} />}

      <div className="page-enter grid items-start gap-4 min-[1180px]:grid-cols-[minmax(0,1fr)_380px]">
        <div className="flex min-w-0 flex-col gap-4">
          <Overview instance={instance} />
          <Dependents instance={instance} />
        </div>
        <div className="flex min-w-0 flex-col gap-4">
          <RelatedIncidents path={`middleware/${instance.id}`} scope="middleware" />
          <RestartsPanel scope={{ nodeIds: [instance.id] }} />
        </div>
      </div>
    </Page>
  );
}

