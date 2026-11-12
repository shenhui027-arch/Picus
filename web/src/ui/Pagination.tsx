import { useTranslation } from 'react-i18next';
import { Button } from './Button';

/** The footer of a paged table: which rows are showing, and the way to the other pages. */
export function Pagination({ page, pageSize, total, onPage }: { page: number; pageSize: number; total: number; onPage: (page: number) => void }) {
  const { t } = useTranslation('ui');
  const pages = Math.max(1, Math.ceil(total / pageSize));
  // A page past the end (a stale link) is shown as the last page, so the range never runs backwards.
  const current = Math.min(Math.max(1, page), pages);
  const from = total === 0 ? 0 : (current - 1) * pageSize + 1;
  return (
    <nav aria-label={t('pagination.label')} className="flex items-center gap-2 border-t border-panel-2 px-4 py-2.5 text-[13px] text-muted">
      <span className="flex-1">{total === 0 ? t('pagination.empty') : t('pagination.range', { from, to: Math.min(current * pageSize, total), total })}</span>
      <Button size="sm" disabled={current <= 1} onClick={() => onPage(current - 1)}>{t('pagination.previous')}</Button>
      <Button size="sm" disabled={current >= pages} onClick={() => onPage(current + 1)}>{t('pagination.next')}</Button>
    </nav>
  );
}
