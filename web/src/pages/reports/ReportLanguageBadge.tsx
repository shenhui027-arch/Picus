import { Languages } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Badge, Tooltip } from '../../ui';

function baseLang(code?: string): string {
  if (!code) return '';
  return code.trim().toLowerCase().split(/[-_]/)[0] ?? '';
}

/**
 * `ZH` / `EN` badge shown only when a generated report's language differs from the current UI language.
 */
export function ReportLanguageBadge({
  language,
  variant = 'compact',
}: {
  language?: string | null;
  variant?: 'compact' | 'detail';
}) {
  const { t, i18n } = useTranslation('reports');
  const reportBase = baseLang(language ?? undefined);
  const uiBase = baseLang(i18n.resolvedLanguage ?? i18n.language);
  if (!reportBase || !uiBase || reportBase === uiBase) return null;

  const shortCode = reportBase.toUpperCase();
  const langName = t(`language.names.${reportBase}`, { defaultValue: language ?? reportBase });
  const uiLangName = t(`language.names.${uiBase}`, { defaultValue: uiBase.toUpperCase() });

  return (
    <Tooltip content={t('language.mismatchTip', { lang: langName, uiLang: uiLangName })}>
      <span tabIndex={0} className="inline-flex shrink-0 cursor-help rounded outline-offset-2">
        <Badge tone="info">
          <span className="inline-flex items-center gap-1">
            <Languages size={11} aria-hidden />
            <span>
              {variant === 'detail'
                ? t('language.detailBadge', { code: shortCode, lang: langName })
                : shortCode}
            </span>
          </span>
        </Badge>
      </span>
    </Tooltip>
  );
}
