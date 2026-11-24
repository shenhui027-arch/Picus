import { LayoutGrid, List, MoreHorizontal, Search, Trash2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useSearchParams } from 'react-router';
import { Button, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, EmptyState, FilterBox, IconButton, InfoTip, Input, PageHeader, Pagination, Panel, PinnedPage, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, StatusPill, Table, TBody, Td, Th, THead, Tr } from '../../ui';
import { formatNumber } from '../../lib/format';
import { docTypes, listPageSize, useDocumentList, useKnowledgeStats, type AttrFilter, type DocType, type KnowledgeDocument } from './api';
import { AttrFilters, readAttrFilter } from './AttrFilters';
import { AttrTags, needsReview, RowsSkeleton, TypeBadge, useDateFormat, useKnowledgeAccess, withParams } from './common';
import { DeleteDialog } from './DeleteDialog';
import { ImportDialog } from './ImportDialog';
import { ExportDialog } from './ExportDialog';
import { KnowledgeTabs } from './KnowledgeTabs';
import { PackImportDialog, PackImportWatcher } from './PackImportDialog';
import { UnresolvedLinksDialog } from './UnresolvedLinksDialog';
import { VectorIndexOffInline, VectorIndexPanel } from './VectorIndexPanel';

/** Radix Select cannot hold an empty value, so "all types" is this stand-in. */
const allTypes = 'all';

/** The knowledge base page: compact stats summary, document cards or table. */
export function KnowledgeListPage() {
  const { t } = useTranslation('knowledge');
  const date = useDateFormat();
  const { canImport, canEdit, canDelete } = useKnowledgeAccess();
  const stats = useKnowledgeStats();
  const [params, setParams] = useSearchParams();
  const attrs = readAttrFilter(params);
  // In the URL like the other filters, so a reload keeps it and the back button undoes it; an unknown value counts as "all".
  const typeParam = params.get('type');
  const type: DocType | '' = docTypes.find(value => value === typeParam) ?? '';
  const [input, setInput] = useState('');
  const [q, setQ] = useState('');
  const [page, setPage] = useState(1);
  // Filters reached through the address (back, forward, a link) start from their first page.
  useEffect(() => setPage(1), [type, attrs.service, attrs.environment]);
  const [importing, setImporting] = useState(false);
  const [pack, setPack] = useState<'export' | 'import' | null>(null);
  // A pack import left running when its dialog closed; followed here until it ends.
  const [packRunning, setPackRunning] = useState<number | null>(null);
  const [deleting, setDeleting] = useState<KnowledgeDocument | null>(null);
  const [unresolved, setUnresolved] = useState(false);
  const [viewOverride, setViewOverride] = useState<'cards' | 'table' | null>(null);
  const list = useDocumentList({ type, q, page, ...attrs });
  // A page emptied by a delete goes back to the last page that still has rows.
  const lastPage = Math.max(1, Math.ceil((list.data?.total ?? 0) / listPageSize));
  useEffect(() => {
    if (list.data && !list.isPlaceholderData && page > lastPage) setPage(lastPage);
  }, [list.data, list.isPlaceholderData, page, lastPage]);

  function chooseAttrs(change: Partial<AttrFilter>) {
    setParams(current => withParams(current, change));
    setPage(1);
  }

  useEffect(() => {
    const handle = setTimeout(() => {
      setQ(input.trim());
      setPage(1);
    }, 300);
    return () => clearTimeout(handle);
  }, [input]);

  const s = stats.data;
  const total = list.data?.total ?? 0;
  const items = list.data?.items ?? [];
  const filtered = type !== '' || q !== '' || attrs.service !== '' || attrs.environment !== '';
  const viewMode = viewOverride ?? (page === 1 && total <= 12 ? 'cards' : 'table');
  const useCardGrid = !list.isError && !list.isPending && items.length > 0 && viewMode === 'cards';
  const pagination = !list.isError && !list.isPending && items.length > 0 && total > 0 ? (
    <Pagination page={page} pageSize={listPageSize} total={total} onPage={setPage} />
  ) : undefined;

  return (
    <PinnedPage
      scroll={useCardGrid ? 'page' : 'card'}
      scrollKey={`${page}:${type}:${q}:${attrs.service}:${attrs.environment}`}
      footer={!useCardGrid ? pagination : undefined}
      header={
        <>
      <PageHeader
        title={t('hubTitle')}
        actions={
          <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
            {canImport && <Button variant="primary" onClick={() => setImporting(true)}>{t('docs.import')}</Button>}
            {canDelete && (
              <DropdownMenu>
                <DropdownMenuTrigger asChild><Button><MoreHorizontal size={15} aria-hidden />{t('pack.more')}</Button></DropdownMenuTrigger>
                <DropdownMenuContent>
                  <DropdownMenuItem onSelect={() => setPack('export')}>{t('pack.exportTitle')}</DropdownMenuItem>
                  <DropdownMenuItem onSelect={() => setPack('import')}>{t('pack.importTitle')}</DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            )}
          </div>
        }
      />
      <KnowledgeTabs activeTab="documents" />

      {stats.isError ? (
        <div role="alert" className="flex items-center gap-3 rounded-lg border border-line bg-panel px-3 py-2 text-[13px] text-bad-text">
          <span className="min-w-0 flex-1">{stats.error.message}</span>
          <Button size="sm" onClick={() => void stats.refetch()}>{t('retry')}</Button>
        </div>
      ) : (
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5 rounded-lg border border-line bg-panel px-3.5 py-2 text-xs text-muted">
          <span>
            {t('list.stats.documents')}{' '}
            <strong className="font-semibold tabular-nums text-fg">{s ? formatNumber(s.documents) : '—'}</strong>
            {s && s.added_this_week > 0 && (
              <span className="ml-1 text-dim">({t('list.stats.addedThisWeek', { count: s.added_this_week })})</span>
            )}
          </span>
          <span aria-hidden className="text-line-strong">·</span>
          <span>
            {t('list.stats.chunks')}{' '}
            <strong className="font-semibold tabular-nums text-fg">{s ? formatNumber(s.chunks) : '—'}</strong>
          </span>
          <span aria-hidden className="text-line-strong">·</span>
          <span className="inline-flex items-center gap-1">
            {t('list.stats.needsReview')}
            <InfoTip>{t('list.stats.needsReviewTip')}</InfoTip>
            <strong className={`font-semibold tabular-nums ${s && s.needs_review > 0 ? 'text-warn' : 'text-fg'}`}>
              {s ? formatNumber(s.needs_review) : '—'}
            </strong>
          </span>
          {s?.last_imported_at && (
            <>
              <span aria-hidden className="text-line-strong">·</span>
              <span>
                {t('list.stats.lastImported')}{' '}
                <span className="tabular-nums text-fg">{date.dateTime(s.last_imported_at)}</span>
              </span>
            </>
          )}
          <VectorIndexOffInline />
        </div>
      )}

      <VectorIndexPanel hideOff={!stats.isError} />

      <div className="flex flex-wrap items-center gap-2">
        <FilterBox label={t('list.filter.type')}>
          <Select
            value={type === '' ? allTypes : type}
            onValueChange={value => {
              setParams(current => withParams(current, { type: value === allTypes ? '' : value }));
              setPage(1);
            }}
          >
            <SelectTrigger aria-label={t('list.filter.type')} className="h-6 w-auto min-w-24 border-0 bg-transparent px-1"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem value={allTypes}>{t('list.filter.all')}</SelectItem>
              {docTypes.map(value => <SelectItem key={value} value={value}>{t(`type.${value}`)}</SelectItem>)}
            </SelectContent>
          </Select>
        </FilterBox>
        <AttrFilters value={attrs} onChange={chooseAttrs} />
        <div className="relative min-w-[220px] flex-1 sm:max-w-[260px]">
          <Search size={14} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-dim" aria-hidden />
          <Input type="search" aria-label={t('list.filter.text')} placeholder={t('list.filter.textPlaceholder')} value={input} onChange={event => setInput(event.target.value)} className="pl-8" />
        </div>
        <div className="ml-auto flex items-center gap-2">
          {canEdit && s && s.unresolved_links > 0 && (
            <button type="button" onClick={() => setUnresolved(true)} className="motion-fast inline-flex h-8 items-center gap-1.5 rounded-lg px-2 text-[13px] text-muted transition-colors hover:bg-panel hover:text-fg">
              {t('links.unresolved')}
              <span className="tabular-nums text-dim">{formatNumber(s.unresolved_links)}</span>
            </button>
          )}
          <div role="group" aria-label={t('list.viewMode.label')} className="inline-flex rounded-lg border border-line bg-bg p-0.5">
            <button
              type="button"
              aria-pressed={viewMode === 'cards'}
              aria-label={t('list.viewMode.cards')}
              title={t('list.viewMode.cards')}
              onClick={() => setViewOverride('cards')}
              className={`grid size-7 place-items-center rounded-md motion-fast transition-colors ${viewMode === 'cards' ? 'bg-panel-2 text-fg' : 'text-dim hover:text-fg'}`}
            >
              <LayoutGrid size={14} aria-hidden />
            </button>
            <button
              type="button"
              aria-pressed={viewMode === 'table'}
              aria-label={t('list.viewMode.table')}
              title={t('list.viewMode.table')}
              onClick={() => setViewOverride('table')}
              className={`grid size-7 place-items-center rounded-md motion-fast transition-colors ${viewMode === 'table' ? 'bg-panel-2 text-fg' : 'text-dim hover:text-fg'}`}
            >
              <List size={14} aria-hidden />
            </button>
          </div>
        </div>
      </div>
        </>
      }
    >
      <div role="region" aria-label={t('list.listLabel')} className={`motion-base transition-opacity ${list.isPlaceholderData ? 'opacity-60' : ''}`}>
        {list.isError ? (
          <EmptyState tone="bad" title={list.error.message} action={<Button onClick={() => list.refetch()}>{t('retry')}</Button>} />
        ) : list.isPending ? (
          <RowsSkeleton />
        ) : items.length === 0 ? (
          filtered ? (
            <EmptyState
              title={t('list.empty.filtered')}
              action={<Button onClick={() => { setInput(''); setQ(''); setPage(1); setParams(current => withParams(current, { type: '', service: '', environment: '' })); }}>{t('docs.empty.clearType')}</Button>}
            />
          ) : (
            <EmptyState
              title={canImport ? t('list.empty.none') : t('list.empty.noneNoAccess')}
              action={canImport ? <Button onClick={() => setImporting(true)}>{t('docs.import')}</Button> : undefined}
            />
          )
        ) : viewMode === 'cards' ? (
          <div className="flex flex-col gap-4">
            <div className="grid grid-cols-1 gap-3.5 md:grid-cols-2 xl:grid-cols-3">
              {items.map(doc => (
                <article
                  key={doc.id}
                  className="motion-fast flex min-w-0 flex-col justify-between gap-2.5 rounded-xl border border-line bg-panel p-4 transition-colors hover:border-line-strong hover:bg-panel-2/40"
                >
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0 flex-1">
                      <Link
                        to={`/knowledge/documents/${doc.id}`}
                        title={doc.title}
                        className="line-clamp-2 [overflow-wrap:anywhere] text-sm font-semibold leading-5 text-fg no-underline motion-fast transition-colors hover:text-accent-fg"
                      >
                        {doc.title}
                      </Link>
                      <p className="mt-1 truncate font-mono text-xs text-dim" title={doc.path}>{doc.path}</p>
                    </div>
                    <TypeBadge type={doc.type} />
                  </div>

                  {(doc.service || doc.environment || doc.incident_id != null) && (
                    <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted">
                      {doc.service && <span className="max-w-full truncate rounded bg-panel-2 px-1.5 py-0.5 text-muted">{doc.service}</span>}
                      {doc.environment && <span className="max-w-full truncate rounded bg-panel-2 px-1.5 py-0.5 text-muted">{doc.environment}</span>}
                      {doc.incident_id != null && (
                        <Link
                          to={doc.report_id ? `/incidents/${doc.incident_id}` : `/incidents/${doc.incident_id}?tab=postmortem`}
                          className="text-dim hover:text-accent-fg"
                        >
                          {doc.report_id ? t('list.report', { id: doc.report_id }) : t('list.incident', { id: doc.incident_id })}
                        </Link>
                      )}
                    </div>
                  )}

                  <div className="mt-auto flex items-center justify-between gap-2 border-t border-panel-2 pt-2.5 text-xs">
                    <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                      <StatusPill tone={needsReview(doc) ? 'warn' : 'ok'}>
                        {needsReview(doc) ? t('list.status.needsReview') : t('list.status.indexed')}
                      </StatusPill>
                      {doc.needs_verification && <StatusPill tone="warn">{t('attrs.needsVerification')}</StatusPill>}
                      {(() => {
                        const meta = `${doc.source || t('list.sourceImported')} · ${t('list.contentUpdated', { date: date.day(doc.updated_at) })}`;
                        return <span className="truncate text-dim" title={meta}>{meta}</span>;
                      })()}
                    </div>
                    {canDelete && doc.repo_id == null && (
                      <IconButton tone="danger" label={t('list.deleteNamed', { title: doc.title })} onClick={() => setDeleting(doc)}>
                        <Trash2 size={14} aria-hidden />
                      </IconButton>
                    )}
                  </div>
                </article>
              ))}
            </div>
            {total > listPageSize && <Panel>{pagination}</Panel>}
          </div>
        ) : (
          <Table className="min-w-[820px]">
              <THead>
                <Tr>
                  <Th className="text-left">{t('list.columns.title')}</Th>
                  <Th>{t('list.columns.type')}</Th>
                  <Th>{t('list.columns.source')}</Th>
                  <Th>{t('list.columns.owner')}</Th>
                  <Th>{t('list.columns.updated')}</Th>
                  <Th>{t('list.columns.status')}</Th>
                  {canDelete && <Th>{t('list.columns.actions')}</Th>}
                </Tr>
              </THead>
              <TBody>
                {items.map(doc => (
                  <Tr key={doc.id}>
                    <Td className="py-2">
                      <Link to={`/knowledge/documents/${doc.id}`} className="motion-fast font-medium text-fg no-underline transition-colors hover:text-accent-fg">{doc.title}</Link>
                      <span className="block break-all font-mono text-xs leading-[18px] text-dim">
                        {doc.path}
                        <AttrTags doc={doc} />
                        {doc.incident_id != null && (
                          <> · <Link to={doc.report_id ? `/incidents/${doc.incident_id}` : `/incidents/${doc.incident_id}?tab=postmortem`} className="motion-fast font-sans text-dim transition-colors hover:text-accent-fg">{doc.report_id ? t('list.report', { id: doc.report_id }) : t('list.incident', { id: doc.incident_id })}</Link></>
                        )}
                      </span>
                    </Td>
                    <Td className="py-2"><TypeBadge type={doc.type} /></Td>
                    <Td className="py-2 text-muted">{doc.source || t('list.sourceImported')}</Td>
                    <Td className="py-2 text-muted">{doc.owner || '—'}</Td>
                    <Td className="whitespace-nowrap py-2 text-muted">{date.day(doc.updated_at)}</Td>
                    <Td className="py-2">
                      <span className="flex flex-wrap items-center gap-1">
                        <StatusPill tone={needsReview(doc) ? 'warn' : 'ok'}>{needsReview(doc) ? t('list.status.needsReview') : t('list.status.indexed')}</StatusPill>
                        {doc.needs_verification && <StatusPill tone="warn">{t('attrs.needsVerification')}</StatusPill>}
                      </span>
                    </Td>
                    {canDelete && (
                      <Td className="py-2">
                        {doc.repo_id == null && <IconButton tone="danger" label={t('list.deleteNamed', { title: doc.title })} onClick={() => setDeleting(doc)}><Trash2 size={15} aria-hidden /></IconButton>}
                      </Td>
                    )}
                  </Tr>
                ))}
              </TBody>
          </Table>
        )}
      </div>

      {importing && <ImportDialog onClose={() => setImporting(false)} />}
      {pack === 'export' && <ExportDialog onClose={() => setPack(null)} />}
      {pack === 'import' && <PackImportDialog onClose={running => { setPack(null); setPackRunning(running ?? null); }} />}
      {pack !== 'import' && packRunning !== null && <PackImportWatcher id={packRunning} onEnd={() => setPackRunning(null)} />}
      {deleting && <DeleteDialog doc={deleting} onClose={() => setDeleting(null)} />}
      {unresolved && <UnresolvedLinksDialog onClose={() => setUnresolved(false)} />}
    </PinnedPage>
  );
}
