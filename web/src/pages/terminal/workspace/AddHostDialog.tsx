import { ArrowUpRight, Server } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Button, Dialog, DialogContent, EmptyState, SkeletonRows } from '../../../ui';
import { cx } from '../../../ui/cx';
import { clockText, useNow } from '../clock';
import { maxShells, useUsableWindows, type TerminalWindow } from './api';

function Row({ item, now, onPick }: { item: TerminalWindow; now: number; onPick: () => void }) {
  const { t } = useTranslation('terminalWorkspace');
  const full = item.active_sessions >= maxShells;
  return (
    <li>
      <button
        type="button"
        disabled={full}
        onClick={onPick}
        className="motion-fast flex w-full items-center gap-3 rounded-md px-3 py-2.5 text-left transition-colors hover:bg-panel-2 focus-visible:bg-panel-2 focus-visible:outline-none disabled:cursor-not-allowed disabled:opacity-50"
      >
        <Server size={15} aria-hidden className={cx('shrink-0', item.root ? 'text-bad-text' : 'text-muted')} />
        <span className="min-w-0 flex-1">
          <span className={cx('block truncate font-mono text-sm', item.root ? 'text-bad-text' : 'text-fg')}>
            {item.root ? 'root' : item.login_user}@{item.device_name}
          </span>
          {item.reason && <span className="block truncate text-xs text-dim">{item.reason}</span>}
        </span>
        <span className="shrink-0 text-right text-xs tabular-nums text-muted">
          <span className="block">{clockText(Date.parse(item.expires_at) - now)}</span>
          <span className={cx('block', full ? 'text-warn' : 'text-dim')}>{t('hosts.shells', { used: item.active_sessions, max: maxShells })}</span>
        </span>
      </button>
    </li>
  );
}

/** Picks another of the person's open windows to bring into the workspace. */
export function AddHostDialog({ open, attached, onOpenChange, onPick, onClosed }: {
  open: boolean;
  /** Windows the workspace already holds; they are not offered again. */
  attached: number[];
  onOpenChange: (open: boolean) => void;
  onPick: (windowId: number) => void;
  onClosed: () => void;
}) {
  const { t } = useTranslation('terminalWorkspace');
  const windows = useUsableWindows(open);
  const now = useNow(1000);
  const items = (windows.data ?? []).filter(item => !attached.includes(item.id));

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="sm" align="top" title={t('hosts.addTitle')} onCloseAutoFocus={event => { event.preventDefault(); onClosed(); }}>
        {windows.isPending ? (
          <SkeletonRows rows={3} />
        ) : windows.isError && !windows.data ? (
          <EmptyState
            compact
            tone="bad"
            title={t('hosts.failed')}
            action={<Button size="sm" onClick={() => void windows.refetch()}>{t('files.retry')}</Button>}
          >
            {windows.error.message}
          </EmptyState>
        ) : items.length === 0 ? (
          <EmptyState
            compact
            title={t('hosts.none')}
            action={<Link to="/terminal" target="_blank" className="inline-flex items-center gap-1 text-sm text-accent hover:underline">{t('hosts.request')}<ArrowUpRight size={14} aria-hidden /></Link>}
          />
        ) : (
          <ul className="-mx-2 flex max-h-[50vh] flex-col overflow-y-auto">
            {items.map(item => <Row key={item.id} item={item} now={now} onPick={() => onPick(item.id)} />)}
          </ul>
        )}
      </DialogContent>
    </Dialog>
  );
}
