import { Navigate, Route, Routes } from 'react-router';
import { ChangeRunDetailPage } from './ChangeRunDetailPage';
import { ChangeSkillDetailPage } from './ChangeSkillDetailPage';
import { ChangeSkillListPage } from './ChangeSkillListPage';

export function ChangeSkillsPage() {
  return (
    <Routes>
      <Route index element={<ChangeSkillListPage />} />
      <Route path="runs" element={<ChangeSkillListPage defaultView="runs" />} />
      <Route path="runs/:id" element={<ChangeRunDetailPage />} />
      <Route path=":id" element={<ChangeSkillDetailPage />} />
      <Route path="*" element={<Navigate to="/change-skills" replace />} />
    </Routes>
  );
}
