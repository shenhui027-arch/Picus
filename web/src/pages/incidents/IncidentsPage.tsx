import { useRef } from 'react';
import { Navigate, Route, Routes } from 'react-router';
import { lazyRetry } from '../../app/ErrorBoundary';
import { IncidentListPage } from './IncidentListPage';

const IncidentDetailPage = lazyRetry(async () => ({ default: (await import('./IncidentDetailPage')).IncidentDetailPage }));

export function IncidentsPage() {
  const returnGroup = useRef<number | null>(null);
  return (
    <Routes>
      <Route index element={<IncidentListPage returnGroup={returnGroup} />} />
      <Route path=":id" element={<IncidentDetailPage />} />
      <Route path="*" element={<Navigate to="/incidents" replace />} />
    </Routes>
  );
}
