import { Navigate, Route, Routes } from 'react-router';
import { lazyRetry } from '../../app/ErrorBoundary';
import { ReportsGalleryPage } from './ReportsGalleryPage';

const ReportDetailPage = lazyRetry(async () => ({ default: (await import('./ReportDetailPage')).ReportDetailPage }));
const ReportDiffPage = lazyRetry(async () => ({ default: (await import('./ReportDiffPage')).ReportDiffPage }));

export function ReportsPage() {
  return (
    <Routes>
      <Route index element={<ReportsGalleryPage />} />
      <Route path=":id" element={<ReportDetailPage />} />
      <Route path=":id/diff" element={<ReportDiffPage />} />
      <Route path=":id/v/:version" element={<ReportDetailPage />} />
      <Route path="*" element={<Navigate to="/reports" replace />} />
    </Routes>
  );
}
