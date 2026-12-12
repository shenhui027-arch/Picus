import { usePrefetchQuery, useQueryClient } from '@tanstack/react-query';
import { RotateCw, Server } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate, useParams } from 'react-router';
import { api } from '../../lib/api';
import { usePageSubject } from '../../lib/assistantDock';
import { useCanOperate, useIsAdmin, useTimezone } from '../../lib/session';
import { AskAssistant, Button, buttonClass, EmptyState, IconButton, Page, Panel, StaleStrip } from '../../ui';
import { cx } from '../../ui/cx';
import { ChangesPanel } from '../home/ChangesPanel';
import { SilenceButton } from '../silences/SilenceButton';
import { rangeToIso, TimeRangePicker, useTimeRange } from '../telemetry/common';
import { coverageQuery, type Coverage } from '../telemetry/metricsApi';
import { RequestTerminal } from '../terminal/RequestDialog';
import { useDevices, useHostChanges, type Device } from './api';
import { Crumbs, SnapshotTime } from './blocks';
import { ContainersPanel } from './ContainersPanel';
import { MachineConflictReview } from './EdgeAgentsSection';
import { HostLogs } from './HostLogs';
import { DeviceMetrics } from './HostMetrics';
import { DisksSection, EdgeGrantsSection, HostFactsSection, hostNameOf, hostSummary, InterfacesSection, RemoveDevice, UsageSection } from './HostSections';
import { HostWorkloads } from './HostWorkloads';
import { RestartsPanel } from '../restarts/RestartsPanel';
import { HostSecurityPanel } from '../security/HostSecurityPanel';
import { RelatedIncidents } from './RelatedIncidents';
import { DeviceStatus } from './status';

const card = 'rounded-[10px] border border-line bg-panel';

/** `/devices/hosts/:id`: one machine in depth. Every block reads on its own and fails on its own. */
export function HostPage() {
  const { t } = useTranslation('devices');
  const id = Number(useParams().id);
  const devices = useDevices();
  // Coverage is site-wide. Start it alongside the device list instead of waiting for the host.
  usePrefetchQuery(coverageQuery);
  const device = devices.data?.items.find(item => item.id === id);

  if (device && devices.data) return <Host key={device.id} device={device} now={devices.data.now} stale={devices.isError} onRetryDevices={() => void devices.refetch()} />;
  return (
    <Page>
      <Crumbs items={[{ label: t('title'), to: '/devices' }, { label: t('tabs.hosts'), to: '/devices' }]} />
      {devices.isPending ? (
        <div role="status" aria-label={t('common:loading')} className="flex flex-col gap-4">
          <span aria-hidden className="ui-skeleton h-7 w-64 rounded-md" />
          <div className="grid gap-4 min-[1180px]:grid-cols-[minmax(0,1fr)_380px]">
            <span aria-hidden className="ui-skeleton h-[420px] rounded-[10px]" />
            <span aria-hidden className="ui-skeleton h-[420px] rounded-[10px]" />
          </div>
        </div>
      ) : devices.isError && !devices.data ? (
        <Panel>
          <EmptyState tone="bad" title={t('list.loadFailed', { reason: devices.error.message })} action={<Button size="sm" onClick={() => void devices.refetch()}>{t('list.retry')}</Button>} />
        </Panel>
      ) : (
        <Panel>
          <EmptyState icon={<Server size={18} strokeWidth={1.8} />} title={t('host.notFound')} action={<Link to="/devices" className={buttonClass()}>{t('host.backToList')}</Link>} />
        </Panel>
      )}
    </Page>
  );
}

function Host({ device, now, stale, onRetryDevices }: { device: Device; now: string; stale: boolean; onRetryDevices: () => void }) {
  const { t } = useTranslation('devices');
  const navigate = useNavigate();
  const client = useQueryClient();
  const isAdmin = useIsAdmin();
  const canOperate = useCanOperate();
  const timezone = useTimezone();
  const { range, seconds, setSeconds, refresh } = useTimeRange();
  const [refreshing, setRefreshing] = useState(false);
  const spinTimer = useRef<number>(undefined);
  useEffect(() => () => window.clearTimeout(spinTimer.current), []);

  const changes = useHostChanges(device.id);
  const host = hostNameOf(device);
  const iso = useMemo(() => rangeToIso(range), [range]);
  const subject = { kind: 'device' as const, id: String(device.id), name: device.name, range: iso };
  usePageSubject(subject);
  const here = `/devices/hosts/${device.id}`;
  const summary = hostSummary(device, t);

  const handleRefresh = async () => {
    setRefreshing(true);
    window.clearTimeout(spinTimer.current);
    refresh();
    const cachedCaps = client.getQueryData<Coverage>(coverageQuery.queryKey);
    const reprobe = isAdmin && (!cachedCaps || Boolean(cachedCaps.error));
    const probeTask = reprobe
      ? api<Coverage>('/telemetry/capabilities/refresh', { method: 'POST' })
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
          (k[0] === 'telemetry' && !(reprobe && k[1] === 'capabilities')),
      }),
    ]);
    spinTimer.current = window.setTimeout(() => setRefreshing(false), 500);
  };

  return (
    <Page>
      <div className="flex flex-col gap-2.5">
        <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
          <Crumbs items={[{ label: t('title'), to: '/devices' }, { label: t('tabs.hosts'), to: `/devices?id=${device.id}` }, { label: device.name }]} />
          <SnapshotTime now={now} />
        </div>
        <header className="flex flex-wrap items-start gap-x-3 gap-y-2.5">
          <div className="flex min-w-0 flex-[1_1_320px] flex-col gap-1">
            <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
              <h1 className="min-w-0 break-all font-mono text-xl font-semibold leading-7">{device.name}</h1>
              <DeviceStatus device={device} />
              <AskAssistant subject={subject} />
            </div>
            {(summary || device.primary_ip) && (
              <p className="text-[13px] leading-5 text-muted">{[device.primary_ip, summary].filter(Boolean).join(' · ')}</p>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <TimeRangePicker seconds={seconds} onChange={setSeconds} />
            <IconButton size="md" label={t('host.refresh')} onClick={() => void handleRefresh()} className="border border-line bg-panel">
              <RotateCw size={15} aria-hidden className={cx(refreshing && 'animate-spin text-accent-fg')} />
            </IconButton>
            <SilenceButton seed={{ labels: { host: device.name }, picked: ['host'] }} subject={device.name} />
            {canOperate && <RequestTerminal device={device} />}
          </div>
        </header>
      </div>

      {stale && <StaleStrip onRetry={onRetryDevices} />}
      {device.machine_conflict && <MachineConflictReview device={device} isAdmin={isAdmin} />}

      <div className="page-enter grid items-start gap-4 min-[1180px]:grid-cols-[minmax(0,1fr)_380px]">
        <div className="flex min-w-0 flex-col gap-4">
          <DeviceMetrics deviceId={device.id} range={range} />
          <HostLogs host={host} range={range} seconds={seconds} />
          <HostWorkloads deviceId={device.id} />
          <ContainersPanel deviceId={device.id} timezone={timezone} variant="panel" />
        </div>
        <div className="flex min-w-0 flex-col gap-4">
          <RelatedIncidents path={`hosts/${device.id}`} scope="host" />
          <RestartsPanel scope={{ deviceIds: [device.id] }} />
          <HostSecurityPanel deviceId={device.id} online={device.status === 'online'} />
          <ChangesPanel query={changes} hint={t('changes.hint')} here={here} />
          <section aria-label={t('detail.host')} className={`${card} flex flex-col gap-3.5 p-4`}>
            <UsageSection device={device} timezone={timezone} />
            <HostFactsSection device={device} timezone={timezone} />
            <EdgeGrantsSection device={device} now={now} timezone={timezone} isAdmin={isAdmin} />
            <InterfacesSection device={device} />
            <DisksSection device={device} />
            {isAdmin && <RemoveDevice device={device} onRemoved={() => navigate('/devices', { replace: true })} />}
          </section>
        </div>
      </div>
    </Page>
  );
}
