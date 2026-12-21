import { ChevronUp, Sparkles, Undo2, X } from 'lucide-react';
import { Suspense, useEffect, useMemo, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { useTranslation } from 'react-i18next';
import { ChartSelectionProvider, type ChartControls } from '../../../packages/ui/src/chartSelection.js';
import { askAboutTrends, capturePageSelection } from '../../lib/assistantDock';
import { exceedsSelectionBudget, maxFollowups, chartAttachment } from '../../genui/selection';
import { Button } from '../Button';
import { IconButton } from '../IconButton';
import { Popover, PopoverContent, PopoverTrigger } from '../Popover';

export function selectionShortcut(event: KeyboardEvent, { clear, undo, canUndo }: Pick<ChartControls, 'clear' | 'undo' | 'canUndo'>) {
  if (event.defaultPrevented || event.repeat || event.isComposing || event.keyCode === 229 || event.altKey || event.shiftKey) return;
  const cancel = event.key === 'Escape' && !event.ctrlKey && !event.metaKey;
  const revert = canUndo && event.ctrlKey !== event.metaKey && (event.key.toLowerCase() === 'z' || event.code === 'KeyZ');
  if (!cancel && !revert) return;
  const target = event.target as HTMLElement | null;
  if (target?.isContentEditable || target?.closest?.('input, textarea, select, [contenteditable]:not([contenteditable="false"]), [role="textbox"], .xterm, .cm-editor, .monaco-editor, .assistant-dock, .assistant-chat')) return;
  if (document.body.style.pointerEvents === 'none' || document.querySelector('[aria-modal="true"], [role="dialog"][data-state="open"], [role="menu"][data-state="open"]')) return;
  event.preventDefault();
  if (cancel) clear();
  else undo();
}

function SelectionBar({ entries, clear, undo, canUndo, remove, accept, scope, onAsk }: ChartControls & { scope: string; onAsk?: () => void }) {
  const attachments = useMemo(() => entries.map(entry => chartAttachment(entry.scope ?? scope, entry)), [entries, scope]);
  const tooLarge = useMemo(() => exceedsSelectionBudget(attachments), [attachments]);
  const { t } = useTranslation(tooLarge || entries.length === maxFollowups ? ['ui', 'assistant'] : 'ui');
  const warning = tooLarge ? t('assistant:errors.selection_too_large')
    : entries.length === maxFollowups ? t('assistant:followup.limit', { count: maxFollowups }) : undefined;
  const last = entries.at(-1);
  const action = last?.action;
  const count = t('chart.picked', { count: entries.length });
  useEffect(() => {
    const handle = (event: KeyboardEvent) => selectionShortcut(event, { clear, undo, canUndo });
    window.addEventListener('keydown', handle);
    return () => window.removeEventListener('keydown', handle);
  }, [clear, undo, canUndo]);
  const bar = (
    <div data-chart-actions="" data-export-hide="" className={onAsk ? 'sticky bottom-2 z-10 mx-auto mt-2 w-fit max-w-full print:hidden' : 'fixed inset-x-0 bottom-5 z-30 mx-auto w-fit max-w-[94vw] print:hidden'}>
      <div className="page-enter flex flex-wrap items-center justify-center gap-1 rounded-xl border border-line-strong bg-panel p-1.5 shadow-lg">
        {last && <Popover>
          <PopoverTrigger asChild>
            <button type="button" className="motion-fast flex min-w-0 items-center gap-1 rounded-md px-1.5 py-1 text-xs tabular-nums text-muted transition-colors hover:bg-panel-2 hover:text-fg">
              <span role="status" className={warning ? 'max-w-[min(45vw,24rem)] text-left text-warn' : 'max-w-[min(35vw,24rem)] truncate'}>
                {warning ?? (entries.length === 1 ? last.item.label : count)}
              </span>
              <ChevronUp size={13} aria-hidden className="shrink-0" />
            </button>
          </PopoverTrigger>
          <PopoverContent side="top" aria-label={count} className="ui-scroll max-h-[min(55vh,26rem)] w-[min(92vw,24rem)] divide-y divide-line p-1">
            {entries.map((entry, index) => (
              <div key={attachments[index].key} className="flex items-center gap-2 px-2 py-1.5">
                <div className="min-w-0 flex-1 text-xs">
                  <div className="font-medium text-fg [overflow-wrap:anywhere]">{entry.item.label}</div>
                  <div title={entry.item.detail} className="truncate text-muted">{entry.capture?.subject?.name ?? entry.scope} · {entry.item.detail}</div>
                </div>
                <IconButton label={t('tags.remove', { word: entry.item.label })} onClick={() => remove(entry)}><X size={14} aria-hidden /></IconButton>
              </div>
            ))}
          </PopoverContent>
        </Popover>}
        {canUndo && <IconButton label={t('chart.undo')} aria-keyshortcuts="Control+Z Meta+Z" onClick={undo}><Undo2 size={14} aria-hidden /></IconButton>}
        {last && action && <Button size="sm" variant="ghost" onClick={() => { action.run(); remove(last); }}>{action.label}</Button>}
        {last && <Button size="sm" variant="primary" className="ml-1" disabled={tooLarge} onClick={() => {
          askAboutTrends(attachments, () => accept(entries));
          onAsk?.();
        }}><Sparkles size={13} aria-hidden />{t('assistant.ask')}</Button>}
        <IconButton label={t(last ? 'chart.clear' : 'dialog.close')} aria-keyshortcuts="Escape" onClick={clear}><X size={14} aria-hidden /></IconButton>
      </div>
    </div>);
  return onAsk ? bar : createPortal(bar, document.body);
}

export function ChartWorkspace({ scope, children, onAsk }: { scope: string; children: ReactNode; onAsk?: () => void }) {
  // Full-page chat has its own composer. Keep the page picks until the reader returns.
  const hidden = scope === '/assistant' || scope.startsWith('/assistant/');
  return <ChartSelectionProvider capture={capturePageSelection} scope={scope} limit={maxFollowups} localControls={!!onAsk} disabled={hidden}
    renderControls={props => <Suspense fallback={null}><SelectionBar {...props} scope={scope} onAsk={onAsk} /></Suspense>}>{children}</ChartSelectionProvider>;
}
