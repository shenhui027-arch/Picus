import { Terminal, type ITheme } from '@xterm/xterm';
import '@xterm/xterm/css/xterm.css';
import { useEffect, useRef } from 'react';

/** The value of a design token (a CSS variable on the root), read when asked so it follows whatever theme is on. */
function token(name: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
}

/** The terminal's colors, taken from the console's tokens rather than written here. */
function terminalTheme(): ITheme {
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

/** Mounts a read-only terminal for a replay in the returned container; the replay sets its size itself. */
export function useXterm() {
  const container = useRef<HTMLDivElement>(null);
  const term = useRef<Terminal | null>(null);

  useEffect(() => {
    const element = container.current;
    if (!element) return;
    const created = new Terminal({
      fontFamily: token('--font-mono'),
      fontSize: 13,
      lineHeight: 1.25,
      cursorBlink: false,
      cursorInactiveStyle: 'none',
      disableStdin: true,
      scrollback: 10_000,
      allowProposedApi: false,
      theme: terminalTheme(),
    });
    created.open(element);
    term.current = created;
    const unwatch = watchTheme(() => { created.options.theme = terminalTheme(); });

    return () => {
      unwatch();
      created.dispose();
      term.current = null;
    };
  }, []);

  return { container, term };
}
