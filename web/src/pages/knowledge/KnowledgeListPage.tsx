import { MoreHorizontal, Search } from 'lucide-react';
import { useEffect, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useSearchParams } from 'react-router';
import { Button, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, EmptyState, FilterBox, InfoTip, Input, Page, PageHeader, Pagination, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, StatusPill, Table, TBody, Td, Th, THead, Tr } from '../../ui';
import { formatNumber } from '../../lib/format';
import { docTypes, listPageSize, useDocumentList, useKnowledgeStats, useRepos, type AttrFilter, type DocType, type KnowledgeDocument } from './api';
import { AttrFilters, readAttrFilter } from './AttrFilters';
import { actionLink, AttrTags, Revision, RowsSkeleton, TypeBadge, useDateFormat, useKnowledgeAccess, withParams } from './common';
import { DeleteDialog } from './DeleteDialog';
import { ImportDialog } from './ImportDialog';
import { ExportDialog } from './ExportDialog';
import { PackImportDialog } from './PackImportDialog';
import { RepoFilter } from './RepoFilter';
import { UnresolvedLinksDialog } from './UnresolvedLinksDialog';
import { VectorIndexPanel } from './VectorIndexPanel';

/** Repository files follow their source, so they are never flagged for review. */
const needsReview = (doc: KnowledgeDocument) => doc.needs_review && doc.type !== 'code';

/** Radix Select cannot hold an empty value, so "all types" is this stand-in. */
const allTypes = 'all';

function StatCard({ label, tip, value, note }: { label: string; tip?: string; value: ReactNode; note?: string }) {
  return (
    <div className="rounded-[10px] border border-line bg-panel px-3.5 py-3">
      <span className="flex h-[18px] items-center gap-1 text-xs text-muted">
        {label}
        {tip && <InfoTip>{tip}</InfoTip>}
      </span>
      <p className="mt-0.5 text-xl font-semibold leading-7 tabular-nums">
        {value}
        {note && <span className="ml-2 text-xs font-normal text-muted">{note}</span>}
      </p>
    </div>
  );
}

/** The knowledge base page: totals, and the table of imported documents. */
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
  // The repositories page links here with ?repo=<id> to list one source's files.
  const [repo, setRepo] = useState<number | ''>(() => {
    const value = Number(params.get('repo'));
    return Number.isInteger(value) && value > 0 ? value : '';
  });
  const repos = useRepos();
  const [input, setInput] = useState('');
  const [q, setQ] = useState('');
  const [page, setPage] = useState(1);
  // A type reached through the address (back, forward, a link) starts from its first page.
  useEffect(() => setPage(1), [type]);
  const [importing, setImporting] = useState(false);
  const [pack, setPack] = useState<'export' | 'import' | null>(null);
  const [deleting, setDeleting] = useState<KnowledgeDocument | null>(null);
  const [unresolved, setUnresolved] = useState(false);
  const list = useDocumentList({ type, repo, q, page, ...attrs });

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
  const filtered = type !== '' || repo !== '' || q !== '' || attrs.service !== '' || attrs.environment !== '';

  return (
    <Page>
      <PageHeader
        title={t('list.title')}
        actions={
          // One group, so a narrow window moves the three together instead of dropping the last one alone.
          <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
            <Link to="/docs" className={`${actionLink} h-[34px]`}>{t('list.toSearch')}</Link>
            <Link to="/knowledge/repos" className={`${actionLink} h-[34px]`}>{t('repos.title')}</Link>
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

      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <StatCard label={t('list.stats.documents')} value={s ? formatNumber(s.documents) : '—'} note={s ? t('list.stats.addedThisWeek', { count: s.added_this_week }) : undefined} />
        <StatCard label={t('list.stats.chunks')} value={s ? formatNumber(s.chunks) : '—'} />
        <StatCard label={t('list.stats.needsReview')} tip={t('list.stats.needsReviewTip')} value={s ? formatNumber(s.needs_review) : '—'} />
        <StatCard label={t('list.stats.lastImported')} value={s?.last_imported_at ? date.dateTime(s.last_imported_at) : '—'} />
      </div>

      <VectorIndexPanel />

      <nav aria-label={t('list.tabsLabel')} className="flex flex-wrap gap-1 border-b border-panel-2">
        <span aria-current="page" className="inline-flex min-h-10 items-center gap-1.5 border-b-2 border-accent-fg px-3 text-sm font-semibold">
          {t('list.stats.documents')} {s && <span className="font-normal text-dim">{formatNumber(s.documents)}</span>}
        </span>
      </nav>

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
        {repos.data && repos.data.items.length > 0 && (
          <RepoFilter
            repos={repos.data.items}
            value={repo}
            onChange={value => {
              setRepo(value);
              setPage(1);
            }}
          />
        )}
        <AttrFilters value={attrs} onChange={chooseAttrs} />
        <div className="relative min-w-[240px]">
          <Search size={14} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-dim" aria-hidden />
          <Input type="search" aria-label={t('list.filter.text')} placeholder={t('list.filter.textPlaceholder')} value={input} onChange={event => setInput(event.target.value)} className="pl-8" />
        </div>
        {canEdit && s && s.unresolved_links > 0 && (
          <button type="button" onClick={() => setUnresolved(true)} className="motion-fast ml-auto inline-flex h-8 items-center gap-1.5 rounded-lg px-2 text-[13px] text-muted transition-colors hover:bg-panel hover:text-fg">
            {t('links.unresolved')}
            <span className="tabular-nums text-dim">{formatNumber(s.unresolved_links)}</span>
          </button>
        )}
      </div>

      <section aria-label={t('list.listLabel')} className={`motion-base overflow-x-auto rounded-[10px] border border-line bg-panel transition-opacity ${list.isPlaceholderData ? 'opacity-60' : ''}`}>
        {list.isError ? (
          <EmptyState tone="bad" title={list.error.message} action={<Button onClick={() => list.refetch()}>{t('retry')}</Button>} />
        ) : list.isPending ? (
          <RowsSkeleton />
        ) : items.length === 0 ? (
          filtered ? (
            <EmptyState title={t('list.empty.filtered')} />
          ) : (
            <EmptyState
              title={canImport ? t('list.empty.none') : t('list.empty.noneNoAccess')}
              action={canImport ? <Button onClick={() => setImporting(true)}>{t('docs.import')}</Button> : undefined}
            />
          )
        ) : (
          <>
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
                      <Link to={`/knowledge/documents/${doc.id}`} className={`motion-fast font-medium text-fg no-underline transition-colors hover:text-accent-fg ${doc.type === 'code' ? 'break-all font-mono text-[13px]' : ''}`}>{doc.title}</Link>
                      <span className="block break-all font-mono text-xs leading-[18px] text-dim">
                        {doc.type === 'code' ? <Revision repoId={doc.repo_id} commit={doc.repo_commit} /> : doc.path}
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
                        {doc.type !== 'code' && <Button size="sm" aria-label={t('list.deleteNamed', { title: doc.title })} onClick={() => setDeleting(doc)}>{t('list.delete')}</Button>}
                      </Td>
                    )}
                  </Tr>
                ))}
              </TBody>
            </Table>
            {total > 0 && <Pagination page={page} pageSize={listPageSize} total={total} onPage={setPage} />}
          </>
        )}
      </section>

      {importing && <ImportDialog onClose={() => setImporting(false)} />}
      {pack === 'export' && <ExportDialog onClose={() => setPack(null)} />}
      {pack === 'import' && <PackImportDialog onClose={() => setPack(null)} />}
      {deleting && <DeleteDialog doc={deleting} onClose={() => setDeleting(null)} />}
      {unresolved && <UnresolvedLinksDialog onClose={() => setUnresolved(false)} />}
    </Page>
  );
}
