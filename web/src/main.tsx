import './i18n';
import { MutationCache, QueryCache, QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { lazy, StrictMode, Suspense } from 'react';
import { useTranslation } from 'react-i18next';
import { createRoot } from 'react-dom/client';
import { BrowserRouter, Navigate, Route, Routes } from 'react-router';
import { AppShell } from './app/AppShell';
import { allNavItems } from './app/nav';
import { onPasswordChangeRequired, usePasswordPromptSkipped, useMe } from './lib/session';
import { isBuilt, pages } from './app/pages';
import { ComingPage } from './pages/ComingPage';
import { PasswordPrompt } from './pages/account/PasswordPrompt';
import { LoginPage } from './pages/login/LoginPage';
import { Toaster, TooltipProvider } from './ui';
import './styles.css';

// Any call refused with auth.password_change_required (the password was reset while signed in elsewhere, say) leads to the change.
const queryClient: QueryClient = new QueryClient({
  queryCache: new QueryCache({ onError: error => onPasswordChangeRequired(queryClient, error) }),
  mutationCache: new MutationCache({ onError: error => onPasswordChangeRequired(queryClient, error) }),
});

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

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        {/* Until the first translations arrive there is no text to show, so the fallback is blank. */}
        <Suspense fallback={<div role="status" className="h-full" />}>
          <TooltipProvider>
            <App />
          </TooltipProvider>
          <Toaster />
        </Suspense>
      </BrowserRouter>
    </QueryClientProvider>
  </StrictMode>,
);
