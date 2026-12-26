import {
  AlertTriangle,
  BookOpenText,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  CornerDownLeft,
  Lightbulb,
  Sparkles,
  X,
  XCircle,
} from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Badge, Button, CopyButton, IconButton } from '../../ui';
import { DIALECT_LABELS, type TranslateQueryResponse } from './queryTranslateApi';

export interface QueryTranslateResultPanelProps {
  result: TranslateQueryResponse;
  collapsed: boolean;
  onToggleCollapse: () => void;
  onClose: () => void;
  onApply?: (query: string) => void;
  onInsert?: (query: string) => void;
  applied?: boolean;
}

/**
 * Presentation panel for both `nl_to_query` and `query_to_nl` responses:
 * query preview, syntax badge, explanation, metrics_used chips, clause breakdown,
 * cardinality/scan risk warnings, and optimization tips.
 */
export function QueryTranslateResultPanel({
  result,
  collapsed,
  onToggleCollapse,
  onClose,
  onApply,
  onInsert,
  applied = false,
}: QueryTranslateResultPanelProps) {
  const { t } = useTranslation('telemetry');
  const dialectLabel = DIALECT_LABELS[result.dialect] ?? result.dialect.toUpperCase();
  const isGenerate = result.direction === 'nl_to_query';
  const submit = result.valid ? onApply : onInsert;
  const riskCount = result.risk_warnings.length;
  const clauses = result.clauses ?? [];
  const metrics = result.metrics_used ?? [];
  const tips = result.optimization_tips ?? [];

  return (
    <section
      aria-label={t(isGenerate ? 'translator.modeNlToQuery' : 'translator.modeQueryToNl')}
      className="ui-reveal rounded-[10px] border border-line bg-panel shadow-[var(--panel-shadow)]"
    >
      <div className="flex flex-wrap items-center gap-2 border-b border-panel-2 px-3 py-2">
        <span className="inline-flex items-center gap-1.5 text-xs font-medium text-fg">
          {isGenerate ? (
            <Sparkles size={13} aria-hidden className="shrink-0 text-accent-fg" />
          ) : (
            <BookOpenText size={13} aria-hidden className="shrink-0 text-info" />
          )}
          <span>{t(isGenerate ? 'translator.modeNlToQuery' : 'translator.modeQueryToNl')}</span>
        </span>
        <span className="rounded bg-panel-2 px-1.5 py-0.5 font-mono text-[11px] leading-4 text-muted">
          {dialectLabel}
        </span>
        <Badge tone={result.valid ? 'ok' : 'bad'} className="gap-1">
          {result.valid ? <CheckCircle2 size={11} aria-hidden /> : <XCircle size={11} aria-hidden />}
          <span>{t(result.valid ? 'translator.validSyntax' : 'translator.invalidSyntax')}</span>
        </Badge>
        {riskCount > 0 && (
          <Badge tone="warn" className="gap-1 tabular-nums">
            <AlertTriangle size={11} aria-hidden />
            <span>{t('translator.riskCount', { count: riskCount })}</span>
          </Badge>
        )}
        <div className="ml-auto flex items-center gap-1">
          <IconButton
            size="sm"
            label={t(collapsed ? 'translator.expand' : 'translator.collapse')}
            onClick={onToggleCollapse}
          >
            {collapsed ? <ChevronDown size={14} aria-hidden /> : <ChevronUp size={14} aria-hidden />}
          </IconButton>
          <IconButton size="sm" label={t('translator.close')} onClick={onClose}>
            <X size={14} aria-hidden />
          </IconButton>
        </div>
      </div>

      {!collapsed && (
        <div className="ui-scroll flex max-h-[42vh] flex-col gap-3 overflow-y-auto p-3 text-xs">
          {result.query && (
            <div className="flex flex-col gap-2 sm:flex-row sm:items-start">
              <pre className="m-0 min-w-0 flex-1 overflow-x-auto rounded-lg border border-line bg-code-bg px-3 py-2 font-mono text-[12px] leading-5 text-code-fg">
                <code>{result.query}</code>
              </pre>
              <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                <CopyButton text={result.query} label={t('translator.copyQuery')} size="sm" showText={false} />
                {isGenerate && submit && (
                  <Button
                    type="button"
                    size="sm"
                    variant={result.valid ? 'primary' : 'secondary'}
                    disabled={!result.query.trim()}
                    onClick={() => submit(result.query)}
                  >
                    <CornerDownLeft size={13} aria-hidden />
                    <span>{t(result.valid ? 'translator.applyAndRun' : 'translator.applyAnyway')}</span>
                  </Button>
                )}
              </div>
            </div>
          )}

          {applied && (
            <p role="status" className="m-0 inline-flex items-center gap-1.5 text-xs text-ok">
              <CheckCircle2 size={13} aria-hidden />
              <span>{t('translator.applied')}</span>
            </p>
          )}

          {!result.valid && result.syntax_error && (
            <div role="alert" className="flex items-start gap-2 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-xs leading-5 text-bad-text">
              <XCircle size={14} aria-hidden className="mt-0.5 shrink-0" />
              <span className="min-w-0 font-mono [overflow-wrap:anywhere]">{result.syntax_error}</span>
            </div>
          )}

          {result.explanation && (
            <div className="space-y-1">
              <div className="text-[11px] font-medium text-dim">{t('translator.explanationTitle')}</div>
              <p className="m-0 text-[13px] leading-5 text-fg [overflow-wrap:anywhere]">{result.explanation}</p>
            </div>
          )}

          {metrics.length > 0 && (
            <div className="space-y-1.5">
              <div className="text-[11px] font-medium text-dim">{t('translator.metricsUsedTitle')}</div>
              <div className="flex flex-wrap items-center gap-1.5">
                {metrics.map(metric => (
                  <span
                    key={metric}
                    className="rounded-md border border-line bg-panel-2 px-2 py-0.5 font-mono text-[11px] leading-4 text-fg"
                  >
                    {metric}
                  </span>
                ))}
              </div>
            </div>
          )}

          {clauses.length > 0 && (
            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2 text-[11px] font-medium text-dim">
                <span>{t('translator.clausesTitle')}</span>
                <span className="tabular-nums">{t('translator.clausesCount', { count: clauses.length })}</span>
              </div>
              <ol className="m-0 flex list-none flex-col gap-1.5 p-0">
                {clauses.map((clause, index) => (
                  <li
                    key={`${index}-${clause.expr}`}
                    className="flex flex-col gap-1 rounded-lg border border-panel-2 bg-bg/60 px-2.5 py-2 sm:flex-row sm:items-baseline sm:gap-2.5"
                  >
                    <span className="shrink-0 font-mono text-[11px] tabular-nums text-dim">
                      {String(index + 1).padStart(2, '0')}
                    </span>
                    <code className="shrink-0 rounded bg-code-bg px-1.5 py-0.5 font-mono text-[11px] leading-4 text-code-fg [overflow-wrap:anywhere] sm:max-w-[46%]">
                      {clause.expr}
                    </code>
                    <span className="min-w-0 flex-1 text-xs leading-5 text-muted [overflow-wrap:anywhere]">
                      {clause.meaning}
                    </span>
                  </li>
                ))}
              </ol>
            </div>
          )}

          {riskCount > 0 && (
            <div
              role="note"
              className="space-y-1.5 rounded-lg border border-warn/35 bg-warn-soft px-3 py-2 text-xs leading-5"
            >
              <div className="flex items-center gap-1.5 font-medium text-warn">
                <AlertTriangle size={13} aria-hidden className="shrink-0" />
                <span>{t('translator.riskWarningsTitle')}</span>
                <span className="tabular-nums text-[11px]">({riskCount})</span>
              </div>
              <ul className="m-0 list-disc space-y-1 pl-4 text-fg">
                {result.risk_warnings.map((warning, index) => (
                  <li key={index} className="[overflow-wrap:anywhere]">{warning}</li>
                ))}
              </ul>
            </div>
          )}

          {tips.length > 0 && (
            <div className="space-y-1.5 rounded-lg border border-info/25 bg-info-soft px-3 py-2 text-xs leading-5">
              <div className="flex items-center gap-1.5 font-medium text-info">
                <Lightbulb size={13} aria-hidden className="shrink-0" />
                <span>{t('translator.optimizationTipsTitle')}</span>
              </div>
              <ul className="m-0 list-disc space-y-1 pl-4 text-fg">
                {tips.map((tip, index) => (
                  <li key={index} className="[overflow-wrap:anywhere]">{tip}</li>
                ))}
              </ul>
            </div>
          )}
        </div>
      )}
    </section>
  );
}
