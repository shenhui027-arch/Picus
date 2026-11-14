import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { usePageSubject } from '../../lib/assistantDock';
import { formatAgo } from '../../lib/format';
import { AskAssistant, Button, Dialog, DialogClose, DialogContent, DialogFooter, DialogTrigger, toast } from '../../ui';
import { useCanOperate } from '../actions/parts';
import { DeviceTerminalScope } from '../terminal/parts';
import { RequestTerminal } from '../terminal/RequestDialog';
import { useRemoveDevice, type Device } from './api';
import { ContainersPanel } from './ContainersPanel';
import { formatAt, formatBytes } from './format';
import { currentMetrics, DeviceStatus } from './status';

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-1.5 border-t border-panel-2 pt-3">
      <h3 className="text-[13px] font-semibold leading-5 text-muted">{title}</h3>
      {children}
    </div>
  );
}

/** One resource bar; a null percentage means the Edge could not read it, so there is no bar. */
function UsageRow({ label, percent }: { label: string; percent: number | null }) {
  const { t } = useTranslation('devices');
  if (percent === null) {
    return (
      <div className="flex items-center gap-3 text-[13px]">
        <span className="w-24 shrink-0 text-muted">{label}</span>
        <span className="text-dim">{t('values.noData')}</span>
      </div>
    );
  }
  const value = Math.max(0, Math.min(100, percent));
  const hot = percent >= 90;
  return (
    <div className="flex items-center gap-3 text-[13px]">
      <span className="w-24 shrink-0 text-muted">{label}</span>
      <div className="h-1.5 min-w-0 flex-1 overflow-hidden rounded-full bg-panel-2" role="img" aria-label={t('detail.usageLabel', { label, percent: Math.round(percent) })}>
        <div className={`h-full rounded-full ${hot ? 'bg-warn' : 'bg-accent'}`} style={{ width: `${value}%` }} />
      </div>
      <span className={`w-10 shrink-0 text-right tabular-nums ${hot ? 'font-semibold text-warn' : ''}`}>{Math.round(percent)}%</span>
    </div>
  );
}

function summary(device: Device, t: ReturnType<typeof useTranslation>['t']): string {
  const { facts } = device;
  const parts: string[] = [];
  if (facts.cpu_cores > 0) parts.push(t('summary.cores', { count: facts.cpu_cores }));
  if (facts.memory_bytes > 0) parts.push(t('summary.memory', { size: formatBytes(facts.memory_bytes) }));
  if (facts.disks && facts.disks.length > 0) parts.push(t('summary.disks', { count: facts.disks.length }));
  if (device.edge_version) parts.push(t('summary.edge', { version: device.edge_version }));
  return parts.join(' · ');
}

/** Removal is irreversible for the Edge credential, so it goes through a confirmation that says so. */
function RemoveDevice({ device, onRemoved }: { device: Device; onRemoved: () => void }) {
  const { t } = useTranslation('devices');
  const [open, setOpen] = useState(false);
  const remove = useRemoveDevice();
  return (
    <Dialog open={open} onOpenChange={next => { if (!remove.isPending) { remove.reset(); setOpen(next); } }}>
      <DialogTrigger asChild>
        <Button variant="danger">{t('remove.action')}</Button>
      </DialogTrigger>
      <DialogContent size="sm" title={t('remove.title', { name: device.name })} description={t('remove.consequence')}>
        {remove.isError && <p role="alert" className="text-[13px] text-bad">{remove.error.message}</p>}
        <DialogFooter>
          <DialogClose asChild><Button disabled={remove.isPending}>{t('remove.cancel')}</Button></DialogClose>
          <Button
            variant="danger"
            disabled={remove.isPending}
            onClick={() => remove.mutate(device.id, { onSuccess: () => { toast({ title: t('remove.done', { name: device.name }), tone: 'ok' }); onRemoved(); } })}
          >
            {remove.isPending ? t('remove.pending') : t('remove.confirm')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** The panel beside the table: resources, host facts, network interfaces and disks of one device. */
export function DeviceDetail({ device, now, timezone, isAdmin, onRemoved }: { device: Device; now: string; timezone: string | undefined; isAdmin: boolean; onRemoved: () => void }) {
  const { t } = useTranslation('devices');
  const { facts } = device;
  const canOperate = useCanOperate();
  const subject = { kind: 'device' as const, id: String(device.id), name: device.name };
  usePageSubject(subject);
  const metrics = currentMetrics(device);
  const at = (iso: string) => formatAt(iso, timezone);
  const missing = t('values.missing');
  const platform = [facts.platform, facts.platform_version].filter(Boolean).join(' ');
  const interfaces = facts.interfaces ?? [];
  const disks = facts.disks ?? [];
  const info: [string, string][] = [
    [t('info.os'), platform || facts.os || missing],
    [t('info.kernel'), facts.kernel_version || missing],
    [t('info.arch'), facts.arch || missing],
    [t('info.cpuModel'), facts.cpu_model || missing],
    [t('info.memory'), facts.memory_bytes > 0 ? formatBytes(facts.memory_bytes) : missing],
    [t('info.bootTime'), facts.boot_time ? at(facts.boot_time) : missing],
    [t('info.enrolledAt'), at(device.enrolled_at)],
    [t('info.lastSeen'), device.last_seen_at ? at(device.last_seen_at) : t('values.never')],
  ];
  return (
    <aside aria-label={t('detail.label', { name: device.name })} className="ui-reveal flex flex-1 basis-[340px] flex-col gap-3.5 rounded-lg border border-line bg-panel p-4">
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1">
          <h2 className="break-all font-mono text-base font-semibold leading-6">{device.name}</h2>
          <span className="text-[13px] leading-5 text-muted">{summary(device, t)}</span>
        </div>
        <DeviceStatus device={device} />
        <AskAssistant subject={subject} />
      </div>

      {canOperate && <div><RequestTerminal device={device} /></div>}
      <DeviceTerminalScope terminal={facts.terminal} />

      <Section title={t('detail.usage')}>
        {metrics ? (
          <>
            <UsageRow label={t('columns.cpu')} percent={metrics.cpu_percent} />
            <UsageRow label={t('columns.memory')} percent={metrics.memory_percent} />
            <UsageRow label={metrics.disk_mountpoint ? t('detail.diskAt', { mountpoint: metrics.disk_mountpoint }) : t('columns.disk')} percent={metrics.disk_percent} />
            <span className="text-xs text-dim">{t('detail.collected', { ago: formatAgo(metrics.at, now) })}</span>
          </>
        ) : (
          <p className="text-[13px] leading-5 text-muted">
            {device.metrics ? t('detail.offlineLast', { time: at(device.metrics.at) }) : t('detail.offlineNever')}
          </p>
        )}
      </Section>

      <Section title={t('detail.host')}>
        <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-1 text-[13px] leading-5">
          {info.map(([label, value]) => (
            <div key={label} className="contents">
              <dt className="text-muted">{label}</dt>
              <dd className={`break-words ${value === missing ? 'text-dim' : ''}`}>{value}</dd>
            </div>
          ))}
        </dl>
      </Section>

      <Section title={t('detail.interfaces')}>
        {interfaces.length === 0 ? <p className="text-[13px] text-dim">{missing}</p> : (
          <ul className="flex flex-col gap-2 text-[13px] leading-5">
            {interfaces.map(item => (
              <li key={item.name} className="flex flex-col gap-0.5">
                <div className="flex items-center gap-2">
                  <span className="font-mono text-xs font-medium">{item.name}</span>
                  <span className={`text-xs ${item.up ? 'text-ok' : 'text-dim'}`}>{item.up ? t('detail.up') : t('detail.down')}</span>
                  {item.mac && <span className="ml-auto font-mono text-xs text-dim">{item.mac}</span>}
                </div>
                {(item.addrs ?? []).map(addr => <span key={addr} className="break-all font-mono text-xs text-muted">{addr}</span>)}
              </li>
            ))}
          </ul>
        )}
      </Section>

      <ContainersPanel deviceId={device.id} timezone={timezone} />

      <Section title={t('detail.disks')}>
        {disks.length === 0 ? <p className="text-[13px] text-dim">{missing}</p> : (
          <table aria-label={t('detail.disks')} className="w-full text-left text-[13px] leading-5">
            <thead className="text-xs text-dim">
              <tr><th scope="col" className="pb-1 pr-2 font-medium">{t('diskColumns.mountpoint')}</th><th scope="col" className="pb-1 pr-2 font-medium">{t('diskColumns.device')}</th><th scope="col" className="pb-1 pr-2 font-medium">{t('diskColumns.fstype')}</th><th scope="col" className="pb-1 text-right font-medium">{t('diskColumns.total')}</th></tr>
            </thead>
            <tbody>
              {disks.map(disk => (
                <tr key={`${disk.mountpoint}:${disk.device}`} className="border-t border-panel-2">
                  <td className="py-1 pr-2 font-mono text-xs">{disk.mountpoint}</td>
                  <td className="break-all py-1 pr-2 font-mono text-xs text-muted">{disk.device}</td>
                  <td className="py-1 pr-2 text-muted">{disk.fstype}</td>
                  <td className="py-1 text-right tabular-nums">{formatBytes(disk.total_bytes)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </Section>

      {isAdmin && (
        <div className="border-t border-panel-2 pt-3">
          <RemoveDevice key={device.id} device={device} onRemoved={onRemoved} />
        </div>
      )}
    </aside>
  );
}
