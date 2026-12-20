import { useQuery, useQueryClient } from '@tanstack/react-query';
import { RotateCw, Server } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useLocation, useNavigate, useParams, useSearchParams } from 'react-router';
import { api, ApiError } from '../../lib/api';
import { usePageSubject } from '../../lib/assistantDock';
import { useCanOperate, useIsAdmin, useTimezone } from '../../lib/session';
import { AskAssistant, Button, buttonClass, EmptyState, IconButton, Page, Panel, StaleStrip, Tabs, TabsContent, TabsList, TabsTrigger } from '../../ui';
import { cx } from '../../ui/cx';
import { ChangesPanel } from '../home/ChangesPanel';
import { SilenceButton } from '../silences/SilenceButton';
import { defaultRangeSeconds, fixedRange, formatTime, maxRangeSeconds, parseRangeSeconds, rangeToIso, TimeRangePicker, useTimeRange, type TimeRange } from '../telemetry/common';
import { coverageQuery, refreshCapabilities, type Coverage } from '../telemetry/metricsApi';
import { RequestTerminal } from '../terminal/RequestDialog';
import { useHostChanges, useHostContainers, type Device, type DeviceList } from './api';
import { AssetHeader, Crumbs } from './blocks';
import { ContainersPanel } from './ContainersPanel';
import { MachineConflictReview } from './EdgeAgentsSection';
import { HostLogs } from './HostLogs';
import { DeviceMetrics, ResourceSnapshot } from './HostMetrics';
import { DisksSection, EdgeGrantsSection, HostFactsSection, hostNameOf, hostSummary, InterfacesSection, RemoveDevice } from './HostSections';
import { HostWorkloads } from './HostWorkloads';
import { RestartsPanel } from '../restarts/RestartsPanel';
import { HostSecurityPanel } from '../security/HostSecurityPanel';
import { RelatedIncidents } from './RelatedIncidents';
import { DeviceStatus } from './status';

// Keep one scroll owner per information card when the inventory expands.
const card = 'ui-scroll flex min-w-0 flex-col gap-3.5 overflow-y-auto overscroll-y-contain rounded-[var(--radius-panel)] border border-line bg-panel p-4 max-h-[clamp(28rem,100dvh_-_15rem,36rem)] [&>div]:shrink-0';
const columns = 'grid gap-4 @[840px]:grid-cols-[minmax(0,1fr)_minmax(360px,38%)]';
const activityColumns = 'grid gap-4 @[840px]:grid-cols-[minmax(0,5fr)_minmax(0,7fr)]';

interface HostSnapshot {
  device: Device;
  now: string;
  recommended_edge?: string;
}

/** `/devices/hosts/:id`: one machine in depth. Every block reads on its own and fails on its own. */
export function HostPage() {
  const { t } = useTranslation('devices');
  const id = Number(useParams().id);
  const client = useQueryClient();
  const valid = Number.isSafeInteger(id) && id > 0;
  const devices = useQuery({
    queryKey: ['devices', id],
    queryFn: () => api<HostSnapshot>(`/devices/${id}`),
    enabled: valid,
    staleTime: 15_000,
    refetchInterval: 30_000,
    placeholderData: () => {
      const list = client.getQueryData<DeviceList>(['devices']);
      const matched = list?.items.find(d => d.id === id);
      if (!matched) return undefined;
      return { device: matched, now: list?.now ?? new Date().toISOString() };
    },
    retry: (count, error) => !(error instanceof ApiError && error.status === 404) && count < 1,
  });
  const missing = !valid || (devices.error instanceof ApiError && devices.error.status === 404);

  if (!missing && devices.data) return <Host key={id} {...devices.data} stale={devices.isError} onRetryDevices={() => void devices.refetch()} />;
  return (
    <Page>
      <Crumbs items={[{ label: t('title'), to: '/devices' }, { label: t('tabs.hosts'), to: '/devices' }]} />
      {!missing && devices.isPending ? (
        <div role="status" aria-label={t('common:loading')} className="@container flex flex-col gap-4">
          <span aria-hidden className="ui-skeleton h-7 w-56 max-w-full rounded-md" />
          <span aria-hidden className="ui-skeleton h-5 w-80 max-w-full rounded-md" />
          <div className={columns}>
            <span aria-hidden className="ui-skeleton h-28 rounded-[var(--radius-panel)]" />
            <span aria-hidden className="ui-skeleton h-56 rounded-[var(--radius-panel)]" />
          </div>
        </div>
      ) : !missing && devices.isError ? (
        <Panel>
          <EmptyState tone="bad" title={t('host.loadFailed', { reason: devices.error.message })} action={<Button size="sm" onClick={() => void devices.refetch()}>{t('list.retry')}</Button>} />
        </Panel>
      ) : (
        <Panel>
          <EmptyState icon={<Server size={18} strokeWidth={1.8} />} title={t('host.notFound')} action={<Link to="/devices" className={buttonClass()}>{t('host.backToList')}</Link>} />
        </Panel>
      )}
    </Page>
  );
}

function HostActivity({ device }: { device: Device }) {
  const { t } = useTranslation('devices');
  const changes = useHostChanges(device.id);
  return (
    <div className={activityColumns}>
      <HostSecurityPanel deviceId={device.id} online={device.status === 'online'} />
      <ChangesPanel query={changes} scrollHeight="lg" scrollAt="max" hint={t('changes.hint')} here={`/devices/hosts/${device.id}`} />
    </div>
  );
}

function Host({ device, now, recommended_edge, stale, onRetryDevices }: HostSnapshot & { stale: boolean; onRetryDevices: () => void }) {
  const { t } = useTranslation('devices');
  const navigate = useNavigate();
  const client = useQueryClient();
  const isAdmin = useIsAdmin();
  const canOperate = useCanOperate();
  const timezone = useTimezone();
  const [params, setParams] = useSearchParams();
  const { state } = useLocation();
  const requested = params.get('tab');
  const tab = requested === 'telemetry' || requested === 'activity' || requested === 'info' ? requested : 'overview';
  const selected = fixedRange(params.get('from'), params.get('to'));
  const fixed = selected && selected.end - selected.start <= maxRangeSeconds ? selected : undefined;
  const { range, seconds, refresh } = useTimeRange(parseRangeSeconds(params.get('range')), fixed);
  const setTab = (value: string) => {
    const next = new URLSearchParams(params);
    if (value === 'overview') next.delete('tab');
    else next.set('tab', value);
    if (value === 'telemetry') refresh();
    setParams(next, { replace: true, state });
  };
  const setWindow = (value: number | TimeRange) => {
    const next = new URLSearchParams(params);
    next.delete('range');
    next.delete('from');
    next.delete('to');
    if (typeof value === 'number') {
      if (value !== defaultRangeSeconds) next.set('range', String(value));
      refresh();
    } else {
      next.set('from', String(value.start));
      next.set('to', String(value.end));
    }
    setParams(next, { replace: true, state });
  };
  const [refreshing, setRefreshing] = useState(false);
  const spinTimer = useRef<number>(undefined);
  useEffect(() => () => window.clearTimeout(spinTimer.current), []);

  const picker = <TimeRangePicker seconds={seconds} fixed={fixed} onChange={setWindow} onFixed={setWindow} />;
  const containers = useHostContainers(device.id);
  const hasContainers = (containers.data?.items?.length ?? 0) > 0;
  const host = hostNameOf(device);
  const iso = useMemo(() => tab === 'telemetry' ? rangeToIso(range) : undefined, [tab, range]);
  const subject = { kind: 'device' as const, id: String(device.id), name: device.name, range: iso };
  usePageSubject(subject);
  const summary = hostSummary(device, t);

  const handleRefresh = async () => {
    setRefreshing(true);
    window.clearTimeout(spinTimer.current);
    const moving = !fixed && range.end !== Math.floor(Date.now() / 1000);
    refresh();
    const cachedCaps = client.getQueryData<Coverage>(coverageQuery.queryKey);
    const reprobe = tab === 'telemetry' && isAdmin && (!cachedCaps || Boolean(cachedCaps.error));
    const probeTask = reprobe
      ? refreshCapabilities()
          .then(async caps => {
            await client.cancelQueries({ queryKey: coverageQuery.queryKey });
            client.setQueryData(coverageQuery.queryKey, caps);
            await client.invalidateQueries({ queryKey: ['telemetry', 'metrics', 'panels'] });
          })
          .catch(() => undefined)
      : Promise.resolve();
    await Promise.all([
      probeTask,
      client.refetchQueries({
        type: 'active',
        predicate: ({ queryKey: k }) =>
          k[0] === 'devices' ||
          k[0] === 'assets' ||
          k[0] === 'restarts' ||
          k[0] === 'host-security' ||
          ((tab === 'overview' || tab === 'telemetry') && k[0] === 'telemetry' && !(reprobe && k[1] === 'capabilities') &&
            // A moving window gets fresh query keys. Do not also fetch the old window.
            (!moving || !(k[1] === 'logs' || (k[1] === 'metrics' && k[2] === 'range')))),
      }),
    ]);
    spinTimer.current = window.setTimeout(() => setRefreshing(false), 500);
  };

  return (
    <Page>
      <AssetHeader
        crumbs={[{ label: t('title'), to: '/devices' }, { label: t('tabs.hosts'), to: `/devices?id=${device.id}` }]}
        name={device.name}
        now={now}
        badges={<><span className="text-sm font-normal tabular-nums text-muted">#{device.id}</span><DeviceStatus device={device} /><AskAssistant subject={subject} /></>}
        metadata={<p className="text-[13px] leading-5 text-muted [overflow-wrap:anywhere]">{[device.primary_ip, summary].filter(Boolean).join(' · ')}</p>}
        actions={<>
          <IconButton size="md" label={t('host.refresh')} disabled={refreshing} onClick={() => void handleRefresh()} className="border border-line bg-panel">
            <RotateCw size={15} aria-hidden className={cx(refreshing && 'animate-spin text-accent-fg')} />
          </IconButton>
          <div className="flex flex-wrap items-center gap-2">
            <SilenceButton seed={{ labels: { host: device.name }, picked: ['host'] }} subject={device.name} />
            {canOperate && <RequestTerminal device={device} />}
          </div>
        </>}
      />

      {stale && <StaleStrip onRetry={onRetryDevices} />}
      {device.machine_conflict && <MachineConflictReview device={device} isAdmin={isAdmin} />}

      <Tabs value={tab} onValueChange={setTab} className="@container/host min-w-0" activationMode="manual">
        <TabsList aria-label={t('detail.label', { name: device.name })} className="sticky top-0 z-20 -mx-[var(--page-gutter)] bg-bg/95 px-[var(--page-gutter)] backdrop-blur-sm max-sm:gap-4">
          <TabsTrigger value="overview">{t('host.overview')}</TabsTrigger>
          <TabsTrigger value="telemetry">{t('host.telemetry')}</TabsTrigger>
          <TabsTrigger value="activity">{t('host.activity')}</TabsTrigger>
          <TabsTrigger value="info">{t('detail.host')}</TabsTrigger>
        </TabsList>
        <TabsContent value="overview" className={columns}>
          <div className="flex min-w-0 flex-col gap-4">
            <ResourceSnapshot device={device} now={now} range={range} picker={picker} />
            <HostWorkloads deviceId={device.id} offline={device.status === 'offline'} />
          </div>
          <div className="flex min-w-0 flex-col gap-4">
            <RelatedIncidents path={`hosts/${device.id}`} scope="host" />
            <RestartsPanel scope={{ deviceIds: [device.id] }} />
          </div>
          {hasContainers && (
            <div className="col-span-full min-w-0">
              <ContainersPanel deviceId={device.id} timezone={timezone} variant="panel" offline={device.status === 'offline'} />
            </div>
          )}
        </TabsContent>
        <TabsContent value="telemetry" className="space-y-4">
          <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2">
            {picker}
            <span className="text-xs tabular-nums text-muted">
              {!fixed && `${formatTime(range.start * 1000, timezone, 'date')} – ${formatTime(range.end * 1000, timezone, 'date')} `}
              {timezone}
            </span>
          </div>
          <DeviceMetrics device={device} range={range} />
          <HostLogs host={host} range={range} />
        </TabsContent>
        <TabsContent value="activity"><HostActivity device={device} /></TabsContent>
        <TabsContent value="info" className="grid gap-4 @[840px]:grid-cols-2">
          <section aria-label={t('detail.host')} className={card}>
            <HostFactsSection device={device} timezone={timezone} />
            <InterfacesSection device={device} scrollWithinCard />
            <DisksSection device={device} scrollWithinCard />
            {!hasContainers && (containers.data || containers.isError) && (
              <ContainersPanel deviceId={device.id} timezone={timezone} offline={device.status === 'offline'} hideChart />
            )}
          </section>
          <section aria-label={t('grants.title')} className={cx(card, '[&>div:first-child]:grow [&>div:first-child>dl]:grow [&>div:first-child>dl]:content-between')}>
            <EdgeGrantsSection device={device} now={now} timezone={timezone} isAdmin={isAdmin} recommendedEdge={recommended_edge ?? ''} />
            {isAdmin && <RemoveDevice device={device} onRemoved={() => navigate('/devices', { replace: true })} />}
          </section>
        </TabsContent>
      </Tabs>
    </Page>
  );
}
