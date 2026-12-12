import { useTranslation } from 'react-i18next';
import { cx } from './cx';

/** Placeholder rows while a list loads. */
export function SkeletonRows({ rows = 3, label, className }: { rows?: number; label?: string; className?: string }) {
  const { t } = useTranslation('common');
  return (
    <div role="status" aria-label={label ?? t('loading')} className={cx('flex flex-col', className)}>
      {Array.from({ length: rows }, (_, index) => (
        <div key={index} aria-hidden className="flex h-[var(--row-height)] items-center gap-4 border-t border-line/75 px-[var(--panel-gutter)] first:border-t-0">
          <span className="ui-skeleton h-3.5 w-40 rounded" />
          <span className="ui-skeleton h-3.5 w-14 rounded" />
          <span className="ui-skeleton h-3.5 flex-1 rounded" />
          <span className="ui-skeleton h-3.5 w-16 rounded" />
        </div>
      ))}
    </div>
  );
}
