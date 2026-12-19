import { ChevronRight } from 'lucide-react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate } from 'react-router';
import { formatNumber } from '../../lib/format';
import { Donut, HorizontalBarChart, LegendItem, StatusDot, Swap, type ChartSegment, type PanelHeight, type PanelHeightBreak } from '../../ui';
import { cx } from '../../ui/cx';
import { formatBytes } from '../devices/format';
import { HomePanel } from '../home/parts';
import { useOverview, workloadKinds, type Cluster, type Overview, type Reason, type WorkloadKind } from './api';
import { Age, PodStatus, Ratio, Restarts, StaleNote, ViewError, WorkloadStatus, useReasonText } from './parts';
import { subjectOf, useDrawer } from './url';

/** The resource behind each part of the overview, as `missing` names it. */
const kindResource: Record<WorkloadKind, string> = {
  Deployment: 'deployments', StatefulSet: 'statefulsets', DaemonSet: 'daemonsets', Job: 'jobs', CronJob: 'cronjobs',
};

export function OverviewTab({ cluster }: { cluster: Cluster }) {
  const { t } = useTranslation('kube');
  const overview = useOverview(cluster.id);
  if (overview.isPending) return <OverviewSkeleton />;
  if (overview.isError && !overview.data) {
    return <div className="rounded-[10px] border border-line bg-panel"><ViewError error={overview.error} onRetry={() => void overview.refetch()} /></div>;
  }
  return (
    <div className="flex flex-col gap-4" aria-label={t('tabs.overview')}>
      {overview.isError && <StaleNote error={overview.error} className="rounded-lg border border-bad-line px-3 py-2" />}
      <Stats data={overview.data} />
      <div className="grid gap-4 xl:grid-cols-[minmax(0,5fr)_minmax(0,7fr)]">
        <WorkloadHealth cluster={cluster.id} data={overview.data} scrollHeight="sm" scrollAt="xl" />
        <UnhealthyWorkloads data={overview.data} scrollHeight="sm" scrollAt="xl" />
      </div>
      <div className="grid gap-4 xl:grid-cols-2">
        <RestartingPods data={overview.data} scrollHeight="md" scrollAt="xl" />
        <Warnings cluster={cluster.id} data={overview.data} scrollHeight="md" scrollAt="xl" />
      </div>
    </div>
  );
}

/** Why a part of the overview is missing: the reason `missing` gives for its resource, or a plain "not readable". */
function useMissing(data: Overview) {
  const { t } = useTranslation('kube');
  const reasonText = useReasonText();
  return (...resources: string[]) => {
    const reason: Reason | undefined = resources.map(resource => data.missing?.[resource]).find(Boolean);
    return reason ? reasonText(reason) : t('overview.unreadable');
  };
}

/** Whether any of the resources was cut at the read limit: its counts are lower bounds and its lists partial. */
const cutOf = (data: Overview, ...resources: string[]) => resources.some(resource => data.truncated?.includes(resource));

function Missing({ text }: { text: string }) {
  return <p className="flex items-start gap-1.5 text-xs leading-5 text-muted"><StatusDot tone="warn" className="mt-1.5" />{text}</p>;
}

const statsStrip = 'grid grid-cols-2 gap-px overflow-hidden rounded-[var(--radius-panel)] border border-line bg-line lg:grid-cols-4';
const statsCell = 'flex min-h-[96px] min-w-0 flex-col gap-1 bg-panel px-[var(--panel-gutter)] py-3 [overflow-wrap:anywhere]';

function Stat({ label, children, sub }: { label: string; children: ReactNode; sub?: ReactNode }) {
  return (
    <div className={statsCell}>
      <span className="text-[13px] text-muted">{label}</span>
      {children}
      {sub && <div className="mt-auto text-xs text-muted">{sub}</div>}
    </div>
  );
}

/** A figure that eases in when it changes on a refresh. */
function Figure({ value, unit }: { value: string; unit?: string }) {
  return (
    <span className="flex flex-wrap items-baseline gap-x-1 text-[clamp(21px,1.8vw,30px)] font-semibold leading-8 tracking-tight tabular-nums">
      <Swap token={value}>{value}</Swap>
      {unit && <span className="text-[13px] font-normal text-muted">{unit}</span>}
    </span>
  );
}

function Stats({ data }: { data: Overview }) {
  const { t } = useTranslation('kube');
  const missing = useMissing(data);
  const { nodes, pods } = data;
  const nodesCut = cutOf(data, 'nodes');
  const podsCut = cutOf(data, 'pods');
  const partial = <span className="inline-flex items-center gap-1.5 text-warn"><StatusDot tone="warn" />{t('overview.partial')}</span>;
  return (
    <div className={statsStrip}>
      <Stat
        label={t('overview.nodes')}
        sub={nodes && (nodes.healthy < nodes.total
          ? <span className="inline-flex items-center gap-1.5 text-bad"><StatusDot tone="bad" />{t('overview.nodesNotReady', { count: nodes.total - nodes.healthy })}</span>
          : nodesCut ? partial : <span className="inline-flex items-center gap-1.5"><StatusDot tone="ok" />{t('overview.allReady')}</span>)}
      >
        {nodes ? <Figure value={`${formatNumber(nodes.healthy)}/${formatNumber(nodes.total)}${nodesCut ? '+' : ''}`} /> : <Missing text={missing('nodes')} />}
      </Stat>
      <Stat label={t('overview.namespaces')}>
        {data.namespaces !== null ? <Figure value={`${formatNumber(data.namespaces)}${cutOf(data, 'namespaces') ? '+' : ''}`} /> : <Missing text={missing('namespaces')} />}
      </Stat>
      <Stat
        label={t('overview.pods')}
        sub={pods && (pods.unhealthy > 0
          ? <span className="inline-flex items-center gap-1.5 text-warn"><StatusDot tone="warn" />{t('overview.podsUnhealthy', { count: pods.unhealthy })}</span>
          : podsCut ? partial : <span className="inline-flex items-center gap-1.5"><StatusDot tone="ok" />{t('overview.podsFine')}</span>)}
      >
        {pods ? (() => {
          const podSegments: ChartSegment[] = [
            { value: pods.running, tone: 'ok', label: t('overview.running') },
            { value: pods.pending, tone: 'warn', label: t('overview.podPending') },
            { value: pods.succeeded, tone: 'info', label: t('overview.podSucceeded') },
            { value: pods.failed, tone: 'bad', label: t('overview.podFailed') },
          ];
          return (
            <div className="flex flex-col gap-1.5">
              <div className="flex items-center justify-between gap-2">
                <Figure value={`${formatNumber(pods.running)}/${formatNumber(pods.total)}${podsCut ? '+' : ''}`} unit={t('overview.running')} />
                <Donut subject="kube:pods-status" size={48} thickness={5} segments={podSegments} center={pods.total} />
              </div>
              <div className="flex flex-wrap gap-x-2.5 gap-y-0.5">
                {podSegments.filter(seg => seg.value > 0).map(seg => <LegendItem key={seg.label} segment={seg} />)}
              </div>
            </div>
          );
        })() : <Missing text={missing('pods')} />}
      </Stat>
      <Stat
        label={t('overview.capacity')}
        sub={data.memory_bytes !== null && t('overview.memory', { value: `${formatBytes(data.memory_bytes)}${nodesCut ? '+' : ''}` })}
      >
        {data.cpu_cores !== null
          ? <Figure value={`${formatNumber(data.cpu_cores, { maximumFractionDigits: 1 })}${nodesCut ? '+' : ''}`} unit={t('overview.cores', { count: data.cpu_cores })} />
          : <Missing text={missing('nodes')} />}
      </Stat>
    </div>
  );
}

function WorkloadHealth({ cluster, data, scrollHeight, scrollAt }: { cluster: number; data: Overview; scrollHeight?: PanelHeight; scrollAt?: PanelHeightBreak }) {
  const { t } = useTranslation('kube');
  const navigate = useNavigate();
  const missing = useMissing(data);
  const partial = cutOf(data, ...Object.values(kindResource));
  const barItems = workloadKinds.flatMap(kind => {
    const tally = data.workloads?.[kind];
    if (!tally) return [];
    const unhealthy = Math.max(0, tally.total - tally.healthy);
    return [{
      key: kind,
      label: kind,
      values: [tally.healthy, unhealthy],
      detail: `${t('overview.healthyCount')} ${tally.healthy} · ${t('overview.unhealthyCount')} ${unhealthy}`,
    }];
  });
  const stackedSeries = [
    { name: t('overview.healthyCount'), tone: 'ok' as const },
    { name: t('overview.unhealthyCount'), tone: 'warn' as const },
  ];
  return (
    <HomePanel
      title={t('overview.workloadHealth')}
      scrollHeight={scrollHeight}
      scrollAt={scrollAt}
      footer={partial ? <div className="border-t border-panel-2 px-4 py-2"><Missing text={t('overview.partialList')} /></div> : undefined}
    >
      {barItems.length > 0 && (
        <div className="border-b border-panel-2 px-4 py-2.5">
          <HorizontalBarChart
            sourceKey={`kube-workloads:${cluster}`}
            ariaLabel={t('overview.workloadHealth')}
            items={barItems}
            stackedSeries={stackedSeries}
            height={Math.max(150, barItems.length * 28 + 42)}
            onItemClick={kind => void navigate(`/kube/${cluster}/workloads?kind=${kind}`)}
          />
        </div>
      )}
      <ul className="flex flex-col py-1">
        {workloadKinds.map(kind => {
          const tally = data.workloads?.[kind];
          return (
            <li key={kind}>
              <Link
                to={`/kube/${cluster}/workloads?kind=${kind}`}
                className="motion-fast group flex items-center gap-3 px-4 py-2 text-[13px] transition-colors hover:bg-panel-2"
              >
                <span className="w-[92px] shrink-0 font-medium">{kind}</span>
                {tally ? (
                  <>
                    <span aria-hidden className="h-1.5 flex-1 overflow-hidden rounded-full bg-panel-2">
                      <span
                        className={cx('motion-slow block h-full origin-left rounded-full transition-transform', tally.healthy < tally.total ? 'bg-warn' : 'bg-ok')}
                        style={{ transform: `scaleX(${tally.total > 0 ? tally.healthy / tally.total : 0})` }}
                      />
                    </span>
                    <span className="w-16 text-right"><Ratio ready={tally.healthy} total={tally.total} />{cutOf(data, kindResource[kind]) && <span className="text-warn">+</span>}</span>
                  </>
                ) : (
                  <span className="flex-1"><Missing text={missing(kindResource[kind])} /></span>
                )}
                <ChevronRight size={14} aria-hidden className="motion-fast shrink-0 text-dim transition-transform group-hover:translate-x-0.5" />
              </Link>
            </li>
          );
        })}
      </ul>
    </HomePanel>
  );
}

function Rows({ children }: { children: ReactNode }) {
  return <ul className="flex flex-col divide-y divide-panel-2">{children}</ul>;
}

function RowButton({ onClick, children }: { onClick: () => void; children: ReactNode }) {
  return (
    <li>
      <button type="button" onClick={onClick} className="motion-fast flex w-full items-center gap-3 px-4 py-2 text-left text-[13px] transition-colors hover:bg-panel-2">
        {children}
      </button>
    </li>
  );
}

function Quiet({ children }: { children: ReactNode }) {
  return <p className="flex flex-1 items-center gap-2 px-4 py-6 text-[13px] text-muted"><StatusDot tone="ok" />{children}</p>;
}

function UnhealthyWorkloads({ data, scrollHeight, scrollAt }: { data: Overview; scrollHeight?: PanelHeight; scrollAt?: PanelHeightBreak }) {
  const { t } = useTranslation('kube');
  const missing = useMissing(data);
  const drawer = useDrawer();
  const list = data.unhealthy;
  const partial = cutOf(data, ...Object.values(kindResource));
  return (
    <HomePanel
      title={t('overview.unhealthy')}
      count={list?.length}
      scrollHeight={scrollHeight}
      scrollAt={scrollAt}
      footer={partial ? <div className="border-t border-panel-2 px-4 py-2"><Missing text={t('overview.partialList')} /></div> : undefined}
    >
      {list === null ? <div className="px-4 py-4"><Missing text={missing(...Object.values(kindResource))} /></div>
        : list.length === 0 ? !partial && <Quiet>{t('overview.noUnhealthy')}</Quiet>
        : (
          <Rows>
            {list.map(item => (
              <RowButton key={`${item.kind}/${item.namespace}/${item.name}`} onClick={() => drawer.open({ type: 'workload', kind: item.kind, namespace: item.namespace, name: item.name })}>
                <WorkloadStatus status={item.status} />
                <span className="min-w-0 flex-1 truncate"><span className="text-dim">{item.kind}/</span><span className="font-mono text-xs">{item.name}</span></span>
                <span className="hidden max-w-[140px] truncate text-xs text-dim sm:block">{item.namespace}</span>
                <span className="w-14 text-right">{item.kind === 'Job' || item.kind === 'CronJob' ? <span className="text-dim">—</span> : <Ratio ready={item.ready} total={item.desired} />}</span>
              </RowButton>
            ))}
          </Rows>
        )}
    </HomePanel>
  );
}

function RestartingPods({ data, scrollHeight, scrollAt }: { data: Overview; scrollHeight?: PanelHeight; scrollAt?: PanelHeightBreak }) {
  const { t } = useTranslation('kube');
  const missing = useMissing(data);
  const drawer = useDrawer();
  const list = data.restarting;
  const partial = cutOf(data, 'pods');
  const chartPods = (list ?? []).filter(pod => pod.restarts > 0).slice(0, 10);
  const restartItems = chartPods.map((pod, idx) => ({
    key: String(idx),
    label: pod.name,
    value: pod.restarts,
    tone: (pod.health === 'error' ? 'bad' : 'warn') as 'bad' | 'warn',
    detail: `${pod.namespace}/${pod.name} · ${pod.restarts} ${t('overview.restartsUnit')}`,
  }));
  return (
    <HomePanel
      title={t('overview.restarting')}
      count={list?.length}
      scrollHeight={scrollHeight}
      scrollAt={scrollAt}
      footer={partial ? <div className="border-t border-panel-2 px-4 py-2"><Missing text={t('overview.partialList')} /></div> : undefined}
    >
      {list === null ? <div className="px-4 py-4"><Missing text={missing('pods')} /></div>
        : list.length === 0 ? !partial && <Quiet>{t('overview.noRestarting')}</Quiet>
        : (
          <>
            {restartItems.length > 0 && (
              <div className="border-b border-panel-2 px-4 py-2.5">
                <HorizontalBarChart
                  sourceKey="kube-restarting-pods"
                  ariaLabel={t('overview.restarting')}
                  items={restartItems}
                  unit={t('overview.restartsUnit')}
                  height={Math.max(140, Math.min(240, restartItems.length * 24 + 24))}
                  onItemClick={(_key, index) => {
                    const pod = chartPods[index];
                    if (pod) drawer.open({ type: 'pod', namespace: pod.namespace, name: pod.name });
                  }}
                />
              </div>
            )}
            <Rows>
              {list.map(pod => (
                <RowButton key={`${pod.namespace}/${pod.name}`} onClick={() => drawer.open({ type: 'pod', namespace: pod.namespace, name: pod.name })}>
                  <PodStatus pod={pod} />
                  <span className="min-w-0 flex-1 truncate font-mono text-xs">{pod.name}</span>
                  <span className="hidden max-w-[140px] truncate text-xs text-dim sm:block">{pod.namespace}</span>
                  <span className="w-12 text-right"><Restarts value={pod.restarts} /></span>
                </RowButton>
              ))}
            </Rows>
          </>
        )}
    </HomePanel>
  );
}

function Warnings({ cluster, data, scrollHeight, scrollAt }: { cluster: number; data: Overview; scrollHeight?: PanelHeight; scrollAt?: PanelHeightBreak }) {
  const { t } = useTranslation('kube');
  const missing = useMissing(data);
  const drawer = useDrawer();
  const list = data.warnings;
  const partial = cutOf(data, 'events');
  return (
    <HomePanel
      title={t('overview.warnings')}
      count={data.warning_count ?? undefined}
      scrollHeight={scrollHeight}
      scrollAt={scrollAt}
      footer={partial ? <div className="border-t border-panel-2 px-4 py-2"><Missing text={t('overview.partialList')} /></div> : undefined}
      action={<Link to={`/kube/${cluster}/events?type=Warning`} className="motion-fast text-xs text-accent-fg transition-colors hover:text-accent-text">{t('overview.allEvents')}</Link>}
    >
      {list === null ? <div className="px-4 py-4"><Missing text={missing('events')} /></div>
        : list.length === 0 ? !partial && <Quiet>{t('overview.noWarnings')}</Quiet>
        : (
          <Rows>
            {list.map((event, index) => {
              const subject = subjectOf(event.object.kind, event.namespace, event.object.name);
              const body = (
                <>
                  <StatusDot tone="warn" />
                  <span className="min-w-0 flex-1">
                    <span className="flex items-baseline gap-2">
                      <span className="font-medium text-warn">{event.reason}</span>
                      <span className="truncate font-mono text-xs text-dim">{event.object.kind}/{event.object.name}</span>
                    </span>
                    <span className="block truncate text-xs text-muted">{event.message}</span>
                  </span>
                  <span className="shrink-0 text-xs"><Age at={event.last_seen ?? event.first_seen} /></span>
                </>
              );
              const key = `${event.object.kind}/${event.object.name}/${event.reason}/${index}`;
              return subject
                ? <RowButton key={key} onClick={() => drawer.open(subject)}>{body}</RowButton>
                : <li key={key} className="flex items-center gap-3 px-4 py-2 text-[13px]">{body}</li>;
            })}
          </Rows>
        )}
    </HomePanel>
  );
}

export function StatsSkeleton() {
  return (
    <div aria-hidden className={statsStrip}>
      {[0, 1, 2, 3].map(index => (
        <div key={index} className={statsCell}>
          <span className="ui-skeleton h-4 w-16 max-w-full rounded" />
          <span className="ui-skeleton mt-1 h-6 w-24 max-w-full rounded" />
        </div>
      ))}
    </div>
  );
}

function OverviewSkeleton() {
  const { t } = useTranslation('kube');
  return (
    <div role="status" aria-label={t('loading')} className="flex flex-col gap-4">
      <StatsSkeleton />
      <div className="grid gap-4 xl:grid-cols-[minmax(0,5fr)_minmax(0,7fr)]">
        {[0, 1].map(index => (
          <div key={index} className="flex flex-col gap-3 rounded-[10px] border border-line bg-panel p-4">
            {[0, 1, 2, 3, 4].map(row => <span key={row} className="ui-skeleton h-4 rounded" style={{ width: `${60 + ((row * 13) % 35)}%` }} />)}
          </div>
        ))}
      </div>
    </div>
  );
}
