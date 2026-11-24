import { Navigate, Route, Routes, useLocation, useSearchParams } from 'react-router';
import { CodePage } from './CodePage';
import { DocsPage } from './DocsPage';
import { DocumentPage } from './DocumentPage';
import { KnowledgeListPage } from './KnowledgeListPage';
import { ReposPage } from './ReposPage';

function KnowledgeHub() {
  const [params] = useSearchParams();
  const tab = params.get('tab');
  if (tab === 'search') return <DocsPage />;
  if (tab === 'repos') return <ReposPage />;
  return <KnowledgeListPage />;
}

function ReposCompatRedirect() {
  const { search, hash } = useLocation();
  const next = new URLSearchParams(search);
  next.set('tab', 'repos');
  return <Navigate to={{ pathname: '/knowledge', search: `?${next.toString()}`, hash }} replace />;
}

/** The knowledge center: documents, full-text/semantic search, and code repositories under one hub. */
export function KnowledgePage() {
  return (
    <Routes>
      <Route index element={<KnowledgeHub />} />
      <Route path="documents/:id" element={<DocumentPage />} />
      <Route path="repos" element={<ReposCompatRedirect />} />
      <Route path="repos/:id/code" element={<CodePage />} />
      <Route path="*" element={<Navigate to="/knowledge" replace />} />
    </Routes>
  );
}
