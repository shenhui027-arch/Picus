import { Navigate, Route, Routes } from 'react-router';
import { CodePage } from './CodePage';
import { DocumentPage } from './DocumentPage';
import { KnowledgeListPage } from './KnowledgeListPage';
import { ReposPage } from './ReposPage';

/** The knowledge base: the document list, the full text of one document, the code repositories, and a repository's code at a version. */
export function KnowledgePage() {
  return (
    <Routes>
      <Route index element={<KnowledgeListPage />} />
      <Route path="documents/:id" element={<DocumentPage />} />
      <Route path="repos" element={<ReposPage />} />
      <Route path="repos/:id/code" element={<CodePage />} />
      <Route path="*" element={<Navigate to="/knowledge" replace />} />
    </Routes>
  );
}
