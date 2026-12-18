import { ChevronRight, FileText, FolderGit2, Search, TextSearch } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate } from 'react-router';
import { formatNumber, formatPercent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Ago, BlockError, Button, Donut, EmptyState, Gauge, gridRow, PageHeader, Page, Panel, SkeletonRows, StatusPill, TagCell, type ChartSegment, type Tone } from '../../ui';
import { OverviewCard } from '../overview/OverviewCard';
import '../overview/overview.css';
import { docTypes, useDocumentList, useKnowledgeStats, useRepos, useVectorIndex, type DocType, type RepoStatus } from './api';
import { AttrTags, indexTone, needsReview, repoTone, TypeBadge, useKnowledgeAccess } from './common';
import { ImportDialog } from './ImportDialog';
import { KnowledgeTabs } from './KnowledgeTabs';

// One shade of the accent per type, the same in the ring and its legend.
const typeShade: Record<DocType, string> = {
  sop: 'var(--color-accent)',
  runbook: 'color-mix(in srgb, var(--color-accent) 68%, var(--color-panel))',
  case: 'color-mix(in srgb, var(--color-accent) 44%, var(--color-panel))',
  manual: 'color-mix(in srgb, var(--color-accent) 24%, var(--color-panel))',
};
const recentCount = 6;

/** The knowledge center's landing page: a way to search, the three sections as cards, and what changed lately. */
export function KnowledgeOverview() {
  const { t } = useTranslation(['knowledge', 'common']);
  const navigate = useNavigate();
  const timezone = useTimezone();
  const { canImport } = useKnowledgeAccess();
  const stats = useKnowledgeStats();
  const recent = useDocumentList({ type: '', q: '', page: 1, service: '', environment: '' });
  const repos = useRepos();
  const index = useVectorIndex();
  const [query, setQuery] = useState('');
  const [importing, setImporting] = useState(false);

  const s = stats.data;
  const docs = s?.documents ?? 0;
  const repoItems = repos.data?.items ?? [];
  const failedRepos = repoItems.filter(repo => repo.status === 'failed').length;
  const syncingRepos = repoItems.filter(repo => repo.status === 'syncing').length;
  const lastSynced = repoItems.reduce<string | null>((latest, repo) => {
    const at = 'last_synced_at' in repo ? (repo.last_synced_at as string | null) : null;
    return at && (!latest || at > latest) ? at : latest;
  }, null);
  const indexState = index.data?.state;
  const activeSpace = index.data?.spaces.find(space => space.state === 'active');
  const typeSegments: ChartSegment[] = s ? docTypes.map(type => ({ value: s.by_type[type], color: typeShade[type], label: t(`type.${type}`) })) : [];
  const repoSegments: ChartSegment[] = (['ok', 'syncing', 'pending', 'partial', 'failed'] as RepoStatus[]).map(status => ({
    value: repoItems.filter(repo => repo.status === status).length,
    tone: repoTone[status],
    label: t(`repos.status.${status}`),
  }));

  function search(event: FormEvent) {
    event.preventDefault();
    const q = query.trim();
    void navigate(q ? `/knowledge?${new URLSearchParams({ tab: 'search', q })}` : '/knowledge?tab=search');
  }

  const docsBadge: { tone: Tone; label: string } | null =
    s && s.needs_review > 0 ? { tone: 'warn', label: t('overview.needsReview', { count: s.needs_review }) } : null;
  const indexBadge: { tone: Tone; label: string } | null = indexState
    ? { tone: indexTone[indexState], label: indexState === 'partial' && activeSpace ? t('index.state.partial', { percent: formatPercent(activeSpace.coverage) }) : t(`index.state.${indexState}`) }
    : null;
  const repoBadge: { tone: Tone; label: string } | null =
    failedRepos > 0
      ? { tone: 'bad', label: t('overview.reposFailed', { count: failedRepos }) }
      : syncingRepos > 0
        ? { tone: 'info', label: t('repos.status.syncing') }
        : null;

  return (
    <Page>
      <PageHeader
        title={t('hubTitle')}
        actions={canImport && <Button variant="primary" onClick={() => setImporting(true)}>{t('docs.import')}</Button>}
      />
      <KnowledgeTabs activeTab="overview" />

      <form onSubmit={search} role="search" className="group relative">
        <Search size={17} aria-hidden className="pointer-events-none absolute left-4 top-1/2 -translate-y-1/2 text-dim transition-colors group-focus-within:text-accent-text" />
        <input
          value={query}
          onChange={event => setQuery(event.target.value)}
          placeholder={t('overview.searchPlaceholder')}
          aria-label={t('tabs.search')}
          className="motion-fast h-12 w-full rounded-xl border border-line bg-panel pl-11 pr-4 text-[15px] text-fg shadow-sm transition-[border-color,box-shadow] placeholder:text-dim focus:outline-none focus-visible:border-accent focus-visible:ring-4 focus-visible:ring-accent/15"
        />
      </form>

      <div className="overview-page">
        <div className="overview-modules">
        {stats.isPending ? (
          [0, 1, 2].map(key => <div key={key} aria-hidden className="overview-module ui-skeleton" />)
        ) : (
          <>
            <OverviewCard
              to="/knowledge?tab=documents"
              icon={FileText}
              label={t('tabs.documents')}
              badge={stats.isError ? { tone: 'bad', label: t('common:overview.states.error') } : docsBadge}
              value={s ? formatNumber(docs) : '—'}
              unit={s ? t('overview.docUnit') : undefined}
              live={docs > 0}
              visual={docs > 0 && <span className="ml-auto shrink-0 pl-2"><Donut subject={t('overview.composition')} segments={typeSegments} size={52} /></span>}
              detail={
                !s ? t('common:overview.defaultErrorHint') : docs === 0 ? t('overview.docsEmpty') : t('overview.addedThisWeek', { count: s.added_this_week })
              }
              footer={s?.last_imported_at ? <>{t('list.stats.lastImported')} · <Ago at={s.last_imported_at} timezone={timezone} /></> : null}
              action={t('common:overview.enter')}
            />
            <OverviewCard
              to="/knowledge?tab=search"
              icon={TextSearch}
              label={t('tabs.search')}
              badge={index.isError ? { tone: 'bad', label: t('common:overview.states.error') } : indexBadge}
              value={s ? formatNumber(s.chunks) : '—'}
              unit={s ? t('overview.chunkUnit') : undefined}
              live={(s?.chunks ?? 0) > 0}
              visual={activeSpace && indexState !== 'off' && <Gauge ratio={activeSpace.coverage} tone={indexState ? indexTone[indexState] : 'accent'} size={52} label={t('tabs.search')} />}
              detail={
                index.isPending ? t('common:loading')
                  : index.isError ? t('common:overview.defaultErrorHint')
                  : indexState === 'off' || !activeSpace
                    ? t('index.off')
                    : t('overview.semantic', { model: activeSpace.model, percent: formatPercent(activeSpace.coverage) })
              }
              action={t('common:overview.enter')}
            />
            <OverviewCard
              to="/knowledge?tab=repos"
              icon={FolderGit2}
              label={t('tabs.repos')}
              badge={repos.isError ? { tone: 'bad', label: t('common:overview.states.error') } : repoBadge}
              value={repos.data ? repoItems.length : '—'}
              unit={repos.data ? t('overview.repoUnit') : undefined}
              live={repoItems.length > 0}
              visual={repoItems.length > 0 && <Donut subject={t('tabs.repos')} segments={repoSegments} size={52} />}
              detail={repos.data && repoItems.length === 0 ? t('repos.empty') : repoItems.map(repo => repo.name).join(' · ')}
              footer={lastSynced ? <>{t('overview.lastSynced')} · <Ago at={lastSynced} timezone={timezone} /></> : null}
              action={t('common:overview.enter')}
            />
          </>
        )}
        </div>
      </div>

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
        <Panel
          className={docs > 0 || repoItems.length > 0 ? 'lg:col-span-2' : 'lg:col-span-3'}
          title={t('overview.recent')}
          actions={docs > 0 && <Link to="/knowledge?tab=documents" className="inline-flex items-center gap-0.5 text-xs font-medium text-muted hover:text-fg">{t('overview.allDocs')}<ChevronRight size={13} aria-hidden /></Link>}
        >
          {recent.isPending ? (
            <SkeletonRows rows={4} />
          ) : recent.isError && !recent.data ? (
            <BlockError message={recent.error.message} onRetry={() => void recent.refetch()} className="m-3" />
          ) : (recent.data?.items.length ?? 0) === 0 ? (
            <EmptyState
              title={t('overview.docsEmpty')}
              action={canImport ? <Button variant="primary" size="sm" onClick={() => setImporting(true)}>{t('docs.import')}</Button> : undefined}
            />
          ) : (
            <ul className="grid grid-cols-[auto_minmax(0,1fr)_auto] gap-x-3 px-2 py-2">
              {recent.data?.items.slice(0, recentCount).map(doc => (
                <li key={doc.id} className={gridRow}>
                  <Link to={`/knowledge/documents/${doc.id}`} className={`${gridRow} motion-fast rounded-lg px-2 py-2 transition-colors hover:bg-panel-2/60`}>
                    <TagCell>
                      <TypeBadge type={doc.type} />
                    </TagCell>
                    <span className="flex min-w-0 items-center gap-2">
                      <span className="min-w-0 flex-1 text-[13px] text-fg [overflow-wrap:anywhere] max-sm:line-clamp-3 sm:truncate">{doc.title}</span>
                      {needsReview(doc) && <StatusPill tone="warn">{t('list.stats.needsReview')}</StatusPill>}
                      <span className="hidden shrink-0 items-center gap-1 md:flex"><AttrTags doc={doc} /></span>
                    </span>
                    <span className="whitespace-nowrap text-right text-xs tabular-nums text-dim"><Ago at={doc.updated_at} timezone={timezone} /></span>
                  </Link>
                </li>
              ))}
            </ul>
          )}
        </Panel>

        <div className={`min-w-0 flex-col gap-4 ${docs > 0 || repoItems.length > 0 ? 'flex' : 'hidden'}`}>
          {docs > 0 && s && (
            <Panel title={t('overview.composition')}>
              <div className="flex flex-wrap items-center justify-center gap-x-3 gap-y-4 p-3">
                <Donut subject={t('overview.composition')} segments={typeSegments} size={104} thickness={12} center={<span className="flex flex-col items-center leading-tight"><span className="text-base">{formatNumber(docs)}</span><span className="text-[10px] font-normal text-dim">{t('overview.docUnit')}</span></span>} />
                <div className="flex min-w-0 flex-[1_1_180px] flex-col gap-1.5">
                  <ul className="-my-1 flex flex-col">
                    {docTypes.filter(type => s.by_type[type] > 0 || docs === 0).map(type => (
                      <li key={type}>
                        <Link
                          to={`/knowledge?${new URLSearchParams({ tab: 'documents', type })}`}
                          className="motion-fast flex items-center gap-2.5 rounded-lg px-2 py-1.5 text-[13px] transition-colors hover:bg-panel-2/60"
                        >
                          <span className="size-2 shrink-0 rounded-full" style={{ background: typeShade[type] }} aria-hidden />
                          <span className="min-w-0 flex-1 text-muted [overflow-wrap:anywhere]">{t(`type.${type}`)}</span>
                          <span className="tabular-nums text-fg">{formatNumber(s.by_type[type])}</span>
                          <span className="w-14 text-right text-xs tabular-nums text-dim">{formatPercent(s.by_type[type] / docs)}</span>
                        </Link>
                      </li>
                    ))}
                  </ul>
                  {docTypes.some(type => s.by_type[type] === 0) && (
                    <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-t border-line/60 px-2 pt-1.5 text-xs text-dim">
                      {docTypes.filter(type => s.by_type[type] === 0).map(type => (
                        <Link
                          key={type}
                          to={`/knowledge?${new URLSearchParams({ tab: 'documents', type })}`}
                          className="motion-fast inline-flex items-center gap-1.5 transition-colors hover:text-muted"
                        >
                          <span className="size-1.5 shrink-0 rounded-full" style={{ background: typeShade[type] }} aria-hidden />
                          <span>{t(`type.${type}`)}</span>
                          <span className="tabular-nums">0</span>
                        </Link>
                      ))}
                    </div>
                  )}
                </div>
              </div>
            </Panel>
          )}

          {repoItems.length > 0 && (
            <Panel title={t('tabs.repos')}>
              <ul className="flex flex-col px-2 py-2">
                {repoItems.map(repo => (
                  <li key={repo.id}>
                    <Link
                      to={`/knowledge/repos/${repo.id}/code`}
                      className="motion-fast flex min-w-0 items-center gap-2.5 rounded-lg px-2 py-1.5 text-[13px] transition-colors hover:bg-panel-2/60"
                    >
                      <FolderGit2 size={14} className="shrink-0 text-dim" aria-hidden />
                      <span className="min-w-0 flex-1 truncate text-fg">{repo.name}</span>
                      {repo.indexed_version && <span className="max-w-[35%] truncate font-mono text-xs text-dim">{repo.indexed_version}</span>}
                      <StatusPill tone={repoTone[repo.status]}>{t(`repos.status.${repo.status}`)}</StatusPill>
                    </Link>
                  </li>
                ))}
              </ul>
            </Panel>
          )}
        </div>
      </div>

      {importing && <ImportDialog onClose={() => setImporting(false)} />}
    </Page>
  );
}
