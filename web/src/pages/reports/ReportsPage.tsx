import { Navigate, Route, Routes } from 'react-router';
import { ReportDetailPage } from './ReportDetailPage';
import { ReportDiffPage } from './ReportDiffPage';
import { ReportsGalleryPage } from './ReportsGalleryPage';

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
