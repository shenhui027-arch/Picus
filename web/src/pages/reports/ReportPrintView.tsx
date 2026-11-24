import { useQueryClient } from '@tanstack/react-query';
import { ArrowLeft, FileCode, Printer } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ApiError } from '../../lib/api';
import { Badge, Button, buttonClass, EmptyState, Spinner, toast } from '../../ui';
import { describeError, useVersionExport } from './api';
import { downloadOfflineHtml } from './exportHtml';
import { ReportExportDocument } from './ReportExportDocument';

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
}: {
  pageId: number;
  version: number;
  backTo: string;
}) {
  const { t } = useTranslation('reports');
  const queryClient = useQueryClient();
  const exportQuery = useVersionExport(pageId, version);
  const [downloadingHtml, setDownloadingHtml] = useState(false);

  const handleDownloadHtml = async () => {
    if (!exportQuery.data || downloadingHtml) return;
    setDownloadingHtml(true);
    try {
      await downloadOfflineHtml(exportQuery.data, queryClient);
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
      <div className="sticky top-0 z-10 border-b border-line bg-panel/95 px-4 py-2.5 backdrop-blur md:px-7 print:hidden">
        <div className="mx-auto flex max-w-[960px] flex-wrap items-center justify-between gap-2">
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

          <div className="flex items-center gap-2">
            <span className="hidden text-xs text-dim md:inline">{t('export.printHint')}</span>
            <Button
              size="sm"
              variant="secondary"
              disabled={!exportQuery.data || downloadingHtml}
              onClick={() => void handleDownloadHtml()}
            >
              {downloadingHtml ? <Spinner size={12} /> : <FileCode size={13} aria-hidden />}
              <span>{t('export.html')}</span>
            </Button>
            <Button
              size="sm"
              variant="primary"
              disabled={!exportQuery.data}
              onClick={() => window.print()}
            >
              <Printer size={13} aria-hidden />
              <span>{t('export.printAction')}</span>
            </Button>
          </div>
        </div>
      </div>

      <div className="px-4 py-6 md:px-7 print:p-0">
        <div className="report-print-sheet mx-auto max-w-[960px] rounded-[12px] border border-line bg-bg p-5 shadow-2xl shadow-black/50 sm:p-8 print:max-w-none print:rounded-none print:border-0 print:p-0 print:shadow-none">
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
            <ReportExportDocument data={exportQuery.data} />
          )}
        </div>
      </div>
    </div>
  );
}
