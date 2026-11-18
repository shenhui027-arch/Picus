import * as Dialog from '@radix-ui/react-dialog';
import { ChevronsUpDown, Menu, TriangleAlert } from 'lucide-react';
import { useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, NavLink, Outlet, useLocation, useNavigate } from 'react-router';
import { languages, type Language } from '../i18n';
import { RecentConversations } from '../pages/assistant/RecentConversations';
import { useAssistantDock } from '../lib/assistantDock';
import { useLogout, useSystemInfo, type User } from '../lib/session';
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuSeparator, DropdownMenuTrigger } from '../ui';
import { AssistantDrawer, AssistantEntry } from './AssistantDrawer';
import { ErrorBoundary } from './ErrorBoundary';
import { navGroups, settingsItem, type NavItem } from './nav';
import { PicusMark } from './PicusMark';

function NavEntry({ item }: { item: NavItem }) {
  const { t } = useTranslation();
  return (
    <NavLink
      to={item.path}
      end={item.path === '/'}
      className={({ isActive }) =>
        `flex min-h-[29px] items-center gap-2.5 rounded-lg px-2.5 text-sm motion-fast transition-colors ${isActive ? 'bg-bubble font-medium text-fg' : 'text-muted hover:bg-panel hover:text-fg'}`
      }
    >
      <item.icon size={16} strokeWidth={1.8} aria-hidden />
      <span className="flex-1">{t(`nav.items.${item.key}.label`)}</span>
    </NavLink>
  );
}

// Below Tailwind's `md` the sidebar leaves the page too little room: it becomes a drawer behind a button in a top bar.
const narrowQuery = '(width < 48rem)';
function subscribeNarrow(onChange: () => void) {
  const media = window.matchMedia(narrowQuery);
  media.addEventListener('change', onChange);
  return () => media.removeEventListener('change', onChange);
}
const useNarrow = () => useSyncExternalStore(subscribeNarrow, () => window.matchMedia(narrowQuery).matches);

const sidebarClass = 'flex w-[232px] shrink-0 flex-col overflow-hidden border-r border-panel-2 bg-sidebar px-3 py-2.5';

/** What the sidebar holds: the product, the user menu, the assistant's entry, the sections and recent conversations. */
function SidebarContent({ user }: { user: User }) {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const info = useSystemInfo();
  const logout = useLogout();
  const scrollRef = useRef<HTMLDivElement>(null);
  const site = info.data?.site.name;
  const subtitle = site && site !== '默认站点' ? site : t(`roles.${user.role}`);

  useEffect(() => {
    scrollRef.current?.querySelector('[aria-current="page"]')?.scrollIntoView({ block: 'nearest' });
  }, [pathname]);

  return (
    <>
      <div className="flex shrink-0 flex-col gap-1.5 pb-2">
        <div className="flex items-center gap-2.5 px-2 py-0.5">
          <PicusMark size={24} />
          <span className="text-base font-semibold text-fg">Picus</span>
          {info.data && <span className="ml-auto font-mono text-[11px] text-dim">{info.data.version}</span>}
        </div>
        <DropdownMenu>
          <DropdownMenuTrigger aria-label={t('userMenu.label')} className="motion-fast flex items-center gap-2.5 rounded-lg px-2 py-1 text-left transition-colors hover:bg-panel data-[state=open]:bg-panel">
            <span aria-hidden className="grid size-7 shrink-0 place-items-center rounded-full bg-line text-[11px] font-semibold">
              {user.username.slice(0, 2).toUpperCase()}
            </span>
            <span className="flex min-w-0 flex-1 flex-col leading-4">
              <span className="truncate text-[13px] font-semibold">{user.display_name || user.username}</span>
              <span className="truncate text-xs text-dim">{subtitle}</span>
            </span>
            <ChevronsUpDown size={14} aria-hidden className="shrink-0 text-dim" />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="w-[208px]">
            <DropdownMenuItem onSelect={() => navigate('/settings/account')}>{t('userMenu.account')}</DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuLabel>{t('userMenu.language')}</DropdownMenuLabel>
            <DropdownMenuRadioGroup value={i18n.resolvedLanguage} onValueChange={code => void i18n.changeLanguage(code as Language)}>
              {languages.map(language => <DropdownMenuRadioItem key={language.code} value={language.code}>{language.name}</DropdownMenuRadioItem>)}
            </DropdownMenuRadioGroup>
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={() => logout.mutate()}>{t('logout')}</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
        <AssistantEntry />
      </div>
      <div ref={scrollRef} className="flex min-h-0 flex-1 flex-col overflow-y-auto py-0.5">
        <div className="flex flex-col gap-px">
          {navGroups.map(group => (
            <div key={group.key ?? 'top'} className="flex flex-col gap-px">
              {group.key && <span className="px-2 pb-0.5 pt-2 text-[13px] font-semibold leading-[18px]">{t(`nav.groups.${group.key}`)}</span>}
              {group.items.filter(item => !item.operatorOnly || user.role !== 'viewer').map(item => <NavEntry key={item.path} item={item} />)}
            </div>
          ))}
        </div>
        <RecentConversations />
      </div>
      <div className="shrink-0 border-t border-panel-2 pt-1.5">
        <NavEntry item={settingsItem} />
      </div>
    </>
  );
}

/**
 * The sidebar on a narrow window: a top bar with the menu button, and the sidebar sliding in from
 * the left over the page. The Radix Dialog primitive (as `Drawer`) traps focus, closes on Escape and
 * the backdrop, and gives focus back to the button.
 */
function NarrowBar({ user }: { user: User }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const { pathname } = useLocation();
  const { open: assistantOpen } = useAssistantDock();
  const assistantOpenRef = useRef(assistantOpen);
  assistantOpenRef.current = assistantOpen;
  // Choosing a section, or opening the assistant over the page, is done with the menu.
  useEffect(() => setOpen(false), [pathname]);
  useEffect(() => {
    if (assistantOpen) setOpen(false);
  }, [assistantOpen]);
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <header className="flex h-12 shrink-0 items-center gap-2 border-b border-panel-2 bg-sidebar px-2.5">
        <Dialog.Trigger
          data-nav-trigger
          aria-label={t('nav.open')}
          className="motion-fast grid size-8 shrink-0 place-items-center rounded-lg text-muted transition-[background-color,color,scale] hover:bg-panel hover:text-fg active:scale-95"
        >
          <Menu size={18} strokeWidth={1.8} aria-hidden />
        </Dialog.Trigger>
        <PicusMark size={22} />
        <span className="text-base font-semibold text-fg">Picus</span>
      </header>
      <Dialog.Portal>
        <Dialog.Overlay className="ui-overlay fixed inset-0 z-50 bg-black/55" />
        <Dialog.Content
          aria-describedby={undefined}
          data-quiet-focus
          onOpenAutoFocus={event => {
            // Focus starts on the current section, or on the panel when none is current, so Tab begins inside.
            const panel = event.currentTarget as HTMLElement;
            event.preventDefault();
            (panel.querySelector<HTMLElement>('[aria-current="page"]') ?? panel).focus({ preventScroll: true });
          }}
          onCloseAutoFocus={event => {
            // Opening the assistant from inside the menu has already placed focus in the drawer.
            if (assistantOpenRef.current) event.preventDefault();
          }}
          // A link or the assistant entry chosen in the menu closes it, even one to the page already open.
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

/** The console frame: the grouped sidebar on the left, the current page in the middle, the assistant drawer on the right when open. */
export function AppShell({ user }: { user: User }) {
  const { t } = useTranslation();
  const narrow = useNarrow();
  const { pathname } = useLocation();
  // Moving between sections replays the page transition; moving inside one (a tab, a detail) does not.
  const section = pathname.split('/')[1];
  return (
    <div className="shell-enter flex h-full">
      {!narrow && (
        <nav aria-label={t('nav.label')} className={sidebarClass}>
          <SidebarContent user={user} />
        </nav>
      )}
      <div className="flex min-w-0 flex-1 flex-col">
        {narrow && <NarrowBar user={user} />}
        {user.initial_password && (
          <div role="status" className="flex shrink-0 flex-wrap items-center gap-x-2 gap-y-1 border-b border-warn/30 bg-warn-soft px-4 py-1.5 text-[13px] md:px-7">
            <TriangleAlert size={14} aria-hidden className="shrink-0 text-warn" />
            <span className="text-warn">{t('initialPasswordBanner.text')}</span>
            <Link to="/settings/account" className="font-medium text-fg underline underline-offset-2 hover:text-warn">{t('initialPasswordBanner.action')}</Link>
          </div>
        )}
        <main className="min-h-0 flex-1 overflow-y-auto">
          <div key={section} className="page-enter h-full">
            <ErrorBoundary resetKey={pathname}><Outlet /></ErrorBoundary>
          </div>
        </main>
      </div>
      <AssistantDrawer />
    </div>
  );
}
