import { useQuery } from '@tanstack/react-query';
import { ChartLine, Database, GitBranch, ScrollText, Sparkles, TriangleAlert, Waypoints } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, Navigate, useParams } from 'react-router';
import { FactList, type EvidenceFact } from '../../../packages/ui/src/detail.js';
import { ApiError } from '../../lib/api';
import { askAssistant, usePageSubject, type PageSubject } from '../../lib/assistantDock';
import { AskAssistant, Badge, Button, buttonClass, EmptyState, gridRow, Page, Panel, ScrollFade, StaleStrip, Tooltip } from '../../ui';
import { ChartWorkspace } from '../../ui/chart/ChartWorkspace';
import { HomePanel, panelLink } from '../home/parts';
import { useSkills } from '../skills/api';
import { defaultRangeSeconds, formatUnit, TimeRangePicker, useTelemetryConfig, useTimeRange, type TimeRange } from '../telemetry/common';
import { exactly, instanceCallsQuery, metricsHref, scopedLogsHref, tracesHref, withSelector } from '../telemetry/links';
import { rangeQuery } from '../telemetry/metricsApi';
import { MetricPlot } from '../telemetry/Traffic';
import { TrendScope } from '../telemetry/TrendScope';
import { useNodeDetail } from '../topology/api';
import { catalogEntry } from '../topology/catalog';
import { MetricChart } from '../topology/ComponentPack';
import { nodeDisplayName, reasonText } from '../topology/format';
import { ResourceTrends } from '../topology/ResourceTrends';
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
    <Page className="@container">
      <Crumbs items={crumbs} />
      {query.isPending ? (
        <div role="status" aria-label={t('common:loading')} className="flex flex-col gap-4">
          <span aria-hidden className="ui-skeleton h-7 w-64 rounded-md" />
          <div className="grid gap-4 @[1040px]:grid-cols-[minmax(0,1fr)_380px]">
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

function DependentLinks({ service }: { service: NonNullable<MiddlewareInstance['dependents']>[number] }) {
  const { t } = useTranslation('devices');
  return (
    <span className="inline-flex shrink-0 items-center">
      <IconLink to={scopedLogsHref({ service: service.name })} label={t('middleware.serviceLogs', { name: service.name })}><ScrollText size={14} aria-hidden /></IconLink>
      <IconLink to={tracesHref(service.name)} label={t('middleware.serviceTraces', { name: service.name })}><GitBranch size={14} aria-hidden /></IconLink>
    </span>
  );
}

function Dependents({ instance }: { instance: MiddlewareInstance }) {
  const { t } = useTranslation(['devices', 'topology']);
  const items = instance.dependents ?? [];
  if (items.length === 0) {
    return (
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 rounded-[var(--radius-panel)] border border-line bg-panel px-4 py-2.5 text-[13px] text-muted">
        <span className="font-medium text-fg">{t('middleware.columns.dependents')}</span>
        <span>{(instance.sources ?? []).includes('traces') ? t('middleware.noDependents') : t('middleware.noDependentsUntraced')}</span>
        <Origin instance={instance} fact="dependents" />
      </div>
    );
  }
  if (items.length === 1) {
    const service = items[0];
    return (
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 rounded-[var(--radius-panel)] border border-line bg-panel px-4 py-2 text-[13px]">
        <span className="font-medium text-muted">{t('middleware.columns.dependents')}</span>
        <Link to={nodeHref(service)} className="motion-fast min-w-0 break-all font-mono font-medium text-fg transition-colors hover:text-accent-fg">{service.name}</Link>
        {service.stale && <Badge tone="warn">{t('middleware.stale')}</Badge>}
        {service.status === 'unknown' && service.reason
          ? <span className="text-xs text-muted">{reasonText(service.reason)}</span>
          : <NodeStatus status={service.status} />}
        <Origin instance={instance} fact="dependents" />
        <span className="ml-auto"><DependentLinks service={service} /></span>
      </div>
    );
  }
  return (
    <HomePanel title={t('middleware.columns.dependents')} hint={t('middleware.dependentsHint')} count={items.length} action={<Origin instance={instance} fact="dependents" />}>
      <ScrollFade className="max-h-[288px]">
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
                <DependentLinks service={service} />
              </span>
            </li>
          ))}
        </ul>
      </ScrollFade>
    </HomePanel>
  );
}

function middlewareTargets(instance: MiddlewareInstance) {
  const joined = instance.joined ?? [];
  return (joined.length > 0 ? joined : [instance]).map(item => ({
    name: item.name,
    environment: item.environment,
    system: item.subtype === 'database' || item.subtype === 'messaging' ? '' : item.subtype,
  }));
}

/** Traced call-rate trend built from `instanceCallsQuery`, summing callers without turning nulls into zeros. */
function InstanceCallsPanel({ instance, range, picker }: { instance: MiddlewareInstance; range: TimeRange; picker: React.ReactNode }) {
  const { t } = useTranslation('devices');
  const config = useTelemetryConfig();
  const traceMetrics = config.data?.trace_metrics;
  const targets = useMemo(() => middlewareTargets(instance), [instance]);
  const callsQuery = useMemo(
    () => (traceMetrics ? instanceCallsQuery(traceMetrics, targets) : ''),
    [traceMetrics, targets],
  );
  const result = useQuery({
    ...rangeQuery(callsQuery, range),
    enabled: Boolean(callsQuery),
    retry: (count, error) => !(error instanceof ApiError && error.status === 404) && count < 1,
  });

  const points = useMemo(() => {
    const items = result.data?.items ?? [];
    if (items.length === 0) return [] as [number, number | null][];
    const byTime = new Map<number, { sum: number; count: number }>();
    for (const series of items) {
      for (const [ts, value] of series.points) {
        const cur = byTime.get(ts) ?? { sum: 0, count: 0 };
        if (value !== null && Number.isFinite(value)) {
          cur.sum += value;
          cur.count += 1;
        }
        byTime.set(ts, cur);
      }
    }
    return Array.from(byTime.entries())
      .sort((a, b) => a[0] - b[0])
      .map(([ts, { sum, count }]): [number, number | null] => [ts, count > 0 ? sum : null]);
  }, [result.data]);

  const hasPoints = points.some(([, v]) => v !== null);
  const formatRps = (v: number) => formatUnit(v, 'rps');
  const missingCalls = config.isError || (result.isError && result.error instanceof ApiError && result.error.status === 404) || (!config.isPending && !traceMetrics);

  return (
    <HomePanel
      title={t('middleware.charts.callsTitle')}
      action={
        <span className="flex flex-wrap items-center gap-2">
          {picker}
          {callsQuery && (
            <Link to={metricsHref(callsQuery, undefined, { from: range.start, to: range.end })} className={panelLink}>
              {t('middleware.jump.metrics')}
            </Link>
          )}
        </span>
      }
    >
      {missingCalls ? (
        <Missing>{t('middleware.charts.callsUnavailable')}</Missing>
      ) : result.isPending || config.isPending ? (
        <div className="p-4"><div role="status" aria-label={t('common:loading')} className="ui-skeleton h-[180px] rounded-md" /></div>
      ) : result.isError || !hasPoints ? (
        <Missing>{t('middleware.charts.callsEmpty')}</Missing>
      ) : (
        <div className="p-4">
          <div className="h-[190px]">
            <MetricPlot
              metric={`middleware-calls:${instance.id}`}
              name={t('middleware.charts.callsTitle')}
              points={points}
              formatValue={formatRps}
            />
          </div>
        </div>
      )}
    </HomePanel>
  );
}

function useComponentSpec(subtype: string) {
  const entry = subtype ? catalogEntry(subtype) : undefined;
  const role = entry?.role?.role.toLowerCase();
  const metrics = (entry?.family.metrics ?? []).filter(m => (m.roles?.length ? role !== undefined && m.roles.some(r => r.toLowerCase() === role) : true));
  const wanted = entry?.family.skills ?? [];
  return { entry, metrics, wanted };
}

function MiddlewareMetricsPanel({ instance, range }: { instance: MiddlewareInstance; range: TimeRange }) {
  const { t } = useTranslation('topology');
  const nodeDetail = useNodeDetail(instance.subtype ? instance.id : null);
  const { entry, metrics } = useComponentSpec(instance.subtype);
  if (!entry || metrics.length === 0) return null;
  const labels = nodeDetail.data?.links?.metric_labels;
  const ambiguous = nodeDetail.data?.links?.metric_labels_ambiguous;
  const sel = labels ? `${exactly('job', labels.job)},${exactly('instance', labels.instance)}` : '';
  if (!sel && ambiguous) {
    return (
      <HomePanel title={t('pack.metrics')}>
        <p className="px-4 py-3 text-xs leading-5 text-muted">{t('pack.ambiguous')}</p>
      </HomePanel>
    );
  }
  if (!sel) return null;
  return (
    <HomePanel title={t('pack.metrics')} className="[&:not(:has([data-metric-chart]))]:hidden">
      <div className="grid grid-cols-1 gap-4 p-4 @[680px]:grid-cols-2">
        {metrics.map(metric => (
          <MetricChart
            key={metric.id}
            metric={metric}
            range={range}
            query={withSelector(metric.query, sel)}
            title={t(`componentMetric.${entry.family.family}.${metric.id}`, { defaultValue: metric.title })}
          />
        ))}
      </div>
    </HomePanel>
  );
}

function MiddlewareSkillsPanel({ instance, subject }: { instance: MiddlewareInstance; subject: PageSubject }) {
  const { t } = useTranslation('topology');
  const { wanted } = useComponentSpec(instance.subtype);
  const skills = useSkills();
  const usable = wanted.length > 0
    ? (skills.data?.items ?? []).filter(s => s.enabled && wanted.includes(s.name)).sort((a, b) => wanted.indexOf(a.name) - wanted.indexOf(b.name))
    : [];
  if (usable.length === 0) return null;
  return (
    <HomePanel title={t('pack.skills')}>
      <div className="flex flex-wrap gap-1.5 px-4 py-3">
        {usable.map(skill => {
          const title = skill.display_title || skill.title || skill.name;
          const desc = skill.display_description || skill.description || '';
          return (
            <Tooltip key={skill.name} content={desc} disabled={!desc}>
              <button
                type="button"
                onClick={() => askAssistant({ subject, question: t('pack.ask', { skill: title, name: subject.name }) })}
                className="motion-fast inline-flex h-7 items-center gap-1 rounded-lg border border-line-strong px-2.5 text-xs font-medium text-fg transition-colors hover:bg-panel-2"
              >
                <Sparkles size={12} aria-hidden className="text-accent-fg" />
                {title}
              </button>
            </Tooltip>
          );
        })}
      </div>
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
  const unavailable = !traced ? t('middleware.jump.metricsNone')
    : config.isPending ? t('common:loading') : t('middleware.jump.metricsUnavailable');
  const targets = middlewareTargets(instance);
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
  const { range, seconds, setSeconds } = useTimeRange(defaultRangeSeconds);
  const picker = <TimeRangePicker seconds={seconds} onChange={setSeconds} />;
  const traced = (instance.sources ?? []).includes('traces');
  // Without a call chart or a dependency list, keep restart history next to the resource evidence.
  const shortOverview = !traced && (instance.dependents?.length ?? 0) <= 1;
  const restarts = <RestartsPanel scope={{ nodeIds: [instance.id] }} />;
  // A missing host is already explicit in the overview. Keep the reason on the listening badge.
  const hostMissing = !instance.host && instance.liveness_reason === 'no_host';
  const subject = { kind: 'middleware' as const, id: String(instance.id), name: instance.name };
  usePageSubject(subject);
  const { host, address, process, port, protocol } = instance;
  const sources = (instance.sources ?? []).map(sourceText);
  const peer = (instance.peer_endpoints ?? []).map(endpointText).join(t('middleware.separator'));
  const endpoint = address || peer || (port > 0 ? `:${port}` : '');
  const joined = instance.joined ?? [];
  const facts: EvidenceFact[] = [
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
  ];
  if (process) {
    facts.push({ label: t('middleware.process'), value: <span className="font-mono">{process}</span> });
  }
  if (sources.length) {
    facts.push({ label: t('middleware.columns.sources'), value: sources.join(t('topology:list.separator')) });
  }
  if (instance.status !== 'unknown' || instance.reason) {
    facts.push({
      label: t('middleware.calls'),
      value: (
        <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
          {(instance.status !== 'unknown' || !instance.reason) && <NodeStatus status={instance.status} />}
          {instance.reason && <span className="text-muted">{reasonText(instance.reason)}</span>}
          <Origin instance={instance} fact="calls" />
        </span>
      ),
    });
  }
  if (joined.length) {
    facts.push({
      label: t('middleware.tracedAs'),
      value: (
        <span className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
          {joined.map(item => {
            const endpoints = (item.peer_endpoints ?? []).map(endpointText).join(t('middleware.separator'));
            return (
              <span key={item.id} className="inline-flex flex-wrap items-baseline gap-x-1.5">
                <span className="font-mono">{item.name}</span>
                {endpoints && <span className="text-xs text-muted">{t('middleware.joinedBy', { endpoint: endpoints })}</span>}
              </span>
            );
          })}
        </span>
      ),
    });
  }
  facts.push({
    label: t('middleware.columns.lastSeen'),
    value: (
      <span className="inline-flex flex-wrap items-center gap-2">
        {instance.last_seen_at ? <ObservedTime at={instance.last_seen_at} now={now} /> : instance.sources?.includes('manual') ? t('middleware.manual') : t('values.noData')}
        {instance.stale && <Badge tone="warn">{t('middleware.stale')}</Badge>}
      </span>
    ),
  });
  return (
    <Page className="@container">
      <AssetHeader
        crumbs={crumbs}
        now={now}
        name={nodeDisplayName(instance)}
        badges={<><TypeChip node={instance} /><AskAssistant subject={subject} /></>}
        metadata={<FactList layout="inline" className="text-[13px] leading-5" facts={facts} />}
        actions={<Jumps instance={instance} />}
      />

      {stale && <StaleStrip onRetry={onRetry} />}

      <div className="page-enter grid gap-4 @[1040px]:grid-cols-[minmax(0,1fr)_380px]">
        <div className="flex min-w-0 flex-col gap-4">
          <ChartWorkspace scope={`middleware:${instance.id}`}>
            <TrendScope nodeId={instance.id} title={nodeDisplayName(instance)}>
              <div className="flex flex-col gap-4">
                <ResourceTrends nodeId={instance.id} />
                {traced && <InstanceCallsPanel instance={instance} range={range} picker={picker} />}
                <MiddlewareMetricsPanel instance={instance} range={range} />
              </div>
            </TrendScope>
          </ChartWorkspace>
          <Dependents instance={instance} />
          {shortOverview && restarts}
        </div>
        <div className="flex min-w-0 flex-col gap-4">
          <RelatedIncidents path={`middleware/${instance.id}`} scope="middleware" className={shortOverview ? 'grow' : undefined} />
          {!shortOverview && restarts}
          <MiddlewareSkillsPanel instance={instance} subject={subject} />
        </div>
      </div>
    </Page>
  );
}

