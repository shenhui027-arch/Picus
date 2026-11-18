import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatTokens, fullTokens, outputPresets, readTokens, tokenInput, tokenPresets } from '../../lib/tokens';
import { Button, InfoTip, Input, Popover, PopoverContent, PopoverTrigger, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Switch } from '../../ui';
import { capabilities, type Capability, type InputLimitSource, type PrefixCheck, type Provider } from './api';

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
  const raw = tokens ?? 0;
  const n = fullTokens(raw);
  const text = source === 'assumed' ? (raw ? t('retrieval.limit.assumed', { n }) : t('retrieval.limit.assumedPlain'))
    : !raw ? '' : source === 'lower_bound' ? t('retrieval.limit.lowerBound', { n }) : t('retrieval.limit.measured', { n });
  if (!text) return null;
  return <span className={`min-w-0 break-words text-xs ${source === 'assumed' ? 'text-warn' : 'text-dim'} ${className}`}>{text}</span>;
}

/** What is set of a chat model while adding or editing it, as typed: token counts take "128k", "1M" or digits. */
export interface ModelSpec {
  context: string;
  maxOutput: string;
  reasoning: boolean;
  /** The counts the fields were opened with: kept exactly while their text is not changed. */
  initial: { context: number; maxOutput: number };
}

export function specFrom(m: { context_window: number; max_output: number; reasoning: boolean }): ModelSpec {
  return { context: tokenInput(m.context_window), maxOutput: tokenInput(m.max_output), reasoning: m.reasoning, initial: { context: m.context_window, maxOutput: m.max_output } };
}

/** The request fields of a spec; null while a count does not read. */
export function specValues(spec: ModelSpec): { context_window: number; max_output: number; reasoning: boolean } | null {
  const context = readTokens(spec.context, spec.initial.context);
  const output = readTokens(spec.maxOutput, spec.initial.maxOutput);
  return context === null || output === null ? null : { context_window: context, max_output: output, reasoning: spec.reasoning };
}

/**
 * Context window, answer cap and thinking effort of a chat model. `unknown` says nobody described
 * the model (the service and the table are silent), so empty counts and a switched-off effort read
 * as "fill this in", not as "none".
 */
export function ModelSpecFields({ spec, onChange, unknown, compact, disabled }: {
  spec: ModelSpec;
  onChange: (spec: ModelSpec) => void;
  unknown?: boolean;
  compact?: boolean;
  disabled?: boolean;
}) {
  const { t } = useTranslation('llm');
  const id = useId();
  const context = readTokens(spec.context, spec.initial.context);
  const output = readTokens(spec.maxOutput, spec.initial.maxOutput);
  // The server keeps an answer cap within half the window; say so where it applies.
  const capped = !!context && !!output && output > context / 2;
  const toggle = <Switch id={`${id}-reasoning`} checked={spec.reasoning} onCheckedChange={reasoning => onChange({ ...spec, reasoning })} disabled={disabled} />;
  const hint = unknown && <p className="ui-reveal m-0 text-xs leading-4 text-warn">{t('edit.unknown')}</p>;
  const fields = (
    <>
      <TokenField
        id={`${id}-context`}
        label={t('edit.context')}
        tip={t('edit.contextTip')}
        value={spec.context}
        initial={spec.initial.context}
        onChange={value => onChange({ ...spec, context: value })}
        presets={tokenPresets}
        invalidText={t('edit.contextInvalid')}
        compact={compact}
        disabled={disabled}
      />
      <TokenField
        id={`${id}-output`}
        label={t('edit.maxOutput')}
        tip={t('edit.maxOutputTip')}
        value={spec.maxOutput}
        initial={spec.initial.maxOutput}
        onChange={value => onChange({ ...spec, maxOutput: value })}
        presets={outputPresets}
        invalidText={t('edit.contextInvalid')}
        note={capped ? t('edit.maxOutputCapped', { value: formatTokens(Math.floor(context / 2)) }) : undefined}
        compact={compact}
        disabled={disabled}
      />
    </>
  );

  if (compact) {
    return (
      <div className="flex flex-col gap-2">
        {hint}
        {fields}
        <label htmlFor={`${id}-reasoning`} className="flex items-center gap-2 text-xs text-muted">
          <span className="w-[72px] shrink-0">{t('edit.reasoning')}</span>
          {toggle}
        </label>
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-3.5">
      {hint}
      {fields}
      <div className="flex items-center gap-2">
        <label htmlFor={`${id}-reasoning`} className="text-[13px] font-medium">{t('edit.reasoning')}</label>
        <InfoTip side="right">{t('edit.reasoningTip')}</InfoTip>
        <span className="ml-auto">{toggle}</span>
      </div>
    </div>
  );
}

const prefixChecks: readonly PrefixCheck[] = ['catalog', 'on', 'off'];

/** The settings of a chat model few ever touch, folded away; open when one of them is set by hand. */
export function AdvancedFields({ prefix, catalogValue, onChange, open }: { prefix: PrefixCheck; catalogValue: boolean; onChange: (prefix: PrefixCheck) => void; open: boolean }) {
  const { t } = useTranslation('llm');
  const id = useId();
  const label = (value: PrefixCheck) =>
    value === 'catalog' ? t('edit.prefixCatalog', { state: t(catalogValue ? 'edit.on' : 'edit.off') }) : t(value === 'on' ? 'edit.on' : 'edit.off');
  return (
    <details open={open || undefined} className="rounded-lg border border-line px-3 py-2 text-[13px]">
      <summary className="cursor-pointer select-none text-muted">{t('edit.advanced')}</summary>
      <div className="ui-reveal mt-3 flex items-center gap-2">
        <span id={`${id}-prefix`} className="font-medium">{t('edit.prefixCheck')}</span>
        <InfoTip side="right">{t('edit.prefixCheckTip')}</InfoTip>
        <Select value={prefix} onValueChange={next => onChange(next as PrefixCheck)}>
          <SelectTrigger aria-labelledby={`${id}-prefix`} className="ml-auto !w-auto min-w-[120px] whitespace-nowrap">
            <SelectValue>{label(prefix)}</SelectValue>
          </SelectTrigger>
          <SelectContent>
            {prefixChecks.map(value => <SelectItem key={value} value={value}>{label(value)}</SelectItem>)}
          </SelectContent>
        </Select>
      </div>
    </details>
  );
}

/** A token count with its unit and a row of usual sizes; compact puts the label beside the field. */
function TokenField({ id, label, tip, value, initial = 0, onChange, presets, invalidText, note, compact, disabled, autoFocus }: {
  id: string;
  /** The count the field was opened with; its rounded writing stands for it exactly. */
  initial?: number;
  label: string;
  tip: string;
  value: string;
  onChange: (value: string) => void;
  presets: readonly number[];
  invalidText: string;
  note?: string;
  compact?: boolean;
  disabled?: boolean;
  autoFocus?: boolean;
}) {
  const { t } = useTranslation('llm');
  const parsed = readTokens(value, initial);
  const invalid = parsed === null;
  const input = (
    <span className={`relative block ${compact ? 'w-[124px] shrink-0' : ''}`}>
      <Input
        id={id}
        autoFocus={autoFocus}
        value={value}
        onChange={e => onChange(e.target.value)}
        placeholder={t('edit.contextPlaceholder')}
        aria-invalid={invalid || undefined}
        aria-describedby={invalid || note ? `${id}-note` : undefined}
        disabled={disabled}
        spellCheck={false}
        autoComplete="off"
        className={`pr-12 font-mono tabular-nums ${compact ? '!h-7' : ''}`}
      />
      <span aria-hidden className="pointer-events-none absolute right-2.5 top-1/2 -translate-y-1/2 text-xs text-dim">{t('edit.contextUnit')}</span>
    </span>
  );
  const chips = (
    <span className="flex flex-wrap gap-[3px]" role="group" aria-label={t('edit.presets', { label })}>
      {presets.map(n => (
        <button
          key={n}
          type="button"
          disabled={disabled}
          aria-pressed={parsed === n}
          onClick={() => onChange(tokenInput(n))}
          className={`h-6 rounded-md border px-[5px] text-[11px] tabular-nums motion-fast transition-colors ${parsed === n ? 'border-accent-fg bg-accent-soft text-accent-text' : 'border-line text-muted hover:border-dim hover:text-fg'}`}
        >
          {formatTokens(n)}
        </button>
      ))}
    </span>
  );
  const message = invalid
    ? <p id={`${id}-note`} role="alert" className="ui-reveal m-0 text-xs leading-4 text-bad">{invalidText}</p>
    : note && <p id={`${id}-note`} className="ui-reveal m-0 text-xs leading-4 text-dim">{note}</p>;
  if (compact) {
    return (
      <div className="flex flex-col gap-1">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <label htmlFor={id} className="w-[72px] shrink-0 text-xs text-muted">{label}</label>
          {input}
          {/* Under the field when the row is too narrow for both. */}
          <span className="max-[480px]:basis-full max-[480px]:pl-[80px]">{chips}</span>
        </div>
        {message && <div className="pl-[80px]">{message}</div>}
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-1.5">
      <label htmlFor={id} className="inline-flex items-center gap-1 text-[13px] font-medium">{label}<InfoTip side="right">{tip}</InfoTip></label>
      {input}
      {message}
      {chips}
    </div>
  );
}

/**
 * The context window of a model in the list, as a button: one click opens a small editor with
 * the usual sizes, so a model can be told it takes 1M without opening its whole settings.
 */
export function ContextWindowButton({ value, onSave, saving }: { value: number; onSave: (tokens: number, done: () => void) => void; saving: boolean }) {
  const { t } = useTranslation('llm');
  const id = useId();
  const [open, setOpen] = useState(false);
  const [text, setText] = useState(tokenInput(value));
  const parsed = readTokens(text, value);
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
          <TokenField id={id} label={t('edit.context')} tip={t('edit.contextTip')} value={text} initial={value} onChange={setText} presets={tokenPresets} invalidText={t('edit.contextInvalid')} disabled={saving} autoFocus />
          <div className="flex justify-end gap-2">
            <Button size="sm" variant="ghost" onClick={() => setOpen(false)}>{t('edit.cancel')}</Button>
            <Button size="sm" type="submit" variant="primary" disabled={saving || parsed === null}>{t('edit.save')}</Button>
          </div>
        </form>
      </PopoverContent>
    </Popover>
  );
}
