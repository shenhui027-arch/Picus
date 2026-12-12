import { ChevronRight, CircleDashed, TriangleAlert } from 'lucide-react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useLocation } from 'react-router';
import { TimeLabel } from '../../../packages/ui/src/data.js';
import { FactList } from '../../../packages/ui/src/detail.js';
import { formatAgo, formatClock } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, buttonClass, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { sourceName, tt, typeName } from '../topology/format';
import { kindLayer, layerChip, statusTone } from '../topology/labels';
import type { AssetNode, Liveness } from './api';

/** The small parts the host and middleware pages share. Topology words come from its namespace, so callers load 'topology'. */

/** The server snapshot behind the visible rows, independent of each machine's last report. */
export function SnapshotTime({ now }: { now?: string }) {
  const { t } = useTranslation('devices');
  const timezone = useTimezone();
  if (!now || !Number.isFinite(Date.parse(now))) return null;
  return (
    <FactList layout="inline" className="text-xs text-muted" facts={[{
      label: t('snapshot'),
      value: <TimeLabel dateTime={now} title={formatClock(now, timezone, true)}>{formatClock(now, timezone)} {timezone}</TimeLabel>,
    }]} />
  );
}

/** The age of a report or discovery, measured against its own response's clock. */
export function ObservedTime({ at, now, inLink }: { at: string; now: string; inLink?: boolean }) {
  const timezone = useTimezone();
  if (!Number.isFinite(Date.parse(at))) return <>—</>;
  const exact = formatClock(at, timezone, true);
  return (
    <Tooltip content={exact}>
      <TimeLabel dateTime={at} tabIndex={inLink ? undefined : 0} className="rounded-sm outline-offset-2">
        {Number.isFinite(Date.parse(now)) ? formatAgo(at, now) : exact}
      </TimeLabel>
    </Tooltip>
  );
}

/** The trail back to the list a detail page belongs to. */
export function Crumbs({ items }: { items: { label: string; to?: string }[] }) {
  const { t } = useTranslation('devices');
  const { state } = useLocation();
  const from = typeof state?.from === 'string' ? state.from : '';
  const source = from.split('?')[0];
  const links = items.map(item => {
    const path = item.to?.split('?')[0];
    if (source === path && ['/devices', '/devices/middleware', '/services'].includes(source)) return { ...item, to: from };
    if (source === '/devices/middleware' && item.to?.startsWith('/devices?id=')) return { label: t('tabs.middleware'), to: from };
    return item;
  });
  return (
    <nav aria-label={t('crumbs')} className="flex min-w-0 flex-wrap items-center gap-1 text-[13px] text-muted">
      {links.map((item, index) => (
        <span key={`${index}-${item.label}`} className="flex min-w-0 items-center gap-1">
          {index > 0 && <ChevronRight size={13} aria-hidden className="shrink-0 text-dim" />}
          {item.to ? (
            <Link to={item.to} className="motion-fast rounded-sm transition-colors hover:text-fg">{item.label}</Link>
          ) : (
            <span aria-current="page" className="truncate font-mono text-xs text-dim">{item.label}</span>
          )}
        </span>
      ))}
    </nav>
  );
}

export function AssetHeader({ crumbs, name, now, badges, metadata, actions }: {
  crumbs: { label: string; to?: string }[];
  name: string;
  now: string;
  badges: ReactNode;
  metadata: ReactNode;
  actions: ReactNode;
}) {
  return (
    <header className="flex min-w-0 flex-col gap-2.5">
      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
        <Crumbs items={crumbs} />
        <SnapshotTime now={now} />
      </div>
      <div className="flex flex-wrap items-start gap-x-4 gap-y-3">
        <div className="flex min-w-0 flex-[1_1_320px] flex-col gap-1.5">
          <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
            <h1 className="min-w-0 break-all text-[22px] font-semibold leading-7 tracking-tight">{name}</h1>
            <div className="flex flex-wrap items-center gap-2">{badges}</div>
          </div>
          {metadata}
        </div>
        <div className="flex min-w-0 flex-wrap items-center gap-2">{actions}</div>
      </div>
    </header>
  );
}

/** Data that is not there, said plainly: not an error, and not good news either. */
export function Missing({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <p role="status" className={cx('flex items-start gap-2.5 px-4 py-3.5 text-[13px] leading-5 text-muted', className)}>
      <CircleDashed size={15} aria-hidden className="mt-0.5 shrink-0 text-dim" />
      <span className="min-w-0 break-words">{children}</span>
    </p>
  );
}

/** Placeholder rows while a block loads. */
export function Rows({ count = 3, height = 'h-8' }: { count?: number; height?: string }) {
  const { t } = useTranslation('common');
  return (
    <div role="status" aria-label={t('loading')} className="flex flex-col gap-2 px-4 py-3.5">
      {Array.from({ length: count }, (_, row) => <span key={row} aria-hidden className={cx('ui-skeleton rounded-md', height)} style={{ width: `${88 - ((row * 13) % 30)}%` }} />)}
    </div>
  );
}

const iconLink = 'motion-fast grid size-7 shrink-0 place-items-center rounded-md text-dim transition-[background-color,color,transform] hover:bg-panel-2 hover:text-fg active:scale-95';

/** An icon that goes to another page, named by its tooltip. */
export function IconLink({ to, label, children }: { to: string; label: string; children: ReactNode }) {
  return (
    <Tooltip content={label}>
      <Link to={to} aria-label={label} className={iconLink}>{children}</Link>
    </Tooltip>
  );
}

/** A way to another page; without `to` it is shown disabled with `reason` on hover, never as a link that leads nowhere. */
export function JumpLink({ to, reason, children }: { to: string | null; reason?: string; children: ReactNode }) {
  if (to) return <Link to={to} className={buttonClass()}>{children}</Link>;
  return (
    <Tooltip content={reason}>
      <span role="link" tabIndex={0} aria-disabled="true" className={cx(buttonClass(), 'cursor-not-allowed border-line text-dim opacity-60 hover:bg-panel active:scale-100')}>{children}</span>
    </Tooltip>
  );
}

/** A node's status in the topology's words. */
export function NodeStatus({ status }: { status: AssetNode['status'] }) {
  return <Badge tone={statusTone[status]}>{tt(`status.${status}`)}</Badge>;
}

/** The node's type, tinted by its layer as on the topology canvas. */
export function TypeChip({ node }: { node: Pick<AssetNode, 'kind' | 'subtype'> }) {
  return (
    <span className={cx('inline-block shrink-0 whitespace-nowrap rounded px-1.5 text-xs font-semibold leading-5', layerChip[kindLayer[node.kind] ?? 'device'])}>
      {typeName(node.kind, node.subtype)}
    </span>
  );
}

/** A discovery source by name; "manual" is a person's entry. */
export const sourceText = (source: string) => (source === 'manual' ? tt('source.manual') : sourceName(source));

const livenessTone = { up: 'ok', down: 'bad', unknown: 'neutral' } as const;

/** Whether the instance answers, and on hover why it cannot be told when it cannot. */
export function LivenessBadge({ liveness, reason }: { liveness: Liveness; reason: string }) {
  const { t } = useTranslation('devices');
  const badge = <Badge tone={livenessTone[liveness]}>{t(`middleware.liveness.${liveness}`)}</Badge>;
  if (!reason) return badge;
  return (
    <Tooltip content={livenessReason(reason, t)}>
      <span tabIndex={0} className="inline-flex cursor-help rounded outline-offset-2">{badge}</span>
    </Tooltip>
  );
}

export const livenessReason = (reason: string, t: ReturnType<typeof useTranslation>['t']) => t(`middleware.livenessReason.${reason}`, { defaultValue: reason });

/** What a powerful switch hands over, in one line under it while it is on. */
export function Consequence({ children }: { children: string }) {
  return (
    <p className="ui-reveal flex items-start gap-1.5 text-xs leading-5 text-warn">
      <TriangleAlert size={13} aria-hidden className="mt-[3px] shrink-0" />
      {children}
    </p>
  );
}
