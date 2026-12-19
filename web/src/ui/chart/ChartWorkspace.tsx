import { Sparkles, Undo2, X } from 'lucide-react';
import { useEffect, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { useTranslation } from 'react-i18next';
import { ChartSelectionProvider, type ChartControls } from '../../../packages/ui/src/chartSelection.js';
import { askAboutTrends } from '../../lib/assistantDock';
import { maxFollowups } from '../../pages/assistant/a2ui/followup';
import { Button } from '../Button';
import { IconButton } from '../IconButton';
import { Tooltip } from '../Tooltip';

function SelectionBar({ entries, clear, undo, scope, onAsk }: ChartControls & { scope: string; onAsk?: () => void }) {
  const { t } = useTranslation('ui');
  const last = entries[entries.length - 1];
  const action = last.action;
  useEffect(() => {
    function cancel(event: KeyboardEvent) {
      if (event.key === 'Escape' && !event.defaultPrevented && !document.querySelector('[aria-modal="true"]')) clear();
    }
    window.addEventListener('keydown', cancel);
    return () => window.removeEventListener('keydown', cancel);
  }, [clear]);
  const bar = (
    <div data-chart-actions="" data-export-hide="" className={onAsk ? 'sticky bottom-2 z-10 mx-auto mt-2 w-fit max-w-full print:hidden' : 'fixed inset-x-0 bottom-5 z-40 mx-auto w-fit max-w-[94vw] print:hidden'}>
      <div className="page-enter flex items-center gap-1 rounded-xl border border-line-strong bg-panel py-1.5 pr-1.5 pl-3 shadow-lg">
        <Tooltip content={<span className="whitespace-pre-line">{entries.map(e => e.item.label).join('\n')}</span>}>
          <span tabIndex={0} role="status" className="max-w-[min(35vw,24rem)] truncate text-xs tabular-nums text-muted">
            {entries.length === maxFollowups ? t('telemetry:traffic.limit') : entries.length === 1 ? last.item.label : t('chart.picked', { count: entries.length })}
          </span>
        </Tooltip>
        {entries.length > 1 && <IconButton label={t('chart.undo')} onClick={undo}><Undo2 size={14} aria-hidden /></IconButton>}
        {action && <Button size="sm" variant="ghost" onClick={() => { action.run(); clear(); }}>{action.label}</Button>}
        <Button size="sm" className="ml-1" onClick={() => {
          askAboutTrends(entries.map(({ source, item }) => ({
            key: JSON.stringify([scope, source, item.key]), label: item.label, detail: item.detail,
          })));
          clear();
          onAsk?.();
        }}><Sparkles size={13} aria-hidden />{t('assistant.ask')}</Button>
        <IconButton label={t('chart.clear')} onClick={clear}><X size={14} aria-hidden /></IconButton>
      </div>
    </div>);
  return onAsk ? bar : createPortal(bar, document.body);
}

export function ChartWorkspace({ scope, children, onAsk }: { scope: string; children: ReactNode; onAsk?: () => void }) {
  return <ChartSelectionProvider scope={scope} limit={maxFollowups}
    renderControls={props => <SelectionBar {...props} scope={scope} onAsk={onAsk} />}>{children}</ChartSelectionProvider>;
}
