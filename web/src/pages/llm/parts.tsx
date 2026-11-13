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
