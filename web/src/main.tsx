import './i18n';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { lazy, StrictMode, Suspense } from 'react';
import { useTranslation } from 'react-i18next';
import { createRoot } from 'react-dom/client';
import { createBrowserRouter, Navigate, Route, RouterProvider, Routes } from 'react-router';
import { AppShell } from './app/AppShell';
import { allNavItems } from './app/nav';
import { isPasswordChangeRequired } from './lib/api';
import { followPasswordChangeRequired, usePasswordPromptSkipped, useMe } from './lib/session';
import { isBuilt, pages } from './app/pages';
import { ComingPage } from './pages/ComingPage';
import { PasswordPrompt } from './pages/account/PasswordPrompt';
import { LoginPage } from './pages/login/LoginPage';
import { Toaster, TooltipProvider } from './ui';
import './styles.css';

// Retrying a call refused until the password is changed only delays the change page; anything else keeps React Query's three retries.
const queryClient = new QueryClient({
  defaultOptions: { queries: { retry: (failures, error) => !isPasswordChangeRequired(error) && failures < 3 } },
});
followPasswordChangeRequired(queryClient);

// The component gallery is a development aid; the condition is a compile-time constant, so production builds drop the import.
const Gallery = import.meta.env.DEV ? lazy(() => import('./ui/Gallery').then(module => ({ default: module.Gallery }))) : null;

function App() {
  const { t } = useTranslation();
  const me = useMe();
  const [promptSkipped, skipPrompt] = usePasswordPromptSkipped();
  if (me.isPending) return <p role="status" className="grid h-full place-items-center text-[13px] text-muted">{t('loading')}</p>;
  if (me.isError) return <p role="alert" className="grid h-full place-items-center text-[13px] text-bad">{me.error.message}</p>;
  if (!me.data) return <LoginPage />;
  if (me.data.must_change_password) return <PasswordPrompt required />;
  if (me.data.initial_password && !promptSkipped) return <PasswordPrompt onSkip={skipPrompt} />;
  return (
    <Routes>
      <Route element={<AppShell user={me.data} />}>
        {Object.entries(pages).map(([path, Page]) => (
          <Route key={path} path={path} element={<Suspense fallback={<p role="status" className="px-7 py-5 text-[13px] text-muted">{t('loading')}</p>}><Page /></Suspense>} />
        ))}
        {allNavItems.filter(item => !isBuilt(item.path)).map(item => (
          <Route key={item.path} path={item.path} element={<ComingPage item={item} />} />
        ))}
        {Gallery && <Route path="__ui" element={<Suspense fallback={null}><Gallery /></Suspense>} />}
        <Route path="*" element={<Navigate to="/" replace />} />
      </Route>
    </Routes>
  );
}

// A data router, so a page with unsaved edits can hold any move away (links, navigate(), back and forward): see lib/leave.ts.
const router = createBrowserRouter([{
  path: '*',
  element: (
    // Until the first translations arrive there is no text to show, so the fallback is blank.
    <Suspense fallback={<div role="status" className="h-full" />}>
      <TooltipProvider>
        <App />
      </TooltipProvider>
      <Toaster />
    </Suspense>
  ),
}]);

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  </StrictMode>,
);
