import type { TFunction } from 'i18next';
import { AlertTriangle, CheckCircle2, ChevronDown, ChevronRight, Clock, ShieldAlert, XCircle } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber, formatRecent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, Table, TBody, Td, Th, THead, Tr, type Tone } from '../../ui';
import type { BacktestResult } from './copilotApi';

const gradeTone = (grade: string): Tone => {
  if (grade === 'high') return 'bad';
  if (grade === 'medium') return 'warn';
  if (grade === 'low') return 'ok';
  return 'neutral';
};

function formatDuration(seconds: number, t: TFunction<'alertrules'>): string {
  if (seconds >= 3600) {
    const h = Math.floor(seconds / 3600);
    const m = Math.round((seconds % 3600) / 60);
    return m > 0 ? `${h}h ${m}m` : `${h}h`;
  }
  if (seconds >= 60) {
    return `${Math.round(seconds / 60)}m`;
  }
  return t('backtest.seconds', { value: seconds });
}

function formatLabels(labels: Record<string, string> | undefined): string {
  if (!labels) return '—';
  const entries = Object.entries(labels).filter(([k]) => k !== '__name__');
  if (entries.length === 0) return '{}';
  return entries.map(([k, v]) => `${k}="${v}"`).join(', ');
}

/** Crisp Prometheus historical backtest card; never fabricates numbers when Prometheus is unavailable. */
export function BacktestCard({ result, compact = false }: { result: BacktestResult; compact?: boolean }) {
  const { t } = useTranslation('alertrules');
  const timezone = useTimezone();
  const [showRecords, setShowRecords] = useState(false);
  const promUnavailable = !result.prometheus_available || !!result.prometheus_unavailable;
  const windows = result.firing_windows ?? [];
  const records = result.recording_rules ?? [];
  const noCoverage = result.evaluated_points === 0;
  const leftUnknown = result.left_boundary_unknown_count ?? 0;
  const partial = (result.unknown_points ?? 0) > 0 || leftUnknown > 0;
  const hasIssues = result.issues?.length > 0;
  const canReplay = result.valid && !hasIssues;
  const hasHistory = canReplay && !promUnavailable;

  return (
    <section
      aria-label={t('backtest.title')}
      className="ui-reveal flex flex-col gap-3 rounded-xl border border-line bg-bg/60 p-3.5"
    >
      <header className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          {result.valid ? (
            <CheckCircle2 size={15} aria-hidden className="shrink-0 text-ok" />
          ) : (
            <XCircle size={15} aria-hidden className="shrink-0 text-bad" />
          )}
          <h4 className="m-0 text-[13px] font-semibold text-fg">{t('backtest.title')}</h4>
          <Badge tone={result.valid ? 'ok' : 'bad'}>
            {t(result.valid ? 'backtest.valid' : 'backtest.invalid')}
          </Badge>
        </div>
        <span className="inline-flex items-center gap-1 text-xs tabular-nums text-muted">
          <Clock size={12} aria-hidden />
          {t('backtest.window')}: {result.window}
        </span>
      </header>

      {result.summary && result.evaluated_points == null && (
        <p className="m-0 text-xs leading-5 text-muted">{result.summary}</p>
      )}

      {hasIssues && (
        <ul role="alert" className="m-0 flex list-none flex-col gap-1 rounded-lg border border-bad-line bg-bad-soft/60 px-3 py-2 text-xs text-bad-text">
          {result.issues.map((issue, idx) => (
            <li key={idx} className="flex items-start gap-1.5">
              <AlertTriangle size={13} aria-hidden className="mt-0.5 shrink-0" />
              <span>{issue}</span>
            </li>
          ))}
        </ul>
      )}

      {canReplay && promUnavailable && (
        <div
          role="status"
          className="flex items-start gap-2 rounded-lg border border-warn/40 bg-warn-soft/50 px-3 py-2 text-xs leading-5 text-fg"
        >
          <ShieldAlert size={14} aria-hidden className="mt-0.5 shrink-0 text-warn" />
          <span>{t('backtest.promUnavailable')}</span>
        </div>
      )}

      {hasHistory && !noCoverage && (
        <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
          <div className="rounded-lg border border-panel-2 bg-panel/60 px-2.5 py-2">
            <div className="text-[11px] text-dim">{t('backtest.firingCount')}</div>
            <div className="mt-0.5 text-base font-semibold tabular-nums text-fg">
              {t('backtest.firingTimes', { count: result.firing_count })}
            </div>
          </div>
          <div className="rounded-lg border border-panel-2 bg-panel/60 px-2.5 py-2">
            <div className="text-[11px] text-dim">{t('backtest.seriesCount')}</div>
            <div className="mt-0.5 text-base font-semibold tabular-nums text-fg">
              {formatNumber(result.series_count)}
            </div>
          </div>
          <div className="rounded-lg border border-panel-2 bg-panel/60 px-2.5 py-2">
            <div className="text-[11px] text-dim">{t('backtest.cardinalityRisk')}</div>
            <div className="mt-1">
              <Badge tone={gradeTone(result.cardinality_risk)}>
                {t(`backtest.risk.${result.cardinality_risk}`, { defaultValue: result.cardinality_risk })}
              </Badge>
            </div>
          </div>
          <div className="rounded-lg border border-panel-2 bg-panel/60 px-2.5 py-2">
            <div className="text-[11px] text-dim">{t('backtest.noiseGrade')}</div>
            <div className="mt-1">
              <Badge tone={gradeTone(result.noise_grade)}>
                {t(`backtest.risk.${result.noise_grade}`, { defaultValue: result.noise_grade })}
              </Badge>
            </div>
          </div>
        </div>
      )}

      {hasHistory && result.evaluated_points != null && (
        <div role="status" className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs tabular-nums text-muted">
          {noCoverage ? (
            <span className="text-warn">{t('backtest.noCoverage')}</span>
          ) : (
            <>
              <span>{t('backtest.evaluated', { count: result.evaluated_points })}</span>
              {result.short_burst_count != null && (
                <span>{t('backtest.shortBursts', { count: result.short_burst_count })}</span>
              )}
            </>
          )}
          {!!result.evaluation_interval_seconds && (
            <span>{t(result.evaluation_interval_estimated ? 'backtest.estimatedInterval' : 'backtest.interval', {
              seconds: result.evaluation_interval_seconds,
            })}</span>
          )}
          {leftUnknown > 0 && (
            <span className="text-warn">{t('backtest.leftUnknown', { count: leftUnknown })}</span>
          )}
          {(result.unknown_points ?? 0) > 0 && (
            <span className="text-warn">
              {t('backtest.unknown', { count: result.unknown_points ?? 0, warmup: result.warmup_points ?? 0 })}
            </span>
          )}
        </div>
      )}

      {result.generated_promql && (
        <div className="flex flex-col gap-1">
          <span className="text-[11px] font-medium text-dim">{t('backtest.generatedPromql')}</span>
          <pre className="m-0 overflow-x-auto whitespace-pre-wrap break-all rounded-lg border border-line bg-code-bg px-2.5 py-2 font-mono text-[11px] leading-5 text-code-fg">
            {result.generated_promql}
          </pre>
        </div>
      )}

      {records.length > 0 && (
        <div className="flex flex-col gap-1">
          <button
            type="button"
            aria-expanded={showRecords}
            onClick={() => setShowRecords(open => !open)}
            className="motion-fast inline-flex w-fit items-center gap-1 text-xs font-medium text-muted transition-colors hover:text-fg"
          >
            {showRecords ? <ChevronDown size={13} aria-hidden /> : <ChevronRight size={13} aria-hidden />}
            {t('backtest.recordingRules', { count: records.length })}
          </button>
          {showRecords && (
            <ul className="m-0 flex list-none flex-col gap-1 rounded-lg border border-line bg-code-bg p-2 font-mono text-[11px] text-code-fg">
              {records.map((line, i) => (
                <li key={i} className="break-all leading-4">{line}</li>
              ))}
            </ul>
          )}
        </div>
      )}

      {hasHistory && !noCoverage && (
        <div className="flex flex-col gap-1.5">
          <span className="text-[11px] font-medium text-dim">
            {windows.length > 0 ? (
              result.firing_windows_truncated || windows.length < result.firing_count
                ? t('backtest.windowsLimited', { shown: windows.length, total: result.firing_count })
                : t('backtest.windowsTitle', { count: result.firing_count })
            ) : partial ? t('backtest.noObservedFirings') : t('backtest.windowsEmpty', { window: result.window })}
          </span>
          {windows.length > 0 && (
            <div className="max-h-48 overflow-auto rounded-lg border border-line bg-panel/40">
              <Table className={compact ? 'text-[11px]' : 'text-xs'}>
                <THead>
                  <Tr>
                    <Th>{t('backtest.colStart')}</Th>
                    <Th>{t('backtest.colDuration')}</Th>
                    <Th>{t('backtest.colPeak')}</Th>
                    <Th>{t('backtest.colLabels')}</Th>
                  </Tr>
                </THead>
                <TBody>
                  {windows.map((win, idx) => (
                    <Tr key={`${win.start}-${idx}`}>
                      <Td className="whitespace-nowrap tabular-nums text-muted">
                        {formatRecent(win.start, timezone)}
                      </Td>
                      <Td className="whitespace-nowrap tabular-nums">
                        {formatDuration(win.duration_seconds, t)}
                      </Td>
                      <Td className="whitespace-nowrap font-mono tabular-nums">
                        {win.peak === null ? '—' : formatNumber(win.peak, { maximumFractionDigits: 4 })}
                      </Td>
                      <Td className="max-w-[260px] truncate font-mono text-[11px] text-muted" title={formatLabels(win.labels)}>
                        {formatLabels(win.labels)}
                      </Td>
                    </Tr>
                  ))}
                </TBody>
              </Table>
            </div>
          )}
        </div>
      )}
    </section>
  );
}
