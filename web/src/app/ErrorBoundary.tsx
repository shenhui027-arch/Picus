import { Sparkles, X } from 'lucide-react';
import { Component, lazy, type ComponentType, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { EmptyState, Panel } from '../ui/Surface';
import { Button } from '../ui/Button';

class LazyImportError extends Error {
  constructor(cause: unknown, readonly reset: () => void) {
    super('Failed to load module', { cause });
  }
}

/** Wraps `React.lazy` so a failed dynamic import can be retried without a full page reload. */
export function lazyRetry<P extends object = Record<string, never>>(load: () => Promise<{ default: ComponentType<P> }>): ComponentType<P> {
  const make = () =>
    lazy(async () => {
      try {
        const module = await load();
        return { default: module.default as unknown as ComponentType<Record<string, unknown>> };
      } catch (error) {
        // Keep the rejection stable across Suspense retries until a boundary shows its fallback.
        throw new LazyImportError(error, () => { Current = make(); });
      }
    });
  let Current = make();
  return function RetryableLazy(props: P) {
    return <Current {...(props as unknown as Record<string, unknown>)} />;
  };
}

/** Minimal header shown in the assistant drawer before `DockPanel` has loaded or when it failed to load. */
export function DrawerShellHeader({ onClose }: { onClose?: () => void }) {
  const { t } = useTranslation();
  return (
    <header className="flex h-12 shrink-0 items-center gap-0.5 border-b border-panel-2 bg-sidebar pl-4 pr-2">
      <Sparkles size={14} aria-hidden className="mr-1.5 shrink-0 text-accent-fg" />
      <span className="min-w-0 flex-1 truncate pr-2 text-sm font-semibold leading-5">{t('assistantDock.label')}</span>
      {onClose && (
        <button
          type="button"
          aria-label={t('assistantDock.close')}
          onClick={onClose}
          className="motion-fast grid size-7 shrink-0 place-items-center rounded-md text-dim transition-colors hover:bg-panel-2 hover:text-fg"
        >
          <X size={16} aria-hidden />
        </button>
      )}
    </header>
  );
}

function BoundaryFallback({ variant, retried, onRetry, onClose }: { variant: 'page' | 'drawer'; retried: boolean; onRetry: () => void; onClose?: () => void }) {
  const { t } = useTranslation();
  const state = (
    <EmptyState
      tone="bad"
      title={t('pageLoadFailed')}
      action={
        <Button size="sm" onClick={() => (retried ? window.location.reload() : onRetry())}>
          {t('retry')}
        </Button>
      }
    />
  );
  if (variant === 'drawer') {
    return (
      <>
        <DrawerShellHeader onClose={onClose} />
        {state}
      </>
    );
  }
  return (
    <div className="px-4 py-5 md:px-7">
      <Panel>{state}</Panel>
    </div>
  );
}

interface BoundaryProps {
  resetKey?: string;
  fallback?: (retry: () => void) => ReactNode;
  variant?: 'page' | 'drawer';
  onClose?: () => void;
  children: ReactNode;
}

interface BoundaryState {
  failed: boolean;
  retried: boolean;
}

/** Catches lazy-chunk load errors and render crashes so the shell stays usable. */
export class ErrorBoundary extends Component<BoundaryProps, BoundaryState> {
  override state: BoundaryState = { failed: false, retried: false };

  static getDerivedStateFromError(): Partial<BoundaryState> {
    return { failed: true };
  }

  override componentDidCatch(error: unknown) {
    if (error instanceof LazyImportError) error.reset();
  }

  override componentDidUpdate(prevProps: BoundaryProps) {
    if (this.state.failed && prevProps.resetKey !== this.props.resetKey) {
      this.setState({ failed: false, retried: false });
    }
  }

  override render() {
    if (this.state.failed) {
      const retry = () => this.setState({ failed: false, retried: true });
      if (this.props.fallback) return this.props.fallback(retry);
      return (
        <BoundaryFallback
          variant={this.props.variant ?? 'page'}
          retried={this.state.retried}
          onRetry={retry}
          onClose={this.props.onClose}
        />
      );
    }
    return this.props.children;
  }
}
