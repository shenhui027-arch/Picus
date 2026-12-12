import { Suspense, useLayoutEffect, type ReactNode, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { ErrorBoundary, lazyRetry } from '../../app/ErrorBoundary';
import { Button, Dialog, DialogContent, Spinner } from '../../ui';

export const ShareDialog = lazyRetry(async () => ({ default: (await import('./ShareDialog')).ShareDialog }));
export const SaveTemplateDialog = lazyRetry(async () => ({ default: (await import('./SaveTemplateDialog')).SaveTemplateDialog }));

/** Keep a slow or failed import dismissible without replacing the report underneath. */
export function ReportDialog({ onOpenChange, trigger, children }: {
  onOpenChange: (open: boolean) => void;
  trigger?: RefObject<HTMLButtonElement | null>;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  // The loaded dialog replaces the fallback, so its own focus return may point at a removed button.
  useLayoutEffect(() => {
    const opener = trigger?.current ?? document.activeElement;
    return () => {
      requestAnimationFrame(() => {
        if (document.activeElement === document.body && opener instanceof HTMLElement && opener.isConnected) {
          opener.focus({ preventScroll: true });
        }
      });
    };
  }, [trigger]);

  const fallback = (retry?: () => void) => (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent title={t(retry ? 'pageLoadFailed' : 'loading')} size="sm">
        {retry ? <Button onClick={retry}>{t('retry')}</Button> : <Spinner />}
      </DialogContent>
    </Dialog>
  );
  return (
    <ErrorBoundary fallback={fallback}>
      <Suspense fallback={fallback()}>{children}</Suspense>
    </ErrorBoundary>
  );
}
