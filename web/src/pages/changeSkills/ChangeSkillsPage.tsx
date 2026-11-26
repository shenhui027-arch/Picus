import { Navigate, Route, Routes } from 'react-router';
import { ChangeSkillDetailPage } from './ChangeSkillDetailPage';
import { ChangeSkillListPage } from './ChangeSkillListPage';

export function ChangeSkillsPage() {
  return (
    <Routes>
      <Route index element={<ChangeSkillListPage />} />
      <Route path=":id" element={<ChangeSkillDetailPage />} />
      <Route path="*" element={<Navigate to="/change-skills" replace />} />
    </Routes>
  );
}
