import { useQueries, useQueryClient } from '@tanstack/react-query';
import { AArrowDown, AArrowUp, ALargeSmall, ArrowRightToLine, Bookmark, BookmarkPlus, ClipboardPaste, Columns2, Copy, Eraser, FolderTree, Maximize2, Minimize2, Palette, Plus, RadioTower, Server, Rows2, Search, ShieldAlert, Unplug, X, type LucideIcon } from 'lucide-react';
import { useEffect, useId, useMemo, useReducer, useRef, useState, type CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, ConfirmDialog, Dialog, DialogContent, DialogFooter, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger, Switch, toast, Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';
import { windowOverReasons } from './bits';
import { AddHostDialog } from './AddHostDialog';
import { maxShells, useEndWindow, windowKey, windowQuery, type TerminalWindow, type WindowDetail } from './api';
import { conflictHandler, FilesPanel } from './FilesPanel';
import { FindBar } from './FindBar';
import { paneIds, setRatio } from './layout';
import type { PaletteItem } from './palette';
import { PaletteDialog } from './PaletteDialog';
import { TerminalPane, type PaneHooks } from './pane';
import { hasTrailingLineBreak, matchDangerousPatterns, pasteLineCount, sanitizeNoExecute, stripTrailingLineBreaks } from './paste';
import { defaults, fontSizes, useTerminalSettings } from './settings';
import { SettingsPanel } from './SettingsPanel';
import { bindings, commandOf, type Command } from './shortcuts';
import { ShortcutsPanel } from './ShortcutsPanel';
import { snippetTitle, useSnippets } from './snippets';
import { SnippetsDialog } from './SnippetsDialog';
import { TabStrip } from './TabStrip';
import { createTab, removePane, splitTab, type Tab } from './tabs';
import { TabView } from './TabView';
import { TopBar } from './TopBar';
import { schemeById } from './themes';
import { TransferQueue } from './transfers';
import { WorkspaceLeaveDialog } from './WorkspaceLeaveDialog';

/** The palette's icon of a command that has one elsewhere in the workspace. */
const commandIcons: Partial<Record<Command, LucideIcon>> = {
  newTab: Plus, splitRight: Columns2, splitDown: Rows2, close: X, search: Search, focusNext: ArrowRightToLine, maximize: Maximize2, files: FolderTree, broadcast: RadioTower,
  fontUp: AArrowUp, fontDown: AArrowDown, fontReset: ALargeSmall,
};

/** End reasons that mean the whole window is over, not just one shell. */
/** How long an exited shell's pane stays up before it closes. */
const exitCloseDelay = 1200;

const windowGoneReasons = new Set(['window_expired', 'window_ended', 'window_not_active']);

interface State { tabs: Tab[]; active: string }

/** One window of the workspace as the chrome needs it: whether it is over and how full it is. */
interface Scope { win: WindowDetail; over: boolean; shells: number; canOpen: boolean; fetchedAt: number }

/** How a window's shells are named in tabs, menus and pane headers. */
export const hostLabel = (win: Pick<TerminalWindow, 'root' | 'login_user' | 'device_name'>) => `${win.root ? 'root' : win.login_user}@${win.device_name}`;

type CloseAsk = { kind: 'pane'; tab: string; pane: string } | { kind: 'tab'; tab: string } | { kind: 'others'; tab: string };

/** Files panel: mounted off to the side, sliding in, docked (the terminals make room), sliding out. */
type FilesPhase = 'closed' | 'mounted' | 'opening' | 'open' | 'closing';

const isRunning = (pane: TerminalPane | undefined) => !!pane && pane.getState().phase !== 'ended';
const reducedMotion = () => window.matchMedia('(prefers-reduced-motion: reduce)').matches;

function PasteDialog({ ask, onDone, onNeverAsk }: { ask: { text: string } | null; onDone: (text: string | null) => void; onNeverAsk: () => void }) {
  const { t } = useTranslation('terminalWorkspace');
  const { t: tTerm } = useTranslation('terminal', { keyPrefix: 'workspace.paste' });
  const id = useId();
  const [never, setNever] = useState(false);
  const [draft, setDraft] = useState('');

  useEffect(() => {
    if (!ask) return;
    setDraft(ask.text);
    setNever(false);
  }, [ask]);

  // Each question starts unticked: a tick left from a cancelled one must not turn the question off.
  const done = (value: string | null) => {
    if (value !== null && never) onNeverAsk();
    setNever(false);
    onDone(value);
  };

  const dangers = matchDangerousPatterns(draft);
  const trailingBreak = hasTrailingLineBreak(draft);
  const insertOnlyText = sanitizeNoExecute(draft);
  const lineCount = pasteLineCount(draft);

  return (
    <Dialog open={!!ask} onOpenChange={open => { if (!open) done(null); }}>
      <DialogContent size="lg" title={t('paste.title', { count: lineCount })}>
        {dangers.length > 0 && (
          <div role="alert" className="ui-reveal flex items-start gap-2 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-xs leading-5 text-bad-text">
            <ShieldAlert size={15} aria-hidden className="mt-0.5 shrink-0" />
            <div className="min-w-0">
              <p className="m-0 font-semibold">{tTerm('dangerTitle')}</p>
              <p className="m-0 text-bad-text/90">{tTerm('dangerMatches', { patterns: dangers.join(' · ') })}</p>
            </div>
          </div>
        )}
        <textarea
          aria-label={tTerm('editorLabel')}
          value={draft}
          onChange={event => setDraft(event.target.value)}
          rows={Math.min(10, Math.max(3, lineCount + 1))}
          spellCheck={false}
          autoComplete="off"
          data-quiet-focus
          className={cx(
            'max-h-60 w-full resize-y rounded-lg border bg-code-bg px-3 py-2 font-mono text-xs leading-5 text-code-fg outline-none',
            dangers.length > 0 ? 'border-bad-line focus-visible:border-bad' : 'border-line-strong focus-visible:border-accent-fg',
          )}
        />
        {trailingBreak && <p className="m-0 text-xs text-warn">{tTerm('trailingHint')}</p>}
        <div className="flex items-center gap-2">
          <Switch id={id} checked={never} onCheckedChange={setNever} />
          <label htmlFor={id} className="text-[13px] text-muted">{t('paste.never')}</label>
        </div>
        <DialogFooter>
          <div className="flex w-full flex-wrap items-center justify-between gap-2">
            <Button size="sm" variant="secondary" disabled={!trailingBreak} onClick={() => setDraft(stripTrailingLineBreaks(draft))}>
              {tTerm('stripTrailing')}
            </Button>
            <div className="flex flex-wrap items-center gap-2">
              <Button data-autofocus={dangers.length > 0 || undefined} onClick={() => done(null)}>{t('paste.cancel')}</Button>
              <Button variant="secondary" disabled={!insertOnlyText} onClick={() => done(insertOnlyText)}>{tTerm('insertOnly')}</Button>
              <Button variant={dangers.length > 0 ? 'danger' : 'primary'} data-autofocus={dangers.length === 0 || undefined} disabled={!draft} onClick={() => done(draft)}>
                {t('paste.confirm')}
              </Button>
            </div>
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/**
 * The workspace: tabs of split panes, each pane one shell, and the files panel. It opens on one
 * usable window (`window`) and can take in the person's other windows, one per host. Every pane
 * belongs to one window for life: its shell is opened through that window's approval and ends
 * with it. The chrome (the bar, the files panel, ending a window) follows the focused pane.
 */
export function Workspace({ window: primary, fetchedAt: primaryFetchedAt }: { window: WindowDetail; fetchedAt: number }) {
  const { t } = useTranslation('terminalWorkspace');
  const { t: tTerm } = useTranslation('terminal', { keyPrefix: 'workspace' });
  const client = useQueryClient();
  const { settings, update, reset } = useTerminalSettings();
  const endWindow = useEndWindow();
  const [state, setState] = useState<State>(() => {
    const tab = createTab(1);
    return { tabs: [tab], active: tab.id };
  });
  // How many tabs each window has had, for the default titles.
  const tabCounts = useRef(new Map<number, number>([[primary.id, 1]]));
  const [, bump] = useReducer((count: number) => count + 1, 0);
  // Windows of other hosts taken into this workspace, in the order they were added.
  const [extra, setExtra] = useState<number[]>([]);
  const extras = useQueries({ queries: extra.map(id => windowQuery(id)) });
  // The window each pane's shell belongs to; a pane that is not here belongs to the first window.
  const owner = useRef(new Map<string, number>());
  const windowOf = (paneId: string) => owner.current.get(paneId) ?? primary.id;
  // Per window: its clock has run out; and a shell was ended because the window is over (voided,
  // expired on the Edge), with the reason, before the window detail says so.
  const [expired, setExpired] = useState<Record<number, boolean>>({});
  const [gone, setGone] = useState<Record<number, { reason: string; detail: string }>>({});
  const [addHost, setAddHost] = useState(false);
  // A window that was just taken in gets its first shell once its detail is here.
  const pendingOpen = useRef<number | null>(null);
  const [finding, setFinding] = useState(false);
  // Counts the find commands: each one (not a change of pane) puts the keyboard in the find field.
  const [findAsked, askFind] = useReducer((count: number) => count + 1, 0);
  const [findSeed, setFindSeed] = useState<{ text: string; key: number } | null>(null);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [closeAsk, setCloseAsk] = useState<CloseAsk | null>(null);
  // Ending a window is asked first: the window it is for.
  const [endAsk, setEndAsk] = useState<number | null>(null);
  const [pasteAsk, setPasteAsk] = useState<{ text: string; resolve: (text: string | null) => void } | null>(null);
  const [paneMenu, setPaneMenu] = useState<{ tabId: string; paneId: string; x: number; y: number; selection: string } | null>(null);
  const [zoomSize, setZoomSize] = useState<number | null>(null);
  const [paletteOpen, setPaletteOpen] = useState(false);
  // Turning broadcast on for root shells is asked first: the tab it is for.
  const [broadcastAsk, setBroadcastAsk] = useState<string | null>(null);
  // The snippets dialog: on its list, or straight on the form with this command in it.
  const [snippetsAsk, setSnippetsAsk] = useState<{ start: { command: string } | null } | null>(null);
  const { snippets } = useSnippets();
  const [filesPhase, setFilesPhase] = useState<FilesPhase>('closed');
  const [filesWidth, setFilesWidth] = useState(settings.filesWidth);
  const registry = useRef(new Map<string, TerminalPane>());
  const focusRequest = useRef<string | null>(null);
  const disposeTimer = useRef(0);
  const zoomTimer = useRef(0);
  const skipFocusAfterMenu = useRef(false);
  const settingsRef = useRef(settings);
  settingsRef.current = settings;

  const activeTab = state.tabs.find(tab => tab.id === state.active);
  const allPanes = state.tabs.flatMap(tab => paneIds(tab.layout));
  const scopes = new Map<number, Scope>();
  let activeSessions = 0;
  for (const { win: item, fetchedAt: at } of [{ win: primary, fetchedAt: primaryFetchedAt }, ...extras.flatMap(query => (query.data ? [{ win: query.data, fetchedAt: query.dataUpdatedAt }] : []))]) {
    const itemOver = item.status !== 'active' || (expired[item.id] ?? Date.parse(item.expires_at) <= Date.now()) || !!gone[item.id];
    const running = itemOver ? 0 : allPanes.filter(id => windowOf(id) === item.id && isRunning(registry.current.get(id))).length;
    activeSessions += running;
    // Shells in other browser tabs count against the window's limit too; the server's count includes them.
    const count = itemOver ? 0 : Math.max(running, item.active_sessions ?? 0);
    scopes.set(item.id, { win: item, over: itemOver, shells: count, canOpen: !itemOver && count < maxShells, fetchedAt: at });
  }
  const scopeList = [...scopes.values()];
  // The window the chrome speaks for: the focused pane's.
  const current = (activeTab && scopes.get(windowOf(activeTab.focused))) || scopes.get(primary.id)!;
  const { win, over, shells, canOpen } = current;
  const filesAllowed = win.upload || win.download;
  const scheme = schemeById(settings.scheme);

  // Everything a pane calls back into is read through this ref, so the panes never hold a stale closure.
  const live = useRef({
    run: (_command: Command) => {},
    onReady: (_id: number, _window: TerminalWindow | undefined) => {},
    onFocus: (_pane: TerminalPane) => {},
    onContextMenu: (_pane: TerminalPane, _x: number, _y: number) => {},
    onZoom: (_delta: number) => {},
    onInput: (_data: Uint8Array<ArrayBuffer>, _pane: TerminalPane) => {},
    confirmPaste: (_text: string): Promise<string | null> => Promise.resolve(null),
    onEnded: (_id: number, _reason: string, _detail: string, _pane: TerminalPane) => {},
    closeExited: (_pane: TerminalPane) => {},
    mayReconnect: (_id: number, _reason: string): boolean => false,
  });
  const text = useRef(t);
  text.current = t;
  // What a pane calls back into, one set per window: a pane's socket and its window's counters are that window's.
  const hookSets = useRef(new Map<number, PaneHooks>());
  const hooksFor = (id: number) => {
    let hooks = hookSets.current.get(id);
    if (!hooks) {
      hooks = {
        windowId: id,
        onCommand: command => live.current.run(command),
        onReady: window => live.current.onReady(id, window),
        onFocus: pane => live.current.onFocus(pane),
        onContextMenu: (item, x, y) => live.current.onContextMenu(item, x, y),
        onZoom: delta => live.current.onZoom(delta),
        onInput: (data, source) => live.current.onInput(data, source),
        confirmPaste: value => live.current.confirmPaste(value),
        separator: () => text.current('pane.separator'),
        gapNotice: () => text.current('pane.gap'),
        onEnded: (reason, detail, ended) => live.current.onEnded(id, reason, detail, ended),
        mayReconnect: reason => live.current.mayReconnect(id, reason),
        // The server's count of shells drops once it sees the close; until then it still counts the closed pane.
        onClosed: () => void client.invalidateQueries({ queryKey: windowKey(id) }),
      };
      hookSets.current.set(id, hooks);
    }
    return hooks;
  };

  const pane = (id: string) => {
    let found = registry.current.get(id);
    if (!found) {
      found = new TerminalPane(id, hooksFor(windowOf(id)), settingsRef.current);
      found.subscribe(bump);
      registry.current.set(id, found);
    }
    return found;
  };

  // One transfer queue per window, made when its files panel is first shown.
  const queues = useRef(new Map<number, TransferQueue>());
  const queueFor = (scope: Scope) => {
    const id = scope.win.id;
    let queue = queues.current.get(id);
    if (!queue) {
      queue = new TransferQueue(id, {
        onFinished: () => {
          void client.invalidateQueries({ queryKey: ['terminal', 'files', id] });
          void client.invalidateQueries({ queryKey: windowKey(id) });
        },
        onConflict: item => conflictHandler.current?.(item),
      });
      queue.setLimit(scope.win.max_transfers ?? null, scope.win.transfers_used ?? 0, scope.fetchedAt);
      queues.current.set(id, queue);
    }
    return queue;
  };
  const limits = scopeList.map(scope => `${scope.win.id}:${scope.win.max_transfers}:${scope.win.transfers_used}:${scope.fetchedAt}`).join();
  useEffect(() => {
    for (const scope of scopeList) queues.current.get(scope.win.id)?.setLimit(scope.win.max_transfers ?? null, scope.win.transfers_used ?? 0, scope.fetchedAt);
    // Keyed on `limits`: the part of the scopes this depends on.
  }, [limits]);

  // Leaving the page closes every shell. Deferred a tick so React's development double run does not.
  useEffect(() => {
    window.clearTimeout(disposeTimer.current);
    const panes = registry.current;
    const transfers = queues.current;
    return () => {
      window.clearTimeout(zoomTimer.current);
      disposeTimer.current = window.setTimeout(() => {
        panes.forEach(item => item.dispose());
        panes.clear();
        transfers.forEach(item => item.dispose());
        transfers.clear();
      }, 0);
    };
  }, []);

  /** Puts the keyboard in a pane's terminal, unless the person is typing in a field of the workspace (a tab being renamed, the find bar). */
  function focusTerminal(id: string) {
    const active = document.activeElement;
    if ((active instanceof HTMLInputElement || active instanceof HTMLTextAreaElement) && !active.closest('.xterm')) return;
    registry.current.get(id)?.focus();
  }

  function requestFocus(id: string | undefined) {
    focusRequest.current = id ?? null;
  }
  useEffect(() => {
    if (!focusRequest.current) return;
    const id = focusRequest.current;
    focusRequest.current = null;
    requestAnimationFrame(() => focusTerminal(id));
  });
  const focusActive = () => {
    const id = activeTab?.focused;
    if (id) requestAnimationFrame(() => focusTerminal(id));
  };
  // After a dialog has finished closing (it hands focus back to whatever had it, which may be gone by then).
  const latest = useRef(state);
  latest.current = state;
  const focusAfterDialog = () => {
    const wait = reducedMotion() ? 0 : (parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--motion-base')) || 0) + 60;
    window.setTimeout(() => {
      const { tabs, active } = latest.current;
      const id = tabs.find(tab => tab.id === active)?.focused;
      if (id) focusTerminal(id);
    }, wait);
  };

  // Background tabs mark output; the tab on screen clears its marks. Every pane knows whether its tab broadcasts.
  useEffect(() => {
    for (const tab of state.tabs) {
      const ids = paneIds(tab.layout);
      for (const id of ids) {
        const item = registry.current.get(id);
        if (!item) continue;
        item.setBroadcast(tab.broadcast, ids.length);
        item.background = tab.id !== state.active;
        if (!item.background) item.clearActivity();
      }
    }
  }, [state]);

  useEffect(() => { registry.current.forEach(item => item.applySettings(settings)); }, [settings]);
  useEffect(() => { setFilesWidth(settings.filesWidth); }, [settings.filesWidth]);

  // Each window's clock: at zero its shells show the ended state.
  const clocks = scopeList.map(scope => `${scope.win.id}=${scope.win.expires_at}`).join();
  useEffect(() => {
    const timers = scopeList.map(({ win: item }) => {
      const left = Date.parse(item.expires_at) - Date.now();
      setExpired(known => (known[item.id] === left <= 0 ? known : { ...known, [item.id]: left <= 0 }));
      return left > 0 ? window.setTimeout(() => setExpired(known => ({ ...known, [item.id]: true })), Math.min(left + 250, 2 ** 31 - 1)) : 0;
    });
    return () => timers.forEach(timer => window.clearTimeout(timer));
    // Keyed on `clocks`: the part of the scopes this depends on.
  }, [clocks]);
  // A window that is over ends its own panes, and only those.
  const overs = scopeList.map(scope => (scope.over ? `${scope.win.id}:${scope.win.status}:${scope.win.end_reason}:${gone[scope.win.id]?.reason ?? ''}` : '')).join();
  useEffect(() => {
    for (const { win: item, over: itemOver } of scopeList) {
      if (!itemOver) continue;
      const ended = item.status !== 'active';
      // Every pane of the window ends with the same title and reason line as the one the server told first.
      const reason = gone[item.id] ?? (ended ? { reason: 'window_ended', detail: item.end_reason } : { reason: 'window_expired', detail: '' });
      registry.current.forEach(entry => { if (windowOf(entry.id) === item.id) entry.endLocally(reason.reason, reason.detail); });
      if (!ended) void client.invalidateQueries({ queryKey: windowKey(item.id) });
    }
    // Keyed on `overs`: the part of the scopes this depends on.
  }, [overs, client]);
  useEffect(() => { if (over) setFinding(false); }, [over, win.id]);

  // Shortcuts while the focus is outside a terminal (the tab strip, the files panel); inside one the pane handles them.
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      const target = event.target as Element | null;
      if (target?.closest?.('.xterm, [role="dialog"]')) return;
      const command = commandOf(event);
      if (!command) return;
      event.preventDefault();
      live.current.run(command);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  // ---- Tabs and panes

  function activate(id: string) {
    const tab = state.tabs.find(item => item.id === id);
    if (!tab) return;
    setState(current => ({ ...current, active: id }));
    requestFocus(tab.focused);
  }

  /** A new tab with one shell, in the window given (the current one when none is). */
  function openTab(target = win.id) {
    if (!scopes.get(target)?.canOpen) return;
    const count = (tabCounts.current.get(target) ?? 0) + 1;
    tabCounts.current.set(target, count);
    const tab = createTab(count);
    owner.current.set(tab.focused, target);
    setState(current => ({ tabs: [...current.tabs, tab], active: tab.id }));
    requestFocus(tab.focused);
  }

  /** Splits a pane; the new shell is in the same window as the pane it splits unless another is given. */
  function splitPane(tabId: string, paneId: string, dir: 'row' | 'column', into = windowOf(paneId)) {
    if (!scopes.get(into)?.canOpen) return;
    const target = state.tabs.find(item => item.id === tabId);
    if (!target) return;
    const { tab, pane: added } = splitTab(target, dir, paneId);
    owner.current.set(added, into);
    setState(current => ({ ...current, tabs: current.tabs.map(item => (item.id === tab.id ? tab : item)) }));
    requestFocus(added);
  }

  function splitActive(dir: 'row' | 'column', into?: number) {
    if (!activeTab) openTab(into);
    else splitPane(activeTab.id, activeTab.focused, dir, into);
  }

  function dropPanes(ids: string[]) {
    ids.forEach(id => {
      registry.current.get(id)?.dispose();
      registry.current.delete(id);
      owner.current.delete(id);
    });
  }

  function removeTabs(ids: Set<string>) {
    setState(current => {
      const index = current.tabs.findIndex(tab => tab.id === current.active);
      const tabs = current.tabs.filter(tab => !ids.has(tab.id));
      let active = current.active;
      if (ids.has(active)) active = (tabs[Math.min(index, tabs.length - 1)] ?? tabs[tabs.length - 1])?.id ?? '';
      const next = tabs.find(tab => tab.id === active);
      requestFocus(next?.focused);
      return { tabs, active };
    });
  }

  function closePane(tabId: string, paneId: string, force = false) {
    if (!force && isRunning(registry.current.get(paneId))) {
      setCloseAsk({ kind: 'pane', tab: tabId, pane: paneId });
      return;
    }
    const tab = state.tabs.find(item => item.id === tabId);
    if (!tab) return;
    dropPanes([paneId]);
    const next = removePane(tab, paneId);
    if (!next) removeTabs(new Set([tabId]));
    else {
      setState(current => ({ ...current, tabs: current.tabs.map(item => (item.id === tabId ? next : item)) }));
      requestFocus(next.focused);
    }
  }

  function closeTab(tabId: string, force = false) {
    const tab = state.tabs.find(item => item.id === tabId);
    if (!tab) return;
    const ids = paneIds(tab.layout);
    if (!force && ids.some(id => isRunning(registry.current.get(id)))) {
      setCloseAsk({ kind: 'tab', tab: tabId });
      return;
    }
    dropPanes(ids);
    removeTabs(new Set([tabId]));
  }

  function closeOthers(tabId: string, force = false) {
    const others = state.tabs.filter(tab => tab.id !== tabId);
    const ids = others.flatMap(tab => paneIds(tab.layout));
    if (!force && ids.some(id => isRunning(registry.current.get(id)))) {
      setCloseAsk({ kind: 'others', tab: tabId });
      return;
    }
    dropPanes(ids);
    setState(current => ({ tabs: current.tabs.filter(tab => tab.id === tabId), active: tabId }));
    requestFocus(state.tabs.find(tab => tab.id === tabId)?.focused);
  }

  function focusPane(tabId: string, paneId: string) {
    setState(current => ({ ...current, tabs: current.tabs.map(tab => (tab.id === tabId && tab.focused !== paneId ? { ...tab, focused: paneId } : tab)) }));
  }

  function toggleMaximize(tabId: string, paneId: string) {
    setState(current => ({
      ...current,
      tabs: current.tabs.map(tab => (tab.id === tabId && paneIds(tab.layout).length > 1 ? { ...tab, maximized: tab.maximized ? null : paneId, focused: paneId } : tab)),
    }));
    requestFocus(paneId);
  }

  function setBroadcast(tabId: string, on: boolean) {
    setState(current => ({ ...current, tabs: current.tabs.map(tab => (tab.id === tabId ? { ...tab, broadcast: on && paneIds(tab.layout).length > 1 } : tab)) }));
  }

  /** The windows a tab's panes are in. */
  const tabScopes = (tab: Tab | undefined) => (tab ? [...new Set(paneIds(tab.layout).map(windowOf))].flatMap(id => scopes.get(id) ?? []) : []);

  /** Broadcast for the tab on screen: off at once, on only with more than one pane, and for root shells or several hosts only after a yes. */
  function toggleBroadcast() {
    if (!activeTab) return;
    const into = tabScopes(activeTab);
    if (activeTab.broadcast) setBroadcast(activeTab.id, false);
    else if (into.every(scope => scope.over)) return;
    else if (paneIds(activeTab.layout).length < 2) toast({ title: t('broadcast.needPanes'), tone: 'info' });
    else if (into.length > 1 || into.some(scope => scope.win.root)) setBroadcastAsk(activeTab.id);
    else setBroadcast(activeTab.id, true);
  }

  function stepTab(delta: number) {
    if (state.tabs.length === 0) return;
    const index = state.tabs.findIndex(tab => tab.id === state.active);
    activate(state.tabs[(index + delta + state.tabs.length) % state.tabs.length].id);
  }

  useEffect(() => {
    const id = pendingOpen.current;
    if (id === null || !scopes.has(id)) return;
    pendingOpen.current = null;
    if (scopes.get(id)!.canOpen) openTab(id);
    else toast({ title: scopes.get(id)!.over ? t('bar.over') : t('bar.full', { max: maxShells }), tone: 'info' });
  });

  // ---- Files panel

  function toggleFiles() {
    if (!filesAllowed || over) return;
    const instant = reducedMotion();
    if (filesPhase === 'closed' || filesPhase === 'closing') setFilesPhase(instant ? 'open' : 'mounted');
    else {
      setFilesPhase(instant ? 'closed' : 'closing');
      focusActive();
    }
  }
  useEffect(() => {
    if (filesPhase === 'mounted') {
      const frame = requestAnimationFrame(() => requestAnimationFrame(() => setFilesPhase('opening')));
      return () => cancelAnimationFrame(frame);
    }
    // The transition's end settles it; this is the backstop for when no transition runs.
    if (filesPhase === 'opening' || filesPhase === 'closing') {
      const timer = window.setTimeout(() => setFilesPhase(phase => (phase === 'opening' ? 'open' : phase === 'closing' ? 'closed' : phase)), 600);
      return () => window.clearTimeout(timer);
    }
  }, [filesPhase]);
  useEffect(() => { if (over && filesPhase !== 'closed') setFilesPhase(reducedMotion() ? 'closed' : 'closing'); }, [over, filesPhase]);
  // The focus moved to a window that may not move files: its panel has nothing to show.
  useEffect(() => { if (!filesAllowed) setFilesPhase('closed'); }, [filesAllowed]);

  function showZoom(size: number) {
    setZoomSize(size);
    window.clearTimeout(zoomTimer.current);
    zoomTimer.current = window.setTimeout(() => setZoomSize(null), 1200);
  }

  function stepFontSize(delta: number) {
    const next = Math.min(fontSizes.max, Math.max(fontSizes.min, settingsRef.current.fontSize + delta));
    update({ fontSize: next });
    showZoom(next);
  }

  // ---- Commands (buttons, shortcuts in a terminal, shortcuts elsewhere)

  function run(command: Command) {
    switch (command) {
      case 'newTab': openTab(); break;
      case 'close': if (activeTab) closePane(activeTab.id, activeTab.focused); break;
      case 'nextTab': stepTab(1); break;
      case 'prevTab': stepTab(-1); break;
      case 'splitRight': splitActive('row'); break;
      case 'splitDown': splitActive('column'); break;
      case 'focusNext': {
        if (!activeTab) break;
        const ids = paneIds(activeTab.layout);
        const next = ids[(ids.indexOf(activeTab.focused) + 1) % ids.length];
        focusPane(activeTab.id, next);
        requestFocus(next);
        bump();
        break;
      }
      case 'maximize': if (activeTab) toggleMaximize(activeTab.id, activeTab.focused); break;
      case 'search': if (activeTab) { setFinding(true); askFind(); } break;
      case 'files': toggleFiles(); break;
      case 'palette': setPaletteOpen(true); break;
      case 'broadcast': toggleBroadcast(); break;
      case 'fontUp': stepFontSize(1); break;
      case 'fontDown': stepFontSize(-1); break;
      case 'fontReset': update({ fontSize: defaults.fontSize }); showZoom(defaults.fontSize); break;
      default: {
        const index = Number(command.slice(3)) - 1;
        const tab = command === 'tab9' ? state.tabs[state.tabs.length - 1] : state.tabs[index];
        if (tab) activate(tab.id);
      }
    }
  }

  live.current = {
    run,
    onReady: (id, window) => {
      if (window) client.setQueryData<WindowDetail>(windowKey(id), known => (known ? { ...known, ...window } : known));
      void client.invalidateQueries({ queryKey: windowKey(id) });
    },
    onEnded: (id, reason, detail, ended) => {
      if (windowGoneReasons.has(reason)) setGone(known => (known[id] ? known : { ...known, [id]: { reason, detail } }));
      if (reason === 'exit') {
        toast({ title: t('pane.exited'), tone: 'info' });
        // Let the shell's last words be read, then close its pane; the last one stays to say what happened.
        window.setTimeout(() => live.current.closeExited(ended), exitCloseDelay);
      }
      void client.invalidateQueries({ queryKey: windowKey(id) });
    },
    closeExited: exited => {
      const tab = state.tabs.find(entry => paneIds(entry.layout).includes(exited.id));
      if (tab && state.tabs.flatMap(entry => paneIds(entry.layout)).length > 1 && exited.getState().phase === 'ended') closePane(tab.id, exited.id, true);
    },
    mayReconnect: (id, reason) => !!scopes.get(id) && !scopes.get(id)!.over && !windowOverReasons.has(reason),
    onFocus: item => {
      const tab = state.tabs.find(entry => paneIds(entry.layout).includes(item.id));
      if (tab && (tab.focused !== item.id || tab.id !== state.active)) {
        setState(current => ({ active: tab.id, tabs: current.tabs.map(entry => (entry.id === tab.id ? { ...entry, focused: item.id } : entry)) }));
      }
    },
    onContextMenu: (item, x, y) => {
      const tab = state.tabs.find(entry => paneIds(entry.layout).includes(item.id));
      if (!tab) return;
      if (tab.focused !== item.id || tab.id !== state.active) {
        setState(current => ({ active: tab.id, tabs: current.tabs.map(entry => (entry.id === tab.id ? { ...entry, focused: item.id } : entry)) }));
      }
      setPaneMenu({ tabId: tab.id, paneId: item.id, x, y, selection: item.getSelection() });
    },
    onZoom: delta => stepFontSize(delta),
    onInput: (data, source) => {
      const tab = state.tabs.find(entry => entry.broadcast && paneIds(entry.layout).includes(source.id));
      if (!tab) return;
      for (const id of paneIds(tab.layout)) if (id !== source.id) registry.current.get(id)?.receive(data);
    },
    confirmPaste: text => new Promise(resolve => setPasteAsk({ text, resolve })),
  };

  // A tab is named after the window of its first pane.
  const title = (tab: Tab) => {
    if (tab.title !== null) return tab.title;
    const name = hostLabel((scopes.get(windowOf(paneIds(tab.layout)[0])) ?? current).win);
    return tab.number > 1 ? `${name} (${tab.number})` : name;
  };
  // A window that is over counts as a host of the workspace only while panes of it are still shown.
  const shownScopes = scopeList.filter(scope => !scope.over || allPanes.some(id => windowOf(id) === scope.win.id));
  const several = shownScopes.length > 1;
  /** Takes a window of another host into the workspace and opens a shell in it. */
  async function attach(id: number) {
    if (!scopes.has(id)) {
      try {
        await client.fetchQuery(windowQuery(id));
      } catch (error) {
        toast({ title: t('hosts.failed'), description: error instanceof Error ? error.message : undefined, tone: 'bad' });
        return;
      }
      setExtra(known => (known.includes(id) || id === primary.id ? known : [...known, id]));
    }
    pendingOpen.current = id;
    bump();
  }
  const marks = (tab: Tab) => {
    const items = paneIds(tab.layout).map(id => registry.current.get(id)?.getState());
    return { activity: items.some(item => item?.activity), ended: items.some(item => item?.phase === 'ended'), broadcast: tab.broadcast };
  };

  const docked = filesPhase === 'open';
  const filesShown = filesPhase === 'opening' || filesPhase === 'open';
  const surface = { '--term-bg': scheme.theme.background, '--term-fg': scheme.theme.foreground, '--files-w': `min(${filesWidth}px, 70%)` } as CSSProperties;
  const focusedPane = activeTab ? registry.current.get(activeTab.focused) : undefined;
  const menuPane = paneMenu ? registry.current.get(paneMenu.paneId) : undefined;
  const menuTab = paneMenu ? state.tabs.find(tab => tab.id === paneMenu.tabId) : undefined;
  const menuTabMultiple = menuTab ? paneIds(menuTab.layout).length > 1 : false;

  const snippetDanger = useMemo(() => new Set(snippets.filter(snippet => matchDangerousPatterns(snippet.command).length > 0).map(snippet => snippet.id)), [snippets]);
  const focusedLive = focusedPane?.getState().phase === 'live';

  /** Types a snippet at the focused pane's prompt; nothing runs until the person presses Enter. */
  function fill(command: string) {
    if (!focusedPane?.insert(command)) focusActive();
  }

  function paletteItems(): PaletteItem[] {
    const noShell = focusedLive ? undefined : t('palette.noShell');
    const full = canOpen ? undefined : over ? t('bar.over') : t('bar.full', { max: maxShells });
    const selection = focusedPane?.getSelection() ?? '';
    const paneCount = activeTab ? paneIds(activeTab.layout).length : 0;
    // A command that leaves the keyboard nowhere gives it back to the terminal.
    const back = (action: () => void) => () => { action(); focusActive(); };
    const command = (name: Command, extra: Partial<PaletteItem> = {}): PaletteItem => ({
      id: `command:${name}`, group: 'command', title: t(`cmd.${name}`), icon: commandIcons[name], shortcut: bindings.find(binding => binding.command === name)?.label, run: back(() => run(name)), ...extra,
    });
    const other = (id: string, label: string, icon: LucideIcon, action: () => void, extra: Partial<PaletteItem> = {}): PaletteItem => ({ id: `command:${id}`, group: 'command', title: label, icon, run: action, ...extra });
    const items: PaletteItem[] = snippets.map(snippet => ({
      id: `snippet:${snippet.id}`, group: 'snippet', title: snippetTitle(snippet), detail: snippet.command, blocked: noShell, danger: snippetDanger.has(snippet.id), run: () => fill(snippet.command),
    }));
    if (state.tabs.length > 1) {
      state.tabs.forEach((tab, index) => {
        if (tab.id !== state.active) items.push({ id: `tab:${tab.id}`, group: 'tab', title: t('palette.goTab', { name: title(tab) }), shortcut: index < 8 ? String(index + 1) : undefined, run: () => activate(tab.id) });
      });
    }
    items.push(command('newTab', { blocked: full }), command('splitRight', { blocked: full }), command('splitDown', { blocked: full }));
    for (const scope of shownScopes) {
      if (scope.win.id === win.id) continue;
      const name = hostLabel(scope.win);
      const blocked = scope.canOpen ? undefined : scope.over ? t('bar.over') : t('bar.full', { max: maxShells });
      items.push(other(`newTabOn:${scope.win.id}`, t('hosts.newTabOn', { name }), Plus, () => openTab(scope.win.id), { blocked }));
      if (activeTab) items.push(other(`splitOn:${scope.win.id}`, t('hosts.splitRightOn', { name }), Columns2, () => splitActive('row', scope.win.id), { blocked }));
    }
    items.push(other('addHost', t('hosts.add'), Server, () => setAddHost(true)));
    if (activeTab) items.push(command('close'), command('search'));
    if (paneCount > 1) items.push(command('focusNext'), command('maximize', activeTab?.maximized ? { title: t('cmd.restore'), icon: Minimize2 } : {}));
    if (activeTab?.broadcast) items.push(command('broadcast', { title: t('broadcast.stop') }));
    else if (activeTab) items.push(command('broadcast', { title: t('broadcast.start'), blocked: over ? t('bar.over') : paneCount < 2 ? t('broadcast.needPanes') : undefined }));
    if (filesAllowed) items.push(command('files', { blocked: over ? t('bar.over') : undefined }));
    if (focusedPane) {
      items.push(other('paste', t('cmd.paste'), ClipboardPaste, () => void focusedPane.pasteFromClipboard(), { blocked: noShell }));
      if (selection) items.push(other('copy', t('cmd.copy'), Copy, () => { void focusedPane.copySelection(); focusActive(); }));
      items.push(other('clear', t('cmd.clear'), Eraser, () => focusedPane.clear()));
    }
    if (selection.trim()) items.push(other('saveSelection', t('cmd.saveSelection'), BookmarkPlus, () => setSnippetsAsk({ start: { command: selection } })));
    items.push(
      other('newSnippet', t('cmd.newSnippet'), BookmarkPlus, () => setSnippetsAsk({ start: { command: '' } })),
      other('snippets', t('cmd.snippets'), Bookmark, () => setSnippetsAsk({ start: null })),
      command('fontUp'), command('fontDown'), command('fontReset'),
      other('appearance', t('cmd.appearance'), Palette, () => setSettingsOpen(true)),
    );
    if (win.can_end && !over) items.push(other('endWindow', t('bar.end'), Unplug, () => setEndAsk(win.id)));
    return items;
  }

  const broadcastScopes = tabScopes(state.tabs.find(tab => tab.id === broadcastAsk));
  const endScope = endAsk === null ? undefined : scopes.get(endAsk);
  const paneInfo = (id: string) => {
    const scope = scopes.get(windowOf(id)) ?? current;
    return { over: scope.over, recorded: scope.win.recorded, host: several ? hostLabel(scope.win) : undefined, root: scope.win.root };
  };
  const hosts = shownScopes.map(scope => ({ id: scope.win.id, name: hostLabel(scope.win), root: scope.win.root, canOpen: scope.canOpen, current: scope.win.id === win.id }));
  const closeTitle = closeAsk?.kind === 'pane' ? t('close.paneTitle') : closeAsk?.kind === 'tab' ? t('close.tabTitle') : t('close.othersTitle');

  return (
    <div className="flex h-full min-h-0 flex-col bg-bg" style={surface}>
      <TopBar
        window={win}
        over={over}
        shells={shells}
        canOpen={canOpen}
        filesOpen={filesShown}
        settingsOpen={settingsOpen}
        onSettingsOpen={setSettingsOpen}
        settings={<SettingsPanel settings={settings} update={update} reset={reset} />}
        shortcuts={<ShortcutsPanel />}
        onNewTab={() => openTab()}
        onSplit={dir => splitActive(dir)}
        onSearch={() => run('search')}
        onPalette={() => run('palette')}
        broadcast={!!activeTab?.broadcast}
        onBroadcast={() => run('broadcast')}
        onFiles={toggleFiles}
        onEnd={() => setEndAsk(win.id)}
        onPopoverClosed={focusActive}
      />
      <TabStrip
        tabs={state.tabs}
        active={state.active}
        title={title}
        marks={marks}
        canOpen={canOpen}
        onActivate={activate}
        onClose={id => closeTab(id)}
        onCloseOthers={id => closeOthers(id)}
        onDuplicate={id => {
          const tab = state.tabs.find(item => item.id === id);
          openTab(tab ? windowOf(tab.focused) : undefined);
        }}
        onRename={(id, value) => setState(current => ({ ...current, tabs: current.tabs.map(tab => (tab.id === id ? { ...tab, title: value } : tab)) }))}
        onReorder={(from, to) => setState(current => {
          const tabs = [...current.tabs];
          const [moved] = tabs.splice(from, 1);
          tabs.splice(to, 0, moved);
          return { ...current, tabs };
        })}
        onNew={() => openTab()}
        hosts={hosts}
        onNewOn={id => openTab(id)}
        onAddHost={() => setAddHost(true)}
        onMenuClosed={focusActive}
      />

      <div className="relative min-h-0 flex-1 overflow-hidden">
        <div className={cx('absolute inset-y-0 left-0 right-0 bg-(--term-bg)', docked && 'md:right-(--files-w)')}>
          {state.tabs.map(tab => (
            <TabView
              key={tab.id}
              tab={tab}
              active={tab.id === state.active}
              panes={pane}
              info={paneInfo}
              onFocusPane={id => focusPane(tab.id, id)}
              onClosePane={id => closePane(tab.id, id)}
              onToggleMaximize={id => toggleMaximize(tab.id, id)}
              onRatio={(splitId, ratio) => setState(current => ({ ...current, tabs: current.tabs.map(item => (item.id === tab.id ? { ...item, layout: setRatio(item.layout, splitId, ratio) } : item)) }))}
            />
          ))}
          {state.tabs.length === 0 && (
            <div className="page-enter grid h-full place-items-center">
              <Button variant="primary" disabled={!canOpen} onClick={() => openTab()}><Plus size={14} aria-hidden />{t('cmd.newTab')}</Button>
            </div>
          )}
          {finding && focusedPane && <FindBar pane={focusedPane} focusKey={findAsked} seed={findSeed} onClose={() => { setFinding(false); focusActive(); }} />}
          {zoomSize !== null && (
            <div role="status" className="ui-pop pointer-events-none absolute left-1/2 top-4 z-30 -translate-x-1/2 rounded-full border border-line-strong bg-panel/90 px-3 py-1 font-mono text-xs font-medium tabular-nums text-fg shadow-float backdrop-blur-sm">
              {zoomSize}px
            </div>
          )}
        </div>

        {filesAllowed && filesPhase !== 'closed' && (
          <div
            className={cx('motion-slow absolute inset-y-0 right-0 z-20 w-[min(340px,100%)] border-l border-line transition-[transform,opacity] max-md:shadow-modal md:w-(--files-w)', !docked && 'shadow-modal')}
            inert={!filesShown}
            style={{ opacity: filesShown ? 1 : 0, transform: filesShown ? 'translateX(0)' : 'translateX(12px)' }}
            onTransitionEnd={event => {
              if (event.target !== event.currentTarget || event.propertyName !== 'transform') return;
              setFilesPhase(phase => (phase === 'opening' ? 'open' : phase === 'closing' ? 'closed' : phase));
            }}
          >
            <div
              role="separator"
              aria-orientation="vertical"
              aria-label={t('files.resize')}
              className="group absolute inset-y-0 -left-[3px] z-10 hidden w-[7px] cursor-col-resize touch-none md:block"
              onPointerDown={event => {
                if (event.button !== 0) return;
                event.preventDefault();
                event.currentTarget.setPointerCapture(event.pointerId);
                const startX = event.clientX;
                const startWidth = filesWidth;
                const parent = event.currentTarget.parentElement?.parentElement?.getBoundingClientRect().width ?? 1200;
                const target = event.currentTarget;
                let width = startWidth;
                const move = (moveEvent: PointerEvent) => {
                  width = Math.round(Math.min(Math.min(900, parent * 0.7), Math.max(240, startWidth + startX - moveEvent.clientX)));
                  setFilesWidth(width);
                };
                const up = () => {
                  target.removeEventListener('pointermove', move);
                  target.removeEventListener('pointerup', up);
                  target.removeEventListener('pointercancel', up);
                  update({ filesWidth: width });
                };
                target.addEventListener('pointermove', move);
                target.addEventListener('pointerup', up);
                target.addEventListener('pointercancel', up);
              }}
            >
              <span aria-hidden className="motion-fast absolute inset-y-0 left-[3px] w-px transition-colors group-hover:bg-accent-fg/60" />
            </div>
            <FilesPanel key={win.id} window={win} queue={queueFor(current)} onClose={toggleFiles} onRefreshWindow={() => void client.invalidateQueries({ queryKey: windowKey(win.id) })} />
          </div>
        )}
      </div>

      <WorkspaceLeaveDialog activeSessions={activeSessions} onStay={focusAfterDialog} />

      <ConfirmDialog
        open={!!closeAsk}
        onOpenChange={open => { if (!open) { setCloseAsk(null); focusAfterDialog(); } }}
        title={closeTitle}
        confirm={t('close.confirm')}
        onConfirm={() => {
          const ask = closeAsk;
          setCloseAsk(null);
          focusAfterDialog();
          if (!ask) return;
          if (ask.kind === 'pane') closePane(ask.tab, ask.pane, true);
          else if (ask.kind === 'tab') closeTab(ask.tab, true);
          else closeOthers(ask.tab, true);
        }}
      >
        {t('close.text')}
      </ConfirmDialog>

      <ConfirmDialog
        open={endAsk !== null}
        onOpenChange={open => { if (!open) { setEndAsk(null); focusAfterDialog(); } }}
        title={several && endScope ? t('hosts.endTitle', { name: hostLabel(endScope.win) }) : t('endWindow.title')}
        confirm={t('endWindow.confirm')}
        pending={endWindow.isPending}
        onConfirm={() => endAsk !== null && endWindow.mutate(endAsk, {
          onSuccess: () => setEndAsk(null),
          onError: error => toast({ title: t('endWindow.failed'), description: error.message, tone: 'bad' }),
        })}
      >
        {t('endWindow.text')}
      </ConfirmDialog>

      <ConfirmDialog
        open={!!broadcastAsk}
        onOpenChange={open => { if (!open) { setBroadcastAsk(null); focusAfterDialog(); } }}
        title={t(broadcastScopes.length > 1 ? 'broadcast.hostsTitle' : 'broadcast.rootTitle')}
        confirm={t('broadcast.rootConfirm')}
        onConfirm={() => {
          if (broadcastAsk) setBroadcast(broadcastAsk, true);
          setBroadcastAsk(null);
          focusAfterDialog();
        }}
      >
        {broadcastScopes.length > 1 ? (
          <>
            {t('broadcast.hostsText', { count: broadcastScopes.length })}
            <span className="mt-2 flex flex-wrap gap-1.5">
              {broadcastScopes.map(scope => (
                <span key={scope.win.id} className={cx('rounded px-1.5 py-px font-mono text-xs', scope.win.root ? 'bg-bad-soft text-bad-text' : 'bg-panel-2 text-fg')}>{hostLabel(scope.win)}</span>
              ))}
            </span>
          </>
        ) : t('broadcast.rootText')}
      </ConfirmDialog>

      <AddHostDialog
        open={addHost}
        attached={scopeList.map(scope => scope.win.id)}
        onOpenChange={setAddHost}
        onPick={id => { setAddHost(false); void attach(id); }}
        onClosed={focusAfterDialog}
      />

      <PasteDialog
        ask={pasteAsk}
        onNeverAsk={() => update({ confirmMultiline: false })}
        onDone={text => {
          pasteAsk?.resolve(text);
          setPasteAsk(null);
          focusAfterDialog();
        }}
      />

      <PaletteDialog open={paletteOpen} onOpenChange={setPaletteOpen} items={paletteItems()} onClosed={focusActive} />

      <SnippetsDialog
        open={!!snippetsAsk}
        start={snippetsAsk?.start ?? null}
        canFill={focusedLive}
        onFill={snippet => {
          setSnippetsAsk(null);
          // Once the dialog has let go of the keyboard.
          window.setTimeout(() => fill(snippet.command), 0);
        }}
        onOpenChange={open => { if (!open) setSnippetsAsk(null); }}
        onClosed={focusAfterDialog}
      />

      <DropdownMenu open={!!paneMenu} onOpenChange={open => { if (!open) setPaneMenu(null); }}>
        <DropdownMenuTrigger asChild>
          <span aria-hidden style={{ position: 'fixed', left: paneMenu?.x ?? 0, top: paneMenu?.y ?? 0, width: 0, height: 0 }} />
        </DropdownMenuTrigger>
        <DropdownMenuContent
          align="start"
          // Host names make the items longer: with several hosts the menu takes the width they need.
          className={shownScopes.length > 1 ? 'w-max max-w-80' : 'w-52'}
          onCloseAutoFocus={event => {
            event.preventDefault();
            if (skipFocusAfterMenu.current) {
              skipFocusAfterMenu.current = false;
              return;
            }
            focusActive();
          }}
        >
          {paneMenu && (
            <>
              <DropdownMenuItem disabled={!paneMenu.selection} onSelect={() => { void menuPane?.copySelection(); }}>
                <Copy size={14} aria-hidden className="text-muted" />{tTerm('menu.copy')}
              </DropdownMenuItem>
              <DropdownMenuItem disabled={menuPane?.getState().phase !== 'live'} onSelect={() => { void menuPane?.pasteFromClipboard(); }}>
                <ClipboardPaste size={14} aria-hidden className="text-muted" />{tTerm('menu.paste')}
              </DropdownMenuItem>
              <DropdownMenuItem
                disabled={!paneMenu.selection}
                onSelect={() => {
                  skipFocusAfterMenu.current = true;
                  setFindSeed(prev => ({ text: paneMenu.selection, key: (prev?.key ?? 0) + 1 }));
                  setFinding(true);
                  askFind();
                }}
              >
                <Search size={14} aria-hidden className="text-muted" />{tTerm('menu.findSelection')}
              </DropdownMenuItem>
              <DropdownMenuItem
                disabled={!paneMenu.selection.trim()}
                onSelect={() => {
                  skipFocusAfterMenu.current = true;
                  setSnippetsAsk({ start: { command: paneMenu.selection } });
                }}
              >
                <BookmarkPlus size={14} aria-hidden className="text-muted" />{t('cmd.saveSelection')}
              </DropdownMenuItem>
              <DropdownMenuItem onSelect={() => menuPane?.clear()}>
                <Eraser size={14} aria-hidden className="text-muted" />{tTerm('menu.clear')}
              </DropdownMenuItem>
              <DropdownMenuSeparator />
              <DropdownMenuItem disabled={!canOpen} onSelect={() => splitPane(paneMenu.tabId, paneMenu.paneId, 'row')}>
                <Columns2 size={14} aria-hidden className="text-muted" />{tTerm('menu.splitRight')}
              </DropdownMenuItem>
              <DropdownMenuItem disabled={!canOpen} onSelect={() => splitPane(paneMenu.tabId, paneMenu.paneId, 'column')}>
                <Rows2 size={14} aria-hidden className="text-muted" />{tTerm('menu.splitDown')}
              </DropdownMenuItem>
              {shownScopes.filter(scope => scope.win.id !== win.id).slice(0, 4).map(scope => (
                <DropdownMenuItem key={scope.win.id} disabled={!scope.canOpen} onSelect={() => splitPane(paneMenu.tabId, paneMenu.paneId, 'row', scope.win.id)}>
                  <Server size={14} aria-hidden className="shrink-0 text-muted" />
                  <Tooltip content={hostLabel(scope.win)}>
                    <span className="truncate">{t('hosts.splitRightOn', { name: hostLabel(scope.win) })}</span>
                  </Tooltip>
                </DropdownMenuItem>
              ))}
              <DropdownMenuItem disabled={!menuTab?.broadcast && (!menuTabMultiple || over)} onSelect={toggleBroadcast}>
                <RadioTower size={14} aria-hidden className={menuTab?.broadcast ? 'text-warn' : 'text-muted'} />{t(menuTab?.broadcast ? 'broadcast.stop' : 'cmd.broadcast')}
              </DropdownMenuItem>
              <DropdownMenuItem disabled={!menuTabMultiple} onSelect={() => toggleMaximize(paneMenu.tabId, paneMenu.paneId)}>
                {menuTab?.maximized === paneMenu.paneId
                  ? <Minimize2 size={14} aria-hidden className="text-muted" />
                  : <Maximize2 size={14} aria-hidden className="text-muted" />}
                {tTerm(menuTab?.maximized === paneMenu.paneId ? 'menu.restore' : 'menu.maximize')}
              </DropdownMenuItem>
              {filesAllowed && (
                <>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem disabled={over} onSelect={toggleFiles}>
                    <FolderTree size={14} aria-hidden className="text-muted" />{tTerm(filesShown ? 'menu.closeFiles' : 'menu.openFiles')}
                  </DropdownMenuItem>
                </>
              )}
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  );
}
