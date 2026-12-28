import i18n from './i18n';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { lazy, StrictMode, Suspense, useLayoutEffect, useRef, type ComponentType, type ReactNode, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { createRoot } from 'react-dom/client';
import { createBrowserRouter, Navigate, Route, RouterProvider, Routes } from 'react-router';
import { AppShell } from './app/AppShell';
import { ErrorBoundary, lazyRetry } from './app/ErrorBoundary';
import { canVisitPath } from './app/nav';
import { ApiError, isPasswordChangeRequired } from './lib/api';
import { followPasswordChangeRequired, followSessionChanges, followSessionExpired, usePasswordPromptSkipped, useMe, useSessionChanged } from './lib/session';
import { pages, PagePreload, warmInitialPage } from './app/pages';
import { EmptyState } from './ui/Surface';
import { Button } from './ui/Button';
import { Toaster } from './ui/Toast';
import { TooltipProvider } from './ui/Tooltip';
import './styles.css';

// When a new build is deployed while a tab is open, old lazy-chunk hashes are gone; reload once to pick up the new index.
const preloadReloadKey = 'picus.preloadReload';
window.addEventListener('vite:preloadError', event => {
  try {
    const last = Number(sessionStorage.getItem(preloadReloadKey) || 0);
    if (Date.now() - last < 15_000) return;
    sessionStorage.setItem(preloadReloadKey, String(Date.now()));
  } catch {
    return;
  }
  event.preventDefault();
  window.location.reload();
});

// Client errors (except 408/429 timeouts/rate-limits) and 501 will not succeed on retry; transient failures retry twice.
const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 15_000,
      gcTime: 10 * 60_000,
      refetchOnWindowFocus: false,
      retry: (failures, error) =>
        !isPasswordChangeRequired(error)
        && !(error instanceof ApiError && ((error.status >= 400 && error.status < 500 && error.status !== 408 && error.status !== 429) || error.status === 501))
        && failures < 2,
    },
  },
});
followPasswordChangeRequired(queryClient);
followSessionExpired(queryClient);
followSessionChanges(queryClient);

function canVisit(path: string, role: string): boolean {
  return canVisitPath(path, role);
}

// The component gallery is a development aid; the condition is a compile-time constant, so production builds drop the import.
const Gallery = import.meta.env.DEV ? lazy(() => import('./ui/Gallery').then(module => ({ default: module.Gallery }))) : null;

const LoginPage = lazyRetry(async () => {
  void i18n.loadNamespaces('auth');
  return { default: (await import('./pages/login/LoginPage')).LoginPage };
});
const PasswordPrompt = lazyRetry(async () => {
  void i18n.loadNamespaces('auth');
  return { default: (await import('./pages/account/PasswordPrompt')).PasswordPrompt };
});

function App() {
  // Mount the session queries while the default translations are still in flight.
  const { t, ready } = useTranslation(undefined, { useSuspense: false });
  const me = useMe();
  const sessionChanged = useSessionChanged();
  const [promptSkipped, skipPrompt] = usePasswordPromptSkipped();
  if (!ready) return <div role="status" className="h-full" />;
  if (sessionChanged) {
    return (
      <div className="grid h-full place-items-center">
        <EmptyState title={t('errors:auth.session_changed')} action={<Button size="sm" variant="primary" onClick={() => window.location.replace('/')}>{t('overview.refresh')}</Button>} />
      </div>
    );
  }
  if (me.isPending) return <p role="status" className="grid h-full place-items-center text-[13px] text-muted">{t('loading')}</p>;
  if (me.isError && me.data === undefined) {
    return (
      <div className="grid h-full place-items-center">
        <EmptyState tone="bad" title={me.error.message} action={<Button size="sm" disabled={me.isFetching} onClick={() => void me.refetch()}>{t('retry')}</Button>} />
      </div>
    );
  }
  const user = me.data;
  if (!user) return <LoginPage />;
  if (user.must_change_password) return <PasswordPrompt required />;
  if (user.initial_password && !promptSkipped) return <PasswordPrompt onSkip={skipPrompt} />;
  return (
    <Routes key={user.session_generation}>
      <Route element={<AppShell user={user} />}>
        {Object.entries(pages)
          .filter(([path]) => canVisit(path, user.role))
          .map(([path, Page]) => (
            <Route key={path} path={path} element={<RoutePage page={Page} />} />
          ))}
        {Gallery && <Route path="__ui" element={<Suspense fallback={null}><Gallery /></Suspense>} />}
        <Route path="*" element={<Navigate to="/" replace />} />
      </Route>
    </Routes>
  );
}

/** A page's loading line: it says so only when the code is slow to come, and marks that the page waited. */
function RouteWaiting({ waited }: { waited: RefObject<boolean> }) {
  const { t } = useTranslation();
  useLayoutEffect(() => {
    waited.current = true;
  }, [waited]);
  return <p role="status" className="route-wait px-4 py-5 text-[13px] text-muted md:px-7">{t('loading')}</p>;
}

/** A page that had to wait for its code fades in when it comes, instead of replacing the loading line at once. */
function Arrival({ waited, children }: { waited: RefObject<boolean>; children: ReactNode }) {
  return waited.current ? <div className="page-enter h-full print:animate-none">{children}</div> : children;
}

function RoutePage({ page: Page }: { page: ComponentType }) {
  const waited = useRef(false);
  return (
    <PagePreload>
      <Suspense fallback={<RouteWaiting waited={waited} />}>
        <Arrival waited={waited}><Page /></Arrival>
      </Suspense>
    </PagePreload>
  );
}

// A data router, so a page with unsaved edits can hold any move away (links, navigate(), back and forward): see lib/leave.ts.
const router = createBrowserRouter([{
  path: '*',
  element: (
    // Until the first translations arrive there is no text to show, so the fallback is blank.
    <Suspense fallback={<div role="status" className="h-full" />}>
      <TooltipProvider>
        <ErrorBoundary>
          <App />
        </ErrorBoundary>
      </TooltipProvider>
      <Suspense fallback={null}><Toaster /></Suspense>
    </Suspense>
  ),
}]);

warmInitialPage();

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  </StrictMode>,
);
