import { useTranslation } from 'react-i18next';
import type { NavItem } from '../app/nav';

/** Stands in for a page that a later milestone builds, and says so plainly. */
export function ComingPage({ item }: { item: NavItem }) {
  const { t } = useTranslation();
  return (
    <div className="flex flex-col gap-4 px-7 py-5">
      <h1 className="text-xl font-semibold leading-7">{t(item.labelKey)}</h1>
      <section className="flex items-center gap-3 rounded-[10px] border border-line bg-panel px-4 py-3.5">
        <item.icon size={18} strokeWidth={1.8} aria-hidden className="shrink-0 text-accent-fg" />
        <h2 className="min-w-0 flex-1 text-sm font-semibold">{t('coming')}</h2>
        {item.milestone && <span className="shrink-0 rounded bg-panel-2 px-1.5 font-mono text-xs leading-5 text-muted">{item.milestone}</span>}
      </section>
    </div>
  );
}
