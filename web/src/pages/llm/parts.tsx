import { Loader2 } from 'lucide-react';
import { useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Dialog, DialogContent, DialogFooter } from '../../ui';
import type { Provider } from './api';

export type ProviderStatus = 'untested' | 'ok' | 'failed' | 'disabled';

export function statusOf(provider: Provider): ProviderStatus {
  if (!provider.enabled) return 'disabled';
  if (!provider.tested_at) return 'untested';
  return provider.test_ok ? 'ok' : 'failed';
}

const dotStyles: Record<ProviderStatus, string> = {
  ok: 'bg-ok',
  failed: 'bg-bad',
  untested: 'border border-dim',
  disabled: 'bg-line-strong',
};

/** The status of a provider as a dot; the word is for screen readers (and the tooltip the caller adds). */
export function StatusDot({ status, className = '' }: { status: ProviderStatus; className?: string }) {
  return <span aria-hidden className={`motion-base inline-block size-2 shrink-0 rounded-full transition-colors ${dotStyles[status]} ${className}`} />;
}

/** The provider's icon spot: its first letter on one of the series colors, picked by name so it never changes. */
export function ProviderMark({ name, size = 'md', muted = false }: { name: string; size?: 'sm' | 'md' | 'lg'; muted?: boolean }) {
  let hash = 0;
  for (const char of name) hash = (hash * 31 + char.codePointAt(0)!) >>> 0;
  const color = `var(--color-series-${(hash % 6) + 1})`;
  const letter = [...name.trim()][0]?.toUpperCase() ?? '?';
  const sizes = { sm: 'size-5 rounded text-[11px]', md: 'size-6 rounded-md text-xs', lg: 'size-9 rounded-lg text-base' };
  return (
    <span
      aria-hidden
      className={`motion-base grid shrink-0 place-items-center font-semibold transition-opacity ${sizes[size]} ${muted ? 'opacity-45' : ''}`}
      style={{ color, background: `color-mix(in srgb, ${color} 16%, transparent)` }}
    >
      {letter}
    </span>
  );
}

export function Spinner({ size = 14 }: { size?: number }) {
  return <Loader2 size={size} aria-hidden className="shrink-0 animate-spin" />;
}

/**
 * Ids that showed up after the list first rendered: those rows animate in, the ones that were
 * there from the start do not (no entrance animation on a whole list).
 */
export function useArrivals(ids: number[]) {
  const seen = useRef<Set<number> | null>(null);
  if (seen.current === null) seen.current = new Set(ids);
  return (id: number) => !seen.current!.has(id);
}

/**
 * Rows that are leaving: `leave(id, then)` plays `ui-leave` on the row, and once it ends the row is
 * hidden and `then` runs (the request that removes it). `restore` shows it again if that failed.
 */
export function useLeaving() {
  const [leaving, setLeaving] = useState<Map<number, () => void>>(new Map());
  const [hidden, setHidden] = useState<Set<number>>(new Set());
  return {
    leave: (id: number, then: () => void) => setLeaving(current => new Map(current).set(id, then)),
    restore: (id: number) => setHidden(current => { const next = new Set(current); next.delete(id); return next; }),
    isHidden: (id: number) => hidden.has(id),
    rowProps: (id: number) =>
      leaving.has(id)
        ? {
            className: 'ui-leave',
            onAnimationEnd: () => {
              const then = leaving.get(id);
              setLeaving(current => { const next = new Map(current); next.delete(id); return next; });
              setHidden(current => new Set(current).add(id));
              then?.();
            },
          }
        : {},
  };
}

/** A yes/no for something that cannot be undone: the consequence is the description. */
export function ConfirmDialog({ open, onOpenChange, title, children, confirm, pending, onConfirm }: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  children: ReactNode;
  confirm: string;
  pending?: boolean;
  onConfirm: () => void;
}) {
  const { t } = useTranslation('llm');
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="sm" title={title} description={children}>
        <DialogFooter>
          <Button autoFocus onClick={() => onOpenChange(false)}>{t('delete.cancel')}</Button>
          <Button variant="danger" disabled={pending} onClick={onConfirm}>
            {pending && <Spinner />}
            {confirm}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
