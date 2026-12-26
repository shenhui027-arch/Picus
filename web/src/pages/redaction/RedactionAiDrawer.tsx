import { AlertCircle, AlertTriangle, CheckCircle2, FlaskConical, ShieldAlert, Sparkles, Wand2, XCircle } from 'lucide-react';
import { useEffect, useRef, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Button, Drawer, Field, Input, Spinner, Switch, Textarea, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import {
  useDraftRedactionRule,
  useTestRedactionRule,
  type RedactionPattern,
  type RedactionSpan,
  type TestRedactionResponse,
} from './api';

const PRESET_KEYS = ['employeeId', 'apiToken', 'cnPhone'] as const;

const DEFAULT_NEGATIVES = [
  'trace_id=4bf92f3577b34da6a3ce929d0e0e4736 span_id=00f067aa0ba902b7',
  'request_id=550e8400-e29b-41d4-a716-446655440000',
  'service=checkout version=v1.24.3-rc1 build=20261225',
].join('\n');

/** Converts a Go UTF-8 byte offset from RE2 submatch indices to a JS UTF-16 code unit index. */
export function utf8ByteToUtf16(text: string, byteOffset: number): number {
  if (byteOffset <= 0) return 0;
  let bytes = 0;
  let i = 0;
  while (i < text.length && bytes < byteOffset) {
    const cp = text.codePointAt(i)!;
    const charLen = cp > 0xffff ? 2 : 1;
    bytes += cp <= 0x7f ? 1 : cp <= 0x7ff ? 2 : cp <= 0xffff ? 3 : 4;
    i += charLen;
  }
  return i;
}

export interface HighlightSegment {
  text: string;
  highlighted: boolean;
}

/** Splits sample text into plain and highlighted segments from RE2 byte-offset spans. */
export function sliceHighlightedSpans(text: string, spans: RedactionSpan[]): HighlightSegment[] {
  if (!spans.length) return [{ text, highlighted: false }];
  const ranges = spans
    .map(span => {
      const start = utf8ByteToUtf16(text, span.start);
      const end = utf8ByteToUtf16(text, span.end);
      return { start, end };
    })
    .filter(r => r.end > r.start && r.start < text.length)
    .sort((a, b) => a.start - b.start);

  if (!ranges.length) return [{ text, highlighted: false }];

  const out: HighlightSegment[] = [];
  let cursor = 0;
  let idx = 0;
  while (idx < ranges.length) {
    const start = ranges[idx].start;
    let end = ranges[idx].end;
    idx++;
    while (idx < ranges.length && ranges[idx].start < end) {
      end = Math.max(end, ranges[idx].end);
      idx++;
    }
    if (start > cursor) out.push({ text: text.slice(cursor, start), highlighted: false });
    const sliceStart = Math.max(start, cursor);
    if (end > sliceStart) out.push({ text: text.slice(sliceStart, end), highlighted: true });
    cursor = Math.max(cursor, end);
  }
  if (cursor < text.length) out.push({ text: text.slice(cursor), highlighted: false });
  return out;
}

/** Parses multiline sample input into non-empty lines. */
export function parseSampleLines(raw: string): string[] {
  return raw
    .split(/\r?\n/)
    .map(line => line.trim())
    .filter(line => line.length > 0);
}

function sameSamples(samples: string[], results: { input: string }[]) {
  return samples.length === results.length && samples.every((text, index) => text === results[index].input);
}

/** Builds self-check samples ({ input, expect }) from verified positive & negative test results. */
export function buildPatternSamples(result: TestRedactionResponse | null): { input: string; expect: string }[] {
  if (!result) return [];
  const samples: { input: string; expect: string }[] = [];
  for (const item of result.positive_results) {
    if (item.matched && item.output !== item.input) {
      samples.push({ input: item.input, expect: item.output });
    }
  }
  for (const item of result.negative_results) {
    if (!item.false_positive) {
      samples.push({ input: item.input, expect: item.input });
    }
  }
  return samples;
}

function HighlightedLine({
  text,
  spans,
  tone,
}: {
  text: string;
  spans: RedactionSpan[];
  tone: 'positive' | 'falsePositive';
}) {
  const parts = sliceHighlightedSpans(text, spans);
  const markClass =
    tone === 'falsePositive'
      ? 'rounded-[3px] bg-bad-soft px-0.5 text-bad-text shadow-[inset_0_-1.5px_0_var(--color-bad)]'
      : 'rounded-[3px] bg-warn-soft px-0.5 text-warn shadow-[inset_0_-1.5px_0_var(--color-warn)]';

  return (
    <div className="whitespace-pre-wrap break-all font-mono text-[12px] leading-5 text-code-fg">
      {parts.map((part, i) =>
        part.highlighted ? (
          <mark key={i} data-span-tone={tone} className={markClass}>
            {part.text}
          </mark>
        ) : (
          <span key={i}>{part.text}</span>
        ),
      )}
    </div>
  );
}

function MaskedOutput({ output }: { output: string }) {
  return (
    <div className="whitespace-pre-wrap break-all font-mono text-[11.5px] leading-5 text-muted">
      <span className="mr-1.5 text-dim" aria-hidden>→</span>
      {output.split(/(\[REDACTED\])/).map((part, i) =>
        part === '[REDACTED]' ? (
          <span key={i} className="rounded-[3px] bg-panel-2 px-1 text-accent-fg">{part}</span>
        ) : (
          <span key={i}>{part}</span>
        ),
      )}
    </div>
  );
}

/**
 * Visual RE2 positive/negative sample test results with pass-rate badges, safety alerts,
 * and span-level highlighting (bg-warn-soft for matched positive secrets, bg-bad-soft for false positives).
 */
export function RedactionTestResults({ result }: { result: TestRedactionResponse }) {
  const { t } = useTranslation('redaction');
  const posOk = result.positive_total > 0 && result.positive_passed === result.positive_total;
  const negOk = result.negative_passed === result.negative_total;

  return (
    <section aria-label={t('ai.resultsTitle')} className="ui-reveal flex flex-col gap-3 rounded-xl border border-line bg-bg/50 p-3.5">
      <div className="flex flex-wrap items-center gap-2">
        <Badge tone={posOk ? 'ok' : 'bad'}>
          <span className="tabular-nums">
            {t('ai.badge.positive', { passed: result.positive_passed, total: result.positive_total })}
          </span>
        </Badge>
        <Badge tone={negOk ? 'ok' : 'bad'}>
          <span className="tabular-nums">
            {t('ai.badge.negative', { passed: result.negative_passed, total: result.negative_total })}
          </span>
        </Badge>
        <span className="ml-auto">
          {result.ready_to_save ? (
            <Badge tone="ok">
              <span className="inline-flex items-center gap-1" data-testid="ready-to-save">
                <CheckCircle2 size={12} aria-hidden />
                {t('ai.badge.ready')}
              </span>
            </Badge>
          ) : (
            <Badge tone={result.error || !negOk ? 'bad' : 'warn'}>
              <span className="inline-flex items-center gap-1" data-testid="not-ready-to-save">
                <ShieldAlert size={12} aria-hidden />
                {t('ai.badge.notReady')}
              </span>
            </Badge>
          )}
        </span>
      </div>

      {result.error && (
        <div role="alert" className="ui-reveal flex items-start gap-2 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-xs leading-5 text-bad-text">
          <AlertCircle size={14} aria-hidden className="mt-0.5 shrink-0" />
          <span>{result.error}</span>
        </div>
      )}

      {result.warnings.length > 0 && (
        <div role="alert" className="ui-reveal flex items-start gap-2 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2 text-xs leading-5 text-warn">
          <AlertTriangle size={14} aria-hidden className="mt-0.5 shrink-0" />
          <ul className="m-0 list-disc space-y-0.5 pl-4">
            {result.warnings.map((w, idx) => <li key={idx}>{w}</li>)}
          </ul>
        </div>
      )}

      {result.positive_results.length > 0 && (
        <div className="flex flex-col gap-1.5">
          <h4 className="m-0 text-xs font-semibold text-fg">{t('ai.positiveResultsTitle')}</h4>
          <ul className="m-0 flex list-none flex-col gap-1.5 p-0">
            {result.positive_results.map((item, idx) => (
              <li
                key={idx}
                data-sample-kind="positive"
                data-matched={item.matched ? 'true' : 'false'}
                className={cx(
                  'flex flex-col gap-1 rounded-lg border px-3 py-2',
                  item.matched ? 'border-line bg-code-bg' : 'border-bad-line bg-bad-soft/30',
                )}
              >
                <div className="flex items-center justify-between gap-2 text-[11px]">
                  <span className={cx('inline-flex items-center gap-1 font-medium', item.matched ? 'text-ok' : 'text-bad-text')}>
                    {item.matched ? <CheckCircle2 size={12} aria-hidden /> : <XCircle size={12} aria-hidden />}
                    {item.matched ? t('ai.sample.matched', { hits: item.hits }) : t('ai.sample.missed')}
                  </span>
                  <span className="tabular-nums text-dim">#{idx + 1}</span>
                </div>
                <HighlightedLine text={item.input} spans={item.spans} tone="positive" />
                <MaskedOutput output={item.output} />
              </li>
            ))}
          </ul>
        </div>
      )}

      {result.negative_results.length > 0 && (
        <div className="flex flex-col gap-1.5">
          <h4 className="m-0 text-xs font-semibold text-fg">{t('ai.negativeResultsTitle')}</h4>
          <ul className="m-0 flex list-none flex-col gap-1.5 p-0">
            {result.negative_results.map((item, idx) => (
              <li
                key={idx}
                data-sample-kind="negative"
                data-false-positive={item.false_positive ? 'true' : 'false'}
                className={cx(
                  'flex flex-col gap-1 rounded-lg border px-3 py-2',
                  item.false_positive ? 'border-bad-line bg-bad-soft/45' : 'border-line bg-code-bg',
                )}
              >
                <div className="flex items-center justify-between gap-2 text-[11px]">
                  <span className={cx('inline-flex items-center gap-1 font-medium', item.false_positive ? 'text-bad-text' : 'text-ok')}>
                    {item.false_positive ? <AlertTriangle size={12} aria-hidden /> : <CheckCircle2 size={12} aria-hidden />}
                    {item.false_positive ? t('ai.sample.falsePositive', { hits: item.hits }) : t('ai.sample.clean')}
                  </span>
                  <span className="tabular-nums text-dim">#{idx + 1}</span>
                </div>
                <HighlightedLine text={item.input} spans={item.spans} tone="falsePositive" />
                {item.false_positive && <MaskedOutput output={item.output} />}
              </li>
            ))}
          </ul>
        </div>
      )}
    </section>
  );
}

export interface RedactionAiInitialState {
  name?: string;
  pattern?: string;
  prompt?: string;
  positiveText?: string;
  negativeText?: string;
  explanation?: string;
  testResult?: TestRedactionResponse | null;
  issues?: string[];
}

export interface RedactionAiDrawerProps {
  open: boolean;
  onClose: () => void;
  canEdit: boolean;
  canDraft?: boolean;
  onApply: (draft: RedactionPattern) => void;
  initialState?: RedactionAiInitialState;
}

/**
 * Redaction RE2 Positive/Negative Sample Tester & AI Copilot Drawer.
 * Strictly read-only: applying fills RedactionSection's new-rule form and NEVER auto-saves.
 */
export function RedactionAiDrawer({
  open,
  onClose,
  canEdit,
  canDraft = true,
  onApply,
  initialState,
}: RedactionAiDrawerProps) {
  const { t, i18n } = useTranslation('redaction');
  const draftMutation = useDraftRedactionRule();
  const testMutation = useTestRedactionRule();

  const [prompt, setPrompt] = useState(initialState?.prompt ?? '');
  const [positiveText, setPositiveText] = useState(initialState?.positiveText ?? '');
  const [negativeText, setNegativeText] = useState(initialState?.negativeText ?? DEFAULT_NEGATIVES);
  const [name, setName] = useState(initialState?.name ?? '');
  const [pattern, setPattern] = useState(initialState?.pattern ?? '');
  const [includeBuiltin, setIncludeBuiltin] = useState(true);
  const [explanation, setExplanation] = useState(initialState?.explanation ?? '');
  const [lastResult, setTestResult] = useState<TestRedactionResponse | null>(initialState?.testResult ?? null);
  const [issues, setIssues] = useState<string[]>(initialState?.issues ?? []);
  const [localError, setLocalError] = useState('');

  const prevOpenRef = useRef(open);
  useEffect(() => {
    if (open && !prevOpenRef.current && initialState) {
      if (initialState.prompt !== undefined) setPrompt(initialState.prompt);
      if (initialState.positiveText !== undefined) setPositiveText(initialState.positiveText);
      if (initialState.negativeText !== undefined) setNegativeText(initialState.negativeText);
      if (initialState.name !== undefined) setName(initialState.name);
      if (initialState.pattern !== undefined) setPattern(initialState.pattern);
    }
    prevOpenRef.current = open;
  }, [open, initialState]);

  const positives = parseSampleLines(positiveText);
  const negatives = parseSampleLines(negativeText);
  // Completed tests echo the inputs. A restored draft can contain edits made
  // after that test. Invalid regex responses contain no rows and still need their error shown.
  const testResult = lastResult?.valid && (
    !sameSamples(positives, lastResult.positive_results) || !sameSamples(negatives, lastResult.negative_results)
  ) ? null : lastResult;
  const busy = draftMutation.isPending || testMutation.isPending;

  // A result also supplies the samples handed to the rule editor. A changed
  // pattern, sample set or builtin mode must never inherit its previous proof.
  const invalidateTest = () => {
    setTestResult(null);
    setExplanation('');
    setIssues([]);
    setLocalError('');
    if (testMutation.isError) testMutation.reset();
    if (draftMutation.isError) draftMutation.reset();
  };

  const applyPreset = (key: (typeof PRESET_KEYS)[number]) => {
    setPrompt(t(`ai.presets.${key}.prompt`));
    setPositiveText(t(`ai.presets.${key}.positives`));
    setNegativeText(t(`ai.presets.${key}.negatives`));
    invalidateTest();
  };

  const runDraft = (event?: FormEvent) => {
    event?.preventDefault();
    if (busy || !canDraft) return;
    if (!prompt.trim()) {
      setLocalError(t('ai.errors.promptRequired'));
      return;
    }
    if (positives.length === 0) {
      setLocalError(t('ai.errors.positivesRequired'));
      return;
    }
    invalidateTest();
    draftMutation.mutate(
      {
        prompt: prompt.trim(),
        positive_samples: positives,
        negative_samples: negatives,
        language: i18n.language,
      },
      {
        onSuccess: res => {
          setName(res.name || name);
          setPattern(res.pattern || '');
          setIncludeBuiltin(false);
          setExplanation(res.explanation || '');
          setTestResult(res.test_result ?? null);
          setIssues(res.issues ?? []);
        },
      },
    );
  };

  const runDirectTest = () => {
    if (busy) return;
    if (!pattern.trim()) {
      setLocalError(t('ai.errors.patternRequired'));
      return;
    }
    setLocalError('');
    setTestResult(null);
    setIssues([]);
    draftMutation.reset();
    testMutation.mutate(
      {
        name: name.trim() || undefined,
        pattern: pattern.trim(),
        positive_samples: positives,
        negative_samples: negatives,
        include_builtin: includeBuiltin,
      },
      {
        onSuccess: res => {
          setTestResult(res);
          setIssues([]);
        },
      },
    );
  };

  const handleClose = () => {
    draftMutation.reset();
    testMutation.reset();
    onClose();
  };

  const handleApply = () => {
    if (!canEdit || !pattern.trim()) return;
    const samples = buildPatternSamples(testResult);
    onApply({
      name: name.trim() || 'custom_redaction_rule',
      pattern: pattern.trim(),
      ...(samples.length > 0 ? { samples } : {}),
    });
    handleClose();
  };

  const apiError = draftMutation.error?.message || testMutation.error?.message;
  const canApplyNow = Boolean(canEdit && pattern.trim() && (!testResult || testResult.valid));

  return (
    <Drawer
      open={open}
      onClose={handleClose}
      width="w-[min(740px,100vw)]"
      title={
        <span className="inline-flex items-center gap-2">
          <Sparkles size={16} aria-hidden className="text-accent-fg" />
          <span>{t('ai.title')}</span>
        </span>
      }
      meta={<span className="text-xs text-dim">{t('ai.subtitle')}</span>}
      footer={
        <div className="flex w-full flex-wrap items-center justify-between gap-2">
          <span className="text-[11.5px] text-dim">{t('ai.safetyNote')}</span>
          <div className="flex items-center gap-2">
            <Button variant="ghost" onClick={handleClose}>{t('cancel')}</Button>
            <Tooltip content={t('adminOnly')} disabled={canEdit}>
              <span tabIndex={canEdit ? undefined : 0} className="inline-flex">
                <Button variant="primary" disabled={!canApplyNow || busy} onClick={handleApply}>
                  <CheckCircle2 size={14} aria-hidden />
                  <span>{t('ai.applyToForm')}</span>
                </Button>
              </span>
            </Tooltip>
          </div>
        </div>
      }
    >
      <div className="flex flex-col gap-4 px-5 py-4">
        <form onSubmit={runDraft} className="flex flex-col gap-3 rounded-xl border border-line bg-bg/40 p-3.5">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="mr-0.5 text-[11.5px] text-dim">{t('ai.presetsLabel')}</span>
            {PRESET_KEYS.map(key => (
              <button
                key={key}
                type="button"
                disabled={busy}
                onClick={() => applyPreset(key)}
                className="motion-fast rounded-full border border-line bg-panel px-2.5 py-1 text-xs text-muted transition-colors hover:border-line-strong hover:bg-panel-2 hover:text-fg disabled:opacity-50"
              >
                {t(`ai.presets.${key}.label`)}
              </button>
            ))}
          </div>

          <Field label={t('ai.promptLabel')}>
            {c => (
              <Textarea
                {...c}
                data-autofocus
                rows={2}
                placeholder={t('ai.promptPlaceholder')}
                value={prompt}
                disabled={busy}
                onChange={e => { setPrompt(e.target.value); if (localError) setLocalError(''); }}
                onKeyDown={e => {
                  if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
                    e.preventDefault();
                    runDraft();
                  }
                }}
              />
            )}
          </Field>

          <div className="grid gap-3 md:grid-cols-2">
            <div className="flex flex-col gap-1.5">
              <div className="flex items-center justify-between gap-2">
                <label htmlFor="redact-ai-pos" className="text-xs font-medium text-fg">
                  {t('ai.positiveLabel')}
                </label>
                <span className="text-[11px] tabular-nums text-dim">{t('ai.lineCount', { count: positives.length })}</span>
              </div>
              <Textarea
                id="redact-ai-pos"
                rows={4}
                spellCheck={false}
                value={positiveText}
                disabled={busy}
                placeholder={t('ai.positivePlaceholder')}
                onChange={e => { setPositiveText(e.target.value); invalidateTest(); }}
                className="font-mono text-xs leading-5"
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <div className="flex items-center justify-between gap-2">
                <label htmlFor="redact-ai-neg" className="text-xs font-medium text-fg">
                  {t('ai.negativeLabel')}
                </label>
                <span className="text-[11px] tabular-nums text-dim">{t('ai.lineCount', { count: negatives.length })}</span>
              </div>
              <Textarea
                id="redact-ai-neg"
                rows={4}
                spellCheck={false}
                value={negativeText}
                disabled={busy}
                placeholder={t('ai.negativePlaceholder')}
                onChange={e => { setNegativeText(e.target.value); invalidateTest(); }}
                className="font-mono text-xs leading-5"
              />
            </div>
          </div>

          <div className="grid gap-2.5 border-t border-line pt-3 sm:grid-cols-[180px_minmax(0,1fr)]">
            <Field label={t('fields.name')}>
              {c => (
                <Input
                  {...c}
                  value={name}
                  disabled={busy}
                  spellCheck={false}
                  placeholder="custom_secret"
                  onChange={e => setName(e.target.value)}
                  className="font-mono text-xs"
                />
              )}
            </Field>
            <Field label={t('ai.patternLabel')}>
              {c => (
                <Input
                  {...c}
                  value={pattern}
                  disabled={busy}
                  spellCheck={false}
                  placeholder="CORP-(?P<s>[0-9]{6})"
                  onChange={e => { setPattern(e.target.value); invalidateTest(); }}
                  className="font-mono text-xs"
                />
              )}
            </Field>
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2.5">
            <label className="inline-flex cursor-pointer items-center gap-2 text-xs text-muted">
              <Switch
                checked={includeBuiltin}
                disabled={busy}
                onCheckedChange={next => { setIncludeBuiltin(next); invalidateTest(); }}
                aria-label={t('ai.includeBuiltin')}
              />
              <span>{t('ai.includeBuiltin')}</span>
            </label>

            <div className="flex flex-wrap items-center gap-2">
              <Button type="button" variant="secondary" disabled={busy || !pattern.trim()} onClick={runDirectTest}>
                {testMutation.isPending ? <Spinner size={13} /> : <FlaskConical size={14} aria-hidden />}
                <span>{testMutation.isPending ? t('ai.testing') : t('ai.testRegex')}</span>
              </Button>
              <Button type="submit" variant="primary" disabled={!canDraft || busy || !prompt.trim() || positives.length === 0}>
                {draftMutation.isPending ? <Spinner size={13} /> : <Wand2 size={14} aria-hidden />}
                <span>{draftMutation.isPending ? t('ai.generating') : t('ai.generateAndVerify')}</span>
              </Button>
            </div>
          </div>
        </form>

        {(localError || apiError) && (
          <div role="alert" className="ui-reveal flex items-start gap-2 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-xs text-bad-text">
            <AlertCircle size={14} aria-hidden className="mt-0.5 shrink-0" />
            <span>{localError || apiError}</span>
          </div>
        )}

        {explanation && (
          <div className="ui-reveal rounded-xl border border-line bg-panel/60 px-3.5 py-2.5 text-xs leading-5 text-fg">
            <span className="mr-1.5 font-semibold text-accent-text">{t('ai.explanationLabel')}</span>
            <span>{explanation}</span>
          </div>
        )}

        {issues.length > 0 && (
          <div role="alert" className="ui-reveal rounded-lg border border-warn/40 bg-warn-soft px-3 py-2 text-xs text-warn">
            <ul className="m-0 list-disc space-y-0.5 pl-4">
              {issues.map((issue, idx) => <li key={idx}>{issue}</li>)}
            </ul>
          </div>
        )}

        {testResult && <RedactionTestResults result={testResult} />}
      </div>
    </Drawer>
  );
}
