import { BookOpen } from 'lucide-react';
import { useEffect } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useLocation, useSearchParams } from 'react-router';
import { Disclosure } from '../../../packages/ui/src/detail';
import { formatDateTime } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, Button, Panel, SkeletonRows } from '../../ui';
import { isActionItemOverdue } from '../reports/blocks/postmortemTables';
import { PastReviews } from './FollowUp';
import { postmortemPath, usePostmortemView, type PostmortemView } from './api';

export function IncidentHistory({ incidentId }: { incidentId: number }) {
  const { t } = useTranslation('postmortem');
  const { state } = useLocation();
  const episode = state?.historyEpisode;
  const view = usePostmortemView(incidentId, Number.isSafeInteger(episode) && episode > 0 ? `episode_id=${episode}` : '');
  if (view.isPending) return <SkeletonRows rows={2} />;
  if (view.isError) return (
    <div role="alert" className="flex flex-wrap items-center gap-2 text-sm">
      {t('failed')} <Button size="sm" onClick={() => void view.refetch()}>{t('retry')}</Button>
    </div>
  );
  if (!view.data.history?.length) return <p className="text-sm text-muted">{t('history.empty')}</p>;
  return <ReviewHistory incidentId={incidentId} view={view.data} overview />;
}

export function ReviewHistory({ incidentId, view, overview = false }: { incidentId: number; view: PostmortemView; overview?: boolean }) {
  const { t } = useTranslation('postmortem');
  const timezone = useTimezone();
  const { hash, state } = useLocation();
  const [params] = useSearchParams();
  const anchor = overview ? 'overview-history' : 'review-history';
  const selected = view.history?.find(item => hash === `#${anchor}-${item.postmortem_id}`);
  useEffect(() => {
    if (selected) document.getElementById(hash.slice(1))?.focus();
  }, [hash, selected?.postmortem_id]);
  if (!view.history?.length) return null;

  const content = (
      <div className="divide-y divide-line text-[13px] leading-5 [overflow-wrap:anywhere]">
        <p className="mb-2 text-xs text-muted">{t('history.scope')}</p>
        {view.history.map((item, index) => {
          const { incident_id, postmortem_id, episode_number, action_items, same_incident } = item;
          const back = { reviewReturn: {
            overview, incident: incidentId, episode: view.selected_episode_id, review: postmortem_id,
            from: state?.from, assetFrom: state?.assetFrom,
            window: { range: params.get('range'), from: params.get('from'), to: params.get('to') },
          } };
          const actions = action_items.map(action => ({
            ...action, overdue: isActionItemOverdue(action.due, action.status, timezone),
          }));
          const done = actions.filter(action => action.status === 'done').length;
          const overdue = actions.filter(action => action.overdue).length;
          return (
            <article className="scroll-mt-4 py-3" key={postmortem_id}>
              <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
                <Link id={`${anchor}-${postmortem_id}`} state={back} to={postmortemPath(incident_id, postmortem_id)}
                  className="font-medium text-accent-fg hover:underline">
                  {t('history.round', { id: incident_id, number: episode_number })}
                </Link>
                <time className="text-xs tabular-nums text-muted" dateTime={item.started_at}>
                  {formatDateTime(item.started_at, timezone, { dateStyle: 'medium', timeStyle: 'short' })}
                </time>
              </div>
              <div className="mt-1 flex flex-wrap items-baseline gap-x-2 text-xs text-muted">
                <span>{same_incident ? t('history.sameIncident') : t('history.sameService', { service: item.service })}</span>
                {!same_incident && <span>{item.title}</span>}
              </div>
              <p className="my-1.5 line-clamp-2"><span className="me-2 text-muted">{t('history.cause')}</span>{item.root_cause.trim() || '—'}</p>
              {item.case && (
                <div className="mb-1.5 flex flex-wrap items-center gap-2">
                  <Link className="inline-flex items-center gap-1.5 text-accent-fg hover:underline"
                    state={back} to={`/knowledge/documents/${item.case.document_id}`}>
                    <BookOpen size={14} className="shrink-0" aria-hidden />{t('case.link')}
                  </Link>
                  {item.case.stale && <Badge tone="warn">{t('case.stale')}</Badge>}
                </div>
              )}
              {actions.length ? (
                <Disclosure title={t('fields.actionItems')} className="!border-0"
                  defaultOpen={selected ? selected === item : index === 0 && actions.length <= 5}
                  summary={<span className="inline-flex flex-wrap justify-end gap-x-2 tabular-nums">
                    <span>{t('history.done', { count: done })}</span>
                    <span>{t('history.open', { count: actions.length - done - overdue })}</span>
                    {overdue > 0 && <span className="font-medium text-bad-text">{t('history.overdue', { count: overdue })}</span>}
                  </span>}>
                  <ul className="m-0 flex list-none flex-col gap-2.5 p-0">
                    {actions.map((action, i) => (
                      <li key={i} className="flex items-start gap-2">
                        <Badge tone={action.overdue ? 'bad' : action.status === 'done' ? 'ok' : 'neutral'}>
                          {action.overdue ? t('items.overdue') : t(`history.status.${action.status}`)}
                        </Badge>
                        <div className="min-w-0">
                          <div>{action.text}</div>
                          <div className="flex flex-wrap gap-x-2 text-xs text-muted">
                            <span>{action.owner_kind && <>{t(`effect.${action.owner_kind}`)} · </>}{action.owner.trim() || t('history.unassigned')}</span>
                            <span className="tabular-nums">{action.due || t('items.noDue')}</span>
                          </div>
                          {action.evidence && (
                            <p className="mt-1 whitespace-pre-wrap"><span className="me-2 text-muted">{t('items.evidence')}</span>{action.evidence}</p>
                          )}
                          {action.status === 'done' && (
                            <div className="mt-1 text-xs leading-5">
                              <Link state={back} className="text-accent-fg hover:underline"
                                to={postmortemPath(incident_id, postmortem_id) + (action.id ? `#follow-up-${postmortem_id}-${encodeURIComponent(action.id)}` : '')}>
                                {t('effect.review')} · {action.effect ? t(`effect.${action.effect}`) : t('history.unreviewed')}
                              </Link>
                              {action.reviewed_at && action.reviewed_by && <span className="ms-2 text-muted">
                                {t('effect.reviewer', { name: action.reviewed_by, when: formatDateTime(action.reviewed_at, timezone) })}
                              </span>}
                              {action.effect_note && <p className="whitespace-pre-wrap">{action.effect_note}</p>}
                            </div>
                          )}
                          <PastReviews item={action} timezone={timezone} />
                        </div>
                      </li>
                    ))}
                  </ul>
                </Disclosure>
              ) : <span className="text-xs text-muted">{t('items.empty')}</span>}
            </article>
          );
        })}
      </div>
  );
  return overview ? content : <Panel title={t('history.title')}><div className="px-4">{content}</div></Panel>;
}
