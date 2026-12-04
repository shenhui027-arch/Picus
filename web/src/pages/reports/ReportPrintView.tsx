import { useQueryClient } from '@tanstack/react-query';
import { ArrowLeft, FileCode, FileText, Printer } from 'lucide-react';
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ApiError } from '../../lib/api';
import { Badge, Button, buttonClass, EmptyState, Segmented, Spinner, Tooltip, toast } from '../../ui';
import { cx } from '../../ui/cx';
import { describeError, useVersionExport } from './api';
import { localizeSnapshotBlocks } from './blocks/PageView';
import type { PrerenderedChart } from './blocks/chart/ssrChart';
import { downloadOfflineHtml } from './exportHtml';
import { usePageLabels } from './labels';
import { buildDeck } from './reportDeck';
import { buildVersionExportDoc } from './reportDoc';
import { ReportExportDocument } from './ReportExportDocument';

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
  const queryClient = useQueryClient();
  const exportQuery = useVersionExport(pageId, version);
  const [layout, setLayout] = useState<'slides' | 'document'>(initialLayout);
  const [downloadingHtml, setDownloadingHtml] = useState(false);
  const [downloadingWord, setDownloadingWord] = useState(false);
  const [prerenderedCharts, setPrerenderedCharts] = useState<Map<string, PrerenderedChart> | undefined>(undefined);
  const [renderingCharts, setRenderingCharts] = useState(false);
  const stageRef = useRef<HTMLDivElement | null>(null);
  const [slideScale, setSlideScale] = useState(1);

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
  const deckChartSizes = useMemo(() => {
    const sizes = new Map<string, { width: number; height?: number }>();
    if (!exportData || layout !== 'slides') return sizes;
    const lang = exportData.language || i18n.resolvedLanguage || i18n.language || 'zh-CN';
    const doc = buildVersionExportDoc(exportData, lang);
    const deck = buildDeck(doc, lang, exportData.timezone);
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
  }, [exportData, i18n.language, i18n.resolvedLanguage, layout]);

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
          timezone: exportData.timezone,
          language: exportData.language || i18n.resolvedLanguage || i18n.language,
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
  }, [deckChartSizes, exportData, i18n.language, i18n.resolvedLanguage, layout, resolveLabel, resolveSliceLabel, t]);

  const handleDownloadHtml = async () => {
    if (!exportQuery.data || downloadingHtml) return;
    setDownloadingHtml(true);
    try {
      await downloadOfflineHtml(exportQuery.data, queryClient, { theme: 'light', layout: 'document' });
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

  const isVersionUnavailable =
    exportQuery.error instanceof ApiError && exportQuery.error.code === 'pages.version_unavailable';
  const is404 = exportQuery.error instanceof ApiError && exportQuery.error.status === 404;

  return (
    <div className="report-print-overlay fixed inset-0 z-40 overflow-y-auto bg-bg print:static print:inset-auto print:z-auto print:overflow-visible print:bg-white">

      <div className="sticky top-0 z-10 border-b border-line bg-panel/95 px-4 py-2.5 backdrop-blur md:px-7 print:hidden">
        <div className="mx-auto flex max-w-[1280px] flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2.5">
            <Link to={backTo} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
              <ArrowLeft size={13} aria-hidden />
              <span>{t('export.backToReport')}</span>
            </Link>
            <Badge tone="neutral">{`v${version}`}</Badge>
            <span className="hidden text-xs font-medium text-muted sm:inline">
              {t('export.printTitle')}
            </span>
          </div>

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
        </div>
      </div>

      <div className="px-4 py-6 md:px-7 print:p-0">
        <div
          ref={stageRef}
          className={cx(
            'report-print-sheet mx-auto print:max-w-none print:rounded-none print:border-0 print:p-0 print:shadow-none',
            layout === 'slides'
              ? 'max-w-[1280px]'
              : 'report-theme-light max-w-[210mm] rounded-[4px] border border-line bg-white px-7 py-8 shadow-2xl shadow-black/25 sm:px-12 sm:py-10',
          )}
        >
          {exportQuery.isPending ? (
            <PrintSkeleton label={t('common:loading')} />
          ) : exportQuery.isError || !exportQuery.data ? (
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
                <div className="flex flex-wrap items-center gap-2">
                  <Link to={`/reports/${pageId}`} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                    {t('detail.backToLatest')}
                  </Link>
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
                : describeError(exportQuery.error, t('detail.notFoundHint'))}
            </EmptyState>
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
