import { Info } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { dayKey, formatDateTime } from '../../../../lib/format';
import { useTimezone } from '../../../../lib/session';
import { Badge, Popover, PopoverContent, PopoverTrigger } from '../../../../ui';
import { chartSampling } from '../../../../ui/chart/seriesSampling';
import type { ChartBlockData } from '../../types';
import { usePageRenderContext } from '../RichText';

function formatWindow([start, end]: [number, number], timezone: string | undefined, detailed = false): string {
  const clock: Intl.DateTimeFormatOptions = { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' };
  if (detailed || end - start < 60_000) clock.second = '2-digit';
  const withDate: Intl.DateTimeFormatOptions = { ...clock, year: 'numeric', month: 'short', day: 'numeric' };
  const crossesDays = dayKey(start, timezone) !== dayKey(end, timezone);
  const first = formatDateTime(start, timezone, crossesDays || detailed ? withDate : clock);
  return start === end ? first : `${first}–${formatDateTime(end, timezone, crossesDays ? withDate : clock)}`;
}

export function ChartCoverageHint({ data, staticMode }: { data: ChartBlockData; staticMode: boolean }) {
  const { t } = useTranslation('reports');
  const { timezone: pageTimezone } = usePageRenderContext();
  const siteTimezone = useTimezone();
  const timezone = pageTimezone || siteTimezone;
  const { coverage } = data;
  if (!coverage) return null;

  const sampling = chartSampling(data);
  const partial = Math.max(coverage.partial, sampling.series.filter(s => s.notice === 'gaps').length);
  const observedOnly = sampling.notice === 'unknownStep' || data.series?.some(s => s.sampling === 'irregular');
  const summary = t(partial ? 'chart.coverage.summaryPartial' : observedOnly ? 'chart.coverage.observedOnly' : 'chart.coverage.summaryFull', {
    window: formatWindow(coverage.observed, timezone),
    total: coverage.total,
    partial,
  });
  if (staticMode) return <span className="max-w-[60%] truncate text-[11px] text-dim">{summary}</span>;

  return (
    <Popover>
      <PopoverTrigger
        title={summary}
        className="motion-fast inline-flex h-7 min-w-0 max-w-[60%] items-center gap-1 rounded-md px-1.5 text-[11px] text-dim transition-colors hover:bg-panel-2 hover:text-fg data-[state=open]:bg-panel-2 data-[state=open]:text-fg"
      >
        <Info size={13} aria-hidden className="shrink-0" />
        <span className="truncate">{summary}</span>
      </PopoverTrigger>
      <PopoverContent align="end" aria-label={t('chart.coverage.details')} className="max-h-[min(22rem,var(--radix-popover-content-available-height))] w-80 max-w-[calc(100vw-1rem)] overflow-auto">
        <p className="m-0 font-semibold text-fg">{t('chart.coverage.details')}</p>
        <ul className="m-0 mt-2 list-none divide-y divide-panel-2 p-0">
          {data.series?.map(({ label, coverage: detail, sampling: mode }, index) => detail && (
            <li key={index} className="space-y-1 py-2 last:pb-0">
              <div className="flex items-start justify-between gap-2">
                <span className="min-w-0 break-words font-medium text-fg">{label}</span>
                <Badge tone={sampling.series[index]?.notice === 'gaps' || detail.partial ? 'warn' : 'neutral'}>
                  {t(detail.partial ? 'chart.coverage.partial' : mode === 'irregular' ? 'chart.coverage.irregular'
                    : `chart.coverage.${sampling.series[index]?.notice ?? 'full'}`)}
                </Badge>
              </div>
              <p className="m-0 text-xs tabular-nums text-muted">
                {t('chart.coverage.observed', { window: formatWindow(detail.observed, timezone, true) })}
              </p>
              <p className="m-0 text-xs tabular-nums text-dim">
                {t('chart.coverage.queried', { window: formatWindow(detail.queried, timezone, true) })}
              </p>
            </li>
          ))}
        </ul>
      </PopoverContent>
    </Popover>
  );
}
