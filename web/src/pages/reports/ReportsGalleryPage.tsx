import { memo, Suspense, useCallback, useEffect, useState } from 'react';
import {
  AlertTriangle,
  BookOpen,
  CircleCheck,
  CircleMinus,
  CircleX,
  Clock3,
  ExternalLink,
  FileText,
  Globe,
  Layers,
  Lock,
  RefreshCw,
  RotateCcw,
  Share2,
  Trash2,
} from 'lucide-react';
import { Link, useLocation } from 'react-router';
import { useTranslation } from 'react-i18next';
import { ErrorBoundary, lazyRetry } from '../../app/ErrorBoundary';
import { useIsAdmin, useTimezone } from '../../lib/session';
import {
  Badge,
  Button,
  buttonClass,
  ConfirmDialog,
  EmptyState,
  IconButton,
  PageHeader,
  Pagination,
  PinnedPage,
  SearchBox,
  Segmented,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  SkeletonRows,
  StaleStrip,
  Tabs,
  TabsList,
  TabsTrigger,
  Tooltip,
  toast,
} from '../../ui';
import { Ago } from '../../ui/Time';
import {
  describeError,
  forgetDeletedPage,
  loadDeletedPages,
  rememberDeletedPage,
  useDeletePage,
  useRestorePage,
  type DeletedPageMemo,
} from './api';
import { cleanCoverSummary, CoverMiniVisual, pickCoverBlocks } from './blocks/Thumbnails';
import { cleanReportConclusion, usePageLabels } from './labels';
import { validTabs, type GalleryTab, type useGalleryQuery } from './galleryQuery';
import { ReportDialog, ShareDialog } from './ReportDialog';
import { RestoreDeletedPopover } from './RestoreDeletedPopover';
import { ReportLanguageBadge } from './ReportLanguageBadge';
import type { PageSummary } from './types';
import './gallery.css';

const TemplateLibrary = lazyRetry(async () => ({ default: (await import('./TemplateLibrary')).TemplateLibrary }));

const reviewStates = {
  inconclusive: { icon: CircleMinus, tone: 'neutral' },
  awaiting_review: { icon: Clock3, tone: 'warn' },
  confirmed: { icon: CircleCheck, tone: 'ok' },
  rejected: { icon: CircleX, tone: 'bad' },
} as const;

function GalleryStatus({ status }: { status: string }) {
  const { t } = useTranslation('reports');
  if (!status) return null;
  const label = status === 'inconclusive'
    ? t('gallery.inconclusive')
    : t(`table.values.${status}`, { defaultValue: '' });
  if (!label) return null;
  const state = Object.hasOwn(reviewStates, status) ? reviewStates[status as keyof typeof reviewStates] : undefined;
  const Icon = state?.icon;
  return (
    <Badge tone={state?.tone}>
      {Icon && <Icon size={13} aria-hidden />}
      {label}
    </Badge>
  );
}

const GalleryReport = memo(function GalleryReport({
  item,
  timezone,
  onShare,
  onDelete,
}: {
  item: PageSummary;
  timezone: string | undefined;
  onShare: (item: PageSummary) => void;
  onDelete: (item: PageSummary) => void;
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels(timezone);
  const { search } = useLocation();
  const reportState = { gallerySearch: search };
  const detailPath = item.path || `/reports/${item.id}`;
  const hasOrigin = Boolean(item.open_path && item.open_path !== detailPath);
  const title = resolveLabel(item.title_key, item.title) || `#${item.id}`;
  const { conclusion, primaryVisual } = pickCoverBlocks(undefined, item.cover);
  const summary = cleanReportConclusion(conclusion || cleanCoverSummary(resolveLabel(item.summary_key, item.summary)));
  const visualTitle = primaryVisual && resolveLabel(primaryVisual.title_key, primaryVisual.title, primaryVisual.title_params);
  const kind = t(`kinds.${item.kind}`, { defaultValue: '' });
  const template = resolveLabel(item.template_title_key, item.template_title) ||
    (item.template_key ? t(`templates.titles.${item.template_key}`, { defaultValue: '' }) : '');
  const context = [kind, item.object?.trim(), template]
    .filter((value, index, parts) => value && value !== title.trim() && parts.indexOf(value) === index)
    .join(' · ');
  const visLabel =
    item.visibility === 'platform'
      ? t('share.visibility.platform')
      : t('share.visibility.private');
  return (
    <li className="gallery-report">
      <div className="gallery-copy">
        <h2>
          <Link to={detailPath} state={reportState} title={title}>{title}</Link>
        </h2>
        {summary && summary !== title.trim() && <p>{summary}</p>}
        <div className="gallery-context">
          {title !== `#${item.id}` && <span className="tabular-nums">#{item.id}</span>}
          {context && <span className="truncate" title={context}>{context}</span>}
          {item.current_version > 1 && <span className="tabular-nums">v{item.current_version}</span>}
          <Tooltip content={visLabel}>
            <span tabIndex={0} role="img" aria-label={visLabel} className="inline-flex items-center rounded-sm">
              {item.visibility === 'platform' ? <Globe size={13} aria-hidden /> : <Lock size={13} aria-hidden />}
            </span>
          </Tooltip>
          <ReportLanguageBadge language={item.language} />
          {(item.related ?? []).map(rel => (
            <Link
              key={`${rel.kind}-${rel.page_id}`}
              to={`/reports/${rel.page_id}`} state={reportState}
              className="font-medium text-accent-fg hover:underline"
            >
              {t(rel.kind === 'investigation' ? 'doc.cover.relatedInvestigation' : 'doc.cover.relatedPostmortem')}
            </Link>
          ))}
        </div>
      </div>

      {primaryVisual && (
        <figure className="gallery-preview" aria-label={visualTitle || undefined}>
          {visualTitle && visualTitle !== title && <figcaption title={visualTitle}>{visualTitle}</figcaption>}
          <CoverMiniVisual block={primaryVisual} />
        </figure>
      )}

      <div className="gallery-meta">
        <div className="gallery-state">
          <GalleryStatus status={item.status} />
          {item.partial && (
            <Tooltip content={t('detail.partialNotice')}>
              <Badge tone="warn" tabIndex={0}>{t('gallery.partialBadge')}</Badge>
            </Tooltip>
          )}
        </div>
        <span className="gallery-age">
          <span className="sr-only">{t('gallery.columns.updated')} </span>
          <Ago at={item.updated_at} timezone={timezone} />
        </span>
      </div>

      <div className="gallery-actions">
        <Tooltip content={t('detail.readVersion', { version: item.current_version })}>
          <Link
            to={`/reports/${item.id}/v/${item.current_version}?read=1`}
            state={reportState}
            aria-label={t('detail.readVersion', { version: item.current_version })}
            className="ui-dismiss"
          >
            <BookOpen size={15} aria-hidden />
          </Link>
        </Tooltip>
        {hasOrigin && (
          <Tooltip content={t('gallery.openOrigin')}>
            <Link
              to={item.open_path}
              aria-label={t('gallery.openOrigin')}
              className="ui-dismiss"
            >
              <ExternalLink size={15} aria-hidden />
            </Link>
          </Tooltip>
        )}
        <IconButton label={t('gallery.share')} onClick={() => onShare(item)}>
          <Share2 size={15} aria-hidden />
        </IconButton>
        {item.can_delete && (
          <IconButton label={t('gallery.delete')} tone="danger" onClick={() => onDelete(item)}>
            <Trash2 size={15} aria-hidden />
          </IconButton>
        )}
      </div>
    </li>
  );
});

function GallerySkeleton({ label }: { label: string }) {
  return (
    <div role="status" aria-label={label} className="divide-y divide-line rounded-[var(--radius-panel)] border border-line bg-panel">
      {Array.from({ length: 5 }, (_, idx) => (
        <div key={idx} aria-hidden className="flex items-center justify-between gap-5 px-[var(--panel-gutter)] py-5">
          <div className="flex min-w-0 flex-1 flex-col gap-3">
            <span className="ui-skeleton h-4 w-3/5 max-w-96 rounded" />
            <span className="ui-skeleton h-3.5 w-5/6 max-w-xl rounded" />
            <span className="ui-skeleton h-3 w-1/3 max-w-40 rounded" />
          </div>
          <span className="ui-skeleton h-5 w-16 rounded" />
        </div>
      ))}
    </div>
  );
}

function GallerySearchInput({
  urlQuery,
  resetTick,
  onCommit,
  label,
  placeholder,
}: {
  urlQuery: string;
  resetTick: number;
  onCommit: (trimmed: string) => void;
  label: string;
  placeholder: string;
}) {
  const [draft, setDraft] = useState(urlQuery);
  useEffect(() => {
    setDraft(current => (current.trim() === urlQuery ? current : urlQuery));
  }, [urlQuery, resetTick]);
  useEffect(() => {
    if (draft.trim() === urlQuery) return;
    const timer = window.setTimeout(() => onCommit(draft.trim()), 250);
    return () => window.clearTimeout(timer);
  }, [draft, urlQuery, onCommit]);
  return (
    <SearchBox
      value={draft}
      onChange={setDraft}
      label={label}
      placeholder={placeholder}
      className="gallery-search"
    />
  );
}

export function ReportsGalleryPage({
  activeTab, urlQuery, mineOnly, timeWindow, pageNum, setSearchParams, gallery, templates, personalTemplates,
}: ReturnType<typeof useGalleryQuery>) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const timezone = useTimezone();
  const isAdmin = useIsAdmin();
  const [searchResetTick, setSearchResetTick] = useState(0);
  const [shareTarget, setShareTarget] = useState<PageSummary | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<PageSummary | null>(null);
  const [recentDeleted, setRecentDeleted] = useState<DeletedPageMemo[]>(() => loadDeletedPages());
  const [justDeleted, setJustDeleted] = useState<DeletedPageMemo | null>(null);

  const commitQuery = useCallback((trimmed: string) => {
    setSearchParams(
      prev => {
        const next = new URLSearchParams(prev);
        if (trimmed) next.set('q', trimmed);
        else next.delete('q');
        next.delete('page');
        return next;
      },
      { replace: true },
    );
  }, [setSearchParams]);
  const handleShareClick = useCallback((item: PageSummary) => setShareTarget(item), []);
  const handleDeleteClick = useCallback((item: PageSummary) => setDeleteTarget(item), []);

  const deletePage = useDeletePage();
  const restorePage = useRestorePage();

  const updateParam = (mutateFn: (next: URLSearchParams) => void) => {
    setSearchParams(
      prev => {
        const next = new URLSearchParams(prev);
        mutateFn(next);
        return next;
      },
      { replace: true },
    );
  };

  const handleTabChange = (val: string) => {
    const nextTab = (validTabs.includes(val as GalleryTab) ? val : 'all') as GalleryTab;
    updateParam(next => {
      if (nextTab === 'all') next.delete('tab');
      else next.set('tab', nextTab);
      next.delete('page');
    });
  };

  const handleShareOpen = (open: boolean) => {
    if (!open) setShareTarget(null);
  };

  const handleConfirmDelete = () => {
    if (!deleteTarget) return;
    const target = deleteTarget;
    const targetTitle = resolveLabel(target.title_key, target.title) || `#${target.id}`;
    deletePage.mutate(target.id, {
      onSuccess: () => {
        const memo: DeletedPageMemo = {
          id: target.id,
          title: targetTitle,
          deletedAt: new Date().toISOString(),
        };
        setRecentDeleted(rememberDeletedPage(memo));
        setJustDeleted(memo);
        setDeleteTarget(null);
        toast({ title: t('gallery.deletedToast', { title: targetTitle }), tone: 'ok' });
      },
      onError: err => {
        toast({ title: describeError(err, t('gallery.deleteFailed')), tone: 'bad' });
      },
    });
  };

  const handleUndoRestore = (id: number) => {
    restorePage.mutate(id, {
      onSuccess: () => {
        setRecentDeleted(forgetDeletedPage(id));
        if (justDeleted?.id === id) setJustDeleted(null);
        toast({ title: t('restore.success', { id }), tone: 'ok' });
      },
      onError: err => {
        toast({ title: describeError(err, t('restore.failed')), tone: 'bad' });
      },
    });
  };

  const result = gallery.data;
  const counts = result?.counts;
  const visiblePresetCount = (templates.data?.items ?? []).filter(tpl => !tpl.hidden).length;
  const templateCount =
    templates.data && personalTemplates.data
      ? visiblePresetCount + (personalTemplates.data.items?.length ?? 0)
      : undefined;
  const hasFilters = Boolean(urlQuery || mineOnly || timeWindow !== 'all');

  const resetFilters = (includeTab = false) => {
    setSearchResetTick(n => n + 1);
    updateParam(next => {
      if (includeTab) next.delete('tab');
      next.delete('q');
      next.delete('mine');
      next.delete('window');
      next.delete('page');
    });
  };

  const tabItems: { value: GalleryTab; label: string; count?: number }[] = [
    { value: 'all', label: t('tabs.all'), count: counts?.all },
    { value: 'investigation', label: t('tabs.investigation'), count: counts?.investigation },
    { value: 'postmortem', label: t('tabs.postmortem'), count: counts?.postmortem },
    { value: 'inspection', label: t('tabs.inspection'), count: counts?.inspection },
    { value: 'brief', label: t('tabs.brief'), count: counts?.brief },
    { value: 'conversation', label: t('tabs.conversation'), count: counts?.conversation },
    { value: 'templates', label: t('tabs.templates'), count: templateCount },
  ];

  const items = result?.items ?? [];
  const filteredEmpty = hasFilters || pageNum > 1 || (activeTab !== 'all' && activeTab !== 'brief');
  const refreshing = activeTab === 'templates' ? templates.isFetching || personalTemplates.isFetching : gallery.isFetching;

  return (
    <PinnedPage
      scrollKey={`${activeTab}-${pageNum}-${timeWindow}-${mineOnly}-${urlQuery}`}
      header={
        <>
          <PageHeader
            className="gallery-heading"
            title={t('gallery.title')}
            actions={
              <>
                <RestoreDeletedPopover
                  recentDeleted={recentDeleted}
                  onRestored={id => {
                    setRecentDeleted(forgetDeletedPage(id));
                    if (justDeleted?.id === id) setJustDeleted(null);
                  }}
                />
                <Button
                  variant="secondary"
                  aria-label={t('gallery.refresh')}
                  disabled={refreshing}
                  onClick={() => {
                    void gallery.refetch();
                    void templates.refetch();
                    void personalTemplates.refetch();
                  }}
                >
                  <RefreshCw
                    size={15}
                    aria-hidden
                    className={refreshing ? 'animate-spin motion-reduce:animate-none' : undefined}
                  />
                  <span className="max-sm:hidden">{t('gallery.refresh')}</span>
                </Button>
              </>
            }
          />
          <div className="gallery-navigation">
            <Tabs className="gallery-tabs" value={activeTab} onValueChange={handleTabChange}>
              <TabsList aria-label={t('gallery.title')}>
                {tabItems.map(tab => (
                  <TabsTrigger key={tab.value} value={tab.value} className={tab.value === 'templates' ? 'ml-auto' : undefined}>
                    {tab.value === 'templates' && <Layers size={15} aria-hidden />}
                    {tab.label}
                    {typeof tab.count === 'number' && <span className="gallery-count">{tab.count}</span>}
                  </TabsTrigger>
                ))}
              </TabsList>
            </Tabs>
            <Select value={activeTab} onValueChange={handleTabChange}>
              <SelectTrigger aria-label={t('gallery.title')}><SelectValue /></SelectTrigger>
              <SelectContent>
                {tabItems.map(tab => (
                  <SelectItem key={tab.value} value={tab.value}>
                    {tab.label}{typeof tab.count === 'number' && <span className="ml-2 tabular-nums text-dim">{tab.count}</span>}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
        </>
      }
    >
      {activeTab === 'templates' ? (
        <ErrorBoundary>
          <Suspense fallback={<SkeletonRows rows={4} label={t('common:loading')} />}>
            <TemplateLibrary />
          </Suspense>
        </ErrorBoundary>
      ) : (
        <div className="reports-browser">
          <div className="gallery-filters">
            <GallerySearchInput
              urlQuery={urlQuery}
              resetTick={searchResetTick}
              onCommit={commitQuery}
              label={t('gallery.searchLabel')}
              placeholder={t('gallery.searchPlaceholder')}
            />
            <Select
              value={timeWindow}
              onValueChange={val => {
                updateParam(next => {
                  if (val === 'all') next.delete('window');
                  else next.set('window', val);
                  next.delete('page');
                });
              }}
            >
              <SelectTrigger className="gallery-window" aria-label={t('gallery.timeWindowLabel')}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">{t('gallery.window.all')}</SelectItem>
                <SelectItem value="24h">{t('gallery.window.24h')}</SelectItem>
                <SelectItem value="7d">{t('gallery.window.7d')}</SelectItem>
                <SelectItem value="30d">{t('gallery.window.30d')}</SelectItem>
              </SelectContent>
            </Select>
            <Segmented
              label={t('gallery.scopeLabel')}
              value={mineOnly ? 'mine' : 'everyone'}
              onChange={val => {
                updateParam(next => {
                  if (val === 'mine') next.set('mine', 'true');
                  else next.delete('mine');
                  next.delete('page');
                });
              }}
              options={[
                { value: 'everyone', label: t('gallery.scope.all') },
                { value: 'mine', label: t('gallery.scope.mine') },
              ]}
            />
            {hasFilters && (
              <Button size="sm" variant="ghost" onClick={() => resetFilters()}>
                {t('gallery.resetFilters')}
              </Button>
            )}
            {result && (
              <span role="status" className="ml-auto whitespace-nowrap text-[13px] tabular-nums text-muted">
                {t('gallery.totalCount', { count: result.total })}
              </span>
            )}
          </div>

          {justDeleted && (
            <div
              role="status"
              className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-panel-2 px-3.5 py-2 text-[13px] [overflow-wrap:anywhere]"
            >
              <span className="text-muted">
                {t('gallery.softDeleteNotice', { title: justDeleted.title })}
              </span>
              <div className="flex items-center gap-2">
                {isAdmin && (
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={restorePage.isPending}
                    onClick={() => handleUndoRestore(justDeleted.id)}
                  >
                    <RotateCcw size={12} aria-hidden />
                    {t('restore.undo')}
                  </Button>
                )}
                <Button size="sm" variant="ghost" onClick={() => setJustDeleted(null)}>
                  {t('gallery.dismiss')}
                </Button>
              </div>
            </div>
          )}

          {gallery.isError && result && (
            <StaleStrip message={t('gallery.stale')} onRetry={() => void gallery.refetch()} />
          )}
          {gallery.isPending && !result ? (
            <GallerySkeleton label={t('common:loading')} />
          ) : gallery.isError && !result ? (
            <EmptyState
              tone="bad"
              icon={<AlertTriangle size={24} />}
              title={t('gallery.loadFailed')}
              action={
                <Button variant="primary" onClick={() => void gallery.refetch()}>
                  {t('gallery.retry')}
                </Button>
              }
            >
              {describeError(gallery.error, t('gallery.loadFailedHint'))}
            </EmptyState>
          ) : items.length === 0 ? (
            <EmptyState
              icon={<FileText size={24} />}
              title={filteredEmpty ? t('gallery.emptyFilteredTitle') :
                activeTab === 'brief' ? t('gallery.briefEmptyTitle') : t('gallery.emptyTitle')}
              action={
                <>
                  {filteredEmpty && (
                    <Button variant="primary" onClick={() => resetFilters(true)}>
                      {t('gallery.resetFilters')}
                    </Button>
                  )}
                  {!filteredEmpty && activeTab === 'brief' && (
                    <Link to="/workflows" className={buttonClass({ variant: 'primary' })}>
                      {t('gallery.openWorkflows')}
                    </Link>
                  )}
                  <Button onClick={() => handleTabChange('templates')}>
                    <Layers size={15} aria-hidden />
                    {t('gallery.browseTemplates')}
                  </Button>
                </>
              }
            >
              {filteredEmpty ? t('gallery.emptyFilteredHint') :
                activeTab === 'brief' ? t('gallery.briefEmptyHint') : t('gallery.emptyHint')}
            </EmptyState>
          ) : (
            <div className={`gallery-reports transition-opacity ${gallery.isPlaceholderData ? 'pointer-events-none opacity-60' : ''}`}>
              <div className="gallery-columns" aria-hidden>
                <span>{t('gallery.columns.report')}</span>
                <span>{t('gallery.columns.preview')}</span>
                <span>{t('gallery.columns.status')}</span>
                <span>{t('gallery.columns.updated')}</span>
              </div>
              <ul aria-label={t('gallery.title')}>
                {items.map(item => (
                  <GalleryReport
                    key={item.id}
                    item={item}
                    timezone={timezone}
                    onShare={handleShareClick}
                    onDelete={handleDeleteClick}
                  />
                ))}
              </ul>
            </div>
          )}

          {result && result.total > result.page_size && (
            <Pagination
              page={result.page}
              pageSize={result.page_size}
              total={result.total}
              onPage={nextPage => {
                updateParam(next => {
                  if (nextPage <= 1) next.delete('page');
                  else next.set('page', String(nextPage));
                });
              }}
            />
          )}
        </div>
      )}

      {shareTarget && (
        <ReportDialog onOpenChange={handleShareOpen}>
          <ShareDialog
            page={items.find(item => item.id === shareTarget.id) ?? shareTarget}
            open
            onOpenChange={handleShareOpen}
          />
        </ReportDialog>
      )}

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={open => {
          if (!open) setDeleteTarget(null);
        }}
        title={t('gallery.confirmDeleteTitle')}
        confirm={t('gallery.delete')}
        tone="danger"
        pending={deletePage.isPending}
        onConfirm={handleConfirmDelete}
      >
        {t('gallery.confirmDeleteHint', {
          title: deleteTarget ? resolveLabel(deleteTarget.title_key, deleteTarget.title) || `#${deleteTarget.id}` : '',
        })}
      </ConfirmDialog>
    </PinnedPage>
  );
}
