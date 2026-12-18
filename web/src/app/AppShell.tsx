import * as Dialog from '@radix-ui/react-dialog';
import {
  ChevronRight,
  ChevronsUpDown,
  List,
  LogOut,
  MapPin,
  Menu,
  MessageSquare,
  PanelLeftClose,
  PanelLeftOpen,
  Search,
  TriangleAlert,
  UserRound,
  X,
} from 'lucide-react';
import { Fragment, Suspense, useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, matchPath, NavLink, Outlet, useLocation, useNavigate } from 'react-router';
import { languages, type Language } from '../i18n';
import { ChartWorkspace } from '../ui/chart/ChartWorkspace';
import { useAssistantDock } from '../lib/assistantDock';
import { useLogout, useSystemInfo, type User } from '../lib/session';
import { useConversations } from '../pages/assistant/api';
import { paneFold } from '../pages/assistant/ConversationPane';
import {
  Count,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
  Monogram,
  Popover,
  PopoverContent,
  PopoverTrigger,
  Tooltip,
} from '../ui';
import { AssistantDrawer, AssistantEntry } from './AssistantDrawer';
import { CommandPalette, CommandPaletteTrigger, commandPalette } from './CommandPalette';
import { ErrorBoundary } from './ErrorBoundary';
import {
  canAccessItem,
  groupOfPath,
  matchesNavPath,
  primaryNavItems,
  settingsNavItem,
  type NavGroupKey,
  type NavItem,
} from './nav';
import { countTotalOf, useNavCounts, type NavCountEntry } from './navApi';
import { preloadRoute } from './pages';
import { PicusMark } from './PicusMark';
import {
  foldShortcut,
  isMac,
  navGroups,
  sidebarFold,
  useExpandedGroups,
  useFoldShortcut,
  useSidebarFolded,
} from './sidebarFold';
import { ThemeToggle } from './ThemeToggle';
import './navigation.css';

type BadgeTone = 'bad' | 'warn' | 'accent' | 'muted';

interface ResolvedBadge {
  count?: number;
  tone: BadgeTone;
  dotOnly?: boolean;
  label?: string;
}

function resolveItemBadge(
  item: NavItem,
  entry: NavCountEntry | undefined,
  errorLabel: string,
): ResolvedBadge | null {
  if (!entry) return null;
  if (entry.state === 'error') {
    return { tone: 'bad', dotOnly: true, label: errorLabel };
  }
  if (entry.state !== 'ok' || !entry.counts) return null;

  const counts = entry.counts;
  if (item.key === 'incidents') {
    const total = counts.total ?? 0;
    return total > 0 ? { count: total, tone: 'bad' } : null;
  }
  if (item.key === 'approvals') {
    const total = counts.total ?? 0;
    return total > 0 ? { count: total, tone: 'accent' } : null;
  }
  if (item.key === 'services') {
    const down = counts.down ?? 0;
    const affected = counts.affected ?? 0;
    const abnormal = down + affected;
    if (abnormal > 0) return { count: abnormal, tone: down > 0 ? 'bad' : 'warn' };
    const total = counts.total ?? 0;
    return total > 0 ? { count: total, tone: 'muted' } : null;
  }
  if (item.key === 'security') {
    const highRisk = counts.high_risk ?? 0;
    if (highRisk > 0) return { count: highRisk, tone: 'bad' };
    const total = counts.total ?? 0;
    return total > 0 ? { count: total, tone: 'muted' } : null;
  }

  const total = countTotalOf(item.key, entry);
  return total ? { count: total, tone: 'muted' } : null;
}

function resolveGroupAttention(
  children: NavItem[] | undefined,
  countsMap: Record<string, NavCountEntry>,
): { count: number; tone: Exclude<BadgeTone, 'muted'> } | null {
  if (!children) return null;
  for (const child of children) {
    const entry = countsMap[child.key];
    if (!entry || entry.state !== 'ok' || !entry.counts) continue;
    if (child.key === 'services') {
      const abnormal = (entry.counts.down ?? 0) + (entry.counts.affected ?? 0);
      if (abnormal > 0) return { count: abnormal, tone: (entry.counts.down ?? 0) > 0 ? 'bad' : 'warn' };
    } else if (child.key === 'security' && (entry.counts.high_risk ?? 0) > 0) {
      return { count: entry.counts.high_risk!, tone: 'bad' };
    } else if (child.key === 'approvals' && (entry.counts.total ?? 0) > 0) {
      return { count: entry.counts.total!, tone: 'accent' };
    }
  }
  return null;
}

function canAnimateRouteChange(targetPath: string, currentPathname: string): boolean {
  if (targetPath === currentPathname) return false;
  if (typeof window === 'undefined' || typeof document === 'undefined' || typeof document.startViewTransition !== 'function') {
    return false;
  }
  return !window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
}

function BadgeView({ badge, folded = false }: { badge: ResolvedBadge | null; folded?: boolean }) {
  if (!badge || (folded && badge.tone === 'muted')) return null;
  return (
    <span className="nav-count" data-tone={badge.tone} data-dot={badge.dotOnly || folded || undefined}
      aria-label={badge.label} title={badge.label}>
      {!folded && badge.count != null && <Count value={badge.count} />}
    </span>
  );
}

function NavEntry({ item, folded, entry, compact = false }: {
  item: NavItem;
  folded: boolean;
  entry?: NavCountEntry;
  compact?: boolean;
}) {
  const { t } = useTranslation();
  const { pathname } = useLocation();
  const label = t(item.labelKey);
  const badge = resolveItemBadge(item, entry, t('overview.states.error'));
  const absent = compact && entry?.state === 'absent';

  return (
    <Tooltip side="right" sideOffset={14} disabled={!folded} content={label}>
      <Link
        to={item.path}
        viewTransition={canAnimateRouteChange(item.path, pathname)}
        onMouseEnter={() => preloadRoute(item.path)}
        onFocus={() => preloadRoute(item.path)}
        aria-current={matchesNavPath(item, pathname) ? 'page' : undefined}
        className={absent ? 'nav-link text-dim' : 'nav-link'}
      >
        <item.icon size={compact ? 15 : 17} strokeWidth={1.8} aria-hidden />
        <span className="nav-copy truncate">{label}</span>
        <BadgeView key={item.key === 'devices' ? badge?.count : undefined} badge={badge} folded={folded} />
      </Link>
    </Tooltip>
  );
}

function UntitledConversation() {
  const { t } = useTranslation('assistant');
  return t('newConversation');
}

function GroupNavEntry({ item, user, folded, expanded, countsMap, onToggle }: {
  item: NavItem;
  user: User;
  folded: boolean;
  expanded: boolean;
  countsMap: Record<string, NavCountEntry>;
  onToggle: () => void;
}) {
  const { t } = useTranslation();
  const { pathname } = useLocation();
  const [popoverOpen, setPopoverOpen] = useState(false);
  const isAssistant = item.group === 'assistant';
  const visibleChildren = (item.children ?? []).filter(child => canAccessItem(child, user.role));
  const sidebarChildren = visibleChildren.filter(child => !child.sidebarHidden);
  const conversations = useConversations(5, isAssistant);
  const label = t(item.labelKey);
  const inGroup = matchesNavPath(item, pathname) || visibleChildren.some(child => matchesNavPath(child, pathname));
  const current = pathname === item.path;
  const attention = !expanded || folded ? resolveGroupAttention(visibleChildren, countsMap) : null;

  useEffect(() => { setPopoverOpen(false); }, [pathname, folded]);

  // Both the expanded tree and the rail popover expose the same destinations and badges.
  const children = (
    <div className="nav-children">
      {isAssistant ? <>
        {(conversations.data?.items ?? []).map(conv => {
          const convPath = `/assistant/${conv.id}`;
          return (
            <NavLink
              key={conv.id}
              to={convPath}
              viewTransition={canAnimateRouteChange(convPath, pathname)}
              onMouseEnter={() => preloadRoute('/assistant')}
              onFocus={() => preloadRoute('/assistant')}
              className="nav-link"
            >
              <MessageSquare size={14} strokeWidth={1.8} aria-hidden />
              <span className="truncate">{conv.title || <Suspense fallback={label}><UntitledConversation /></Suspense>}</span>
            </NavLink>
          );
        })}
        <Link
          to="/assistant"
          viewTransition={canAnimateRouteChange('/assistant', pathname)}
          onMouseEnter={() => preloadRoute('/assistant')}
          onFocus={() => preloadRoute('/assistant')}
          onClick={() => paneFold.open()}
          className="nav-link"
        >
          <List size={15} aria-hidden />
          <span className="truncate">{t('navGroup.allConversations')}</span>
          {(conversations.data?.total ?? 0) > 0 && (
            <span className="nav-count">{conversations.data?.total}</span>
          )}
        </Link>
      </> : sidebarChildren.map(child => (
        <NavEntry key={child.key} item={child} folded={false} entry={countsMap[child.key]} compact />
      ))}
    </div>
  );

  if (folded) {
    return (
      <Popover open={popoverOpen} onOpenChange={setPopoverOpen}>
        <Tooltip side="right" sideOffset={14} disabled={popoverOpen} content={label}>
          <span className="block">
            <PopoverTrigger asChild>
              <button type="button" aria-label={label} className="nav-link" data-active={inGroup || undefined}>
                <item.icon size={17} strokeWidth={1.8} aria-hidden />
                <BadgeView badge={attention} folded />
              </button>
            </PopoverTrigger>
          </span>
        </Tooltip>
        <PopoverContent side="right" sideOffset={14} align="start" className="nav-popover"
          aria-label={label} onClick={event => {
            if ((event.target as Element).closest('a')) setPopoverOpen(false);
          }}>
          <div className="nav-popover-title">
            <strong>{label}</strong>
            <Link
              to={item.path}
              viewTransition={canAnimateRouteChange(item.path, pathname)}
              onMouseEnter={() => preloadRoute(item.path)}
              onFocus={() => preloadRoute(item.path)}
            >
              {isAssistant ? t('navGroup.openAssistant') : t('navGroup.overview')}
            </Link>
          </div>
          {children}
        </PopoverContent>
      </Popover>
    );
  }

  return (
    <div>
      <div className="nav-group" data-active={current || (inGroup && !expanded) || undefined} data-ancestor={inGroup || undefined}>
        <NavLink
          to={item.path}
          end
          viewTransition={canAnimateRouteChange(item.path, pathname)}
          onMouseEnter={() => preloadRoute(item.path)}
          onFocus={() => preloadRoute(item.path)}
          className="nav-link"
        >
          <item.icon size={17} strokeWidth={1.8} aria-hidden />
          <span className="truncate">{label}</span>
          <BadgeView badge={attention} />
        </NavLink>
        <button type="button" aria-expanded={expanded}
          aria-label={expanded ? t('navGroup.collapse', { name: label }) : t('navGroup.expand', { name: label })}
          onClick={onToggle} className="nav-expand">
          <ChevronRight size={15} aria-hidden />
        </button>
      </div>
      <div className="chat-fold" data-open={expanded || undefined} inert={!expanded}>
        <div className="min-h-0 overflow-hidden">{children}</div>
      </div>
    </div>
  );
}

// Below Tailwind's `md` the sidebar leaves the page too little room: it becomes a drawer behind a button in a top bar.
const narrowQuery = '(width < 48rem)';
function subscribeNarrow(onChange: () => void) {
  const media = window.matchMedia(narrowQuery);
  media.addEventListener('change', onChange);
  return () => media.removeEventListener('change', onChange);
}
// A server render (no window) lays out the wide sidebar.
const useNarrow = () => useSyncExternalStore(subscribeNarrow, () => window.matchMedia(narrowQuery).matches, () => false);

/** The bird stays centred on the folded rail; hovering or focusing it reveals the expand action. */
function SidebarHead({ foldable, folded }: { foldable: boolean; folded: boolean }) {
  const { t } = useTranslation(['common', 'ui']);
  const label = folded ? t('nav.expand') : t('nav.collapse');
  return (
    <div className="nav-brand">
      <PicusMark size={29} />
      <span className="nav-copy">Picus</span>
      {foldable ? (
        <Tooltip side="right" sideOffset={14} content={
          <span className="flex items-center gap-2">{label}<kbd>{isMac ? '⌘B' : 'Ctrl+B'}</kbd></span>
        }>
          <button type="button" aria-label={label} aria-expanded={!folded} aria-keyshortcuts={foldShortcut}
            onClick={sidebarFold.toggle} className="nav-fold">
            {folded ? <PanelLeftOpen size={18} aria-hidden /> : <PanelLeftClose size={18} aria-hidden />}
          </button>
        </Tooltip>
      ) : (
        <Dialog.Close className="nav-fold" aria-label={t('ui:dialog.close')}><X size={19} aria-hidden /></Dialog.Close>
      )}
    </div>
  );
}

function SidebarContent({ user, foldable = false }: { user: User; foldable?: boolean }) {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const info = useSystemInfo();
  const logout = useLogout();
  const countsQuery = useNavCounts();
  const expandedGroups = useExpandedGroups();
  const activeGroup = groupOfPath(pathname);
  const activeExpanded = activeGroup && expandedGroups[activeGroup];
  const scrollRef = useRef<HTMLDivElement>(null);
  const folded = useSidebarFolded() && foldable;
  const role = t(`roles.${user.role}`);
  const name = user.display_name || user.username;
  const countsMap = countsQuery.data?.items ?? {};

  useEffect(() => {
    if (activeGroup) navGroups.ensureExpanded(activeGroup);
  }, [pathname, activeGroup]);

  useEffect(() => {
    const root = scrollRef.current;
    const current = root?.querySelector('[aria-current="page"]');
    if (!root || !current) return;
    // Read visibility after layout. Scrolling an already visible link forces layout during mount.
    const observer = new IntersectionObserver(([entry]) => {
      observer.disconnect();
      if (entry.intersectionRatio < 1) current.scrollIntoView({ block: 'nearest' });
    }, { root, threshold: 1 });
    observer.observe(current);
    return () => observer.disconnect();
  }, [pathname, activeExpanded, folded]);

  return (
    <>
      <SidebarHead foldable={foldable} folded={folded} />
      <div className="nav-tools">
        <CommandPaletteTrigger folded={folded} />
        <AssistantEntry folded={folded} />
      </div>
      <div ref={scrollRef} className="nav-scroll">
        {primaryNavItems.filter(item => canAccessItem(item, user.role)).map(item => (
          <Fragment key={item.key}>
            {item.key === 'home' && <h2>{t('nav.workspace')}</h2>}
            {item.key === 'observe' && <h2>{t('nav.tools')}</h2>}
            {item.group ? (
              <GroupNavEntry item={item} user={user} folded={folded}
                expanded={expandedGroups[item.group]} countsMap={countsMap}
                onToggle={() => navGroups.toggle(item.group as NavGroupKey)} />
            ) : (
              <NavEntry item={item} folded={folded} entry={countsMap[item.key]} />
            )}
          </Fragment>
        ))}
      </div>
      <div className="nav-footer">
        <NavEntry item={settingsNavItem} folded={folded} entry={countsMap[settingsNavItem.key]} />
        <DropdownMenu>
          <Tooltip side="right" sideOffset={14} disabled={!folded} content={name}>
            <DropdownMenuTrigger aria-label={t('userMenu.label')} className="nav-profile">
              <Monogram name={name} round className="!size-8" />
              <span className="nav-copy min-w-0 flex-1 text-left">
                <strong className="block truncate">{name}</strong>
                <span className="block truncate text-xs text-dim">{role}</span>
              </span>
              <ChevronsUpDown size={15} aria-hidden className="nav-copy shrink-0 text-dim" />
            </DropdownMenuTrigger>
          </Tooltip>
          <DropdownMenuContent align={folded ? 'end' : 'start'} side={folded ? 'right' : 'top'}
            sideOffset={folded ? 14 : 6} className="nav-account-menu">
            <DropdownMenuLabel>
              <strong className="block truncate text-sm text-fg">{name}</strong>
              <span className="block truncate">{role}</span>
            </DropdownMenuLabel>
            <DropdownMenuItem onSelect={() => navigate('/settings/account')}>
              <UserRound size={15} aria-hidden />{t('userMenu.account')}
            </DropdownMenuItem>
            <ThemeToggle />
            <DropdownMenuSeparator />
            <DropdownMenuLabel>{t('userMenu.language')}</DropdownMenuLabel>
            <DropdownMenuRadioGroup value={i18n.resolvedLanguage} onValueChange={code => void i18n.changeLanguage(code as Language)}>
              {languages.map(language => (
                <DropdownMenuRadioItem key={language.code} value={language.code}>{language.name}</DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={() => logout.mutate()} disabled={logout.isPending}>
              <LogOut size={15} aria-hidden />{t('logout')}
            </DropdownMenuItem>
            {info.data && <DropdownMenuLabel className="truncate">Picus {info.data.version}</DropdownMenuLabel>}
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </>
  );
}

/**
 * The sidebar on a narrow window: a top bar with the menu button, quick search button, and drawer sidebar.
 */
function NarrowBar({ user }: { user: User }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const { pathname } = useLocation();
  const { open: assistantOpen } = useAssistantDock();
  const assistantOpenRef = useRef(assistantOpen);
  assistantOpenRef.current = assistantOpen;
  useEffect(() => setOpen(false), [pathname]);
  useEffect(() => {
    if (assistantOpen) setOpen(false);
  }, [assistantOpen]);

  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <header className="nav-mobile print:hidden">
        <Dialog.Trigger
          data-nav-trigger
          aria-label={t('nav.open')}
          className="nav-fold"
        >
          <Menu size={18} strokeWidth={1.8} aria-hidden />
        </Dialog.Trigger>
        <PicusMark size={24} />
        <strong className="mr-auto text-lg">Picus</strong>
        <button
          type="button"
          aria-label={t('commandPalette.trigger')}
          onClick={commandPalette.open}
          className="nav-fold"
        >
          <Search size={18} aria-hidden />
        </button>
        <AssistantEntry folded />
      </header>
      <Dialog.Portal>
        <Dialog.Overlay className="ui-overlay fixed inset-0 z-50 bg-scrim" />
        <Dialog.Content
          aria-describedby={undefined}
          data-quiet-focus
          onOpenAutoFocus={event => {
            const panel = event.currentTarget as HTMLElement;
            event.preventDefault();
            (panel.querySelector<HTMLElement>('[aria-current="page"]') ?? panel).focus({ preventScroll: true });
          }}
          onCloseAutoFocus={event => {
            if (assistantOpenRef.current) event.preventDefault();
          }}
          onClick={event => {
            if ((event.target as Element).closest('a, [data-assistant-trigger]')) setOpen(false);
          }}
          className="ui-drawer ui-drawer-left fixed inset-y-0 left-0 z-50 h-dvh max-w-[85vw] text-fg shadow-modal outline-none workspace-nav"
        >
          <Dialog.Title className="sr-only">{t('nav.label')}</Dialog.Title>
          <nav aria-label={t('nav.label')} className="flex min-h-0 flex-1 flex-col">
            <SidebarContent user={user} />
          </nav>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

/** The console frame: the sidebar (or its folded rail) on the left, the current page in the middle, the assistant drawer on the right when open. */
export function AppShell({ user }: { user: User }) {
  const { t } = useTranslation();
  const site = useSystemInfo().data?.site.name.trim();
  const narrow = useNarrow();
  const folded = useSidebarFolded();
  useFoldShortcut(!narrow);
  const { pathname, search } = useLocation();
  const section = pathname.split('/')[1];
  const reportDetail = Boolean(matchPath('/reports/:id', pathname) || matchPath('/reports/:id/v/:version', pathname));
  const content = useRef<HTMLElement>(null);
  // Skill URLs select a drawer over the same list. Keep the trigger in view on return,
  // and avoid restarting the page transition when only the skill drawer state changes.
  const routeKey = section === 'skills' ? '/skills' : pathname;
  const resetKey = `${pathname}${search}`;
  const previousPath = useRef(routeKey);
  useEffect(() => {
    if (!site) return;
    const title = document.title;
    document.title = `${site} · ${title}`;
    return () => { document.title = title; };
  }, [site]);

  // A selected home row restores its own position. Filters and same-page anchors keep the current scroll.
  const returningToRow = pathname === '/' && new URLSearchParams(search).has('incident');
  useLayoutEffect(() => {
    // A fresh main already starts at the top. Only reset a reused scroller on navigation.
    const changed = previousPath.current !== routeKey;
    previousPath.current = routeKey;
    if (reportDetail) window.scrollTo(0, 0);
    else if (changed && !returningToRow) content.current?.scrollTo(0, 0);
  }, [routeKey, reportDetail, returningToRow]);

  // The print view owns the viewport. The page animation would otherwise contain its fixed overlay.
  if (reportDetail && new URLSearchParams(search).get('print') === '1') {
    return <ErrorBoundary resetKey={resetKey}><Outlet /></ErrorBoundary>;
  }

  return (
    <div className={`shell-enter flex ${reportDetail ? 'min-h-full print:block' : 'h-full'}`}>
      {!narrow && (
        <nav aria-label={t('nav.label')} data-folded={folded || undefined} className={`workspace-nav ${reportDetail ? 'sticky top-0 h-dvh self-start print:hidden' : ''}`}>
          <SidebarContent user={user} foldable />
        </nav>
      )}
      <div className={`flex min-w-0 flex-1 flex-col ${reportDetail ? 'print:block' : ''}`}>
        {narrow && <NarrowBar user={user} />}
        {site && (
          <div className="flex shrink-0 items-center gap-2 bg-accent-soft px-(--page-gutter) py-1.5 text-[13px] font-semibold leading-5 text-accent-text print:hidden">
            <MapPin size={15} aria-hidden className="shrink-0" />
            <span className="truncate" title={site}>{site}</span>
          </div>
        )}
        {user.initial_password && (
          <div role="status" className="nav-password-notice print:hidden">
            <TriangleAlert size={14} aria-hidden className="shrink-0 text-warn" />
            <span className="text-warn">{t('initialPasswordBanner.text')}</span>
            <Link to="/settings/account" className="font-semibold underline underline-offset-4 hover:text-fg">
              {t('initialPasswordBanner.action')}
            </Link>
          </div>
        )}
        {/* The gutter is kept, so a page that scrolls and one that does not are laid out to the same width. */}
        <main ref={content} className={reportDetail ? 'app-page-stage min-w-0 flex-1' : 'app-page-stage min-h-0 min-w-0 flex-1 overflow-y-auto [scrollbar-gutter:stable]'}>
          <div key={routeKey} className={reportDetail ? 'page-enter print:animate-none' : 'page-enter h-full'}>
            <ErrorBoundary resetKey={resetKey}>
              <ChartWorkspace scope={pathname}><Outlet /></ChartWorkspace>
            </ErrorBoundary>
          </div>
        </main>
      </div>
      <AssistantDrawer documentScroll={reportDetail} />
      <CommandPalette user={user} />
    </div>
  );
}
