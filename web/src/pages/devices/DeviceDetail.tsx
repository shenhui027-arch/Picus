import { X } from 'lucide-react';
import { useMemo, type Ref } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useLocation } from 'react-router';
import { usePageSubject } from '../../lib/assistantDock';
import { useCanOperate } from '../../lib/session';
import { AskAssistant, buttonClass, IconButton } from '../../ui';
import { cx } from '../../ui/cx';
import { RequestTerminal } from '../terminal/RequestDialog';
import type { Device } from './api';
import { ContainersPanel } from './ContainersPanel';
import { MachineConflictReview } from './EdgeAgentsSection';
import { HostHistory } from './HostMetrics';
import { DisksSection, EdgeGrantsSection, HostFactsSection, hostSummary, InterfacesSection, RemoveDevice, UsageSection } from './HostSections';
import { DeviceStatus } from './status';

/** The panel beside the table: resources, host facts, network interfaces and disks of one device, and the way to its own page. */
export function DeviceDetail({
  ref,
  device,
  now,
  timezone,
  isAdmin,
  layout = 'side',
  onClose,
  onRemoved,
}: {
  ref?: Ref<HTMLElement>;
  device: Device;
  now: string;
  timezone: string | undefined;
  isAdmin: boolean;
  layout?: 'side' | 'wide';
  onClose: () => void;
  onRemoved: () => void;
}) {
  const { t } = useTranslation('devices');
  const { pathname, search } = useLocation();
  const canOperate = useCanOperate();
  const subject = { kind: 'device' as const, id: String(device.id), name: device.name };
  usePageSubject(subject);
  const historyRange = useMemo(() => {
    const parsed = Date.parse(now);
    const end = Math.floor((Number.isFinite(parsed) ? parsed : Date.now()) / 1000);
    return { start: end - 3600, end };
  }, [now]);
  const sideMode = layout === 'side';
  const usageHistory = (
    <div className="flex flex-col gap-2 border-t border-panel-2 pt-3">
      <h3 className="text-[13px] font-semibold leading-5 text-muted">{t('history.title')}</h3>
      <HostHistory device={device} range={historyRange} compact />
    </div>
  );
  return (
    <aside
      ref={ref}
      id="host-preview"
      tabIndex={-1}
      aria-label={t('detail.label', { name: device.name })}
      className={cx(
        'ui-swap @container flex min-w-0 scroll-mt-4 flex-col gap-3.5 rounded-[var(--radius-panel)] border border-line bg-panel p-4',
        sideMode
          ? 'flex-1 basis-[420px] xl:basis-[480px] @[960px]:sticky @[960px]:top-0 @[960px]:max-h-[100cqh] @[960px]:overflow-y-auto @[960px]:overscroll-y-contain @[960px]:scroll-pt-36'
          : 'w-full',
      )}
    >
      <div className={cx('flex flex-col gap-2', sideMode && '@[960px]:sticky @[960px]:-top-4 @[960px]:z-10 @[960px]:-my-4 @[960px]:bg-panel @[960px]:py-4')}>
        <div className="flex flex-wrap items-center gap-2">
          <div className="min-w-0 flex-1 pr-1">
            <h2 className="break-all font-mono text-base font-semibold leading-6">{device.name}</h2>
          </div>
          <div className="flex shrink-0 items-center gap-2">
            <AskAssistant variant="button" subject={subject} />
            <span aria-hidden className="h-4 w-px bg-line" />
            <Link
              to={`/devices/hosts/${device.id}`}
              state={{ from: pathname + search, rowId: device.id }}
              className={cx(buttonClass({ size: 'sm' }), 'text-accent-fg')}
            >
              {t('detail.open')}
            </Link>
            <IconButton label={t('detail.close')} onClick={onClose}>
              <X size={15} aria-hidden />
            </IconButton>
          </div>
        </div>
        <p className="text-[13px] leading-5 text-muted">{hostSummary(device, t)}</p>
        <div className="flex flex-wrap items-center gap-2">
          <DeviceStatus device={device} />
          {canOperate && <span className="ml-auto"><RequestTerminal device={device} /></span>}
        </div>
      </div>

      {device.machine_conflict && <MachineConflictReview device={device} isAdmin={isAdmin} />}
      {sideMode ? (
        <div className="flex flex-col gap-3.5">
          <UsageSection device={device} timezone={timezone} />
          {usageHistory}
          <HostFactsSection device={device} timezone={timezone} />
          <EdgeGrantsSection device={device} now={now} timezone={timezone} isAdmin={isAdmin} />
          <InterfacesSection device={device} />
          <DisksSection device={device} />
          <ContainersPanel deviceId={device.id} timezone={timezone} offline={device.status === 'offline'} />
        </div>
      ) : (
        <>
          <div className="grid grid-cols-1 items-start gap-x-6 gap-y-3.5 @[720px]:grid-cols-2">
            <div className="flex min-w-0 flex-col gap-3.5">
              <UsageSection device={device} timezone={timezone} />
              {usageHistory}
              <HostFactsSection device={device} timezone={timezone} />
              <DisksSection device={device} />
            </div>
            <div className="flex min-w-0 flex-col gap-3.5 border-t border-panel-2 pt-3 @[720px]:border-l @[720px]:border-t-0 @[720px]:pl-6 @[720px]:pt-0">
              <EdgeGrantsSection device={device} now={now} timezone={timezone} isAdmin={isAdmin} />
              <InterfacesSection device={device} />
            </div>
          </div>
          <div className="border-t border-panel-2 pt-3">
            <ContainersPanel deviceId={device.id} timezone={timezone} offline={device.status === 'offline'} previewLimit={6} />
          </div>
        </>
      )}
      {isAdmin && <RemoveDevice device={device} onRemoved={onRemoved} />}
    </aside>
  );
}
