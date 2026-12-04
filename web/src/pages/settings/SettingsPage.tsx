import { Fragment, Suspense, useEffect, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { Navigate, NavLink, Route, Routes, useLocation } from 'react-router';
import { settingsSections } from '../../app/settings';
import { useMe } from '../../lib/session';
import { cx } from '../../ui/cx';

/**
 * The settings page: a section list on the left, the chosen section on the right. Below `md`
 * (the shell's own breakpoint) the list becomes a scrolling tab strip above the section.
 */
export function SettingsPage() {
  const { t } = useTranslation('settings');
  const { t: tc } = useTranslation();
  const admin = useMe().data?.role === 'admin';
  const sections = settingsSections.filter(section => admin || !section.adminOnly);
  const nav = useRef<HTMLElement>(null);
  const { pathname } = useLocation();
  // On the strip the chosen tab may sit past the edge; bring it into view (a no-op in the side list).
  useEffect(() => {
    const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    nav.current?.querySelector('[aria-current="page"]')?.scrollIntoView({ block: 'nearest', inline: 'center', behavior: reduce ? 'auto' : 'smooth' });
  }, [pathname]);
  return (
    <div className="flex h-full flex-col">
      <header className="border-b border-panel-2 px-7 pb-3 pt-4 max-md:border-b-0 max-md:pb-2">
        <h1 className="text-xl font-semibold leading-7">{t('title')}</h1>
      </header>
      <div className="flex min-h-0 flex-1 max-md:flex-col">
        <nav
          ref={nav}
          aria-label={t('categories')}
          className="flex w-[200px] shrink-0 flex-col gap-0.5 overflow-y-auto border-r border-panel-2 py-3.5 pl-5 pr-3 max-md:w-auto max-md:flex-row max-md:gap-1 max-md:overflow-x-auto max-md:overflow-y-hidden max-md:border-b max-md:border-r-0 max-md:px-4 max-md:py-0 max-md:[scrollbar-width:none]"
        >
          {sections.map((section, index) => (
            <Fragment key={section.path}>
              {section.group !== sections[index - 1]?.group && (
                <span className={cx('px-2.5 pb-1 text-[11px] font-medium text-dim max-md:hidden', index > 0 ? 'pt-4' : 'pt-0.5')}>{t(`groups.${section.group}`)}</span>
              )}
              <NavLink
                to={`/settings/${section.path}`}
                className={({ isActive }) => cx(
                  'motion-fast flex min-h-[34px] items-center rounded-lg px-2.5 text-sm transition-colors',
                  'max-md:shrink-0 max-md:whitespace-nowrap max-md:rounded-none max-md:border-b-2 max-md:px-3',
                  isActive
                    ? 'bg-bubble font-medium text-fg max-md:border-accent-fg max-md:bg-transparent max-md:font-semibold max-md:text-fg'
                    : 'text-muted hover:bg-panel hover:text-fg max-md:border-transparent max-md:hover:bg-transparent',
                )}
              >
                {t(section.label)}
              </NavLink>
            </Fragment>
          ))}
        </nav>
        <div className="min-w-0 flex-1 overflow-y-auto px-7 py-5">
          <Suspense fallback={<p role="status" className="text-[13px] text-muted">{tc('loading')}</p>}>
            <Routes>
              {sections.map(section => <Route key={section.path} path={`${section.path}/*`} element={<section.component />} />)}
              <Route path="*" element={<Navigate to={`/settings/${sections[0].path}`} replace />} />
            </Routes>
          </Suspense>
        </div>
      </div>
    </div>
  );
}
