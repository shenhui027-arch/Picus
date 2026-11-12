import { useState, type ReactNode } from 'react';
import { Button } from '../../ui';
import { useRemoveDevice, type Device } from './api';
import { formatAge, formatBytes, formatTime } from './format';
import { currentMetrics, DeviceStatus } from './status';

const MISSING = '未上报';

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
  if (percent === null) {
    return (
      <div className="flex items-center gap-3 text-[13px]">
        <span className="w-24 shrink-0 text-muted">{label}</span>
        <span className="text-dim">无数据，Edge 没有读到这一项</span>
      </div>
    );
  }
  const value = Math.max(0, Math.min(100, percent));
  const hot = percent >= 90;
  return (
    <div className="flex items-center gap-3 text-[13px]">
      <span className="w-24 shrink-0 text-muted">{label}</span>
      <div className="h-1.5 min-w-0 flex-1 overflow-hidden rounded-full bg-panel-2" role="img" aria-label={`${label} ${Math.round(percent)}%`}>
        <div className={`h-full rounded-full ${hot ? 'bg-warn' : 'bg-accent'}`} style={{ width: `${value}%` }} />
      </div>
      <span className={`w-10 shrink-0 text-right tabular-nums ${hot ? 'font-semibold text-warn' : ''}`}>{Math.round(percent)}%</span>
    </div>
  );
}

function summary(device: Device): string {
  const { facts } = device;
  const parts: string[] = [];
  if (facts.cpu_cores > 0) parts.push(`${facts.cpu_cores} 核`);
  if (facts.memory_bytes > 0) parts.push(`${formatBytes(facts.memory_bytes)} 内存`);
  if (facts.disks && facts.disks.length > 0) parts.push(`${facts.disks.length} 块磁盘`);
  if (device.edge_version) parts.push(`Edge ${device.edge_version}`);
  return parts.join(' · ');
}

/** Two-step removal: the button turns into a confirmation in place. */
function RemoveDevice({ device, onRemoved }: { device: Device; onRemoved: () => void }) {
  const [confirming, setConfirming] = useState(false);
  const remove = useRemoveDevice();
  if (!confirming) {
    return <Button variant="danger" onClick={() => setConfirming(true)}>移除设备</Button>;
  }
  return (
    <div className="flex flex-col gap-2 rounded-lg border border-line bg-panel-2 p-3">
      <p className="text-[13px] leading-5">移除后这台机器的 Edge 凭据立即作废，要重新接入才会再出现。</p>
      {remove.isError && <p role="alert" className="text-[13px] text-bad">{remove.error.message}</p>}
      <div className="flex gap-2">
        <Button variant="danger" disabled={remove.isPending} onClick={() => remove.mutate(device.id, { onSuccess: onRemoved })}>{remove.isPending ? '正在移除' : '确认移除'}</Button>
        <Button disabled={remove.isPending} onClick={() => { remove.reset(); setConfirming(false); }}>取消</Button>
      </div>
    </div>
  );
}

/** The panel beside the table: resources, host facts, network interfaces and disks of one device. */
export function DeviceDetail({ device, now, timezone, isAdmin, onRemoved }: { device: Device; now: string; timezone: string | undefined; isAdmin: boolean; onRemoved: () => void }) {
  const { facts } = device;
  const metrics = currentMetrics(device);
  const at = (iso: string) => formatTime(iso, timezone);
  const platform = [facts.platform, facts.platform_version].filter(Boolean).join(' ');
  const interfaces = facts.interfaces ?? [];
  const disks = facts.disks ?? [];
  const info: [string, string][] = [
    ['操作系统', platform || facts.os || MISSING],
    ['内核', facts.kernel_version || MISSING],
    ['架构', facts.arch || MISSING],
    ['CPU 型号', facts.cpu_model || MISSING],
    ['内存', facts.memory_bytes > 0 ? formatBytes(facts.memory_bytes) : MISSING],
    ['启动时间', facts.boot_time ? at(facts.boot_time) : MISSING],
    ['接入时间', at(device.enrolled_at)],
    ['最后上报', device.last_seen_at ? at(device.last_seen_at) : '从未上报'],
  ];
  return (
    <aside aria-label={`${device.name} 详情`} className="flex flex-1 basis-[340px] flex-col gap-3.5 rounded-lg border border-line bg-panel p-4">
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1">
          <h2 className="break-all font-mono text-base font-semibold leading-6">{device.name}</h2>
          <span className="text-[13px] leading-5 text-muted">{summary(device)}</span>
        </div>
        <DeviceStatus device={device} />
      </div>

      <Section title="资源使用">
        {metrics ? (
          <>
            <UsageRow label="CPU" percent={metrics.cpu_percent} />
            <UsageRow label="内存" percent={metrics.memory_percent} />
            <UsageRow label={metrics.disk_mountpoint ? `磁盘 ${metrics.disk_mountpoint}` : '磁盘'} percent={metrics.disk_percent} />
            <span className="text-xs text-dim">采集于 {formatAge(metrics.at, now)}</span>
          </>
        ) : (
          <p className="text-[13px] leading-5 text-muted">
            Edge 离线，没有当前数据。{device.metrics ? `最后一次采集在 ${at(device.metrics.at)}。` : '还没有采集过数据。'}
          </p>
        )}
      </Section>

      <Section title="主机信息">
        <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-1 text-[13px] leading-5">
          {info.map(([label, value]) => (
            <div key={label} className="contents">
              <dt className="text-muted">{label}</dt>
              <dd className={`break-words ${value === MISSING ? 'text-dim' : ''}`}>{value}</dd>
            </div>
          ))}
        </dl>
      </Section>

      <Section title="网卡与 IP">
        {interfaces.length === 0 ? <p className="text-[13px] text-dim">{MISSING}</p> : (
          <ul className="flex flex-col gap-2 text-[13px] leading-5">
            {interfaces.map(item => (
              <li key={item.name} className="flex flex-col gap-0.5">
                <div className="flex items-center gap-2">
                  <span className="font-mono text-xs font-medium">{item.name}</span>
                  <span className={`text-xs ${item.up ? 'text-ok' : 'text-dim'}`}>{item.up ? 'up' : 'down'}</span>
                  {item.mac && <span className="ml-auto font-mono text-xs text-dim">{item.mac}</span>}
                </div>
                {(item.addrs ?? []).map(addr => <span key={addr} className="break-all font-mono text-xs text-muted">{addr}</span>)}
              </li>
            ))}
          </ul>
        )}
      </Section>

      <Section title="磁盘">
        {disks.length === 0 ? <p className="text-[13px] text-dim">{MISSING}</p> : (
          <table aria-label="磁盘" className="w-full text-left text-[13px] leading-5">
            <thead className="text-xs text-dim">
              <tr><th scope="col" className="pb-1 pr-2 font-medium">挂载点</th><th scope="col" className="pb-1 pr-2 font-medium">设备</th><th scope="col" className="pb-1 pr-2 font-medium">文件系统</th><th scope="col" className="pb-1 text-right font-medium">容量</th></tr>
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
