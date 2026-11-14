import { ChartLine, GitBranch, ScrollText, Waypoints } from 'lucide-react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, Navigate, useParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { usePageSubject } from '../../lib/assistantDock';
import { formatAgo } from '../../lib/format';
import { AskAssistant, Badge, Button, EmptyState, Page, Tooltip } from '../../ui';
import { HomePanel } from '../home/parts';
import { hostLogQuery, instanceCallsQuery, logsHref, metricsHref, serviceLogQuery, tracesHref, type ServerTarget } from '../telemetry/links';
import { reasonText, siteTime } from '../topology/format';
import { useTimezone } from '../incidents/time';
import { useDevices, useMiddlewareInstance, type MiddlewareInstance } from './api';
import { Crumbs, IconLink, JumpLink, livenessReason, LivenessBadge, Missing, NodeStatus, sourceText, TypeChip } from './blocks';
import { hostNameOf } from './HostSections';
import { nodeHref } from './HostWorkloads';
import { RelatedIncidents } from './RelatedIncidents';

/** `/devices/middleware/:id`: one database or middleware instance; the id is its topology node. */
export function MiddlewareDetail() {
  const { t } = useTranslation(['devices', 'topology']);
  const id = Number(useParams().id);
  const query = useMiddlewareInstance(id);
  const crumbs = [{ label: t('title'), to: '/devices' }, { label: t('tabs.middleware'), to: '/devices/middleware' }];

  // A traced instance joined to the one an Edge found answers as that one: show it under its own id.
  if (query.data && query.data.instance.id !== id) return <Navigate to={`/devices/middleware/${query.data.instance.id}`} replace />;
  if (query.data) return <Instance key={id} instance={query.data.instance} now={query.data.now} crumbs={crumbs} />;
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
        <EmptyState title={t('middleware.notFound')} action={<Link to="/devices/middleware" className="text-[13px] font-semibold text-accent-fg hover:text-accent-text">{t('middleware.backToList')}</Link>} />
      ) : (
        <EmptyState tone="bad" title={t('middleware.loadFailed', { reason: query.error?.message ?? '' })} action={<Button onClick={() => void query.refetch()}>{t('list.retry')}</Button>} />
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

/** Which source a fact of a joined instance comes from. */
function Origin({ instance, fact }: { instance: MiddlewareInstance; fact: 'host' | 'liveness' | 'dependents' | 'calls' }) {
  const { t } = useTranslation('devices');
  const source = instance.origins?.[fact];
  if (!source) return null;
  return <span className="whitespace-nowrap text-xs text-dim">{t('middleware.from', { source: sourceText(source) })}</span>;
}

/** "address:port" as the traces named it. */
export const peerEndpoint = (address: string, port: number) => (address ? (port > 0 ? `${address.includes(':') ? `[${address}]` : address}:${port}` : address) : '');

function Overview({ instance, now }: { instance: MiddlewareInstance; now: string }) {
  const { t } = useTranslation(['devices', 'topology']);
  const timezone = useTimezone();
  const none = t('middleware.none');
  const sources = (instance.sources ?? []).map(sourceText);
  const peer = peerEndpoint(instance.peer_address, instance.peer_port);
  const endpoint = instance.address || (instance.port > 0 ? `:${instance.port}` : '') || peer;
  const joined = instance.joined ?? [];
  return (
    <HomePanel title={t('middleware.overview')}>
      <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-6 gap-y-2 px-4 py-3.5 text-[13px] leading-5">
        <Fact label={t('middleware.columns.type')}><TypeChip node={instance} /></Fact>
        <Fact label={t('middleware.endpoint')} missing={!endpoint}>
          {endpoint ? <span className="font-mono text-xs">{endpoint}{instance.protocol && <span className="ml-1.5 text-dim">{instance.protocol}</span>}</span> : t('middleware.noAddress')}
          {!instance.address && peer && <span className="ml-2 text-xs text-dim">{t('middleware.peerFromTraces')}</span>}
        </Fact>
        {joined.length > 0 && (
          <Fact label={t('middleware.tracedAs')}>
            <span className="flex flex-col gap-0.5">
              {joined.map(item => (
                <span key={item.id} className="flex flex-wrap items-center gap-x-2">
                  <span className="font-mono text-xs">{item.name}</span>
                  <span className="text-xs text-dim">{t('middleware.joinedBy', { endpoint: peerEndpoint(item.peer_address, item.peer_port) })}</span>
                </span>
              ))}
            </span>
          </Fact>
        )}
        <Fact label={t('middleware.process')} missing={!instance.process}>{instance.process ? <span className="font-mono text-xs">{instance.process}</span> : none}</Fact>
        <Fact label={t('middleware.columns.liveness')}>
          <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <LivenessBadge liveness={instance.liveness} reason="" />
            {instance.liveness_reason && <span className="text-muted">{livenessReason(instance.liveness_reason, t)}</span>}
            <Origin instance={instance} fact="liveness" />
          </span>
        </Fact>
        <Fact label={t('middleware.calls')}>
          <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <NodeStatus status={instance.status} />
            {instance.reason && <span className="text-muted">{reasonText(instance.reason)}</span>}
            <Origin instance={instance} fact="calls" />
          </span>
        </Fact>
        <Fact label={t('middleware.columns.sources')} missing={sources.length === 0}>{sources.length ? sources.join(t('topology:list.separator')) : none}</Fact>
        <Fact label={t('middleware.columns.lastSeen')} missing={!instance.last_seen_at}>
          {instance.last_seen_at ? (
            <span className="inline-flex items-center gap-2">
              <Tooltip content={siteTime(instance.last_seen_at, timezone)}><span tabIndex={0} className="rounded-sm outline-offset-2">{formatAgo(instance.last_seen_at, now)}</span></Tooltip>
              {instance.stale && <Badge tone="warn">{t('middleware.stale')}</Badge>}
            </span>
          ) : t('middleware.manual')}
        </Fact>
      </dl>
    </HomePanel>
  );
}

function HostBlock({ instance }: { instance: MiddlewareInstance }) {
  const { t } = useTranslation(['devices', 'topology']);
  const { host } = instance;
  return (
    <HomePanel title={t('middleware.host')} action={<Origin instance={instance} fact="host" />}>
      {host ? (
        <Link
          to={host.device_id ? `/devices/hosts/${host.device_id}` : `/topology?node=${host.id}`}
          data-quiet-focus
          className="motion-fast flex items-center gap-3 px-4 py-3 text-[13px] transition-colors hover:bg-panel-2 focus-visible:bg-panel-2"
        >
          <TypeChip node={host} />
          <span className="min-w-0 flex-1 truncate font-mono text-xs font-medium">{host.name}</span>
          {host.stale && <Badge tone="warn">{t('middleware.stale')}</Badge>}
          <NodeStatus status={host.status} />
        </Link>
      ) : (
        <Missing>
          {instance.locality === 'caller_host'
            ? t('middleware.noHostLocal', { host: instance.caller_host })
            : instance.locality === 'indistinct' ? t('middleware.indistinctHint', { service: instance.caller_service }) : t('middleware.noHost')}
        </Missing>
      )}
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
        <ul>
          {items.map(service => (
            <li key={service.id} className="flex items-center gap-2 border-t border-panel-2 py-1.5 pl-4 pr-2 text-[13px] first:border-t-0">
              <Link to={nodeHref(service)} className="motion-fast min-w-0 flex-1 truncate font-mono text-xs font-medium text-fg transition-colors hover:text-accent-fg">{service.name}</Link>
              {service.stale && <Badge tone="warn">{t('middleware.stale')}</Badge>}
              <NodeStatus status={service.status} />
              <span className="flex shrink-0 items-center">
                <IconLink to={logsHref(serviceLogQuery(service.name))} label={t('middleware.serviceLogs', { name: service.name })}><ScrollText size={14} aria-hidden /></IconLink>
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
  const devices = useDevices();
  const traced = (instance.sources ?? []).includes('traces');
  // Logs carry the hostname the machine reports, which only its device record knows; a host without an Edge goes by its node name.
  const device = instance.host?.device_id ? devices.data?.items.find(item => item.id === instance.host?.device_id) : undefined;
  const hostName = instance.host ? (device ? hostNameOf(device) : instance.host.name) : '';
  // The service graph names the instance as the traces do: by the joined traced names, or its own, each with its address.
  const own: ServerTarget = { name: instance.name, address: instance.peer_address, port: instance.peer_port, client: instance.locality === 'indistinct' ? instance.caller_service : undefined };
  const joined = (instance.joined ?? []).map(item => ({ name: item.name, address: item.peer_address, port: item.peer_port }));
  const targets = instance.host ? joined : [own, ...joined];
  const metricsHint = targets.some(target => !target.address)
    ? t('middleware.jump.metricsByName')
    : instance.locality === 'caller_host' || instance.locality === 'network' ? t('middleware.jump.metricsAllCallers') : undefined;
  return (
    <div className="flex flex-wrap gap-2">
      <JumpLink to={traced ? metricsHref(instanceCallsQuery(targets)) : null} reason={t('middleware.jump.metricsNone')} hint={metricsHint}>
        <ChartLine size={14} aria-hidden />{t('middleware.jump.metrics')}
      </JumpLink>
      <JumpLink to={hostName ? logsHref(hostLogQuery(hostName)) : null} reason={t('middleware.jump.logsNone')}>
        <ScrollText size={14} aria-hidden />{t('middleware.jump.logs')}
      </JumpLink>
      <JumpLink to={`/topology?node=${instance.id}`}>
        <Waypoints size={14} aria-hidden />{t('middleware.jump.topology')}
      </JumpLink>
    </div>
  );
}

function Instance({ instance, now, crumbs }: { instance: MiddlewareInstance; now: string; crumbs: { label: string; to?: string }[] }) {
  // The topology namespace words the type chip and statuses below.
  useTranslation(['devices', 'topology']);
  const subject = { kind: 'middleware' as const, id: String(instance.id), name: instance.name };
  usePageSubject(subject);
  return (
    <Page>
      <div className="flex flex-col gap-2.5">
        <Crumbs items={[...crumbs, { label: instance.name }]} />
        <header className="flex flex-wrap items-center gap-x-3 gap-y-2.5">
          <div className="flex min-w-0 flex-[1_1_320px] flex-wrap items-center gap-x-2.5 gap-y-1">
            <h1 className="min-w-0 break-all font-mono text-xl font-semibold leading-7">{instance.name}</h1>
            <TypeChip node={instance} />
            <LivenessBadge liveness={instance.liveness} reason={instance.liveness_reason} />
            <Locality instance={instance} />
            <AskAssistant subject={subject} />
          </div>
          <Jumps instance={instance} />
        </header>
      </div>

      <div className="page-enter grid items-start gap-4 min-[1180px]:grid-cols-[minmax(0,1fr)_380px]">
        <div className="flex min-w-0 flex-col gap-4">
          <Overview instance={instance} now={now} />
          <Dependents instance={instance} />
        </div>
        <div className="flex min-w-0 flex-col gap-4">
          <HostBlock instance={instance} />
          <RelatedIncidents path={`middleware/${instance.id}`} scope="middleware" />
        </div>
      </div>
    </Page>
  );
}

/**
 * An instance whose callers used an address that only means something where each caller is. As a
 * badge beside a title; `inline` words it as text, for a table row that keeps its height.
 */
export function Locality({ instance, inline = false }: { instance: Pick<MiddlewareInstance, 'locality' | 'caller_host' | 'caller_service'>; inline?: boolean }) {
  const { t } = useTranslation('devices');
  if (instance.locality === 'indistinct') {
    return (
      <Tooltip content={t('middleware.indistinctHint', { service: instance.caller_service })}>
        <span tabIndex={0} className="inline-flex shrink-0 cursor-help rounded outline-offset-2">
          {inline ? <span className="text-xs font-medium text-warn">{t('middleware.indistinct')}</span> : <Badge tone="warn">{t('middleware.indistinct')}</Badge>}
        </span>
      </Tooltip>
    );
  }
  if (instance.locality === 'network') {
    return (
      <Tooltip content={t('middleware.byNameHint')}>
        <span tabIndex={0} className="inline-flex shrink-0 cursor-help rounded outline-offset-2">
          {inline ? <span className="text-xs text-dim">{t('middleware.byName')}</span> : <Badge>{t('middleware.byName')}</Badge>}
        </span>
      </Tooltip>
    );
  }
  if (instance.locality !== 'caller_host') return null;
  const text = t('middleware.localTo', { host: instance.caller_host });
  return inline ? <span className="shrink-0 truncate text-xs text-dim">{text}</span> : <Badge>{text}</Badge>;
}
