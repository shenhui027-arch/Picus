import { useQueryClient } from '@tanstack/react-query';
import { AArrowDown, AArrowUp, ALargeSmall, ArrowRightToLine, Bookmark, BookmarkPlus, ClipboardPaste, Columns2, Copy, Eraser, FolderTree, Maximize2, Minimize2, Palette, Plus, RadioTower, Rows2, Search, ShieldAlert, Unplug, X, type LucideIcon } from 'lucide-react';
import { useEffect, useId, useMemo, useReducer, useRef, useState, type CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, ConfirmDialog, Dialog, DialogContent, DialogFooter, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger, Switch, toast } from '../../../ui';
import { cx } from '../../../ui/cx';
import { windowOverReasons } from './bits';
import { maxShells, useEndWindow, windowKey, type TerminalWindow, type WindowDetail } from './api';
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

/** The workspace of one usable window: tabs of split panes, each pane one shell, and the files panel. */
export function Workspace({ window: win, fetchedAt }: { window: WindowDetail; fetchedAt: number }) {
  const { t } = useTranslation('terminalWorkspace');
  const { t: tTerm } = useTranslation('terminal', { keyPrefix: 'workspace' });
  const client = useQueryClient();
  const { settings, update, reset } = useTerminalSettings();
  const endWindow = useEndWindow(win.id);
  const [state, setState] = useState<State>(() => {
    const tab = createTab();
    return { tabs: [tab], active: tab.id };
  });
  const [, bump] = useReducer((count: number) => count + 1, 0);
  const [expired, setExpired] = useState(() => Date.parse(win.expires_at) <= Date.now());
  // A shell was ended because the window is over (voided, expired on the Edge): the reason, before the window detail says so.
  const [gone, setGone] = useState<{ reason: string; detail: string } | null>(null);
  const [finding, setFinding] = useState(false);
  // Counts the find commands: each one (not a change of pane) puts the keyboard in the find field.
  const [findAsked, askFind] = useReducer((count: number) => count + 1, 0);
  const [findSeed, setFindSeed] = useState<{ text: string; key: number } | null>(null);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [closeAsk, setCloseAsk] = useState<CloseAsk | null>(null);
  const [endAsk, setEndAsk] = useState(false);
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

  const over = win.status !== 'active' || expired || gone !== null;
  const activeTab = state.tabs.find(tab => tab.id === state.active);
  const allPanes = state.tabs.flatMap(tab => paneIds(tab.layout));
  const activeSessions = over ? 0 : allPanes.filter(id => isRunning(registry.current.get(id))).length;
  // Shells in other browser tabs count against the window's limit too; the server's count includes them.
  const shells = over ? 0 : Math.max(activeSessions, win.active_sessions ?? 0);
  const canOpen = !over && shells < maxShells;
  const filesAllowed = win.upload || win.download;
  const scheme = schemeById(settings.scheme);

  // Everything a pane calls back into is read through this ref, so the panes never hold a stale closure.
  const live = useRef({
    run: (_command: Command) => {},
    onReady: (_window: TerminalWindow | undefined) => {},
    onFocus: (_pane: TerminalPane) => {},
    onContextMenu: (_pane: TerminalPane, _x: number, _y: number) => {},
    onZoom: (_delta: number) => {},
    onInput: (_data: Uint8Array<ArrayBuffer>, _pane: TerminalPane) => {},
    confirmPaste: (_text: string): Promise<string | null> => Promise.resolve(null),
    onEnded: (_reason: string, _detail: string, _pane: TerminalPane) => {},
    closeExited: (_pane: TerminalPane) => {},
    mayReconnect: (_reason: string): boolean => false,
  });
  const hooks = useMemo<PaneHooks>(() => ({
    windowId: win.id,
    onCommand: command => live.current.run(command),
    onReady: window => live.current.onReady(window),
    onFocus: pane => live.current.onFocus(pane),
    onContextMenu: (item, x, y) => live.current.onContextMenu(item, x, y),
    onZoom: delta => live.current.onZoom(delta),
    onInput: (data, source) => live.current.onInput(data, source),
    confirmPaste: text => live.current.confirmPaste(text),
    separator: () => t('pane.separator'),
    gapNotice: () => t('pane.gap'),
    onEnded: (reason, detail, ended) => live.current.onEnded(reason, detail, ended),
    mayReconnect: reason => live.current.mayReconnect(reason),
    // The server's count of shells drops once it sees the close; until then it still counts the closed pane.
    onClosed: () => void client.invalidateQueries({ queryKey: windowKey(win.id) }),
  }), [win.id, t, client]);

  const pane = (id: string) => {
    let found = registry.current.get(id);
    if (!found) {
      found = new TerminalPane(id, hooks, settingsRef.current);
      found.subscribe(bump);
      registry.current.set(id, found);
    }
    return found;
  };

  const queue = useMemo(() => new TransferQueue(win.id, {
    onFinished: () => {
      void client.invalidateQueries({ queryKey: ['terminal', 'files', win.id] });
      void client.invalidateQueries({ queryKey: windowKey(win.id) });
    },
    onConflict: item => conflictHandler.current?.(item),
  }), [win.id, client]);
  useEffect(() => { queue.setLimit(win.max_transfers ?? null, win.transfers_used ?? 0, fetchedAt); }, [queue, win.max_transfers, win.transfers_used, fetchedAt]);

  // Leaving the page closes every shell. Deferred a tick so React's development double run does not.
  useEffect(() => {
    window.clearTimeout(disposeTimer.current);
    const panes = registry.current;
    return () => {
      window.clearTimeout(zoomTimer.current);
      disposeTimer.current = window.setTimeout(() => {
        panes.forEach(item => item.dispose());
        panes.clear();
        queue.dispose();
      }, 0);
    };
  }, [queue]);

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

  // The window's clock: at zero every shell shows the ended state.
  useEffect(() => {
    const left = Date.parse(win.expires_at) - Date.now();
    if (left <= 0) { setExpired(true); return; }
    setExpired(false);
    const timer = window.setTimeout(() => setExpired(true), Math.min(left + 250, 2 ** 31 - 1));
    return () => window.clearTimeout(timer);
  }, [win.expires_at]);
  useEffect(() => {
    if (!over) return;
    const ended = win.status !== 'active';
    // Every pane ends with the same title and reason line as the one the server told first.
    const reason = gone ?? (ended ? { reason: 'window_ended', detail: win.end_reason } : { reason: 'window_expired', detail: '' });
    registry.current.forEach(item => item.endLocally(reason.reason, reason.detail));
    setFinding(false);
    if (!ended) void client.invalidateQueries({ queryKey: windowKey(win.id) });
  }, [over, gone, win.status, win.end_reason, win.id, client]);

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

  function openTab() {
    if (!canOpen) return;
    const tab = createTab();
    setState(current => ({ tabs: [...current.tabs, tab], active: tab.id }));
    requestFocus(tab.focused);
  }

  function splitPane(tabId: string, paneId: string, dir: 'row' | 'column') {
    if (!canOpen) return;
    const target = state.tabs.find(item => item.id === tabId);
    if (!target) return;
    const { tab, pane: added } = splitTab(target, dir, paneId);
    setState(current => ({ ...current, tabs: current.tabs.map(item => (item.id === tab.id ? tab : item)) }));
    requestFocus(added);
  }

  function splitActive(dir: 'row' | 'column') {
    if (!canOpen || !activeTab) {
      if (!activeTab && canOpen) openTab();
      return;
    }
    splitPane(activeTab.id, activeTab.focused, dir);
  }

  function dropPanes(ids: string[]) {
    ids.forEach(id => {
      registry.current.get(id)?.dispose();
      registry.current.delete(id);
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

  /** Broadcast for the tab on screen: off at once, on only with more than one pane, and for root shells only after a yes. */
  function toggleBroadcast() {
    if (!activeTab) return;
    if (activeTab.broadcast) setBroadcast(activeTab.id, false);
    else if (over) return;
    else if (paneIds(activeTab.layout).length < 2) toast({ title: t('broadcast.needPanes'), tone: 'info' });
    else if (win.root) setBroadcastAsk(activeTab.id);
    else setBroadcast(activeTab.id, true);
  }

  function stepTab(delta: number) {
    if (state.tabs.length === 0) return;
    const index = state.tabs.findIndex(tab => tab.id === state.active);
    activate(state.tabs[(index + delta + state.tabs.length) % state.tabs.length].id);
  }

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
    onReady: window => {
      if (window) client.setQueryData<WindowDetail>(windowKey(win.id), current => (current ? { ...current, ...window } : current));
      void client.invalidateQueries({ queryKey: windowKey(win.id) });
    },
    onEnded: (reason, detail, ended) => {
      if (windowGoneReasons.has(reason)) setGone(current => current ?? { reason, detail });
      if (reason === 'exit') {
        toast({ title: t('pane.exited'), tone: 'info' });
        // Let the shell's last words be read, then close its pane; the last one stays to say what happened.
        window.setTimeout(() => live.current.closeExited(ended), exitCloseDelay);
      }
      void client.invalidateQueries({ queryKey: windowKey(win.id) });
    },
    closeExited: exited => {
      const tab = state.tabs.find(entry => paneIds(entry.layout).includes(exited.id));
      if (tab && state.tabs.flatMap(entry => paneIds(entry.layout)).length > 1 && exited.getState().phase === 'ended') closePane(tab.id, exited.id, true);
    },
    mayReconnect: reason => !over && !windowOverReasons.has(reason),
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

  const baseTitle = `${win.root ? 'root' : win.login_user}@${win.device_name}`;
  const title = (tab: Tab) => tab.title ?? (tab.number > 1 ? `${baseTitle} (${tab.number})` : baseTitle);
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
    if (win.can_end && !over) items.push(other('endWindow', t('bar.end'), Unplug, () => setEndAsk(true)));
    return items;
  }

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
        onNewTab={openTab}
        onSplit={splitActive}
        onSearch={() => run('search')}
        onPalette={() => run('palette')}
        broadcast={!!activeTab?.broadcast}
        onBroadcast={() => run('broadcast')}
        onFiles={toggleFiles}
        onEnd={() => setEndAsk(true)}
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
        onDuplicate={() => openTab()}
        onRename={(id, value) => setState(current => ({ ...current, tabs: current.tabs.map(tab => (tab.id === id ? { ...tab, title: value } : tab)) }))}
        onReorder={(from, to) => setState(current => {
          const tabs = [...current.tabs];
          const [moved] = tabs.splice(from, 1);
          tabs.splice(to, 0, moved);
          return { ...current, tabs };
        })}
        onNew={openTab}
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
              windowOver={over}
              recorded={win.recorded}
              onFocusPane={id => focusPane(tab.id, id)}
              onClosePane={id => closePane(tab.id, id)}
              onToggleMaximize={id => toggleMaximize(tab.id, id)}
              onRatio={(splitId, ratio) => setState(current => ({ ...current, tabs: current.tabs.map(item => (item.id === tab.id ? { ...item, layout: setRatio(item.layout, splitId, ratio) } : item)) }))}
            />
          ))}
          {state.tabs.length === 0 && (
            <div className="page-enter grid h-full place-items-center">
              <Button variant="primary" disabled={!canOpen} onClick={openTab}><Plus size={14} aria-hidden />{t('cmd.newTab')}</Button>
            </div>
          )}
          {finding && focusedPane && <FindBar pane={focusedPane} focusKey={findAsked} seed={findSeed} onClose={() => { setFinding(false); focusActive(); }} />}
          {zoomSize !== null && (
            <div role="status" className="ui-pop pointer-events-none absolute left-1/2 top-4 z-30 -translate-x-1/2 rounded-full border border-line-strong bg-panel/90 px-3 py-1 font-mono text-xs font-medium tabular-nums text-fg shadow-lg shadow-black/50 backdrop-blur-sm">
              {zoomSize}px
            </div>
          )}
        </div>

        {filesAllowed && filesPhase !== 'closed' && (
          <div
            className={cx('motion-slow absolute inset-y-0 right-0 z-20 w-[min(340px,100%)] border-l border-line transition-transform max-md:shadow-2xl max-md:shadow-black/50 md:w-(--files-w)', !docked && 'shadow-2xl shadow-black/50')}
            style={{ transform: filesShown ? 'translateX(0)' : 'translateX(100%)' }}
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
            <FilesPanel window={win} queue={queue} onClose={toggleFiles} onRefreshWindow={() => void client.invalidateQueries({ queryKey: windowKey(win.id) })} />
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
        open={endAsk}
        onOpenChange={open => { if (!open) { setEndAsk(false); focusAfterDialog(); } }}
        title={t('endWindow.title')}
        confirm={t('endWindow.confirm')}
        pending={endWindow.isPending}
        onConfirm={() => endWindow.mutate(undefined, {
          onSuccess: () => setEndAsk(false),
          onError: error => toast({ title: t('endWindow.failed'), description: error.message, tone: 'bad' }),
        })}
      >
        {t('endWindow.text')}
      </ConfirmDialog>

      <ConfirmDialog
        open={!!broadcastAsk}
        onOpenChange={open => { if (!open) { setBroadcastAsk(null); focusAfterDialog(); } }}
        title={t('broadcast.rootTitle')}
        confirm={t('broadcast.rootConfirm')}
        onConfirm={() => {
          if (broadcastAsk) setBroadcast(broadcastAsk, true);
          setBroadcastAsk(null);
          focusAfterDialog();
        }}
      >
        {t('broadcast.rootText')}
      </ConfirmDialog>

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
          className="w-52"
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
