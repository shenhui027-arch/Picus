import { TriangleAlert } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button } from './Button';
import { cx } from './cx';

/** A block that could not be read: the reason, and a way to try again. */
export function BlockError({ message, onRetry, retryLabel, className }: {
  message: string;
  onRetry?: () => void;
  retryLabel?: string;
  className?: string;
}) {
  const { t } = useTranslation('common');
  return (
    <div role="alert" className={cx('flex items-center gap-3 px-[var(--panel-gutter)] py-5 text-[13px] leading-5', className)}>
      <TriangleAlert size={15} aria-hidden className="shrink-0 text-bad" />
      <span className="min-w-0 flex-1 break-words text-muted">{message}</span>
      {onRetry && <Button size="sm" onClick={onRetry}>{retryLabel ?? t('retry')}</Button>}
    </div>
  );
}

/** Shown above a list or detail page whose background refresh failed while the last answer stays on screen. */
export function StaleStrip({ message, onRetry, retryLabel, className }: {
  message?: string;
  onRetry?: () => void;
  retryLabel?: string;
  className?: string;
}) {
  const { t } = useTranslation(['ui', 'common']);
  return (
    <div role="status" className={cx('ui-reveal flex flex-wrap items-center gap-2.5 rounded-[var(--radius-panel)] border border-warn/25 bg-warn-soft px-[var(--panel-gutter)] py-2.5 text-[13px] leading-5 text-warn', className)}>
      <TriangleAlert size={14} aria-hidden className="shrink-0" />
      <span className="min-w-0 flex-1">{message ?? t('ui:stale')}</span>
      {onRetry && <Button size="sm" onClick={onRetry}>{retryLabel ?? t('common:retry')}</Button>}
    </div>
  );
}
