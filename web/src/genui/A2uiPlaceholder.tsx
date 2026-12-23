import { TriangleAlert } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button } from '../ui/Button';
import { uiText, type UiArgs } from './format';

/** Where an interface block will be, while it is written (or its renderer loads). */
export function A2uiPlaceholder({ shape = '' }: { shape?: string }) {
  const { t } = useTranslation('assistant');
  const plot = ['Chart', 'Diagram', 'Topology', 'Image', 'Video'].includes(shape);
  const rows = ['Table', 'Timeline', 'Steps', 'KeyValue', 'OpsView', 'IncidentCard', 'BarList'].includes(shape);
  return (
    <div role="status" data-draft-shape={shape || undefined} className="picus-a2ui-skeleton flex flex-col gap-2 picus-a2ui-card p-3">
      <span className="text-xs text-dim">{t('a2ui.building')}</span>
      {plot ? <span aria-hidden className="h-44 rounded-lg bg-panel-2" /> : rows ? (
        [1, 2, 3].map(i => <span aria-hidden key={i} className="h-5 rounded bg-panel-2" />)
      ) : <>
        <span aria-hidden className="h-3 w-2/5 rounded bg-panel-2" />
        <span aria-hidden className="h-3 w-4/5 rounded bg-panel-2" />
      </>}
    </div>
  );
}

export function MetricScopeWarning({ args }: { args: UiArgs }) {
  const { t } = useTranslation('assistant');
  const ids = args.presentation?.scope_conflicts;
  if (!ids?.length) return null;
  const labels = args.components.filter(c => ids.includes(String(c.id))).map(c => c.title ?? c.label)
    .filter((text): text is string => typeof text === 'string' && !!text.trim());
  if (!labels.length) return null;
  return <span className="block text-xs leading-5 text-warn [overflow-wrap:anywhere]">{t('a2ui.scopeMismatch', { metrics: [...new Set(labels)].join(' · ') })}</span>;
}

export function A2uiFallback({ args, retry }: { args: UiArgs; retry?: () => void }) {
  const { t } = useTranslation('assistant');
  const text = uiText(args);
  return (
    <div className="flex flex-col gap-1.5 picus-a2ui-card px-3 py-2 text-[13px] leading-5">
      <span className="flex items-center gap-1.5 text-xs text-dim">
        <TriangleAlert size={12} aria-hidden className="shrink-0 text-warn" />
        {t('a2ui.failed')}
        {retry && <Button size="sm" variant="ghost" onClick={retry}>{t('common:retry')}</Button>}
      </span>
      <MetricScopeWarning args={args} />
      {!!args.presentation?.ranking_conflicts?.length && <span className="text-warn">{t('a2ui.rankingMismatch')}</span>}
      {text && <span className="whitespace-pre-wrap break-words text-muted">{text}</span>}
    </div>
  );
}
