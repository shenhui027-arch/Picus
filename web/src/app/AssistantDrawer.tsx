import { Sparkles } from 'lucide-react';
import { Suspense, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useLocation } from 'react-router';
import { assistantDock, useAssistantDock } from '../lib/assistantDock';
import { Tooltip } from '../ui';
import { DrawerShellHeader, ErrorBoundary, lazyRetry } from './ErrorBoundary';

// The conversation view loads with the first opening, not with the shell.
const DockPanel = lazyRetry<{ open: boolean; onClose: () => void }>(() => import('../pages/assistant/DockPanel').then(module => ({ default: module.DockPanel })));

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.userAgent);
const shortcut = isMac ? 'Meta+I' : 'Control+I';

/** The assistant page is the assistant: there the drawer stays shut, so one conversation is not open twice. */
function onAssistantPage(pathname: string) {
  return pathname === '/assistant' || pathname.startsWith('/assistant/');
}

/**
 * The sidebar's way in: a quiet input-like bar with the shortcut on its right; on the folded rail only
 * its icon shows, named by a tooltip. Stays mounted on `/assistant` so the sidebar never jumps.
 */
export function AssistantEntry({ folded = false }: { folded?: boolean }) {
  const { t } = useTranslation();
  const { open } = useAssistantDock();
  const { pathname } = useLocation();
  const onPage = onAssistantPage(pathname);
  const active = open || onPage;
  const keys = isMac ? '⌘I' : 'Ctrl+I';
  return (
    <Tooltip side="right" sideOffset={14} disabled={!folded} content={<span className="flex items-center gap-2">{t('assistantDock.entry')}<span className="font-mono text-dim">{keys}</span></span>}>
      <button
        type="button"
        data-assistant-trigger
        aria-label={folded ? t('assistantDock.entry') : undefined}
        aria-expanded={onPage ? undefined : open}
        aria-keyshortcuts={shortcut}
        onClick={() => {
          if (onPage) document.querySelector<HTMLTextAreaElement>('main textarea')?.focus();
          else assistantDock.toggle();
        }}
        className={`group flex h-8 shrink-0 items-center gap-2 overflow-hidden whitespace-nowrap rounded-lg border px-2.5 text-left text-[13px] motion-fast transition-colors ${
          active
            ? 'border-accent-fg/30 bg-accent-soft text-accent-text'
            : 'border-line bg-bg/70 text-dim hover:border-line-strong hover:bg-panel hover:text-muted'
        }`}
      >
        <Sparkles size={14} aria-hidden className="shrink-0 text-accent-fg" />
        <span className="side-fade min-w-0 flex-1 truncate">{t('assistantDock.entry')}</span>
        <kbd
          aria-hidden
          className={`side-fade rounded border px-1.5 py-0.5 font-mono text-[10px] leading-none motion-fast transition-colors ${
            active ? 'border-accent-fg/30 bg-bg/60 text-accent-text' : 'border-line bg-panel text-dim'
          }`}
        >
          {keys}
        </kbd>
      </button>
    </Tooltip>
  );
}

/**
 * The assistant beside the page, non-modal: no backdrop, no scroll lock, no focus trap. From 1600px
 * it is a column of the shell's row (the page gives up its width once); below that it floats over
 * the page's right edge. Once opened it stays mounted, so closing it or changing pages neither stops
 * a reply being written nor loses the draft.
 */
export function AssistantDrawer({ documentScroll = false }: { documentScroll?: boolean } = {}) {
  const { t } = useTranslation();
  const { open } = useAssistantDock();
  const { pathname } = useLocation();
  const onPage = onAssistantPage(pathname);
  const [mounted, setMounted] = useState(open);
  // Stays true while the panel slides out; the column collapses after that.
  const [shown, setShown] = useState(open);
  if (open && !mounted) setMounted(true);
  if (open && !shown) setShown(true);
  const asideRef = useRef<HTMLElement>(null);
  const returnRef = useRef<HTMLElement | null>(null);
  const onPageRef = useRef(onPage);
  onPageRef.current = onPage;

  // The column is hidden once the panel has left. `animationend` does not come while the page is in
  // the background (animations are paused there), so a timer a little past the animation backs it up.
  useEffect(() => {
    if (open || !shown) return;
    const timer = window.setTimeout(() => setShown(false), 450);
    return () => window.clearTimeout(timer);
  }, [open, shown]);

  // A quick question's object belongs to the page it was asked on.
  useEffect(() => assistantDock.clearAsked(), [pathname]);
  useEffect(() => {
    if (onPage) assistantDock.close();
  }, [onPage]);

  useEffect(() => {
    function onKey(event: KeyboardEvent) {
      if (event.defaultPrevented || event.isComposing || event.shiftKey || event.altKey || (event.key.toLowerCase() !== 'i' && event.code !== 'KeyI')) return;
      if ((event.target as Element | null)?.closest?.('.xterm')) return;
      // A modal dialog is open (Radix locks the page's pointer events): the shortcut is not for the page behind it.
      if (document.body.style.pointerEvents === 'none') return;
      if (!(isMac ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey)) return;
      event.preventDefault();
      // On the assistant page the shortcut goes to the page's own input.
      if (onPageRef.current) document.querySelector<HTMLTextAreaElement>('main textarea')?.focus();
      else assistantDock.toggle();
    }
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  // Before the inert panel drops focus (which happens at the next rendering update), remember where
  // focus came from on opening, and give it back on closing if it was inside.
  useLayoutEffect(() => {
    const aside = asideRef.current;
    const active = document.activeElement;
    if (open) {
      if (active instanceof HTMLElement && !aside?.contains(active)) returnRef.current = active;
    } else if (aside && active instanceof HTMLElement && aside.contains(active)) {
      const target = returnRef.current;
      const fallback = document.querySelector<HTMLElement>('[data-assistant-trigger], [data-nav-trigger]');
      if (target?.isConnected) target.focus({ preventScroll: true });
      else if (fallback) fallback.focus({ preventScroll: true });
      else active.blur();
    }
  }, [open]);

  const close = () => assistantDock.close();
  if (!mounted) return null;
  return (
    <div
      // Clips the panel while it slides; the left inset leaves room for the floating shadow.
      className={`assistant-column fixed inset-y-0 right-0 z-40 w-[min(440px,100vw)] [clip-path:inset(0_0_0_-64px)] dock:z-auto dock:shrink-0 dock:[clip-path:inset(0)] print:hidden ${documentScroll ? 'dock:sticky dock:top-0 dock:h-dvh dock:self-start' : 'dock:relative'} ${open ? 'dock:w-[440px]' : 'dock:w-0'} ${shown ? '' : 'invisible'}`}
    >
      <aside
        ref={asideRef}
        role="complementary"
        aria-label={t('assistantDock.label')}
        inert={!open}
        tabIndex={-1}
        data-quiet-focus
        data-state={open ? 'open' : 'closed'}
        onKeyDown={event => {
          // Escape that an open menu, popover or tooltip took is theirs.
          if (event.key !== 'Escape' || event.defaultPrevented || event.nativeEvent.isComposing || event.keyCode === 229) return;
          event.preventDefault();
          close();
        }}
        onAnimationEnd={event => {
          if (event.target === event.currentTarget && event.animationName.endsWith('-out')) setShown(false);
        }}
        className="assistant-dock flex h-full w-[min(440px,100vw)] flex-col border-l border-panel-2 bg-bg outline-none max-dock:shadow-2xl max-dock:shadow-black/60 dock:w-[440px]"
      >
        <ErrorBoundary variant="drawer" resetKey={pathname} onClose={close}>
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
      </aside>
    </div>
  );
}
