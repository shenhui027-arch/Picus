import { Navigate, Route, Routes } from 'react-router';
import { SkillDetailPage } from './SkillDetailPage';
import { SkillEditPage } from './SkillEditPage';
import { SkillListPage } from './SkillListPage';

export function SkillsPage() {
  return (
    <Routes>
      <Route index element={<SkillListPage />} />
      <Route path="new" element={<SkillEditPage />} />
      <Route path=":id" element={<SkillDetailPage />} />
      <Route path=":id/edit" element={<SkillEditPage />} />
      <Route path="*" element={<Navigate to="/skills" replace />} />
    </Routes>
  );
}
