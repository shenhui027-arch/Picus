import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatTokens, fullTokens, parseTokens, tokenInput, tokenPresets } from '../../lib/tokens';
import { Button, InfoTip, Input, Popover, PopoverContent, PopoverTrigger, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Switch } from '../../ui';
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
 * Context window and thinking effort of a chat model, as typed: the window takes "128k", "1M" or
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
  const presets = (
    <span className="flex flex-wrap gap-1" role="group" aria-label={t('edit.contextPresets')}>
      {tokenPresets.map(n => {
        const on = parseTokens(context) === n;
        return (
          <button
            key={n}
            type="button"
            disabled={disabled}
            aria-pressed={on}
            onClick={() => onContext(tokenInput(n))}
            className={`h-6 rounded-md border px-1.5 text-[11px] tabular-nums motion-fast transition-colors ${on ? 'border-accent-fg bg-accent-soft text-accent-text' : 'border-line text-muted hover:border-dim hover:text-fg'}`}
          >
            {formatTokens(n)}
          </button>
        );
      })}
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
        {presets}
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
        <span className="pt-1">{presets}</span>
      </div>
      <div className="flex items-center gap-2">
        <label htmlFor={`${id}-reasoning`} className="text-[13px] font-medium">{t('edit.reasoning')}</label>
        <InfoTip side="right">{t('edit.reasoningTip')}</InfoTip>
        <span className="ml-auto">{toggle}</span>
      </div>
    </div>
  );
}

/**
 * The context window of a model in the list, as a button: one click opens a small editor with
 * the usual sizes, so a model can be told it takes 1M without opening its whole settings.
 */
export function ContextWindowButton({ value, onSave, saving }: { value: number; onSave: (tokens: number, done: () => void) => void; saving: boolean }) {
  const { t } = useTranslation('llm');
  const [open, setOpen] = useState(false);
  const [text, setText] = useState(tokenInput(value));
  const parsed = parseTokens(text);
  const save = () => {
    if (parsed === null) return;
    if (parsed === value) return setOpen(false);
    onSave(parsed, () => setOpen(false));
  };
  return (
    <Popover open={open} onOpenChange={next => { setOpen(next); if (next) setText(tokenInput(value)); }}>
      <PopoverTrigger asChild>
        <button
          type="button"
          aria-label={t('models.contextEdit', { value: value > 0 ? fullTokens(value) : t('edit.contextPlaceholder') })}
          title={value > 0 ? t('models.context', { tokens: fullTokens(value) }) : undefined}
          className={`h-7 min-w-12 shrink-0 rounded-md px-1.5 text-right text-xs tabular-nums motion-fast transition-colors hover:bg-panel-2 hover:text-fg data-[state=open]:bg-panel-2 ${value > 0 ? 'text-muted' : 'text-warn'}`}
        >
          {value > 0 ? formatTokens(value) : t('models.contextUnknown')}
        </button>
      </PopoverTrigger>
      <PopoverContent align="end" className="flex w-[264px] flex-col gap-2.5">
        <form onSubmit={event => { event.preventDefault(); save(); }} className="flex flex-col gap-2.5">
          <ModelSpecContext text={text} onText={setText} disabled={saving} />
          <div className="flex justify-end gap-2">
            <Button size="sm" variant="ghost" onClick={() => setOpen(false)}>{t('edit.cancel')}</Button>
            <Button size="sm" type="submit" variant="primary" disabled={saving || parsed === null}>{t('edit.save')}</Button>
          </div>
        </form>
      </PopoverContent>
    </Popover>
  );
}

/** Just the context window of ModelSpecFields: the field, its unit, the presets. */
function ModelSpecContext({ text, onText, disabled }: { text: string; onText: (value: string) => void; disabled: boolean }) {
  const { t } = useTranslation('llm');
  const id = useId();
  const invalid = parseTokens(text) === null;
  return (
    <div className="flex flex-col gap-1.5">
      <label htmlFor={id} className="inline-flex items-center gap-1 text-[13px] font-medium">{t('edit.context')}<InfoTip side="right">{t('edit.contextTip')}</InfoTip></label>
      <span className="relative block">
        <Input id={id} autoFocus value={text} onChange={e => onText(e.target.value)} placeholder={t('edit.contextPlaceholder')} aria-invalid={invalid || undefined} disabled={disabled} spellCheck={false} autoComplete="off" className="pr-12 font-mono tabular-nums" />
        <span aria-hidden className="pointer-events-none absolute right-2.5 top-1/2 -translate-y-1/2 text-xs text-dim">{t('edit.contextUnit')}</span>
      </span>
      {invalid && <p role="alert" className="ui-reveal m-0 text-xs leading-4 text-bad">{t('edit.contextInvalid')}</p>}
      <span className="flex flex-wrap gap-1" role="group" aria-label={t('edit.contextPresets')}>
        {tokenPresets.map(n => (
          <button
            key={n}
            type="button"
            aria-pressed={parseTokens(text) === n}
            onClick={() => onText(tokenInput(n))}
            className={`h-6 rounded-md border px-1.5 text-[11px] tabular-nums motion-fast transition-colors ${parseTokens(text) === n ? 'border-accent-fg bg-accent-soft text-accent-text' : 'border-line text-muted hover:border-dim hover:text-fg'}`}
          >
            {formatTokens(n)}
          </button>
        ))}
      </span>
    </div>
  );
}
