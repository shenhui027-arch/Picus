import { useTranslation } from 'react-i18next';
import { SkeletonRows as Rows } from '../../packages/ui/src/data.js';

/** Placeholder rows while a list loads. */
export function SkeletonRows({ rows = 3, label, className }: { rows?: number; label?: string; className?: string }) {
  const { t } = useTranslation('common');
  return <Rows label={label ?? t('loading')} rows={rows} className={className} />;
}
