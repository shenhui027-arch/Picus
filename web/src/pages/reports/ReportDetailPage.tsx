import { useQueryClient } from '@tanstack/react-query';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  ArrowLeft,
  BookmarkPlus,
  BookOpen,
  ChevronDown,
  Download,
  ExternalLink,
  FileCode,
  FileText,
  GitCompare,
  Globe,
  History,
  LineChart,
  Lock,
  MoreHorizontal,
  Presentation,
  Printer,
  RotateCcw,
  Share2,
  Trash2,
} from 'lucide-react';
import { Link, useLocation, useNavigate } from 'react-router';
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
  Spinner,
  Tooltip,
  toast,
  type Tone,
} from '../../ui';
import { cx } from '../../ui/cx';
import { Ago } from '../../ui/Time';
import { EvidenceDrawer, type EvidenceItem } from '../evidence/EvidenceDrawer';
import { reportCitation } from '../investigate/reportEvidence';
import type { EvidenceRowData, SnapshotSource } from './types';
import { dateParts } from './format';
import { ReportVersionSelect } from './ReportVersionSelect';
import { ReportLanguageBadge } from './ReportLanguageBadge';
import {
  describeError,
  fetchVersionExport,
  forgetDeletedPage,
  loadDeletedPages,
  rememberDeletedPage,
  useDeletePage,
  useFillReportCharts,
  type usePageDetail,
  useRestorePage,
} from './api';
import { PageView } from './blocks/PageView';
import './investigationSheet.css';
import { useEvidenceToolLabel, usePageLabels } from './labels';
import { ReportDialog, SaveTemplateDialog, ShareDialog } from './ReportDialog';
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

export function ReportDetailPage({ pageId, versionNum, detail, reading }: {
  reading: boolean;
  pageId: number | null;
  versionNum: number | null;
  detail: ReturnType<typeof usePageDetail>;
}) {
  const { t, i18n } = useTranslation('reports');
  const { t: tInvestigate } = useTranslation('investigate');
  const { resolveLabel } = usePageLabels();
  const toolLabel = useEvidenceToolLabel();
  const timezone = useTimezone();
  const navigate = useNavigate();
  const { state, search } = useLocation();
  const params = new URLSearchParams(search);
  const comparison = state?.returnDiff;
  const hasDiff = Number.isSafeInteger(comparison?.id) && comparison.id > 0 &&
    Number.isSafeInteger(comparison.from) && comparison.from > 0 &&
    Number.isSafeInteger(comparison.to) && comparison.to > 0;
  const gallery = { pathname: '/reports', search: state?.gallerySearch ?? '' };
  const fromCase = state?.caseDocument;
  const hasCase = Number.isSafeInteger(fromCase) && fromCase > 0;
  const back = hasDiff
    ? { pathname: `/reports/${comparison.id}/diff`, search: comparison.previous ? '?previous=1' : `?from=${comparison.from}&to=${comparison.to}` }
    : hasCase
      ? { pathname: `/knowledge/documents/${fromCase}`, search: state.caseSearch }
      : gallery;
  const backLabel = hasDiff ? t('diff.backToDiff') : hasCase ? t('detail.backToCase') : t('detail.backToGallery');
  const queryClient = useQueryClient();
  const isAdmin = useIsAdmin();
  const deletePage = useDeletePage();
  const restorePage = useRestorePage();
  const fillCharts = useFillReportCharts();

  const [shareOpen, setShareOpen] = useState(false);
  const [saveTplOpen, setSaveTplOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [exportingHtml, setExportingHtml] = useState(false);
  const [exportingWord, setExportingWord] = useState(false);
  const moreActions = useRef<HTMLButtonElement>(null);
  const toolbarRef = useRef<HTMLDivElement>(null);
  const titleRef = useRef<HTMLElement | null>(null);
  const [scrolled, setScrolled] = useState(false);

  useEffect(() => {
    setScrolled(false);
  }, [pageId, versionNum]);

  useEffect(() => {
    const el = titleRef.current;
    if (!el || typeof IntersectionObserver === 'undefined') return;
    const observer = new IntersectionObserver(
      ([entry]) => {
        if (!entry) return;
        setScrolled(!entry.isIntersecting && entry.boundingClientRect.bottom <= 56);
      },
      { threshold: 0, rootMargin: '-48px 0px 0px 0px' },
    );
    observer.observe(el);
    return () => observer.disconnect();
  }, [pageId, versionNum, detail.isPending]);

  const page = detail.isSuccess ? detail.data : undefined;
  const [record, setRecord] = useState<{ snapshot: NonNullable<typeof page>; item: EvidenceItem } | null>(null);
  const readEvidence = useCallback((source: SnapshotSource, row: EvidenceRowData) => {
    if (!page || !source.source_id || !source.step_id || page.source_id !== source.source_id) return;
    const item = reportCitation(queryClient, source.source_id, {
      ref: source.ref, step_id: source.step_id, tool: source.kind, finding: row.finding || row.summary || '',
    });
    setRecord({ snapshot: page, item });
  }, [page, queryClient]);
  useEffect(() => setRecord(null), [page, reading]);
  const savedTitle = page
    ? resolveLabel(page.title_key, page.title) || t('detail.loadingTitle', { id: pageId ?? '' })
    : t('detail.loadingTitle', { id: pageId ?? '' });
  const pageTitle = page?.display_title || savedTitle;
  const sourceSummary = useMemo(() => {
    if (!page) return '';
    const names = [...new Set((page.snapshot.sources ?? []).map(s => toolLabel(s.kind)).filter(Boolean))];
    if (names.length <= 3) return names.join(' · ');
    return `${names.slice(0, 3).join(' · ')} +${names.length - 3}`;
  }, [page, toolLabel]);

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
        navigate(gallery);
      },
      onError: err => {
        toast({ title: describeError(err, t('gallery.deleteFailed')), tone: 'bad' });
      },
    });
  };

  const handleFillCharts = () => {
    if (!page || fillCharts.isPending) return;
    fillCharts.mutate(page.source_id, {
      onSuccess: result => {
        if (result.published) {
          toast({ title: t('fillCharts.added'), tone: 'ok' });
          void detail.refetch();
        } else if (result.reason === 'requery_failed') {
          toast({ title: t('fillCharts.queryFailed', { count: result.failed_queries ?? 0 }), tone: 'bad' });
        } else {
          toast({ title: t('fillCharts.nothing') });
        }
      },
      onError: err => {
        toast({ title: describeError(err, t('fillCharts.failed')), tone: 'bad' });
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
      const [exported, { downloadOfflineHtml }] = await Promise.all([
        fetchVersionExport(page.id, page.version), import('./exportHtml'),
      ]);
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
      const [exported, { downloadReportWord }] = await Promise.all([
        fetchVersionExport(page.id, page.version), import('./reportWord'),
      ]);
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

  const statusBadge = useMemo<{ label: string; tone: Tone } | null>(() => {
    if (!page) return null;
    const raw = (page.status ?? '').trim().toLowerCase();
    const verdict = page.snapshot.header.verdict;
    if (page.kind === 'investigation' && (verdict === 'root_cause' || verdict === 'no_fault') &&
        (raw === 'awaiting_review' || raw === 'confirmed' || raw === 'rejected')) return null;
    if (page.kind === 'investigation' && (raw === 'done' || raw === 'completed')) {
      return { label: t('detail.investigationComplete'), tone: 'neutral' };
    }
    if (page.kind !== 'investigation' && page.snapshot.header.review === 'draft') {
      return { label: t('doc.cover.review.draft'), tone: 'neutral' };
    }
    if (page.kind !== 'investigation' && page.snapshot.header.review === 'confirmed') {
      return { label: t('doc.cover.review.confirmed'), tone: 'ok' };
    }
    if (raw === 'inconclusive' && page.snapshot.header.verdict === raw) return null;
    if (!raw) return null;
    const label =
      t(`table.values.${raw}`, { defaultValue: '' }) ||
      t(`doc.statuses.${raw}`, { defaultValue: '' });
    if (!label) return null;
    const tone: Tone =
      raw === 'confirmed' || raw === 'done' || raw === 'completed' || raw === 'passed' || raw === 'resolved'
        ? 'ok'
        : raw === 'awaiting_review' || raw === 'inconclusive' || raw === 'partial'
          ? 'warn'
          : raw === 'rejected' || raw === 'failed'
            ? 'bad'
            : 'neutral';
    return { label, tone };
  }, [page, t]);

  const investigation = page?.kind === 'investigation';
  useEffect(() => {
    const bar = toolbarRef.current;
    const container = bar?.parentElement;
    if (!bar || !container) return;
    const resize = new ResizeObserver(() => container.style.setProperty('--report-toolbar', bar.offsetHeight + 'px'));
    resize.observe(bar);
    return () => {
      resize.disconnect();
      container.style.removeProperty('--report-toolbar');
    };
  }, [pageId]);

  if (pageId === null) {
    return (
      <Page>
        <PageHeader
          title={t('detail.invalidTitle')}
          actions={
            <Link
              to={back} state={{ ...state, returnDiff: undefined }}
              className={buttonClass({ variant: 'secondary', size: 'sm' })}
            >
              <ArrowLeft size={13} aria-hidden />
              {backLabel}
            </Link>
          }
        />
        <EmptyState title={t('detail.invalidTitle')}>{t('detail.invalidHint')}</EmptyState>
      </Page>
    );
  }

  const is404 = detail.error instanceof ApiError && detail.error.status === 404;
  const isVersionUnavailable =
    detail.error instanceof ApiError && detail.error.code === 'pages.version_unavailable';
  const isSoftDeleted =
    is404 &&
    !isVersionUnavailable &&
    ((detail.error instanceof ApiError && detail.error.code === 'pages.deleted') ||
      loadDeletedPages().some(item => item.id === pageId));
  const hasOrigin = Boolean(!reading && page?.open_path && page.open_path !== page.path);
  const originLabel = page?.kind === 'investigation' && page.source_type === 'report'
    ? t('detail.openInvestigation', { id: page.source_id })
    : t('detail.openIncident');
  const isHistorical = Boolean(page && versionNum !== null && page.version < page.current_version);
  const comparisonState = { ...state, returnDiff: undefined, reportVersion: page?.version ?? versionNum };
  const canCompare = Boolean(page && page.current_version >= 2);
  const compareFrom = page ? (page.version > 1 ? page.version - 1 : 1) : 1;
  const compareTo = page ? (page.version > 1 ? page.version : page.current_version) : 1;
  const snapHeaderTitle = page
    ? resolveLabel(page.snapshot.header.title_key, page.snapshot.header.title)
    : '';
  const hasTitleInterp = Boolean(
    page?.snapshot.header.interpolations?.some(item => item.at === 'header.title'),
  );
  const hideSnapshotTitle = Boolean(page && snapHeaderTitle.trim() === savedTitle.trim() && !hasTitleInterp);
  const period = investigation && page.snapshot.header.period;
  const windowZone = timezone || 'UTC';
  const start = period && dateParts(period.start, windowZone);
  const end = period && dateParts(period.end, windowZone);
  const kindLabel = page ? t(`kinds.${page.kind}`, { defaultValue: page.kind }) : '';
  const templateLabel = page
    ? resolveLabel(page.template_title_key, page.template_title) ||
      (page.template_key ? t(`templates.titles.${page.template_key}`, { defaultValue: '' }) : '')
    : '';
  const showTemplateBadge = Boolean(
    templateLabel &&
      templateLabel.trim() !== kindLabel.trim() &&
      templateLabel.trim() !== pageTitle.trim(),
  );
  const canSaveTemplate = Boolean(page && page.template_key && !page.partial);
  const saveTemplateDisabledTip = !page?.template_key
    ? t('personalTemplates.noBaseTemplate')
    : page.partial
      ? t('personalTemplates.partialForbidden')
      : '';

  return (
    <Page className={cx('print:block print:px-0', reading && 'mx-auto w-full max-w-[920px]')}>
      <div ref={toolbarRef}
        className={cx(
          '@container/toolbar sticky top-0 z-20 -mx-(--page-gutter) -mt-(--page-inset) -mb-2 flex flex-wrap items-center justify-between gap-2 px-(--page-gutter) transition-[background-color,border-color,padding] motion-fast print:hidden',
          scrolled
            ? 'border-b border-line bg-bg py-2'
            : 'border-b border-transparent bg-bg pb-1 pt-4',
        )}
      >
        <div className={cx('flex min-w-0 flex-1 items-center gap-2', reading ? 'basis-28' : '@max-[560px]/toolbar:basis-full')}>
          <Link
            to={back} state={{ ...state, returnDiff: undefined }}
            aria-label={backLabel}
            className="motion-fast inline-flex shrink-0 items-center gap-1.5 text-xs font-medium text-muted transition-colors hover:text-fg"
          >
            <ArrowLeft size={13} aria-hidden />
            <span>{backLabel}</span>
          </Link>
          {scrolled && page && (
            <>
              <span aria-hidden className="h-3.5 w-px shrink-0 bg-line" />
              <span className="min-w-0 truncate text-[13px] font-semibold text-fg" title={pageTitle}>
                {pageTitle}
              </span>
            </>
          )}
        </div>

        {reading && page && (
          <div className="flex flex-wrap items-center gap-3 text-xs text-muted">
            <span className="tabular-nums">{t('share.reading', { version: page.version })}</span>
            <Link to={versionNum ? page.version_path : page.path} state={state} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
              {t('share.openReport')}
            </Link>
          </div>
        )}
        {!reading && <div className="flex max-w-full flex-wrap items-center gap-1.5 @max-[560px]/toolbar:w-full">
          {page && page.current_version > 0 && (
            <div className="min-w-0 @max-[560px]/toolbar:flex-1">
              <ReportVersionSelect
                latest={page.current_version}
                value={page.version}
                label={t('detail.versionLabel')}
                onChange={v => navigate(v === page.current_version ? page.path : `/reports/${page.id}/v/${v}`, { state })}
                className={cx(
                  'w-auto whitespace-nowrap text-xs tabular-nums @max-[560px]/toolbar:max-w-full @max-[560px]/toolbar:px-2 @[560px]/toolbar:min-w-[7.5rem]',
                  scrolled ? 'h-7' : 'h-8',
                )}
              />
            </div>
          )}

          {page && (page.kind === 'investigation' || page.kind === 'postmortem') && hasOrigin && (
            <Link
              to={page.open_path}
              aria-label={originLabel} title={originLabel}
              className={cx(buttonClass({ variant: 'secondary', size: scrolled ? 'sm' : 'md' }), '@max-[560px]/toolbar:px-2!')}
            >
              <ExternalLink size={13} aria-hidden />
              <span className="hidden @[720px]/toolbar:inline">{originLabel}</span>
            </Link>
          )}

          {page && <SubscriptionControl pageId={page.id} briefSeries={page.brief_series} />}

          {page && (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  size={scrolled ? 'sm' : 'md'}
                  variant="secondary"
                  disabled={exportingHtml || exportingWord}
                  aria-label={t('export.button')}
                  className="@max-[560px]/toolbar:px-2!"
                >
                  {exportingHtml || exportingWord ? <Spinner size={12} /> : <Download size={13} aria-hidden />}
                  <span className="hidden @[720px]/toolbar:inline">{t('export.button')}</span>
                  <ChevronDown size={12} aria-hidden className="hidden @[720px]/toolbar:block" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-72">
                <DropdownMenuItem asChild className="items-start gap-2.5 py-2">
                  <Link state={state} to={`/reports/${page.id}/v/${page.version}?print=1&layout=document`}>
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
                  <Link state={state} to={`/reports/${page.id}/v/${page.version}?print=1&layout=slides`}>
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
            <Button size={scrolled ? 'sm' : 'md'} variant="primary" className="@max-[560px]/toolbar:px-2!" aria-label={t('gallery.share')} onClick={() => setShareOpen(true)}>
              <Share2 size={13} aria-hidden />
              <span className="hidden @[360px]/toolbar:inline">{t('gallery.share')}</span>
            </Button>
          )}

          {page && (
            <DropdownMenu>
              <Tooltip content={t('detail.moreActions')}>
                <DropdownMenuTrigger asChild>
                  <IconButton ref={moreActions} label={t('detail.moreActions')} tooltip={false}>
                    <MoreHorizontal size={14} aria-hidden />
                  </IconButton>
                </DropdownMenuTrigger>
              </Tooltip>
              <DropdownMenuContent align="end" className="w-56">
                <DropdownMenuItem asChild>
                  <Link to={`${page.version_path}?read=1`} state={state}>
                    <BookOpen size={14} aria-hidden className="text-muted" />
                    {t('detail.readVersion', { version: page.version })}
                  </Link>
                </DropdownMenuItem>
                <DropdownMenuItem
                  disabled={!canCompare}
                  onSelect={() => {
                    if (canCompare) navigate(`/reports/${page.id}/diff?from=${compareFrom}&to=${compareTo}`, { state: comparisonState });
                  }}
                >
                  <GitCompare size={14} aria-hidden className="text-muted" />
                  <span>{t('diff.compareButton')}</span>
                </DropdownMenuItem>
                {page.brief_series && (
                  <DropdownMenuItem onSelect={() => navigate(`/reports/${page.id}/diff?previous=1`, { state: comparisonState })}>
                    <GitCompare size={14} aria-hidden className="text-muted" />
                    <span>{t('diff.comparePreviousIssue')}</span>
                  </DropdownMenuItem>
                )}
                {hasOrigin && (
                  <DropdownMenuItem onSelect={() => navigate(page.open_path)}>
                    <ExternalLink size={14} aria-hidden className="text-muted" />
                    <span>{page.kind === 'investigation' ? originLabel : t('share.openSource')}</span>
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
                {isAdmin && page.kind === 'investigation' && page.source_type === 'report' && (
                  <DropdownMenuItem disabled={fillCharts.isPending} onSelect={handleFillCharts}>
                    {fillCharts.isPending ? <Spinner size={12} /> : <LineChart size={14} aria-hidden className="text-muted" />}
                    <span>{t('fillCharts.button')}</span>
                  </DropdownMenuItem>
                )}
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
        </div>}
      </div>

      <header ref={titleRef} className="min-w-0">
        <h1
          className={cx(
            'm-0 [overflow-wrap:anywhere] text-[22px] font-semibold leading-[30px] tracking-tight text-fg',
            // The sheet omits a repeated headline. Keep the only copy legible on touch screens.
            !reading && investigation && page.snapshot.header.summary?.trim() !== pageTitle.trim() && 'line-clamp-2 print:line-clamp-none',
          )}
          title={page?.kind === 'investigation' ? pageTitle : undefined}
        >
          {pageTitle}
        </h1>
        {page && (
          <div className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted">
            {investigation ? (
              <span className="font-medium text-fg">{showTemplateBadge ? templateLabel : kindLabel}</span>
            ) : (
              <>
                {showTemplateBadge && <Badge tone="accent">{templateLabel}</Badge>}
                <Badge tone="neutral">{kindLabel}</Badge>
              </>
            )}
            {start && end && (
              <span className="inline-flex flex-wrap items-center gap-x-1.5 tabular-nums">
                <span>{t('detail.incidentWindow')}</span>
                <time dateTime={period.start}>{start.date} {start.time}</time>
                <span>–</span>
                <time dateTime={period.end}>{end.date !== start.date && end.date + ' '}{end.time}</time>
                <span>{windowZone}</span>
              </span>
            )}
            {page.object?.trim() && !page.snapshot.header.verdict && (
              <Badge tone="neutral">
                <span className="font-mono text-fg">{page.object.trim()}</span>
              </Badge>
            )}
            {statusBadge && <Badge tone={statusBadge.tone}>{statusBadge.label}</Badge>}
            {!reading && (page.snapshot.header.related ?? []).map(rel => (
              <Link
                key={`${rel.kind}-${rel.page_id}`}
                state={state} to={`/reports/${rel.page_id}`}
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
                <span>{tInvestigate('algorithmOnly')}</span>
                {isAdmin && !reading && (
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
            {!reading && <SubscriptionTargetBadge pageId={page.id} />}
          </div>
        )}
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
              (is404 && versionNum !== null) || (isSoftDeleted && isAdmin && !reading) || !is404 ? (
                <div className="flex flex-wrap items-center justify-center gap-2">
                  {is404 && versionNum !== null && (
                    <Link
                      state={state} to={`/reports/${pageId}${reading ? '?read=1' : ''}`}
                      className={buttonClass({ variant: 'secondary', size: 'sm' })}
                    >
                      {t('detail.backToLatest')}
                    </Link>
                  )}
                  {isSoftDeleted && isAdmin && !reading && (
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
                {!reading && <Link
                  state={comparisonState} to={`/reports/${page.id}/diff?from=${page.version}&to=${page.current_version}`}
                  className="font-medium text-accent-fg underline-offset-2 hover:underline"
                >
                  {t('detail.compareWithLatest')}
                </Link>}
                <Link
                  state={state} to={`/reports/${page.id}${reading ? '?read=1' : ''}`}
                  className="font-medium text-fg underline-offset-2 hover:underline"
                >
                  {t('detail.backToLatest')}
                </Link>
              </div>
            </div>
          )}

          {!investigation && page.snapshot.header.review === 'draft' && page.snapshot.header.footer_key && (
            <div
              role="status"
              className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warn/35 bg-warn-soft/35 px-3.5 py-2 text-xs text-warn"
            >
              <span>{t(page.snapshot.header.footer_key, { defaultValue: t('doc.cover.aiUnconfirmed') })}</span>
            </div>
          )}

          <PageView
            key={`${page.id}:${page.version}`}
            snapshot={page.snapshot}
            investigation={investigation}
            reading={reading}
            onReadEvidence={investigation && !reading && page.source_type === 'report' ? readEvidence : undefined}
            reportSourceId={page.source_id}
            initialBlock={versionNum ? params.get('block') : null}
            initialEvidence={versionNum ? params.get('evidence') : null}
            status={page.status}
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

      {page && investigation && !reading && (
        <EvidenceDrawer key={`${page.id}:${page.version}`} onClose={() => setRecord(null)}
          item={record?.snapshot === page ? record.item : null} />
      )}
      {page && !reading && shareOpen && (
        <ReportDialog onOpenChange={setShareOpen}>
          <ShareDialog page={page} version={page.version} open onOpenChange={setShareOpen} />
        </ReportDialog>
      )}
      {page && !reading && saveTplOpen && (
        <ReportDialog trigger={moreActions} onOpenChange={setSaveTplOpen}>
          <SaveTemplateDialog page={page} open onOpenChange={setSaveTplOpen} />
        </ReportDialog>
      )}

      <ConfirmDialog
        open={!reading && deleteOpen}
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
