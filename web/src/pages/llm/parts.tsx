import { useTranslation } from 'react-i18next';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '../../ui';
import { capabilities, type Capability, type InputLimitSource, type Provider } from './api';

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

/**
 * Scheme, host and port of a provider's address, normalized as the server does (lower case, no
 * default port 80 / 443), so what the admin confirms matches what the server compares: where text
 * sent to its models ends up. Empty when there is no valid address.
 */
export function hostOf(baseUrl: string): string {
  try {
    const url = new URL(baseUrl.trim());
    return url.host ? `${url.protocol}//${url.host}`.toLowerCase() : '';
  } catch {
    return '';
  }
}

/** Chat, vector or rerank: the choice made when a model is added. */
export function CapabilitySelect({ value, onChange, label, className = '' }: { value: Capability; onChange: (value: Capability) => void; label: string; className?: string }) {
  const { t } = useTranslation('llm');
  return (
    <Select value={value} onValueChange={next => onChange(next as Capability)}>
      <SelectTrigger aria-label={label} className={`!w-[96px] ${className}`}>
        <SelectValue>{t(`capability.${value}`)}</SelectValue>
      </SelectTrigger>
      <SelectContent>
        {capabilities.map(item => <SelectItem key={item} value={item}>{t(`capability.${item}`)}</SelectItem>)}
      </SelectContent>
    </Select>
  );
}

/** Where the vector input limit comes from, always on screen: measured, a lower bound, or assumed (warning). Nothing when unknown. */
export function InputLimit({ source, tokens, className = '' }: { source: InputLimitSource | '' | undefined; tokens: number | undefined; className?: string }) {
  const { t } = useTranslation('llm');
  if (!source) return null;
  const n = tokens ?? 0;
  const text = source === 'assumed' ? (n ? t('retrieval.limit.assumed', { n }) : t('retrieval.limit.assumedPlain'))
    : !n ? '' : source === 'lower_bound' ? t('retrieval.limit.lowerBound', { n }) : t('retrieval.limit.measured', { n });
  if (!text) return null;
  return <span className={`min-w-0 break-words text-xs ${source === 'assumed' ? 'text-warn' : 'text-dim'} ${className}`}>{text}</span>;
}
