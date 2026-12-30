import { useQueryClient } from '@tanstack/react-query';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { DetailGrid, FactList } from '../../../packages/ui/src/detail.js';
import { ChevronDown, ChevronUp, Info } from 'lucide-react';
import { formatPercent } from '../../lib/format';
import { Badge, Button, Dialog, DialogClose, DialogContent, DialogFooter, DialogTrigger, toast, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { useRemoveDevice, type Device, type DeviceCapability } from './api';
import { ConnectionsCommands } from './ConnectionsCommands';
import { multiAgentSegments } from './edgeAgents';
import { EdgeAgentsList } from './EdgeAgentsSection';
import { coveredCaps, skillToolsBlocked } from './grantCaps';
import { RestartObservers } from '../restarts/Observers';
import { ScopeBadges } from '../terminal/parts';
import { formatAt, formatBytes } from './format';
import { currentMetrics } from './status';
import { newerRelease } from './release';

/**
 * The parts of one machine's record, shared by the panel beside the host list and the host's own page.
 * Sections are divided by a line, except the first one in its card.
 */

export function Section({ title, meta, children }: { title: string; meta?: ReactNode; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-1.5 border-t border-panel-2 pt-3 first:border-t-0 first:pt-0">
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-[13px] font-semibold leading-5 text-muted">{title}</h3>
        {meta}
      </div>
      {children}
    </div>
  );
}

/** The name the machine's metrics and logs carry in `host_name`: the hostname it reports, else its name here. */
export const hostNameOf = (device: Device) => device.facts.hostname || device.name;

/** Edge runtime and reported hardware facts. */
export function hostSummary(device: Device, t: ReturnType<typeof useTranslation>['t']): string {
  const { facts } = device;
  const segments = multiAgentSegments(device);
  const runtimePart =
    segments.length >= 2
      ? t('edgeAgents.oneDevice', {
          runtimes: segments.map(seg => t(`edgeAgents.runtime.${seg.runtime}`)).join(t('edgeAgents.join')),
        })
      : t(`edgeRuntime.${device.edge_runtime ?? 'unknown'}`);
  const parts = [runtimePart];
  if (facts.cpu_cores > 0) parts.push(t('summary.cores', { count: facts.cpu_cores }));
  if (facts.memory_bytes > 0) parts.push(t('summary.memory', { size: formatBytes(facts.memory_bytes) }));
  if (facts.disks && facts.disks.length > 0) parts.push(t('summary.disks', { count: facts.disks.length }));
  return parts.join(' · ');
}

/** One resource bar; a null percentage means the Edge could not read it, so there is no bar. */
function UsageRow({ label, percent }: { label: string; percent: number | null }) {
  const { t } = useTranslation('devices');
  const usage = formatPercent(percent, 'percent');
  const bad = percent !== null && percent >= 90;
  const warn = percent !== null && percent >= 80;
  return (
    <div className="grid min-w-0 grid-cols-[minmax(0,6rem)_1fr_auto] items-center gap-2 text-[13px] @[540px]:grid-cols-[minmax(0,1fr)_auto]">
      <span className="text-muted [overflow-wrap:anywhere]">{label}</span>
      {percent === null || !Number.isFinite(percent) ? (
        <span className="col-start-2 -col-end-1 text-right text-muted">{t('values.noData')}</span>
      ) : (
        <>
          <div className="h-1.5 min-w-0 overflow-hidden rounded-full bg-panel-2 @[540px]:col-span-full @[540px]:row-start-2" role="img" aria-label={t('detail.usageLabel', { label, percent: usage })}>
            <div className={`motion-slow h-full origin-left rounded-full transition-transform ${bad ? 'bg-bad' : warn ? 'bg-warn' : 'bg-ok'}`} style={{ transform: `scaleX(${Math.max(0, Math.min(100, percent)) / 100})` }} />
          </div>
          <span className={`min-w-10 text-right font-semibold tabular-nums @[540px]:col-start-2 @[540px]:row-start-1 @[540px]:text-base ${bad ? 'text-bad-text' : warn ? 'text-warn' : ''}`}>{usage}</span>
        </>
      )}
    </div>
  );
}

/** Retained snapshots keep their sample time but no longer contribute current readings. */
export function UsageReadings({ device }: { device: Device }) {
  const { t } = useTranslation('devices');
  const metrics = currentMetrics(device);
  if (!metrics) {
    return (
      <p className="text-[13px] leading-5 text-muted">
        {t(device.status === 'offline' && device.last_seen_at
          ? 'detail.offline'
          : device.metrics_status === 'stale' ? 'status.metricsStale' : 'detail.noMetrics')}
      </p>
    );
  }
  return (
    <div className="grid items-start gap-2 @[540px]:grid-cols-3 @[540px]:gap-6">
      <UsageRow label={t('columns.cpu')} percent={metrics.cpu_percent} />
      <UsageRow label={t('columns.memory')} percent={metrics.memory_percent} />
      <UsageRow label={metrics.disk_mountpoint ? t('detail.diskAt', { mountpoint: metrics.disk_mountpoint }) : t('columns.disk')} percent={metrics.disk_percent} />
    </div>
  );
}

export function UsageSection({ device, timezone }: { device: Device; timezone: string | undefined }) {
  const { t } = useTranslation('devices');
  return (
    <Section title={t('detail.usage')}>
      <div className="@container"><UsageReadings device={device} /></div>
      <FactList className="text-[13px] leading-5" facts={[
        { label: t('info.lastSeen'), value: device.last_seen_at ? formatAt(device.last_seen_at, timezone) : t('values.never') },
        { label: t('info.lastMetrics'), value: device.metrics ? formatAt(device.metrics.at, timezone) : t('values.noData') },
      ]} />
    </Section>
  );
}

export function HostFactsSection({ device, timezone }: { device: Device; timezone: string | undefined }) {
  const { t } = useTranslation('devices');
  const { facts } = device;
  const at = (iso: string) => formatAt(iso, timezone);
  const missing = t('values.missing');
  const platform = [facts.platform, facts.platform_version].filter(Boolean).join(' ');
  const hasBootTime = Boolean(facts.boot_time) && !facts.boot_time.startsWith('0001-') && Date.parse(facts.boot_time) > 0;
  return (
    <Section title={t('detail.host')}>
      <DetailGrid missing={missing} fields={[
        { label: t('info.os'), value: platform || facts.os || null },
        { label: t('info.arch'), value: facts.arch || null },
        { label: t('info.kernel'), value: facts.kernel_version || null },
        { label: t('info.memory'), value: facts.memory_bytes > 0 ? formatBytes(facts.memory_bytes) : null },
        { label: t('info.cpuModel'), value: facts.cpu_model || null, fullWidth: true },
        { label: t('info.bootTime'), value: hasBootTime ? at(facts.boot_time) : null },
        { label: t('info.enrolledAt'), value: at(device.enrolled_at) },
      ]} />
    </Section>
  );
}

type DeviceInterface = NonNullable<Device['facts']['interfaces']>[number];

const virtualInterfacePattern = /^(veth|docker\d*|br-|virbr|cni\d*|flannel|cali|tunl|vxlan|kube-|cilium|weave|podman|lo$|wg\d*|tailscale|zt)/i;

function ownsPrimaryIp(item: DeviceInterface, primaryIp: string): boolean {
  return Boolean(primaryIp) && (item.addrs ?? []).some(addr => addr.split('/')[0] === primaryIp);
}

function isVirtualInterface(item: DeviceInterface, primaryIp: string): boolean {
  return virtualInterfacePattern.test(item.name) && !ownsPrimaryIp(item, primaryIp);
}

function partitionInterfaces(interfaces: DeviceInterface[], primaryIp: string) {
  const indexed = interfaces.map((item, index) => ({ item, index }));
  const primary = indexed
    .filter(({ item }) => !isVirtualInterface(item, primaryIp))
    .sort((a, b) => {
      const aPrimary = Number(ownsPrimaryIp(a.item, primaryIp));
      const bPrimary = Number(ownsPrimaryIp(b.item, primaryIp));
      if (aPrimary !== bPrimary) return bPrimary - aPrimary;
      const aUp = Number(a.item.up);
      const bUp = Number(b.item.up);
      if (aUp !== bUp) return bUp - aUp;
      return a.index - b.index;
    })
    .map(({ item }) => item);
  const virtual = indexed
    .filter(({ item }) => isVirtualInterface(item, primaryIp))
    .sort((a, b) => {
      const aUp = Number(a.item.up);
      const bUp = Number(b.item.up);
      if (aUp !== bUp) return bUp - aUp;
      return a.index - b.index;
    })
    .map(({ item }) => item);
  const visible = primary.length > 0 ? primary.slice(0, 3) : virtual.slice(0, 2);
  const hidden = primary.length > 0 ? [...primary.slice(3), ...virtual] : virtual.slice(2);
  const allHiddenVirtual = hidden.length > 0 && hidden.every(item => isVirtualInterface(item, primaryIp));
  return { visible, hidden, allHiddenVirtual };
}

function InterfaceRow({ item, upLabel, downLabel }: { item: DeviceInterface; upLabel: string; downLabel: string }) {
  return (
    <li className="flex flex-col gap-0.5">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 [overflow-wrap:anywhere]">
        <span className="font-mono text-xs font-medium">{item.name}</span>
        <span className={`text-xs ${item.up ? 'text-ok' : 'text-dim'}`}>{item.up ? upLabel : downLabel}</span>
        {item.mac && <span className="ml-auto font-mono text-xs text-dim">{item.mac}</span>}
      </div>
      {(item.addrs ?? []).length > 0 && (
        <div className="flex flex-wrap gap-x-3 gap-y-0.5">
          {(item.addrs ?? []).map(addr => <span key={addr} className="break-all font-mono text-xs text-muted">{addr}</span>)}
        </div>
      )}
    </li>
  );
}

export function InterfacesSection({ device, scrollWithinCard = false }: { device: Device; scrollWithinCard?: boolean }) {
  const { t } = useTranslation('devices');
  const [expanded, setExpanded] = useState(false);
  const interfaces = device.facts.interfaces ?? [];
  const { visible, hidden, allHiddenVirtual } = partitionInterfaces(interfaces, device.primary_ip);
  const upLabel = t('detail.up');
  const downLabel = t('detail.down');
  return (
    <Section
      title={t('detail.interfaces')}
      meta={interfaces.length > 0 ? <span className="text-xs tabular-nums text-dim">{interfaces.length}</span> : undefined}
    >
      {interfaces.length === 0 ? <p className="text-[13px] text-dim">{t('values.missing')}</p> : (
        <>
          <ul className="flex flex-col gap-2 text-[13px] leading-5">
            {visible.map(item => <InterfaceRow key={item.name} item={item} upLabel={upLabel} downLabel={downLabel} />)}
          </ul>
          {hidden.length > 0 && (
            <>
              {expanded && (
                <ul className={cx('ui-reveal flex flex-col gap-2 border-t border-panel-2 pt-2 text-[13px] leading-5', !scrollWithinCard && hidden.length > 6 && 'max-h-60 overflow-y-auto pr-1')}>
                  {hidden.map(item => <InterfaceRow key={item.name} item={item} upLabel={upLabel} downLabel={downLabel} />)}
                </ul>
              )}
              <Button
                size="xs"
                variant="ghost"
                aria-expanded={expanded}
                onClick={() => setExpanded(v => !v)}
                className="-ml-2 mt-0.5 w-fit gap-1 text-muted hover:text-fg"
              >
                {expanded ? <ChevronUp size={13} aria-hidden /> : <ChevronDown size={13} aria-hidden />}
                {expanded
                  ? t('detail.hideExtraInterfaces')
                  : t(allHiddenVirtual ? 'detail.showVirtualInterfaces' : 'detail.showMoreInterfaces', { count: hidden.length })}
              </Button>
            </>
          )}
        </>
      )}
    </Section>
  );
}

const diskPreviewRows = 6;

export function DisksSection({ device, scrollWithinCard = false }: { device: Device; scrollWithinCard?: boolean }) {
  const { t } = useTranslation('devices');
  const [expanded, setExpanded] = useState(false);
  const disks = device.facts.disks ?? [];
  const hasMore = disks.length > diskPreviewRows;
  const shown = expanded || !hasMore ? disks : disks.slice(0, diskPreviewRows);
  return (
    <Section
      title={t('detail.disks')}
      meta={disks.length > 0 ? <span className="text-xs tabular-nums text-dim">{disks.length}</span> : undefined}
    >
      {disks.length === 0 ? <p className="text-[13px] text-dim">{t('values.missing')}</p> : (
        <>
          <div className={cx('overflow-x-auto', !scrollWithinCard && expanded && hasMore && 'max-h-64 overflow-y-auto pr-1')}>
            <table aria-label={t('detail.disks')} className="w-full text-left text-[13px] leading-5">
              <thead className="sticky top-0 bg-panel text-xs text-dim">
                <tr><th scope="col" className="pb-1 pr-2 font-medium">{t('diskColumns.mountpoint')}</th><th scope="col" className="pb-1 pr-2 font-medium">{t('diskColumns.device')}</th><th scope="col" className="pb-1 pr-2 font-medium">{t('diskColumns.fstype')}</th><th scope="col" className="pb-1 text-right font-medium">{t('diskColumns.total')}</th></tr>
              </thead>
              <tbody>
                {shown.map(disk => (
                  <tr key={`${disk.mountpoint}:${disk.device}`} className="border-t border-panel-2">
                    <td className="py-1 pr-2 font-mono text-xs">{disk.mountpoint}</td>
                    <td className="break-all py-1 pr-2 font-mono text-xs text-muted">{disk.device}</td>
                    <td className="py-1 pr-2 text-muted">{disk.fstype}</td>
                    <td className="py-1 text-right tabular-nums">{formatBytes(disk.total_bytes)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {hasMore && (
            <Button
              size="xs"
              variant="ghost"
              aria-expanded={expanded}
              onClick={() => setExpanded(v => !v)}
              className="-ml-2 mt-0.5 w-fit gap-1 text-muted hover:text-fg"
            >
              {expanded ? <ChevronUp size={13} aria-hidden /> : <ChevronDown size={13} aria-hidden />}
              {expanded ? t('containers.showLess') : t('containers.showAll', { count: disks.length })}
            </Button>
          )}
        </>
      )}
    </Section>
  );
}

/** Removal is irreversible for the Edge credential, so it goes through a confirmation that says so. */
export function RemoveDevice({ device, onRemoved }: { device: Device; onRemoved: () => void }) {
  const { t } = useTranslation('devices');
  const [open, setOpen] = useState(false);
  const remove = useRemoveDevice();
  return (
    <div className="border-t border-panel-2 pt-3 first:border-t-0 first:pt-0">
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
    </div>
  );
}

type Grant = { state: 'on' | 'off' | 'unknown'; detail?: string; privileged?: boolean; /** Granted, but the machine cannot do it now. */ unavailable?: string; extra?: ReactNode };

/**
 * What the machine lets the Edge do beyond the grant rows: what works in one quiet line, what does not with why.
 * Not granted and not applicable are left out: the grant rows and the host line already say so.
 */
function Capabilities({ items, covered }: { items: DeviceCapability[]; covered: Set<string> }) {
  const { t } = useTranslation('devices', { keyPrefix: 'grants' });
  const name = (c: DeviceCapability) => t(`cap.${c.name}`, { defaultValue: c.name });
  const shown = items.filter((c) => !covered.has(c.name) && c.reason !== 'not_granted' && c.reason !== 'not_applicable');
  const working = shown.filter((c) => c.state === 'ok');
  return (
    <>
      {shown.filter((c) => c.state !== 'ok').map((c) => {
        const badge = (
          <Badge tone="warn">{name(c)}{c.reason && ` · ${t(`reason.${c.reason}`, { defaultValue: c.reason })}`}</Badge>
        );
        return c.detail ? (
          <Tooltip key={c.name} content={c.detail}>
            <span tabIndex={0} className="rounded-sm outline-offset-2">{badge}</span>
          </Tooltip>
        ) : <span key={c.name}>{badge}</span>;
      })}
      {working.length > 0 && <span className="text-xs text-muted">{working.map(name).join(t('listSep'))}</span>}
    </>
  );
}

/**
 * The Edge itself: its version and protocol against what the platform speaks and ships, and what the machine's owner lets the platform do there,
 * as the Edge last reported. An Edge that never reported a grant shows it as unknown, never as off.
 */
export function EdgeGrantsSection({
  device,
  now,
  timezone,
  isAdmin = false,
  recommendedEdge,
}: {
  device: Device;
  now?: string;
  timezone?: string;
  isAdmin?: boolean;
  recommendedEdge?: string;
}) {
  const { t } = useTranslation('devices', { keyPrefix: 'grants' });
  const { t: td } = useTranslation('devices');
  const { t: term } = useTranslation('terminal', { keyPrefix: 'scope' });
  // The list drawer already has this in its parent query. The detail page fetches just one host.
  const client = useQueryClient();
  const recommended = recommendedEdge ?? client.getQueryData<{ recommended_edge?: string }>(['devices'])?.recommended_edge ?? '';
  const { scope, terminal, containers, skill_tools: skillTools, capabilities, host } = device.facts;
  const agents = device.agents ?? [];
  const link = device.edge_link;
  const upgrade = !!device.edge_version && link?.status !== 'edge_outdated' && newerRelease(recommended, device.edge_version);
  const hostLine = host && [
    host.systemd_version ? `systemd ${host.systemd_version}` : '',
    host.cgroup ? `cgroup v${host.cgroup}` : '',
    host.selinux ? `SELinux ${host.selinux}` : '',
    host.apparmor ? 'AppArmor' : '',
  ].filter(Boolean).join(' · ');
  const list = (items: string[] | null | undefined) => (items ?? []).join(', ');
  const toolsBlocked = skillToolsBlocked(skillTools, capabilities);
  const rows: [key: string, grant: Grant][] = [
    ['actions', !scope ? { state: 'unknown' } : {
      state: scope.actions ? 'on' : 'off',
      detail: scope.actions ? [list(scope.units), list(scope.clean_dirs)].filter(Boolean).join(' · ') : undefined,
    }],
    ['terminal', !terminal ? { state: 'unknown' } : {
      state: terminal.enabled ? 'on' : 'off',
      detail: terminal.enabled ? terminal.user : undefined,
      privileged: terminal.enabled && terminal.privileged,
      unavailable: terminal.enabled ? terminal.unavailable : undefined,
      // File transfer rides on the terminal: its directions and the Edge's own limits.
      extra: terminal.enabled && (terminal.upload || terminal.download) && (
        <>
          <ScopeBadges upload={terminal.upload} download={terminal.download} />
          {!!terminal.max_file_bytes && <span className="text-xs tabular-nums text-muted">{term('maxFile', { size: formatBytes(terminal.max_file_bytes) })}</span>}
          {!!terminal.max_window_bytes && <span className="text-xs tabular-nums text-muted">{term('maxWindow', { size: formatBytes(terminal.max_window_bytes) })}</span>}
        </>
      ),
    }],
    ['containers', !containers ? { state: 'unknown' } : {
      state: containers.enabled ? 'on' : 'off',
      detail: containers.enabled ? (containers.socket ? [containers.runtime || t('noRuntime'), containers.socket].join(' · ') : t('noSocket')) : undefined,
    }],
    ['skillTools', !skillTools ? { state: 'unknown' } : {
      state: skillTools.enabled ? 'on' : 'off',
      detail: skillTools.enabled ? list(skillTools.connections?.map((c) => c.name)) || undefined : '--no-skill-tools',
      unavailable: toolsBlocked && (toolsBlocked.detail || (toolsBlocked.reason ? t(`reason.${toolsBlocked.reason}`) : t('unavailable'))),
      // Granted, but every host tool would be refused until the owner fixes the file: said here, before a run fails.
      extra: skillTools.enabled && (
        <>
          {skillTools.scripts && <Badge tone="neutral">{t('scripts')}</Badge>}
          {!skillTools.connections?.length && !skillTools.connections_error && (
            <Tooltip content={<ConnectionsCommands lead={t('connectionsGuide')} />}>
              <span tabIndex={0} className="inline-flex items-center gap-1 rounded-sm text-xs text-muted outline-offset-2">
                {t('noConnections')}
                <Info size={13} aria-hidden className="text-dim" />
              </span>
            </Tooltip>
          )}
          {skillTools.connections_error && (
            <Tooltip content={<ConnectionsCommands lead={<>{skillTools.connections_error}<br />{t('connectionsFix')}</>} />}>
              <span tabIndex={0} className="rounded-sm outline-offset-2"><Badge tone="warn">{t('connectionsUnreadable')}</Badge></span>
            </Tooltip>
          )}
        </>
      ),
    }],
  ];
  // Skill tools are on by default and read-only: not a warning.
  const tone = (key: string, state: Grant['state']) => (state === 'on' ? (key === 'actions' ? 'accent' : key === 'skillTools' ? 'info' : 'warn') : 'neutral');
  return (
    <Section title={agents.length > 1 ? td('edgeAgents.title') : t('title')}>
      <EdgeAgentsList device={device} now={now} timezone={timezone} isAdmin={isAdmin} recommended={recommended} />
      <dl className="grid grid-cols-[fit-content(36%)_minmax(0,1fr)] items-baseline [overflow-wrap:anywhere] gap-x-4 gap-y-1.5 text-[13px] leading-5">
        {agents.length === 0 && (
          <>
            <dt className="text-muted">{t('version')}</dt>
            <dd className="flex flex-wrap items-center gap-x-2 gap-y-1">
              {device.edge_version ? <span className="font-mono text-xs">{device.edge_version}</span> : <span className="text-dim">{t('unknown')}</span>}
              {link && <span className="text-xs tabular-nums text-muted">{t('protocol', { n: link.protocol || '—' })}</span>}
              {link?.status === 'edge_outdated' && (recommended ? (
                <Tooltip content={t('upgradeHint', { version: recommended })}>
                  <span tabIndex={0} className="rounded-sm outline-offset-2"><Badge tone="bad">{t('edgeOutdated')}</Badge></span>
                </Tooltip>
              ) : <Badge tone="bad">{t('edgeOutdated')}</Badge>)}
              {link?.status === 'server_outdated' && <Badge tone="warn">{t('serverOutdated')}</Badge>}
              {upgrade && (
                <Tooltip content={t('upgradeHint', { version: recommended })}>
                  <span tabIndex={0} className="rounded-sm outline-offset-2"><Badge tone="info">{t('upgrade', { version: recommended })}</Badge></span>
                </Tooltip>
              )}
            </dd>
          </>
        )}
        {hostLine && (
          <>
            <dt className="text-muted">{t('host')}</dt>
            <dd className="font-mono text-xs text-muted">{hostLine}</dd>
          </>
        )}
        {rows.map(([key, grant]) => (
          <div key={key} className="contents">
            <dt className="text-muted">{t(key)}</dt>
            <dd className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
              {grant.state === 'unknown' ? <span className="text-dim">{t('unknown')}</span> : <Badge tone={tone(key, grant.state)}>{t(grant.state)}</Badge>}
              {grant.privileged && <Badge tone="bad">{t('privileged')}</Badge>}
              {grant.unavailable && (
                <Tooltip content={grant.unavailable}>
                  <span tabIndex={0} className="rounded-sm outline-offset-2"><Badge tone="bad">{t('unavailable')}</Badge></span>
                </Tooltip>
              )}
              {grant.detail && <span className="min-w-0 break-all font-mono text-xs text-muted">{grant.detail}</span>}
              {grant.extra}
            </dd>
          </div>
        ))}
        {capabilities && capabilities.length > 0 && (
          <>
            <dt className="text-muted">{t('capabilities')}</dt>
            <dd className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1"><Capabilities items={capabilities} covered={coveredCaps(skillTools)} /></dd>
          </>
        )}
        <dt className="text-muted">{t('restarts')}</dt>
        <dd className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1"><RestartObservers deviceId={device.id} /></dd>
      </dl>
    </Section>
  );
}
