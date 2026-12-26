import { useEffect, useRef, useState, type FormEvent } from 'react';
import { AlertTriangle, ArrowRight, BookOpenText, ChevronDown, Sparkles, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button, IconButton, Input, Spinner, Tooltip } from '../../ui';
import {
  DIALECT_LABELS,
  normalizeTranslateLanguage,
  resolveTranslateError,
  translateObservabilityQuery,
  type QueryDialect,
  type QueryTranslateDirection,
  type TranslateQueryResponse,
} from './queryTranslateApi';
import { QueryTranslateResultPanel } from './QueryTranslateResultPanel';

export { QueryTranslateResultPanel, type QueryTranslateResultPanelProps } from './QueryTranslateResultPanel';

const EXAMPLE_KEYS = ['e1', 'e2', 'e3'] as const;

export interface QueryTranslateBarProps {
  dialect: QueryDialect;
  /** The active PromQL / LogQL / TraceQL expression to explain on demand. */
  currentQuery: string;
  /** Called when the user clicks "Apply & run" on a generated query. */
  onApply: (query: string) => void;
  /** Editors can accept a draft that failed validation, without running it. */
  onInsert?: (query: string) => void;
  /** Optional override for translation API calls (used in tests). */
  translator?: typeof translateObservabilityQuery;
  /** Optional initial state for controlled previews/tests. */
  initialOpen?: boolean;
  initialResult?: TranslateQueryResponse | null;
  className?: string;
}

/**
 * Reusable bidirectional observability query translator bar for PromQL, LogQL, and TraceQL.
 * Supports NL -> Query generation with one-click apply and Query -> NL explanation with
 * deterministic AST fallback when no LLM is configured.
 */
export function QueryTranslateBar({
  dialect,
  currentQuery,
  onApply,
  onInsert,
  translator = translateObservabilityQuery,
  initialOpen = false,
  initialResult = null,
  className = '',
}: QueryTranslateBarProps) {
  const { t, i18n } = useTranslation('telemetry');
  const [composerOpen, setComposerOpen] = useState(initialOpen);
  const [nlInput, setNlInput] = useState('');
  const [busyDirection, setBusyDirection] = useState<QueryTranslateDirection | null>(null);
  const [result, setResult] = useState<TranslateQueryResponse | null>(initialResult);
  const [collapsed, setCollapsed] = useState(false);
  const [applied, setApplied] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [lastRequest, setLastRequest] = useState<{ direction: QueryTranslateDirection; input: string } | null>(null);

  const abortRef = useRef<AbortController | null>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const prevDialectRef = useRef<QueryDialect>(dialect);

  useEffect(() => {
    if (prevDialectRef.current === dialect) return;
    prevDialectRef.current = dialect;
    abortRef.current?.abort();
    setBusyDirection(null);
    setResult(null);
    setErrorMsg(null);
    setApplied(false);
    setNlInput('');
    setLastRequest(null);
  }, [dialect]);

  useEffect(() => () => abortRef.current?.abort(), []);

  useEffect(() => {
    if (composerOpen) {
      inputRef.current?.focus();
    }
  }, [composerOpen]);

  const dialectLabel = DIALECT_LABELS[dialect];
  const trimmedCurrent = currentQuery.trim();
  const canExplain = trimmedCurrent.length > 0;
  const examples = EXAMPLE_KEYS.map(key => t(`translator.examples.${dialect}.${key}`));

  async function runTranslate(direction: QueryTranslateDirection, rawInput: string) {
    const input = rawInput.trim();
    if (!input) return;
    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;
    setBusyDirection(direction);
    setResult(null);
    setErrorMsg(null);
    setApplied(false);
    setLastRequest({ direction, input });

    try {
      const response = await translator(
        {
          dialect,
          direction,
          input,
          language: normalizeTranslateLanguage(i18n.language),
        },
        controller.signal,
      );
      if (controller.signal.aborted) return;
      setResult(response);
      setCollapsed(false);
    } catch (error) {
      if (controller.signal.aborted || (error as { name?: string } | null)?.name === 'AbortError') return;
      setErrorMsg(
        resolveTranslateError(error, {
          noModel: t('translator.noModelHint'),
          fallback: t('translator.requestFailed'),
        }),
      );
    } finally {
      if (!controller.signal.aborted) {
        setBusyDirection(null);
      }
    }
  }

  function handleSubmitNL(event: FormEvent) {
    event.preventDefault();
    void runTranslate('nl_to_query', nlInput);
  }

  function handleExampleClick(prompt: string) {
    setNlInput(prompt);
    setComposerOpen(true);
    void runTranslate('nl_to_query', prompt);
  }

  function handleExplainCurrent() {
    if (!canExplain) return;
    void runTranslate('query_to_nl', trimmedCurrent);
  }

  function handleApply(query: string) {
    onApply(query);
    setApplied(true);
  }

  const explainButton = (
    <Button
      type="button"
      size="sm"
      variant="ghost"
      disabled={!canExplain || busyDirection !== null}
      onClick={handleExplainCurrent}
      className="h-7 gap-1.5 px-2 text-xs text-muted hover:text-fg"
    >
      {busyDirection === 'query_to_nl' ? (
        <Spinner size={12} />
      ) : (
        <BookOpenText size={13} aria-hidden />
      )}
      <span>{busyDirection === 'query_to_nl' ? t('translator.explaining') : t('translator.explainQuery')}</span>
    </Button>
  );

  return (
    <div className={`flex min-w-0 flex-col gap-2 ${className}`}>
      <div className="flex min-w-0 flex-wrap items-center gap-1.5">
        <Button
          type="button"
          size="sm"
          variant={composerOpen ? 'secondary' : 'ghost'}
          aria-expanded={composerOpen}
          onClick={() => setComposerOpen(open => !open)}
          className={`h-7 gap-1.5 px-2 text-xs ${composerOpen ? 'border-accent/40 text-fg' : 'text-muted hover:text-fg'}`}
        >
          <Sparkles size={13} aria-hidden className="text-accent-fg" />
          <span>{t('translator.nlToQueryShort', { dialect: dialectLabel })}</span>
        </Button>

        {canExplain ? (
          explainButton
        ) : (
          <Tooltip content={t('translator.explainDisabledHint')}>
            <span className="inline-flex">{explainButton}</span>
          </Tooltip>
        )}

        {result && collapsed && (
          <button
            type="button"
            onClick={() => setCollapsed(false)}
            className="motion-fast inline-flex h-7 items-center gap-1.5 rounded-md border border-line bg-panel px-2 text-xs text-muted transition-colors hover:border-line-strong hover:text-fg"
          >
            <span className="font-mono text-[11px]">{dialectLabel}</span>
            <span className={result.valid ? 'text-ok' : 'text-bad-text'}>
              {t(result.valid ? 'translator.validSyntax' : 'translator.invalidSyntax')}
            </span>
            {result.risk_warnings.length > 0 && (
              <span className="tabular-nums text-warn">
                · {t('translator.riskCount', { count: result.risk_warnings.length })}
              </span>
            )}
            <ChevronDown size={13} aria-hidden />
          </button>
        )}
      </div>

      {composerOpen && (
        <div className="ui-reveal flex flex-col gap-2 rounded-[10px] border border-line bg-panel p-2.5 shadow-[var(--panel-shadow)]">
          <form onSubmit={handleSubmitNL} className="flex min-w-0 flex-wrap items-center gap-2">
            <div className="relative min-w-0 flex-1">
              <Sparkles
                size={13}
                aria-hidden
                className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-accent-fg"
              />
              <Input
                ref={inputRef}
                type="text"
                value={nlInput}
                onChange={e => setNlInput(e.target.value)}
                onKeyDown={e => {
                  if (e.key === 'Escape') setComposerOpen(false);
                }}
                aria-label={t('translator.nlToQuery')}
                placeholder={t(`translator.placeholder.${dialect}`)}
                className="pl-8 text-[13px]"
              />
            </div>
            <Button
              type="submit"
              size="sm"
              variant="primary"
              disabled={!nlInput.trim() || busyDirection !== null}
            >
              {busyDirection === 'nl_to_query' ? (
                <>
                  <Spinner size={12} />
                  <span>{t('translator.generating')}</span>
                </>
              ) : (
                <>
                  <span>{t('translator.generate')}</span>
                  <ArrowRight size={13} aria-hidden />
                </>
              )}
            </Button>
          </form>

          <div className="flex min-w-0 flex-wrap items-center gap-1.5 text-[11px]">
            <span className="shrink-0 text-dim">{t('translator.examplesLabel')}:</span>
            {examples.map(example => (
              <button
                key={example}
                type="button"
                disabled={busyDirection !== null}
                onClick={() => handleExampleClick(example)}
                className="motion-fast max-w-full truncate rounded-md border border-line bg-bg/70 px-2 py-0.5 text-left text-muted transition-colors hover:border-line-strong hover:bg-panel-2 hover:text-fg disabled:opacity-50"
              >
                {example}
              </button>
            ))}
          </div>
        </div>
      )}

      {errorMsg && (
        <div
          role="alert"
          className="ui-reveal flex flex-wrap items-center gap-2 rounded-lg border border-warn/35 bg-warn-soft px-3 py-2 text-xs leading-5 text-fg"
        >
          <AlertTriangle size={14} aria-hidden className="shrink-0 text-warn" />
          <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{errorMsg}</span>
          {lastRequest && (
            <Button
              type="button"
              size="sm"
              variant="ghost"
              disabled={busyDirection !== null}
              onClick={() => void runTranslate(lastRequest.direction, lastRequest.input)}
            >
              {t('translator.retry')}
            </Button>
          )}
          <IconButton size="sm" label={t('translator.close')} onClick={() => setErrorMsg(null)}>
            <X size={13} aria-hidden />
          </IconButton>
        </div>
      )}

      {result && (
        <QueryTranslateResultPanel
          result={result}
          collapsed={collapsed}
          onToggleCollapse={() => setCollapsed(v => !v)}
          onClose={() => {
            setResult(null);
            setApplied(false);
          }}
          onApply={result.direction === 'nl_to_query' ? handleApply : undefined}
          onInsert={onInsert}
          applied={applied}
        />
      )}
    </div>
  );
}
