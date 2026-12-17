import { X } from 'lucide-react';
import type { Ref } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useLocation } from 'react-router';
import { usePageSubject } from '../../lib/assistantDock';
import { useCanOperate } from '../../lib/session';
import { AskAssistant, IconButton } from '../../ui';
import { RequestTerminal } from '../terminal/RequestDialog';
import type { Device } from './api';
import { ContainersPanel } from './ContainersPanel';
import { MachineConflictReview } from './EdgeAgentsSection';
import { DisksSection, EdgeGrantsSection, HostFactsSection, hostSummary, InterfacesSection, RemoveDevice, UsageSection } from './HostSections';
import { DeviceStatus } from './status';

/** The panel beside the table: resources, host facts, network interfaces and disks of one device, and the way to its own page. */
export function DeviceDetail({
  ref,
  device,
  now,
  timezone,
  isAdmin,
  onClose,
  onRemoved,
}: {
  ref?: Ref<HTMLElement>;
  device: Device;
  now: string;
  timezone: string | undefined;
  isAdmin: boolean;
  onClose: () => void;
  onRemoved: () => void;
}) {
  const { t } = useTranslation('devices');
  const { pathname, search } = useLocation();
  const canOperate = useCanOperate();
  const subject = { kind: 'device' as const, id: String(device.id), name: device.name };
  usePageSubject(subject);
  return (
    // Only pin the preview when the list (520px), gap (16px) and card (340px) fit side by side.
    <aside
      ref={ref}
      id="host-preview"
      tabIndex={-1}
      aria-label={t('detail.label', { name: device.name })}
      className="ui-swap flex min-w-0 flex-1 basis-[340px] scroll-mt-4 flex-col gap-3.5 rounded-[10px] border border-line bg-panel p-4
        @[876px]:sticky @[876px]:top-0 @[876px]:max-h-[100cqh] @[876px]:overflow-y-auto @[876px]:overscroll-y-contain @[876px]:scroll-pt-36"
    >
      <div className="flex flex-col gap-2 @[876px]:sticky @[876px]:-top-4 @[876px]:z-10 @[876px]:-my-4 @[876px]:bg-panel @[876px]:py-4">
        <div className="flex items-start gap-1.5">
          <div className="min-w-0 flex-1 pr-1">
            <h2 className="break-all font-mono text-base font-semibold leading-6">{device.name}</h2>
          </div>
          <AskAssistant subject={subject} />
          <Link to={`/devices/hosts/${device.id}`} state={{ from: pathname + search, rowId: device.id }} className="motion-fast inline-flex min-h-7 shrink-0 items-center rounded-md px-1.5 text-[13px] font-semibold text-accent-fg transition-colors hover:text-accent-text">
            {t('detail.open')}
          </Link>
          <IconButton label={t('detail.close')} onClick={onClose}>
            <X size={15} aria-hidden />
          </IconButton>
        </div>
        <p className="text-[13px] leading-5 text-muted">{hostSummary(device, t)}</p>
        <div className="flex flex-wrap items-center gap-2">
          <DeviceStatus device={device} />
          {canOperate && <span className="ml-auto"><RequestTerminal device={device} /></span>}
        </div>
      </div>

      {device.machine_conflict && <MachineConflictReview device={device} isAdmin={isAdmin} />}
      <UsageSection device={device} timezone={timezone} />
      <HostFactsSection device={device} timezone={timezone} />
      <EdgeGrantsSection device={device} now={now} timezone={timezone} isAdmin={isAdmin} />
      <InterfacesSection device={device} />
      <ContainersPanel deviceId={device.id} timezone={timezone} offline={device.status === 'offline'} />
      <DisksSection device={device} />
      {isAdmin && <RemoveDevice device={device} onRemoved={onRemoved} />}
    </aside>
  );
}
