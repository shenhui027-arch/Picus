import { ArrowLeft, Cable, Columns2, FolderTree, Keyboard, Palette, Plus, Rows2, Search, ShieldAlert, Timer, Unplug } from 'lucide-react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatNumber } from '../../../lib/format';
import { Button, Popover, PopoverContent, PopoverTrigger, Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';
import { useDevices } from '../../devices/api';
import { clockText, useNow } from '../clock';
import { privilegeText } from '../parts';
import { maxShells, type WindowDetail } from './api';
import { BarButton, RecordingMark } from './bits';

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

function Separator() {
  return <span aria-hidden className="mx-1 h-4 w-px shrink-0 bg-line" />;
}

export function TopBar({ window: win, over, shells, canOpen, filesOpen, settingsOpen, onSettingsOpen, settings, shortcuts, onNewTab, onSplit, onSearch, onFiles, onEnd, onPopoverClosed }: {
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

  return (
    <div className="flex h-10 shrink-0 items-center gap-1 overflow-x-auto border-b border-panel-2 bg-panel pl-1.5 pr-2 [scrollbar-width:none]">
      <Tooltip content={t('bar.back')}>
        <Link to="/terminal" aria-label={t('bar.back')} className="motion-fast grid size-7 shrink-0 place-items-center rounded-md text-dim transition-colors hover:bg-panel-2 hover:text-fg">
          <ArrowLeft size={15} aria-hidden />
        </Link>
      </Tooltip>
      <span className="flex min-w-[6rem] max-w-[14rem] items-center gap-2 pl-1 sm:min-w-0 sm:max-w-none">
        <span aria-hidden className={cx('size-2 shrink-0 rounded-full motion-base transition-colors', over ? 'bg-dim' : 'bg-ok')} />
        <span className="truncate font-mono text-xs font-medium" title={win.device_name}>{win.device_name}</span>
      </span>
      {win.root ? (
        <Tooltip content={t('bar.rootHint')}>
          <span tabIndex={0} className="flex shrink-0 items-center gap-1 rounded border border-bad-line bg-bad-soft px-1.5 py-px font-mono text-[11px] font-semibold text-bad-text">
            <ShieldAlert size={12} aria-hidden />root
          </span>
        </Tooltip>
      ) : win.privileged ? (
        <Tooltip content={privilegeText(tWho, win.login_user, groups)}>
          <span tabIndex={0} className="flex shrink-0 items-center gap-1 rounded border border-warn/40 bg-warn-soft px-1.5 py-px font-mono text-[11px] font-medium text-warn">
            <ShieldAlert size={12} aria-hidden />{win.login_user}
          </span>
        </Tooltip>
      ) : (
        <span className="shrink-0 rounded bg-panel-2 px-1.5 py-px font-mono text-[11px] text-muted" title={win.shell}>{win.login_user}</span>
      )}
      <Separator />
      <RecordingMark recorded={win.recorded} />

      <span className="min-w-2 flex-1" />

      <Countdown expiresAt={win.expires_at} over={over} />
      <Tooltip content={t('bar.shellsHint', { max: maxShells })}>
        <span tabIndex={0} aria-label={t('bar.shells', { count: shells })} className={cx('flex shrink-0 items-center gap-1 rounded px-1 text-xs tabular-nums', full ? 'text-warn' : 'text-muted')}>
          <Cable size={13} aria-hidden />{formatNumber(shells)}<span className="text-dim">/{formatNumber(maxShells)}</span>
        </span>
      </Tooltip>
      <Separator />

      <BarButton label={openHint ?? t('cmd.newTab')} shortcut={openHint ? undefined : 'T'} disabled={!canOpen} onClick={onNewTab}><Plus size={16} aria-hidden /></BarButton>
      <BarButton label={openHint ?? t('cmd.splitRight')} shortcut={openHint ? undefined : '\\'} disabled={!canOpen} onClick={() => onSplit('row')}><Columns2 size={15} aria-hidden /></BarButton>
      <BarButton label={openHint ?? t('cmd.splitDown')} shortcut={openHint ? undefined : '-'} disabled={!canOpen} onClick={() => onSplit('column')}><Rows2 size={15} aria-hidden /></BarButton>
      <BarButton label={t('cmd.search')} shortcut="F" onClick={onSearch}><Search size={15} aria-hidden /></BarButton>
      {files && <BarButton label={t('cmd.files')} shortcut="E" active={filesOpen} disabled={over} onClick={onFiles}><FolderTree size={15} aria-hidden /></BarButton>}
      <Popover open={settingsOpen} onOpenChange={onSettingsOpen}>
        <PopoverTrigger asChild>
          <BarButton label={t('cmd.appearance')}><Palette size={15} aria-hidden /></BarButton>
        </PopoverTrigger>
        <PopoverContent align="end" className="w-[320px]" onOpenAutoFocus={event => { event.preventDefault(); (event.currentTarget as HTMLElement).focus(); }} tabIndex={-1} data-quiet-focus onCloseAutoFocus={event => { event.preventDefault(); onPopoverClosed(); }}>{settings}</PopoverContent>
      </Popover>
      <Popover>
        <PopoverTrigger asChild>
          <BarButton label={t('cmd.shortcuts')}><Keyboard size={15} aria-hidden /></BarButton>
        </PopoverTrigger>
        <PopoverContent align="end" className="w-[300px]" onOpenAutoFocus={event => { event.preventDefault(); (event.currentTarget as HTMLElement).focus(); }} tabIndex={-1} data-quiet-focus onCloseAutoFocus={event => { event.preventDefault(); onPopoverClosed(); }}>{shortcuts}</PopoverContent>
      </Popover>
      {win.can_end && !over && (
        <>
          <Separator />
          <Button size="sm" variant="danger" onClick={onEnd}><Unplug size={13} aria-hidden />{t('bar.end')}</Button>
        </>
      )}
    </div>
  );
}
