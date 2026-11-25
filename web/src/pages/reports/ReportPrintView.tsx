import { useQueryClient } from '@tanstack/react-query';
import { ArrowLeft, FileCode, FileText, Printer } from 'lucide-react';
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ApiError } from '../../lib/api';
import { Badge, Button, buttonClass, EmptyState, Spinner, ToggleChips, toast } from '../../ui';
import { cx } from '../../ui/cx';
import { describeError, useVersionExport } from './api';
import { localizeSnapshotBlocks } from './blocks/PageView';
import type { PrerenderedChart } from './blocks/chart/ssrChart';
import { downloadOfflineHtml } from './exportHtml';
import { cleanReportConclusion, usePageLabels } from './labels';
import { coverPreviewChartSize, coverPreviewKey, paginateSlides, slideChartSize } from './paginateSlides';
import { ReportExportDocument } from './ReportExportDocument';
import type { ResolvedBlock } from './types';

function PrintSkeleton() {
  return (
    <div className="space-y-4 animate-pulse motion-reduce:animate-none">
      <div className="h-24 rounded-[10px] border border-panel-2 bg-panel" />
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        {Array.from({ length: 4 }).map((_, idx) => (
          <div key={idx} className="h-16 rounded-[10px] border border-panel-2 bg-panel" />
        ))}
      </div>
      <div className="h-64 rounded-[10px] border border-panel-2 bg-panel" />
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
  const { t } = useTranslation('reports');
  const { resolveLabel, resolveSliceLabel } = usePageLabels();
  const queryClient = useQueryClient();
  const exportQuery = useVersionExport(pageId, version);
  const [layout, setLayout] = useState<'slides' | 'document'>(initialLayout);
  const [downloadingHtml, setDownloadingHtml] = useState(false);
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
  const slideChartPlan = useMemo(() => {
    const sizes = new Map<string, { width: number; height?: number }>();
    const extraCharts: { key: string; block: ResolvedBlock; width: number; height?: number; compact?: boolean }[] = [];
    if (!exportData || layout !== 'slides') return { sizes, extraCharts };
    const localized = localizeSnapshotBlocks(
      exportData.snapshot.blocks ?? [],
      exportData.snapshot.warnings,
      resolveLabel,
      t,
    );
    const title =
      resolveLabel(exportData.snapshot.header.title_key, exportData.snapshot.header.title) ||
      t('detail.loadingTitle', { id: exportData.id });
    const slides = paginateSlides(exportData.snapshot, localized, {
      title,
      titleFallback: t('detail.loadingTitle', { id: exportData.id }),
      appendixTitle: t('export.appendixTitle'),
      partLabel: (part, total) => t('export.partOfTotal', { part, total }),
      cleanText: raw => cleanReportConclusion(raw, exportData.snapshot.warnings),
      resolveLabel,
      defaultBlockTitle: block =>
        block.title || t(`blocks.defaultTitle.${block.type}`, { defaultValue: block.type }),
    });
    const coverPreview = slides[0]?.cover?.previewBlock;
    if (coverPreview?.type === 'chart') {
      const size = coverPreviewChartSize(slides[0].blocks.length > 0);
      extraCharts.push({
        key: coverPreviewKey(coverPreview.key),
        block: coverPreview,
        width: size.width,
        height: size.height,
        compact: true,
      });
    }
    for (const slide of slides) {
      slide.blocks.forEach((block, idx) => {
        if (block.type === 'chart') {
          sizes.set(block.key, slideChartSize(slide, idx));
        }
      });
    }
    return { sizes, extraCharts };
  }, [exportData, layout, resolveLabel, t]);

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
          resolveSliceLabel,
          sizeForBlock: block =>
            layout === 'slides'
              ? slideChartPlan.sizes.get(block.key) ?? { width: 1120, height: 360 }
              : block.width === 'half'
                ? { width: 320, height: 196 }
                : { width: 660, height: 250 },
          extraCharts: slideChartPlan.extraCharts,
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
  }, [slideChartPlan, exportData, layout, resolveLabel, resolveSliceLabel, t]);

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

  const isVersionUnavailable =
    exportQuery.error instanceof ApiError && exportQuery.error.code === 'pages.version_unavailable';
  const is404 = exportQuery.error instanceof ApiError && exportQuery.error.status === 404;

  return (
    <div className="report-print-overlay fixed inset-0 z-40 overflow-y-auto bg-bg print:static print:inset-auto print:z-auto print:overflow-visible print:bg-white">
      {layout === 'slides' && <style>{'@page { size: 1280px 720px; margin: 0; }'}</style>}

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
            <ToggleChips
              single
              aria-label={t('export.layoutLabel')}
              value={[layout]}
              onChange={vals => {
                const next = vals[0] as 'slides' | 'document' | undefined;
                if (next) setLayout(next);
              }}
              options={[
                { value: 'document', label: t('export.layoutDocument') },
                { value: 'slides', label: t('export.layoutSlides') },
              ]}
            />
            <span className="hidden text-xs text-dim xl:inline">{t('export.printHint')}</span>
            <Button
              size="sm"
              variant="secondary"
              disabled
              title={t('export.wordHint')}
            >
              <FileText size={13} aria-hidden />
              <span>{t('export.word')}</span>
            </Button>
            <Button
              size="sm"
              variant="secondary"
              disabled={!exportQuery.data || downloadingHtml}
              title={t('export.htmlLightHint')}
              onClick={() => void handleDownloadHtml()}
            >
              {downloadingHtml ? <Spinner size={12} /> : <FileCode size={13} aria-hidden />}
              <span>{t('export.html')}</span>
            </Button>
            <Button
              size="sm"
              variant="primary"
              disabled={!exportQuery.data || renderingCharts}
              onClick={() => window.print()}
            >
              {renderingCharts ? <Spinner size={12} /> : <Printer size={13} aria-hidden />}
              <span>{t('export.printAction')}</span>
            </Button>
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
            <PrintSkeleton />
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
