import { SearchAddon, type ISearchOptions } from '@xterm/addon-search';
import { Terminal } from '@xterm/xterm';
import '@xterm/xterm/css/xterm.css';
import { useCallback, useEffect, useMemo, useRef } from 'react';
import type { SearchTarget } from './workspace/FindBar';
import type { TerminalSettings } from './workspace/settings';
import { fontStacks, schemeById } from './workspace/themes';

function token(name: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
}

export function replayFontFamily(settings: Pick<TerminalSettings, 'font'>): string {
  return fontStacks.find(font => font.id === settings.font)?.stack || token('--font-mono') || 'monospace';
}

/** Mounts a read-only terminal for a replay in the returned container, synchronized with workspace appearance settings. */
export function useXterm({ settings, fontSize }: { settings: TerminalSettings; fontSize: number }) {
  const container = useRef<HTMLDivElement>(null);
  const term = useRef<Terminal | null>(null);
  const searchAddon = useRef<SearchAddon | null>(null);
  const schemeIdRef = useRef(settings.scheme);
  schemeIdRef.current = settings.scheme;
  const initialRef = useRef({ settings, fontSize });
  initialRef.current = { settings, fontSize };

  useEffect(() => {
    const element = container.current;
    if (!element) return;
    const { settings: initial, fontSize: initialFontSize } = initialRef.current;
    const search = new SearchAddon({ highlightLimit: 2000 });
    const created = new Terminal({
      allowProposedApi: true,
      fontFamily: replayFontFamily(initial),
      fontSize: initialFontSize,
      lineHeight: 1.2,
      cursorBlink: false,
      cursorInactiveStyle: 'none',
      disableStdin: true,
      scrollback: initial.scrollback,
      drawBoldTextInBrightColors: true,
      theme: schemeById(initial.scheme).theme,
    });
    created.loadAddon(search);
    created.open(element);
    term.current = created;
    searchAddon.current = search;

    return () => {
      searchAddon.current = null;
      created.dispose();
      term.current = null;
    };
  }, []);

  useEffect(() => {
    const created = term.current;
    if (!created) return;
    created.options.fontSize = fontSize;
    created.options.fontFamily = replayFontFamily(settings);
    created.options.theme = schemeById(settings.scheme).theme;
    created.options.scrollback = settings.scrollback;
  }, [settings, fontSize]);

  const find = useCallback((query: string, options: { caseSensitive: boolean; regex: boolean }, backwards = false): boolean => {
    const search = searchAddon.current;
    const created = term.current;
    if (!search || !created) return false;
    if (!query) {
      search.clearDecorations();
      return false;
    }
    const scheme = schemeById(schemeIdRef.current);
    const searchOptions: ISearchOptions = {
      ...options,
      incremental: !backwards,
      decorations: {
        matchBackground: scheme.match,
        matchOverviewRuler: scheme.match,
        activeMatchBackground: scheme.activeMatch,
        activeMatchColorOverviewRuler: scheme.activeMatch,
      },
    };
    try {
      return backwards ? search.findPrevious(query, searchOptions) : search.findNext(query, searchOptions);
    } catch {
      search.clearDecorations();
      created.clearSelection();
      return false;
    }
  }, []);

  const clearSearch = useCallback(() => {
    searchAddon.current?.clearDecorations();
    term.current?.clearSelection();
  }, []);

  const onSearchResults = useCallback((listener: (result: { resultIndex: number; resultCount: number }) => void) => {
    const search = searchAddon.current;
    if (!search) return { dispose: () => {} };
    return search.onDidChangeResults(listener);
  }, []);

  const searchTarget = useMemo<SearchTarget>(() => ({ find, clearSearch, onSearchResults }), [find, clearSearch, onSearchResults]);

  return { container, term, searchTarget };
}
