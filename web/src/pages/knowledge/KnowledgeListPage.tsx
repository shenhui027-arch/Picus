import { LayoutGrid, List, MoreHorizontal, Trash2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useSearchParams } from 'react-router';
import { Button, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, EmptyState, FilterSelect, IconButton, InfoTip, PageHeader, Pagination, PinnedPage, SearchBox, Segmented, StatusPill, Table, TBody, Td, Th, THead, Tooltip, Tr } from '../../ui';
import { formatNumber } from '../../lib/format';
import { postmortemPath } from '../postmortem/api';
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
  const q = params.get('q') ?? '';
  const [input, setInput] = useState(q);
  const pageNum = Number(params.get('page'));
  const page = Number.isSafeInteger(pageNum) && pageNum > 0 ? pageNum : 1;
  const setPage = (next: number, replace = false) =>
    setParams(current => withParams(current, { page: next > 1 ? String(next) : '' }), { replace });
  const documentState = { knowledgeSearch: params.toString() };
  const [importing, setImporting] = useState(false);
  const [pack, setPack] = useState<'export' | 'import' | null>(null);
  // A pack import left running when its dialog closed; followed here until it ends.
  const [packRunning, setPackRunning] = useState<number | null>(null);
  const [deleting, setDeleting] = useState<KnowledgeDocument | null>(null);
  const [unresolved, setUnresolved] = useState(false);
  const view = params.get('view');
  const list = useDocumentList({ type, q, page, ...attrs });
  // A page emptied by a delete goes back to the last page that still has rows.
  const lastPage = Math.max(1, Math.ceil((list.data?.total ?? 0) / listPageSize));
  useEffect(() => {
    if (list.data && !list.isPlaceholderData && page > lastPage) setPage(lastPage, true);
  }, [list.data, list.isPlaceholderData, page, lastPage, setParams]);

  function chooseAttrs(change: Partial<AttrFilter>) {
    setParams(current => withParams(current, { ...change, page: '' }));
  }

  useEffect(() => setInput(current => current.trim() === q ? current : q), [q]);
  useEffect(() => {
    if (input.trim() === q) return;
    const handle = setTimeout(() => {
      setParams(current => withParams(current, { q: input.trim(), page: '' }), { replace: true });
    }, 300);
    return () => clearTimeout(handle);
  }, [input, q, setParams]);

  const s = stats.data;
  const total = list.data?.total ?? 0;
  const items = list.data?.items ?? [];
  const filtered = type !== '' || q !== '' || attrs.service !== '' || attrs.environment !== '';
  const viewMode = view === 'cards' || view === 'table' ? view : page === 1 && total <= 12 ? 'cards' : 'table';
  const pagination = !list.isError && !list.isPending && items.length > 0 && total > 0 ? (
    <Pagination page={page} pageSize={listPageSize} total={total} onPage={setPage} />
  ) : undefined;

  return (
    <PinnedPage
      scroll="page"
      scrollKey={`${page}:${type}:${q}:${attrs.service}:${attrs.environment}`}
      header={
        <>
      <PageHeader
        className="[&>div:first-child]:basis-28"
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
        <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-muted">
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

      <div className="flex flex-wrap items-center gap-2">
        <div className="flex w-full flex-wrap items-center gap-2 sm:contents">
          <FilterSelect<DocType | ''>
            label={t('list.filter.type')}
            value={type}
            onChange={value => {
              setParams(current => withParams(current, { type: value, page: '' }));
            }}
            options={[
              { value: '', label: t('list.filter.all') },
              ...docTypes.map(value => ({ value, label: t(`type.${value}`) })),
            ]}
          />
          <AttrFilters value={attrs} onChange={chooseAttrs} />
        </div>
        <SearchBox
          value={input}
          onChange={setInput}
          label={t('list.filter.text')}
          placeholder={t('list.filter.textPlaceholder')}
          className="min-w-[min(100%,220px)] flex-1 sm:max-w-[260px]"
        />
        <div className="ml-auto flex max-w-full flex-wrap items-center justify-end gap-2">
          {canEdit && s && s.unresolved_links > 0 && (
            <button type="button" onClick={() => setUnresolved(true)} className="motion-fast inline-flex h-8 items-center gap-1.5 rounded-lg px-2 text-[13px] text-muted transition-colors hover:bg-panel hover:text-fg">
              {t('links.unresolved')}
              <span className="tabular-nums text-dim">{formatNumber(s.unresolved_links)}</span>
            </button>
          )}
          <Segmented<'cards' | 'table'>
            value={viewMode}
            onChange={value => setParams(current => withParams(current, { view: value }), { replace: true })}
            label={t('list.viewMode.label')}
            options={[
              {
                value: 'cards',
                label: (
                  <Tooltip content={t('list.viewMode.cards')}>
                    <span className="inline-flex items-center" aria-label={t('list.viewMode.cards')}>
                      <LayoutGrid size={14} aria-hidden />
                    </span>
                  </Tooltip>
                ),
              },
              {
                value: 'table',
                label: (
                  <Tooltip content={t('list.viewMode.table')}>
                    <span className="inline-flex items-center" aria-label={t('list.viewMode.table')}>
                      <List size={14} aria-hidden />
                    </span>
                  </Tooltip>
                ),
              },
            ]}
          />
        </div>
      </div>
        </>
      }
    >
      <div role="region" aria-label={t('list.listLabel')} className={`flex flex-col gap-3 motion-base transition-opacity ${list.isPlaceholderData ? 'opacity-60' : ''}`}>
        <VectorIndexPanel hideOff={!stats.isError} />
        {list.isError && !list.data ? (
          <div className="ui-list"><EmptyState tone="bad" title={list.error.message} action={<Button size="sm" onClick={() => void list.refetch()}>{t('retry')}</Button>} /></div>
        ) : list.isPending ? (
          <div className="ui-list"><RowsSkeleton /></div>
        ) : items.length === 0 ? (
          <div className="ui-list">
            {filtered ? (
              <EmptyState
                title={t('list.empty.filtered')}
                action={<Button onClick={() => { setInput(''); setParams(current => withParams(current, { q: '', page: '', type: '', service: '', environment: '' })); }}>{t('docs.empty.clearType')}</Button>}
              />
            ) : (
              <EmptyState
                title={canImport ? t('list.empty.none') : t('list.empty.noneNoAccess')}
                action={canImport ? <Button onClick={() => setImporting(true)}>{t('docs.import')}</Button> : undefined}
              />
            )}
          </div>
        ) : viewMode === 'cards' ? (
          <div className="flex flex-col gap-4">
            <div className="grid grid-cols-1 gap-3.5 md:grid-cols-2 xl:grid-cols-3">
              {items.map(doc => (
                <article
                  key={doc.id}
                  className="motion-fast flex min-w-0 flex-col gap-2.5 rounded-xl border border-line bg-panel p-4 transition-colors hover:border-line-strong hover:bg-panel-2/40"
                >
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0 flex-1">
                      <Tooltip content={doc.title}>
                        <Link
                          to={`/knowledge/documents/${doc.id}`} state={documentState}
                          className="line-clamp-2 [overflow-wrap:anywhere] text-sm font-semibold leading-5 text-fg no-underline motion-fast transition-colors hover:text-accent-fg"
                        >
                          {doc.title}
                        </Link>
                      </Tooltip>
                      <Tooltip content={doc.path}><p className="mt-1 truncate font-mono text-xs text-dim">{doc.path}</p></Tooltip>
                    </div>
                    <TypeBadge type={doc.type} />
                  </div>

                  {(doc.service || doc.environment || doc.incident_id != null) && (
                    <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted">
                      <AttrTags doc={doc} spaced={false} />
                      {doc.incident_id != null && (
                        <Link
                          to={doc.report_id ? `/incidents/${doc.incident_id}?report=${doc.report_id}#investigation` : postmortemPath(doc.incident_id, doc.postmortem_id)}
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
                        return <Tooltip content={meta}><span className="truncate text-dim">{meta}</span></Tooltip>;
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
            {total > listPageSize && <div className="overflow-hidden rounded-[10px] border border-line bg-panel [&>nav]:border-t-0">{pagination}</div>}
          </div>
        ) : (
          <div className="flex flex-col gap-3">
            <div className="ui-list overflow-x-auto">
              <Table className="min-w-[820px]">
                <THead>
                  <Tr>
                    <Th className="text-left">{t('list.columns.title')}</Th>
                    <Th>{t('list.columns.type')}</Th>
                    <Th>{t('list.columns.source')}</Th>
                    <Th>{t('list.columns.owner')}</Th>
                    <Th className="pr-5 text-right">{t('list.columns.updated')}</Th>
                    <Th>{t('list.columns.status')}</Th>
                    {canDelete && <Th>{t('list.columns.actions')}</Th>}
                  </Tr>
                </THead>
                <TBody>
                  {items.map(doc => (
                    <Tr key={doc.id}>
                      <Td className="py-2">
                        <Link to={`/knowledge/documents/${doc.id}`} state={documentState} className="motion-fast font-medium text-fg no-underline transition-colors hover:text-accent-fg">{doc.title}</Link>
                        <span className="block break-all font-mono text-xs leading-[18px] text-dim">
                          {doc.path}
                          <AttrTags doc={doc} />
                          {doc.incident_id != null && (
                            <> · <Link to={doc.report_id ? `/incidents/${doc.incident_id}?report=${doc.report_id}#investigation` : postmortemPath(doc.incident_id, doc.postmortem_id)} className="motion-fast font-sans text-dim transition-colors hover:text-accent-fg">{doc.report_id ? t('list.report', { id: doc.report_id }) : t('list.incident', { id: doc.incident_id })}</Link></>
                          )}
                        </span>
                      </Td>
                      <Td className="py-2"><TypeBadge type={doc.type} /></Td>
                      <Td className="py-2 text-muted">{doc.source || t('list.sourceImported')}</Td>
                      <Td className="py-2 text-muted">{doc.owner || '—'}</Td>
                      <Td className="whitespace-nowrap py-2 pr-5 text-right tabular-nums text-muted">{date.day(doc.updated_at)}</Td>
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
            </div>
            {total > listPageSize && <div className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-panel [&>nav]:border-t-0">{pagination}</div>}
          </div>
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
