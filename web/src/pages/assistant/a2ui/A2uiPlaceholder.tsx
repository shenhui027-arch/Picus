import { TriangleAlert } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button } from '../../../ui/Button';
import { uiText, type UiArgs } from './format';

/** Where an interface block will be, while it is written (or its renderer loads). */
export function A2uiPlaceholder() {
  const { t } = useTranslation('assistant');
  return (
    <div role="status" className="picus-a2ui-skeleton flex flex-col gap-2 rounded-xl border border-panel-2 bg-bg/40 p-3">
      <span className="text-xs text-dim">{t('a2ui.building')}</span>
      <span aria-hidden className="h-3 w-2/5 rounded bg-panel-2" />
      <span aria-hidden className="h-3 w-4/5 rounded bg-panel-2" />
    </div>
  );
}

export function A2uiFallback({ args, retry }: { args: UiArgs; retry?: () => void }) {
  const { t } = useTranslation('assistant');
  const text = uiText(args);
  return (
    <div className="flex flex-col gap-1.5 rounded-xl border border-panel-2 bg-bg/40 px-3 py-2 text-[13px] leading-5">
      <span className="flex items-center gap-1.5 text-xs text-dim">
        <TriangleAlert size={12} aria-hidden className="shrink-0 text-warn" />
        {t('a2ui.failed')}
        {retry && <Button size="sm" variant="ghost" onClick={retry}>{t('common:retry')}</Button>}
      </span>
      {text && <span className="whitespace-pre-wrap break-words text-muted">{text}</span>}
    </div>
  );
}
