import { RotateCcw, Search, X } from 'lucide-react';
import { useEffect, useState, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useSearchParams } from 'react-router';
import { Badge, Button, EmptyState, FilterSelect, IconButton, Input, SkeletonRows, StaleStrip, Table, TBody, Td, Th, THead, Tooltip, Tr } from '../../ui';
import { postmortemPath, type ActionRow, type useActionItems } from '../postmortem/api';
import { ActionFacts, PastReviews } from '../postmortem/FollowUp';
import { useTimezone } from '../../lib/session';
import { useIncidentOrigin } from './origin';

function useActionFilter() {
  const [params, setParams] = useSearchParams();
  return (status: string, owner: string, exact = false) => {
    const next = new URLSearchParams(params);
    next.delete('page');
    if (status) next.set('action_status', status);
    else next.delete('action_status');
    if (owner.trim()) next.set('owner', owner.trim());
    else next.delete('owner');
    if (exact) next.set('owner_exact', 'true');
    else next.delete('owner_exact');
    setParams(next);
  };
}

export function ActionFilters({ status, owner, exactOwner, username }: {
  status: string; owner: string; exactOwner: boolean; username: string;
}) {
  const { t } = useTranslation('postmortem');
  const { t: list } = useTranslation('incidents');
  const apply = useActionFilter();
  const [input, setInput] = useState(owner);
  const mine = status === 'mine';
  if (mine && !username) return null;
  return (
    <form role="search" className="incident-filters" onSubmit={event => {
      event.preventDefault();
      if (!mine && !exactOwner) apply(status, input);
    }}>
      {username && (
        <Tooltip disabled={mine} content={t('followUps.mineHint', { username })}>
          <Button aria-pressed={mine} variant={mine ? 'primary' : 'secondary'}
            onClick={() => { setInput(''); apply(mine ? '' : 'mine', ''); }}>
            {t('followUps.mine')}
          </Button>
        </Tooltip>
      )}
      {mine ? (
        <span className="text-xs text-muted [overflow-wrap:anywhere]">{t('followUps.mineHint', { username })}</span>
      ) : (
        <>
          <FilterSelect label={list('filters.status')} value={status} onChange={value => apply(value, exactOwner ? owner : input, exactOwner)}
            options={[
              { value: '', label: list('filters.all') },
              { value: 'open', label: t('history.status.open') },
              { value: 'overdue', label: t('items.overdue') },
              { value: 'due_soon', label: t('followUps.dueSoon') },
              { value: 'done', label: t('history.status.done') },
              { value: 'review_due', label: t('followUps.reviewDue') },
              { value: 'review_overdue', label: t('followUps.reviewOverdue') },
            ]} />
          {exactOwner ? (
            <Button className="max-w-full" aria-label={t('followUps.clearOwner', { owner })} onClick={() => apply(status, '')}>
              <span className="truncate">{t('items.owner')} · {owner}</span><X size={14} aria-hidden />
            </Button>
          ) : (
            <div className="relative w-44 max-w-full @max-[480px]:flex-[1_1_136px]">
              <Input type="search" value={input} maxLength={100} className="pe-9"
                aria-label={t('items.owner')} placeholder={t('followUps.owner')}
                onChange={event => {
                  setInput(event.target.value);
                  if (!event.target.value && owner) apply(status, '');
                }} />
              <IconButton type="submit" label={t('followUps.owner')} className="absolute end-0.5 top-0.5">
                <Search size={15} aria-hidden />
              </IconButton>
            </div>
          )}
        </>
      )}
      {(status || owner) && (
        <Button size="sm" variant="ghost" onClick={() => { setInput(''); apply('', ''); }}>
          <RotateCcw size={13} aria-hidden />{list('list.reset')}
        </Button>
      )}
    </form>
  );
}

const wide = 'hidden @[760px]:table-cell';

// A save can reorder the list. Only restore focus when one follow-up still matches.
function actionKey({ postmortem_id, item }: ActionRow) {
  return JSON.stringify(item.id ? [postmortem_id, item.id] : [postmortem_id, item.text, item.owner, item.due, item.type]);
}

export function ActionItemsTable({ query, status, filtered, reset, returnRow }: {
  query: ReturnType<typeof useActionItems>;
  status: string;
  filtered: boolean;
  reset: () => void;
  returnRow: RefObject<string | null>;
}) {
  const { t } = useTranslation('postmortem');
  const { t: list } = useTranslation('incidents');
  const origin = useIncidentOrigin();
  const timezone = useTimezone();
  const apply = useActionFilter();
  const retry = () => void query.refetch();
  useEffect(() => {
    if (!returnRow.current || query.isFetching || !query.data) return;
    const rows = query.data.items;
    const matches = (row: ActionRow) => actionKey(row) === returnRow.current;
    const index = rows.findIndex(matches);
    if (index >= 0 && !rows.slice(index + 1).some(matches) && document.activeElement === document.body) {
      document.getElementById(`follow-up-${index}`)?.focus();
    }
    returnRow.current = null;
  }, [query.data, query.isFetching, returnRow]);
  if (query.isPending) return <SkeletonRows rows={3} label={t('followUps.loading')} />;
  if (!query.data) return (
    <EmptyState tone="bad" title={t('followUps.failed')} action={<Button size="sm" onClick={retry}>{t('retry')}</Button>}>
      {query.error.message}
    </EmptyState>
  );
  return (
    <>
      {status === 'due_soon' && <p className="px-3 py-2 text-xs text-muted">{t('followUps.dueSoonHint')}</p>}
      {(status === 'review_due' || status === 'review_overdue') && (
        <p className="px-3 py-2 text-xs text-muted">{t(status === 'review_due' ? 'followUps.reviewDueHint' : 'followUps.reviewOverdueHint')}</p>
      )}
      {query.isError && <StaleStrip message={list('list.stale')} onRetry={retry} retryLabel={t('retry')} />}
      {query.data.total === 0 ? (
        <EmptyState title={t(filtered ? 'followUps.noMatch' : 'followUps.empty')}
          action={filtered && <Button size="sm" onClick={reset}>{list('list.reset')}</Button>} />
      ) : (
        <Table className="incident-table" busy={query.isPlaceholderData} aria-label={list('views.actions')}>
          <THead><Tr>
            <Th>{t('items.text')}</Th>
            <Th className={`${wide} w-[26%]`}>{t('followUps.source')}</Th>
            <Th className={`${wide} incident-owner-col`}>{t('items.owner')}</Th>
            <Th className={`${wide} incident-time-col text-right`}>{t('items.due')}</Th>
            <Th className={`${wide} incident-state-col text-right`}>{list('filters.status')}</Th>
          </Tr></THead>
          <TBody>
            {query.data.items.map((row, index) => {
              const { item, incident_id, postmortem_id, episode_number, title, service, overdue, due_soon } = row;
              const name = item.owner.trim();
              const owner = name ? (
                <button type="button" className="relative z-10 min-h-6 max-w-full cursor-pointer text-start text-accent-fg underline-offset-2 hover:underline focus-visible:underline"
                  aria-label={t('followUps.onlyOwner', { owner: name })}
                  onClick={() => apply(status === 'mine' ? 'open' : status, name, true)}>
                  {item.owner_kind && <span className="text-muted">{t(`effect.${item.owner_kind}`)} · </span>}{name}
                </button>
              ) : t('history.unassigned');
              const due = item.due ? <time dateTime={item.due} className="tabular-nums">{item.due}</time> : t('items.noDue');
              const state = <Badge tone={overdue ? 'bad' : due_soon ? 'warn' : item.status === 'done' ? 'ok' : 'neutral'}>
                {overdue ? t('items.overdue') : due_soon ? t('followUps.dueSoon') : t(`history.status.${item.status}`)}
              </Badge>;
              const source = episode_number == null
                ? t('rounds.unassigned', { id: postmortem_id })
                : t('history.round', { id: incident_id, number: episode_number });
              const incident = <Link to={`/incidents/${incident_id}`} state={origin}
                className="relative z-10 text-accent-fg underline-offset-2 hover:underline focus-visible:underline"
                aria-label={t('effect.original', { id: incident_id })}>{title || t('effect.original', { id: incident_id })}</Link>;
              return (
                <Tr key={`${postmortem_id}-${item.id ?? index}`} className="relative motion-fast transition-colors hover:bg-panel-2 [&>td]:align-top">
                  <Td className="incident-subject">
                    <Link id={`follow-up-${index}`} to={postmortemPath(incident_id, postmortem_id)} state={origin}
                      onClick={event => {
                        if (!event.ctrlKey && !event.metaKey && !event.shiftKey && !event.altKey) returnRow.current = actionKey(row);
                      }}
                      className="incident-title after:absolute after:inset-0">
                      {item.text}<span className="sr-only"> · {source}</span>
                    </Link>
                    {(item.type || service) && <div className="incident-meta">{[item.type && t(`items.types.${item.type}`), service].filter(Boolean).join(' · ')}</div>}
                    {item.evidence && (
                      <p className="relative z-10 mt-1 w-fit max-w-full cursor-text select-text whitespace-pre-wrap text-[13px] leading-5">
                        <span className="me-2 text-muted">{t('items.evidence')}</span>{item.evidence}
                      </p>
                    )}
                    {(item.status === 'done' || !!item.review_history?.length) && (
                      <div className="relative z-10 mt-1 w-fit max-w-full cursor-text select-text">
                        {item.status === 'done' && <ActionFacts incidentId={incident_id} item={item} observation={row.observation} timezone={timezone} />}
                        <PastReviews item={item} timezone={timezone} />
                      </div>
                    )}
                    <div className="incident-compact">{state}{owner}{due}</div>
                    <div className="incident-compact">{source} · {incident}</div>
                  </Td>
                  <Td className={wide}>{source}<div className="incident-meta">{incident}</div></Td>
                  <Td className={wide}>{owner}</Td>
                  <Td className={`${wide} text-right`}>{due}</Td>
                  <Td className={`${wide} text-right`}>{state}</Td>
                </Tr>
              );
            })}
          </TBody>
        </Table>
      )}
    </>
  );
}
