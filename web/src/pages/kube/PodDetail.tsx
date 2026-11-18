import * as TabsPrimitive from '@radix-ui/react-tabs';
import { AlertTriangle, RefreshCw } from 'lucide-react';
import { useQuery } from '@tanstack/react-query';
import { Suspense, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { formatDateTime, formatNumber } from '../../lib/format';
import { useMe } from '../../lib/session';
import { Badge, IconButton, Labels, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Switch, Tabs, TabsList, TabsTrigger, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { useTimezone } from '../incidents/time';
import { ObjectMetrics } from '../devices/HostMetrics';
import { exactly } from '../telemetry/links';
import { coverageQuery } from '../telemetry/metricsApi';
import { useLogs, usePod, type Container, type PodDetail } from './api';
import { Age, Conditions, CopyButton, DetailSkeleton, Dot, EventList, Facts, PodStatus, Ratio, Restarts, Section, StaleNote, ViewError } from './parts';
import { Owner } from './PodsTab';
import { subjectOf, useDrawer } from './url';

type PodTab = 'overview' | 'metrics' | 'containers' | 'events' | 'logs';

export function PodView({ cluster, namespace, name }: { cluster: number; namespace: string; name: string }) {
  const { t } = useTranslation('kube');
  const pod = usePod(cluster, { namespace, name });
  const [tab, setTab] = useState<PodTab>('overview');
  // The log route wants operator; a refusal anyway (a stale role) drops the tab instead of showing an error.
  const role = useMe().data?.role;
  const [denied, setDenied] = useState(false);
  const canLogs = (role === 'admin' || role === 'operator') && !denied;
  const podTabs: PodTab[] = canLogs ? ['overview', 'metrics', 'containers', 'events', 'logs'] : ['overview', 'metrics', 'containers', 'events'];
  if (pod.isPending) return <DetailSkeleton />;
  if (pod.isError && !pod.data) return <ViewError error={pod.error} onRetry={() => void pod.refetch()} />;
  const data = pod.data;
  const containers = data.containers ?? [];
  const crashed = containers.some(container => container.last_termination);
  return (
    <Tabs value={tab} onValueChange={value => setTab(value as PodTab)} className={`flex flex-1 flex-col ${tab === 'logs' ? 'min-h-0' : ''}`}>
      {pod.isError && <StaleNote error={pod.error} />}
      <TabsList aria-label={t('pod.tabs.label')} className="sticky top-0 z-10 bg-panel px-3">
        {podTabs.map(value => (
          <TabsTrigger key={value} value={value} className="motion-fast transition-colors">
            {t(`pod.tabs.${value}`)}
            {value === 'containers' && crashed && <Dot tone="bad" className="size-1.5" />}
            {value === 'events' && (data.events ?? []).length > 0 && <span className="text-xs font-normal tabular-nums text-dim">{formatNumber((data.events ?? []).length)}</span>}
          </TabsTrigger>
        ))}
      </TabsList>
      <TabsPrimitive.Content value="overview" className="page-enter"><PodOverview pod={data} /></TabsPrimitive.Content>
      <TabsPrimitive.Content value="metrics" className="page-enter px-5 py-4">
        {/* The charts load their wording on first use; wait here, not in place of the whole page. */}
        <Suspense fallback={<DetailSkeleton />}><PodMetrics pod={data} /></Suspense>
      </TabsPrimitive.Content>
      <TabsPrimitive.Content value="containers" className="page-enter flex flex-col gap-3 px-5 py-4">
        {containers.length === 0 ? <p className="text-[13px] text-dim">{t('detail.none')}</p> : containers.map(container => <ContainerCard key={`${container.init ? 'init-' : ''}${container.name}`} container={container} />)}
      </TabsPrimitive.Content>
      <TabsPrimitive.Content value="events" className="page-enter px-5 py-4"><PodEvents pod={data} /></TabsPrimitive.Content>
      <TabsPrimitive.Content value="logs" className="page-enter flex min-h-0 flex-1 flex-col"><LogsView cluster={cluster} pod={data} onDenied={() => { setDenied(true); setTab('overview'); }} /></TabsPrimitive.Content>
    </Tabs>
  );
}

/** The pod's resource charts over the last hour, from what the metrics source holds for pods. */
function PodMetrics({ pod }: { pod: PodDetail }) {
  const { t } = useTranslation('kube');
  const coverage = useQuery(coverageQuery);
  // Fixed when the tab opens; reopening the tab moves the hour along.
  const [range] = useState(() => { const end = Math.floor(Date.now() / 1000); return { start: end - 3600, end }; });
  const status = coverage.data && (coverage.data.objects.find(item => item.object === 'pod')?.status ?? (coverage.data.error ? 'failed' : 'absent'));
  const target = coverage.isError ? { unshown: 'failed' as const }
    : !status ? undefined
    : status === 'available' ? { sel: `${exactly('namespace', pod.namespace)},${exactly('pod', pod.name)}` }
    : { unshown: status };
  return <ObjectMetrics object="pod" title={t('pod.metrics')} target={target} range={range} onRetry={() => void coverage.refetch()} />;
}

function PodOverview({ pod }: { pod: PodDetail }) {
  const { t } = useTranslation('kube');
  const drawer = useDrawer();
  const timezone = useTimezone();
  return (
    <>
      <Section title={t('detail.summary')}>
        <Facts rows={[
          [t('columns.status'), <PodStatus pod={pod} />],
          [t('fields.phase'), pod.phase],
          [t('columns.namespace'), pod.namespace],
          [t('columns.ready'), <Ratio ready={pod.ready} total={pod.total} />],
          [t('columns.restarts'), <Restarts value={pod.restarts} />],
          [t('columns.owner'), pod.owner ? <Owner pod={pod} onOpen={drawer.open} /> : null],
          [t('columns.node'), pod.node ? (
            <button type="button" onClick={() => drawer.open({ type: 'node', name: pod.node })} className="motion-fast font-mono text-xs transition-colors hover:text-accent-fg">{pod.node}</button>
          ) : null],
          [t('fields.podIP'), pod.pod_ip && <span className="font-mono text-xs">{pod.pod_ip}</span>],
          [t('fields.hostIP'), pod.host_ip && <span className="font-mono text-xs">{pod.host_ip}</span>],
          [t('fields.qos'), pod.qos],
          [t('columns.created'), formatDateTime(pod.created_at, timezone ?? undefined)],
          [t('fields.started'), pod.started_at && <Age at={pod.started_at} />],
        ]} />
      </Section>
      <Section title={t('detail.labels')}><Labels labels={pod.labels} /></Section>
      <Section title={t('detail.conditions')}><Conditions conditions={pod.conditions} /></Section>
    </>
  );
}

function PodEvents({ pod }: { pod: PodDetail }) {
  const drawer = useDrawer();
  return (
    <EventList
      events={pod.events}
      onObject={event => {
        const subject = subjectOf(event.object.kind, event.namespace || pod.namespace, event.object.name);
        if (subject) drawer.open(subject);
      }}
    />
  );
}

const stateTone = (container: Container): Tone => {
  if (container.state === 'running') return container.ready ? 'ok' : 'warn';
  if (container.state === 'terminated') return container.reason === 'Completed' ? 'neutral' : 'bad';
  if (container.state === 'waiting') return /BackOff|Err|Invalid/.test(container.reason ?? '') ? 'bad' : 'warn';
  return 'neutral';
};

function ContainerCard({ container }: { container: Container }) {
  const { t } = useTranslation('kube');
  const timezone = useTimezone();
  const last = container.last_termination;
  const tone = stateTone(container);
  return (
    <article className="flex flex-col gap-2.5 rounded-lg border border-line bg-bg/40 p-3.5">
      <header className="flex flex-wrap items-center gap-2">
        <Dot tone={tone} />
        <h4 className="font-mono text-[13px] font-semibold">{container.name}</h4>
        {container.init && <Badge>{t('container.init')}</Badge>}
        <Badge tone={tone}>{container.reason || t(`container.state.${container.state || 'unknown'}`)}</Badge>
        <span className="ml-auto inline-flex items-center gap-1.5 text-xs text-muted">{t('columns.restarts')}<Restarts value={container.restarts} /></span>
      </header>
      <p className="break-all font-mono text-xs text-code-fg">{container.image}</p>
      <div className="flex flex-wrap gap-x-5 gap-y-1 text-xs text-muted">
        <span>{t(`container.state.${container.state || 'unknown'}`)}</span>
        {container.ready && <span className="text-ok">{t('container.ready')}</span>}
        {container.exit_code !== undefined && <span>{t('container.exitCode', { code: container.exit_code })}</span>}
        {container.started_at && <span className="inline-flex gap-1">{t('fields.started')}<Age at={container.started_at} /></span>}
      </div>
      {container.message && <p className="break-words text-xs text-muted">{container.message}</p>}
      {last && (
        <div className="ui-reveal flex flex-col gap-1 rounded-md border border-bad-line bg-bad-soft px-3 py-2 text-xs leading-5">
          <p className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-bad-text">
            <AlertTriangle size={13} aria-hidden className="shrink-0" />
            <span className="font-semibold">{t('container.lastTermination')}</span>
            <span className="font-mono font-semibold">{last.reason || '—'}</span>
            <span className="tabular-nums">{t('container.exitCode', { code: last.exit_code })}</span>
            {last.signal ? <span className="tabular-nums">{t('container.signal', { signal: last.signal })}</span> : null}
            {last.finished_at && <span className="text-bad-text/80">{formatDateTime(last.finished_at, timezone ?? undefined)}</span>}
          </p>
          {last.message && <pre className="max-h-32 overflow-auto whitespace-pre-wrap break-words font-mono text-[11.5px] text-fg/90">{last.message}</pre>}
        </div>
      )}
    </article>
  );
}

const lineOptions = [100, 200, 500, 1000, 2000];

function LogsView({ cluster, pod, onDenied }: { cluster: number; pod: PodDetail; onDenied: () => void }) {
  const { t } = useTranslation('kube');
  const containers = pod.containers ?? [];
  const ordered = [...containers.filter(item => !item.init), ...containers.filter(item => item.init)];
  const [container, setContainer] = useState(ordered[0]?.name ?? '');
  const [tail, setTail] = useState(200);
  const [previous, setPrevious] = useState(false);
  const logs = useLogs(cluster, { namespace: pod.namespace, name: pod.name }, { container, tail, previous }, true);
  const box = useRef<HTMLDivElement>(null);
  // A failed read keeps the last answer in data; none of it belongs to what was asked now.
  const shown = logs.isError ? undefined : logs.data;
  const text = shown?.text ?? '';
  const forbidden = logs.error instanceof ApiError && logs.error.status === 403;
  useEffect(() => { if (forbidden) onDenied(); }, [forbidden, onDenied]);

  // A new answer lands at its newest line.
  useLayoutEffect(() => {
    const element = box.current;
    if (element) element.scrollTop = element.scrollHeight;
  }, [text]);

  const current = containers.find(item => item.name === container);
  const hasPrevious = !!current?.last_termination || (current?.restarts ?? 0) > 0;

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-2.5 px-5 py-3">
      <div className="flex flex-wrap items-center gap-2">
        {ordered.length > 1 ? (
          <div className="w-[180px]"><Select value={container} onValueChange={setContainer}>
            <SelectTrigger aria-label={t('logs.container')} className="font-mono text-xs"><SelectValue /></SelectTrigger>
            <SelectContent>
              {ordered.map(item => (
                <SelectItem key={item.name} value={item.name}>
                  <span className="font-mono text-xs">{item.name}</span>{item.init && <span className="ml-2 text-xs text-dim">{t('container.init')}</span>}
                </SelectItem>
              ))}
            </SelectContent>
          </Select></div>
        ) : (
          <span className="inline-flex h-8 items-center rounded-lg border border-line px-2.5 font-mono text-xs">{container || '—'}</span>
        )}
        <div className="w-[136px]"><Select value={String(tail)} onValueChange={value => setTail(Number(value))}>
          <SelectTrigger aria-label={t('logs.lines')}><SelectValue /></SelectTrigger>
          <SelectContent>
            {lineOptions.map(value => <SelectItem key={value} value={String(value)}>{t('logs.lineCount', { count: value })}</SelectItem>)}
          </SelectContent>
        </Select></div>
        <label className={cx('inline-flex items-center gap-2 text-[13px]', hasPrevious ? 'cursor-pointer text-muted' : 'text-dim')}>
          <Switch checked={previous} onCheckedChange={setPrevious} disabled={!hasPrevious && !previous} />
          {t('logs.previous')}
        </label>
        <div className="ml-auto flex items-center gap-0.5">
          <IconButton label={t('logs.refresh')} onClick={() => void logs.refetch()} disabled={!container}>
            <RefreshCw size={14} aria-hidden className={cx(logs.isFetching && 'animate-spin text-accent-fg')} />
          </IconButton>
          <CopyButton text={text} label={t('logs.copy')} disabled={text === ''} />
        </div>
      </div>
      <div className="relative flex min-h-[320px] flex-1 flex-col overflow-hidden rounded-lg border border-line bg-code-bg">
        {shown?.truncated && <p className="ui-reveal border-b border-line bg-warn-soft px-3 py-1 text-xs text-warn">{t('logs.truncated')}</p>}
        {logs.isError ? (
          <ViewError error={logs.error} onRetry={() => void logs.refetch()} />
        ) : logs.isPending ? (
          <div role="status" aria-label={t('loading')} className="flex flex-col gap-2 p-4">
            {[0, 1, 2, 3, 4, 5].map(row => <span key={row} className="ui-skeleton h-3 rounded opacity-50" style={{ width: `${35 + ((row * 17) % 55)}%` }} />)}
          </div>
        ) : (
          <div ref={box} className={cx('motion-base min-h-0 flex-1 overflow-auto transition-opacity', logs.isFetching && 'opacity-60')}>
            {text === ''
              ? <p className="p-4 text-[13px] text-dim">{t('logs.empty')}</p>
              : <pre className="min-w-max px-3.5 py-3 font-mono text-xs leading-[18px] text-code-fg">{text}</pre>}
          </div>
        )}
      </div>
      {shown && <p className="text-right text-xs tabular-nums text-dim">{t('logs.shown', { count: shown.lines })}</p>}
    </div>
  );
}
