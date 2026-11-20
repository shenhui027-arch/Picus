import type { TFunction } from 'i18next';

/**
 * Why the platform sent the model's last draft back, in the reader's language: each problem of the
 * draft_rejected gap by its code. A report saved before the problems had codes, or one whose
 * rejection the server could not tell apart, keeps the server's own detail.
 */
export function draftRejectedDetail(params: Record<string, unknown>, t: TFunction<'investigate'>): unknown {
  if (!Array.isArray(params.problems) || params.problems.length === 0) return params.detail;
  return params.problems
    .map((problem: unknown) => {
      const { code, params: values } = (problem ?? {}) as { code?: unknown; params?: Record<string, unknown> | null };
      if (typeof code !== 'string') return '';
      const shown: Record<string, unknown> = { ...values };
      for (const [key, value] of Object.entries(shown)) {
        if (Array.isArray(value)) shown[key] = value.length > 0 ? value.join(t('draftProblems.listSeparator')) : t('draftProblems.none');
      }
      const context = typeof shown.top_object === 'string' && shown.top_object !== '' ? 'object' : undefined;
      return t(`draftProblems.${code}`, { ...shown, context, defaultValue: code });
    })
    .filter(Boolean)
    .join(t('draftProblems.separator'));
}
