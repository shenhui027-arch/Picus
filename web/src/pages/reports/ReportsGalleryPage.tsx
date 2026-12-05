import { Fragment, useEffect, useMemo, useState } from 'react';
import {
  AlertTriangle,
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
import { Link, useSearchParams } from 'react-router';
import { useTranslation } from 'react-i18next';
import { useIsAdmin, useTimezone } from '../../lib/session';
import {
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
  StatusDot,
  Tabs,
  TabsList,
  TabsTrigger,
  Tooltip,
  toast,
} from '../../ui';
import { Ago } from '../../ui/Time';
import { cx } from '../../ui/cx';
import {
  describeError,
  forgetDeletedPage,
  loadDeletedPages,
  rememberDeletedPage,
  useDeletePage,
  usePagesGallery,
  usePageTemplates,
  usePersonalTemplates,
  useRestorePage,
  type DeletedPageMemo,
} from './api';
import { cardActionsClass, CoverPreview, reportCardClass } from './blocks/Thumbnails';
import { cleanReportConclusion, usePageLabels } from './labels';
import { RestoreDeletedPopover, ShareDialog } from './ShareDialog';
import { ReportLanguageBadge } from './ReportLanguageBadge';
import { TemplateLibrary } from './TemplateLibrary';
import type { PageSummary, PageTab } from './types';

type GalleryTab = PageTab | 'templates';
type TimeWindow = 'all' | '24h' | '7d' | '30d';

const validTabs: GalleryTab[] = [
  'all',
  'investigation',
  'postmortem',
  'inspection',
  'brief',
  'conversation',
  'templates',
];

function computeFromIso(win: TimeWindow): string | undefined {
  if (win === 'all') return undefined;
  const hours = win === '24h' ? 24 : win === '7d' ? 24 * 7 : 24 * 30;
  return new Date(Date.now() - hours * 3600 * 1000).toISOString();
}

function GalleryCard({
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
  const { resolveLabel } = usePageLabels();
  const detailPath = item.path || `/reports/${item.id}`;
  const hasOrigin = Boolean(item.open_path && item.open_path !== detailPath);
  const title = resolveLabel(item.title_key, item.title) || `#${item.id}`;
  const summary = cleanReportConclusion(resolveLabel(item.summary_key, item.summary));
  const visLabel =
    item.visibility === 'platform'
      ? t('share.visibility.platform')
      : t('share.visibility.private');
  const statusLabel = item.status ? t(`table.values.${item.status}`, { defaultValue: '' }) : '';
  const statusTone =
    item.status === 'awaiting_review'
      ? 'warn'
      : item.status === 'confirmed'
        ? 'ok'
        : 'neutral';
  const related = item.related ?? [];

  return (
    <article className={reportCardClass}>
      <CoverPreview
        cover={item.cover}
        title={title}
        titleKey={item.title_key}
        titleTo={detailPath}
        summary={summary}
        summaryKey={item.summary_key}
        object={item.object}
        templateLabel={
          resolveLabel(item.template_title_key, item.template_title) ||
          (item.template_key ? t(`templates.titles.${item.template_key}`, { defaultValue: '' }) : '')
        }
        partial={item.partial}
        kind={item.kind}
      />

      <div className="flex h-10 shrink-0 items-center justify-between gap-2 pl-4 pr-2.5 text-[12px] leading-[16px] text-dim">
        <div className="flex min-w-0 items-center gap-1.5">
          {statusLabel && (
            <>
              <StatusDot tone={statusTone} size="xs" />
              <span className="truncate text-muted">{statusLabel}</span>
              <span aria-hidden>·</span>
            </>
          )}
          {item.current_version > 1 && (
            <>
              <span className="shrink-0 tabular-nums lining-nums">{`v${item.current_version}`}</span>
              <span aria-hidden>·</span>
            </>
          )}
          <span className="shrink-0 whitespace-nowrap">
            <Ago at={item.updated_at} timezone={timezone} />
          </span>
          {related.map(rel => (
            <Fragment key={`${rel.kind}-${rel.page_id}`}>
              <span aria-hidden>·</span>
              <Link
                to={`/reports/${rel.page_id}`}
                className="truncate font-medium text-accent-fg hover:underline"
              >
                {t(rel.kind === 'investigation' ? 'doc.cover.relatedInvestigation' : 'doc.cover.relatedPostmortem')}
              </Link>
            </Fragment>
          ))}
          <span aria-hidden>·</span>
          <Tooltip content={visLabel}>
            <span className="inline-flex shrink-0 items-center" aria-label={visLabel}>
              {item.visibility === 'platform' ? <Globe size={12} aria-hidden /> : <Lock size={12} aria-hidden />}
            </span>
          </Tooltip>
          <ReportLanguageBadge language={item.language} />
        </div>

        <div className={cardActionsClass}>
          {hasOrigin && (
            <Tooltip content={t('gallery.openOrigin')}>
              <Link
                to={item.open_path}
                aria-label={t('gallery.openOrigin')}
                className="inline-flex size-8 items-center justify-center rounded-[6px] text-muted transition-colors hover:bg-panel-2 hover:text-fg sm:size-7"
              >
                <ExternalLink size={14} aria-hidden />
              </Link>
            </Tooltip>
          )}
          <IconButton label={t('gallery.share')} size="md" className="sm:size-7" onClick={() => onShare(item)}>
            <Share2 size={14} aria-hidden />
          </IconButton>
          {item.can_delete && (
            <IconButton label={t('gallery.delete')} size="md" className="sm:size-7" tone="danger" onClick={() => onDelete(item)}>
              <Trash2 size={14} aria-hidden />
            </IconButton>
          )}
        </div>
      </div>
    </article>
  );
}

function GallerySkeleton({ label }: { label: string }) {
  return (
    <div role="status" aria-label={label} className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,310px),1fr))] gap-4">
      {Array.from({ length: 8 }).map((_, idx) => (
        <div
          key={idx}
          aria-hidden
          className="overflow-hidden rounded-[12px] border border-line bg-panel"
        >
          <div className="flex h-[200px] flex-col gap-2.5 p-4">
            <div className="ui-skeleton h-3 w-24 rounded" />
            <div className="ui-skeleton h-4 w-4/5 rounded" />
            <div className="ui-skeleton h-4 w-3/5 rounded" />
            <div className="ui-skeleton mt-auto h-12 rounded" />
          </div>
          <div className="flex h-10 items-center px-4">
            <div className="ui-skeleton h-3 w-28 rounded" />
          </div>
        </div>
      ))}
    </div>
  );
}

export function ReportsGalleryPage() {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const timezone = useTimezone();
  const isAdmin = useIsAdmin();
  const [searchParams, setSearchParams] = useSearchParams();

  const rawTab = searchParams.get('tab') as GalleryTab | null;
  const activeTab: GalleryTab = rawTab && validTabs.includes(rawTab) ? rawTab : 'all';
  const urlQuery = searchParams.get('q') ?? '';
  const mineOnly = searchParams.get('mine') === 'true';
  const rawWindow = searchParams.get('window') as TimeWindow | null;
  const timeWindow: TimeWindow =
    rawWindow === '24h' || rawWindow === '7d' || rawWindow === '30d' ? rawWindow : 'all';
  const pageNum = Math.max(1, Number.parseInt(searchParams.get('page') ?? '1', 10) || 1);

  const [draftQuery, setDraftQuery] = useState(urlQuery);
  const [shareTarget, setShareTarget] = useState<PageSummary | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<PageSummary | null>(null);
  const [recentDeleted, setRecentDeleted] = useState<DeletedPageMemo[]>(() => loadDeletedPages());
  const [justDeleted, setJustDeleted] = useState<DeletedPageMemo | null>(null);

  useEffect(() => {
    setDraftQuery(urlQuery);
  }, [urlQuery]);

  useEffect(() => {
    if (draftQuery === urlQuery) return;
    const timer = window.setTimeout(() => {
      setSearchParams(
        prev => {
          const next = new URLSearchParams(prev);
          const trimmed = draftQuery.trim();
          if (trimmed) next.set('q', trimmed);
          else next.delete('q');
          next.delete('page');
          return next;
        },
        { replace: true },
      );
    }, 250);
    return () => window.clearTimeout(timer);
  }, [draftQuery, urlQuery, setSearchParams]);

  const fromIso = useMemo(() => computeFromIso(timeWindow), [timeWindow]);

  const galleryTab: PageTab = activeTab === 'templates' ? 'all' : activeTab;
  const gallery = usePagesGallery({
    tab: galleryTab,
    q: urlQuery || undefined,
    mine: mineOnly || undefined,
    from: fromIso,
    page: activeTab === 'templates' ? 1 : pageNum,
  });

  const templates = usePageTemplates();
  const personalTemplates = usePersonalTemplates();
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

  const counts = gallery.data?.counts;
  const visiblePresetCount = (templates.data?.items ?? []).filter(tpl => !tpl.hidden).length;
  const templateCount =
    templates.data || personalTemplates.data
      ? visiblePresetCount + (personalTemplates.data?.items.length ?? 0)
      : undefined;
  const hasFilters = Boolean(urlQuery || mineOnly || timeWindow !== 'all');

  const resetAllFilters = () => {
    setDraftQuery('');
    updateParam(next => {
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

  const items = gallery.data?.items ?? [];

  return (
    <PinnedPage
      scrollKey={`${activeTab}-${pageNum}`}
      header={
        <>
          <PageHeader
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
                  disabled={gallery.isFetching}
                  onClick={() => {
                    void gallery.refetch();
                    void templates.refetch();
                    void personalTemplates.refetch();
                  }}
                >
                  <RefreshCw
                    size={13}
                    aria-hidden
                    className={gallery.isFetching ? 'animate-spin motion-reduce:animate-none' : undefined}
                  />
                  {t('gallery.refresh')}
                </Button>
              </>
            }
          />
          <Tabs value={activeTab} onValueChange={handleTabChange}>
            <TabsList className="w-full">
              {tabItems.map(tab => (
                <Fragment key={tab.value}>
                  {tab.value === 'templates' && (
                    <span aria-hidden className="mx-1 my-auto h-4 w-px shrink-0 bg-line md:ml-auto" />
                  )}
                  <TabsTrigger value={tab.value} className="shrink-0 gap-1.5">
                    {tab.value === 'templates' && <Layers size={13} aria-hidden />}
                    <span>{tab.label}</span>
                    {typeof tab.count === 'number' && (
                      <span className="rounded-full bg-panel-2 px-1.5 py-px text-[11px] tabular-nums lining-nums text-muted">
                        {tab.count}
                      </span>
                    )}
                  </TabsTrigger>
                </Fragment>
              ))}
            </TabsList>
          </Tabs>
        </>
      }
    >
      {activeTab === 'templates' ? (
        <TemplateLibrary />
      ) : (
        <div className="space-y-4">
          <div className="flex flex-wrap items-center justify-between gap-2.5">
            <div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">
              <SearchBox
                value={draftQuery}
                onChange={setDraftQuery}
                label={t('gallery.searchLabel')}
                placeholder={t('gallery.searchPlaceholder')}
                className="w-full sm:w-64"
              />

              <div className="flex w-full items-center gap-2 sm:w-auto">
                <div className="min-w-0 flex-1 sm:w-36 sm:flex-none">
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
                    <SelectTrigger className="h-8 text-xs" aria-label={t('gallery.timeWindowLabel')}>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="all">{t('gallery.window.all')}</SelectItem>
                      <SelectItem value="24h">{t('gallery.window.24h')}</SelectItem>
                      <SelectItem value="7d">{t('gallery.window.7d')}</SelectItem>
                      <SelectItem value="30d">{t('gallery.window.30d')}</SelectItem>
                    </SelectContent>
                  </Select>
                </div>

                <Segmented
                  className="shrink-0"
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
              </div>

              {hasFilters && (
                <Button size="sm" variant="ghost" onClick={resetAllFilters}>
                  {t('gallery.resetFilters')}
                </Button>
              )}
            </div>

            {typeof gallery.data?.total === 'number' && (
              <span className="font-mono text-xs tabular-nums text-dim">
                {t('gallery.totalCount', { count: gallery.data.total })}
              </span>
            )}
          </div>

          {justDeleted && (
            <div
              role="status"
              className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-line bg-panel px-3.5 py-2 text-xs"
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

          {gallery.isPending ? (
            <GallerySkeleton label={t('common:loading')} />
          ) : gallery.isError ? (
            <div className="rounded-[12px] border border-line bg-panel">
              <EmptyState
                tone="bad"
                icon={<AlertTriangle size={20} />}
                title={t('gallery.loadFailed')}
                action={
                  <Button size="sm" variant="primary" onClick={() => void gallery.refetch()}>
                    {t('gallery.retry')}
                  </Button>
                }
              >
                {describeError(gallery.error, t('gallery.loadFailedHint'))}
              </EmptyState>
            </div>
          ) : items.length === 0 ? (
            <div className="rounded-[12px] border border-line bg-panel">
              <EmptyState
                icon={<FileText size={20} />}
                title={
                  hasFilters
                    ? t('gallery.emptyFilteredTitle')
                    : activeTab === 'brief'
                      ? t('gallery.briefEmptyTitle')
                      : t('gallery.emptyTitle')
                }
                action={
                  <div className="flex flex-wrap items-center justify-center gap-2">
                    {hasFilters && (
                      <Button size="sm" variant="primary" onClick={resetAllFilters}>
                        {t('gallery.resetFilters')}
                      </Button>
                    )}
                    {!hasFilters && activeTab === 'brief' && (
                      <Link to="/workflows" className={buttonClass({ variant: 'primary', size: 'sm' })}>
                        {t('gallery.openWorkflows')}
                      </Link>
                    )}
                    <Button size="sm" onClick={() => handleTabChange('templates')}>
                      <Layers size={13} aria-hidden />
                      {t('gallery.browseTemplates')}
                    </Button>
                  </div>
                }
              >
                {hasFilters
                  ? t('gallery.emptyFilteredHint')
                  : activeTab === 'brief'
                    ? t('gallery.briefEmptyHint')
                    : t('gallery.emptyHint')}
              </EmptyState>
            </div>
          ) : (
            <>
              <div className={cx('grid grid-cols-[repeat(auto-fill,minmax(min(100%,310px),1fr))] gap-4 motion-fast transition-opacity', gallery.isPlaceholderData && 'opacity-60')}>
                {items.map(item => (
                  <GalleryCard
                    key={item.id}
                    item={item}
                    timezone={timezone}
                    onShare={setShareTarget}
                    onDelete={setDeleteTarget}
                  />
                ))}
              </div>

              {gallery.data && gallery.data.total > gallery.data.page_size && (
                <div className="pt-2">
                  <Pagination
                    page={gallery.data.page}
                    pageSize={gallery.data.page_size}
                    total={gallery.data.total}
                    onPage={nextPage => {
                      updateParam(next => {
                        if (nextPage <= 1) next.delete('page');
                        else next.set('page', String(nextPage));
                      });
                    }}
                  />
                </div>
              )}
            </>
          )}
        </div>
      )}

      {shareTarget && (
        <ShareDialog
          page={shareTarget}
          open={Boolean(shareTarget)}
          onOpenChange={open => {
            if (!open) setShareTarget(null);
          }}
        />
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
