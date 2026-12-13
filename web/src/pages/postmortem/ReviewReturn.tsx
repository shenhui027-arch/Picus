import { ChevronLeft } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link, useLocation } from 'react-router';

/** Keep the originating round pinned even if the incident reopens while reviewing history. */
export function useReviewReturn() {
  const { t } = useTranslation('postmortem');
  const { state } = useLocation();
  const back = state?.reviewReturn;
  if (!back || ![back.incident, back.episode, back.review].every(id => Number.isSafeInteger(id) && id > 0)) return null;
  const params = new URLSearchParams({ tab: 'postmortem', episode_id: String(back.episode) });
  for (const key of ['range', 'from', 'to']) {
    const value = back.window?.[key];
    if (typeof value === 'string' && value) params.set(key, value);
  }
  return (
    <Link className="motion-fast inline-flex items-center gap-1 text-[13px] text-muted transition-colors hover:text-fg"
      to={`/incidents/${back.incident}?${params}#review-history-${back.review}`} state={{ from: back.from, assetFrom: back.assetFrom }}>
      <ChevronLeft size={14} aria-hidden />{t('history.back', { id: back.incident })}
    </Link>
  );
}
