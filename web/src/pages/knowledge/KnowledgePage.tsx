import { Navigate, Route, Routes } from 'react-router';
import { DocumentPage } from './DocumentPage';
import { KnowledgeListPage } from './KnowledgeListPage';
import { ReposPage } from './ReposPage';

/** The knowledge base: the document list, the full text of one document, and the code repositories it indexes. */
export function KnowledgePage() {
  return (
    <Routes>
      <Route index element={<KnowledgeListPage />} />
      <Route path="documents/:id" element={<DocumentPage />} />
      <Route path="repos" element={<ReposPage />} />
      <Route path="*" element={<Navigate to="/knowledge" replace />} />
    </Routes>
  );
}
