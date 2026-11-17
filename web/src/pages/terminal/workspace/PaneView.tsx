import { Maximize2, Minimize2, RotateCcw, Unplug, X } from 'lucide-react';
import { useEffect, useRef, useSyncExternalStore, type CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Button, Spinner } from '../../../ui';
import { cx } from '../../../ui/cx';
import { clockText, useNow } from '../clock';
import { BarButton, RecordingMark, useEndText, windowOverReasons } from './bits';
import type { Box } from './layout';
import type { TerminalPane } from './pane';

/** Under this much idle time left, the pane says when it will be closed for idling. */
const idleWarnMs = 120_000;

function IdleChip({ pane }: { pane: TerminalPane }) {
  const { t } = useTranslation('terminalWorkspace');
  const now = useNow(1000);
  const { idleTimeout, lastKey } = pane.getState();
  const left = idleTimeout * 1000 - (now - lastKey);
  if (!idleTimeout || left > idleWarnMs) return null;
  return (
    <span role="timer" className="ui-reveal pointer-events-none absolute right-3 top-2 z-10 rounded-md border border-warn/40 bg-warn-soft px-2 py-0.5 text-xs tabular-nums text-warn">
      {t('pane.idle', { time: clockText(left) })}
    </span>
  );
}

export function PaneView({ pane, box, index, multiple, focused, maximized, hidden, windowOver, recorded, onEndWindow, onFocus, onClose, onToggleMaximize }: {
  pane: TerminalPane;
  box: Box;
  index: number;
  multiple: boolean;
  focused: boolean;
  maximized: boolean;
  hidden: boolean;
  windowOver: boolean;
  recorded: boolean;
  onEndWindow?: () => void;
  onFocus: () => void;
  onClose: () => void;
  onToggleMaximize: () => void;
}) {
  const { t } = useTranslation('terminalWorkspace');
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
  const ending = ended && state.ending ? endText(state.ending) : null;
  const canReconnect = ended && !windowOver && !windowOverReasons.has(state.ending?.reason ?? '');
  const showHeader = multiple && !maximized;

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
          <span aria-hidden className={cx('size-1.5 rounded-full motion-base transition-colors', state.phase === 'live' ? 'bg-ok' : connecting ? 'bg-warn' : 'bg-line-strong')} />
          <span className="min-w-0 flex-1 truncate">{t(`pane.phase.${state.phase}`)}</span>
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
        <div className={cx('motion-slow absolute inset-0 py-1 pl-2 transition-opacity', ended && 'opacity-35')}>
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

        {state.phase === 'live' && <IdleChip pane={pane} />}

        {ending && (
          <div className="absolute inset-0 grid place-items-center p-4">
            <div role="status" className="page-enter flex max-w-[340px] flex-col gap-3 rounded-[10px] border border-line-strong bg-panel p-4 shadow-2xl shadow-black/60">
              <div className="flex items-start gap-2.5">
                <span className="grid size-8 shrink-0 place-items-center rounded-lg bg-panel-2 text-muted"><Unplug size={16} aria-hidden /></span>
                <div className="min-w-0">
                  <p className="text-[13px] font-semibold leading-5">{ending.title}</p>
                  {ending.note && <p className="mt-0.5 break-words text-xs leading-4 text-muted">{ending.note}</p>}
                  {canReconnect && state.ending?.reason === 'exit' && <p className="mt-0.5 text-xs leading-4 text-muted">{t('pane.windowStillOpen')}</p>}
                </div>
              </div>
              <div className="flex justify-end gap-2">
                {multiple && !windowOver && <Button size="sm" variant="ghost" onClick={onClose}>{t('pane.close')}</Button>}
                {/* The shell exited on its own: the window stays open for another, or ends here. */}
                {canReconnect && state.ending?.reason === 'exit' && onEndWindow && (
                  <Button size="sm" variant="ghost" onClick={onEndWindow}>{t('pane.endWindow')}</Button>
                )}
                {!canReconnect && (
                  <Link to="/terminal" className="motion-fast inline-flex h-7 items-center rounded-lg border border-line-strong px-2.5 text-[13px] font-medium transition-colors hover:bg-panel-2">{t('state.back')}</Link>
                )}
                {canReconnect && (
                  // Not focused on its own: keys typed into the ended pane must not press it. Enter in the pane does.
                  <Button size="sm" variant="primary" tabIndex={-1} aria-keyshortcuts="Enter" onMouseDown={event => event.preventDefault()} onClick={() => pane.reconnect()}>
                    <RotateCcw size={13} aria-hidden />{t('pane.reconnect')}<span aria-hidden className="text-[11px] opacity-60">↵</span>
                  </Button>
                )}
              </div>
            </div>
          </div>
        )}

        {multiple && (
          <div aria-hidden className={cx('motion-fast pointer-events-none absolute inset-0 ring-1 ring-inset transition-shadow', focused ? 'ring-accent-fg/35' : 'ring-transparent')} />
        )}
      </div>
    </section>
  );
}
