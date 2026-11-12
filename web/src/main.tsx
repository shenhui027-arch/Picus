import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { StrictMode, Suspense } from 'react';
import { createRoot } from 'react-dom/client';
import { BrowserRouter, Navigate, Route, Routes } from 'react-router';
import { AppShell } from './app/AppShell';
import { allNavItems } from './app/nav';
import { useMe } from './lib/session';
import { isBuilt, pages } from './app/pages';
import { ComingPage } from './pages/ComingPage';
import { LoginPage } from './pages/LoginPage';
import './styles.css';

const queryClient = new QueryClient();

function App() {
  const me = useMe();
  if (me.isPending) return <p role="status" className="grid h-full place-items-center text-[13px] text-muted">正在载入</p>;
  if (me.isError) return <p role="alert" className="grid h-full place-items-center text-[13px] text-bad">{me.error.message}</p>;
  if (!me.data) return <LoginPage />;
  return (
    <Routes>
      <Route element={<AppShell user={me.data} />}>
        {Object.entries(pages).map(([path, Page]) => (
          <Route key={path} path={path} element={<Suspense fallback={<p role="status" className="px-7 py-5 text-[13px] text-muted">正在载入</p>}><Page /></Suspense>} />
        ))}
        {allNavItems.filter(item => !isBuilt(item.path)).map(item => (
          <Route key={item.path} path={item.path} element={<ComingPage item={item} />} />
        ))}
        <Route path="*" element={<Navigate to="/" replace />} />
      </Route>
    </Routes>
  );
}

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <App />
      </BrowserRouter>
    </QueryClientProvider>
  </StrictMode>,
);
