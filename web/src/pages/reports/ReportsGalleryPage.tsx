import { useEffect, useMemo, useState } from 'react';
import {
  ExternalLink,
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
import { useMe } from '../../lib/session';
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
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Tabs,
  TabsList,
  TabsTrigger,
  ToggleChips,
  Tooltip,
  toast,
} from '../../ui';
import { Ago } from '../../ui/Time';
import { cx } from '../../ui/cx';
import { useTimezone } from '../incidents/time';
import { SearchBox } from '../mcp/parts';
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
import { CoverPreview } from './blocks/Thumbnails';
import { cleanReportConclusion, usePageLabels } from './labels';
import { RestoreDeletedPopover, ShareDialog } from './ShareDialog';
import { TemplateLibrary } from './TemplateLibrary';
import type { PageSummary, PageTab } from './types';

type GalleryTab = PageTab | 'templates';
type TimeWindow = 'all' | '24h' | '7d' | '30d';

const validTabs: GalleryTab[] = [
  'all',
  'investigation',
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
  const openPath = item.kind === 'investigation' && item.open_path ? item.open_path : detailPath;
  const hasOrigin = Boolean(item.open_path && item.open_path !== openPath);
  const title = resolveLabel(item.title_key, item.title) || `#${item.id}`;
  const summary = cleanReportConclusion(resolveLabel(item.summary_key, item.summary));
  const visLabel =
    item.visibility === 'platform'
      ? t('share.visibility.platform')
      : t('share.visibility.private');
  const deleteLabel = item.can_delete
    ? t('gallery.delete')
    : item.kind === 'investigation' || item.kind === 'inspection'
      ? t('gallery.deleteManagedBySource')
      : t('gallery.deleteForbidden');

  return (
    <article
      className={cx(
        'group flex flex-col overflow-hidden rounded-[12px] border border-line bg-panel',
        'transition-[border-color,box-shadow] motion-fast hover:border-line-strong hover:shadow-[0_10px_28px_-14px_rgba(0,0,0,0.7)] motion-reduce:transition-none',
      )}
    >
      <Link
        to={detailPath}
        className="block focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/60"
      >
        <CoverPreview
          cover={item.cover}
          title={title}
          titleKey={item.title_key}
          summary={summary}
          summaryKey={item.summary_key}
          object={item.object}
          path={item.path}
          templateLabel={
            resolveLabel(item.template_title_key, item.template_title) ||
            (item.template_key ? t(`templates.titles.${item.template_key}`, { defaultValue: '' }) : '')
          }
          partial={item.partial}
          status={item.status}
          kind={item.kind}
        />
      </Link>

      <div className="flex flex-1 flex-col justify-between gap-3 p-3.5">
        <div className="min-w-0">
          <div className="flex items-start justify-between gap-2">
            <Link
              to={detailPath}
              title={title}
              className="line-clamp-1 min-w-0 flex-1 text-[14px] font-semibold leading-5 text-fg transition-colors hover:text-accent-fg motion-reduce:transition-none"
            >
              {title}
            </Link>
            <Tooltip content={visLabel}>
              <span className="mt-0.5 shrink-0 text-dim" aria-label={visLabel}>
                {item.visibility === 'platform' ? (
                  <Globe size={13} aria-hidden />
                ) : (
                  <Lock size={13} aria-hidden />
                )}
              </span>
            </Tooltip>
          </div>

          <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-[11.5px] text-dim">
            <Badge tone="neutral">{t(`kinds.${item.kind}`, { defaultValue: item.kind })}</Badge>
            <span className="rounded bg-panel-2/80 px-1.5 py-px font-mono text-[10.5px] text-muted">
              {`v${item.current_version}`}
            </span>
            <span aria-hidden>·</span>
            <Ago at={item.updated_at} timezone={timezone} />
          </div>
        </div>

        <div className="flex items-center justify-between gap-2 border-t border-panel-2 pt-2.5">
          <div className="flex items-center gap-1.5">
            <Link
              to={openPath}
              className={buttonClass({ variant: 'secondary', size: 'sm' })}
            >
              {t('gallery.open')}
            </Link>
            {hasOrigin && (
              <Tooltip content={t('gallery.openOrigin')}>
                <Link
                  to={item.open_path}
                  aria-label={t('gallery.openOrigin')}
                  className="inline-flex size-7 items-center justify-center rounded-[6px] text-muted transition-colors hover:bg-panel-2 hover:text-fg"
                >
                  <ExternalLink size={14} aria-hidden />
                </Link>
              </Tooltip>
            )}
          </div>

          <div className="flex items-center gap-1">
            <IconButton
              label={t('gallery.share')}
              onClick={() => onShare(item)}
            >
              <Share2 size={14} aria-hidden />
            </IconButton>
            <IconButton
              label={deleteLabel}
              tone="danger"
              disabled={!item.can_delete}
              onClick={() => {
                if (item.can_delete) onDelete(item);
              }}
            >
              <Trash2 size={14} aria-hidden />
            </IconButton>
          </div>
        </div>
      </div>
    </article>
  );
}

function GallerySkeleton() {
  return (
    <div className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,310px),1fr))] gap-4">
      {Array.from({ length: 8 }).map((_, idx) => (
        <div
          key={idx}
          className="animate-pulse overflow-hidden rounded-[12px] border border-line bg-panel motion-reduce:animate-none"
        >
          <div className="aspect-[16/9] bg-panel-2/60" />
          <div className="space-y-2.5 p-3.5">
            <div className="h-4 w-3/4 rounded bg-panel-2" />
            <div className="flex gap-2">
              <div className="h-3.5 w-14 rounded bg-panel-2/80" />
              <div className="h-3.5 w-16 rounded bg-panel-2/60" />
            </div>
            <div className="flex items-center justify-between border-t border-panel-2 pt-2.5">
              <div className="h-7 w-14 rounded bg-panel-2/80" />
              <div className="h-6 w-14 rounded bg-panel-2/60" />
            </div>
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
  const me = useMe();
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
  const templateCount =
    templates.data || personalTemplates.data
      ? (templates.data?.items.length ?? 0) + (personalTemplates.data?.items.length ?? 0)
      : undefined;
  const hasFilters = Boolean(urlQuery || mineOnly || timeWindow !== 'all');
  const isAdmin = me.data?.role === 'admin';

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
            description={t('gallery.subtitle')}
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
                  size="sm"
                  variant="ghost"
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
            <TabsList className="w-full overflow-x-auto">
              {tabItems.map(tab => (
                <TabsTrigger key={tab.value} value={tab.value} className="shrink-0 gap-1.5">
                  {tab.value === 'templates' && <Layers size={13} aria-hidden />}
                  <span>{tab.label}</span>
                  {typeof tab.count === 'number' && (
                    <span className="rounded-full bg-panel-2 px-1.5 py-px font-mono text-[10px] tabular-nums text-muted">
                      {tab.count}
                    </span>
                  )}
                </TabsTrigger>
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

              <div className="w-full shrink-0 sm:w-36">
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

              <ToggleChips
                single
                aria-label={t('gallery.scopeLabel')}
                value={[mineOnly ? 'mine' : 'everyone']}
                onChange={vals => {
                  const val = vals[0] ?? 'everyone';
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
            <GallerySkeleton />
          ) : gallery.isError ? (
            <div className="rounded-[12px] border border-line bg-panel">
              <EmptyState
                tone="bad"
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
              <div className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,310px),1fr))] gap-4">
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
