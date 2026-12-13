import { useTranslation } from 'react-i18next';
import { Badge } from '../../ui';
import type { PostmortemStatus } from './api';

/** The list and overview only need a status, not the postmortem editor. */
export function PostmortemBadge({ status, named, reopened }: { status: PostmortemStatus; named?: boolean; reopened?: boolean }) {
  const { t } = useTranslation('postmortem');
  if (reopened) return <Badge tone="neutral">{t(`previous.${status}`)}</Badge>;
  return <Badge tone={status === 'confirmed' ? 'ok' : 'neutral'}>{t(named ? `mark.${status}` : `status.${status}`)}</Badge>;
}
