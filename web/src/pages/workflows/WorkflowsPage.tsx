import { Navigate, Route, Routes } from 'react-router';
import { EditorPage } from './Editor';
import { ListPage } from './ListPage';
import { RunPage } from './RunView';

/** Workflows: the list, the editor of one workflow, and one of its runs. */
export function WorkflowsPage() {
  return (
    <Routes>
      <Route index element={<ListPage />} />
      <Route path="new" element={<EditorPage />} />
      <Route path=":id" element={<EditorPage />} />
      <Route path=":id/runs/:runId" element={<RunPage />} />
      <Route path="*" element={<Navigate to="/workflows" replace />} />
    </Routes>
  );
}
