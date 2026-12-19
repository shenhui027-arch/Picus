import { useRef, useSyncExternalStore, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatAgo, formatDateTime } from '../lib/format';
import { Tooltip } from './Tooltip';

// One timer for every relative time on the page: "3 seconds ago" must not stand still while visible.
const tickers = new Set<() => void>();
let tick = 0, timer: ReturnType<typeof setInterval> | undefined;
function notifyTick() {
  tick++;
  tickers.forEach(f => f());
}
function onVisibilityChange() {
  if (typeof document !== 'undefined' && document.visibilityState === 'visible') notifyTick();
}
function subscribeTick(onTick: () => void) {
  tickers.add(onTick);
  if (!timer) {
    timer = setInterval(() => {
      if (typeof document !== 'undefined' && document.visibilityState !== 'visible') return;
      notifyTick();
    }, 5000);
    if (typeof document !== 'undefined') document.addEventListener('visibilitychange', onVisibilityChange);
  }
  return () => {
    tickers.delete(onTick);
    if (tickers.size === 0) {
      clearInterval(timer);
      timer = undefined;
      if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', onVisibilityChange);
    }
  };
}

/** "3 分钟前", with the full moment in the site's time zone on hover. */
export function Ago({ at, timezone, className = 'whitespace-nowrap tabular-nums text-muted' }: { at: string; timezone: string | undefined; className?: string }) {
  useTranslation();
  useSyncExternalStore(subscribeTick, () => tick, () => tick);
  return (
    <Tooltip content={formatDateTime(at, timezone)}>
      <time dateTime={at} tabIndex={0} data-row-tooltip="" className={`${className} rounded-sm outline-offset-2`}>{formatAgo(at)}</time>
    </Tooltip>
  );
}

/**
 * Content that eases in again when `token` changes after the first render, such as a status that a
 * poll just moved on; the first render is still, so a list does not animate in row by row.
 */
export function Swap({ token, children, className = 'inline-flex' }: { token: string; children: ReactNode; className?: string }) {
  const first = useRef(token);
  return <span key={token} className={token === first.current ? className : `ui-swap ${className}`}>{children}</span>;
}
