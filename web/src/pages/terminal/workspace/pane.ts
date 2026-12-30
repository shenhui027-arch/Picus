import { FitAddon } from '@xterm/addon-fit';
import type { ISearchOptions, SearchAddon } from '@xterm/addon-search';
import { WebLinksAddon } from '@xterm/addon-web-links';
import type { WebglAddon } from '@xterm/addon-webgl';
import { Terminal } from '@xterm/xterm';
import '@xterm/xterm/css/xterm.css';
import { connectUrl, parseFrame, type TerminalWindow } from './api';
import { sanitizeNoExecute, shouldConfirmPaste } from './paste';
import type { TerminalSettings } from './settings';
import { commandOf, type Command } from './shortcuts';
import { fontStacks, schemeById } from './themes';
import i18n from '../../../i18n';
import { sessionForWrite } from '../../../lib/api';
import { copyToClipboard } from '../../../lib/clipboard';
import { toast } from '../../../ui';
import { readText } from './util';

/** `reconnecting`: the connection was lost and the server still keeps the shell; the pane is asking for it back. */
type PanePhase = 'connecting' | 'live' | 'reconnecting' | 'ended';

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
  /** Viewport is scrolled above the bottom of the normal buffer. */
  scrolledUp: boolean;
  /** Brief confirmation after copying a selection. */
  copied: boolean;
  /** What is typed in any pane of this pane's tab is typed here too. */
  broadcast: boolean;
  /** Hovered link coordinates and URI while hovering a terminal link. */
  linkHover: { uri: string; x: number; y: number } | null;
}

/** What a pane asks of the workspace around it. */
export interface PaneHooks {
  windowId: number;
  onCommand(command: Command, pane: TerminalPane): void;
  onReady(window: TerminalWindow | undefined): void;
  onFocus(pane: TerminalPane): void;
  onContextMenu(pane: TerminalPane, x: number, y: number): void;
  onZoom(delta: number): void;
  /** The person typed (or pasted) this into the pane's live shell. */
  onInput(data: Uint8Array<ArrayBuffer>, pane: TerminalPane): void;
  /** Resolves to the edited text to paste, or null to cancel. */
  confirmPaste(text: string): Promise<string | null>;
  /** The line written into the scrollback when a new shell starts in a pane that had one. */
  separator(): string;
  /** The line written when a shell came back with part of its output missing. */
  gapNotice(): string;
  /** A shell ended, or an attempt was refused, for this reason. */
  onEnded(reason: string, detail: string, pane: TerminalPane): void;
  /** Whether Enter on an ended pane may start a new shell. */
  mayReconnect(reason: string): boolean;
  /** The socket of a closed pane is down, so the window's count of shells is about to drop. */
  onClosed(): void;
}

/** Under this much idle time left, the pane says when it will be closed for idling. */
export const idleWarnMs = 120_000;

/** Waits before each try to get a lost shell back; the last one repeats until the server's grace is over. */
const resumeDelays = [300, 1000, 2000, 3000, 5000];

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
  private searchAddon: SearchAddon | null = null;
  private searchLoad: Promise<SearchAddon | null> | null = null;
  private searchSub: { dispose(): void } | null = null;
  private readonly searchListeners = new Set<(result: { resultIndex: number; resultCount: number }) => void>();
  private pendingSearch: { term: string; options: { caseSensitive: boolean; regex: boolean }; backwards: boolean } | null = null;
  private webgl: WebglAddon | null = null;
  private socket: WebSocket | null = null;
  private opened = false;
  private disposed = false;
  private state: PaneState = { phase: 'connecting', ending: null, sessionId: null, idleTimeout: 0, lastKey: Date.now(), activity: false, scrolledUp: false, copied: false, broadcast: false, linkHover: null };
  private readonly listeners = new Set<() => void>();
  private readonly cleanups: (() => void)[] = [];
  private observer: ResizeObserver | null = null;
  private timers = { connect: 0, fit: 0, resize: 0, copy: 0, copied: 0, resume: 0 };
  private settings: TerminalSettings;
  private pointerSelecting = false;
  private selectionDirty = false;
  private selectionBeforeDown = '';
  /** The pane's tab is not the one on screen: output marks it. */
  background = false;
  /** How many shells of this pane came up; the second and later get a separator line first. */
  private shells = 0;
  /** The panes of the tab while it broadcasts, told to the server with the mark. */
  private broadcastPanes = 0;
  /** Bytes of the current shell's output that arrived: where the server resumes from. */
  private received = 0;
  /** How long the server keeps a shell whose connection was lost, in seconds; 0: it does not. */
  private resumeSeconds = 0;
  private resumeUntil = 0;
  private resumeTries = 0;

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
    this.term.loadAddon(new WebLinksAddon(
      (event, uri) => {
        if (!(event.ctrlKey || event.metaKey)) return;
        event.preventDefault();
        window.open(uri, '_blank', 'noopener,noreferrer');
      },
      {
        hover: (event, uri) => this.set({ linkHover: { uri, x: event.clientX, y: event.clientY } }),
        leave: () => { if (this.state.linkHover) this.set({ linkHover: null }); },
      },
    ));
    this.term.attachCustomKeyEventHandler(event => this.keys(event));
    const subscriptions = [
      this.term.onData(data => this.input(encoder.encode(data))),
      this.term.onBinary(data => this.input(Uint8Array.from(data, char => char.charCodeAt(0)))),
      this.term.onResize(() => {
        window.clearTimeout(this.timers.resize);
        this.timers.resize = window.setTimeout(() => this.send(JSON.stringify({ type: 'resize', cols: this.term.cols, rows: this.term.rows })), 120);
      }),
      this.term.onSelectionChange(() => {
        if (this.pointerSelecting && this.term.hasSelection()) this.selectionDirty = true;
      }),
      this.term.onScroll(() => this.syncScroll()),
      this.term.onWriteParsed(() => this.syncScroll()),
    ];
    this.cleanups.push(() => subscriptions.forEach(subscription => subscription.dispose()));

    // Paste goes through here first, so any paste containing line breaks can be held for confirmation.
    const onPaste = (event: ClipboardEvent) => {
      const text = event.clipboardData?.getData('text/plain') ?? '';
      if (this.state.phase !== 'live' || !this.needsConfirm(text)) return;
      event.preventDefault();
      event.stopImmediatePropagation();
      void this.paste(text);
    };
    const onMouseDown = (event: MouseEvent) => {
      if (event.button !== 0) return;
      this.pointerSelecting = true;
      this.selectionDirty = false;
      this.selectionBeforeDown = this.term.getSelection();
    };
    const onMouseUp = () => {
      if (!this.pointerSelecting) return;
      this.pointerSelecting = false;
      if (!this.settings.copyOnSelect) return;
      window.clearTimeout(this.timers.copy);
      // Let xterm finish updating the selection on mouseup before reading it.
      this.timers.copy = window.setTimeout(() => {
        if (this.disposed || !this.term.hasSelection()) return;
        if (!this.selectionDirty && this.term.getSelection() === this.selectionBeforeDown) return;
        this.selectionDirty = false;
        void this.copySelection(false);
      }, 0);
    };
    const onMouseLeave = () => {
      if (this.state.linkHover) this.set({ linkHover: null });
    };
    const onWheel = (event: WheelEvent) => {
      if (!(event.ctrlKey || event.metaKey)) return;
      event.preventDefault();
      event.stopPropagation();
      const delta = event.deltaY < 0 ? 1 : event.deltaY > 0 ? -1 : 0;
      if (delta !== 0) this.hooks.onZoom(delta);
    };
    const onContextMenu = (event: MouseEvent) => {
      if (!this.settings.rightClickDirect) {
        event.preventDefault();
        this.hooks.onContextMenu(this, event.clientX, event.clientY);
        return;
      }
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
    this.host.addEventListener('mousedown', onMouseDown);
    window.addEventListener('mouseup', onMouseUp);
    this.host.addEventListener('mouseleave', onMouseLeave);
    this.host.addEventListener('wheel', onWheel, { passive: false, capture: true });
    this.host.addEventListener('contextmenu', onContextMenu);
    // Back on the network: no reason to sit out the rest of a wait.
    const onOnline = () => {
      if (this.disposed || this.state.phase !== 'reconnecting' || this.socket) return;
      if (Date.now() >= this.resumeUntil) {
        this.finish('connection_lost', '');
        return;
      }
      window.clearTimeout(this.timers.resume);
      this.open(true);
    };
    window.addEventListener('online', onOnline);
    this.cleanups.push(() => {
      window.removeEventListener('online', onOnline);
      this.host.removeEventListener('paste', onPaste, true);
      this.host.removeEventListener('mousedown', onMouseDown);
      window.removeEventListener('mouseup', onMouseUp);
      this.host.removeEventListener('mouseleave', onMouseLeave);
      this.host.removeEventListener('wheel', onWheel, { capture: true });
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
    void import('@xterm/addon-webgl')
      .then(({ WebglAddon }) => {
        if (this.disposed) return;
        const addon = new WebglAddon();
        addon.onContextLoss(() => {
          // The GPU context went away: the default renderer takes over.
          addon.dispose();
          this.webgl = null;
        });
        this.term.loadAddon(addon);
        this.webgl = addon;
      })
      .catch(() => {
        this.webgl = null;
      });
  }

  private ensureSearchAddon(): Promise<SearchAddon | null> {
    if (this.disposed) return Promise.resolve(null);
    if (this.searchAddon) return Promise.resolve(this.searchAddon);
    if (!this.searchLoad) {
      this.searchLoad = import('@xterm/addon-search')
        .then(({ SearchAddon }) => {
          if (this.disposed) return null;
          const addon = new SearchAddon({ highlightLimit: 2000 });
          this.term.loadAddon(addon);
          this.searchAddon = addon;
          this.searchSub = addon.onDidChangeResults(result => {
            this.searchListeners.forEach(listener => listener(result));
          });
          if (this.pendingSearch) {
            const { term, options, backwards } = this.pendingSearch;
            this.pendingSearch = null;
            this.runSearch(addon, term, options, backwards);
          }
          return addon;
        })
        .catch(() => {
          this.searchLoad = null;
          return null;
        });
    }
    return this.searchLoad;
  }

  private runSearch(addon: SearchAddon, term: string, options: { caseSensitive: boolean; regex: boolean }, backwards: boolean): boolean {
    const scheme = schemeById(this.settings.scheme);
    const search: ISearchOptions = {
      ...options,
      incremental: !backwards,
      decorations: { matchBackground: scheme.match, matchOverviewRuler: scheme.match, activeMatchBackground: scheme.activeMatch, activeMatchColorOverviewRuler: scheme.activeMatch },
    };
    try {
      return backwards ? addon.findPrevious(term, search) : addon.findNext(term, search);
    } catch {
      // An unfinished regular expression: the last search's marks go.
      this.clearSearch();
      return false;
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
    this.syncScroll();
  }

  private connect() {
    this.open(false);
  }

  /** Opens the socket: for a new shell, or (`resume`) to get back the one whose connection was lost. */
  private async open(resume: boolean) {
    if (this.disposed || this.socket) return;
    this.fitNow();
    const session = this.state.sessionId;
    if (!resume || !session) {
      this.received = 0;
      this.set({ phase: 'connecting', ending: null, sessionId: null });
    }
    let generation: string | undefined;
    try {
      generation = await sessionForWrite();
    } catch {
      this.finish('connection_lost', '');
      return;
    }
    if (this.disposed || this.socket || this.state.phase === 'ended') return;
    const url = connectUrl(this.hooks.windowId, this.term.cols, this.term.rows, resume && session ? { session, received: this.received } : undefined);
    const ws = new WebSocket(generation ? `${url}&session_generation=${encodeURIComponent(generation)}` : url);
    ws.binaryType = 'arraybuffer';
    this.socket = ws;
    // Events of a socket this pane has let go of (ended, closed, replaced) are no longer its own.
    ws.onmessage = event => {
      if (this.socket !== ws) return;
      if (typeof event.data !== 'string') {
        const data = new Uint8Array(event.data as ArrayBuffer);
        this.received += data.byteLength;
        this.term.write(data);
        if (this.background && !this.state.activity) this.set({ activity: true });
        return;
      }
      const frame = parseFrame(event.data);
      if (frame?.type === 'ready' && frame.resumed) {
        // The same shell again: no separator, and what was missed comes next.
        this.resumeSeconds = frame.resume_seconds ?? 0;
        this.resumeTries = 0;
        if (typeof frame.offset === 'number') this.received = frame.offset;
        if (frame.gap) this.term.write(`\r\n\x1b[2m${this.hooks.gapNotice()}\x1b[0m\r\n`);
        this.term.options.cursorBlink = this.settings.cursorBlink;
        this.set({ phase: 'live', idleTimeout: frame.idle_timeout_seconds || 0 });
        this.hooks.onReady(frame.window);
        this.send(JSON.stringify({ type: 'resize', cols: this.term.cols, rows: this.term.rows }));
      } else if (frame?.type === 'ready') {
        this.resumeSeconds = frame.resume_seconds ?? 0;
        // Only a shell that actually started gets the separator; a refused attempt leaves no trace.
        if (this.shells > 0) this.term.write(`\r\n\x1b[2m${this.hooks.separator()}\x1b[0m\r\n`);
        this.shells += 1;
        this.term.options.cursorBlink = this.settings.cursorBlink;
        this.set({ phase: 'live', sessionId: frame.session_id, idleTimeout: frame.idle_timeout_seconds || 0, lastKey: Date.now() });
        this.hooks.onReady(frame.window);
        // A shell that came up while its tab broadcasts gets the mark in its own record.
        if (this.state.broadcast) this.send(this.broadcastMark(true));
        // The size may have changed while the shell was starting.
        this.send(JSON.stringify({ type: 'resize', cols: this.term.cols, rows: this.term.rows }));
      } else if (frame?.type === 'end') {
        // Let go at once, so a new shell can start before the close of this one comes through.
        this.socket = null;
        ws.close(1000);
        // A shell that could not be taken back is, to the person, a connection that was lost.
        this.finish(frame.reason === 'resume_gone' ? 'connection_lost' : frame.reason || 'edge_closed', frame.detail ?? '');
      }
    };
    ws.onclose = () => {
      if (this.socket !== ws) return;
      this.socket = null;
      this.lost();
    };
    ws.onerror = () => undefined;
  }

  /**
   * The socket closed without the server ending the shell. While the server keeps the shell the
   * pane asks for it back, again and again until the server's grace is over; otherwise the shell
   * is gone with the connection.
   */
  private lost() {
    const now = Date.now();
    if (this.state.phase === 'live' && this.resumeSeconds > 0 && this.state.sessionId) {
      this.resumeUntil = now + this.resumeSeconds * 1000;
      this.resumeTries = 0;
      this.term.options.cursorBlink = false;
      this.set({ phase: 'reconnecting', linkHover: null });
    }
    if (this.state.phase !== 'reconnecting' || now >= this.resumeUntil) {
      this.finish('connection_lost', '');
      return;
    }
    const delay = resumeDelays[Math.min(this.resumeTries, resumeDelays.length - 1)];
    this.resumeTries += 1;
    window.clearTimeout(this.timers.resume);
    this.timers.resume = window.setTimeout(() => this.open(true), Math.min(delay, this.resumeUntil - now));
  }

  private finish(reason: string, detail: string) {
    if (this.disposed || this.state.phase === 'ended') return;
    window.clearTimeout(this.timers.resume);
    this.term.options.cursorBlink = false;
    this.set({ phase: 'ended', ending: { reason, detail }, linkHover: null });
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
    window.clearTimeout(this.timers.resume);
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

  /** What the person typed here: to this pane's shell, and to the workspace, which passes it on while the tab broadcasts. */
  private input(data: Uint8Array<ArrayBuffer>) {
    this.typed();
    if (this.state.phase !== 'live') return;
    this.send(data);
    this.hooks.onInput(data, this);
  }

  /** Input typed in another pane of a broadcasting tab. */
  receive(data: Uint8Array<ArrayBuffer>) {
    if (this.disposed || this.state.phase !== 'live') return;
    this.typed();
    this.send(data);
  }

  private broadcastMark(on: boolean) {
    return JSON.stringify({ type: 'broadcast', on, panes: this.broadcastPanes });
  }

  /** Whether this pane's tab broadcasts, with how many panes; the change is marked in the shell's record on the server. */
  setBroadcast(on: boolean, panes: number) {
    if (this.disposed) return;
    this.broadcastPanes = panes;
    if (on === this.state.broadcast) return;
    this.set({ broadcast: on });
    this.send(this.broadcastMark(on));
  }

  private async send(data: Uint8Array<ArrayBuffer> | string) {
    const ws = this.socket;
    if (!ws || ws.readyState !== WebSocket.OPEN || this.state.phase !== 'live') return;
    try {
      await sessionForWrite();
    } catch {
      // Do not discard individual bytes of a command and continue on a failed identity check.
      if (this.socket === ws) this.endLocally('connection_lost');
      return;
    }
    if (this.socket === ws && ws.readyState === WebSocket.OPEN) ws.send(data);
  }

  private needsConfirm(text: string) {
    return shouldConfirmPaste(text, this.settings.confirmMultiline);
  }

  async paste(text: string) {
    if (this.state.phase !== 'live') return;
    let toPaste = text;
    if (this.needsConfirm(text)) {
      const confirmed = await this.hooks.confirmPaste(text);
      if (confirmed === null) {
        this.focus();
        return;
      }
      toPaste = confirmed;
    }
    // The shell may have ended while the question was open.
    if (this.disposed || this.state.phase !== 'live') return;
    if (toPaste) this.term.paste(toPaste);
    this.focus();
  }

  /** Types text at the prompt without running it: line breaks never reach the shell. False when no shell is there to take it. */
  insert(text: string): boolean {
    const clean = sanitizeNoExecute(text);
    if (this.disposed || this.state.phase !== 'live' || !clean) return false;
    this.term.paste(clean);
    this.focus();
    return true;
  }

  async pasteFromClipboard() {
    const text = await readText();
    if (text === null) {
      toast({ title: i18n.t('terminal:workspace.menu.pasteUnavailable'), tone: 'info' });
      this.focus();
      return;
    }
    if (text) await this.paste(text);
    else this.focus();
  }

  getSelection(): string {
    return this.term.getSelection();
  }

  clear() {
    this.term.clear();
    this.syncScroll();
    this.focus();
  }

  scrollToBottom() {
    this.term.scrollToBottom();
    this.syncScroll();
    this.focus();
  }

  private syncScroll() {
    const buf = this.term.buffer.active;
    const scrolledUp = buf.type === 'normal' && buf.baseY - buf.viewportY > 0;
    if (scrolledUp !== this.state.scrolledUp) this.set({ scrolledUp });
  }

  private flashCopied() {
    window.clearTimeout(this.timers.copied);
    this.set({ copied: true });
    this.timers.copied = window.setTimeout(() => {
      if (!this.disposed) this.set({ copied: false });
    }, 1200);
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

  async copySelection(clear = false) {
    if (!await copyToClipboard(this.term.getSelection())) {
      toast({ title: i18n.t('common:copyFailed'), tone: 'bad' });
    } else {
      if (clear) this.term.clearSelection();
      this.flashCopied();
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
      this.pendingSearch = null;
      this.searchAddon?.clearDecorations();
      return false;
    }
    if (!this.searchAddon) {
      this.pendingSearch = { term, options, backwards };
      void this.ensureSearchAddon();
      return true;
    }
    return this.runSearch(this.searchAddon, term, options, backwards);
  }

  onSearchResults(listener: (result: { resultIndex: number; resultCount: number }) => void) {
    this.searchListeners.add(listener);
    void this.ensureSearchAddon();
    return {
      dispose: () => {
        this.searchListeners.delete(listener);
      },
    };
  }

  clearSearch() {
    this.pendingSearch = null;
    this.searchAddon?.clearDecorations();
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
    this.searchSub?.dispose();
    this.searchListeners.clear();
    this.webgl?.dispose();
    this.term.dispose();
    this.host.remove();
    this.listeners.clear();
  }
}
