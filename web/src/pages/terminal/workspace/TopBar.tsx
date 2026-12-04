import { ArrowLeft, Cable, Columns2, FolderTree, Keyboard, MoreHorizontal, Palette, Plus, RadioTower, Rows2, Search, SquareChevronRight, Timer, Unplug } from 'lucide-react';
import { useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatNumber } from '../../../lib/format';
import { Button, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, IconButton, Popover, PopoverContent, PopoverTrigger, Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';
import { useDevices } from '../../devices/api';
import { clockText, useNow } from '../clock';
import { Identity, privilegeText } from '../parts';
import { maxShells, type WindowDetail } from './api';
import { BarButton, Kbd, RecordingMark } from './bits';
import { keyLabel } from './shortcuts';

/** Under five minutes left, the countdown turns to a warning. */
const warnMs = 5 * 60_000;

function Countdown({ expiresAt, over }: { expiresAt: string; over: boolean }) {
  const { t } = useTranslation('terminalWorkspace');
  const now = useNow(1000);
  const left = Date.parse(expiresAt) - now;
  const warn = !over && left <= warnMs;
  return (
    <Tooltip content={t('bar.remainingHint')}>
      <span role="timer" tabIndex={0} aria-label={t('bar.remaining')} className={cx('motion-base flex shrink-0 items-center gap-1 rounded px-1 text-xs tabular-nums transition-colors', over ? 'text-dim' : warn ? 'font-semibold text-warn' : 'text-muted')}>
        <Timer size={13} aria-hidden />
        {over ? t('bar.over') : clockText(left)}
      </span>
    </Tooltip>
  );
}

/** The end of a More-menu item: why it is disabled, else its shortcut. */
function MenuTrail({ shortcut, reason }: { shortcut?: string; reason?: string }) {
  if (reason) return <span className="ml-auto pl-4 text-xs text-dim">{reason}</span>;
  return shortcut ? <span className="ml-auto pl-4"><Kbd>{keyLabel(shortcut)}</Kbd></span> : null;
}

function Separator() {
  return <span aria-hidden className="mx-1 hidden h-4 w-px shrink-0 bg-line sm:inline-block" />;
}

export function TopBar({ window: win, over, shells, canOpen, filesOpen, settingsOpen, onSettingsOpen, settings, shortcuts, onNewTab, onSplit, onSearch, onPalette, broadcast, onBroadcast, onFiles, onEnd, onPopoverClosed }: {
  window: WindowDetail;
  over: boolean;
  shells: number;
  canOpen: boolean;
  filesOpen: boolean;
  settingsOpen: boolean;
  onSettingsOpen: (open: boolean) => void;
  settings: ReactNode;
  shortcuts: ReactNode;
  onNewTab: () => void;
  onSplit: (dir: 'row' | 'column') => void;
  onSearch: () => void;
  onPalette: () => void;
  /** The tab on screen broadcasts what is typed to all its panes. */
  broadcast: boolean;
  onBroadcast: () => void;
  onFiles: () => void;
  onEnd: () => void;
  onPopoverClosed: () => void;
}) {
  const { t } = useTranslation('terminalWorkspace');
  const { t: tWho } = useTranslation('terminal', { keyPrefix: 'who' });
  const devices = useDevices();
  const groups = devices.data?.items.find(d => d.id === win.device_id)?.facts.terminal?.privileged_groups;
  const files = win.upload || win.download;
  const full = shells >= maxShells;
  const openHint = full ? t('bar.full', { max: maxShells }) : undefined;
  const [shortcutsOpen, setShortcutsOpen] = useState(false);
  const afterMenu = useRef<(() => void) | null>(null);

  return (
    <div className="flex shrink-0 flex-wrap items-center gap-1 border-b border-panel-2 bg-panel py-1 pl-1.5 pr-2 sm:h-10 sm:flex-nowrap sm:overflow-x-auto sm:py-0 [scrollbar-width:none]">
      <Tooltip content={t('bar.back')}>
        <Link to="/terminal" aria-label={t('bar.back')} className="motion-fast grid size-7 shrink-0 place-items-center rounded-md text-dim transition-colors hover:bg-panel-2 hover:text-fg">
          <ArrowLeft size={15} aria-hidden />
        </Link>
      </Tooltip>
      <span className="flex min-w-0 flex-1 items-center gap-2 pl-1 sm:flex-initial">
        <span aria-hidden className={cx('size-2 shrink-0 rounded-full motion-base transition-colors', over ? 'bg-dim' : 'bg-ok')} />
        <Tooltip content={win.device_name}>
          <span tabIndex={0} className="truncate rounded-sm font-mono text-xs font-medium outline-offset-2">{win.device_name}</span>
        </Tooltip>
      </span>
      {win.root ? (
        <Tooltip content={t('bar.rootHint')}>
          <span tabIndex={0} className="inline-flex shrink-0 rounded-md outline-offset-2">
            <Identity root user={win.login_user} size="sm" />
          </span>
        </Tooltip>
      ) : win.privileged ? (
        <Tooltip content={privilegeText(tWho, win.login_user, groups)}>
          <span tabIndex={0} className="inline-flex min-w-0 max-w-[38%] rounded-md outline-offset-2 sm:max-w-none sm:shrink-0">
            <Identity root={false} privileged user={win.login_user} size="sm" className="max-w-full" />
          </span>
        </Tooltip>
      ) : (
        <Tooltip content={`${win.login_user} · ${win.shell}`}>
          <span tabIndex={0} className="inline-flex min-w-0 max-w-[38%] rounded-md outline-offset-2 sm:max-w-none sm:shrink-0">
            <Identity root={false} user={win.login_user} size="sm" className="max-w-full" />
          </span>
        </Tooltip>
      )}
      <div className="order-last flex min-w-0 basis-full items-center gap-1 px-1 sm:contents">
        <Separator />
        <RecordingMark recorded={win.recorded} />
        <span className="min-w-2 flex-1" />
        <Countdown expiresAt={win.expires_at} over={over} />
        <Tooltip content={t('bar.shellsHint', { max: maxShells })}>
          <span tabIndex={0} aria-label={t('bar.shells', { count: shells })} className={cx('flex shrink-0 items-center gap-1 rounded px-1 text-xs tabular-nums', full ? 'text-warn' : 'text-muted')}>
            <Cable size={13} aria-hidden />{formatNumber(shells)}<span className="text-dim">/{formatNumber(maxShells)}</span>
          </span>
        </Tooltip>
      </div>
      <Separator />

      <div className="relative flex shrink-0 items-center gap-1">
        <div className="hidden items-center gap-1 sm:flex">
          <BarButton label={openHint ?? t('cmd.newTab')} shortcut={openHint ? undefined : 'T'} disabled={!canOpen} onClick={onNewTab}><Plus size={16} aria-hidden /></BarButton>
          <BarButton label={openHint ?? t('cmd.splitRight')} shortcut={openHint ? undefined : '\\'} disabled={!canOpen} onClick={() => onSplit('row')}><Columns2 size={15} aria-hidden /></BarButton>
          <BarButton label={openHint ?? t('cmd.splitDown')} shortcut={openHint ? undefined : '-'} disabled={!canOpen} onClick={() => onSplit('column')}><Rows2 size={15} aria-hidden /></BarButton>
          <BarButton label={t('cmd.search')} shortcut="F" onClick={onSearch}><Search size={15} aria-hidden /></BarButton>
          <BarButton label={t('cmd.palette')} shortcut="P" onClick={onPalette}><SquareChevronRight size={15} aria-hidden /></BarButton>
          <BarButton label={t(broadcast ? 'broadcast.stop' : 'cmd.broadcast')} shortcut="B" aria-pressed={broadcast} disabled={over && !broadcast} onClick={onBroadcast} className={broadcast ? '!bg-warn-soft !text-warn' : undefined}><RadioTower size={15} aria-hidden /></BarButton>
          {files && <BarButton label={t('cmd.files')} shortcut="E" active={filesOpen} disabled={over} onClick={onFiles}><FolderTree size={15} aria-hidden /></BarButton>}
        </div>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <IconButton label={t('bar.more')} tooltip={false} className="sm:hidden"><MoreHorizontal size={16} aria-hidden /></IconButton>
          </DropdownMenuTrigger>
          <DropdownMenuContent onCloseAutoFocus={event => {
            const action = afterMenu.current;
            afterMenu.current = null;
            if (!action) return;
            event.preventDefault();
            action();
          }}>
            <DropdownMenuItem disabled={!canOpen} aria-keyshortcuts={canOpen ? 'Alt+Shift+T' : undefined} onSelect={() => { afterMenu.current = onNewTab; }}><Plus size={15} aria-hidden />{t('cmd.newTab')}<MenuTrail shortcut={canOpen ? 'T' : undefined} reason={openHint} /></DropdownMenuItem>
            <DropdownMenuItem disabled={!canOpen} aria-keyshortcuts={canOpen ? 'Alt+Shift+\\' : undefined} onSelect={() => { afterMenu.current = () => onSplit('row'); }}><Columns2 size={15} aria-hidden />{t('cmd.splitRight')}<MenuTrail shortcut={canOpen ? '\\' : undefined} reason={openHint} /></DropdownMenuItem>
            <DropdownMenuItem disabled={!canOpen} aria-keyshortcuts={canOpen ? 'Alt+Shift+-' : undefined} onSelect={() => { afterMenu.current = () => onSplit('column'); }}><Rows2 size={15} aria-hidden />{t('cmd.splitDown')}<MenuTrail shortcut={canOpen ? '-' : undefined} reason={openHint} /></DropdownMenuItem>
            <DropdownMenuItem aria-keyshortcuts="Alt+Shift+F" onSelect={() => { afterMenu.current = onSearch; }}><Search size={15} aria-hidden />{t('cmd.search')}<MenuTrail shortcut="F" /></DropdownMenuItem>
            <DropdownMenuItem aria-keyshortcuts="Alt+Shift+P" onSelect={() => { afterMenu.current = onPalette; }}><SquareChevronRight size={15} aria-hidden />{t('cmd.palette')}<MenuTrail shortcut="P" /></DropdownMenuItem>
            <DropdownMenuItem disabled={over && !broadcast} aria-keyshortcuts="Alt+Shift+B" onSelect={() => { afterMenu.current = onBroadcast; }}><RadioTower size={15} aria-hidden className={broadcast ? 'text-warn' : undefined} />{t(broadcast ? 'broadcast.stop' : 'cmd.broadcast')}<MenuTrail shortcut="B" /></DropdownMenuItem>
            {files && <DropdownMenuItem disabled={over} aria-keyshortcuts={over ? undefined : 'Alt+Shift+E'} onSelect={() => { afterMenu.current = onFiles; }}><FolderTree size={15} aria-hidden />{t('cmd.files')}<MenuTrail shortcut={over ? undefined : 'E'} /></DropdownMenuItem>}
            <DropdownMenuItem onSelect={() => { afterMenu.current = () => onSettingsOpen(true); }}><Palette size={15} aria-hidden />{t('cmd.appearance')}</DropdownMenuItem>
            <DropdownMenuItem onSelect={() => { afterMenu.current = () => setShortcutsOpen(true); }}><Keyboard size={15} aria-hidden />{t('cmd.shortcuts')}</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
        {/* On phones the menu opens these panels after closing, using their hidden triggers as anchors. */}
        <Popover open={settingsOpen} onOpenChange={onSettingsOpen}>
          <PopoverTrigger asChild>
            <BarButton label={t('cmd.appearance')} className="max-sm:invisible max-sm:absolute max-sm:right-0"><Palette size={15} aria-hidden /></BarButton>
          </PopoverTrigger>
          <PopoverContent align="end" className="w-[320px] max-w-[calc(100vw_-_16px)]" onOpenAutoFocus={event => { event.preventDefault(); (event.currentTarget as HTMLElement).focus(); }} tabIndex={-1} data-quiet-focus onCloseAutoFocus={event => { event.preventDefault(); onPopoverClosed(); }}>{settings}</PopoverContent>
        </Popover>
        <Popover open={shortcutsOpen} onOpenChange={setShortcutsOpen}>
          <PopoverTrigger asChild>
            <BarButton label={t('cmd.shortcuts')} className="max-sm:invisible max-sm:absolute max-sm:right-0"><Keyboard size={15} aria-hidden /></BarButton>
          </PopoverTrigger>
          <PopoverContent align="end" className="w-[300px] max-w-[calc(100vw_-_16px)]" onOpenAutoFocus={event => { event.preventDefault(); (event.currentTarget as HTMLElement).focus(); }} tabIndex={-1} data-quiet-focus onCloseAutoFocus={event => { event.preventDefault(); onPopoverClosed(); }}>{shortcuts}</PopoverContent>
        </Popover>
      </div>
      {win.can_end && !over && (
        <>
          <Separator />
          <Button size="sm" variant="danger" onClick={onEnd}><Unplug size={13} aria-hidden />{t('bar.end')}</Button>
        </>
      )}
    </div>
  );
}
