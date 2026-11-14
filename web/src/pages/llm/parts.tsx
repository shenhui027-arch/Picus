import { useTranslation } from 'react-i18next';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '../../ui';
import { capabilities, type Capability, type Provider } from './api';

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

/** Host (with the port, as written) of a provider's address: where text sent to its models ends up. Empty when there is no address. */
export function hostOf(baseUrl: string): string {
  const match = /^[a-z][a-z0-9+.-]*:\/\/(?:[^/?#@]*@)?([^/?#]+)/i.exec(baseUrl.trim());
  return match ? match[1].toLowerCase() : '';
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
