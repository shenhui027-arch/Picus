import { RotateCw } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate, useParams } from 'react-router';
import { usePageSubject } from '../../lib/assistantDock';
import { useMe, useSystemInfo } from '../../lib/session';
import { AskAssistant, Button, EmptyState, IconButton, Page } from '../../ui';
import { useCanOperate } from '../actions/parts';
import { ChangesPanel } from '../home/ChangesPanel';
import { rangeToIso, TimeRangePicker, useTimeRange } from '../telemetry/common';
import { RequestTerminal } from '../terminal/RequestDialog';
import { useDevices, useHostChanges, type Device } from './api';
import { Crumbs } from './blocks';
import { ContainersPanel } from './ContainersPanel';
import { HostLogs } from './HostLogs';
import { DeviceMetrics } from './HostMetrics';
import { DisksSection, EdgeGrantsSection, HostFactsSection, hostNameOf, hostSummary, InterfacesSection, RemoveDevice, UsageSection } from './HostSections';
import { HostWorkloads } from './HostWorkloads';
import { RestartsPanel } from '../restarts/RestartsPanel';
import { RelatedIncidents } from './RelatedIncidents';
import { DeviceStatus } from './status';

const card = 'rounded-[10px] border border-line bg-panel';

/** `/devices/hosts/:id`: one machine in depth. Every block reads on its own and fails on its own. */
export function HostPage() {
  const { t } = useTranslation('devices');
  const id = Number(useParams().id);
  const devices = useDevices();
  const device = devices.data?.items.find(item => item.id === id);

  if (device && devices.data) return <Host key={device.id} device={device} now={devices.data.now} />;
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
        <EmptyState tone="bad" title={t('list.loadFailed', { reason: devices.error.message })} action={<Button onClick={() => void devices.refetch()}>{t('list.retry')}</Button>} />
      ) : (
        <EmptyState title={t('host.notFound')} action={<Link to="/devices" className="text-[13px] font-semibold text-accent-fg hover:text-accent-text">{t('host.backToList')}</Link>} />
      )}
    </Page>
  );
}

function Host({ device, now }: { device: Device; now: string }) {
  const { t } = useTranslation('devices');
  const navigate = useNavigate();
  const isAdmin = useMe().data?.role === 'admin';
  const canOperate = useCanOperate();
  const timezone = useSystemInfo().data?.site.timezone;
  const { range, seconds, setSeconds, refresh } = useTimeRange();
  const changes = useHostChanges(device.id);
  const host = hostNameOf(device);
  const iso = useMemo(() => rangeToIso(range), [range]);
  const subject = { kind: 'device' as const, id: String(device.id), name: device.name, range: iso };
  usePageSubject(subject);
  const here = `/devices/hosts/${device.id}`;
  const summary = hostSummary(device, t);

  return (
    <Page>
      <div className="flex flex-col gap-2.5">
        <Crumbs items={[{ label: t('title'), to: '/devices' }, { label: t('tabs.hosts'), to: `/devices?id=${device.id}` }, { label: device.name }]} />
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
            <IconButton label={t('host.refresh')} onClick={refresh}><RotateCw size={15} aria-hidden /></IconButton>
            {canOperate && <RequestTerminal device={device} />}
          </div>
        </header>
      </div>

      <div className="page-enter grid items-start gap-4 min-[1180px]:grid-cols-[minmax(0,1fr)_380px]">
        <div className="flex min-w-0 flex-col gap-4">
          <DeviceMetrics deviceId={device.id} range={range} />
          <HostLogs host={host} range={range} seconds={seconds} />
          <HostWorkloads deviceId={device.id} />
          <div className={`${card} px-4 py-3.5`}>
            <ContainersPanel deviceId={device.id} timezone={timezone} />
          </div>
        </div>
        <div className="flex min-w-0 flex-col gap-4">
          <RelatedIncidents path={`hosts/${device.id}`} scope="host" />
          <RestartsPanel scope={{ deviceIds: [device.id] }} />
          <ChangesPanel query={changes} hint={t('changes.hint')} here={here} />
          <section aria-label={t('detail.host')} className={`${card} flex flex-col gap-3.5 p-4`}>
            <UsageSection device={device} now={now} timezone={timezone} />
            <HostFactsSection device={device} timezone={timezone} />
            <EdgeGrantsSection device={device} />
            <InterfacesSection device={device} />
            <DisksSection device={device} />
            {isAdmin && <RemoveDevice device={device} onRemoved={() => navigate('/devices', { replace: true })} />}
          </section>
        </div>
      </div>
    </Page>
  );
}
