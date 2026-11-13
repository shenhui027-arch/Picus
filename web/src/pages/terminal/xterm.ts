import { FitAddon } from '@xterm/addon-fit';
import { Terminal, type ITheme } from '@xterm/xterm';
import '@xterm/xterm/css/xterm.css';
import { useEffect, useRef, type RefObject } from 'react';

/** The value of a design token (a CSS variable on the root), read when asked so it follows whatever theme is on. */
function token(name: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
}

/** The terminal's colors, taken from the console's tokens rather than written here. */
export function terminalTheme(): ITheme {
  return {
    background: token('--color-code-bg'),
    foreground: token('--color-code-fg'),
    cursor: token('--color-accent-fg'),
    cursorAccent: token('--color-code-bg'),
    selectionBackground: token('--color-mark'),
    black: token('--color-panel-2'),
    red: token('--color-bad'),
    green: token('--color-ok'),
    yellow: token('--color-warn'),
    blue: token('--color-info'),
    magenta: token('--color-accent-fg'),
    cyan: token('--color-series-6'),
    white: token('--color-code-fg'),
    brightBlack: token('--color-dim'),
    brightRed: token('--color-bad-text'),
    brightGreen: token('--color-ok'),
    brightYellow: token('--color-warn'),
    brightBlue: token('--color-info'),
    brightMagenta: token('--color-accent-text'),
    brightCyan: token('--color-series-6'),
    brightWhite: token('--color-fg'),
  };
}

/** Calls back when the page's theme may have changed: the system scheme, or an attribute or class on the root. */
function watchTheme(onChange: () => void): () => void {
  const media = window.matchMedia('(prefers-color-scheme: dark)');
  const observer = new MutationObserver(onChange);
  observer.observe(document.documentElement, { attributes: true, attributeFilter: ['class', 'data-theme', 'style'] });
  media.addEventListener('change', onChange);
  return () => {
    observer.disconnect();
    media.removeEventListener('change', onChange);
  };
}

/** Keys that copy or paste instead of reaching the shell. A bare Ctrl+C copies only while something is selected; otherwise it is the interrupt. */
function clipboardKeys(term: Terminal) {
  return (event: KeyboardEvent): boolean => {
    const key = event.key.toLowerCase();
    const mod = event.ctrlKey || event.metaKey;
    const copy = mod && key === 'c' && (event.shiftKey || term.hasSelection());
    if (copy) {
      if (event.type === 'keydown' && term.hasSelection()) {
        event.preventDefault();
        void navigator.clipboard.writeText(term.getSelection()).catch(() => undefined);
      }
      return false;
    }
    // Pasting is left to the browser: its paste event reaches the terminal, which wraps it correctly and needs no clipboard permission.
    if ((mod && key === 'v') || (event.shiftKey && key === 'insert')) return false;
    return true;
  };
}

export interface XtermHandle {
  container: RefObject<HTMLDivElement | null>;
  term: RefObject<Terminal | null>;
  fit: RefObject<FitAddon | null>;
}

/**
 * Mounts a terminal in the returned container. `fit` sizes it to the container (kept in step as the
 * container resizes); without it the terminal keeps the size it is given, which a replay sets itself.
 */
export function useXterm({ fit: fitToContainer, interactive }: { fit: boolean; interactive: boolean }): XtermHandle {
  const container = useRef<HTMLDivElement>(null);
  const term = useRef<Terminal | null>(null);
  const fit = useRef<FitAddon | null>(null);

  useEffect(() => {
    const element = container.current;
    if (!element) return;
    const created = new Terminal({
      fontFamily: token('--font-mono'),
      fontSize: 13,
      lineHeight: 1.25,
      cursorBlink: interactive,
      cursorInactiveStyle: interactive ? 'outline' : 'none',
      disableStdin: !interactive,
      scrollback: interactive ? 5000 : 10_000,
      allowProposedApi: false,
      theme: terminalTheme(),
    });
    const addon = new FitAddon();
    created.loadAddon(addon);
    created.open(element);
    if (interactive) created.attachCustomKeyEventHandler(clipboardKeys(created));
    if (fitToContainer) addon.fit();
    term.current = created;
    fit.current = addon;

    let frame = 0;
    const observer = fitToContainer
      ? new ResizeObserver(() => {
          // One fit per frame, however many resize notifications arrive; the terminal's own resize event is debounced by its listener.
          cancelAnimationFrame(frame);
          frame = requestAnimationFrame(() => { if (element.clientWidth > 0 && element.clientHeight > 0) addon.fit(); });
        })
      : null;
    observer?.observe(element);
    const unwatch = watchTheme(() => { created.options.theme = terminalTheme(); });

    return () => {
      cancelAnimationFrame(frame);
      observer?.disconnect();
      unwatch();
      created.dispose();
      term.current = null;
      fit.current = null;
    };
  }, [fitToContainer, interactive]);

  return { container, term, fit };
}
