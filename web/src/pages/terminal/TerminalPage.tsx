import { Navigate, Route, Routes } from 'react-router';
import { OpenPage } from './OpenPage';
import { ReplayPage } from './ReplayPage';
import { SessionsPage } from './SessionsPage';

/** Remote terminals: the session list, a live terminal for an approved request, and the replay of a finished session. */
export function TerminalPage() {
  return (
    <Routes>
      <Route index element={<SessionsPage />} />
      <Route path="open/:requestId" element={<OpenPage />} />
      <Route path="sessions/:id" element={<ReplayPage />} />
      <Route path="*" element={<Navigate to="/terminal" replace />} />
    </Routes>
  );
}
