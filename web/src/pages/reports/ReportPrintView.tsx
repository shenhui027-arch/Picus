import { useQueryClient } from '@tanstack/react-query';
import { ArrowLeft, FileCode, FileText, Printer } from 'lucide-react';
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ApiError } from '../../lib/api';
import { useTimezone } from '../../lib/session';
import { Badge, Button, buttonClass, EmptyState, Segmented, Spinner, Tooltip, toast } from '../../ui';
import { cx } from '../../ui/cx';
import { describeError, useVersionExport } from './api';
import { localizeSnapshotBlocks } from './blocks/PageView';
import type { PrerenderedChart } from './blocks/chart/ssrChart';
import { downloadOfflineHtml } from './exportHtml';
import { usePageLabels } from './labels';
import { buildDeck } from './reportDeck';
import { buildVersionExportDoc, resolveExportTimezone } from './reportDoc';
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
  backTo,
  initialLayout = 'slides',
}: {
  pageId: number;
  version: number;
  backTo: string;
  initialLayout?: 'slides' | 'document';
}) {
  const { t, i18n } = useTranslation('reports');
  const { resolveLabel, resolveSliceLabel } = usePageLabels();
  const siteTz = useTimezone();
  const queryClient = useQueryClient();
  const exportQuery = useVersionExport(pageId, version);
  const [layout, setLayout] = useState<'slides' | 'document'>(initialLayout);
  const [downloadingHtml, setDownloadingHtml] = useState(false);
  const [downloadingWord, setDownloadingWord] = useState(false);
  const [prerenderedCharts, setPrerenderedCharts] = useState<Map<string, PrerenderedChart> | undefined>(undefined);
  const [renderingCharts, setRenderingCharts] = useState(false);
  const stageRef = useRef<HTMLDivElement | null>(null);
  const [slideScale, setSlideScale] = useState(1);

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
      if (avail > 0) setSlideScale(Math.min(1, avail / 1280));
    };
    update();
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(update);
    ro.observe(el);
    return () => ro.disconnect();
  }, [layout]);

  const exportData = exportQuery.data;
  const lang = exportData?.language || i18n.resolvedLanguage || i18n.language || 'zh-CN';
  const effectiveTz = exportData
    ? resolveExportTimezone(exportData.timezone, exportData.snapshot.timezone, siteTz)
    : siteTz;

  const exportDoc = useMemo(
    () => (exportData ? buildVersionExportDoc(exportData, lang, undefined, siteTz) : null),
    [exportData, lang, siteTz],
  );

  const deckChartSizes = useMemo(() => {
    const sizes = new Map<string, { width: number; height?: number }>();
    if (!exportDoc || layout !== 'slides') return sizes;
    const deck = buildDeck(exportDoc, lang, effectiveTz);
    for (const page of deck.pages) {
      if (page.kind !== 'figure') continue;
      const isPair = page.figures.length >= 2;
      const size = isPair
        ? { width: 556, height: 310 }
        : page.notes.length > 0
          ? { width: 760, height: 360 }
          : { width: 1120, height: 380 };
      for (const fig of page.figures) {
        if (fig.block.type === 'chart') {
          sizes.set(fig.block.key, size);
        }
      }
    }
    return sizes;
  }, [effectiveTz, exportDoc, lang, layout]);

  useEffect(() => {
    if (!exportData) {
      setPrerenderedCharts(undefined);
      return;
    }
    let cancelled = false;
    setRenderingCharts(true);
    const localized = localizeSnapshotBlocks(
      exportData.snapshot.blocks ?? [],
      exportData.snapshot.warnings,
      resolveLabel,
      t,
    );
    const chartMode = layout === 'slides' ? 'slide-16x9' : 'print-a4';
    void import('./blocks/chart/ssrChart')
      .then(({ prerenderSnapshotCharts }) =>
        prerenderSnapshotCharts(localized, {
          theme: 'light',
          mode: chartMode,
          timezone: effectiveTz,
          language: lang,
          resolveSliceLabel,
          sizeForBlock: block =>
            layout === 'slides'
              ? deckChartSizes.get(block.key) ?? { width: 1120, height: 380 }
              : block.width === 'half'
                ? { width: 320, height: 196 }
                : { width: 660, height: 250 },
        }),
      )
      .then(map => {
        if (!cancelled) setPrerenderedCharts(map);
      })
      .catch(() => {
        if (!cancelled) setPrerenderedCharts(new Map());
      })
      .finally(() => {
        if (!cancelled) setRenderingCharts(false);
      });
    return () => {
      cancelled = true;
    };
  }, [deckChartSizes, effectiveTz, exportData, lang, layout, resolveLabel, resolveSliceLabel, t]);

  const handleDownloadHtml = async () => {
    if (!exportQuery.data || downloadingHtml) return;
    setDownloadingHtml(true);
    try {
      await downloadOfflineHtml(exportQuery.data, queryClient, { theme: 'light', layout });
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
  const isAlreadyLatest =
    !isVersionUnavailable &&
    (backTo === `/reports/${pageId}` ||
      (cachedDetail ? version >= cachedDetail.current_version : version <= 1));
  const reportTitle =
    exportDoc?.cover.title ||
    (cachedDetail ? resolveLabel(cachedDetail.title_key, cachedDetail.title) : '');

  return (
    <div
      className="report-print-overlay report-theme-light fixed inset-0 z-40 overflow-y-auto bg-white print:static print:inset-auto print:z-auto print:overflow-visible print:bg-white"
      style={{ colorScheme: 'light' }}
    >

      <div className="sticky top-0 z-10 border-b border-line bg-panel/95 px-4 py-2.5 backdrop-blur md:px-7 print:hidden">
        <div className="mx-auto flex max-w-[1280px] flex-wrap items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2.5">
            <Link to={backTo} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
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
              <Segmented
                label={t('export.layoutLabel')}
                value={layout}
                onChange={setLayout}
                options={[
                  { value: 'document', label: t('export.layoutDocument') },
                  { value: 'slides', label: t('export.layoutSlides') },
                ]}
              />
              <Tooltip content={t('export.wordHint')}>
                <Button
                  variant="secondary"
                  disabled={!exportQuery.data || downloadingWord}
                  onClick={() => void handleDownloadWord()}
                >
                  {downloadingWord ? <Spinner size={12} /> : <FileText size={13} aria-hidden />}
                  <span>{t('export.word')}</span>
                </Button>
              </Tooltip>
              <Tooltip content={t('export.htmlLightHint')}>
                <Button
                  variant="secondary"
                  disabled={!exportQuery.data || downloadingHtml}
                  onClick={() => void handleDownloadHtml()}
                >
                  {downloadingHtml ? <Spinner size={12} /> : <FileCode size={13} aria-hidden />}
                  <span>{t('export.html')}</span>
                </Button>
              </Tooltip>
              <Tooltip content={t('export.printHint')}>
                <Button
                  variant="primary"
                  disabled={!exportQuery.data || renderingCharts}
                  onClick={() => window.print()}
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
                : 'report-theme-light max-w-[210mm] rounded-[4px] border border-line bg-white px-7 py-8 shadow-2xl shadow-black/25 sm:px-12 sm:py-10',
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
                        <Link to={backTo} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                          {t('export.backToReport')}
                        </Link>
                        {is404 && (
                          <Link to="/reports" className={buttonClass({ variant: 'ghost', size: 'sm' })}>
                            {t('detail.backToGallery')}
                          </Link>
                        )}
                      </>
                    ) : (
                      <Link to={`/reports/${pageId}`} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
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
            <ReportExportDocument
              data={exportQuery.data}
              layout={layout}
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
