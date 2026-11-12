import { Navigate, Route, Routes } from 'react-router';
import { DocumentPage } from './DocumentPage';
import { KnowledgeListPage } from './KnowledgeListPage';

/** The knowledge base: the document list, and the full text of one document under it. */
export function KnowledgePage() {
  return (
    <Routes>
      <Route index element={<KnowledgeListPage />} />
      <Route path="documents/:id" element={<DocumentPage />} />
      <Route path="*" element={<Navigate to="/knowledge" replace />} />
    </Routes>
  );
}
