import { useEffect } from 'react';
import { Trans, useTranslation } from 'react-i18next';
import { Link, useSearchParams } from 'react-router';
import { formatDuration } from '../../lib/format';
import { Button, EmptyState, FilterBox, Page, PageHeader, Pagination, Panel, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Table, TBody, Td, Th, THead, Tr, WarningBanner } from '../../ui';
import { usePostmortemStatuses } from '../postmortem/api';
import { PostmortemBadge } from '../postmortem/parts';
import { pageSize, useIncidents, useIngestStatus } from './api';
import { assigneeName, IncidentStatusPill, incidentDuration, incidentTitle, SeverityBadge } from './parts';

const statusOptions = ['active', 'firing', 'acknowledged', 'resolved', 'closed', 'all'] as const;
const severities = ['P1', 'P2', 'P3', 'P4'];
const apiStatus: Record<string, string> = { active: 'firing,acknowledged', all: '' };
const defaultStatus = 'active';
/** Radix Select cannot hold an empty value, so "any severity" is this word in the control and '' in the URL. */
const anySeverity = 'all';
const filterTrigger = 'h-auto w-auto gap-1.5 border-0 bg-transparent px-0 hover:border-0';

/** The incident list. The filters and the page live in the URL so a reload keeps them. */
export function IncidentListPage() {
  const { t } = useTranslation('incidents');
  const [params, setParams] = useSearchParams();
  const status = statusOptions.find(value => value === params.get('status')) ?? defaultStatus;
  const severity = severities.find(value => value === params.get('severity')) ?? '';
  const page = Math.max(1, Number(params.get('page')) || 1);
  const incidents = useIncidents({ status: apiStatus[status] ?? status, severity, page });
  const postmortems = usePostmortemStatuses(incidents.data?.items.map(incident => incident.id) ?? []);

  const ingest = useIngestStatus();
  const notConfigured = ingest.data?.configured === false;

  // A page past the end (stale link, or rows were cleaned up) has nothing to show: move to the last page.
  const total = incidents.data?.total ?? 0;
  const stale = incidents.isPlaceholderData;
  useEffect(() => {
    const last = Math.max(1, Math.ceil(total / pageSize));
    if (!stale && total > 0 && page > last) {
      const next = new URLSearchParams(params);
      if (last === 1) next.delete('page');
      else next.set('page', String(last));
      setParams(next, { replace: true });
    }
  }, [stale, total, page, params, setParams]);

  function update(changes: Record<string, string>) {
    const next = new URLSearchParams(params);
    for (const [key, value] of Object.entries(changes)) {
      if (value === '' || value === '1' || (key === 'status' && value === defaultStatus)) next.delete(key);
      else next.set(key, value);
    }
    setParams(next);
  }
  const filtered = status !== 'all' || severity !== '';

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
        {incidents.isPending && (
          <div role="status" aria-label={t('list.loading')} className="flex flex-col gap-3 px-4 py-4">
            {[0, 1, 2].map(row => <div key={row} className="ui-skeleton h-5 rounded-md" />)}
          </div>
        )}
        {incidents.isError && (
          <EmptyState tone="bad" title={t('list.failed')} action={<Button onClick={() => void incidents.refetch()}>{t('list.retry')}</Button>}>{incidents.error.message}</EmptyState>
        )}
        {incidents.data?.total === 0 && (
          filtered
            ? <EmptyState title={t('list.emptyFiltered')} action={<Button onClick={() => update({ status: 'all', severity: '', page: '' })}>{t('list.showAll')}</Button>} />
            : <EmptyState title={t('list.empty')} />
        )}
        {incidents.data && incidents.data.total > 0 && (
          <>
            <Table className="min-w-[640px]">
              <THead>
                <Tr><Th>{t('list.columns.severity')}</Th><Th>{t('list.columns.incident')}</Th><Th>{t('list.columns.status')}</Th><Th>{t('list.columns.duration')}</Th><Th>{t('list.columns.assignee')}</Th></Tr>
              </THead>
              <TBody>
                {incidents.data.items.map(incident => (
                  <Tr key={incident.id} className="motion-fast relative transition-colors hover:bg-panel-2">
                    <Td><SeverityBadge severity={incident.severity} /></Td>
                    <Td>
                      <Link to={`/incidents/${incident.id}`} className="font-medium text-fg after:absolute after:inset-0">{incidentTitle(incident, t)}</Link>
                      <span className="block text-xs text-muted">{[`#${incident.id}`, incident.service, t('list.alerts', { count: incident.alert_count })].filter(Boolean).join(' · ')}</span>
                    </Td>
                    <Td>
                      <span className="inline-flex flex-wrap items-center gap-1.5">
                        <IncidentStatusPill status={incident.status} />
                        {postmortems.data?.has(incident.id) && <span className="ui-swap inline-flex"><PostmortemBadge named status={postmortems.data.get(incident.id)!} /></span>}
                      </span>
                    </Td>
                    <Td>{formatDuration(incidentDuration(incident))}</Td>
                    <Td className={assigneeName(incident) ? '' : 'text-muted'}>{assigneeName(incident) || t('unassigned')}</Td>
                  </Tr>
                ))}
              </TBody>
            </Table>
            <Pagination page={page} pageSize={pageSize} total={incidents.data.total} onPage={value => update({ page: String(value) })} />
          </>
        )}
      </Panel>
    </Page>
  );
}
