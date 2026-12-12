import { Navigate, Route, Routes } from 'react-router';
import { lazyRetry } from '../../app/ErrorBoundary';
import { IncidentListPage } from './IncidentListPage';

const IncidentDetailPage = lazyRetry(() => import('./IncidentDetailPage').then(m => ({ default: m.IncidentDetailPage })));

export function IncidentsPage() {
  return (
    <Routes>
      <Route index element={<IncidentListPage />} />
      <Route path=":id" element={<IncidentDetailPage />} />
      <Route path="*" element={<Navigate to="/incidents" replace />} />
    </Routes>
  );
}
