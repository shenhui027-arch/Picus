import { AlertTriangle, CheckCircle2, ChevronDown, ChevronRight, Clock, History, RefreshCw, ShieldAlert } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ApiError } from '../../lib/api';
import { useIsAdmin } from '../../lib/session';
import { Badge, Button, buttonClass, EmptyState } from '../../ui';
import { errorMessage, SourceErrorState } from './common';
import type { LogCoverage, LogQueryResult } from './logsApi';

export type LogCoverageStateKind =
  | 'ok'
  | 'verified_empty'
  | 'partial'
  | 'partial_shards_failed'
  | 'cursor_expired'
  | 'forbidden'
  | 'timeout'
  | 'unreachable';

const forbiddenCodes = new Set([
  'telemetry.log_source_forbidden',
  'telemetry.index_not_allowed',
  'telemetry.environment_mismatch',
]);

/**
 * Classifies a structured ES/OpenSearch log query response/error into an explicit semantic state.
 * Never conflates shard failure, timeout, permission denial, or cursor expiry with verified zero hits.
 */
export function classifyLogState(
  result: LogQueryResult | undefined,
  error: unknown,
): LogCoverageStateKind {
  if (error instanceof ApiError) {
    if (error.status === 410 || error.code === 'telemetry.cursor_expired') return 'cursor_expired';
    if (error.status === 403 || (error.code !== undefined && forbiddenCodes.has(error.code))) return 'forbidden';
    if (error.status === 504 || error.code === 'telemetry.query_timeout') return 'timeout';
    return 'unreachable';
  }
  if (error) return 'unreachable';
  if (!result) return 'ok';

  const status = result.status ?? result.coverage?.status;
  const cov = result.coverage;

  if (status === 'cursor_expired') return 'cursor_expired';
  if (status === 'forbidden') return 'forbidden';
  if (status === 'timeout' || cov?.timed_out === true) return 'timeout';
  if (status === 'partial_shards_failed' || (cov && cov.shards_failed > 0)) return 'partial_shards_failed';
  if (status === 'unreachable') return 'unreachable';
  if (status === 'partial' || cov?.complete === false) return 'partial';

  if (result.items.length === 0 && result.total === 0) {
    if (cov && cov.complete === true && status === 'complete') return 'verified_empty';
  }
  return 'ok';
}

export function LogCoverageBanner({
  coverage,
  state,
  error,
  onRestartQuery,
  onRetry,
  compact = false,
}: {
  coverage?: LogCoverage;
  state: LogCoverageStateKind;
  error?: unknown;
  onRestartQuery?: () => void;
  onRetry?: () => void;
  compact?: boolean;
}) {
  const { t } = useTranslation('telemetry');
  const [expanded, setExpanded] = useState(false);

  if (state === 'ok' || state === 'verified_empty') return null;

  if (state === 'cursor_expired') {
    return (
      <div
        role="alert"
        className={`flex flex-wrap items-center gap-3 border-b border-warn/30 bg-warn-soft/70 text-[13px] ${compact ? 'rounded-lg border px-3 py-2' : 'px-4 py-2.5 md:px-5'}`}
      >
        <History size={16} aria-hidden className="shrink-0 text-warn" />
        <div className="min-w-0 flex-1">
          <p className="m-0 font-medium text-fg">{t('logs.coverage.cursorExpiredTitle')}</p>
          <p className="m-0 mt-0.5 text-xs text-muted">{t('logs.coverage.cursorExpiredHint')}</p>
        </div>
        {onRestartQuery && (
          <Button size="sm" variant="primary" onClick={onRestartQuery}>
            <RefreshCw size={13} aria-hidden />
            {t('logs.coverage.restartQuery')}
          </Button>
        )}
      </div>
    );
  }

  if (state === 'partial' || state === 'partial_shards_failed') {
    const failedShards = state === 'partial_shards_failed';
    const errors = failedShards ? coverage?.shard_errors ?? [] : [];
    const okCount = coverage?.shards_successful ?? 0;
    const totalCount = coverage?.shards_total ?? 0;
    const failedCount = coverage?.shards_failed ?? errors.length;
    return (
      <div
        role="alert"
        className={`border-b border-warn/35 bg-warn-soft/70 text-[13px] ${compact ? 'rounded-lg border px-3 py-2' : 'px-4 py-2.5 md:px-5'}`}
      >
        <div className="flex flex-wrap items-start gap-2.5">
          <AlertTriangle size={16} aria-hidden className="mt-0.5 shrink-0 text-warn" />
          <div className="min-w-0 flex-1 space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="font-semibold text-fg">{t(failedShards ? 'logs.coverage.partialShardsTitle' : 'logs.coverage.partialTitle')}</span>
              {failedShards && <Badge tone="warn">
                <span className="tabular-nums">
                  {t('logs.coverage.shardsRatio', { successful: okCount, total: totalCount })}
                </span>
              </Badge>}
              {failedShards && failedCount > 0 && (
                <span className="text-xs tabular-nums text-warn">
                  {t('logs.coverage.shardsFailed', { count: failedCount })}
                </span>
              )}
            </div>
            <p className="m-0 text-xs text-muted">{t(failedShards ? 'logs.coverage.partialShardsHint' : 'logs.coverage.partialHint')}</p>
            {errors.length > 0 && (
              <div className="pt-1">
                <button
                  type="button"
                  aria-expanded={expanded}
                  onClick={() => setExpanded(v => !v)}
                  className="inline-flex items-center gap-1 text-xs font-medium text-fg hover:text-accent-fg"
                >
                  {expanded ? <ChevronDown size={13} aria-hidden /> : <ChevronRight size={13} aria-hidden />}
                  <span>{t('logs.coverage.shardErrorsToggle', { count: errors.length })}</span>
                </button>
                {expanded && (
                  <ul className="mt-1.5 space-y-1 rounded-md border border-warn/25 bg-bg/70 p-2 font-mono text-[11px] leading-4">
                    {errors.map((err, idx) => (
                      <li key={`${err.index ?? 'idx'}-${err.shard}-${idx}`} className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
                        <span className="font-semibold text-fg">
                          {err.index || '—'}
                          <span className="tabular-nums text-muted"> #{err.shard}</span>
                        </span>
                        {err.type && <span className="text-dim">[{err.type}]</span>}
                        <span className="break-all text-muted">{err.reason}</span>
                      </li>
                    ))}
                  </ul>
                )}
              </div>
            )}
          </div>
          {onRetry && (
            <Button size="sm" variant="ghost" onClick={onRetry}>
              {t('common.retry')}
            </Button>
          )}
        </div>
      </div>
    );
  }

  if (state === 'timeout') {
    return (
      <div
        role="alert"
        className={`flex flex-wrap items-center gap-3 border-b border-bad/30 bg-bad-soft/60 text-[13px] ${compact ? 'rounded-lg border px-3 py-2' : 'px-4 py-2.5 md:px-5'}`}
      >
        <Clock size={16} aria-hidden className="shrink-0 text-bad" />
        <div className="min-w-0 flex-1">
          <p className="m-0 font-semibold text-bad-text">{t('logs.coverage.timeoutTitle')}</p>
          <p className="m-0 mt-0.5 text-xs text-muted">
            {error ? errorMessage(error) : t('logs.coverage.timeoutHint')}
          </p>
        </div>
        {onRetry && (
          <Button size="sm" onClick={onRetry}>
            {t('common.retry')}
          </Button>
        )}
      </div>
    );
  }

  if (state === 'forbidden') {
    return (
      <div
        role="alert"
        className={`flex flex-wrap items-center gap-3 border-b border-bad/30 bg-bad-soft/60 text-[13px] ${compact ? 'rounded-lg border px-3 py-2' : 'px-4 py-2.5 md:px-5'}`}
      >
        <ShieldAlert size={16} aria-hidden className="shrink-0 text-bad" />
        <div className="min-w-0 flex-1">
          <p className="m-0 font-semibold text-bad-text">{t('logs.coverage.forbiddenTitle')}</p>
          <p className="m-0 mt-0.5 text-xs text-muted">
            {error ? errorMessage(error) : t('logs.coverage.forbiddenHint')}
          </p>
        </div>
      </div>
    );
  }

  return null;
}

/** Full-area state panel when there are no log rows to render for a structured ES/OS query. */
export function StructuredLogEmptyOrError({
  state,
  coverage,
  error,
  onRetry,
  onRestartQuery,
  onResetFilters,
}: {
  state: LogCoverageStateKind;
  coverage?: LogCoverage;
  error?: unknown;
  onRetry: () => void;
  onRestartQuery: () => void;
  onResetFilters?: () => void;
}) {
  const { t } = useTranslation('telemetry');
  const isAdmin = useIsAdmin();

  if (state === 'cursor_expired') {
    return (
      <EmptyState
        tone="bad"
        icon={<History size={24} />}
        title={t('logs.coverage.cursorExpiredTitle')}
        action={
          <Button size="sm" variant="primary" onClick={onRestartQuery}>
            <RefreshCw size={13} aria-hidden />
            {t('logs.coverage.restartQuery')}
          </Button>
        }
      >
        {t('logs.coverage.cursorExpiredHint')}
      </EmptyState>
    );
  }

  if (state === 'forbidden') {
    return (
      <EmptyState
        tone="bad"
        icon={<ShieldAlert size={24} />}
        title={t('logs.coverage.forbiddenTitle')}
        action={
          <span className="flex flex-wrap items-center gap-2">
            {isAdmin && (
              <Link to="/settings/datasources" className={buttonClass({ size: 'sm' })}>
                {t('common.configureSource')}
              </Link>
            )}
            <Button size="sm" onClick={onRetry}>{t('common.retry')}</Button>
          </span>
        }
      >
        {error ? errorMessage(error) : t('logs.coverage.forbiddenHint')}
      </EmptyState>
    );
  }

  if (state === 'timeout') {
    return (
      <EmptyState
        tone="bad"
        icon={<Clock size={24} />}
        title={t('logs.coverage.timeoutTitle')}
        action={<Button size="sm" onClick={onRetry}>{t('common.retry')}</Button>}
      >
        {error ? errorMessage(error) : t('logs.coverage.timeoutHint')}
      </EmptyState>
    );
  }

  if (state === 'partial' || state === 'partial_shards_failed') {
    return (
      <EmptyState
        tone="bad"
        icon={<AlertTriangle size={24} />}
        title={t(state === 'partial' ? 'logs.coverage.unverifiedEmpty' : 'logs.coverage.partialZeroTitle')}
        action={<Button size="sm" onClick={onRetry}>{t('common.retry')}</Button>}
      >
        {state === 'partial' ? t('logs.coverage.partialHint') : t('logs.coverage.partialZeroHint', {
          successful: coverage?.shards_successful ?? 0,
          total: coverage?.shards_total ?? 0,
        })}
      </EmptyState>
    );
  }

  if (state === 'unreachable' || error) {
    return <SourceErrorState error={error} onRetry={onRetry} />;
  }

  if (state === 'verified_empty') {
    return (
      <EmptyState
        icon={<CheckCircle2 size={24} className="text-ok" />}
        title={t('logs.coverage.verifiedZeroTitle')}
        action={onResetFilters && <Button size="sm" onClick={onResetFilters}>{t('logs.table.resetQuery')}</Button>}
      >
        {coverage && coverage.shards_total > 0
          ? t('logs.coverage.verifiedZeroDetail', {
              successful: coverage.shards_successful,
              total: coverage.shards_total,
            })
          : t('logs.coverage.verifiedZeroHint')}
      </EmptyState>
    );
  }

  return (
    <EmptyState
      title={t('logs.table.empty')}
      action={onResetFilters && <Button size="sm" onClick={onResetFilters}>{t('logs.table.resetQuery')}</Button>}
    />
  );
}
