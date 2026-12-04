import { useQueryClient } from '@tanstack/react-query';
import { useMemo, useState } from 'react';
import {
  AlertTriangle,
  ArrowLeft,
  BookmarkPlus,
  ChevronDown,
  Download,
  ExternalLink,
  FileCode,
  FileText,
  GitCompare,
  Globe,
  History,
  Lock,
  MoreHorizontal,
  Presentation,
  Printer,
  RotateCcw,
  Share2,
  Trash2,
} from 'lucide-react';
import { Link, useNavigate, useParams, useSearchParams } from 'react-router';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { useIsAdmin, useTimezone } from '../../lib/session';
import {
  Badge,
  Button,
  buttonClass,
  ConfirmDialog,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
  EmptyState,
  IconButton,
  Page,
  PageHeader,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Spinner,
  Tooltip,
  toast,
} from '../../ui';
import { cx } from '../../ui/cx';
import { Ago } from '../../ui/Time';
import { ReportLanguageBadge } from './ReportLanguageBadge';
import {
  describeError,
  fetchVersionExport,
  forgetDeletedPage,
  loadDeletedPages,
  rememberDeletedPage,
  useDeletePage,
  usePageDetail,
  useRestorePage,
} from './api';
import { PageView } from './blocks/PageView';
import { downloadOfflineHtml } from './exportHtml';
import { useEvidenceToolLabel, usePageLabels } from './labels';
import './print.css';
import { ReportPrintView } from './ReportPrintView';
import { SaveTemplateDialog } from './SaveTemplateDialog';
import { ShareDialog } from './ShareDialog';
import { SubscriptionControl, SubscriptionTargetBadge } from './SubscriptionControl';

function DetailSkeleton({ label }: { label: string }) {
  return (
    <div role="status" aria-label={label} className="space-y-4">
      <div aria-hidden className="ui-skeleton h-24 rounded-[10px] border border-panel-2 bg-panel" />
      <div aria-hidden className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        {Array.from({ length: 4 }).map((_, i) => (
          <div key={i} className="ui-skeleton h-16 rounded-[10px] border border-panel-2 bg-panel" />
        ))}
      </div>
      <div aria-hidden className="grid gap-3.5 lg:grid-cols-12">
        <div className="ui-skeleton h-56 rounded-[10px] border border-panel-2 bg-panel lg:col-span-8" />
        <div className="ui-skeleton h-56 rounded-[10px] border border-panel-2 bg-panel lg:col-span-4" />
      </div>
    </div>
  );
}

export function ReportDetailPage() {
  const { t, i18n } = useTranslation('reports');
  const { t: tInvestigate } = useTranslation('investigate');
  const { resolveLabel } = usePageLabels();
  const toolLabel = useEvidenceToolLabel();
  const timezone = useTimezone();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const isAdmin = useIsAdmin();
  const { id: rawId, version: rawVersion } = useParams<{ id: string; version?: string }>();
  const [searchParams] = useSearchParams();
  const printMode = searchParams.get('print') === '1';
  const printLayout = searchParams.get('layout') === 'document' ? 'document' : 'slides';

  const pageId = useMemo(() => {
    const n = Number.parseInt(rawId ?? '', 10);
    return Number.isFinite(n) && n > 0 ? n : null;
  }, [rawId]);

  const versionNum = useMemo(() => {
    if (!rawVersion) return null;
    const n = Number.parseInt(rawVersion, 10);
    return Number.isFinite(n) && n > 0 ? n : null;
  }, [rawVersion]);

  const detail = usePageDetail(pageId, versionNum);
  const deletePage = useDeletePage();
  const restorePage = useRestorePage();

  const [shareOpen, setShareOpen] = useState(false);
  const [saveTplOpen, setSaveTplOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [exportingHtml, setExportingHtml] = useState(false);
  const [exportingWord, setExportingWord] = useState(false);

  const page = detail.data;
  const pageTitle = page
    ? resolveLabel(page.title_key, page.title) || t('detail.loadingTitle', { id: pageId ?? '' })
    : t('detail.loadingTitle', { id: pageId ?? '' });
  const versionOptions = useMemo(() => {
    if (!page || page.current_version <= 0) return [];
    const maxCount = Math.min(20, page.current_version);
    const list: number[] = [];
    for (let i = 0; i < maxCount; i += 1) {
      const v = page.current_version - i;
      if (v >= 1) list.push(v);
    }
    if (versionNum && !list.includes(versionNum)) {
      list.push(versionNum);
    }
    return list;
  }, [page, versionNum]);

  const sourceSummary = useMemo(() => {
    if (!page) return '';
    const names = [...new Set((page.snapshot.sources ?? []).map(s => toolLabel(s.kind)).filter(Boolean))];
    if (names.length <= 3) return names.join(' · ');
    return `${names.slice(0, 3).join(' · ')} +${names.length - 3}`;
  }, [page, toolLabel]);

  const handleVersionChange = (nextVal: string) => {
    if (!page) return;
    const targetV = Number.parseInt(nextVal, 10);
    if (!Number.isFinite(targetV) || targetV <= 0) return;
    if (targetV === page.current_version) {
      navigate(`/reports/${page.id}`);
    } else {
      navigate(`/reports/${page.id}/v/${targetV}`);
    }
  };

  const handleConfirmDelete = () => {
    if (!page) return;
    deletePage.mutate(page.id, {
      onSuccess: () => {
        rememberDeletedPage({
          id: page.id,
          title: pageTitle,
          deletedAt: new Date().toISOString(),
        });
        toast({ title: t('gallery.deletedToast', { title: pageTitle }), tone: 'ok' });
        setDeleteOpen(false);
        navigate('/reports');
      },
      onError: err => {
        toast({ title: describeError(err, t('gallery.deleteFailed')), tone: 'bad' });
      },
    });
  };

  const handleRestore = () => {
    if (!pageId) return;
    restorePage.mutate(pageId, {
      onSuccess: () => {
        forgetDeletedPage(pageId);
        toast({ title: t('restore.success', { id: pageId }), tone: 'ok' });
        void detail.refetch();
      },
      onError: err => {
        toast({ title: describeError(err, t('restore.failed')), tone: 'bad' });
      },
    });
  };

  const handleDownloadHtml = async () => {
    if (!page || exportingHtml) return;
    setExportingHtml(true);
    try {
      const exported = await fetchVersionExport(page.id, page.version);
      await downloadOfflineHtml(exported, queryClient);
      toast({ title: t('export.htmlDownloaded'), tone: 'ok' });
    } catch (err) {
      toast({ title: describeError(err, t('export.exportFailed')), tone: 'bad' });
    } finally {
      setExportingHtml(false);
    }
  };

  const handleDownloadWord = async () => {
    if (!page || exportingWord) return;
    setExportingWord(true);
    try {
      const exported = await fetchVersionExport(page.id, page.version);
      const { downloadReportWord } = await import('./reportWord');
      await downloadReportWord(exported, {
        templateKey: page.template_key,
        language: exported.language || i18n.resolvedLanguage || i18n.language,
      });
      toast({ title: t('export.wordDownloaded'), tone: 'ok' });
    } catch (err) {
      toast({ title: describeError(err, t('export.exportFailed')), tone: 'bad' });
    } finally {
      setExportingWord(false);
    }
  };

  if (pageId === null) {
    return (
      <Page>
        <PageHeader
          title={t('detail.invalidTitle')}
          actions={
            <Link
              to="/reports"
              className={buttonClass({ variant: 'secondary', size: 'sm' })}
            >
              <ArrowLeft size={13} aria-hidden />
              {t('detail.backToGallery')}
            </Link>
          }
        />
        <EmptyState title={t('detail.invalidTitle')}>{t('detail.invalidHint')}</EmptyState>
      </Page>
    );
  }

  if (printMode) {
    if (versionNum !== null) {
      return (
        <ReportPrintView
          pageId={pageId}
          version={versionNum}
          backTo={`/reports/${pageId}/v/${versionNum}`}
          initialLayout={printLayout}
        />
      );
    }
    if (page) {
      return (
        <ReportPrintView
          pageId={pageId}
          version={page.version}
          backTo={`/reports/${pageId}`}
          initialLayout={printLayout}
        />
      );
    }
    if (detail.isPending) {
      return (
        <Page>
          <DetailSkeleton label={t('common:loading')} />
        </Page>
      );
    }
  }

  const is404 = detail.error instanceof ApiError && detail.error.status === 404;
  const isVersionUnavailable =
    detail.error instanceof ApiError && detail.error.code === 'pages.version_unavailable';
  const isSoftDeleted =
    is404 &&
    !isVersionUnavailable &&
    ((detail.error instanceof ApiError && detail.error.code === 'pages.deleted') ||
      loadDeletedPages().some(item => item.id === pageId));
  const hasOrigin = Boolean(page?.open_path && page.open_path !== page.path);
  const isHistorical = Boolean(page && versionNum !== null && page.version < page.current_version);
  const canCompare = Boolean(page && page.current_version >= 2);
  const compareFrom = page ? (page.version > 1 ? page.version - 1 : 1) : 1;
  const compareTo = page ? (page.version > 1 ? page.version : page.current_version) : 1;
  const snapHeaderTitle = page
    ? resolveLabel(page.snapshot.header.title_key, page.snapshot.header.title)
    : '';
  const hasTitleInterp = Boolean(
    page?.snapshot.header.interpolations?.some(item => item.at === 'header.title'),
  );
  const hideSnapshotTitle = Boolean(page && snapHeaderTitle === pageTitle && !hasTitleInterp);
  const templateLabel = page
    ? resolveLabel(page.template_title_key, page.template_title) ||
      (page.template_key ? t(`templates.titles.${page.template_key}`, { defaultValue: '' }) : '')
    : '';
  const canSaveTemplate = Boolean(page && page.template_key && !page.partial);
  const saveTemplateDisabledTip = !page?.template_key
    ? t('personalTemplates.noBaseTemplate')
    : page.partial
      ? t('personalTemplates.partialForbidden')
      : '';

  return (
    <Page className="print:block print:px-0">
      <header className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center justify-between gap-2 print:hidden">
          <Link
            to="/reports"
            className="motion-fast inline-flex items-center gap-1.5 text-xs font-medium text-muted transition-colors hover:text-fg"
          >
            <ArrowLeft size={13} aria-hidden />
            <span>{t('detail.backToGallery')}</span>
          </Link>

          <div className="flex flex-wrap items-center gap-1.5">
            {page && versionOptions.length > 0 && (
              <div className="shrink-0">
                <Select
                  value={String(page.version)}
                  onValueChange={handleVersionChange}
                >
                  <SelectTrigger
                    className="h-8 w-auto min-w-[7.5rem] whitespace-nowrap font-mono text-xs"
                    aria-label={t('detail.versionLabel')}
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {versionOptions.map(v => (
                      <SelectItem key={v} value={String(v)}>
                        {v === page.current_version
                          ? t('detail.versionLatest', { version: v })
                          : `v${v}`}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            )}

            {page && (page.kind === 'investigation' || page.kind === 'postmortem') && hasOrigin && (
              <Link
                to={page.open_path}
                className={buttonClass({ variant: 'secondary' })}
              >
                <ExternalLink size={13} aria-hidden />
                <span className="hidden sm:inline">{t('detail.openIncident')}</span>
              </Link>
            )}

            {page && <SubscriptionControl pageId={page.id} briefSeries={page.brief_series} />}

            {page && (
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button
                    variant="secondary"
                    disabled={exportingHtml || exportingWord}
                    aria-label={t('export.button')}
                  >
                    {exportingHtml || exportingWord ? <Spinner size={12} /> : <Download size={13} aria-hidden />}
                    <span className="hidden md:inline">{t('export.button')}</span>
                    <ChevronDown size={12} aria-hidden />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" className="w-72">
                  <DropdownMenuItem asChild className="items-start gap-2.5 py-2">
                    <Link to={`/reports/${page.id}/v/${page.version}?print=1&layout=document`}>
                      <Printer size={15} aria-hidden className="mt-0.5 shrink-0 text-accent-fg" />
                      <div className="flex min-w-0 flex-col gap-0.5 leading-tight">
                        <span className="font-medium">{t('export.pdfDoc')}</span>
                        <span className="text-[11px] text-dim">{t('export.pdfDocHint')}</span>
                      </div>
                    </Link>
                  </DropdownMenuItem>
                  <DropdownMenuItem
                    className="items-start gap-2.5 py-2"
                    disabled={exportingWord}
                    onSelect={() => void handleDownloadWord()}
                  >
                    <FileText size={15} aria-hidden className="mt-0.5 shrink-0 text-accent-fg" />
                    <div className="flex min-w-0 flex-col gap-0.5 leading-tight">
                      <span className="font-medium">{t('export.word')}</span>
                      <span className="text-[11px] text-dim">{t('export.wordHint')}</span>
                    </div>
                  </DropdownMenuItem>
                  <DropdownMenuItem asChild className="items-start gap-2.5 py-2">
                    <Link to={`/reports/${page.id}/v/${page.version}?print=1&layout=slides`}>
                      <Presentation size={15} aria-hidden className="mt-0.5 shrink-0 text-muted" />
                      <div className="flex min-w-0 flex-col gap-0.5 leading-tight">
                        <span>{t('export.pdfSlides')}</span>
                        <span className="text-[11px] text-dim">{t('export.pdfSlidesHint')}</span>
                      </div>
                    </Link>
                  </DropdownMenuItem>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem
                    className="items-start gap-2.5 py-2"
                    disabled={exportingHtml}
                    onSelect={() => void handleDownloadHtml()}
                  >
                    <FileCode size={15} aria-hidden className="mt-0.5 shrink-0 text-muted" />
                    <div className="flex min-w-0 flex-col gap-0.5 leading-tight">
                      <span>{t('export.html')}</span>
                      <span className="text-[11px] text-dim">{t('export.htmlLightHint')}</span>
                    </div>
                  </DropdownMenuItem>
                  <DropdownMenuSeparator />
                  <p className="m-0 px-2.5 py-1.5 text-[11px] leading-4 text-dim">
                    {t('export.panelTip')}
                  </p>
                </DropdownMenuContent>
              </DropdownMenu>
            )}

            {page && (
              <Button variant="primary" onClick={() => setShareOpen(true)}>
                <Share2 size={13} aria-hidden />
                {t('gallery.share')}
              </Button>
            )}

            {page && (
              <DropdownMenu>
                <Tooltip content={t('detail.moreActions')}>
                  <DropdownMenuTrigger asChild>
                    <IconButton label={t('detail.moreActions')} tooltip={false}>
                      <MoreHorizontal size={14} aria-hidden />
                    </IconButton>
                  </DropdownMenuTrigger>
                </Tooltip>
                <DropdownMenuContent align="end" className="w-56">
                  <DropdownMenuItem
                    disabled={!canCompare}
                    onSelect={() => {
                      if (canCompare) navigate(`/reports/${page.id}/diff?from=${compareFrom}&to=${compareTo}`);
                    }}
                  >
                    <GitCompare size={14} aria-hidden className="text-muted" />
                    <span>{t('diff.compareButton')}</span>
                  </DropdownMenuItem>
                  {page.brief_series && (
                    <DropdownMenuItem onSelect={() => navigate(`/reports/${page.id}/diff?previous=1`)}>
                      <GitCompare size={14} aria-hidden className="text-muted" />
                      <span>{t('diff.comparePreviousIssue')}</span>
                    </DropdownMenuItem>
                  )}
                  {hasOrigin && (
                    <DropdownMenuItem onSelect={() => navigate(page.open_path)}>
                      <ExternalLink size={14} aria-hidden className="text-muted" />
                      <span>{t('share.openSource')}</span>
                    </DropdownMenuItem>
                  )}
                  <Tooltip content={saveTemplateDisabledTip} disabled={canSaveTemplate || !saveTemplateDisabledTip}>
                    <DropdownMenuItem
                      disabled={!canSaveTemplate}
                      onSelect={() => {
                        if (canSaveTemplate) setSaveTplOpen(true);
                      }}
                    >
                      <BookmarkPlus size={14} aria-hidden className="text-muted" />
                      <span>{t('personalTemplates.saveButton')}</span>
                    </DropdownMenuItem>
                  </Tooltip>
                  {page.can_delete && (
                    <>
                      <DropdownMenuSeparator />
                      <DropdownMenuItem
                        className="text-bad-text focus:text-bad-text"
                        onSelect={() => setDeleteOpen(true)}
                      >
                        <Trash2 size={14} aria-hidden />
                        <span>{t('gallery.delete')}</span>
                      </DropdownMenuItem>
                    </>
                  )}
                </DropdownMenuContent>
              </DropdownMenu>
            )}
          </div>
        </div>

        <div className="min-w-0">
          <h1
            className={cx(
              'm-0 [overflow-wrap:anywhere] text-[22px] font-semibold leading-[30px] tracking-tight text-fg',
              page?.kind === 'investigation' && 'line-clamp-2 print:line-clamp-none',
            )}
            title={page?.kind === 'investigation' ? pageTitle : undefined}
          >
            {pageTitle}
          </h1>
          {page && (
            <div className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted">
              {templateLabel && <Badge tone="accent">{templateLabel}</Badge>}
              <Badge tone="neutral">
                {t(`kinds.${page.kind}`, { defaultValue: page.kind })}
              </Badge>
              {page.snapshot.header.review === 'draft' && (
                <Badge tone="warn">{t('doc.cover.review.draft')}</Badge>
              )}
              {page.snapshot.header.review === 'confirmed' && (
                <Badge tone="ok">{t('doc.cover.review.confirmed')}</Badge>
              )}
              {(page.snapshot.header.related ?? []).map(rel => (
                <Link
                  key={`${rel.kind}-${rel.page_id}`}
                  to={`/reports/${rel.page_id}`}
                  className="inline-flex items-center gap-1 font-medium text-accent-fg hover:underline"
                >
                  <ExternalLink size={12} aria-hidden />
                  <span>
                    {t(rel.kind === 'investigation' ? 'doc.cover.relatedInvestigation' : 'doc.cover.relatedPostmortem')}
                  </span>
                </Link>
              ))}
              <ReportLanguageBadge language={page.language} variant="detail" />
              {page.mode === 'algorithm_only' && (
                <>
                  <Badge tone="neutral">{tInvestigate('algorithmOnly')}</Badge>
                  {isAdmin && (
                    <Link to="/settings/models" className="font-medium text-accent-fg hover:underline">{tInvestigate('modelsLink')}</Link>
                  )}
                </>
              )}
              <span data-export-hide="" className="inline-flex items-center gap-1 text-dim print:hidden">
                {page.visibility === 'platform' ? (
                  <Globe size={12} aria-hidden />
                ) : (
                  <Lock size={12} aria-hidden />
                )}
                {t(`share.visibility.${page.visibility}`)}
              </span>
              <span data-export-hide="" className="inline-flex items-center gap-1.5 whitespace-nowrap text-dim print:hidden">
                <span aria-hidden>·</span>
                <Ago at={page.published_at || page.updated_at} timezone={timezone} />
              </span>
              <SubscriptionTargetBadge pageId={page.id} />
            </div>
          )}
        </div>
      </header>
      {detail.isPending ? (
        <DetailSkeleton label={t('common:loading')} />
      ) : detail.isError || !page ? (
        <div className="rounded-[12px] border border-line bg-panel">
          <EmptyState
            tone={is404 ? 'neutral' : 'bad'}
            icon={is404 ? <FileText size={20} /> : <AlertTriangle size={20} />}
            title={
              isVersionUnavailable
                ? t('detail.versionUnavailableTitle')
                : is404
                  ? t('detail.notFoundTitle')
                  : t('detail.loadFailed')
            }
            action={
              (is404 && versionNum !== null) || (isSoftDeleted && isAdmin) || !is404 ? (
                <div className="flex flex-wrap items-center justify-center gap-2">
                  {is404 && versionNum !== null && (
                    <Link
                      to={`/reports/${pageId}`}
                      className={buttonClass({ variant: 'secondary', size: 'sm' })}
                    >
                      {t('detail.backToLatest')}
                    </Link>
                  )}
                  {isSoftDeleted && isAdmin && (
                    <Button
                      size="sm"
                      variant="secondary"
                      disabled={restorePage.isPending}
                      onClick={handleRestore}
                    >
                      <RotateCcw size={13} aria-hidden />
                      {t('restore.action')}
                    </Button>
                  )}
                  {!is404 && (
                    <Button size="sm" variant="primary" onClick={() => void detail.refetch()}>
                      {t('gallery.retry')}
                    </Button>
                  )}
                </div>
              ) : undefined
            }
          >
            {isVersionUnavailable
              ? t('detail.versionUnavailableHint')
              : describeError(detail.error, t('detail.notFoundHint'))}
          </EmptyState>
        </div>
      ) : (
        <div className="space-y-4">
          {isHistorical && (
            <div
              role="status"
              className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warn/35 bg-warn-soft/35 px-3.5 py-2 text-xs text-warn"
            >
              <span className="inline-flex items-center gap-1.5">
                <History size={13} aria-hidden />
                {t('detail.historicalNotice', {
                  version: page.version,
                  latest: page.current_version,
                })}
              </span>
              <div className="flex flex-wrap items-center gap-3">
                <Link
                  to={`/reports/${page.id}/diff?from=${page.version}&to=${page.current_version}`}
                  className="font-medium text-accent-fg underline-offset-2 hover:underline"
                >
                  {t('detail.compareWithLatest')}
                </Link>
                <Link
                  to={`/reports/${page.id}`}
                  className="font-medium text-fg underline-offset-2 hover:underline"
                >
                  {t('detail.backToLatest')}
                </Link>
              </div>
            </div>
          )}

          {page.snapshot.header.review === 'draft' && page.snapshot.header.footer_key && (
            <div
              role="status"
              className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warn/35 bg-warn-soft/35 px-3.5 py-2 text-xs text-warn"
            >
              <span>{t(page.snapshot.header.footer_key, { defaultValue: t('doc.cover.aiUnconfirmed') })}</span>
            </div>
          )}

          <PageView
            snapshot={page.snapshot}
            partial={page.partial}
            showHeader
            hideTitle={hideSnapshotTitle}
            exportMeta={{
              reportTitle: pageTitle,
              object: page.object,
              version: page.version,
              timezone,
              sourceSummary,
            }}
            className="print:mt-4"
          />
        </div>
      )}

      {page && (
        <ShareDialog
          page={page}
          version={page.version}
          open={shareOpen}
          onOpenChange={setShareOpen}
        />
      )}

      {page && (
        <SaveTemplateDialog
          page={page}
          open={saveTplOpen}
          onOpenChange={setSaveTplOpen}
        />
      )}

      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={setDeleteOpen}
        title={t('gallery.confirmDeleteTitle')}
        confirm={t('gallery.delete')}
        tone="danger"
        pending={deletePage.isPending}
        onConfirm={handleConfirmDelete}
      >
        {t('gallery.confirmDeleteHint', { title: pageTitle })}
      </ConfirmDialog>
    </Page>
  );
}
