import { ArrowRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatNumber } from '../../lib/format';
import { buttonClass, EmptyState, Panel, SkeletonRows } from '../../ui';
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
  const { t } = useTranslation('llm');
  const usage = useLlmUsage(14);
  const data = usage.data;
  const isNotFound = usage.error instanceof ApiError && usage.error.status === 404;

  if (isNotFound) return null;

  const totals = data?.totals;
  const totalTokens = totals ? totals.input + totals.cache_read + totals.cache_write + totals.output + totals.thinking : null;

  return (
    <Panel
      title={t('usage.summaryTitle')}
      actions={(
        <Link to="/usage" className={buttonClass({ size: 'sm', variant: 'secondary' })}>
          <span>{t('usage.openDashboard')}</span>
          <ArrowRight size={14} aria-hidden />
        </Link>
      )}
    >
      <div className="px-[var(--panel-gutter)] py-3">
        {usage.isPending && <SkeletonRows rows={1} label={t('usage.loading')} />}
        {usage.isError && !data && (
          <EmptyState compact title={t('usage.failed')}>
            {usage.error.message}
          </EmptyState>
        )}
        {data && (
          <div className="flex flex-wrap items-center gap-x-8 gap-y-2">
            <SummaryStat label={t('usage.kpi.tokens')} value={totalTokens === null ? '—' : formatCompactTokens(totalTokens)} />
            <SummaryStat label={t('usage.kpi.cacheHit')} value={formatPct(data.totals.cache_hit_ratio)} />
            <SummaryStat label={t('usage.kpi.calls')} value={formatNumber(data.totals.calls)} />
            <SummaryStat label={t('usage.kpi.errorsRetries')} value={`${formatNumber(data.totals.errors)} / ${formatNumber(data.totals.retries)}`} />
          </div>
        )}
      </div>
    </Panel>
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
