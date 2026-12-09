import { useTranslation } from 'react-i18next';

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
