import { useRef, type ReactNode } from 'react';
import { formatAgo, formatDateTime } from '../lib/format';
import { Tooltip } from './Tooltip';

/** "3 分钟前", with the full moment in the site's time zone on hover. */
export function Ago({ at, timezone, className = 'whitespace-nowrap tabular-nums text-muted' }: { at: string; timezone: string | undefined; className?: string }) {
  return (
    <Tooltip content={formatDateTime(at, timezone)}>
      <time dateTime={at} tabIndex={0} className={`${className} rounded-sm outline-offset-2`}>{formatAgo(at)}</time>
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
