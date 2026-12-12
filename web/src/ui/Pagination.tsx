import type { FocusEvent, KeyboardEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from './Button';
import { Input } from './Input';

/**
 * The footer of a paged table: which rows are showing, and the way to the other pages. `jump` adds a
 * page-number field between the buttons once there are more than two pages.
 */
export function Pagination({ page, pageSize, total, onPage, jump }: { page: number; pageSize: number; total: number; onPage: (page: number) => void; jump?: boolean }) {
  const { t } = useTranslation('ui');
  const pages = Math.max(1, Math.ceil(total / pageSize));
  // A page past the end (a stale link) is shown as the last page, so the range never runs backwards.
  const current = Math.min(Math.max(1, page), pages);
  const from = total === 0 ? 0 : (current - 1) * pageSize + 1;
  return (
    <nav aria-label={t('pagination.label')} className="flex flex-wrap items-center gap-2 border-t border-line px-[var(--panel-gutter)] py-2.5 text-[13px] tabular-nums text-muted">
      <span className="min-w-fit flex-1 max-sm:basis-full">{total === 0 ? t('pagination.empty') : t('pagination.range', { from, to: Math.min(current * pageSize, total), total })}</span>
      <Button size="sm" disabled={current <= 1} onClick={() => onPage(current - 1)}>{t('pagination.previous')}</Button>
      {jump && pages > 2 && (
        <span className="flex items-center gap-1 tabular-nums">
          <Input
            key={current}
            type="number"
            size="sm"
            inputMode="numeric"
            min={1}
            max={pages}
            defaultValue={current}
            aria-label={t('pagination.page')}
            onBlur={event => goToTyped(event, current, pages, onPage)}
            onKeyDown={event => { if (event.key === 'Enter') goToTyped(event, current, pages, onPage); }}
            className="w-12 rounded-md px-1.5 text-center [appearance:textfield] [&::-webkit-inner-spin-button]:appearance-none [&::-webkit-outer-spin-button]:appearance-none"
          />
          <span className="text-dim">/ {pages}</span>
        </span>
      )}
      <Button size="sm" disabled={current >= pages} onClick={() => onPage(current + 1)}>{t('pagination.next')}</Button>
    </nav>
  );
}

/** Goes to the typed page, clamped into range; an empty or unreadable value snaps back to the current page. */
export function goToTyped(
  event: Pick<FocusEvent<HTMLInputElement> | KeyboardEvent<HTMLInputElement>, 'currentTarget'>,
  current: number,
  pages: number,
  onPage: (page: number) => void,
) {
  const input = event.currentTarget;
  const typed = Number.parseInt(input.value, 10);
  const next = Number.isFinite(typed) ? Math.min(Math.max(1, typed), pages) : current;
  input.value = String(next);
  if (next !== current) onPage(next);
}
