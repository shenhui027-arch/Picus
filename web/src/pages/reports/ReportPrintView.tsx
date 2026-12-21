import { useQueryClient } from '@tanstack/react-query';
import { ArrowLeft, FileCode, FileText, Presentation, Printer, Ruler } from 'lucide-react';
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useLocation } from 'react-router';
import { ApiError } from '../../lib/api';
import { useTimezone } from '../../lib/session';
import { Badge, Button, buttonClass, EmptyState, Segmented, Spinner, Tooltip, toast } from '../../ui';
import { cx } from '../../ui/cx';
import { sameProjection, versionExportTimezone } from './exportPlan';
import { describeError, fetchVersionExport, type useVersionExport } from './api';
import type { PrerenderedChart } from './blocks/chart/ssrChart';
import './print.css';
import { useReportI18n } from './documentI18n';
import { usePageLabels } from './labels';
import { checkReportLayout, type LayoutIssue } from './layoutCheck';
import { DECK_LAYOUT, resolveA4ChartSize } from './layoutTokens';
import { chartPlacements, planPptx } from './pptxPlan';
import { deckStyles, selectTemplate, type TemplateChoice } from './deckTemplates';
import { buildVersionExportDoc, formatExportFileName } from './reportDoc';
import { a4PairedFigureKeys } from './ReportDocumentView';
import { ReportExportDocument } from './ReportExportDocument';
import type { PageDetail } from './types';

function PrintSkeleton({ label }: { label: string }) {
  return (
    <div role="status" aria-label={label} className="space-y-4">
      <div aria-hidden className="ui-skeleton h-24 rounded-[10px] border border-panel-2 bg-panel" />
      <div aria-hidden className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        {Array.from({ length: 4 }).map((_, idx) => (
          <div key={idx} className="ui-skeleton h-16 rounded-[10px] border border-panel-2 bg-panel" />
        ))}
      </div>
      <div aria-hidden className="ui-skeleton h-64 rounded-[10px] border border-panel-2 bg-panel" />
    </div>
  );
}

export function ReportPrintView({
  pageId,
  version,
  exportQuery,
  backTo,
  initialLayout = 'slides',
}: {
  pageId: number;
  version: number;
  exportQuery: ReturnType<typeof useVersionExport>;
  backTo: string;
  initialLayout?: 'slides' | 'document';
}) {
  const { t, i18n } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const { state } = useLocation();
  const siteTz = useTimezone();
  const queryClient = useQueryClient();
  // The document keeps the report's language; the toolbar around it follows the console.
  const docI18n = useReportI18n(
    exportQuery.data ? exportQuery.data.language || i18n.resolvedLanguage || i18n.language || 'zh-CN' : undefined,
  );
  const docLabels = usePageLabels(undefined, docI18n ?? undefined);
  const [layout, setLayout] = useState<'slides' | 'document'>(initialLayout);
  const [downloadingHtml, setDownloadingHtml] = useState(false);
  const [choice, setChoice] = useState<TemplateChoice>('auto');
  const [preparing, setPreparing] = useState(false);
  const [downloadingWord, setDownloadingWord] = useState(false);
  const [rendered, setRendered] = useState<{
    doc: ReturnType<typeof buildVersionExportDoc>;
    layout: typeof layout;
    choice: TemplateChoice;
    charts: Map<string, PrerenderedChart>;
  }>();
  const [renderingCharts, setRenderingCharts] = useState(false);
  const stageRef = useRef<HTMLDivElement | null>(null);
  const [slideScale, setSlideScale] = useState(1);
  const [layoutIssues, setLayoutIssues] = useState<LayoutIssue[]>([]);
  const issueCursor = useRef(0);

  useEffect(() => {
    document.documentElement.classList.add('report-print-active');
    return () => {
      document.documentElement.classList.remove('report-print-active');
    };
  }, []);

  useLayoutEffect(() => {
    const el = stageRef.current;
    if (!el || layout !== 'slides') {
      setSlideScale(1);
      return;
    }
    const update = () => {
      const avail = el.clientWidth;
      if (avail > 0) setSlideScale(Math.min(1, avail / DECK_LAYOUT.width));
    };
    update();
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(update);
    ro.observe(el);
    return () => ro.disconnect();
  }, [layout]);

  const exportData = exportQuery.isSuccess ? exportQuery.data : undefined;
  const lang = exportData?.language || i18n.resolvedLanguage || i18n.language || 'zh-CN';
  const effectiveTz = exportData
    ? versionExportTimezone(exportData, siteTz)
    : siteTz;

  const exportDoc = useMemo(
    () => (exportData ? buildVersionExportDoc(exportData, lang, undefined, siteTz) : null),
    [exportData, lang, siteTz],
  );

  const presentation = useMemo(() => exportDoc && layout === 'slides'
    ? planPptx(exportDoc, lang, effectiveTz || 'UTC', choice) : undefined, [choice, effectiveTz, exportDoc, lang, layout]);

  useEffect(() => {
    if (!exportDoc || !docI18n) {
      setRendered(undefined);
      return;
    }
    let cancelled = false;
    setRenderingCharts(true);
    const figures = exportDoc.sections.flatMap(section => section.figures.map(fig => fig.block));
    const chartMode = layout === 'slides' ? 'slide-16x9' : 'print-a4';
    const a4Paired = layout !== 'slides' && exportDoc ? a4PairedFigureKeys(exportDoc) : undefined;
    void import('./blocks/chart/ssrChart')
      .then(({ prerenderSnapshotCharts }) =>
        prerenderSnapshotCharts(presentation ? [] : figures, {
          theme: 'light',
          mode: chartMode,
          timezone: effectiveTz,
          language: lang,
          resolveSliceLabel: docLabels.resolveSliceLabel,
          extraCharts: presentation && chartPlacements(presentation),
          sizeForBlock: block => resolveA4ChartSize(block, a4Paired),
        }),
      )
      .then(map => {
        if (!cancelled) setRendered({ doc: exportDoc, layout, choice, charts: map });
      })
      .catch(() => {
        if (!cancelled) setRendered({ doc: exportDoc, layout, choice, charts: new Map() });
      })
      .finally(() => {
        if (!cancelled) setRenderingCharts(false);
      });
    return () => {
      cancelled = true;
    };
  }, [presentation, choice, docI18n, docLabels.resolveSliceLabel, effectiveTz, exportDoc, lang, layout]);

  const prerenderedCharts = rendered?.doc === exportDoc && rendered?.layout === layout && rendered.choice === choice ? rendered.charts : undefined;
  const plan = exportDoc?.meta.manifest;
  async function output(format: 'pptx' | 'print' | 'html' | 'word') {
    const stage = stageRef.current;
    if (!exportData || !exportDoc || !stage || preparing) return;
    setPreparing(true);
    try {
      const current = await fetchVersionExport(pageId, version);
      if (!sameProjection(exportData, current)) {
        await exportQuery.refetch();
        toast({ title: t('export.changed'), tone: 'bad' });
        return;
      }
      if (!stage.isConnected) return;
      if (format === 'html') return await handleDownloadHtml();
      if (format === 'word') return await handleDownloadWord();
      await document.fonts.ready;
      if (format === 'print') return window.print();
      const { buildPptx } = await import('./reportPptx');
      if (!stage.isConnected) return;
      const result = await buildPptx(stage, current, effectiveTz || 'UTC', lang, choice);
      const link = document.createElement('a');
      link.download = formatExportFileName(exportDoc, 'pptx');
      link.href = URL.createObjectURL(result.blob);
      link.click();
      setTimeout(() => URL.revokeObjectURL(link.href), 30000);
      const done = t('export.pptxDone', { native: result.native, images: result.images });
      toast(result.unavailable
        ? { title: done + ' · ' + t('deck.figureUnavailable'), tone: 'warn' }
        : { title: done, tone: 'ok' });
    } catch (err) {
      toast({ title: describeError(err, t('export.exportFailed')), tone: 'bad' });
    } finally {
      setPreparing(false);
    }
  }

  const handleDownloadHtml = async () => {
    if (!exportQuery.data || downloadingHtml) return;
    setDownloadingHtml(true);
    try {
      const { downloadOfflineHtml } = await import('./exportHtml');
      await downloadOfflineHtml(exportQuery.data, queryClient, { theme: 'light', layout, choice });
      toast({ title: t('export.htmlDownloaded'), tone: 'ok' });
    } catch (err) {
      toast({ title: describeError(err, t('export.exportFailed')), tone: 'bad' });
    } finally {
      setDownloadingHtml(false);
    }
  };

  const handleDownloadWord = async () => {
    if (!exportQuery.data || downloadingWord) return;
    setDownloadingWord(true);
    try {
      const { downloadReportWord } = await import('./reportWord');
      await downloadReportWord(exportQuery.data, {
        siteTimezone: siteTz,
        language: exportQuery.data.language || i18n.resolvedLanguage || i18n.language,
      });
      toast({ title: t('export.wordDownloaded'), tone: 'ok' });
    } catch (err) {
      toast({ title: describeError(err, t('export.exportFailed')), tone: 'bad' });
    } finally {
      setDownloadingWord(false);
    }
  };

  const cachedDetail =
    queryClient.getQueryData<PageDetail>(['pages', 'detail', pageId, version]) ??
    queryClient.getQueryData<PageDetail>(['pages', 'detail', pageId, 'current']);
  const hasError = !exportQuery.isPending && (exportQuery.isError || !exportQuery.data);
  const isVersionUnavailable =
    exportQuery.error instanceof ApiError && exportQuery.error.code === 'pages.version_unavailable';
  const is404 = exportQuery.error instanceof ApiError && exportQuery.error.status === 404;
  // Measure the preview once charts are placed and fonts loaded; re-run when the layout or scale changes.
  useEffect(() => {
    const stage = stageRef.current;
    setLayoutIssues([]);
    issueCursor.current = 0;
    if (!stage || !prerenderedCharts || renderingCharts) return;
    let cancelled = false;
    let frame = 0;
    void document.fonts.ready.then(() => {
      frame = requestAnimationFrame(() => {
        frame = requestAnimationFrame(() => {
          if (!cancelled) setLayoutIssues(checkReportLayout(stage, layout));
        });
      });
    });
    return () => {
      cancelled = true;
      cancelAnimationFrame(frame);
    };
  }, [layout, prerenderedCharts, renderingCharts, slideScale]);

  const describeIssue = (issue: LayoutIssue) => {
    const text = t(`export.layoutCheck.${issue.kind}`);
    return issue.page ? t('export.layoutCheck.onPage', { page: issue.page, issue: text }) : text;
  };

  const showNextIssue = () => {
    if (layoutIssues.length === 0) return;
    const issue = layoutIssues[issueCursor.current % layoutIssues.length];
    issueCursor.current += 1;
    const target = issue.target as HTMLElement;
    target.scrollIntoView({ behavior: 'smooth', block: 'center' });
    target.classList.remove('report-layout-flag');
    void target.offsetWidth;
    target.classList.add('report-layout-flag');
    window.setTimeout(() => target.classList.remove('report-layout-flag'), 1800);
  };

  const isAlreadyLatest =
    !isVersionUnavailable &&
    (backTo === `/reports/${pageId}` ||
      (cachedDetail ? version >= cachedDetail.current_version : version <= 1));
  const reportTitle = exportDoc?.cover.title ||
    (!hasError && cachedDetail?.version === version ? resolveLabel(cachedDetail.title_key, cachedDetail.title) : '');

  return (
    <div
      className="report-print-overlay report-theme-light fixed inset-0 z-40 overflow-y-auto bg-bg print:static print:inset-auto print:z-auto print:overflow-visible print:bg-white"
      style={{ colorScheme: 'light' }}
    >

      <div className="sticky top-0 z-10 border-b border-line bg-panel/95 px-4 py-2.5 backdrop-blur md:px-7 print:hidden">
        <div className="mx-auto flex max-w-[1280px] flex-wrap items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2.5">
            <Link to={backTo} state={state} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
              <ArrowLeft size={13} aria-hidden />
              <span>{t('export.backToReport')}</span>
            </Link>
            <Badge tone="neutral">{`v${version}`}</Badge>
            {reportTitle && (
              <span className="hidden max-w-[260px] truncate text-xs font-semibold text-fg sm:inline" title={reportTitle}>
                {reportTitle}
              </span>
            )}
            <span className="hidden text-xs font-medium text-muted md:inline">
              {layout === 'slides' ? t('export.slidesPreviewTitle') : t('export.docPreviewTitle')}
            </span>
          </div>

          {!hasError && (
            <div className="flex flex-wrap items-center gap-2">
              {plan?.partial && <span className="text-xs text-warn">{t('export.partial')}</span>}
              {!!plan?.affected.length && <Tooltip content={plan.affected.map(b => b.key).join(' · ')}>
                <span tabIndex={0} className="text-xs text-warn">{t('export.affected', { count: plan.affected.length })}</span>
              </Tooltip>}
              {layoutIssues.length > 0 && (
                <Tooltip
                  content={
                    <div className="flex flex-col gap-0.5">
                      {layoutIssues.slice(0, 8).map((issue, idx) => (
                        <span key={idx}>{describeIssue(issue)}</span>
                      ))}
                      <span className="mt-1 text-dim">{t('export.layoutCheck.next')}</span>
                    </div>
                  }
                >
                  <Button variant="ghost" onClick={showNextIssue} className="text-warn">
                    <Ruler size={13} aria-hidden />
                    <span>{t('export.layoutCheck.button', { count: layoutIssues.length })}</span>
                  </Button>
                </Tooltip>
              )}
              <Segmented
                label={t('export.layoutLabel')}
                value={layout}
                onChange={next => { if (!preparing) setLayout(next); }}
                options={[
                  { value: 'document', label: t('export.layoutDocument') },
                  { value: 'slides', label: t('export.layoutSlides') },
                ]}
              />
              {layout === 'slides' && <Segmented<TemplateChoice>
                label={t('deck.choose')}
                value={choice}
                onChange={next => { if (!preparing) setChoice(next); }}
                options={[{ value: 'auto', label: t('deck.auto') },
                  ...deckStyles.map(value => {
                    const { background, accent } = selectTemplate(undefined, value).sheets.Cover;
                    return { value, label: <span className="inline-flex items-center gap-1.5">
                      <span aria-hidden="true" className="hidden h-3 w-4 rounded-[2px] border border-line sm:inline-block"
                        style={{ background: '#' + background, boxShadow: 'inset -5px 0 #' + accent }} />
                      {t('deck.' + value)}
                    </span> };
                  })]}
              />}
              {layout === 'slides' && <Tooltip content={t('export.pptxHint')}>
                <Button variant="secondary" disabled={preparing || !exportData || !prerenderedCharts || renderingCharts}
                  onClick={() => void output('pptx')}>
                  {preparing ? <Spinner size={12} /> : <Presentation size={13} aria-hidden />}
                  <span>PPTX</span>
                </Button>
              </Tooltip>}
              <Tooltip content={t('export.wordHint')}>
                <Button
                  variant="secondary"
                  disabled={preparing || !exportQuery.data || downloadingWord}
                  onClick={() => void output('word')}
                >
                  {downloadingWord ? <Spinner size={12} /> : <FileText size={13} aria-hidden />}
                  <span>{t('export.word')}</span>
                </Button>
              </Tooltip>
              <Tooltip content={t(layout === 'slides' ? 'export.htmlHint' : 'export.htmlLightHint')}>
                <Button
                  variant="secondary"
                  disabled={preparing || !exportQuery.data || downloadingHtml}
                  onClick={() => void output('html')}
                >
                  {downloadingHtml ? <Spinner size={12} /> : <FileCode size={13} aria-hidden />}
                  <span>{t('export.html')}</span>
                </Button>
              </Tooltip>
              <Tooltip content={t('export.printHint')}>
                <Button
                  variant="primary"
                  disabled={preparing || !exportData || !prerenderedCharts || renderingCharts}
                  onClick={() => void output('print')}
                >
                  {renderingCharts ? <Spinner size={12} /> : <Printer size={13} aria-hidden />}
                  <span>{t('export.printAction')}</span>
                </Button>
              </Tooltip>
            </div>
          )}
        </div>
      </div>

      <div className="px-4 py-6 md:px-7 print:p-0">
        <div
          ref={stageRef}
          className={cx(
            'report-print-sheet mx-auto print:max-w-none print:rounded-none print:border-0 print:p-0 print:shadow-none',
            hasError
              ? 'max-w-[560px]'
              : layout === 'slides'
                ? 'max-w-[1280px]'
                : 'report-theme-light max-w-[210mm] rounded-[4px] border border-line bg-bg px-[13.5mm] py-[14mm] shadow-modal',
          )}
        >
          {exportQuery.isPending ? (
            <PrintSkeleton label={t('common:loading')} />
          ) : hasError || !exportQuery.data ? (
            <div className="mx-auto max-w-[560px] rounded-[12px] border border-line bg-panel px-6 py-8 shadow-sm">
              <EmptyState
                tone={is404 ? 'neutral' : 'bad'}
                title={
                  isVersionUnavailable
                    ? t('detail.versionUnavailableTitle')
                    : is404
                      ? t('detail.notFoundTitle')
                      : t('export.loadFailed')
                }
                action={
                  <div className="flex flex-wrap items-center justify-center gap-2">
                    {isAlreadyLatest ? (
                      <>
                        <Link to={backTo} state={state} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                          {t('export.backToReport')}
                        </Link>
                        {is404 && (
                          <Link to={{ pathname: '/reports', search: state?.gallerySearch }} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
                            {t('detail.backToGallery')}
                          </Link>
                        )}
                      </>
                    ) : (
                      <Link to={`/reports/${pageId}`} state={state} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                        {t('detail.backToLatest')}
                      </Link>
                    )}
                    {!is404 && (
                      <Button size="sm" variant="primary" onClick={() => void exportQuery.refetch()}>
                        {t('gallery.retry')}
                      </Button>
                    )}
                  </div>
                }
              >
                {isVersionUnavailable
                  ? t('detail.versionUnavailableHint')
                  : is404
                    ? t('detail.notFoundHint')
                    : describeError(exportQuery.error, t('gallery.loadFailedHint'))}
              </EmptyState>
            </div>
          ) : (
            docI18n && <ReportExportDocument
              i18n={docI18n}
              data={exportQuery.data}
              layout={layout}
              presentation={presentation}
              theme="light"
              prerenderedCharts={prerenderedCharts}
              slideScale={layout === 'slides' ? slideScale : undefined}
            />
          )}
        </div>
      </div>
    </div>
  );
}
