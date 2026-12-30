import { Sparkles } from 'lucide-react';
import { Suspense, useEffect, useLayoutEffect, useRef, useState, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { useLocation } from 'react-router';
import i18n from '../i18n';
import { assistantDock, useAssistantDock } from '../lib/assistantDock';
import { Tooltip } from '../ui/Tooltip';
import { useFocusReturn } from '../ui/useFocusReturn';
import { assistantKey, keepAssistantFocus } from './assistantFocus';
import { isMac } from './sidebarFold';
import { DrawerShellHeader, ErrorBoundary, lazyRetry } from './ErrorBoundary';

// The conversation view loads with the first opening (or on entry hover/focus/pointerdown), not with the shell.
const loadDockPanel = () => import('../pages/assistant/DockPanel').then(module => ({ default: module.DockPanel }));
let dockPreloaded = false;

function preloadAssistantDrawer() {
  if (dockPreloaded) return;
  dockPreloaded = true;
  void i18n.loadNamespaces?.('assistant')?.catch(() => {});
  void loadDockPanel().catch(() => {
    dockPreloaded = false;
  });
}

const DockPanel = lazyRetry<{ open: boolean; onClose: () => void }>(loadDockPanel);

const shortcut = isMac ? 'Meta+I' : 'Control+I';

/** The assistant page is the assistant: there the drawer stays shut, so one conversation is not open twice. */
function onAssistantPage(pathname: string) {
  return pathname === '/assistant' || pathname.startsWith('/assistant/');
}

/**
 * The sidebar's assistant action shows the shortcut on its right; on the folded rail only
 * its icon shows, named by a tooltip. Stays mounted on `/assistant` so the sidebar never jumps.
 */
export function AssistantEntry({ folded = false }: { folded?: boolean }) {
  const { t } = useTranslation();
  const { open } = useAssistantDock();
  const { pathname } = useLocation();
  const onPage = onAssistantPage(pathname);
  const keys = isMac ? '⌘I' : 'Ctrl+I';
  return (
    <Tooltip side="right" sideOffset={14} disabled={!folded} content={<span className="flex items-center gap-2">{t('assistantDock.entry')}<span className="font-mono text-dim">{keys}</span></span>}>
      <button
        type="button"
        data-assistant-trigger
        aria-label={folded ? t('assistantDock.entry') : undefined}
        aria-controls={!onPage && open ? 'assistant-dock' : undefined}
        aria-expanded={onPage ? undefined : open}
        aria-keyshortcuts={shortcut}
        onMouseEnter={preloadAssistantDrawer}
        onFocus={preloadAssistantDrawer}
        onPointerDown={preloadAssistantDrawer}
        onClick={() => {
          if (onPage) document.querySelector<HTMLTextAreaElement>('main textarea')?.focus();
          else assistantDock.toggle();
        }}
        className="nav-action nav-assistant"
        data-active={open || undefined}
      >
        <Sparkles size={17} aria-hidden />
        {!folded && <>
          <span className="truncate">{t('assistantDock.entry')}</span>
          <kbd aria-hidden>{keys}</kbd>
        </>}
      </button>
    </Tooltip>
  );
}

/**
 * Only a panel covering the whole page is modal. Keep the same chat mounted when the panel
 * closes, docks or floats, so an ongoing reply and the draft survive those transitions.
 */
export function AssistantDrawer({ documentScroll, panelRef, modal }: {
  documentScroll: boolean;
  panelRef: RefObject<HTMLDivElement | null>;
  modal: boolean;
}) {
  const { t } = useTranslation();
  const { open } = useAssistantDock();
  const { pathname, search, key } = useLocation();
  const onPage = onAssistantPage(pathname);
  const [mounted, setMounted] = useState(open);
  // Stays true while the panel slides out; the column collapses after that.
  const [shown, setShown] = useState(open);
  if (open && !mounted) setMounted(true);
  if (open && !shown) setShown(true);
  const focus = useFocusReturn();
  const previousLocation = useRef(key);

  // The column is hidden once the panel has left. `animationend` does not come while the page is in
  // the background (animations are paused there), so a timer a little past the animation backs it up.
  useEffect(() => {
    if (open || !shown) return;
    const timer = window.setTimeout(() => setShown(false), 450);
    return () => window.clearTimeout(timer);
  }, [open, shown]);

  // A quick question's object belongs to the page it was asked on.
  useEffect(() => assistantDock.clearAsked(), [pathname]);
  useLayoutEffect(() => {
    const navigated = previousLocation.current !== key;
    previousLocation.current = key;
    if (open && (onPage || (modal && navigated))) assistantDock.close();
  }, [key, modal, onPage, open]);

  useLayoutEffect(() => {
    function onKey(event: KeyboardEvent) {
      if (open && panelRef.current && (event.key === 'Escape' || event.key === 'Tab')) {
        assistantKey(event, panelRef.current, modal, assistantDock.close);
        return;
      }
      if (event.defaultPrevented || event.isComposing || event.shiftKey || event.altKey || (event.key.toLowerCase() !== 'i' && event.code !== 'KeyI')) return;
      if ((event.target as Element | null)?.closest?.('.xterm')) return;
      if (modal && event.target !== document.body && !panelRef.current?.contains(event.target as Node)) return;
      // A modal dialog is open (Radix locks the page's pointer events): the shortcut is not for the page behind it.
      if (document.body.style.pointerEvents === 'none') return;
      if (!(isMac ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey)) return;
      event.preventDefault();
      // On the assistant page the shortcut goes to the page's own input.
      if (onPage) document.querySelector<HTMLTextAreaElement>('main textarea')?.focus();
      else assistantDock.toggle();
    }
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [modal, onPage, open, panelRef]);

  // Give even a loading or failed drawer a focus target. Resizing must not replace its opener.
  useLayoutEffect(() => {
    const panel = panelRef.current;
    if (!panel) return;
    if (open) {
      if (!panel.contains(document.activeElement)) {
        focus.remember();
        panel.focus({ preventScroll: true });
      }
    } else {
      focus.restoreTo(panel, document.querySelector<HTMLElement>('[data-assistant-trigger]'));
    }
  }, [open, panelRef]);

  useLayoutEffect(() => {
    const panel = panelRef.current;
    if (!modal || !panel) return;
    const active = document.activeElement;
    if (active === document.body || active?.closest('[inert]')) panel.focus({ preventScroll: true });
    return keepAssistantFocus(panel);
  }, [modal, panelRef]);

  const close = () => assistantDock.close();
  if (!mounted) return null;
  return (
    <div
      // Clips the panel while it slides; the left inset leaves room for the floating shadow.
      className={`assistant-column fixed inset-y-0 right-0 z-40 w-[min(440px,100vw)] [clip-path:inset(0_0_0_-64px)] dock:z-auto dock:shrink-0 dock:overflow-clip dock:[clip-path:inset(0)] print:hidden ${documentScroll ? 'dock:sticky dock:top-0 dock:h-dvh dock:self-start' : 'dock:relative'} ${open ? 'dock:w-[380px] min-[1600px]:w-[440px]' : 'dock:w-0'} ${shown ? '' : 'invisible'}`}
    >
      <div
        id="assistant-dock"
        ref={panelRef}
        role={modal ? 'dialog' : 'complementary'}
        aria-modal={modal || undefined}
        aria-label={t('assistantDock.label')}
        inert={!open}
        tabIndex={-1}
        data-quiet-focus
        data-state={open ? 'open' : 'closed'}
        onAnimationEnd={event => {
          if (event.target === event.currentTarget && event.animationName.endsWith('-out')) setShown(false);
        }}
        className="assistant-dock flex h-full w-[min(440px,100vw)] flex-col border-l border-panel-2 bg-bg outline-none max-dock:shadow-modal dock:w-[380px] min-[1600px]:w-[440px]"
      >
        <ErrorBoundary variant="drawer" resetKey={`${pathname}${search}`} onClose={close}>
          <Suspense
            fallback={
              <>
                <DrawerShellHeader onClose={close} />
                <p role="status" className="route-wait px-4 py-5 text-[13px] text-muted">{t('loading')}</p>
              </>
            }
          >
            <DockPanel open={open} onClose={close} />
          </Suspense>
        </ErrorBoundary>
      </div>
    </div>
  );
}
