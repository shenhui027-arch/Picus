import { Search } from 'lucide-react';
import { Suspense, useEffect, useState, useSyncExternalStore } from 'react';
import { useTranslation } from 'react-i18next';
import type { User } from '../lib/session';
import { Tooltip } from '../ui/Tooltip';
import { lazyRetry } from './ErrorBoundary';
import { isMac, searchShortcut } from './sidebarFold';

// Palette open state lives in a lightweight store so both ⌘K/Ctrl+K and sidebar buttons control it cleanly.
let paletteOpen = false;
const paletteListeners = new Set<() => void>();

export const commandPalette = {
  open() {
    if (paletteOpen) return;
    paletteOpen = true;
    for (const listener of paletteListeners) listener();
  },
  close() {
    if (!paletteOpen) return;
    paletteOpen = false;
    for (const listener of paletteListeners) listener();
  },
  toggle() {
    paletteOpen = !paletteOpen;
    for (const listener of paletteListeners) listener();
  },
};

function subscribePalette(onChange: () => void) {
  paletteListeners.add(onChange);
  return () => paletteListeners.delete(onChange);
}

const usePaletteOpen = () => useSyncExternalStore(subscribePalette, () => paletteOpen);

const loadCommandPaletteDialog = () => import('./CommandPaletteDialog');
let dialogPreloaded = false;

/** Preload the lazy command palette chunk on hover, focus, or pointerdown. */
export function preloadCommandPalette() {
  if (dialogPreloaded) return;
  dialogPreloaded = true;
  void loadCommandPaletteDialog().catch(() => {
    dialogPreloaded = false;
  });
}

const CommandPaletteDialog = lazyRetry(loadCommandPaletteDialog);

/** Global search/jump trigger button placed in the sidebar header. */
export function CommandPaletteTrigger({ folded }: { folded?: boolean }) {
  const { t } = useTranslation();
  const label = t('commandPalette.trigger');
  const button = (
    <button
      type="button"
      onClick={commandPalette.open}
      onMouseEnter={preloadCommandPalette}
      onFocus={preloadCommandPalette}
      onPointerDown={preloadCommandPalette}
      aria-label={label}
      aria-keyshortcuts={isMac ? 'Meta+K' : 'Control+K'}
      className="nav-action nav-search"
    >
      <Search size={16} strokeWidth={1.8} aria-hidden />
      {!folded && <>
        <span className="truncate">{label}</span>
        <kbd aria-hidden>{searchShortcut}</kbd>
      </>}
    </button>
  );

  if (folded) {
    return (
      <Tooltip
        side="right"
        sideOffset={14}
        content={
          <span className="flex items-center gap-2">
            {label}
            <span className="font-mono text-dim">{searchShortcut}</span>
          </span>
        }
      >
        {button}
      </Tooltip>
    );
  }
  return button;
}

/** Global ⌘K / Ctrl+K command palette backed by GET /api/v1/nav/search. */
export function CommandPalette({ user }: { user: User }) {
  const open = usePaletteOpen();
  const [mounted, setMounted] = useState(open);
  if (open && !mounted) setMounted(true);

  // Global ⌘K / Ctrl+K handler; yields only to interactive terminal / code editors and IME composition.
  useEffect(() => {
    function onKeyDown(event: KeyboardEvent) {
      if (event.defaultPrevented || event.isComposing || event.shiftKey || event.altKey || event.repeat) return;
      if (event.key.toLowerCase() !== 'k' && event.code !== 'KeyK') return;
      if (!(isMac ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey)) return;
      const target = event.target as HTMLElement | null;
      if (target?.closest?.('.xterm, .cm-editor, .monaco-editor')) return;
      event.preventDefault();
      commandPalette.toggle();
    }
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  if (!mounted) return null;
  return (
    <Suspense fallback={null}>
      <CommandPaletteDialog
        user={user}
        open={open}
        onOpen={commandPalette.open}
        onClose={commandPalette.close}
      />
    </Suspense>
  );
}
