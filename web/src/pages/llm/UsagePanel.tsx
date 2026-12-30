import { ArrowRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatNumber } from '../../lib/format';
import { buttonClass, InfoTip } from '../../ui';
import { formatCoverage, reportedTokens } from '../usage/api';
import { useLlmUsage } from './api';

function formatCompactTokens(value: number): string {
  if (!Number.isFinite(value)) return '—';
  if (Math.abs(value) >= 1_000_000) return `${(value / 1_000_000).toFixed(1).replace(/\.0$/, '')}M`;
  if (Math.abs(value) >= 1_000) return `${(value / 1_000).toFixed(1).replace(/\.0$/, '')}k`;
  return String(Math.round(value));
}

function formatPct(ratio: number | null | undefined): string {
  if (ratio === null || ratio === undefined || !Number.isFinite(ratio)) return '—';
  return `${(ratio * 100).toFixed(1).replace(/\.0$/, '')}%`;
}

/** Compact summary strip linking straight to the full `/usage` analytics center. */
export function UsagePanel({ isAdmin: _isAdmin }: { isAdmin: boolean }) {
  const { t } = useTranslation(['llm', 'usage']);
  const usage = useLlmUsage(14);
  const data = usage.data;
  const isNotFound = usage.error instanceof ApiError && usage.error.status === 404;

  if (isNotFound) return null;

  const totals = data?.totals;
  const coverage = totals?.usage_coverage;
  const totalTokens = totals ? reportedTokens(totals.input + totals.cache_read + totals.cache_write + totals.output + totals.thinking, coverage) : null;

  return (
    <section
      aria-label={t('usage.summaryTitle')}
      className="flex min-h-[44px] flex-wrap items-center gap-x-6 gap-y-2 rounded-[var(--radius-panel)] border border-line bg-panel px-[var(--panel-gutter)] py-2"
    >
      <span className="shrink-0 text-[13px] font-semibold text-fg">{t('usage.summaryTitle')}</span>
      {usage.isPending && <span aria-hidden className="ui-skeleton h-3.5 w-48 rounded" />}
      {usage.isError && !data && (
        <span role="alert" className="text-xs text-bad-text">{t('usage.failed')}: {usage.error.message}</span>
      )}
      {data && (
        <div className="flex flex-wrap items-center gap-x-6 gap-y-1">
          <SummaryStat label={coverage?.missing_calls ? t('usage.kpi.reportedTokens') : t('usage.kpi.tokens')} value={totalTokens === null ? '—' : formatCompactTokens(totalTokens)} />
          {!!coverage?.missing_calls && (
            <div className="inline-flex items-center">
              <SummaryStat label={t('usage.kpi.complete')} value={formatCoverage(coverage.reported_ratio)} />
              <InfoTip>{t('usage:reporting.method')}</InfoTip>
            </div>
          )}
          <SummaryStat label={t('usage.kpi.cacheHit')} value={formatPct(data.totals.cache_hit_ratio)} />
          <SummaryStat label={t('usage.kpi.calls')} value={formatNumber(data.totals.calls)} />
          <SummaryStat label={t('usage.kpi.errorsRetries')} value={`${formatNumber(data.totals.errors)} / ${formatNumber(data.totals.retries)}`} />
        </div>
      )}
      <Link to="/usage" className={`${buttonClass({ size: 'sm', variant: 'ghost' })} ml-auto shrink-0`}>
        <span>{t('usage.openDashboard')}</span>
        <ArrowRight size={14} aria-hidden />
      </Link>
    </section>
  );
}

function SummaryStat({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex items-baseline gap-2">
      <span className="text-xs text-dim">{label}</span>
      <span className="text-sm font-semibold tabular-nums text-fg">{value}</span>
    </div>
  );
}
