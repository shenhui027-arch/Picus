import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { ScrollText } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate } from 'react-router';
import { useAssetJump } from './AssetReturn';
import { formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { BlockError, StatusPill, Tooltip, TrendComboChart, type TrendSeries } from '../../ui';
import { HomePanel, panelLink } from '../home/parts';
import { errorMessage, formatTime, logLevelTone, useTelemetryConfig, type TimeRange } from '../telemetry/common';
import { hostLogQuery, scopedLogsHref } from '../telemetry/links';
import { scopedLokiQuery } from '../telemetry/logExplore';
import { toLogBuckets } from '../telemetry/logBuckets';
import { fetchLogs, fetchVolume } from '../telemetry/logsApi';
import { Missing, Rows } from './blocks';

const shown = 8;

/** The latest lines this machine logged in the page's range, with how many there were in all. */
export function HostLogs({ host, range }: { host: string; range: TimeRange }) {
  const jump = useAssetJump();
  const navigate = useNavigate();
  const { t } = useTranslation(['devices', 'telemetry']);
  const timeZone = useTimezone();
  const config = useTelemetryConfig();
  const query = scopedLokiQuery(hostLogQuery(host, config.data?.loki_service_label));
  // The same keys as the logs page, so following the link there finds these answers already in hand.
  const logs = useQuery({ queryKey: ['telemetry', 'logs', 'query', query, range.start, range.end], queryFn: () => fetchLogs(query, range), enabled: !!config.data, placeholderData: keepPreviousData, staleTime: 30_000, retry: false });
  const volume = useQuery({ queryKey: ['telemetry', 'logs', 'volume', query, range.start, range.end], queryFn: () => fetchVolume(query, range), enabled: !!config.data, placeholderData: keepPreviousData, staleTime: 30_000, retry: false });
  const lines = (logs.data?.items ?? []).slice(0, shown);
  const total = volume.data?.count;

  const volumeChart = useMemo(() => {
    if (!volume.data || volume.data.count <= 0 || !volume.data.items?.length) return null;
    const buckets = toLogBuckets(volume.data, range);
    const stepMs = Math.max(1, volume.data.step) * 1000;
    const baseMode = range.end - range.start >= 86400 ? 'date' : 'minute';
    const rawDates = buckets.map(b => formatTime(b.time, timeZone, baseMode));
    const hasDup = new Set(rawDates).size !== rawDates.length;
    const dates = hasDup ? buckets.map(b => formatTime(b.time, timeZone, range.end - range.start >= 86400 ? 'date' : 'time')) : rawDates;
    const series: TrendSeries[] = [
      { name: t('telemetry:logs.volume.levels.error'), data: buckets.map(b => b.error), type: 'bar', stack: 'logs', tone: 'bad' },
      { name: t('telemetry:logs.volume.levels.warn'), data: buckets.map(b => b.warn), type: 'bar', stack: 'logs', tone: 'warn' },
      { name: t('telemetry:logs.volume.levels.other'), data: buckets.map(b => b.other), type: 'bar', stack: 'logs', tone: 'accent' },
    ];
    return { buckets, dates, series, stepMs };
  }, [volume.data, range, timeZone, t]);

  return (
    <HomePanel
      title={t('logs.title')}
      count={total}
      warning={logs.data && logs.isError ? errorMessage(logs.error) : undefined}
      action={<Link state={jump} to={scopedLogsHref({ host, from: range.start, to: range.end })} className={`${panelLink} inline-flex items-center gap-1.5`}><ScrollText size={14} aria-hidden />{t('logs.open')}</Link>}
    >
      {volumeChart && (
        <div className="border-b border-panel-2 px-4 py-3">
          <TrendComboChart
            sourceKey={`host-logs:${host}`}
            ariaLabel={t('telemetry:logs.volume.chart')}
            dates={volumeChart.dates}
            series={volumeChart.series}
            height={148}
            syncGroup={`host-telemetry-${host}`}
            rangeActionLabel={t('telemetry:logs.volume.zoomRange')}
            onRangeSelect={(fromLabel, toLabel) => {
              const lo = volumeChart.dates.indexOf(fromLabel);
              const hi = volumeChart.dates.lastIndexOf(toLabel);
              if (lo < 0 || hi < lo) return;
              const from = Math.floor((volumeChart.buckets[lo].time - volumeChart.stepMs) / 1000);
              const to = Math.ceil(volumeChart.buckets[hi].time / 1000);
              void navigate(scopedLogsHref({ host, from, to }), { state: jump });
            }}
          />
        </div>
      )}
      {config.isError && !config.data ? (
        <BlockError message={errorMessage(config.error)} onRetry={() => void config.refetch()} />
      ) : logs.isError && !logs.data ? (
        <BlockError message={errorMessage(logs.error)} onRetry={() => void logs.refetch()} />
      ) : !logs.data ? (
        <Rows count={2} height="h-5" />
      ) : lines.length === 0 ? (
        <Missing>{t('logs.none')}</Missing>
      ) : (
        <div className="overflow-x-auto">
          <table aria-label={t('logs.title')} className="block w-full table-fixed border-collapse font-mono text-xs leading-5 @[620px]:table">
            <colgroup className="hidden @[620px]:table-column-group"><col className="w-[88px]" /><col className="w-[72px]" /><col className="w-[136px]" /><col /></colgroup>
            <thead className="sr-only">
              <tr><th>{t('logs.time')}</th><th>{t('logs.level')}</th><th>{t('logs.service')}</th><th>{t('logs.message')}</th></tr>
            </thead>
            <tbody className="block @[620px]:table-row-group">
              {lines.map((line, index) => (
                <tr key={`${index}-${line.time}`} className="grid grid-cols-[auto_auto_minmax(0,1fr)] items-baseline border-t border-panel-2 align-top first:border-t-0 @[620px]:table-row">
                  <td className="whitespace-nowrap py-1.5 pl-4 pr-2 text-muted">
                    <Tooltip content={formatTime(line.time, timeZone, 'date')}><span tabIndex={0}>{formatTime(line.time, timeZone, 'time')}</span></Tooltip>
                  </td>
                  <td className="px-2 py-1.5">{line.level ? <StatusPill tone={logLevelTone(line.level)}>{line.level}</StatusPill> : <span className="text-dim">—</span>}</td>
                  <td className="truncate px-2 py-1.5 text-muted">{line.service || '—'}</td>
                  <td className="col-span-full min-w-0 px-4 pb-2 @[620px]:py-1.5 @[620px]:pl-2">
                    <Tooltip content={<span className="break-all font-mono">{line.line}</span>}>
                      <span tabIndex={0} className="line-clamp-2 rounded-sm outline-offset-2 [overflow-wrap:anywhere] @[620px]:block @[620px]:truncate">{line.line}</span>
                    </Tooltip>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          {volume.isError && <p className="border-t border-panel-2 px-4 py-1.5 text-xs text-dim">{t('logs.countFailed')}</p>}
          {total !== undefined && total > lines.length && <p className="border-t border-panel-2 px-4 py-1.5 text-xs text-dim">{t('logs.more', { shown: lines.length, total: formatNumber(total) })}</p>}
        </div>
      )}
    </HomePanel>
  );
}
