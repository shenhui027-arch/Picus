import { Suspense } from 'react';
import { useTranslation } from 'react-i18next';
import { Navigate, Route, Routes, useParams, useSearchParams } from 'react-router';
import { lazyRetry } from '../../app/ErrorBoundary';
import { Page, SkeletonRows } from '../../ui';
import { usePageDetail, useVersionExport } from './api';
import { useGalleryQuery } from './galleryQuery';

const ReportsGalleryPage = lazyRetry(async () => ({ default: (await import('./ReportsGalleryPage')).ReportsGalleryPage }));
const ReportDetailPage = lazyRetry(async () => ({ default: (await import('./ReportDetailPage')).ReportDetailPage }));
const ReportPrintView = lazyRetry(async () => ({ default: (await import('./ReportPrintView')).ReportPrintView }));
const ReportDiffPage = lazyRetry(async () => ({ default: (await import('./ReportDiffPage')).ReportDiffPage }));

function Loading() {
  const { t } = useTranslation();
  return <Page><SkeletonRows rows={5} label={t('loading')} /></Page>;
}

function GalleryRoute() {
  const gallery = useGalleryQuery();
  return <Suspense fallback={<Loading />}><ReportsGalleryPage {...gallery} /></Suspense>;
}

function positiveId(raw?: string) {
  const n = Number.parseInt(raw ?? '', 10);
  return Number.isFinite(n) && n > 0 ? n : null;
}

function DetailRoute() {
  const { id, version } = useParams();
  const [params] = useSearchParams();
  const pageId = positiveId(id);
  const versionNum = positiveId(version);
  const print = params.get('print') === '1';
  // Keep the queries above Suspense so the request starts while the route chunk downloads.
  const detail = usePageDetail(pageId, versionNum, !print || versionNum === null);
  const printVersion = versionNum ?? detail.data?.version ?? null;
  const exportQuery = useVersionExport(pageId, printVersion, print);
  useTranslation(['investigate', 'toolsets'], { useSuspense: false });
  return (
    <Suspense fallback={<Loading />}>
      {print && pageId && printVersion ? (
        <ReportPrintView
          pageId={pageId}
          version={printVersion}
          exportQuery={exportQuery}
          backTo={versionNum ? `/reports/${pageId}/v/${versionNum}` : `/reports/${pageId}`}
          initialLayout={params.get('layout') === 'document' ? 'document' : 'slides'}
        />
      ) : print && pageId && detail.isPending ? <Loading /> : (
        <ReportDetailPage pageId={pageId} versionNum={versionNum} detail={detail} />
      )}
    </Suspense>
  );
}

export function ReportsPage() {
  useTranslation('reports', { useSuspense: false });
  return (
    <Routes>
      <Route index element={<GalleryRoute />} />
      <Route path=":id" element={<DetailRoute />} />
      <Route path=":id/diff" element={<ReportDiffPage />} />
      <Route path=":id/v/:version" element={<DetailRoute />} />
      <Route path="*" element={<Navigate to="/reports" replace />} />
    </Routes>
  );
}
