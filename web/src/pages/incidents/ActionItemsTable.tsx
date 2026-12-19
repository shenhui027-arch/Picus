import { CalendarRange, RotateCcw, Search, X } from 'lucide-react';
import { useEffect, useState, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useSearchParams } from 'react-router';
import { Badge, Button, EmptyState, FilterSelect, IconButton, Input, LegendItem, Popover, PopoverContent, PopoverTrigger, SkeletonRows, StackBar, StaleStrip, Table, TBody, Td, Th, THead, Tooltip, Tr } from '../../ui';
import { postmortemPath, type ActionRow, type ActionSummary, type useActionItems } from '../postmortem/api';
import { ActionFacts, PastReviews } from '../postmortem/FollowUp';
import { useTimezone } from '../../lib/session';
import { useIncidentOrigin } from './origin';

export const actionStatuses = {
  open: 'history.status.open',
  overdue: 'items.overdue',
  due_soon: 'followUps.dueSoon',
  done: 'history.status.done',
  review_due: 'followUps.reviewDue',
  review_overdue: 'followUps.reviewOverdue',
  recurring: 'followUps.recurring',
  unavailable: 'followUps.unavailable',
  effective: 'effect.effective',
  ineffective: 'effect.ineffective',
  inconclusive: 'effect.inconclusive',
};

function useActionFilter() {
  const [params, setParams] = useSearchParams();
  return (changes: Record<string, string>) => {
    const next = new URLSearchParams(params);
    next.delete('page');
    if ('owner' in changes) {
      next.delete('owner_exact');
      next.delete('owner_kind');
      next.delete('owner_user_id');
    }
    for (const [key, value] of Object.entries(changes)) {
      if (value.trim()) next.set(key, value.trim());
      else next.delete(key);
    }
    setParams(next);
  };
}

const dateFields = ['due', 'completed', 'observation_end', 'reviewed'] as const;

function ActionDates({ apply }: { apply: (changes: Record<string, string>) => void }) {
  const { t } = useTranslation('postmortem');
  const timezone = useTimezone();
  const [params] = useSearchParams();
  const field = dateFields.find(value => value === params.get('date_field')) ?? 'due';
  const from = params.get('date_from') ?? '';
  const to = params.get('date_to') ?? '';
  const [draft, setDraft] = useState<{ field: typeof field; from: string; to: string }>();
  const range = from && to ? (from === to ? from : `${from} – ${to}`)
    : from ? t('dates.since', { date: from }) : to ? t('dates.until', { date: to }) : '';
  const reversed = draft && draft.from && draft.to && draft.from > draft.to;
  const save = (date_field: string, date_from: string, date_to: string) => {
    apply({ date_field, date_from, date_to });
    setDraft(undefined);
  };
  return (
    <Popover open={!!draft} onOpenChange={open => setDraft(open ? { field, from, to } : undefined)}>
      <PopoverTrigger asChild>
        <Button className="min-w-0 max-w-full">
          <CalendarRange size={15} aria-hidden />
          <span className="truncate tabular-nums">{range ? `${t(`dates.${field}`)} · ${range}` : t('dates.range')}</span>
        </Button>
      </PopoverTrigger>
      {draft && <PopoverContent align="end" aria-label={t('dates.range')}>
        <form className="flex flex-col gap-3" onSubmit={event => {
          event.preventDefault();
          event.stopPropagation();
          if (!reversed && (draft.from || draft.to)) save(draft.field, draft.from, draft.to);
        }}>
          <FilterSelect label={t('dates.field')} value={draft.field}
            options={dateFields.map(value => ({ value, label: t(`dates.${value}`) }))}
            onChange={value => setDraft({ ...draft, field: value })} />
          {(['from', 'to'] as const).map(key => (
            <label key={key} className="flex items-center justify-between gap-2">
              {t(`dates.${key}`)}
              <Input type="date" className="min-w-0 w-40 tabular-nums" min="0001-01-01" max="9999-12-31"
                value={draft[key]} aria-invalid={!!reversed} onChange={event => setDraft({ ...draft, [key]: event.target.value })} />
            </label>
          ))}
          {reversed && <p role="alert" className="text-xs text-bad-text">{t('dates.reversed')}</p>}
          <p className="text-xs text-muted">{t('dates.hint')}{timezone && ` · ${timezone}`}</p>
          <div className="flex items-center justify-between gap-2">
            <Button size="sm" variant="ghost" disabled={!range} onClick={() => save('', '', '')}>{t('dates.clear')}</Button>
            <Button size="sm" type="submit" variant="primary" disabled={!!reversed || !(draft.from || draft.to)}>{t('dates.apply')}</Button>
          </div>
        </form>
      </PopoverContent>}
    </Popover>
  );
}

export function ActionFilters({ status, owner, exactOwner, ownerKind, ownerUserId, service, username, reset }: {
  status: string; owner: string; exactOwner: boolean; ownerKind?: string; ownerUserId?: string;
  service: string; username: string; reset: () => void;
}) {
  const { t } = useTranslation('postmortem');
  const { t: list } = useTranslation('incidents');
  const apply = useActionFilter();
  const [input, setInput] = useState(owner);
  const [serviceInput, setServiceInput] = useState(service);
  const [params] = useSearchParams();
  const mine = status === 'mine';
  if (mine && !username) return null;
  const submit = (action_status: string, dates?: Record<string, string>) => apply({
    action_status, service: serviceInput, ...(!mine && !exactOwner && { owner: input }), ...dates,
  });
  return (
    <form role="search" className="incident-filters min-w-0 max-w-full" onSubmit={event => {
      event.preventDefault();
      submit(status);
    }}>
      {username && (
        <Tooltip disabled={mine} content={t('followUps.mineHint', { username })}>
          <Button aria-pressed={mine} variant={mine ? 'primary' : 'secondary'}
            onClick={() => apply({ action_status: mine ? '' : 'mine', owner: '' })}>
            {t('followUps.mine')}
          </Button>
        </Tooltip>
      )}
      {mine ? (
        <span className="text-xs text-muted [overflow-wrap:anywhere]">{t('followUps.mineHint', { username })}</span>
      ) : (
        <>
          <FilterSelect label={list('filters.status')} value={status} onChange={submit}
            options={[
              { value: '', label: list('filters.all') },
              ...Object.entries(actionStatuses).map(([value, key]) => ({ value, label: t(key) })),
            ]} />
          {exactOwner ? (
            <Button className="max-w-full" aria-label={t('followUps.clearOwner', { owner })} onClick={() => apply({ owner: '' })}>
              <span className="truncate">{ownerKind ? t(`effect.${ownerKind}`) : t('items.owner')} · {owner}{ownerUserId && ` #${ownerUserId}`}</span><X size={14} aria-hidden />
            </Button>
          ) : (
            <Input type="search" value={input} maxLength={100} className="w-40 min-w-0 max-w-full @max-[480px]:flex-[1_1_128px]"
              aria-label={t('items.owner')} placeholder={t('followUps.owner')}
              onChange={event => {
                setInput(event.target.value);
                if (!event.target.value && owner) apply({ owner: '' });
              }} />
          )}
        </>
      )}
      {service ? (
        <Button className="max-w-full" aria-label={t('followUps.clearService', { service })} onClick={() => apply({ service: '' })}>
          <span className="truncate">{list('detail.service')} · {service}</span><X size={14} aria-hidden />
        </Button>
      ) : (
        <Input type="search" value={serviceInput} className="w-40 min-w-0 max-w-full @max-[480px]:flex-[1_1_128px]"
          aria-label={list('detail.service')} placeholder={t('followUps.service')}
          onChange={event => setServiceInput(event.target.value)} />
      )}
      <ActionDates apply={dates => submit(status, dates)} />
      {(!service || (!mine && !exactOwner)) && (
        <IconButton type="submit" label={t('followUps.search')}><Search size={15} aria-hidden /></IconButton>
      )}
      {(status || owner || service || params.has('date_from') || params.has('date_to') || params.has('date_field')) && (
        <Button size="sm" variant="ghost" onClick={reset}>
          <RotateCcw size={13} aria-hidden />{list('list.reset')}
        </Button>
      )}
    </form>
  );
}

function ReviewSummary({ summary, status }: { summary: ActionSummary; status: string }) {
  const { t } = useTranslation('postmortem');
  const { t: tInc } = useTranslation('incidents');
  const apply = useActionFilter();
  const metric = (key: Exclude<keyof ActionSummary, 'total'>) => (
    <button type="button" aria-pressed={status === key}
      className="motion-fast inline-flex min-h-8 cursor-pointer items-center gap-1.5 rounded px-2 transition-colors hover:bg-panel-2 aria-pressed:bg-accent-soft aria-pressed:text-accent-fg"
      onClick={() => apply({ action_status: status === key ? '' : key })}>
      {t(actionStatuses[key])}
      <strong className={key === 'review_overdue' && summary[key] > 0 ? 'text-bad-text' : undefined}>{summary[key]}</strong>
    </button>
  );
  const reviewSegments = [
    { label: t(actionStatuses.review_due), value: summary.review_due, tone: 'warn' as const },
    { label: t(actionStatuses.review_overdue), value: summary.review_overdue, tone: 'bad' as const },
    { label: t(actionStatuses.recurring), value: summary.recurring, tone: 'info' as const },
    { label: t(actionStatuses.unavailable), value: summary.unavailable, tone: 'neutral' as const },
  ];
  const outcomeSegments = [
    { label: t(actionStatuses.effective), value: summary.effective, tone: 'ok' as const },
    { label: t(actionStatuses.ineffective), value: summary.ineffective, tone: 'bad' as const },
    { label: t(actionStatuses.inconclusive), value: summary.inconclusive, tone: 'warn' as const },
  ];
  const hasReviewBar = reviewSegments.some(s => s.value > 0);
  const hasOutcomeBar = outcomeSegments.some(s => s.value > 0);
  return (
    <section aria-label={t('followUps.analysis')} className="space-y-2 border-b border-line px-3 py-2 text-[13px] tabular-nums">
      <div className="flex flex-wrap items-center justify-between gap-x-5 gap-y-1">
        <div className="flex flex-wrap items-center">
          <span className="px-2 text-muted">{t('followUps.allStatuses', { count: summary.total })}</span>
          {metric('review_due')}{metric('review_overdue')}{metric('recurring')}{metric('unavailable')}
        </div>
        <div className="flex flex-wrap items-center">
          <span className="px-2 text-muted">{t('effect.review')}</span>
          {metric('effective')}{metric('ineffective')}{metric('inconclusive')}
        </div>
      </div>
      {(hasReviewBar || hasOutcomeBar) && (
        <div className={hasReviewBar && hasOutcomeBar ? 'grid gap-3 px-2 @[720px]:grid-cols-2' : 'grid gap-3 px-2'}>
          {hasReviewBar && (
            <div className="space-y-1">
              <StackBar subject={tInc('charts.actionReview')} segments={reviewSegments} />
              <div className="flex flex-wrap gap-x-3 gap-y-0.5">
                {reviewSegments.filter(s => s.value > 0).map(seg => <LegendItem key={seg.label} segment={seg} />)}
              </div>
            </div>
          )}
          {hasOutcomeBar && (
            <div className="space-y-1">
              <StackBar subject={tInc('charts.actionOutcome')} segments={outcomeSegments} />
              <div className="flex flex-wrap gap-x-3 gap-y-0.5">
                {outcomeSegments.filter(s => s.value > 0).map(seg => <LegendItem key={seg.label} segment={seg} />)}
              </div>
            </div>
          )}
        </div>
      )}
    </section>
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
      {status !== 'mine' && query.data.summary?.total > 0 && <ReviewSummary summary={query.data.summary} status={status} />}
      {status === 'recurring' && <p className="px-3 py-2 text-xs text-muted">{t('followUps.recurringHint')}</p>}
      {status === 'unavailable' && <p className="px-3 py-2 text-xs text-muted">{t('followUps.unavailableHint')}</p>}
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
              const ownerLabel = item.owner_kind ? `${t(`effect.${item.owner_kind}`)} · ${name}` : name;
              const userId = item.owner_kind === 'user' ? item.owner_user_id : undefined;
              const owner = item.owner_kind === 'user' && !userId ? ownerLabel : name ? (
                <button type="button" className="relative z-10 min-h-6 max-w-full cursor-pointer text-start text-accent-fg underline-offset-2 hover:underline focus-visible:underline"
                  aria-label={t('followUps.onlyOwner', { owner: userId ? `${ownerLabel} #${userId}` : ownerLabel })}
                  onClick={() => apply({
                    action_status: status === 'mine' ? 'open' : status, owner: name, owner_exact: 'true',
                    owner_kind: item.owner_kind || 'text',
                    ...(userId ? { owner_user_id: String(userId) } : {}),
                  })}>
                  {item.owner_kind && <span className="text-muted">{t(`effect.${item.owner_kind}`)} · </span>}{name}{userId && ` #${userId}`}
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
                <Tr key={`${postmortem_id}-${item.id ?? index}`} className="relative motion-fast transition-colors hover:bg-panel-2 [&>td]:align-top"
                  onClickCapture={event => {
                    if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
                    if (event.target instanceof Element && event.target.closest('a[href]')) returnRow.current = actionKey(row);
                  }}>
                  <Td className="incident-subject">
                    <Link id={`follow-up-${index}`} to={postmortemPath(incident_id, postmortem_id)} state={origin}
                      className="incident-title after:absolute after:inset-0">
                      {item.text}<span className="sr-only"> · {source}</span>
                    </Link>
                    {(item.type || service) && (
                      <div className="incident-meta">
                        {item.type && t(`items.types.${item.type}`)}
                        {service && <button type="button" className="relative z-10 max-w-full cursor-pointer text-start text-accent-fg underline-offset-2 hover:underline focus-visible:underline"
                          aria-label={t('followUps.onlyService', { service })} onClick={() => apply({ service })}>{service}</button>}
                      </div>
                    )}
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
