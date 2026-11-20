import * as Dialog from '@radix-ui/react-dialog';
import { ChevronsUpDown, Menu, PanelLeftClose, PanelLeftOpen, TriangleAlert } from 'lucide-react';
import { Fragment, useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, NavLink, Outlet, useLocation, useNavigate } from 'react-router';
import { languages, type Language } from '../i18n';
import { RecentConversations } from '../pages/assistant/RecentConversations';
import { useAssistantDock } from '../lib/assistantDock';
import { useLogout, useSystemInfo, type User } from '../lib/session';
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuSeparator, DropdownMenuTrigger, Tooltip } from '../ui';
import { AssistantDrawer, AssistantEntry } from './AssistantDrawer';
import { ErrorBoundary } from './ErrorBoundary';
import { navItems, settingsItem, type NavItem } from './nav';
import { PicusMark } from './PicusMark';
import { foldShortcut, isMac, sidebarFold, useFoldShortcut, useSidebarFolded } from './sidebarFold';

/** A section in the sidebar. On the folded rail only its icon shows, and a tooltip names it. */
function NavEntry({ item, folded }: { item: NavItem; folded: boolean }) {
  const { t } = useTranslation();
  const label = t(`nav.items.${item.key}.label`);
  return (
    <Tooltip side="right" sideOffset={14} disabled={!folded} content={label}>
      <NavLink
        to={item.path}
        end={item.path === '/'}
        // A plain string, not NavLink's function: the tooltip's trigger merges class names as strings.
        className="group/entry flex min-h-[29px] shrink-0 items-center gap-2.5 overflow-hidden whitespace-nowrap rounded-lg px-2.5 text-sm text-muted motion-fast transition-colors aria-[current=page]:bg-bubble aria-[current=page]:font-medium aria-[current=page]:text-fg [&:not([aria-current])]:hover:bg-panel [&:not([aria-current])]:hover:text-fg"
      >
        <item.icon size={16} strokeWidth={1.8} aria-hidden className="shrink-0 group-aria-[current=page]/entry:text-accent-fg" />
        <span className="side-fade min-w-0 flex-1 overflow-hidden">{label}</span>
      </NavLink>
    </Tooltip>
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
        <Tooltip side="right" sideOffset={folded ? 14 : 10} content={<span className="flex items-center gap-2">{label}<span className="font-mono text-dim">{isMac ? '⌘' : 'Ctrl'} B</span></span>}>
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

/** What the sidebar holds: the product, the user menu, the assistant's entry, the sections (recent conversations under the assistant's) and settings. */
function SidebarContent({ user, foldable = false }: { user: User; foldable?: boolean }) {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const info = useSystemInfo();
  const logout = useLogout();
  const scrollRef = useRef<HTMLDivElement>(null);
  const folded = useSidebarFolded() && foldable;
  const site = info.data?.site.name;
  const subtitle = site || t(`roles.${user.role}`);
  const name = user.display_name || user.username;

  useEffect(() => {
    scrollRef.current?.querySelector('[aria-current="page"]')?.scrollIntoView({ block: 'nearest' });
  }, [pathname]);

  return (
    <>
      <div className="flex shrink-0 flex-col gap-1.5 pb-2">
        <SidebarHead foldable={foldable} folded={folded} />
        <DropdownMenu>
          <Tooltip side="right" sideOffset={14} disabled={!folded} content={name}>
            <DropdownMenuTrigger aria-label={t('userMenu.label')} className="motion-fast flex items-center gap-2.5 overflow-hidden whitespace-nowrap rounded-lg p-1 text-left transition-colors hover:bg-panel data-[state=open]:bg-panel">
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
              {languages.map(language => <DropdownMenuRadioItem key={language.code} value={language.code}>{language.name}</DropdownMenuRadioItem>)}
            </DropdownMenuRadioGroup>
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={() => logout.mutate()}>{t('logout')}</DropdownMenuItem>
            {info.data && <DropdownMenuLabel className="pb-1 pt-1.5 font-mono text-[11px]">Picus {info.data.version}</DropdownMenuLabel>}
          </DropdownMenuContent>
        </DropdownMenu>
        <AssistantEntry folded={folded} />
      </div>
      <div ref={scrollRef} className="side-scroll -mx-1 flex min-h-0 flex-1 flex-col gap-px overflow-y-auto overflow-x-hidden px-1 py-0.5">
        {navItems.filter(item => !item.operatorOnly || user.role !== 'viewer').map(item => (
          <Fragment key={item.path}>
            <NavEntry item={item} folded={folded} />
            {item.key === 'assistant' && (
              <div inert={folded} className={`motion-slow grid shrink-0 transition-[grid-template-rows] ${folded ? 'grid-rows-[0fr]' : 'grid-rows-[1fr]'}`}>
                <div className="side-fade min-h-0 overflow-hidden"><RecentConversations /></div>
              </div>
            )}
          </Fragment>
        ))}
      </div>
      <div className="shrink-0 border-t border-panel-2 pt-1.5">
        <NavEntry item={settingsItem} folded={folded} />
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

/** The console frame: the sidebar (or its folded rail) on the left, the current page in the middle, the assistant drawer on the right when open. */
export function AppShell({ user }: { user: User }) {
  const { t } = useTranslation();
  const narrow = useNarrow();
  const folded = useSidebarFolded();
  useFoldShortcut(!narrow);
  const { pathname } = useLocation();
  // Moving between sections replays the page transition; moving inside one (a tab, a detail) does not.
  const section = pathname.split('/')[1];
  return (
    <div className="shell-enter flex h-full">
      {!narrow && (
        <nav aria-label={t('nav.label')} data-folded={folded || undefined} className={sidebarClass}>
          <SidebarContent user={user} foldable />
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
