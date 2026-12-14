import { ChevronLeft } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link, useLocation } from 'react-router';

/** Keep the originating round pinned even if the incident reopens while reviewing history. */
export function useReviewReturn() {
  const { t } = useTranslation('postmortem');
  const { state } = useLocation();
  const clue = state?.clueReturn;
  const back = clue ?? state?.reviewReturn;
  if (!back || ![back.incident, back.review].every(id => Number.isSafeInteger(id) && id > 0)) return null;
  if (clue ? typeof clue.action !== 'string' || !/^[\w-]+$/.test(clue.action)
    : !Number.isSafeInteger(back.episode) || back.episode <= 0) return null;
  const overview = !clue && back.overview === true;
  const params = new URLSearchParams(overview ? undefined : { tab: 'postmortem' });
  if (clue) params.set('postmortem_id', String(back.review));
  else if (!overview) params.set('episode_id', String(back.episode));
  const anchor = clue ? `follow-up-${back.review}-${clue.action}` : `${overview ? 'overview' : 'review'}-history-${back.review}`;
  for (const key of ['range', 'from', 'to']) {
    const value = back.window?.[key];
    if (typeof value === 'string' && value) params.set(key, value);
  }
  return (
    <Link className="motion-fast inline-flex items-center gap-1 text-[13px] text-muted transition-colors hover:text-fg"
      to={`/incidents/${back.incident}${params.size ? `?${params}` : ''}#${anchor}`}
      state={{ from: back.from, assetFrom: back.assetFrom, reviewReturn: clue?.reviewReturn, historyEpisode: overview ? back.episode : undefined }}>
      <ChevronLeft size={14} aria-hidden />{clue ? t('effect.back') : t(overview ? 'history.backOverview' : 'history.back', { id: back.incident })}
    </Link>
  );
}
