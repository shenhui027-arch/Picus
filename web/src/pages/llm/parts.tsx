import { useId } from 'react';
import { useTranslation } from 'react-i18next';
import { parseTokens } from '../../lib/tokens';
import { InfoTip, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Switch } from '../../ui';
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

/**
 * Context window and thinking levels of a chat model, as typed: the window takes "128K", "1M" or
 * digits. `unknown` says nobody described the model (the service and the table are silent), so
 * an empty window and a switched-off level read as "fill this in", not as "none".
 */
export function ModelSpecFields({ context, onContext, reasoning, onReasoning, unknown, compact, disabled }: {
  context: string;
  onContext: (value: string) => void;
  reasoning: boolean;
  onReasoning: (value: boolean) => void;
  unknown?: boolean;
  compact?: boolean;
  disabled?: boolean;
}) {
  const { t } = useTranslation('llm');
  const id = useId();
  const invalid = parseTokens(context) === null;
  const contextLabel = <span className="inline-flex items-center gap-1">{t('edit.context')}<InfoTip side="right">{t('edit.contextTip')}</InfoTip></span>;
  const field = (
    <span className="relative block">
      <Input
        id={`${id}-context`}
        value={context}
        onChange={e => onContext(e.target.value)}
        placeholder={t('edit.contextPlaceholder')}
        aria-invalid={invalid || undefined}
        aria-describedby={invalid ? `${id}-error` : undefined}
        disabled={disabled}
        spellCheck={false}
        autoComplete="off"
        className={`pr-12 font-mono tabular-nums ${compact ? '!h-7 w-[132px]' : ''}`}
      />
      <span aria-hidden className="pointer-events-none absolute right-2.5 top-1/2 -translate-y-1/2 text-xs text-dim">{t('edit.contextUnit')}</span>
    </span>
  );
  const toggle = <Switch id={`${id}-reasoning`} checked={reasoning} onCheckedChange={onReasoning} disabled={disabled} />;
  const error = invalid && <p id={`${id}-error`} role="alert" className="ui-reveal text-xs leading-4 text-bad">{t('edit.contextInvalid')}</p>;
  const hint = unknown && <p className="ui-reveal text-xs leading-4 text-warn">{t('edit.unknown')}</p>;

  if (compact) {
    return (
      <div className="flex flex-col gap-1">
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5">
          <label htmlFor={`${id}-context`} className="flex items-center gap-2 text-xs text-muted">{t('edit.context')}{field}</label>
          <label htmlFor={`${id}-reasoning`} className="flex items-center gap-2 text-xs text-muted">{t('edit.reasoning')}{toggle}</label>
        </div>
        {error || hint}
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-3">
      {hint}
      <div className="flex flex-col gap-1">
        <label htmlFor={`${id}-context`} className="text-[13px] font-medium">{contextLabel}</label>
        {field}
        {error}
      </div>
      <div className="flex items-center gap-2">
        <label htmlFor={`${id}-reasoning`} className="text-[13px] font-medium">{t('edit.reasoning')}</label>
        <InfoTip side="right">{t('edit.reasoningTip')}</InfoTip>
        <span className="ml-auto">{toggle}</span>
      </div>
    </div>
  );
}
