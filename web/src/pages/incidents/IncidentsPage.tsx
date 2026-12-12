import { useRef } from 'react';
import { Navigate, Route, Routes } from 'react-router';
import { lazyRetry } from '../../app/ErrorBoundary';

const IncidentListPage = lazyRetry(async () => ({ default: (await import('./IncidentListPage')).IncidentListPage }));
const IncidentDetailPage = lazyRetry(async () => ({ default: (await import('./IncidentDetailPage')).IncidentDetailPage }));

export function IncidentsPage() {
  const returnRow = useRef<string | null>(null);
  return (
    <Routes>
      <Route index element={<IncidentListPage returnRow={returnRow} />} />
      <Route path=":id" element={<IncidentDetailPage />} />
      <Route path="*" element={<Navigate to="/incidents" replace />} />
    </Routes>
  );
}
