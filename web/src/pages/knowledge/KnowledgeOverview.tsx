import { ChevronRight, FileText, FolderGit2, Search, ShieldAlert, TextSearch } from 'lucide-react';
import { useMemo, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate } from 'react-router';
import { formatNumber, formatPercent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import {
  Ago,
  BlockError,
  Button,
  Donut,
  EmptyState,
  gridRow,
  LegendItem,
  MetricGauge,
  Page,
  PageHeader,
  Panel,
  Segmented,
  SkeletonRows,
  StackBar,
  StatusPill,
  TagCell,
  type ChartSegment,
  type Tone,
} from '../../ui';
import { OverviewCard } from '../overview/OverviewCard';
import '../overview/overview.css';
import {
  docTypes,
  isFullRepo,
  useDocumentFacets,
  useDocumentList,
  useKnowledgeStats,
  useRepos,
  useVectorIndex,
  type DocType,
} from './api';
import { AttrTags, indexTone, needsReview, repoTone, TypeBadge, useKnowledgeAccess } from './common';
import { ImportDialog } from './ImportDialog';
import {
  deriveDailyFromLoaded,
  KnowledgeFlowSankey,
  KnowledgeGrowthChart,
  RepoLanguageTreemap,
  ServiceCoverageChart,
} from './KnowledgeCharts';
import { KnowledgeTabs } from './KnowledgeTabs';

// One shade of the accent per type, the same in the ring and its legend.
const typeShade: Record<DocType, string> = {
  sop: 'var(--color-accent)',
  runbook: 'color-mix(in srgb, var(--color-accent) 68%, var(--color-panel))',
  case: 'color-mix(in srgb, var(--color-accent) 44%, var(--color-panel))',
  manual: 'color-mix(in srgb, var(--color-accent) 24%, var(--color-panel))',
};
const recentCount = 6;

type ChartMode = 'cumulative' | 'daily';
type WindowDays = 14 | 30 | 90;
type DistTab = 'composition' | 'services' | 'repos';
type RecentFilter = 'all' | 'review';

/** The knowledge center's landing page: search, 4 KPI cards, growth trend & RAG health, and updates with distribution. */
export function KnowledgeOverview() {
  const { t } = useTranslation(['knowledge', 'common']);
  const navigate = useNavigate();
  const timezone = useTimezone();
  const { canImport } = useKnowledgeAccess();
  const [chartMode, setChartMode] = useState<ChartMode>('cumulative');
  const [days, setDays] = useState<WindowDays>(30);
  const [recentFilter, setRecentFilter] = useState<RecentFilter>('all');
  const [distTab, setDistTab] = useState<DistTab>('composition');
  const [query, setQuery] = useState('');
  const [importing, setImporting] = useState(false);

  const stats = useKnowledgeStats(days);
  const facets = useDocumentFacets();
  const recent = useDocumentList({ type: '', q: '', page: 1, service: '', environment: '' });
  const repos = useRepos();
  const index = useVectorIndex();

  const s = stats.data;
  const docs = s?.documents ?? 0;
  const repoItems = repos.data?.items ?? [];
  const failedRepos = repoItems.filter(repo => repo.status === 'failed').length;
  const syncingRepos = repoItems.filter(repo => repo.status === 'syncing').length;
  const totalSymbols = useMemo(
    () => repoItems.reduce((sum, repo) => sum + (isFullRepo(repo) ? (repo.graph?.stats.symbols ?? 0) : 0), 0),
    [repoItems],
  );
  const languageSegments = useMemo<ChartSegment[]>(() => {
    const totals = new Map<string, number>();
    for (const repo of repoItems) {
      if (!isFullRepo(repo) || !repo.graph?.stats.languages) continue;
      for (const [lang, item] of Object.entries(repo.graph.stats.languages)) {
        if (item.symbols > 0) totals.set(lang, (totals.get(lang) ?? 0) + item.symbols);
      }
    }
    const palette: Tone[] = ['accent', 'info', 'ok', 'warn', 'neutral'];
    return [...totals.entries()]
      .sort((a, b) => b[1] - a[1])
      .slice(0, 5)
      .map(([label, value], idx) => ({ label, value, tone: palette[idx % palette.length] }));
  }, [repoItems]);

  const lastSynced = repoItems.reduce<string | null>((latest, repo) => {
    const at = 'last_synced_at' in repo ? (repo.last_synced_at as string | null) : null;
    return at && (!latest || at > latest) ? at : latest;
  }, null);
  const indexState = index.data?.state;
  const activeSpace = index.data?.spaces.find(space => space.state === 'active');

  const derived = useMemo(() => {
    if (s?.daily && s.baseline) return null;
    if (!recent.data) return null;
    return deriveDailyFromLoaded(recent.data.items, recent.data.total, repoItems, days);
  }, [days, recent.data, repoItems, s?.baseline, s?.daily]);

  const timeline = s?.daily && s.baseline
    ? { baseline: s.baseline, daily: s.daily, source: 'server' as const }
    : derived
      ? { baseline: derived.baseline, daily: derived.daily, source: 'client' as const }
      : null;

  const sources = s?.by_source ?? derived?.bySource ?? null;
  const sourceSegments = useMemo<ChartSegment[]>(() => {
    if (!sources) return [];
    return [
      { label: t('overview.sources.manual'), value: sources.manual, tone: 'accent' },
      { label: t('overview.sources.case'), value: sources.case, tone: 'info' },
      { label: t('overview.sources.repo'), value: sources.repo, tone: 'ok' },
    ];
  }, [sources, t]);

  const indexSegments = useMemo<ChartSegment[]>(() => {
    if (!activeSpace) return [];
    const { counts } = activeSpace;
    return [
      { label: t('overview.indexCounts.indexed'), value: counts.indexed, tone: 'ok' },
      { label: t('overview.indexCounts.pending'), value: counts.pending, tone: 'info' },
      { label: t('overview.indexCounts.retrying'), value: counts.retrying + counts.slow, tone: 'warn' },
      { label: t('overview.indexCounts.failed'), value: counts.gave_up, tone: 'bad' },
      { label: t('overview.indexCounts.excluded'), value: counts.excluded, tone: 'neutral' },
    ];
  }, [activeSpace, t]);

  const typeSegments: ChartSegment[] = s
    ? docTypes.map(type => ({ value: s.by_type[type], color: typeShade[type], label: t(`type.${type}`) }))
    : [];

  const needsReviewCount = s?.needs_review ?? 0;
  const unresolvedCount = s?.unresolved_links ?? 0;
  const governanceTotal = needsReviewCount + unresolvedCount;

  const recentDocs = useMemo(() => {
    const list = recent.data?.items ?? [];
    const filtered = recentFilter === 'review' ? list.filter(needsReview) : list;
    return filtered.slice(0, recentCount);
  }, [recent.data?.items, recentFilter]);

  function search(event: FormEvent) {
    event.preventDefault();
    const q = query.trim();
    void navigate(q ? `/knowledge?${new URLSearchParams({ tab: 'search', q })}` : '/knowledge?tab=search');
  }

  const docsBadge: { tone: Tone; label: string } | null =
    needsReviewCount > 0 ? { tone: 'warn', label: t('overview.needsReview', { count: needsReviewCount }) } : null;
  const indexBadge: { tone: Tone; label: string } | null = indexState
    ? {
        tone: indexTone[indexState],
        label: indexState === 'partial' && activeSpace
          ? t('index.state.partial', { percent: formatPercent(activeSpace.coverage) })
          : t(`index.state.${indexState}`),
      }
    : null;
  const repoBadge: { tone: Tone; label: string } | null =
    failedRepos > 0
      ? { tone: 'bad', label: t('overview.reposFailed', { count: failedRepos }) }
      : syncingRepos > 0
        ? { tone: 'info', label: t('repos.status.syncing') }
        : null;
  const govBadge: { tone: Tone; label: string } | null = s
    ? governanceTotal > 0
      ? { tone: 'warn', label: t('overview.governancePending') }
      : { tone: 'ok', label: t('overview.governanceClean') }
    : null;

  const hasEmbeddedSeries = Boolean(
    timeline && (
      timeline.baseline.embedded_chunks > 0 ||
      timeline.daily.some(point => point.embedded_chunks > 0) ||
      (indexState && indexState !== 'off' && activeSpace)
    ),
  );
  const hasReposSeries = Boolean(
    repoItems.length > 0 ||
    (timeline && (timeline.baseline.repos > 0 || timeline.daily.some(point => point.repos > 0))),
  );

  return (
    <Page className="@container/knowledge">
      <PageHeader
        title={t('hubTitle')}
        actions={canImport && <Button variant="primary" onClick={() => setImporting(true)}>{t('docs.import')}</Button>}
      />
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <KnowledgeTabs activeTab="overview" />
        <form onSubmit={search} role="search" className="group relative ml-auto w-full sm:w-[280px]">
          <Search size={15} aria-hidden className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-dim transition-colors group-focus-within:text-accent-text" />
          <input
            value={query}
            onChange={event => setQuery(event.target.value)}
            placeholder={t('overview.searchPlaceholder')}
            aria-label={t('tabs.search')}
            className="motion-fast h-8 w-full rounded-[var(--picus-radius)] border border-line bg-panel pl-9 pr-3 text-[13px] text-fg transition-[border-color,box-shadow] placeholder:text-dim focus:outline-none focus-visible:border-accent focus-visible:ring-2 focus-visible:ring-accent/20"
          />
        </form>
      </div>

      <div className="overview-page">
        <div className="overview-modules" data-count="4">
          {stats.isPending ? (
            [0, 1, 2, 3].map(key => <div key={key} aria-hidden className="overview-module ui-skeleton" />)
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
                detail={
                  !s ? t('common:overview.defaultErrorHint') : docs === 0 ? t('overview.docsEmpty') : t('overview.addedThisWeek', { count: s.added_this_week })
                }
                footer={s?.last_imported_at ? <>{t('list.stats.lastImported')} · <Ago at={s.last_imported_at} timezone={timezone} /></> : null}
                action={t('common:overview.enter')}
              />
              <OverviewCard
                to="/knowledge?tab=search"
                icon={TextSearch}
                label={t('overview.ragChunks')}
                badge={index.isError ? { tone: 'bad', label: t('common:overview.states.error') } : indexBadge}
                value={s ? formatNumber(s.chunks) : '—'}
                unit={s ? t('overview.chunkUnit') : undefined}
                live={(s?.chunks ?? 0) > 0}
                visual={activeSpace && indexState !== 'off' ? (
                  <MetricGauge
                    value={Number((activeSpace.coverage * 100).toFixed(1))}
                    min={0}
                    max={100}
                    unit="%"
                    tone={indexState ? indexTone[indexState] : 'accent'}
                    size={56}
                    strokeWidth={6}
                    formatValue={v => `${Math.round(v)}%`}
                    label={t('tabs.search')}
                  />
                ) : undefined}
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
                detail={
                  repos.data && repoItems.length === 0
                    ? t('repos.empty')
                    : totalSymbols > 0
                      ? t('overview.reposSymbols', { count: totalSymbols })
                      : repoItems.map(repo => repo.name).join(' · ')
                }
                footer={lastSynced ? <>{t('overview.lastSynced')} · <Ago at={lastSynced} timezone={timezone} /></> : null}
                action={t('common:overview.enter')}
              />
              <OverviewCard
                to="/knowledge?tab=documents"
                icon={ShieldAlert}
                label={t('overview.governance')}
                badge={stats.isError ? { tone: 'bad', label: t('common:overview.states.error') } : govBadge}
                value={s ? formatNumber(governanceTotal) : '—'}
                unit={s ? t('overview.issueUnit') : undefined}
                live={governanceTotal > 0}
                detail={s ? t('overview.governanceDetail', { review: needsReviewCount, broken: unresolvedCount }) : t('common:overview.defaultErrorHint')}
                action={t('common:overview.enter')}
              />
            </>
          )}
        </div>
      </div>

      {!stats.isPending && !repos.isPending && !stats.isError && !repos.isError && docs === 0 && repoItems.length === 0 ? (
        <Panel>
          <EmptyState
            title={t('overview.docsEmpty')}
            action={
              <div className="flex flex-wrap items-center justify-center gap-2">
                {canImport && <Button variant="primary" size="sm" onClick={() => setImporting(true)}>{t('docs.import')}</Button>}
                <Link to="/knowledge?tab=repos" className="inline-flex h-8 items-center rounded-[var(--picus-radius)] border border-line px-3 text-xs font-medium text-fg transition-colors hover:bg-panel-2">
                  {t('overview.connectRepo')}
                </Link>
              </div>
            }
          />
        </Panel>
      ) : (
      <>
      <div className="grid grid-cols-1 gap-4 @min-[960px]/knowledge:grid-cols-3">
        <Panel
          className="flex flex-col @min-[960px]/knowledge:col-span-2"
          title={t('overview.trendTitle')}
          actions={
            <div className="flex flex-wrap items-center gap-2">
              <Segmented<ChartMode>
                size="xs"
                label={t('overview.trendModeLabel')}
                value={chartMode}
                onChange={setChartMode}
                options={[
                  { value: 'cumulative', label: t('overview.mode.cumulative') },
                  { value: 'daily', label: t('overview.mode.daily') },
                ]}
              />
              <Segmented<`${WindowDays}`>
                size="xs"
                label={t('overview.trendWindowLabel')}
                value={`${days}`}
                onChange={next => setDays(Number(next) as WindowDays)}
                options={[
                  { value: '14', label: t('overview.days', { count: 14 }) },
                  { value: '30', label: t('overview.days', { count: 30 }) },
                  { value: '90', label: t('overview.days', { count: 90 }) },
                ]}
              />
            </div>
          }
        >
          <div className="my-auto p-3">
            {stats.isPending || (!timeline && recent.isPending) ? (
              <div aria-hidden className="ui-skeleton h-[240px] rounded-[var(--picus-radius)]" />
            ) : !timeline ? (
              <div className="flex min-h-[240px] items-center justify-center">
                <EmptyState title={t('overview.trendUnavailable')} />
              </div>
            ) : (
              <>
                <KnowledgeGrowthChart
                  days={days}
                  mode={chartMode}
                  baseline={timeline.baseline}
                  daily={timeline.daily}
                  showEmbedded={hasEmbeddedSeries}
                  showRepos={hasReposSeries}
                />
                {timeline.source === 'client' && (
                  <p className="mt-1 text-right text-[11px] text-dim">{t('overview.trendClientDerived')}</p>
                )}
              </>
            )}
          </div>
        </Panel>

        <Panel title={t('overview.indexHealth')} className="flex flex-col">
          <div className="flex flex-1 flex-col gap-4 p-3.5">
            <div className="flex flex-1 flex-col justify-center gap-3">
              {index.isPending ? (
                <SkeletonRows rows={2} />
              ) : index.isError ? (
                <BlockError message={index.error.message} onRetry={() => void index.refetch()} className="px-0 py-1" />
              ) : indexState === 'off' || !activeSpace ? (
                <div className="flex flex-col gap-2">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[13px] font-medium text-fg">{t('overview.keywordBaseMode')}</span>
                    <StatusPill tone="neutral">{t('index.state.off')}</StatusPill>
                  </div>
                  <p className="text-xs leading-5 text-muted">{t('overview.keywordBaseHint')}</p>
                  <Link to="/knowledge?tab=search" className="inline-flex w-fit items-center gap-0.5 text-xs font-medium text-accent-fg hover:underline">
                    {t('overview.openSearch')}
                    <ChevronRight size={13} aria-hidden />
                  </Link>
                </div>
              ) : (
                <div className="flex flex-col gap-3">
                  <div className="flex items-center gap-3">
                    <MetricGauge
                      value={Number((activeSpace.coverage * 100).toFixed(1))}
                      min={0}
                      max={100}
                      target={95}
                      unit="%"
                      tone={indexState ? indexTone[indexState] : 'accent'}
                      size={92}
                      strokeWidth={8}
                      label={t('overview.indexHealth')}
                    />
                    <div className="min-w-0 flex-1">
                      <div className="truncate font-mono text-xs font-medium text-fg">{activeSpace.model}</div>
                      <div className="mt-0.5 text-xs tabular-nums text-muted">
                        {formatPercent(activeSpace.coverage)} · {t('overview.indexedTokens', { count: activeSpace.tokens })}
                      </div>
                    </div>
                  </div>
                  <StackBar subject={t('overview.indexHealth')} segments={indexSegments} />
                  <div className="flex flex-wrap gap-x-3 gap-y-1">
                    {indexSegments.filter(seg => seg.value > 0).map(seg => (
                      <LegendItem key={seg.label} segment={seg} />
                    ))}
                  </div>
                </div>
              )}
            </div>

            <div className="flex flex-col gap-2 border-t border-line/60 pt-3">
              <div className="flex items-center justify-between gap-2">
                <span className="text-xs font-medium text-muted">{t('overview.sourceBreakdown')}</span>
                <span className="text-xs tabular-nums text-dim">{formatNumber(docs)}</span>
              </div>
              {sources && docs > 0 ? (
                <>
                  <StackBar subject={t('overview.sourceBreakdown')} segments={sourceSegments} />
                  <div className="flex flex-wrap gap-x-3 gap-y-2 @min-[960px]/knowledge:flex-col @min-[960px]/knowledge:[&>span>span:last-child]:ml-auto">
                    {sourceSegments.map(seg => (
                      <LegendItem key={seg.label} segment={seg} />
                    ))}
                  </div>
                </>
              ) : (
                <p className="text-xs text-dim">{docs === 0 ? t('overview.docsEmpty') : t('overview.sourceUnavailable')}</p>
              )}
            </div>
          </div>
        </Panel>
      </div>

      <div className="grid grid-cols-1 gap-4 @min-[960px]/knowledge:grid-cols-12">
        <Panel
          className="@min-[960px]/knowledge:col-span-7"
          title={t('overview.recent')}
          actions={
            <div className="flex items-center gap-2">
              {docs > 0 && (
                <Segmented<RecentFilter>
                  size="xs"
                  label={t('overview.recentFilterLabel')}
                  value={recentFilter}
                  onChange={setRecentFilter}
                  options={[
                    { value: 'all', label: t('overview.filterAll') },
                    { value: 'review', label: t('list.stats.needsReview') },
                  ]}
                />
              )}
              {docs > 0 && (
                <Link to="/knowledge?tab=documents" className="inline-flex items-center gap-0.5 text-xs font-medium text-muted hover:text-fg">
                  {t('overview.allDocs')}
                  <ChevronRight size={13} aria-hidden />
                </Link>
              )}
            </div>
          }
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
          ) : recentDocs.length === 0 ? (
            <EmptyState title={t('overview.noReviewNeeded')} />
          ) : (
            <ul className="grid grid-cols-[auto_minmax(0,1fr)_auto] gap-x-3 px-2 py-2">
              {recentDocs.map(doc => (
                <li key={doc.id} className={gridRow}>
                  <Link to={`/knowledge/documents/${doc.id}`} className={`${gridRow} motion-fast rounded-[var(--picus-radius)] px-2 py-2 transition-colors hover:bg-panel-2/60`}>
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

        <Panel
          className="flex flex-col @min-[960px]/knowledge:col-span-5"
          title={t('overview.distribution')}
          actions={
            <Segmented<DistTab>
              size="xs"
              label={t('overview.distribution')}
              value={distTab}
              onChange={setDistTab}
              options={[
                { value: 'composition', label: t('overview.distTabs.composition') },
                { value: 'services', label: t('overview.distTabs.services') },
                { value: 'repos', label: t('overview.distTabs.repos') },
              ]}
            />
          }
        >
          {distTab === 'composition' && (
            docs > 0 && s ? (
              <div className="flex flex-1 flex-wrap items-center justify-center gap-x-4 gap-y-4 p-4">
                <Donut
                  subject={t('overview.composition')}
                  segments={typeSegments}
                  size={112}
                  thickness={12}
                  center={
                    <span className="flex flex-col items-center leading-tight">
                      <span className="text-base tabular-nums">{formatNumber(docs)}</span>
                      <span className="text-[10px] font-normal text-dim">{t('overview.docUnit')}</span>
                    </span>
                  }
                />
                <div className="flex min-w-0 flex-[1_1_180px] flex-col gap-1.5">
                  <ul className="-my-1 flex flex-col">
                    {docTypes.filter(type => s.by_type[type] > 0).map(type => (
                      <li key={type}>
                        <Link
                          to={`/knowledge?${new URLSearchParams({ tab: 'documents', type })}`}
                          className="motion-fast flex items-center gap-2.5 rounded-[var(--picus-radius)] px-2 py-1.5 text-[13px] transition-colors hover:bg-panel-2/60"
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
            ) : (
              <div className="flex min-h-[196px] flex-1 items-center justify-center">
                <EmptyState title={t('overview.docsEmpty')} />
              </div>
            )
          )}

          {distTab === 'services' && (
            <div className="my-auto p-2">
              {facets.isPending ? (
                <SkeletonRows rows={4} />
              ) : facets.isError ? (
                <BlockError message={facets.error.message} onRetry={() => void facets.refetch()} className="m-2" />
              ) : (
                <ServiceCoverageChart
                  items={facets.data?.service ?? []}
                  onSelectService={service => void navigate(`/knowledge?${new URLSearchParams({ tab: 'documents', service })}`)}
                />
              )}
            </div>
          )}

          {distTab === 'repos' && (
            repoItems.length === 0 ? (
              <div className="flex min-h-[196px] flex-1 items-center justify-center">
                <EmptyState
                  title={t('repos.empty')}
                  action={
                    <Link to="/knowledge?tab=repos" className="text-xs font-medium text-accent-fg hover:underline">
                      {t('overview.connectRepo')}
                    </Link>
                  }
                />
              </div>
            ) : (
              <div className="flex flex-col gap-3 p-3">
                <ul className="flex max-h-56 flex-col gap-0.5 overflow-y-auto overscroll-contain">
                  {repoItems.map(repo => (
                    <li key={repo.id}>
                      <Link
                        to={`/knowledge/repos/${repo.id}/code`}
                        className="motion-fast flex min-w-0 items-center gap-2.5 rounded-[var(--picus-radius)] px-2 py-1.5 text-[13px] transition-colors hover:bg-panel-2/60"
                      >
                        <FolderGit2 size={14} className="shrink-0 text-dim" aria-hidden />
                        <span className="min-w-0 flex-1 truncate text-fg">{repo.name}</span>
                        {repo.indexed_version && <span className="max-w-[35%] truncate font-mono text-xs text-dim">{repo.indexed_version}</span>}
                        <StatusPill tone={repoTone[repo.status]}>{t(`repos.status.${repo.status}`)}</StatusPill>
                      </Link>
                    </li>
                  ))}
                </ul>
                {languageSegments.length > 0 && (
                  <div className="flex flex-col gap-2 border-t border-line/60 px-2 pt-3">
                    <span className="text-xs font-medium text-muted">{t('overview.languageDist')}</span>
                    <StackBar subject={t('overview.languageDist')} segments={languageSegments} />
                    <div className="flex flex-wrap gap-x-3 gap-y-1">
                      {languageSegments.map(seg => <LegendItem key={seg.label} segment={seg} />)}
                    </div>
                  </div>
                )}
              </div>
            )
          )}
        </Panel>
      </div>

      {(() => {
        const hasRecent = (recent.data?.items.length ?? 0) > 0;
        const hasLangSymbols = repoItems.some(r => isFullRepo(r) && r.graph?.stats.languages && Object.values(r.graph.stats.languages).some(l => l.symbols > 0));
        if (!hasRecent && !hasLangSymbols) return null;
        return (
          <div className="grid grid-cols-1 gap-4 @min-[960px]/knowledge:grid-cols-2">
            {hasRecent && (
              <Panel
                title={t('overview.reuseFlowTitle')}
                className={hasLangSymbols ? '' : '@min-[960px]/knowledge:col-span-2'}
              >
                <div className="p-3">
                  <KnowledgeFlowSankey docs={recent.data!.items} totalDocs={recent.data!.total} />
                </div>
              </Panel>
            )}
            {hasLangSymbols && (
              <Panel
                title={t('overview.languageDist')}
                className={hasRecent ? '' : '@min-[960px]/knowledge:col-span-2'}
              >
                <div className="p-3">
                  <RepoLanguageTreemap repos={repoItems} />
                </div>
              </Panel>
            )}
          </div>
        );
      })()}
      </>
      )}

      {importing && <ImportDialog onClose={() => setImporting(false)} />}
    </Page>
  );
}
