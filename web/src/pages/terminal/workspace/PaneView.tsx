import { ArrowDown, Check, Maximize2, Minimize2, RadioTower, RotateCcw, Unplug, X } from 'lucide-react';
import { useEffect, useRef, useSyncExternalStore, type CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Button, Spinner } from '../../../ui';
import { cx } from '../../../ui/cx';
import { clockText, useNow } from '../clock';
import { BarButton, RecordingMark, useEndText, windowOverReasons } from './bits';
import type { Box } from './layout';
import { idleWarnMs, type TerminalPane } from './pane';
import { isMac } from './shortcuts';

function IdleChip({ pane }: { pane: TerminalPane }) {
  const { t } = useTranslation('terminalWorkspace');
  const now = useNow(1000);
  const { idleTimeout, lastKey } = pane.getState();
  const left = idleTimeout * 1000 - (now - lastKey);
  if (!idleTimeout || left > idleWarnMs) return null;
  return (
    <span role="timer" className="ui-reveal rounded-md border border-warn/40 bg-warn-soft px-2 py-0.5 text-xs tabular-nums text-warn">
      {t('pane.idle', { time: clockText(left) })}
    </span>
  );
}

export function PaneView({ pane, box, index, multiple, focused, maximized, hidden, windowOver, recorded, host, root, onFocus, onClose, onToggleMaximize }: {
  pane: TerminalPane;
  box: Box;
  index: number;
  multiple: boolean;
  focused: boolean;
  maximized: boolean;
  hidden: boolean;
  windowOver: boolean;
  recorded: boolean;
  /** The pane's host, shown when the workspace holds shells of several hosts. */
  host?: string;
  root?: boolean;
  onFocus: () => void;
  onClose: () => void;
  onToggleMaximize: () => void;
}) {
  const { t } = useTranslation('terminalWorkspace');
  const { t: tTerm } = useTranslation('terminal', { keyPrefix: 'workspace' });
  const container = useRef<HTMLDivElement>(null);
  const state = useSyncExternalStore(pane.subscribe, pane.getState);
  const endText = useEndText();

  useEffect(() => {
    if (!container.current) return;
    pane.attach(container.current);
    return () => pane.detach();
  }, [pane]);

  const style: CSSProperties = { left: `${box.x * 100}%`, top: `${box.y * 100}%`, width: `${box.w * 100}%`, height: `${box.h * 100}%` };
  const ended = state.phase === 'ended';
  const connecting = state.phase === 'connecting';
  const reconnecting = state.phase === 'reconnecting';
  const ending = ended && state.ending ? endText(state.ending) : null;
  const canReconnect = ended && !windowOver && !windowOverReasons.has(state.ending?.reason ?? '');
  const showHeader = multiple && !maximized;
  // With other hosts in the workspace, a pane whose window is over is closed, not left for the list.
  const elsewhere = host !== undefined;

  return (
    <section
      aria-label={t('pane.label', { index })}
      style={style}
      inert={hidden || undefined}
      className={cx('term-in absolute flex min-h-0 min-w-0 flex-col', hidden && 'invisible')}
      onPointerDownCapture={onFocus}
    >
      {showHeader && (
        <header
          className={cx('motion-fast flex h-6 shrink-0 select-none items-center gap-1.5 border-b border-panel-2 bg-panel pl-2 pr-0.5 text-[11px] transition-colors', focused ? 'text-fg' : 'text-dim')}
          onDoubleClick={onToggleMaximize}
        >
          <span className="tabular-nums">{index}</span>
          <span aria-hidden className={cx('size-1.5 rounded-full motion-base transition-colors', state.phase === 'live' ? 'bg-ok' : connecting || reconnecting ? 'bg-warn' : 'bg-dim')} />
          {host && <span className={cx('min-w-0 shrink truncate font-mono', root ? 'text-bad-text' : focused ? 'text-fg' : 'text-muted')} title={host}>{host}</span>}
          <span className={cx('min-w-0 flex-1 truncate', host && 'text-dim')}>{t(`pane.phase.${state.phase}`)}</span>
          <BarButton label={t('cmd.maximize')} shortcut="Z" onClick={onToggleMaximize} className="size-5"><Maximize2 size={11} aria-hidden /></BarButton>
          <BarButton label={t('cmd.closePane')} shortcut="W" onClick={onClose} className="size-5 hover:bg-bad-soft hover:text-bad-text"><X size={12} aria-hidden /></BarButton>
        </header>
      )}
      {maximized && (
        <div className="absolute right-2 top-2 z-20">
          <BarButton label={t('cmd.restore')} shortcut="Z" onClick={onToggleMaximize} className="bg-panel/80"><Minimize2 size={13} aria-hidden /></BarButton>
        </div>
      )}
      <div className="relative min-h-0 flex-1">
        <div className={cx('motion-slow absolute inset-0 py-1 pl-2 transition-opacity', ended ? 'opacity-35' : reconnecting && 'opacity-60')}>
          <div ref={container} className="size-full" />
        </div>

        <div
          aria-hidden={!connecting}
          className={cx('motion-base pointer-events-none absolute inset-0 grid place-items-center transition-opacity', connecting ? 'opacity-100 delay-300' : 'opacity-0')}
        >
          <span role={connecting ? 'status' : undefined} className="flex items-center gap-2.5 rounded-lg border border-line bg-panel/90 px-3 py-1.5 text-xs text-muted shadow-lg shadow-black/40">
            <Spinner size={13} />{t('pane.opening')}<span aria-hidden className="text-line-strong">·</span><RecordingMark recorded={recorded} />
          </span>
        </div>

        {reconnecting && (
          <div className="pointer-events-none absolute inset-x-0 top-3 z-10 grid place-items-center">
            <span role="status" className="ui-reveal flex items-center gap-2 rounded-lg border border-warn/50 bg-panel/95 px-3 py-1.5 text-xs font-medium text-warn shadow-lg shadow-black/40">
              <Spinner size={13} />{t('pane.reconnecting')}
            </span>
          </div>
        )}

        {state.phase === 'live' && (
          <div className={cx('pointer-events-none absolute top-2 z-10 flex flex-col items-end gap-1', maximized ? 'right-11' : 'right-3')}>
            {state.broadcast && (
              <span role="status" className="ui-reveal flex items-center gap-1 rounded-md border border-warn/50 bg-warn-soft px-2 py-0.5 text-xs font-medium text-warn shadow-lg shadow-black/40">
                <RadioTower size={12} aria-hidden />{t('broadcast.on')}
              </span>
            )}
            <IdleChip pane={pane} />
          </div>
        )}

        {state.scrolledUp && !ending && (
          <button
            type="button"
            onMouseDown={event => event.preventDefault()}
            onClick={() => pane.scrollToBottom()}
            className="ui-reveal motion-fast absolute bottom-3 right-4 z-20 inline-flex h-7 items-center gap-1 rounded-full border border-line-strong bg-panel/90 px-2.5 text-xs font-medium text-fg shadow-lg shadow-black/50 backdrop-blur-sm transition-colors hover:bg-panel-2"
          >
            <ArrowDown size={13} aria-hidden />{tTerm('scrollToBottom')}
          </button>
        )}

        {state.copied && (
          <span role="status" className="ui-reveal pointer-events-none absolute bottom-3 left-1/2 z-20 inline-flex -translate-x-1/2 items-center gap-1 rounded-full border border-ok-line bg-ok-soft px-2.5 py-0.5 text-xs font-medium text-ok shadow-lg shadow-black/40">
            <Check size={12} aria-hidden />{tTerm('copied')}
          </span>
        )}

        {state.linkHover && typeof window !== 'undefined' && (
          <div
            role="tooltip"
            style={{
              left: Math.min(Math.max(8, state.linkHover.x + 12), Math.max(8, window.innerWidth - 280)),
              top: state.linkHover.y > 48 ? state.linkHover.y - 38 : state.linkHover.y + 18,
            }}
            className="ui-pop pointer-events-none fixed z-50 flex max-w-[264px] items-center gap-1.5 rounded-md border border-line-strong bg-panel-2 px-2 py-1 text-xs text-fg shadow-lg shadow-black/50"
          >
            <span className="shrink-0 font-medium text-accent-fg">{tTerm(isMac ? 'link.hintMac' : 'link.hint')}</span>
            <span className="min-w-0 truncate font-mono text-[11px] text-dim">{state.linkHover.uri}</span>
          </div>
        )}

        {ending && (
          <div className="absolute inset-0 grid place-items-center p-4">
            <div role="status" className="page-enter flex max-w-[340px] flex-col gap-3 rounded-[10px] border border-line-strong bg-panel p-4 shadow-2xl shadow-black/60">
              <div className="flex items-start gap-2.5">
                <span className="grid size-8 shrink-0 place-items-center rounded-lg bg-panel-2 text-muted"><Unplug size={16} aria-hidden /></span>
                <div className="min-w-0">
                  <p className="text-[13px] font-semibold leading-5">{ending.title}</p>
                  {ending.note && <p className="mt-0.5 break-words text-xs leading-4 text-muted">{ending.note}</p>}
                </div>
              </div>
              <div className="flex justify-end gap-2">
                {(windowOver ? elsewhere : multiple) && <Button size="sm" variant="ghost" onClick={onClose}>{t('pane.close')}</Button>}
                {!canReconnect && !elsewhere && (
                  <Link to="/terminal" className="motion-fast inline-flex h-7 items-center rounded-lg border border-line-strong px-2.5 text-[13px] font-medium transition-colors hover:bg-panel-2">{t('state.back')}</Link>
                )}
                {canReconnect && (
                  // Not auto-focused: keys typed into the ended pane stay there; Enter in the pane or Tab + Enter here reconnects.
                  <Button size="sm" variant="primary" aria-keyshortcuts="Enter" onMouseDown={event => event.preventDefault()} onClick={() => pane.reconnect()}>
                    <RotateCcw size={13} aria-hidden />{t('pane.reconnect')}<span aria-hidden className="text-[11px] opacity-60">↵</span>
                  </Button>
                )}
              </div>
            </div>
          </div>
        )}

        {multiple && (
          <div
            aria-hidden
            className={cx(
              'motion-fast pointer-events-none absolute inset-0 ring-1 ring-inset transition-shadow',
              state.broadcast && state.phase === 'live' ? (focused ? 'ring-warn/80' : 'ring-warn/40') : focused ? 'ring-accent-fg/35' : 'ring-transparent',
            )}
          />
        )}
      </div>
    </section>
  );
}
