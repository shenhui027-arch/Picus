import { FitAddon } from '@xterm/addon-fit';
import { SearchAddon, type ISearchOptions } from '@xterm/addon-search';
import { WebLinksAddon } from '@xterm/addon-web-links';
import { WebglAddon } from '@xterm/addon-webgl';
import { Terminal } from '@xterm/xterm';
import '@xterm/xterm/css/xterm.css';
import { connectUrl, parseFrame, type TerminalWindow } from './api';
import type { TerminalSettings } from './settings';
import { commandOf, type Command } from './shortcuts';
import { fontStacks, schemeById } from './themes';
import i18n from '../../../i18n';
import { copyToClipboard } from '../../../lib/clipboard';
import { toast } from '../../../ui';
import { readText } from './util';

type PanePhase = 'connecting' | 'live' | 'ended';

interface PaneState {
  phase: PanePhase;
  ending: { reason: string; detail: string } | null;
  sessionId: number | null;
  /** Seconds of no typing after which the server ends the shell; 0 = unknown. */
  idleTimeout: number;
  /** When the person last typed (only keys reset the server's idle clock, output does not). */
  lastKey: number;
  /** Output arrived while the pane's tab was in the background. */
  activity: boolean;
}

/** What a pane asks of the workspace around it. */
export interface PaneHooks {
  windowId: number;
  onCommand(command: Command, pane: TerminalPane): void;
  onReady(window: TerminalWindow | undefined): void;
  onFocus(pane: TerminalPane): void;
  /** Resolves to whether a multi-line paste should go ahead. */
  confirmPaste(text: string): Promise<boolean>;
  /** The line written into the scrollback when a new shell starts in a pane that had one. */
  separator(): string;
  /** A shell ended, or an attempt was refused, for this reason. */
  onEnded(reason: string, detail: string, pane: TerminalPane): void;
  /** Whether Enter on an ended pane may start a new shell. */
  mayReconnect(reason: string): boolean;
  /** The socket of a closed pane is down, so the window's count of shells is about to drop. */
  onClosed(): void;
}

/** Under this much idle time left, the pane says when it will be closed for idling. */
export const idleWarnMs = 120_000;

const encoder = new TextEncoder();

function monoStack(): string {
  return getComputedStyle(document.documentElement).getPropertyValue('--font-mono').trim() || 'monospace';
}

const canReadClipboard = () => typeof navigator !== 'undefined' && !!navigator.clipboard?.readText && window.isSecureContext;

/**
 * One terminal and the shell behind it: an xterm.js instance, its addons and the WebSocket to one
 * shell of the window. It lives outside React so a pane keeps its scrollback while the layout around
 * it changes; components read its state through `subscribe` / `getState`.
 */
export class TerminalPane {
  readonly term: Terminal;
  readonly host: HTMLDivElement;
  private readonly fitAddon = new FitAddon();
  private readonly searchAddon = new SearchAddon({ highlightLimit: 2000 });
  private webgl: WebglAddon | null = null;
  private socket: WebSocket | null = null;
  private opened = false;
  private disposed = false;
  private state: PaneState = { phase: 'connecting', ending: null, sessionId: null, idleTimeout: 0, lastKey: Date.now(), activity: false };
  private readonly listeners = new Set<() => void>();
  private readonly cleanups: (() => void)[] = [];
  private observer: ResizeObserver | null = null;
  private timers = { connect: 0, fit: 0, resize: 0, copy: 0 };
  private settings: TerminalSettings;
  /** The pane's tab is not the one on screen: output marks it. */
  background = false;
  /** How many shells of this pane came up; the second and later get a separator line first. */
  private shells = 0;

  constructor(readonly id: string, private readonly hooks: PaneHooks, settings: TerminalSettings) {
    this.settings = settings;
    this.host = document.createElement('div');
    this.host.className = 'size-full';
    this.term = new Terminal({
      allowProposedApi: true, // the search addon's match highlighting uses decorations
      fontFamily: this.fontFamily(),
      fontSize: settings.fontSize,
      lineHeight: 1.2,
      cursorStyle: settings.cursorStyle,
      cursorBlink: settings.cursorBlink,
      cursorInactiveStyle: 'outline',
      scrollback: settings.scrollback,
      theme: schemeById(settings.scheme).theme,
      macOptionIsMeta: false,
      rightClickSelectsWord: false,
      drawBoldTextInBrightColors: true,
    });
    this.term.loadAddon(this.fitAddon);
    this.term.loadAddon(this.searchAddon);
    this.term.loadAddon(new WebLinksAddon((event, uri) => {
      event.preventDefault();
      window.open(uri, '_blank', 'noopener,noreferrer');
    }));
    this.term.attachCustomKeyEventHandler(event => this.keys(event));
    const subscriptions = [
      this.term.onData(data => {
        this.typed();
        this.send(encoder.encode(data));
      }),
      this.term.onBinary(data => {
        this.typed();
        this.send(Uint8Array.from(data, char => char.charCodeAt(0)));
      }),
      this.term.onResize(() => {
        window.clearTimeout(this.timers.resize);
        this.timers.resize = window.setTimeout(() => this.send(JSON.stringify({ type: 'resize', cols: this.term.cols, rows: this.term.rows })), 120);
      }),
      this.term.onSelectionChange(() => {
        if (!this.settings.copyOnSelect) return;
        window.clearTimeout(this.timers.copy);
        this.timers.copy = window.setTimeout(() => { if (this.term.hasSelection()) void copyToClipboard(this.term.getSelection()); }, 120);
      }),
    ];
    this.cleanups.push(() => subscriptions.forEach(subscription => subscription.dispose()));

    // Paste goes through here first, so a multi-line paste can be held for confirmation.
    const onPaste = (event: ClipboardEvent) => {
      const text = event.clipboardData?.getData('text/plain') ?? '';
      if (this.state.phase !== 'live' || !this.needsConfirm(text)) return;
      event.preventDefault();
      event.stopImmediatePropagation();
      void this.paste(text);
    };
    const onContextMenu = (event: MouseEvent) => {
      if (!this.settings.rightClickPaste) return;
      if (this.term.hasSelection()) {
        event.preventDefault();
        void this.copySelection(true);
        return;
      }
      // Without clipboard access the browser's own menu (which can paste) is the better answer.
      if (!canReadClipboard()) return;
      event.preventDefault();
      void readText().then(text => { if (text) void this.paste(text); });
    };
    this.host.addEventListener('paste', onPaste, true);
    this.host.addEventListener('contextmenu', onContextMenu);
    this.cleanups.push(() => {
      this.host.removeEventListener('paste', onPaste, true);
      this.host.removeEventListener('contextmenu', onContextMenu);
    });
  }

  subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => { this.listeners.delete(listener); };
  };

  getState = () => this.state;

  private set(change: Partial<PaneState>) {
    this.state = { ...this.state, ...change };
    this.listeners.forEach(listener => listener());
  }

  /** Puts the terminal into `container`; the first time also opens it and starts the shell. */
  attach(container: HTMLElement) {
    if (this.disposed) return;
    container.append(this.host);
    if (!this.opened) {
      this.opened = true;
      this.term.open(this.host);
      this.loadWebgl();
      const focus = () => this.hooks.onFocus(this);
      this.term.textarea?.addEventListener('focus', focus);
      this.cleanups.push(() => this.term.textarea?.removeEventListener('focus', focus));
      // A tick later, so a mount that is immediately undone (React's development double run) opens nothing.
      this.timers.connect = window.setTimeout(() => this.connect(), 0);
    }
    this.observer?.disconnect();
    this.observer = new ResizeObserver(() => this.scheduleFit());
    this.observer.observe(this.host);
    this.scheduleFit(0);
  }

  detach() {
    this.observer?.disconnect();
    this.observer = null;
  }

  private loadWebgl() {
    try {
      const addon = new WebglAddon();
      addon.onContextLoss(() => {
        // The GPU context went away: the default renderer takes over.
        addon.dispose();
        this.webgl = null;
      });
      this.term.loadAddon(addon);
      this.webgl = addon;
    } catch {
      this.webgl = null;
    }
  }

  /** Fits the terminal to its box once things stop moving. */
  scheduleFit(delay = 60) {
    window.clearTimeout(this.timers.fit);
    this.timers.fit = window.setTimeout(() => this.fitNow(), delay);
  }

  fitNow() {
    if (this.disposed || !this.opened || this.host.clientWidth === 0 || this.host.clientHeight === 0) return;
    try { this.fitAddon.fit(); } catch { /* not measurable yet */ }
  }

  private connect() {
    if (this.disposed || this.socket) return;
    this.fitNow();
    this.set({ phase: 'connecting', ending: null, sessionId: null });
    const ws = new WebSocket(connectUrl(this.hooks.windowId, this.term.cols, this.term.rows));
    ws.binaryType = 'arraybuffer';
    this.socket = ws;
    // Events of a socket this pane has let go of (ended, closed, replaced) are no longer its own.
    ws.onmessage = event => {
      if (this.socket !== ws) return;
      if (typeof event.data !== 'string') {
        this.term.write(new Uint8Array(event.data as ArrayBuffer));
        if (this.background && !this.state.activity) this.set({ activity: true });
        return;
      }
      const frame = parseFrame(event.data);
      if (frame?.type === 'ready') {
        // Only a shell that actually started gets the separator; a refused attempt leaves no trace.
        if (this.shells > 0) this.term.write(`\r\n\x1b[2m${this.hooks.separator()}\x1b[0m\r\n`);
        this.shells += 1;
        this.term.options.cursorBlink = this.settings.cursorBlink;
        this.set({ phase: 'live', sessionId: frame.session_id, idleTimeout: frame.idle_timeout_seconds || 0, lastKey: Date.now() });
        this.hooks.onReady(frame.window);
        // The size may have changed while the shell was starting.
        this.send(JSON.stringify({ type: 'resize', cols: this.term.cols, rows: this.term.rows }));
      } else if (frame?.type === 'end') {
        // Let go at once, so a new shell can start before the close of this one comes through.
        this.socket = null;
        ws.close(1000);
        this.finish(frame.reason || 'edge_closed', frame.detail ?? '');
      }
    };
    ws.onclose = () => {
      if (this.socket !== ws) return;
      this.socket = null;
      this.finish('connection_lost', '');
    };
    ws.onerror = () => undefined;
  }

  private finish(reason: string, detail: string) {
    if (this.disposed || this.state.phase === 'ended') return;
    this.term.options.cursorBlink = false;
    this.set({ phase: 'ended', ending: { reason, detail } });
    this.hooks.onEnded(reason, detail, this);
  }

  /** A new shell in this pane after the last one ended (not a reattach: the old shell is gone). */
  reconnect() {
    if (this.state.phase !== 'ended') return;
    this.connect();
    this.focus();
  }

  /** Ends the pane's shell from this side without a word from the server (the window ran out). */
  endLocally(reason: string, detail = '') {
    if (this.state.phase === 'ended') return;
    window.clearTimeout(this.timers.connect);
    this.socket?.close(1000);
    this.socket = null;
    this.finish(reason, detail);
  }

  /** A key went to the shell, which resets the server's idle clock; an idle notice on screen goes at once. */
  private typed() {
    const now = Date.now();
    const { idleTimeout, lastKey } = this.state;
    if (idleTimeout && idleTimeout * 1000 - (now - lastKey) <= idleWarnMs) this.set({ lastKey: now });
    else this.state.lastKey = now;
  }

  private send(data: Uint8Array<ArrayBuffer> | string) {
    const ws = this.socket;
    if (ws && ws.readyState === WebSocket.OPEN && this.state.phase === 'live') ws.send(data);
  }

  private needsConfirm(text: string) {
    return this.settings.confirmMultiline && /\r?\n/.test(text.replace(/\r?\n$/, ''));
  }

  async paste(text: string) {
    if (this.state.phase !== 'live') return;
    if (this.needsConfirm(text) && !(await this.hooks.confirmPaste(text))) {
      this.focus();
      return;
    }
    // The shell may have ended while the question was open.
    if (this.disposed || this.state.phase !== 'live') return;
    this.term.paste(text);
    this.focus();
  }

  private keys(event: KeyboardEvent): boolean {
    const command = commandOf(event);
    if (command) {
      if (event.type === 'keydown') {
        event.preventDefault();
        this.hooks.onCommand(command, this);
      }
      return false;
    }
    const key = event.key.toLowerCase();
    const mod = event.ctrlKey || event.metaKey;
    // An ended pane takes no input; Enter alone starts a new shell where that is still possible.
    if (this.state.phase === 'ended' && !(mod && key === 'c')) {
      if (event.type === 'keydown' && event.key === 'Enter' && !mod && !event.altKey && !event.shiftKey && this.hooks.mayReconnect(this.state.ending?.reason ?? '')) {
        event.preventDefault();
        this.reconnect();
      }
      return false;
    }
    // Ctrl+C copies only while something is selected; otherwise it is the interrupt.
    if (mod && key === 'c' && (event.shiftKey || this.term.hasSelection())) {
      if (event.type === 'keydown' && this.term.hasSelection()) {
        event.preventDefault();
        void this.copySelection();
      }
      return false;
    }
    // Pasting is left to the browser's paste event, which arrives above.
    if ((mod && key === 'v') || (event.shiftKey && key === 'insert')) return false;
    return true;
  }

  private async copySelection(clear = false) {
    if (!await copyToClipboard(this.term.getSelection())) {
      toast({ title: i18n.t('common:copyFailed'), tone: 'bad' });
    } else if (clear) {
      this.term.clearSelection();
    }
  }

  private fontFamily() {
    return fontStacks.find(font => font.id === this.settings.font)?.stack || monoStack();
  }

  applySettings(settings: TerminalSettings) {
    const before = this.settings;
    this.settings = settings;
    const options = this.term.options;
    if (before.fontSize !== settings.fontSize) options.fontSize = settings.fontSize;
    if (before.font !== settings.font) options.fontFamily = this.fontFamily();
    if (before.scheme !== settings.scheme) options.theme = schemeById(settings.scheme).theme;
    if (before.cursorStyle !== settings.cursorStyle) options.cursorStyle = settings.cursorStyle;
    if (before.cursorBlink !== settings.cursorBlink && this.state.phase === 'live') options.cursorBlink = settings.cursorBlink;
    if (before.scrollback !== settings.scrollback) options.scrollback = settings.scrollback;
    if (before.fontSize !== settings.fontSize || before.font !== settings.font) this.scheduleFit(0);
  }

  find(term: string, options: { caseSensitive: boolean; regex: boolean }, backwards = false): boolean {
    if (!term) {
      this.searchAddon.clearDecorations();
      return false;
    }
    const scheme = schemeById(this.settings.scheme);
    const search: ISearchOptions = {
      ...options,
      incremental: !backwards,
      decorations: { matchBackground: scheme.match, matchOverviewRuler: scheme.match, activeMatchBackground: scheme.activeMatch, activeMatchColorOverviewRuler: scheme.activeMatch },
    };
    try {
      return backwards ? this.searchAddon.findPrevious(term, search) : this.searchAddon.findNext(term, search);
    } catch {
      // An unfinished regular expression: the last search's marks go.
      this.clearSearch();
      return false;
    }
  }

  onSearchResults(listener: (result: { resultIndex: number; resultCount: number }) => void) {
    return this.searchAddon.onDidChangeResults(listener);
  }

  clearSearch() {
    this.searchAddon.clearDecorations();
    this.term.clearSelection();
  }

  clearActivity() {
    if (this.state.activity) this.set({ activity: false });
  }

  focus() {
    if (this.opened) this.term.focus();
  }

  dispose() {
    if (this.disposed) return;
    this.disposed = true;
    Object.values(this.timers).forEach(timer => window.clearTimeout(timer));
    this.detach();
    const ws = this.socket;
    this.socket = null;
    if (ws) {
      ws.onclose = () => this.hooks.onClosed();
      ws.close(1000);
    }
    this.cleanups.forEach(cleanup => cleanup());
    this.webgl?.dispose();
    this.term.dispose();
    this.host.remove();
    this.listeners.clear();
  }
}
