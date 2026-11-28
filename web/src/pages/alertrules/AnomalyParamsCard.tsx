import { Lock } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { Badge, Tooltip } from '../../ui';
import { formatUnit } from '../telemetry/common';
import { type AnomalyInfo } from './api';

/** Formats a [0, 1] coverage ratio as a percentage string without the `%` suffix. */
export function formatCoveragePercent(ratio: number): string {
  return formatNumber(Math.round(ratio * 1000) / 10, { maximumFractionDigits: 1 });
}

const missing = <span className="text-dim">—</span>;

/** Read-only parameter summary card for an anomaly detection rule, linking to the catalog for edits. */
export function AnomalyParamsCard({ anomaly, duration }: { anomaly: AnomalyInfo; duration: string }) {
  const { t } = useTranslation('alertrules');
  const recordEntries = Object.entries(anomaly.records ?? {});
  const growth = anomaly.growth;
  const method = growth ? 'growth' : anomaly.weekly ? 'weekly' : 'baseline';

  return (
    <section
      aria-label={t('anomaly.params')}
      aria-readonly="true"
      className="flex flex-col gap-3 rounded-[10px] border border-line bg-bg/50 p-3.5"
    >
      <header className="flex flex-wrap items-center gap-2">
        <h3 className="m-0 text-[13px] font-semibold text-fg">{t('anomaly.params')}</h3>
        <span className="text-xs text-muted">
          {t(`anomaly.method.${method}`)}
        </span>
        <span className="ml-auto">
          <Tooltip content={t('anomaly.readonly')}>
            <span tabIndex={0} className="inline-flex rounded">
              <Badge tone="neutral">
                <span className="inline-flex items-center gap-1">
                  <Lock size={11} aria-hidden />
                  {t('readonly.label')}
                </span>
              </Badge>
            </span>
          </Tooltip>
        </span>
      </header>

      <div className="flex flex-col gap-1">
        <span className="text-xs text-dim">{t('anomaly.field.signal')}</span>
        <pre className="m-0 max-h-28 overflow-auto whitespace-pre-wrap break-all rounded-md bg-code-bg px-2.5 py-2 font-mono text-xs leading-5 text-code-fg">
          {anomaly.signal}
        </pre>
      </div>

      <dl className="m-0 grid grid-cols-[minmax(84px,max-content)_minmax(0,1fr)] gap-x-4 gap-y-2 text-[13px] leading-5">
        <dt className="text-dim">{t('anomaly.field.by')}</dt>
        <dd className="m-0 flex min-w-0 flex-wrap gap-1">
          {anomaly.by.length > 0
            ? anomaly.by.map(label => (
              <span key={label} className="rounded bg-panel-2 px-1.5 py-0.5 font-mono text-xs text-fg">
                {label}
              </span>
            ))
            : missing}
        </dd>

        <dt className="text-dim">{t('anomaly.field.unit')}</dt>
        <dd className="m-0 font-mono text-xs text-fg">{anomaly.unit || '—'}</dd>

        {growth ? (
          <>
            <dt className="text-dim">{t('anomaly.field.growthWindow')}</dt>
            <dd className="m-0 text-fg">
              {t('anomaly.field.growthWindowValue', { window: growth.window, start: growth.start_window })}
            </dd>

            <dt className="text-dim">{t('anomaly.field.rise')}</dt>
            <dd className="m-0 text-fg">
              {t('anomaly.field.riseValue', {
                percent: formatNumber(growth.min_rise_ratio * 100, { maximumFractionDigits: 1 }),
                min: formatUnit(anomaly.absolute_min, anomaly.unit),
              })}
            </dd>

            <dt className="text-dim">{t('anomaly.field.yesterday')}</dt>
            <dd className="m-0 text-fg">
              {t('anomaly.field.yesterdayValue', {
                ratio: formatNumber(anomaly.ratio, { maximumFractionDigits: 4 }),
                window: growth.day_window,
              })}
            </dd>

            <dt className="text-dim">{t('anomaly.field.recovery')}</dt>
            <dd className="m-0 text-fg">
              {t('anomaly.field.recoveryValue', {
                window: anomaly.baseline_window,
                quantile: formatNumber(anomaly.quantile, { maximumFractionDigits: 4 }),
                exclude: anomaly.exclude_recent,
              })}
            </dd>
          </>
        ) : (
          <>
          <dt className="text-dim">{t('anomaly.field.baseline')}</dt>
          <dd className="m-0 text-fg">
            {t('anomaly.field.baselineValue', {
              window: anomaly.baseline_window,
              quantile: formatNumber(anomaly.quantile, { maximumFractionDigits: 4 }),
              exclude: anomaly.exclude_recent,
            })}
          </dd>

          <dt className="text-dim">{t('anomaly.field.weekly')}</dt>
          <dd className={anomaly.weekly ? 'm-0 text-fg' : 'm-0 text-dim'}>
            {anomaly.weekly
              ? t('anomaly.field.weeklyValue', { window: anomaly.weekly_window || '—' })
              : t('anomaly.field.weeklyOff')}
          </dd>

          <dt className="text-dim">{t('anomaly.field.ratio')}</dt>
          <dd className="m-0 text-fg">
            {t('anomaly.field.ratioValue', { ratio: formatNumber(anomaly.ratio, { maximumFractionDigits: 4 }) })}
          </dd>

          <dt className="text-dim">{t('anomaly.field.absoluteMin')}</dt>
          <dd className="m-0 font-mono text-xs tabular-nums text-fg">
            {formatUnit(anomaly.absolute_min, anomaly.unit)}
          </dd>
          </>
        )}

        <dt className="text-dim">{t('anomaly.field.volumeMin')}</dt>
        <dd className={anomaly.volume_min != null ? 'm-0 text-fg' : 'm-0 text-dim'}>
          {anomaly.volume_min != null
            ? t('anomaly.field.volumeMinValue', { value: formatNumber(anomaly.volume_min, { maximumFractionDigits: 4 }) })
            : t('anomaly.field.volumeNone')}
        </dd>

        <dt className="text-dim">{t('anomaly.field.for')}</dt>
        <dd className="m-0 font-mono text-xs tabular-nums text-fg">{duration || t('forNow')}</dd>

        <dt className="text-dim">{t('anomaly.field.coverage')}</dt>
        <dd className="m-0 text-fg">
          {t('anomaly.field.coverageValue', { percent: formatCoveragePercent(anomaly.min_coverage) })}
        </dd>

        {!growth && (
          <>
            <dt className="text-dim">{t('anomaly.field.newNormal')}</dt>
            <dd className={anomaly.new_normal_after ? 'm-0 text-fg' : 'm-0 text-dim'}>
              {anomaly.new_normal_after
                ? t('anomaly.field.newNormalValue', { duration: anomaly.new_normal_after })
                : t('anomaly.field.newNormalOff')}
            </dd>
          </>
        )}

        {recordEntries.length > 0 && (
          <>
            <dt className="text-dim">{t('anomaly.field.records')}</dt>
            <dd className="m-0 flex min-w-0 flex-col gap-1">
              {recordEntries.map(([part, recordName]) => (
                <div key={part} className="flex min-w-0 items-baseline gap-2 font-mono text-xs">
                  <span className="shrink-0 text-dim">{part}</span>
                  <span className="min-w-0 truncate text-muted" title={recordName}>{recordName}</span>
                </div>
              ))}
            </dd>
          </>
        )}
      </dl>

      <footer className="flex flex-wrap items-center justify-between gap-2 border-t border-panel-2 pt-2.5">
        <span className="text-xs text-dim">{t('anomaly.readonly')}</span>
        {/* No generic catalog editor in the console yet: point at the site catalog directory. */}
        <span className="text-xs text-dim">
          {t('anomaly.editInCatalog')} <code className="font-mono">catalog.d/anomaly-rules/{anomaly.rule}</code>
        </span>
      </footer>
    </section>
  );
}
