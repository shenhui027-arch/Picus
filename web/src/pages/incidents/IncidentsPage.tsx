import { Navigate, Route, Routes } from 'react-router';
import { IncidentDetailPage } from './IncidentDetailPage';
import { IncidentListPage } from './IncidentListPage';

export function IncidentsPage() {
  return (
    <Routes>
      <Route index element={<IncidentListPage />} />
      <Route path=":id" element={<IncidentDetailPage />} />
      <Route path="*" element={<Navigate to="/incidents" replace />} />
    </Routes>
  );
}
