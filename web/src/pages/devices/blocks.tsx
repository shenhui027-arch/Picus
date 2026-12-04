import { ChevronRight, CircleDashed, TriangleAlert } from 'lucide-react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Badge, Button, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { sourceName, tt, typeName } from '../topology/format';
import { kindLayer, layerChip, statusTone } from '../topology/labels';
import type { AssetNode, Liveness } from './api';

/** The small parts the host and middleware pages share. Topology words come from its namespace, so callers load 'topology'. */

/** The trail back to the list a detail page belongs to; the last item is the page itself. */
export function Crumbs({ items }: { items: { label: string; to?: string }[] }) {
  const { t } = useTranslation('devices');
  return (
    <nav aria-label={t('crumbs')} className="flex min-w-0 items-center gap-1 text-[13px] text-muted">
      {items.map((item, index) => (
        <span key={`${index}-${item.label}`} className="flex min-w-0 items-center gap-1">
          {index > 0 && <ChevronRight size={13} aria-hidden className="shrink-0 text-dim" />}
          {item.to ? (
            <Link to={item.to} className="motion-fast shrink-0 rounded-sm transition-colors hover:text-fg">{item.label}</Link>
          ) : (
            <span aria-current="page" className="truncate font-mono text-xs text-dim">{item.label}</span>
          )}
        </span>
      ))}
    </nav>
  );
}

/** A block that could not be read: the reason, and a way to try again. */
export function BlockError({ message, onRetry }: { message: string; onRetry: () => void }) {
  const { t } = useTranslation('devices');
  return (
    <div role="alert" className="flex items-center gap-3 px-4 py-5 text-[13px]">
      <TriangleAlert size={15} aria-hidden className="shrink-0 text-bad" />
      <span className="min-w-0 flex-1 break-words text-muted">{message}</span>
      <Button size="sm" onClick={onRetry}>{t('list.retry')}</Button>
    </div>
  );
}

/** Shown above a list or detail page whose background refresh failed while the last answer stays on screen. */
export function StaleStrip({ onRetry }: { onRetry?: () => void }) {
  const { t } = useTranslation('devices');
  return (
    <div role="status" className="ui-reveal flex flex-wrap items-center gap-2.5 rounded-[10px] border border-warn/40 bg-warn-soft px-4 py-2 text-[13px] text-warn">
      <TriangleAlert size={14} aria-hidden className="shrink-0" />
      <span className="min-w-0 flex-1">{t('stale')}</span>
      {onRetry && <Button size="sm" onClick={onRetry}>{t('list.retry')}</Button>}
    </div>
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

const jumpLink = 'motion-fast inline-flex h-[34px] shrink-0 items-center gap-1.5 rounded-lg border border-line-strong px-3 text-[13px] font-medium transition-colors';

/** A way to another page; without `to` it is shown disabled with `reason` on hover, never as a link that leads nowhere. */
export function JumpLink({ to, reason, children }: { to: string | null; reason?: string; children: ReactNode }) {
  if (to) return <Link to={to} className={cx(jumpLink, 'bg-panel text-fg hover:bg-panel-2')}>{children}</Link>;
  return (
    <Tooltip content={reason}>
      <span role="link" tabIndex={0} aria-disabled="true" className={cx(jumpLink, 'cursor-not-allowed text-dim opacity-60')}>{children}</span>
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
