import { Fragment, Suspense, useEffect, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { Navigate, NavLink, Route, Routes, useLocation } from 'react-router';
import { settingsSections } from '../../app/settings';
import { useIsAdmin } from '../../lib/session';
import { Panel, SkeletonRows } from '../../ui';
import { cx } from '../../ui/cx';

/**
 * The settings page: a section list on the left, the chosen section on the right. Below `lg`
 * (to keep tablet widths comfortable beside the app sidebar) the list becomes a scrolling tab strip above the section.
 */
export function SettingsPage() {
  const { t } = useTranslation('settings');
  const { t: tc } = useTranslation();
  const admin = useIsAdmin();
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
      <header className="border-b border-panel-2 px-4 pb-3 pt-4 md:px-7 max-lg:border-b-0 max-lg:pb-2">
        <h1 className="text-xl font-semibold leading-7">{t('title')}</h1>
      </header>
      <div className="flex min-h-0 flex-1 max-lg:flex-col">
        <div className="relative flex max-lg:shrink-0 lg:w-[200px] lg:shrink-0">
          <nav
            ref={nav}
            aria-label={t('categories')}
            className="flex w-full flex-col gap-0.5 overflow-y-auto border-r border-panel-2 py-3.5 pl-5 pr-3 max-lg:flex-row max-lg:gap-1 max-lg:overflow-x-auto max-lg:overflow-y-hidden max-lg:border-b max-lg:border-r-0 max-lg:px-4 max-lg:py-0 max-lg:pr-8 max-lg:[scrollbar-width:none]"
          >
            {sections.map((section, index) => (
              <Fragment key={section.path}>
                {section.group !== sections[index - 1]?.group && (
                  <span className={cx('px-2.5 pb-1 text-[11px] font-medium text-dim max-lg:hidden', index > 0 ? 'pt-4' : 'pt-0.5')}>{t(`groups.${section.group}`)}</span>
                )}
                <NavLink
                  to={`/settings/${section.path}`}
                  className={({ isActive }) => cx(
                    'motion-fast flex min-h-[34px] items-center rounded-lg px-2.5 text-sm transition-colors',
                    'max-lg:shrink-0 max-lg:whitespace-nowrap max-lg:rounded-none max-lg:border-b-2 max-lg:px-3',
                    isActive
                      ? 'bg-bubble font-medium text-fg max-lg:border-accent-fg max-lg:bg-transparent max-lg:font-semibold max-lg:text-fg'
                      : 'text-muted hover:bg-panel hover:text-fg max-lg:border-transparent max-lg:hover:bg-transparent',
                  )}
                >
                  {t(section.label)}
                </NavLink>
              </Fragment>
            ))}
          </nav>
          <div aria-hidden className="pointer-events-none absolute inset-y-0 right-0 w-8 bg-gradient-to-l from-bg to-transparent lg:hidden" />
        </div>
        <div className="min-w-0 flex-1 overflow-y-auto px-4 py-5 md:px-7">
          <Suspense fallback={<Panel className="max-w-[1120px]"><SkeletonRows rows={4} label={tc('loading')} /></Panel>}>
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
