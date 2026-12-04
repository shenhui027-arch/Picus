import * as Dialog from '@radix-ui/react-dialog';
import {
  ChevronRight,
  ChevronsUpDown,
  List,
  Menu,
  PanelLeftClose,
  PanelLeftOpen,
  Search,
  TriangleAlert,
} from 'lucide-react';
import { useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, matchPath, NavLink, Outlet, useLocation, useNavigate } from 'react-router';
import { languages, type Language } from '../i18n';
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
import { PicusMark } from './PicusMark';
import {
  foldShortcut,
  isMac,
  navGroups,
  searchShortcut,
  sidebarFold,
  useExpandedGroups,
  useFoldShortcut,
  useSidebarFolded,
} from './sidebarFold';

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

function badgePillClass(tone: BadgeTone): string {
  switch (tone) {
    case 'bad':
      return 'rounded-full bg-bad-soft px-1.5 py-px text-[11px] font-semibold leading-4 tabular-nums text-bad-text';
    case 'warn':
      return 'rounded-full bg-warn-soft px-1.5 py-px text-[11px] font-semibold leading-4 tabular-nums text-warn';
    case 'accent':
      return 'rounded-full bg-accent-soft px-1.5 py-px text-[11px] font-semibold leading-4 tabular-nums text-accent-text';
    case 'muted':
    default:
      return 'text-[11px] leading-4 tabular-nums text-dim';
  }
}

function BadgeView({ badge }: { badge: ResolvedBadge | null }) {
  if (!badge) return null;
  if (badge.dotOnly) {
    return (
      <span
        aria-label={badge.label}
        title={badge.label}
        className="size-1.5 shrink-0 rounded-full bg-bad"
      />
    );
  }
  if (!badge.count || badge.count <= 0) return null;
  return (
    <span className={`shrink-0 ${badgePillClass(badge.tone)}`}>
      <Count value={badge.count} />
    </span>
  );
}

/** A standalone or child link in the sidebar. */
function NavEntry({
  item,
  folded,
  entry,
  compact = false,
}: {
  item: NavItem;
  folded: boolean;
  entry?: NavCountEntry;
  compact?: boolean;
}) {
  const { t } = useTranslation();
  const { pathname } = useLocation();
  const label = t(item.labelKey);
  const badge = resolveItemBadge(item, entry, t('overview.states.error'));
  const isAbsent = compact && entry?.state === 'absent';
  const aliasMatched = !item.exact && matchesNavPath(item, pathname);

  const linkClass = [
    'group/entry relative flex shrink-0 items-center overflow-hidden whitespace-nowrap rounded-lg motion-fast transition-colors',
    compact ? 'min-h-[27px] gap-2 px-2 text-[13px]' : 'min-h-[30px] gap-2.5 px-2.5 text-sm',
    isAbsent ? 'text-dim' : 'text-muted',
    aliasMatched ? 'bg-bubble font-medium text-fg' : '',
    'aria-[current=page]:bg-bubble aria-[current=page]:font-medium aria-[current=page]:text-fg [&:not([aria-current])]:hover:bg-panel [&:not([aria-current])]:hover:text-fg',
  ]
    .filter(Boolean)
    .join(' ');

  return (
    <Tooltip side="right" sideOffset={14} disabled={!folded} content={label}>
      <NavLink to={item.path} end={item.exact} className={linkClass}>
        <item.icon
          size={compact ? 14 : 16}
          strokeWidth={1.8}
          aria-hidden
          className={`shrink-0 ${aliasMatched ? 'text-accent-fg' : ''} group-aria-[current=page]/entry:text-accent-fg`}
        />
        <span className="side-fade min-w-0 flex-1 overflow-hidden truncate">{label}</span>
        {!folded && <BadgeView badge={badge} />}
        {folded && badge && (badge.dotOnly || badge.tone !== 'muted') && (
          <span
            aria-hidden
            className={`absolute right-1.5 top-1.5 size-1.5 rounded-full ${
              badge.tone === 'bad' ? 'bg-bad' : badge.tone === 'warn' ? 'bg-warn' : 'bg-accent'
            }`}
          />
        )}
      </NavLink>
    </Tooltip>
  );
}

/** Collapsible group item in expanded sidebar mode (or Popover when sidebar is folded to rail). */
function GroupNavEntry({
  item,
  user,
  folded,
  expanded,
  countsMap,
  onToggle,
}: {
  item: NavItem;
  user: User;
  folded: boolean;
  expanded: boolean;
  countsMap: Record<string, NavCountEntry>;
  onToggle: () => void;
}) {
  const { t } = useTranslation(['common', 'assistant']);
  const { pathname } = useLocation();
  const [popoverOpen, setPopoverOpen] = useState(false);

  const isAssistant = item.group === 'assistant';
  const visibleChildren = (item.children ?? []).filter(child => canAccessItem(child, user.role));
  const conversations = useConversations(5, isAssistant);
  const label = t(item.labelKey);

  const inGroup = matchesNavPath(item, pathname) || visibleChildren.some(child => matchesNavPath(child, pathname));
  const exactCurrent = isAssistant ? pathname === '/assistant' : pathname === item.path;
  const groupAttention = !expanded || folded ? resolveGroupAttention(visibleChildren, countsMap) : null;

  useEffect(() => {
    setPopoverOpen(false);
  }, [pathname]);

  if (folded) {
    return (
      <Popover open={popoverOpen} onOpenChange={setPopoverOpen}>
        <Tooltip side="right" sideOffset={14} disabled={popoverOpen} content={label}>
          <span className="block">
            <PopoverTrigger asChild>
              <button
                type="button"
                aria-label={label}
                aria-expanded={popoverOpen}
                className={`relative flex min-h-[30px] w-full items-center justify-center rounded-lg px-2.5 text-sm motion-fast transition-colors ${
                  inGroup ? 'bg-bubble font-medium text-fg' : 'text-muted hover:bg-panel hover:text-fg'
                }`}
              >
                <item.icon size={16} strokeWidth={1.8} aria-hidden className={inGroup ? 'text-accent-fg' : undefined} />
                {groupAttention && (
                  <span
                    aria-hidden
                    className={`absolute right-1.5 top-1.5 size-1.5 rounded-full ${
                      groupAttention.tone === 'bad'
                        ? 'bg-bad'
                        : groupAttention.tone === 'warn'
                          ? 'bg-warn'
                          : 'bg-accent'
                    }`}
                  />
                )}
              </button>
            </PopoverTrigger>
          </span>
        </Tooltip>
        <PopoverContent side="right" sideOffset={14} align="start" className="w-[232px] p-1.5">
          <div className="mb-1 flex items-center justify-between border-b border-panel-2 px-2 pb-1.5 pt-1">
            <span className="text-xs font-semibold text-fg">{label}</span>
            <Link
              to={item.path}
              onClick={() => setPopoverOpen(false)}
              className="text-[11px] font-medium text-accent-fg hover:underline"
            >
              {isAssistant ? t('navGroup.openAssistant') : t('navGroup.overview')}
            </Link>
          </div>
          {isAssistant ? (
            <div className="flex flex-col gap-0.5">
              {(conversations.data?.items ?? []).map(conv => {
                const isCurr = pathname === `/assistant/${conv.id}`;
                return (
                  <Link
                    key={conv.id}
                    to={`/assistant/${conv.id}`}
                    onClick={() => setPopoverOpen(false)}
                    className={`flex items-center gap-2 rounded-md px-2 py-1.5 text-[13px] transition-colors ${
                      isCurr ? 'bg-bubble font-medium text-fg' : 'text-muted hover:bg-panel-2 hover:text-fg'
                    }`}
                  >
                    <span
                      aria-hidden
                      className={`size-1.5 shrink-0 rounded-full ${isCurr ? 'bg-accent' : 'bg-dim/50'}`}
                    />
                    <span className="min-w-0 flex-1 truncate">{conv.title || t('assistant:newConversation')}</span>
                  </Link>
                );
              })}
              <Link
                to="/assistant"
                onClick={() => {
                  setPopoverOpen(false);
                  paneFold.open();
                }}
                className="mt-0.5 flex items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-xs text-dim hover:bg-panel-2 hover:text-fg"
              >
                <span className="flex items-center gap-1.5">
                  <List size={13} aria-hidden />
                  {t('navGroup.allConversations')}
                </span>
                {(conversations.data?.total ?? 0) > 0 && (
                  <span className="tabular-nums">{conversations.data?.total}</span>
                )}
              </Link>
            </div>
          ) : (
            <div className="flex flex-col gap-0.5">
              {visibleChildren.map(child => {
                const badge = resolveItemBadge(child, countsMap[child.key], t('overview.states.error'));
                const childActive = matchesNavPath(child, pathname);
                return (
                  <Link
                    key={child.key}
                    to={child.path}
                    onClick={() => setPopoverOpen(false)}
                    className={`flex items-center gap-2 rounded-md px-2 py-1.5 text-[13px] transition-colors ${
                      childActive ? 'bg-bubble font-medium text-fg' : 'text-muted hover:bg-panel-2 hover:text-fg'
                    }`}
                  >
                    <child.icon size={14} strokeWidth={1.8} aria-hidden className={childActive ? 'text-accent-fg' : 'text-dim'} />
                    <span className="min-w-0 flex-1 truncate">{t(child.labelKey)}</span>
                    <BadgeView badge={badge} />
                  </Link>
                );
              })}
            </div>
          )}
        </PopoverContent>
      </Popover>
    );
  }

  return (
    <div className="flex flex-col">
      <div
        className={`group/row flex items-center rounded-lg motion-fast transition-colors ${
          exactCurrent ? 'bg-bubble' : 'hover:bg-panel'
        }`}
      >
        <NavLink
          to={item.path}
          end
          className={`group/entry flex min-h-[30px] min-w-0 flex-1 items-center gap-2.5 overflow-hidden whitespace-nowrap pl-2.5 pr-1 text-sm motion-fast transition-colors ${
            exactCurrent || inGroup ? 'font-medium text-fg' : 'text-muted group-hover/row:text-fg'
          }`}
        >
          <item.icon
            size={16}
            strokeWidth={1.8}
            aria-hidden
            className={`shrink-0 ${exactCurrent || inGroup ? 'text-accent-fg' : ''}`}
          />
          <span className="side-fade min-w-0 flex-1 overflow-hidden truncate">{label}</span>
          {groupAttention && (
            <span className={`shrink-0 ${badgePillClass(groupAttention.tone)}`}>
              <Count value={groupAttention.count} />
            </span>
          )}
        </NavLink>
        <button
          type="button"
          aria-expanded={expanded}
          aria-label={expanded ? t('navGroup.collapse', { name: label }) : t('navGroup.expand', { name: label })}
          onClick={onToggle}
          className="grid size-[30px] shrink-0 place-items-center rounded-lg text-dim motion-fast transition-colors hover:bg-panel-2/70 hover:text-fg"
        >
          <ChevronRight
            size={14}
            strokeWidth={1.8}
            aria-hidden
            className={`motion-fast transition-transform ${expanded ? 'rotate-90' : ''}`}
          />
        </button>
      </div>

      <div className="chat-fold" data-open={expanded || undefined} inert={!expanded}>
        <div className="min-h-0 overflow-hidden">
          <div className="ml-[18px] mt-0.5 flex flex-col gap-px border-l border-panel-2 pl-2 pb-1">
            {isAssistant ? (
              <>
                {(conversations.data?.items ?? []).map(conv => {
                  const isCurr = pathname === `/assistant/${conv.id}`;
                  return (
                    <NavLink
                      key={conv.id}
                      to={`/assistant/${conv.id}`}
                      className="flex min-h-[26px] items-center gap-2 overflow-hidden whitespace-nowrap rounded-md px-2 text-[13px] text-muted motion-fast transition-colors aria-[current=page]:bg-bubble aria-[current=page]:font-medium aria-[current=page]:text-fg [&:not([aria-current])]:hover:bg-panel [&:not([aria-current])]:hover:text-fg"
                    >
                      <span
                        aria-hidden
                        className={`size-1.5 shrink-0 rounded-full ${isCurr ? 'bg-accent' : 'bg-dim/45'}`}
                      />
                      <span className="min-w-0 flex-1 truncate">{conv.title || t('assistant:newConversation')}</span>
                    </NavLink>
                  );
                })}
                <Link
                  to="/assistant"
                  onClick={() => paneFold.open()}
                  className="flex min-h-[25px] items-center justify-between gap-2 rounded-md px-2 text-left text-xs text-dim motion-fast transition-colors hover:bg-panel hover:text-fg"
                >
                  <span className="flex items-center gap-1.5 truncate">
                    <List size={12} aria-hidden className="shrink-0" />
                    <span className="truncate">{t('navGroup.allConversations')}</span>
                  </span>
                  {(conversations.data?.total ?? 0) > 0 && (
                    <span className="shrink-0 text-[11px] tabular-nums">{conversations.data?.total}</span>
                  )}
                </Link>
              </>
            ) : (
              visibleChildren.map(child => (
                <NavEntry
                  key={child.key}
                  item={child}
                  folded={false}
                  entry={countsMap[child.key]}
                  compact
                />
              ))
            )}
          </div>
        </div>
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

const sidebarClass = 'sidebar flex shrink-0 flex-col overflow-hidden border-r border-panel-2 bg-sidebar px-3 py-2.5';

/** The product's mark and name; in the window's sidebar, the button that folds it (on the rail it takes the mark's place). */
function SidebarHead({ foldable, folded }: { foldable: boolean; folded: boolean }) {
  const { t } = useTranslation();
  const label = folded ? t('nav.expand') : t('nav.collapse');
  return (
    <div className="side-head relative flex h-8 items-center gap-2.5 px-1.5">
      <PicusMark size={24} className="side-mark shrink-0" />
      <span className="side-fade whitespace-nowrap text-base font-semibold text-fg">Picus</span>
      {foldable && (
        <Tooltip
          side="right"
          sideOffset={folded ? 14 : 10}
          content={
            <span className="flex items-center gap-2">
              {label}
              <span className="font-mono text-dim">{isMac ? '⌘B' : 'Ctrl+B'}</span>
            </span>
          }
        >
          <button
            type="button"
            aria-label={label}
            aria-expanded={!folded}
            aria-keyshortcuts={foldShortcut}
            onClick={sidebarFold.toggle}
            className="side-fold motion-fast absolute inset-y-0 right-0 grid w-9 place-items-center rounded-lg text-dim transition-[background-color,color,scale] hover:bg-panel hover:text-fg active:scale-95"
          >
            <PanelLeftClose size={16} strokeWidth={1.8} aria-hidden className="side-fold-close [grid-area:1/1]" />
            <PanelLeftOpen size={16} strokeWidth={1.8} aria-hidden className="side-fold-open [grid-area:1/1]" />
          </button>
        </Tooltip>
      )}
    </div>
  );
}

/** What the sidebar holds: the product, the user menu, search, assistant drawer trigger, 8 primary entries, and settings. */
function SidebarContent({ user, foldable = false }: { user: User; foldable?: boolean }) {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const info = useSystemInfo();
  const logout = useLogout();
  const countsQuery = useNavCounts();
  const expandedGroups = useExpandedGroups();
  const scrollRef = useRef<HTMLDivElement>(null);
  const folded = useSidebarFolded() && foldable;
  const site = info.data?.site.name;
  const subtitle = site || t(`roles.${user.role}`);
  const name = user.display_name || user.username;
  const countsMap = countsQuery.data?.items ?? {};

  useEffect(() => {
    const group = groupOfPath(pathname);
    if (group) navGroups.ensureExpanded(group);
  }, [pathname]);

  useEffect(() => {
    scrollRef.current?.querySelector('[aria-current="page"]')?.scrollIntoView({ block: 'nearest' });
  }, [pathname]);

  return (
    <>
      <div className="flex shrink-0 flex-col gap-1.5 pb-2">
        <SidebarHead foldable={foldable} folded={folded} />
        <DropdownMenu>
          <Tooltip side="right" sideOffset={14} disabled={!folded} content={name}>
            <DropdownMenuTrigger
              aria-label={t('userMenu.label')}
              className="motion-fast flex items-center gap-2.5 overflow-hidden whitespace-nowrap rounded-lg p-1 text-left transition-colors hover:bg-panel data-[state=open]:bg-panel"
            >
              <span aria-hidden className="grid size-7 shrink-0 place-items-center rounded-full bg-line text-[11px] font-semibold">
                {user.username.slice(0, 2).toUpperCase()}
              </span>
              <span className="side-fade flex min-w-0 flex-1 flex-col leading-4">
                <span className="truncate text-[13px] font-semibold">{name}</span>
                <span className="truncate text-xs text-dim">{subtitle}</span>
              </span>
              <ChevronsUpDown size={14} aria-hidden className="side-fade shrink-0 text-dim" />
            </DropdownMenuTrigger>
          </Tooltip>
          <DropdownMenuContent align="start" side={folded ? 'right' : 'bottom'} sideOffset={folded ? 14 : 4} className="w-[208px]">
            <DropdownMenuItem onSelect={() => navigate('/settings/account')}>{t('userMenu.account')}</DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuLabel>{t('userMenu.language')}</DropdownMenuLabel>
            <DropdownMenuRadioGroup value={i18n.resolvedLanguage} onValueChange={code => void i18n.changeLanguage(code as Language)}>
              {languages.map(language => (
                <DropdownMenuRadioItem key={language.code} value={language.code}>
                  {language.name}
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={() => logout.mutate()}>{t('logout')}</DropdownMenuItem>
            {info.data && <DropdownMenuLabel className="pb-1 pt-1.5 font-mono text-[11px]">Picus {info.data.version}</DropdownMenuLabel>}
          </DropdownMenuContent>
        </DropdownMenu>
        <CommandPaletteTrigger folded={folded} />
        <AssistantEntry folded={folded} />
      </div>

      <div ref={scrollRef} className="side-scroll -mx-1 flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto overflow-x-hidden px-1 py-0.5">
        {primaryNavItems
          .filter(item => canAccessItem(item, user.role))
          .map(item =>
            item.group ? (
              <GroupNavEntry
                key={item.key}
                item={item}
                user={user}
                folded={folded}
                expanded={expandedGroups[item.group as NavGroupKey]}
                countsMap={countsMap}
                onToggle={() => navGroups.toggle(item.group as NavGroupKey)}
              />
            ) : (
              <NavEntry key={item.key} item={item} folded={folded} entry={countsMap[item.key]} />
            ),
          )}
      </div>

      <div className="shrink-0 border-t border-panel-2 pt-1.5">
        <NavEntry item={settingsNavItem} folded={folded} entry={countsMap[settingsNavItem.key]} />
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
      <header className="flex h-12 shrink-0 items-center gap-2 border-b border-panel-2 bg-sidebar px-2.5 print:hidden">
        <Dialog.Trigger
          data-nav-trigger
          aria-label={t('nav.open')}
          className="motion-fast grid size-8 shrink-0 place-items-center rounded-lg text-muted transition-[background-color,color,scale] hover:bg-panel hover:text-fg active:scale-95"
        >
          <Menu size={18} strokeWidth={1.8} aria-hidden />
        </Dialog.Trigger>
        <PicusMark size={22} />
        <span className="text-base font-semibold text-fg">Picus</span>
        <button
          type="button"
          aria-label={t('commandPalette.trigger')}
          onClick={commandPalette.open}
          className="ml-auto inline-flex h-8 items-center gap-1.5 rounded-lg border border-line bg-bg/70 px-2.5 text-xs text-muted hover:border-line-strong hover:bg-panel hover:text-fg"
        >
          <Search size={14} aria-hidden />
          <span className="font-mono text-[10px]">{searchShortcut}</span>
        </button>
      </header>
      <Dialog.Portal>
        <Dialog.Overlay className="ui-overlay fixed inset-0 z-50 bg-black/55" />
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
          className={`ui-drawer ui-drawer-left fixed inset-y-0 left-0 z-50 h-dvh max-w-[85vw] text-fg shadow-2xl shadow-black/60 outline-none ${sidebarClass}`}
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
  const narrow = useNarrow();
  const folded = useSidebarFolded();
  useFoldShortcut(!narrow);
  const { pathname, search } = useLocation();
  const section = pathname.split('/')[1];
  const reportDetail = Boolean(matchPath('/reports/:id', pathname) || matchPath('/reports/:id/v/:version', pathname));
  useEffect(() => {
    if (reportDetail) window.scrollTo(0, 0);
  }, [pathname, reportDetail]);

  // The print view owns the viewport. The page animation would otherwise contain its fixed overlay.
  if (reportDetail && new URLSearchParams(search).get('print') === '1') {
    return <ErrorBoundary resetKey={pathname}><Outlet /></ErrorBoundary>;
  }

  return (
    <div className={`shell-enter flex ${reportDetail ? 'min-h-full print:block' : 'h-full'}`}>
      {!narrow && (
        <nav aria-label={t('nav.label')} data-folded={folded || undefined} className={`${sidebarClass} ${reportDetail ? 'sticky top-0 h-dvh self-start print:hidden' : ''}`}>
          <SidebarContent user={user} foldable />
        </nav>
      )}
      <div className={`flex min-w-0 flex-1 flex-col ${reportDetail ? 'print:block' : ''}`}>
        {narrow && <NarrowBar user={user} />}
        {user.initial_password && (
          <div role="status" className="flex shrink-0 flex-wrap items-center gap-x-2 gap-y-1 border-b border-warn/30 bg-warn-soft px-4 py-1.5 text-[13px] md:px-7 print:hidden">
            <TriangleAlert size={14} aria-hidden className="shrink-0 text-warn" />
            <span className="text-warn">{t('initialPasswordBanner.text')}</span>
            <Link to="/settings/account" className="font-medium text-fg underline underline-offset-2 hover:text-warn">
              {t('initialPasswordBanner.action')}
            </Link>
          </div>
        )}
        {/* The gutter is kept, so a page that scrolls and one that does not are laid out to the same width. */}
        <main className={reportDetail ? 'min-w-0 flex-1' : 'min-h-0 flex-1 overflow-y-auto [scrollbar-gutter:stable]'}>
          <div key={section} className={reportDetail ? 'page-enter print:animate-none' : 'page-enter h-full'}>
            <ErrorBoundary resetKey={pathname}>
              <Outlet />
            </ErrorBoundary>
          </div>
        </main>
      </div>
      <AssistantDrawer documentScroll={reportDetail} />
      <CommandPalette user={user} />
    </div>
  );
}
