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
import { useQueryClient } from '@tanstack/react-query';
import { Fragment, memo, Suspense, useCallback, useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, matchPath, NavLink, Outlet, useLocation, useNavigate } from 'react-router';
import { languages, type Language } from '../i18n';
import { ChartWorkspace } from '../ui/chart/ChartWorkspace';
import { useAssistantDock } from '../lib/assistantDock';
import { useLogout, useSystemInfo, type User } from '../lib/session';
import { useConversations } from '../pages/assistant/conversationsQuery';
import { paneFold } from '../pages/assistant/paneFold';
import { Count } from '../ui/Count';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '../ui/DropdownMenu';
import { Monogram } from '../ui/Monogram';
import { Popover, PopoverContent, PopoverTrigger } from '../ui/Popover';
import { Tooltip } from '../ui/Tooltip';
import { AssistantDrawer, AssistantEntry, preloadAssistantDrawer } from './AssistantDrawer';
import { CommandPalette, CommandPaletteTrigger, commandPalette, preloadCommandPalette } from './CommandPalette';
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
import { type NavCountEntry, useNavCounts } from './navApi';
import { isRoutePreloaded, prefetchRouteData, preloadRoute } from './pages';
import { PicusMark } from './PicusMark';
import {
  foldShortcut,
  isMac,
  sidebarFold,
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
    return abnormal > 0 ? { count: abnormal, tone: down > 0 ? 'bad' : 'warn' } : null;
  }
  if (item.key === 'security') {
    const highRisk = counts.high_risk ?? 0;
    if (highRisk > 0) return { count: highRisk, tone: 'bad' };
    const total = counts.total ?? 0;
    return total > 0 ? { count: total, tone: 'warn' } : null;
  }

  return null;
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
    } else if (child.key === 'security') {
      const highRisk = entry.counts.high_risk ?? 0;
      if (highRisk > 0) return { count: highRisk, tone: 'bad' };
      const total = entry.counts.total ?? 0;
      if (total > 0) return { count: total, tone: 'warn' };
    } else if (child.key === 'approvals' && (entry.counts.total ?? 0) > 0) {
      return { count: entry.counts.total!, tone: 'accent' };
    }
  }
  return null;
}

const reducedMotionQuery = '(prefers-reduced-motion: reduce)';
function subscribeReducedMotion(onChange: () => void) {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return () => {};
  const media = window.matchMedia(reducedMotionQuery);
  media.addEventListener('change', onChange);
  return () => media.removeEventListener('change', onChange);
}
const useReducedMotion = () =>
  useSyncExternalStore(
    subscribeReducedMotion,
    () => (typeof window !== 'undefined' && typeof window.matchMedia === 'function' ? window.matchMedia(reducedMotionQuery).matches : false),
    () => false,
  );

function topRouteKey(path: string): string {
  return (path.split(/[?#]/)[0] || '/').split('/')[1] || 'home';
}

// Tracks the top-level module segment entered via View Transition so CSS entrance animations do not replay.
let pendingVt: { key: string; at: number } | null = null;
function markVtNavigation(targetPath: string, currentPathname: string) {
  const key = topRouteKey(targetPath);
  if (key === topRouteKey(currentPathname)) return;
  pendingVt = { key, at: Date.now() };
}

function canAnimateRouteChange(targetPath: string, currentPathname: string, reducedMotion: boolean): boolean {
  if (reducedMotion || targetPath === currentPathname) return false;
  if (typeof document === 'undefined' || typeof document.startViewTransition !== 'function') return false;
  return isRoutePreloaded(targetPath);
}

function usePreloadHandlers(path: string) {
  const queryClient = useQueryClient();
  const hoverTimerRef = useRef<number | undefined>(undefined);
  useEffect(() => () => {
    if (hoverTimerRef.current !== undefined) window.clearTimeout(hoverTimerRef.current);
  }, []);
  const cancelHover = useCallback(() => {
    if (hoverTimerRef.current !== undefined) {
      window.clearTimeout(hoverTimerRef.current);
      hoverTimerRef.current = undefined;
    }
  }, []);
  const onMouseEnter = useCallback(() => {
    preloadRoute(path);
    cancelHover();
    hoverTimerRef.current = window.setTimeout(() => {
      hoverTimerRef.current = undefined;
      prefetchRouteData(queryClient, path);
    }, 80);
  }, [path, queryClient, cancelHover]);
  const onFocus = useCallback(() => {
    preloadRoute(path);
    prefetchRouteData(queryClient, path);
  }, [path, queryClient]);
  const onPointerDown = useCallback(() => {
    cancelHover();
    preloadRoute(path);
    prefetchRouteData(queryClient, path);
  }, [path, queryClient, cancelHover]);
  return { onMouseEnter, onMouseLeave: cancelHover, onFocus, onPointerDown };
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

function NavEntry({ item, pathname, folded, entry, compact = false }: {
  item: NavItem;
  pathname: string;
  folded: boolean;
  entry?: NavCountEntry;
  compact?: boolean;
}) {
  const { t } = useTranslation();
  const reducedMotion = useReducedMotion();
  const preload = usePreloadHandlers(item.path);
  const label = t(item.labelKey);
  const badge = resolveItemBadge(item, entry, t('overview.states.error'));
  const absent = compact && entry?.state === 'absent';
  const useVt = canAnimateRouteChange(item.path, pathname, reducedMotion);

  return (
    <Tooltip side="right" sideOffset={14} disabled={!folded} content={label}>
      <Link
        to={item.path}
        viewTransition={useVt}
        {...preload}
        onClick={() => { if (useVt) markVtNavigation(item.path, pathname); }}
        aria-current={matchesNavPath(item, pathname) ? 'page' : undefined}
        className={absent ? 'nav-link text-dim' : 'nav-link'}
      >
        <item.icon size={compact ? 15 : 17} strokeWidth={1.8} aria-hidden />
        <span className="nav-copy truncate">{label}</span>
        <BadgeView badge={badge} folded={folded} />
      </Link>
    </Tooltip>
  );
}

function UntitledConversation() {
  const { t } = useTranslation('assistant');
  return t('newConversation');
}

function AssistantConversations({ pathname, label, reducedMotion }: { pathname: string; label: string; reducedMotion: boolean }) {
  const { t } = useTranslation();
  const conversations = useConversations(3);
  const assistantPreload = usePreloadHandlers('/assistant');
  const useAssistantVt = canAnimateRouteChange('/assistant', pathname, reducedMotion);
  return (
    <>
      {(conversations.data?.items ?? []).slice(0, 3).map(conv => {
        const convPath = `/assistant/${conv.id}`;
        const useConvVt = canAnimateRouteChange(convPath, pathname, reducedMotion);
        return (
          <NavLink
            key={conv.id}
            to={convPath}
            viewTransition={useConvVt}
            {...assistantPreload}
            onClick={() => { if (useConvVt) markVtNavigation(convPath, pathname); }}
            className="nav-link"
          >
            <MessageSquare size={14} strokeWidth={1.8} aria-hidden />
            <span className="truncate">{conv.title || <Suspense fallback={label}><UntitledConversation /></Suspense>}</span>
          </NavLink>
        );
      })}
      <Link
        to="/assistant"
        viewTransition={useAssistantVt}
        {...assistantPreload}
        onClick={() => {
          if (useAssistantVt) markVtNavigation('/assistant', pathname);
          paneFold.open();
        }}
        className="nav-link"
      >
        <List size={15} aria-hidden />
        <span className="truncate">{t('navGroup.allConversations')}</span>
      </Link>
    </>
  );
}

function GroupNavEntry({ item, pathname, user, folded, expanded, countsMap, onToggle }: {
  item: NavItem;
  pathname: string;
  user: User;
  folded: boolean;
  expanded: boolean;
  countsMap: Record<string, NavCountEntry>;
  onToggle: () => void;
}) {
  const { t } = useTranslation();
  const reducedMotion = useReducedMotion();
  const preload = usePreloadHandlers(item.path);
  const [popoverOpen, setPopoverOpen] = useState(false);
  const isAssistant = item.group === 'assistant';
  const visibleChildren = (item.children ?? []).filter(child => canAccessItem(child, user.role));
  const sidebarChildren = visibleChildren.filter(child => !child.sidebarHidden);
  const label = t(item.labelKey);
  const inGroup = matchesNavPath(item, pathname) || visibleChildren.some(child => matchesNavPath(child, pathname));
  const current = pathname === item.path;
  const attention = !expanded || folded ? resolveGroupAttention(visibleChildren, countsMap) : null;
  const useVt = canAnimateRouteChange(item.path, pathname, reducedMotion);

  useEffect(() => { setPopoverOpen(false); }, [pathname, folded]);

  // Both the expanded tree and the rail popover expose the same destinations and badges.
  const children = (
    <div className="nav-children">
      {isAssistant ? (
        <AssistantConversations pathname={pathname} label={label} reducedMotion={reducedMotion} />
      ) : sidebarChildren.map(child => (
        <NavEntry key={child.key} item={child} pathname={pathname} folded={false} entry={countsMap[child.key]} compact />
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
              viewTransition={useVt}
              {...preload}
              onClick={() => { if (useVt) markVtNavigation(item.path, pathname); }}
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
          viewTransition={useVt}
          {...preload}
          onClick={() => { if (useVt) markVtNavigation(item.path, pathname); }}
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

const passwordNoticeDismissKey = (userId: number) => `picus.initialPasswordNotice.dismissed:${userId}`;

function isPasswordNoticeDismissed(userId: number): boolean {
  try {
    return typeof sessionStorage !== 'undefined' && sessionStorage.getItem(passwordNoticeDismissKey(userId)) === '1';
  } catch (error) {
    console.warn('Unable to read initial password notice state', error);
    return false;
  }
}

const SidebarContent = memo(function SidebarContent({ user, pathname, foldable = false, showPasswordDot = false }: {
  user: User;
  pathname: string;
  foldable?: boolean;
  showPasswordDot?: boolean;
}) {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const info = useSystemInfo();
  const logout = useLogout();
  const countsQuery = useNavCounts();
  const activeGroup = groupOfPath(pathname);
  // Default to accordion expansion for the active route group, keeping manual toggles as overrides.
  const [groupOverrides, setGroupOverrides] = useState<Partial<Record<NavGroupKey, boolean>>>({});
  const isGroupExpanded = (group: NavGroupKey) => groupOverrides[group] ?? group === activeGroup;
  const activeExpanded = activeGroup ? isGroupExpanded(activeGroup) : false;
  const scrollRef = useRef<HTMLDivElement>(null);
  const folded = useSidebarFolded() && foldable;
  const role = t(`roles.${user.role}`);
  const name = user.display_name || user.username;
  const countsMap = countsQuery.data?.items ?? {};

  useEffect(() => {
    if (!activeGroup) return;
    setGroupOverrides(prev => {
      if (prev[activeGroup] !== false) return prev;
      const next = { ...prev };
      delete next[activeGroup];
      return next;
    });
  }, [activeGroup]);

  const toggleGroup = (group: NavGroupKey) => {
    setGroupOverrides(prev => {
      const current = prev[group] ?? group === activeGroup;
      return { ...prev, [group]: !current };
    });
  };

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
              <GroupNavEntry item={item} pathname={pathname} user={user} folded={folded}
                expanded={isGroupExpanded(item.group)} countsMap={countsMap}
                onToggle={() => toggleGroup(item.group as NavGroupKey)} />
            ) : (
              <NavEntry item={item} pathname={pathname} folded={folded} entry={countsMap[item.key]} />
            )}
          </Fragment>
        ))}
      </div>
      <div className="nav-footer">
        <NavEntry item={settingsNavItem} pathname={pathname} folded={folded} entry={countsMap[settingsNavItem.key]} />
        <DropdownMenu>
          <Tooltip side="right" sideOffset={14} disabled={!folded} content={name}>
            <DropdownMenuTrigger
              aria-label={showPasswordDot ? `${t('userMenu.label')} (${t('initialPasswordBanner.text')})` : t('userMenu.label')}
              className="nav-profile"
            >
              <span className="relative shrink-0">
                <Monogram name={name} round className="!size-8" />
                {showPasswordDot && (
                  <span
                    title={t('initialPasswordBanner.text')}
                    aria-hidden
                    className="absolute -right-0.5 -top-0.5 size-2 rounded-full bg-warn ring-2 ring-sidebar"
                  />
                )}
              </span>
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
});

/**
 * The sidebar on a narrow window: a top bar with the menu button, quick search button, and drawer sidebar.
 */
function NarrowBar({ user, pathname, showPasswordDot }: { user: User; pathname: string; showPasswordDot: boolean }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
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
          onMouseEnter={preloadCommandPalette}
          onFocus={preloadCommandPalette}
          onPointerDown={preloadCommandPalette}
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
            <SidebarContent user={user} pathname={pathname} showPasswordDot={showPasswordDot} />
          </nav>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

/** The console frame: the sidebar (or its folded rail) on the left, the current page in the middle, the assistant drawer on the right when open. */
export function AppShell({ user }: { user: User }) {
  const { t } = useTranslation(['common', 'ui']);
  const site = useSystemInfo().data?.site.name.trim();
  const narrow = useNarrow();
  const folded = useSidebarFolded();
  useFoldShortcut(!narrow);
  const { pathname, search } = useLocation();
  const reportDetail = Boolean(matchPath('/reports/:id', pathname) || matchPath('/reports/:id/v/:version', pathname));
  const content = useRef<HTMLElement>(null);
  const [passwordNoticeDismissed, setPasswordNoticeDismissed] = useState(() => isPasswordNoticeDismissed(user.id));
  useEffect(() => {
    setPasswordNoticeDismissed(isPasswordNoticeDismissed(user.id));
  }, [user.id]);
  const dismissPasswordNotice = () => {
    setPasswordNoticeDismissed(true);
    try {
      sessionStorage.setItem(passwordNoticeDismissKey(user.id), '1');
    } catch (error) {
      console.warn('Unable to persist initial password notice dismissal', error);
    }
  };
  const showPasswordBanner = Boolean(user.initial_password && !passwordNoticeDismissed);
  const showPasswordDot = Boolean(user.initial_password && passwordNoticeDismissed);
  // Key by top-level module segment so sub-route transitions keep shared layouts and ChartWorkspace mounted.
  const routeKey = topRouteKey(pathname);
  const resetKey = `${pathname}${search}`;
  const previousPath = useRef(pathname);
  const previousRouteKey = useRef(routeKey);
  const suppressEnterRef = useRef(false);
  if (previousRouteKey.current !== routeKey) {
    previousRouteKey.current = routeKey;
    suppressEnterRef.current = Boolean(pendingVt && pendingVt.key === routeKey && Date.now() - pendingVt.at < 2000);
    pendingVt = null;
  }
  const suppressEnter = suppressEnterRef.current;

  // Low-priority idle warmup for frequent routes, assistant drawer, and ECharts base modules.
  useEffect(() => {
    const conn = (navigator as Navigator & { connection?: { saveData?: boolean; effectiveType?: string } }).connection;
    if (conn?.saveData || conn?.effectiveType === '2g' || conn?.effectiveType === 'slow-2g') return;
    let cancelled = false;
    let timer: number | undefined;
    let idleId: number | undefined;
    const tasks: (() => void)[] = [
      () => preloadRoute('/incidents'),
      () => preloadRoute('/reports'),
      () => preloadRoute('/services'),
      () => preloadRoute('/topology'),
      () => preloadAssistantDrawer(),
      () => {
        void import('../ui/chart/echartsCore')
          .then(m => (m as { preloadEChartsBase?: () => unknown }).preloadEChartsBase?.())
          .catch(() => {});
      },
    ];
    const schedule = (fn: () => void, delayMs: number) => {
      timer = window.setTimeout(() => {
        if (cancelled) return;
        if (typeof window.requestIdleCallback === 'function') {
          idleId = window.requestIdleCallback(() => { if (!cancelled) fn(); }, { timeout: 2500 });
        } else {
          fn();
        }
      }, delayMs);
    };
    const runNext = (index: number) => {
      if (cancelled || index >= tasks.length) return;
      schedule(() => {
        tasks[index]();
        runNext(index + 1);
      }, index === 0 ? 1000 : 160);
    };
    runNext(0);
    return () => {
      cancelled = true;
      if (timer !== undefined) window.clearTimeout(timer);
      if (idleId !== undefined && typeof window.cancelIdleCallback === 'function') window.cancelIdleCallback(idleId);
    };
  }, []);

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
    const changed = previousPath.current !== pathname;
    previousPath.current = pathname;
    if (reportDetail) window.scrollTo(0, 0);
    else if (changed && !returningToRow) content.current?.scrollTo(0, 0);
  }, [pathname, reportDetail, returningToRow]);

  // The print view owns the viewport. The page animation would otherwise contain its fixed overlay.
  if (reportDetail && new URLSearchParams(search).get('print') === '1') {
    return <ErrorBoundary resetKey={resetKey}><Outlet /></ErrorBoundary>;
  }

  return (
    <div className={`shell-enter flex ${reportDetail ? 'min-h-full print:block' : 'h-full'}`}>
      {!narrow && (
        <nav aria-label={t('nav.label')} data-folded={folded || undefined} className={`workspace-nav ${reportDetail ? 'sticky top-0 h-dvh self-start print:hidden' : ''}`}>
          <SidebarContent user={user} pathname={pathname} foldable showPasswordDot={showPasswordDot} />
        </nav>
      )}
      <div className={`flex min-w-0 flex-1 flex-col ${reportDetail ? 'print:block' : ''}`}>
        {narrow && <NarrowBar user={user} pathname={pathname} showPasswordDot={showPasswordDot} />}
        {site && (
          <div className="flex shrink-0 items-center gap-2 bg-accent-soft px-(--page-gutter) py-1.5 text-[13px] font-semibold leading-5 text-accent-text print:hidden">
            <MapPin size={15} aria-hidden className="shrink-0" />
            <span className="truncate" title={site}>{site}</span>
          </div>
        )}
        {showPasswordBanner && (
          <div role="status" className="nav-password-notice print:hidden">
            <TriangleAlert size={14} aria-hidden className="shrink-0 text-warn" />
            <span>{t('initialPasswordBanner.text')}</span>
            <Link to="/settings/account" className="font-semibold text-fg underline underline-offset-4 hover:text-accent-text">
              {t('initialPasswordBanner.action')}
            </Link>
            <button
              type="button"
              onClick={dismissPasswordNotice}
              aria-label={t('ui:dialog.close')}
              className="ui-dismiss ml-auto !size-6 text-muted hover:text-fg"
            >
              <X size={14} aria-hidden />
            </button>
          </div>
        )}
        {/* Keep the desktop gutter stable so scrolling and non-scrolling pages share one content width. */}
        <main ref={content} className={reportDetail ? 'app-page-stage min-w-0 flex-1' : 'app-page-stage ui-scroll min-h-0 min-w-0 flex-1 overflow-y-auto md:[scrollbar-gutter:stable]'}>
          <div
            key={routeKey}
            data-vt-nav={suppressEnter ? '' : undefined}
            className={`${suppressEnter ? '' : 'page-enter '}${reportDetail ? 'print:animate-none' : 'h-full'}`}
          >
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
