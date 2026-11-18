import { ChevronRight } from 'lucide-react';
import { useEffect, useState } from 'react';
import { Trans, useTranslation } from 'react-i18next';
import { Link, useSearchParams } from 'react-router';
import { formatDuration } from '../../lib/format';
import { Button, EmptyState, FilterBox, Page, PageHeader, Pagination, Panel, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Table, TBody, Td, Th, THead, Tr, WarningBanner } from '../../ui';
import { usePostmortemStatuses } from '../postmortem/api';
import { PostmortemBadge } from '../postmortem/parts';
import { cx } from '../../ui/cx';
import { pageSize, useIncidentGroups, useIngestStatus, type IncidentGroup, type IncidentStatus } from './api';
import { FlappingBadge, groupDuration, GroupMembers } from './group';
import { assigneeName, IncidentStatusPill, incidentTitle, SeverityBadge } from './parts';

const statusOptions = ['active', 'firing', 'acknowledged', 'resolved', 'closed', 'all'] as const;
const severities = ['P1', 'P2', 'P3', 'P4'];
const apiStatus: Record<string, string> = { active: 'firing,acknowledged', all: '' };
const defaultStatus = 'active';
/** Radix Select cannot hold an empty value, so "any severity" is this word in the control and '' in the URL. */
const anySeverity = 'all';
const filterTrigger = 'h-auto w-auto gap-1.5 border-0 bg-transparent px-0 hover:border-0';
/** Columns that only fit a wide window; on a narrow one the title cell carries status and duration. */
const wide = 'max-md:hidden';
const columns = 5;

/**
 * The incident list, one row per fault group: a group of one reads like the incident itself, a larger
 * one shows its primary with how many more and unfolds into its members. The filters and the page
 * live in the URL so a reload keeps them.
 */
export function IncidentListPage() {
  const { t } = useTranslation('incidents');
  const [params, setParams] = useSearchParams();
  const status = statusOptions.find(value => value === params.get('status')) ?? defaultStatus;
  const severity = severities.find(value => value === params.get('severity')) ?? '';
  const page = Math.max(1, Number(params.get('page')) || 1);
  const groups = useIncidentGroups({ status: apiStatus[status] ?? status, severity, page });
  const postmortems = usePostmortemStatuses(groups.data?.items.map(group => group.primary_id || group.members[0]?.id).filter(Boolean) ?? []);
  const [open, setOpen] = useState<Set<number>>(new Set());

  const ingest = useIngestStatus();
  const notConfigured = ingest.data?.configured === false;

  // A page past the end (stale link, or rows were cleaned up) has nothing to show: move to the last page.
  const total = groups.data?.total ?? 0;
  const stale = groups.isPlaceholderData;
  useEffect(() => {
    const last = Math.max(1, Math.ceil(total / pageSize));
    if (groups.data && !stale && page > last) {
      const next = new URLSearchParams(params);
      if (last === 1) next.delete('page');
      else next.set('page', String(last));
      setParams(next, { replace: true });
    }
  }, [groups.data, stale, total, page, params, setParams]);

  function update(changes: Record<string, string>) {
    const next = new URLSearchParams(params);
    for (const [key, value] of Object.entries(changes)) {
      if (value === '' || value === '1' || (key === 'status' && value === defaultStatus)) next.delete(key);
      else next.set(key, value);
    }
    setParams(next);
  }
  const toggle = (id: number) => setOpen(prev => {
    const next = new Set(prev);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    return next;
  });
  const filtered = status !== 'all' || severity !== '';
  const statusCell = (id: number, value: IncidentStatus) => (
    <span className="inline-flex flex-wrap items-center gap-1.5">
      <IncidentStatusPill status={value} />
      {postmortems.data?.has(id) && <span className="ui-swap inline-flex"><PostmortemBadge named status={postmortems.data.get(id)!} /></span>}
    </span>
  );

  const rows = (group: IncidentGroup) => {
    const primary = group.members.find(member => member.id === group.primary_id) ?? group.members[0];
    if (!primary) return [];
    const many = group.member_count > 1;
    const expanded = many && open.has(group.id);
    const duration = formatDuration(groupDuration(group));
    const out = [
      <Tr key={group.id} className={cx('motion-fast relative transition-colors hover:bg-panel-2', expanded && 'bg-panel-2/60')}>
        <Td className="max-md:w-0 max-md:align-top"><SeverityBadge severity={group.severity} /></Td>
        <Td className="max-md:pr-4">
          <span className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
            <Link to={`/incidents/${primary.id}`} className="font-medium text-fg after:absolute after:inset-0">{incidentTitle(primary, t)}</Link>
            {many && (
              <button
                type="button"
                aria-expanded={expanded}
                onClick={() => toggle(group.id)}
                className={cx(
                  'motion-fast relative z-10 inline-flex shrink-0 items-center gap-0.5 rounded-md border px-1.5 text-xs leading-5 transition-colors',
                  expanded ? 'border-line-strong bg-panel-2 text-fg' : 'border-line text-muted hover:border-line-strong hover:text-fg',
                )}
              >
                <ChevronRight size={12} aria-hidden className={cx('motion-base transition-transform', expanded && 'rotate-90')} />
                {t('group.related', { count: group.member_count - 1 })}
              </button>
            )}
            <FlappingBadge member={primary} />
          </span>
          <span className="block text-xs text-muted">
            {[`#${primary.id}`, primary.object || primary.service, t('list.alerts', { count: primary.alert_count })].filter(Boolean).join(' · ')}
          </span>
          {/* Narrow: the status, duration and assignee columns fold into a line under the title. */}
          <span className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 md:hidden">
            {statusCell(primary.id, group.status)}
            <span className="text-xs tabular-nums text-muted">{duration}</span>
            <span className={cx('text-xs', assigneeName(primary) ? 'text-fg' : 'text-muted')}>· {assigneeName(primary) || t('unassigned')}</span>
          </span>
        </Td>
        <Td className={wide}>{statusCell(primary.id, group.status)}</Td>
        <Td className={wide}>{duration}</Td>
        <Td className={cx(wide, !assigneeName(primary) && 'text-muted')}>{assigneeName(primary) || t('unassigned')}</Td>
      </Tr>,
    ];
    if (expanded) {
      out.push(
        <tr key={`${group.id}-members`} className="border-t border-panel-2">
          <td colSpan={columns} className="p-0 pb-2 pl-7 max-md:pl-3">
            <GroupMembers group={group} className="border-l-2 border-line" />
          </td>
        </tr>,
      );
    }
    return out;
  };

  return (
    <Page>
      <PageHeader title={t('title')} />
      {notConfigured && (
        <WarningBanner title={t('ingest.title')}>
          <Trans t={t} i18nKey="ingest.body" components={{ code: <code className="font-mono text-xs" /> }} />
        </WarningBanner>
      )}
      <div className="flex flex-wrap gap-2">
        <FilterBox label={t('filters.status')}>
          <Select value={status} onValueChange={value => update({ status: value, page: '' })}>
            <SelectTrigger aria-label={t('filters.status')} className={filterTrigger}><SelectValue /></SelectTrigger>
            <SelectContent>
              {statusOptions.map(value => <SelectItem key={value} value={value}>{t(`status.${value}`)}</SelectItem>)}
            </SelectContent>
          </Select>
        </FilterBox>
        <FilterBox label={t('filters.severity')}>
          <Select value={severity || anySeverity} onValueChange={value => update({ severity: value === anySeverity ? '' : value, page: '' })}>
            <SelectTrigger aria-label={t('filters.severity')} className={filterTrigger}><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem value={anySeverity}>{t('filters.all')}</SelectItem>
              {severities.map(value => <SelectItem key={value} value={value}>{value}</SelectItem>)}
            </SelectContent>
          </Select>
        </FilterBox>
      </div>
      <Panel className="overflow-x-auto">
        {groups.isPending && (
          <div role="status" aria-label={t('list.loading')} className="flex flex-col gap-3 px-4 py-4">
            {[0, 1, 2].map(line => <div key={line} className="ui-skeleton h-5 rounded-md" />)}
          </div>
        )}
        {groups.isError && !groups.data && (
          <EmptyState tone="bad" title={t('list.failed')} action={<Button size="sm" onClick={() => void groups.refetch()}>{t('list.retry')}</Button>}>{groups.error.message}</EmptyState>
        )}
        {groups.isError && groups.data && (
          <div role="alert" className="ui-reveal flex flex-wrap items-center justify-between gap-2 border-b border-panel-2 px-4 py-2 text-xs text-warn">
            <span>{t('list.stale')}</span>
            <Button size="sm" variant="ghost" onClick={() => void groups.refetch()}>{t('list.retry')}</Button>
          </div>
        )}
        {groups.data?.total === 0 && (
          filtered
            ? <EmptyState title={t('list.emptyFiltered')} action={<Button size="sm" onClick={() => update({ status: 'all', severity: '', page: '' })}>{t('list.showAll')}</Button>} />
            : <EmptyState title={t('list.empty')} />
        )}
        {groups.data && groups.data.total > 0 && (
          <>
            <Table className="md:min-w-[640px]">
              <THead>
                <Tr>
                  <Th className="max-md:w-0 max-md:whitespace-nowrap">{t('list.columns.severity')}</Th><Th className="max-md:pr-4">{t('list.columns.incident')}</Th>
                  <Th className={wide}>{t('list.columns.status')}</Th><Th className={wide}>{t('list.columns.duration')}</Th><Th className={wide}>{t('list.columns.assignee')}</Th>
                </Tr>
              </THead>
              <TBody>{groups.data.items.flatMap(rows)}</TBody>
            </Table>
            {groups.data.total > pageSize && <Pagination page={page} pageSize={pageSize} total={groups.data.total} onPage={value => update({ page: String(value) })} />}
          </>
        )}
      </Panel>
    </Page>
  );
}
