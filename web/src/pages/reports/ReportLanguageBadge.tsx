import { useTranslation } from 'react-i18next';
import { Badge, Tooltip } from '../../ui';

function baseLang(code?: string): string {
  if (!code) return '';
  return code.trim().toLowerCase().split(/[-_]/)[0] ?? '';
}

/**
 * Compact `ZH` / `EN` badge shown only when a generated report's language differs from the current UI language.
 */
export function ReportLanguageBadge({ language }: { language?: string | null }) {
  const { t, i18n } = useTranslation('reports');
  const reportBase = baseLang(language ?? undefined);
  const uiBase = baseLang(i18n.resolvedLanguage ?? i18n.language);
  if (!reportBase || !uiBase || reportBase === uiBase) return null;

  const shortCode = reportBase.toUpperCase();
  const langName = t(`language.names.${reportBase}`, { defaultValue: language ?? reportBase });

  return (
    <Tooltip content={t('language.mismatchTip', { lang: langName })}>
      <span tabIndex={0} className="inline-flex shrink-0 cursor-help rounded outline-offset-2">
        <Badge tone="neutral">{shortCode}</Badge>
      </span>
    </Tooltip>
  );
}
