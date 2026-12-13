import { RotateCcw, Search } from 'lucide-react';
import { useEffect, useState, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useSearchParams } from 'react-router';
import { Badge, Button, EmptyState, FilterSelect, IconButton, Input, SkeletonRows, StaleStrip, Table, TBody, Td, Th, THead, Tr } from '../../ui';
import { postmortemPath, type ActionRow, type useActionItems } from '../postmortem/api';
import { useIncidentOrigin } from './origin';

export function ActionFilters({ status, owner }: { status: string; owner: string }) {
  const { t } = useTranslation('postmortem');
  const { t: list } = useTranslation('incidents');
  const [params, setParams] = useSearchParams();
  const [input, setInput] = useState(owner);
  const apply = (value: string, name: string) => {
    const next = new URLSearchParams(params);
    next.delete('page');
    if (value) next.set('action_status', value);
    else next.delete('action_status');
    if (name.trim()) next.set('owner', name.trim());
    else next.delete('owner');
    setInput(name.trim());
    setParams(next);
  };
  return (
    <form role="search" className="incident-filters" onSubmit={event => { event.preventDefault(); apply(status, input); }}>
      <FilterSelect label={list('filters.status')} value={status} onChange={value => apply(value, input)}
        options={[
          { value: '', label: list('filters.all') },
          { value: 'overdue', label: t('items.overdue') },
          { value: 'open', label: t('followUps.open') },
          { value: 'done', label: t('history.status.done') },
        ]} />
      <div className="relative w-44 max-w-full">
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
      {(status || owner) && (
        <Button size="sm" type="button" variant="ghost" onClick={() => apply('', '')}>
          <RotateCcw size={13} aria-hidden />{list('list.reset')}
        </Button>
      )}
    </form>
  );
}

const wide = 'hidden @[760px]:table-cell';

// A save can reorder the list. Only restore focus when one follow-up still matches.
function actionKey({ postmortem_id, item }: ActionRow) {
  return JSON.stringify([postmortem_id, item.text, item.owner, item.due, item.type]);
}

export function ActionItemsTable({ query, filtered, reset, returnRow }: {
  query: ReturnType<typeof useActionItems>;
  filtered: boolean;
  reset: () => void;
  returnRow: RefObject<string | null>;
}) {
  const { t } = useTranslation('postmortem');
  const { t: list } = useTranslation('incidents');
  const origin = useIncidentOrigin();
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
              const { item, incident_id, postmortem_id, episode_number, title, service, overdue } = row;
              const owner = item.owner.trim() || t('history.unassigned');
              const due = item.due ? <time dateTime={item.due} className="tabular-nums">{item.due}</time> : t('items.noDue');
              const state = <Badge tone={overdue ? 'bad' : item.status === 'done' ? 'ok' : 'neutral'}>
                {overdue ? t('items.overdue') : t(`history.status.${item.status}`)}
              </Badge>;
              const source = episode_number == null
                ? t('rounds.unassigned', { id: postmortem_id })
                : t('history.round', { id: incident_id, number: episode_number });
              return (
                <Tr key={`${postmortem_id}-${index}`} className="relative motion-fast transition-colors hover:bg-panel-2">
                  <Td className="incident-subject">
                    <Link id={`follow-up-${index}`} to={postmortemPath(incident_id, postmortem_id)} state={origin}
                      onClick={event => {
                        if (!event.ctrlKey && !event.metaKey && !event.shiftKey && !event.altKey) returnRow.current = actionKey(row);
                      }}
                      className="incident-title after:absolute after:inset-0">
                      {item.text}<span className="sr-only"> · {source}</span>
                    </Link>
                    {(item.type || service) && <div className="incident-meta">{[item.type && t(`items.types.${item.type}`), service].filter(Boolean).join(' · ')}</div>}
                    {item.evidence && <p className="mt-1 whitespace-pre-wrap text-[13px] leading-5"><span className="me-2 text-muted">{t('items.evidence')}</span>{item.evidence}</p>}
                    <div className="incident-compact">{state}<span>{owner}</span>{due}</div>
                    <div className="incident-compact">{source} · {title}</div>
                  </Td>
                  <Td className={wide}>{source}<div className="incident-meta">{title}</div></Td>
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
