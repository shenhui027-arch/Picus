import { ArrowDown, ArrowUp, ChevronDown, Copy, RotateCcw, X } from 'lucide-react';
import { useState, useSyncExternalStore } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber, formatPercent } from '../../../lib/format';
import { toast, Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';
import type { Transfer } from './api';
import { BarButton } from './bits';
import { displayPath } from './rawpath';
import type { TransferItem, TransferQueue } from './transfers';
import { copyToClipboard } from '../../../lib/clipboard';
import { formatBytes } from './util';

function Item({ item, queue, sha }: { item: TransferItem; queue: TransferQueue; sha: string | undefined }) {
  const { t } = useTranslation('terminalWorkspace');
  const share = item.size > 0 ? Math.min(1, item.loaded / item.size) : item.state === 'done' ? 1 : 0;
  const progress = formatPercent(share);
  const running = item.state === 'running';
  const failed = item.state === 'failed';
  const Icon = item.direction === 'upload' ? ArrowUp : ArrowDown;
  const reason = failed && item.error ? t(`reason.${item.error.code}`, { defaultValue: item.error.message || item.error.code }) : '';

  let status: string;
  if (running) status = `${formatBytes(item.loaded)} / ${formatBytes(item.size)}${item.speed > 0 ? ` · ${t('transfers.speed', { value: formatBytes(item.speed) })}` : ''}`;
  else if (item.state === 'done') status = formatBytes(item.size);
  else if (failed) status = reason;
  else status = t(`transfers.state.${item.state}`);

  return (
    <li className="ui-reveal flex flex-col gap-1 px-3 py-2">
      <div className="flex min-w-0 items-center gap-2">
        <Icon size={13} aria-label={t(`transfers.${item.direction}`)} className={cx('shrink-0', failed ? 'text-bad' : item.state === 'done' ? 'text-ok' : 'text-dim')} />
        <Tooltip content={displayPath(item.path)}>
          <span tabIndex={0} className="min-w-0 flex-1 truncate rounded-sm font-mono text-xs outline-offset-2">{item.name}</span>
        </Tooltip>
        {running || item.state === 'queued' ? (
          <BarButton label={t('transfers.cancel')} className="size-6" onClick={() => queue.cancel(item.key)}><X size={12} aria-hidden /></BarButton>
        ) : failed || item.state === 'cancelled' ? (
          (item.direction === 'download' || item.file) && item.error?.code !== 'limit_reached' && <BarButton label={t('transfers.retry')} className="size-6" onClick={() => queue.retry(item.key)}><RotateCcw size={12} aria-hidden /></BarButton>
        ) : null}
      </div>
      {(running || item.state === 'queued') && (
        <div role="progressbar" aria-label={item.name} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(share * 100)} aria-valuetext={progress} className="h-1 overflow-hidden rounded-full bg-panel-2">
          <div className="motion-base h-full origin-left rounded-full bg-accent transition-transform" style={{ transform: `scaleX(${share})` }} />
        </div>
      )}
      <div className="flex min-w-0 items-center gap-2 text-[11px] leading-4">
        <Tooltip content={status}>
          <span tabIndex={0} className={cx('min-w-0 flex-1 truncate rounded-sm tabular-nums outline-offset-2', failed ? 'text-bad-text' : 'text-dim')}>{status}</span>
        </Tooltip>
        {running && <span className="shrink-0 tabular-nums text-dim">{progress}</span>}
      </div>
      {item.state === 'done' && sha && (
        <div className="flex min-w-0 items-center gap-1 text-[11px] text-dim">
          <span className="shrink-0">SHA-256</span>
          <Tooltip content={sha}>
            <span tabIndex={0} className="min-w-0 flex-1 truncate rounded-sm font-mono outline-offset-2">{sha.length > 20 ? `${sha.slice(0, 12)}…${sha.slice(-6)}` : sha}</span>
          </Tooltip>
          <BarButton
            label={t('transfers.copySha')}
            className="size-5"
            onClick={() => void copyToClipboard(sha).then(ok => toast({ title: t(ok ? 'transfers.copied' : 'transfers.copyFailed'), tone: ok ? 'ok' : 'bad' }))}
          >
            <Copy size={11} aria-hidden />
          </BarButton>
        </div>
      )}
    </li>
  );
}

/** The transfer queue, docked under the file list; it folds to its header. */
export function TransferList({ queue, transfers, max }: { queue: TransferQueue; transfers: Transfer[]; max: number | null }) {
  const { t } = useTranslation('terminalWorkspace');
  const items = useSyncExternalStore(queue.subscribe, queue.getItems);
  const [open, setOpen] = useState(true);
  const left = useSyncExternalStore(queue.subscribe, () => queue.left());
  if (items.length === 0 && max === null) return null;
  const active = items.filter(item => item.state === 'running' || item.state === 'queued').length;
  const finished = items.length - active;
  const shaOf = (item: TransferItem) => item.sha256 || transfers.find(transfer => transfer.id === item.transferId)?.sha256 || undefined;

  return (
    <section aria-label={t('transfers.title')} className="ui-reveal flex max-h-[45%] shrink-0 flex-col border-t border-line bg-panel">
      <div className="flex h-8 shrink-0 items-center gap-1 pl-1.5 pr-1.5">
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen(value => !value)}
          className="motion-fast flex h-6 min-w-0 flex-1 items-center gap-1.5 rounded px-1.5 text-xs font-medium text-muted transition-colors hover:text-fg"
        >
          <ChevronDown size={13} aria-hidden className={cx('motion-base shrink-0 transition-transform', !open && '-rotate-90')} />
          <span className="truncate">{t('transfers.title')}</span>
          {active > 0 && <span className="tabular-nums text-dim">{formatNumber(active)}</span>}
        </button>
        {max !== null && (
          <Tooltip content={left <= 0 ? t('transfers.limitReached') : t('transfers.limitHint', { max: formatNumber(max) })}>
            <span tabIndex={0} className={cx('shrink-0 rounded px-1 text-[11px] tabular-nums', left <= 0 ? 'text-warn' : 'text-dim')}>
              {left <= 0 ? t('transfers.limitReachedShort', { used: formatNumber(max - left), max: formatNumber(max) }) : t('transfers.used', { used: formatNumber(max - left), max: formatNumber(max) })}
            </span>
          </Tooltip>
        )}
        {finished > 0 && <button type="button" onClick={() => queue.clearFinished()} className="motion-fast h-6 rounded px-1.5 text-[11px] text-dim transition-colors hover:bg-panel-2 hover:text-fg">{t('transfers.clear')}</button>}
      </div>
      {open && (
        <ul className="ui-reveal m-0 min-h-0 list-none divide-y divide-panel-2 overflow-y-auto p-0">
          {items.map(item => <Item key={item.key} item={item} queue={queue} sha={shaOf(item)} />)}
        </ul>
      )}
    </section>
  );
}
