import { Check, ChevronDown } from 'lucide-react';
import { Fragment, Suspense, useEffect, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { Navigate, NavLink, Route, Routes, useMatch } from 'react-router';
import { settingsSections } from '../../app/settings';
import { useIsAdmin } from '../../lib/session';
import {
  Button, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuTrigger, Panel, SkeletonRows,
} from '../../ui';
import { cx } from '../../ui/cx';
import './settings.css';

const sectionPreloaders: Record<string, () => Promise<unknown>> = {
  account: () => import('../account/AccountSection'),
  models: () => import('../llm/ModelsSection'),
  investigation: () => import('../investigate/AutoSection'),
  redaction: () => import('../redaction/RedactionSection'),
  'site-notes': () => import('../investigate/SiteNotesSection'),
  datasources: () => import('./DataSourcesSection'),
  edge: () => import('../devices/EdgeSection'),
  kubernetes: () => import('../kube/ClustersSection'),
  discovery: () => import('../topology/DiscoverySection'),
  users: () => import('./UsersSection'),
  'api-tokens': () => import('./APITokensSection'),
  imbot: () => import('../imbot/BotsSection'),
  audit: () => import('./AuditSection'),
  about: () => import('./AboutSection'),
};
const preloadSection = (path: string) => {
  void sectionPreloaders[path]?.();
};

/** A grouped list on desktop and a menu on small screens, both linking to the same sections. */
export function SettingsPage() {
  const { t } = useTranslation('settings');
  const { t: tc } = useTranslation();
  const admin = useIsAdmin();
  const sections = settingsSections.filter(section => admin || !section.adminOnly);
  const nav = useRef<HTMLElement>(null);
  const path = useMatch('/settings/:section/*')?.params.section;
  const current = sections.find(section => section.path === path) ?? sections[0];
  useEffect(() => {
    nav.current?.querySelector('[aria-current="page"]')?.scrollIntoView({ block: 'nearest' });
  }, [current.path]);

  return (
    <div className="@container flex h-full flex-col">
      <header className="flex shrink-0 items-center justify-between gap-3 border-b border-line px-[var(--page-gutter)] py-3 @[1024px]:py-4">
        <h1 className="ui-page-heading">{t('title')}</h1>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button className="min-h-11 min-w-0 @[1024px]:hidden">
              <span className="sr-only">{t('categories')} </span>
              <span className="truncate">{t(current.label)}</span>
              <ChevronDown size={15} aria-hidden />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent aria-label={t('categories')} className="w-64">
            {sections.map((section, index) => (
              <Fragment key={section.path}>
                {section.group !== sections[index - 1]?.group && <DropdownMenuLabel className="py-1">{t(`groups.${section.group}`)}</DropdownMenuLabel>}
                <DropdownMenuItem asChild className="min-h-10 aria-[current=page]:font-semibold aria-[current=page]:text-fg">
                  <NavLink to={`/settings/${section.path}`}>
                    {t(section.label)}
                    {section === current && <Check size={15} aria-hidden className="ml-auto" />}
                  </NavLink>
                </DropdownMenuItem>
              </Fragment>
            ))}
          </DropdownMenuContent>
        </DropdownMenu>
      </header>
      <div className="flex min-h-0 flex-1">
        <nav
          ref={nav}
          aria-label={t('categories')}
          className="hidden w-[200px] shrink-0 flex-col gap-0.5 overflow-y-auto overscroll-contain border-r border-line py-4 pl-[calc(var(--page-gutter)-10px)] pr-3 @[1024px]:flex"
        >
          {sections.map((section, index) => (
            <Fragment key={section.path}>
              {section.group !== sections[index - 1]?.group && (
                <span className={cx('px-2.5 pb-1 text-xs font-medium text-dim', index > 0 ? 'pt-4' : 'pt-0.5')}>{t(`groups.${section.group}`)}</span>
              )}
              <NavLink
                to={`/settings/${section.path}`}
                onMouseEnter={() => preloadSection(section.path)}
                onPointerDown={() => preloadSection(section.path)}
                onFocus={() => preloadSection(section.path)}
                className={({ isActive }) => cx(
                  'motion-fast flex min-h-9 shrink-0 items-center rounded-lg border px-2.5 py-1 text-sm transition-colors',
                  isActive ? 'border-line bg-panel font-semibold text-fg shadow-xs' : 'border-transparent text-muted hover:bg-panel hover:text-fg',
                )}
              >
                {t(section.label)}
              </NavLink>
            </Fragment>
          ))}
        </nav>
        <section
          key={current.path}
          aria-label={t(current.label)}
          className="settings-content ui-swap min-w-0 flex-1 overflow-y-auto overscroll-contain px-[var(--page-gutter)] py-[var(--page-inset)] [overflow-wrap:anywhere]"
        >
          <Suspense fallback={<Panel className="max-w-[1120px]"><SkeletonRows rows={4} label={tc('loading')} /></Panel>}>
            <Routes>
              {sections.map(section => <Route key={section.path} path={`${section.path}/*`} element={<section.component />} />)}
              <Route path="*" element={<Navigate to={`/settings/${sections[0].path}`} replace />} />
            </Routes>
          </Suspense>
        </section>
      </div>
    </div>
  );
}
