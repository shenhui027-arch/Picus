import { useEffect, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useSearchParams } from 'react-router';
import { FilterBar } from '../../../packages/ui/src/data.js';
import { formatNumber } from '../../lib/format';
import { SearchBox } from '../../ui';

/** The URL is the committed filter. Keep keystrokes local so typing never renders the previous page of rows again. */
export function AssetFilters({ label, placeholder, matches, children }: {
  label: string;
  placeholder: string;
  matches?: number;
  children?: ReactNode;
}) {
  const { t } = useTranslation('devices');
  const [params, setParams] = useSearchParams();
  const query = params.get('q') ?? '';
  const [draft, setDraft] = useState(query);

  useEffect(() => setDraft(query), [query]);
  useEffect(() => {
    const text = draft.trim();
    if (text === query) return;
    const timer = window.setTimeout(() => {
      setParams(previous => {
        const next = new URLSearchParams(previous);
        if (text) next.set('q', text);
        else next.delete('q');
        next.delete('page');
        return next;
      }, { replace: true });
    }, 250);
    return () => window.clearTimeout(timer);
  }, [draft, query, setParams]);

  return (
    <FilterBar label={label} actions={matches === undefined ? undefined : (
      <span role="status" className="whitespace-nowrap text-[13px] tabular-nums text-muted">
        {t('filters.matches', { total: formatNumber(matches) })}
      </span>
    )}>
      <SearchBox value={draft} onChange={setDraft} label={label} placeholder={placeholder}
        className="min-w-0 flex-[1_1_212px] sm:flex-[0_1_320px]" />
      {children}
    </FilterBar>
  );
}

export function useAssetPage() {
  const [params, setParams] = useSearchParams();
  const raw = Number(params.get('page'));
  const page = Number.isSafeInteger(raw) && raw >= 1 ? raw : 1;
  const query = (params.get('q') ?? '').trim();
  const goTo = (value: number) => setParams(previous => {
    const next = new URLSearchParams(previous);
    if (value > 1) next.set('page', String(value));
    else next.delete('page');
    return next;
  });
  const clearFilters = () => setParams(previous => {
    const next = new URLSearchParams(previous);
    next.delete('q');
    next.delete('health');
    next.delete('page');
    return next;
  }, { replace: true });
  return { page, query, goTo, clearFilters, params, setParams };
}
