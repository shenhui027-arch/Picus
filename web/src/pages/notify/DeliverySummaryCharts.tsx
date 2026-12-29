import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { dayKey } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import {
  ChartSkeleton,
  HorizontalBarChart,
  InteractiveChartFrame,
  LegendItem,
  Segmented,
  StackBar,
  TrendComboChart,
  type ChartSegment,
  type TrendSeries,
} from '../../ui';
import {
  isUnconfirmedDelivery,
  useDeliverySummary,
  type ChannelDeliverySummary,
  type Delivery,
  type DeliveryDailyPoint,
  type DeliverySummary,
  type DeliverySummaryDays,
} from './api';

const dayOptions: DeliverySummaryDays[] = [7, 14, 30];

function shortDay(ymd: string): string {
  return ymd.length >= 10 ? ymd.slice(5) : ymd;
}

/**
 * Fallback derivation ONLY when every delivery record is already loaded in memory.
 * Returns null if paginated so partial delivery rates are never misrepresented.
 */
export function deriveDeliverySummary(
  items: Delivery[],
  total: number,
  days: number,
  timezone: string | undefined,
  now = new Date(),
): Pick<DeliverySummary, 'daily' | 'by_channel' | 'by_event' | 'total'> | null {
  if (total > items.length) return null;
  const dates: string[] = [];
  // Step through calendar labels, including days with a daylight saving transition.
  const today = Date.parse(dayKey(now, timezone));
  for (let i = days - 1; i >= 0; i--) {
    dates.push(dayKey(today - i * 86_400_000, 'UTC'));
  }
  const byDate = new Map(dates.map(date => [date, {
    date, sent: 0, failed: 0, retrying: 0, pending: 0, held: 0, digested: 0, muted: 0, skipped: 0, unknown: 0, latSum: 0, latCount: 0,
  }]));
  const chMap = new Map<number, Omit<ChannelDeliverySummary, 'success_rate'> & { unknown: number }>();
  const byEvent: Record<string, number> = {};
  let inWindow = 0;

  for (const d of items) {
    const pt = byDate.get(dayKey(d.created_at, timezone));
    if (!pt) continue;
    inWindow += 1;
    const status = isUnconfirmedDelivery(d) ? 'unknown' : d.status;
    pt[status] += 1;
    byEvent[d.event] = (byEvent[d.event] ?? 0) + 1;
    const ch = chMap.get(d.channel_id) ?? { channel_id: d.channel_id, channel_name: d.channel_name, kind: '', total: 0, sent: 0, failed: 0, unknown: 0 };
    ch.total += 1;
    if (status === 'sent' || status === 'failed' || status === 'unknown') ch[status] += 1;
    chMap.set(d.channel_id, ch);

    if (status === 'sent' && d.sent_at) {
      const ms = Date.parse(d.sent_at) - Date.parse(d.created_at);
      if (Number.isFinite(ms) && ms >= 0) {
        pt.latSum += ms;
        pt.latCount += 1;
      }
    }
  }

  const daily: DeliveryDailyPoint[] = dates.map(date => {
    const p = byDate.get(date)!;
    return {
      date,
      sent: p.sent,
      failed: p.failed,
      retrying: p.retrying,
      pending: p.pending,
      held: p.held,
      digested: p.digested,
      muted: p.muted,
      skipped: p.skipped,
      unknown: p.unknown,
      avg_latency_ms: p.latCount > 0 ? p.latSum / p.latCount : null,
    };
  });

  const byChannel: ChannelDeliverySummary[] = [...chMap.values()]
    .sort((a, b) => b.total - a.total || a.channel_id - b.channel_id)
    .map(c => ({
      ...c,
      success_rate: c.sent + c.failed > 0 ? c.sent / (c.sent + c.failed) : null,
    }));

  return { total: inWindow, daily, by_channel: byChannel, by_event: byEvent };
}

export function DeliverySummaryCharts({
  deliveries,
  total,
}: {
  deliveries?: Delivery[];
  total: number;
}) {
  const { t } = useTranslation('notify');
  const timezone = useTimezone();
  const [days, setDays] = useState<DeliverySummaryDays>(14);
  const summary = useDeliverySummary(days, true);
  const missingApi = summary.error instanceof ApiError && summary.error.status === 404;

  const fallback = useMemo(
    () => (missingApi && deliveries ? deriveDeliverySummary(deliveries, total, days, timezone) : null),
    [days, deliveries, missingApi, timezone, total],
  );

  const effective = summary.data ?? fallback;
  const dates = useMemo(() => effective?.daily.map(p => shortDay(p.date)) ?? [], [effective]);

  const series = useMemo<TrendSeries[]>(() => {
    if (!effective) return [];
    const split = effective.daily.some(p => p.unknown !== undefined);
    const bars: TrendSeries[] = [
      { name: t('status.sent'), type: 'bar', stack: 'dlv', tone: 'ok', data: effective.daily.map(p => p.sent) },
      { name: t('status.failed'), type: 'bar', stack: 'dlv', tone: 'bad', data: effective.daily.map(p => p.failed) },
    ];
    if (split) bars.push({ name: t('status.unknown'), type: 'bar', stack: 'dlv', tone: 'warn', data: effective.daily.map(p => p.unknown ?? null) });
    return [
      ...bars,
      { name: t('status.retrying'), type: 'bar', stack: 'dlv', data: effective.daily.map(p => p.retrying) },
      { name: t('status.held'), type: 'bar', stack: 'dlv', tone: 'info', data: effective.daily.map(p => p.held) },
      { name: t('status.digested'), type: 'bar', stack: 'dlv', tone: 'accent', data: effective.daily.map(p => p.digested) },
      { name: t('status.muted'), type: 'bar', stack: 'dlv', tone: 'neutral', data: effective.daily.map(p => p.muted) },
      { name: t(split ? 'status.skipped' : 'summary.skippedOrUnknown'), type: 'bar', stack: 'dlv', data: effective.daily.map(p => p.skipped) },
      {
        name: t('summary.latency'),
        type: 'line',
        yAxisIndex: 1,
        tone: 'accent',
        data: effective.daily.map(p => (p.avg_latency_ms === null ? null : Math.round(p.avg_latency_ms))),
        showSymbol: effective.daily.length <= 14,
      },
    ];
  }, [effective, t]);

  const channelRateItems = useMemo(() => {
    return (effective?.by_channel ?? [])
      .filter(ch => ch.success_rate !== null)
      .map(ch => {
        const pct = Number((ch.success_rate! * 100).toFixed(1));
        return {
          key: String(ch.channel_id),
          label: ch.channel_name,
          value: pct,
          tone: pct >= 95 ? ('ok' as const) : pct >= 80 ? ('warn' as const) : ('bad' as const),
          detail: [`${pct}% (${ch.sent} / ${ch.sent + ch.failed})`, ch.unknown ? `${t('status.unknown')} ${ch.unknown}` : ''].filter(Boolean).join(' · '),
        };
      });
  }, [effective?.by_channel, t]);

  const eventSegments = useMemo<ChartSegment[]>(() => {
    const map = effective?.by_event ?? {};
    const tones: Record<string, ChartSegment['tone']> = {
      created: 'bad',
      reopened: 'warn',
      resolved: 'ok',
      conclusion: 'accent',
      workflow: 'info',
      updated: 'neutral',
      digest: 'neutral',
      test: 'neutral',
    };
    return Object.entries(map)
      .filter(([, value]) => value > 0)
      .sort((a, b) => b[1] - a[1])
      .map(([event, value]) => ({
        label: t(`event.${event}`, { defaultValue: event }),
        value,
        tone: tones[event] ?? 'neutral',
      }));
  }, [effective?.by_event, t]);

  if (summary.isError && !missingApi && !summary.data) return null;

  return (
    <div className="border-b border-line px-4 py-3">
      <InteractiveChartFrame
        title={t('summary.title')}
        collapsible
        showTableToggle={false}
        extra={
          <Segmented
            label={t('summary.title')}
            value={String(days)}
            onChange={v => setDays(Number(v) as DeliverySummaryDays)}
            options={dayOptions.map(d => ({ value: String(d), label: t('summary.days', { count: d }) }))}
          />
        }
      >
        {summary.isPending && !summary.data ? (
          <ChartSkeleton variant="bar" height={210} />
        ) : missingApi && !fallback ? (
          <p className="m-0 py-2 text-xs text-muted">{t('summary.unavailable')}</p>
        ) : effective ? (
          effective.total === 0 ? (
            <p className="m-0 py-4 text-center text-xs text-muted">{t('summary.empty')}</p>
          ) : (
            <div className="space-y-3">
              {missingApi && fallback && (
                <p className="m-0 text-xs text-muted">{t('summary.fallback')}</p>
              )}
              <div className="grid gap-4 lg:grid-cols-[minmax(0,1.5fr)_minmax(0,1fr)]">
                <TrendComboChart
                  sourceKey={`notify-deliveries-${days}`}
                  ariaLabel={t('summary.title')}
                  dates={dates}
                  series={series}
                  height={210}
                  yAxis={[{ minInterval: 1 }, { name: 'ms', minInterval: 1 }]}
                  emptyText={t('summary.empty')}
                />
                <div className="flex min-w-0 flex-col gap-3">
                  {channelRateItems.length > 0 ? (
                    <HorizontalBarChart
                      sourceKey={`notify-channel-rate-${days}`}
                      ariaLabel={t('summary.channelRate')}
                      title={t('summary.channelRate')}
                      items={channelRateItems}
                      unit="%"
                    />
                  ) : (
                    <HorizontalBarChart
                      sourceKey={`notify-channel-vol-${days}`}
                      ariaLabel={t('summary.channelVolume')}
                      title={t('summary.channelVolume')}
                      items={(effective.by_channel ?? []).filter(c => c.total > 0).map(c => ({
                        key: String(c.channel_id),
                        label: c.channel_name,
                        value: c.total,
                        tone: 'neutral',
                      }))}
                      emptyText={t('summary.empty')}
                    />
                  )}
                  {eventSegments.length > 0 && (
                    <div className="space-y-1.5">
                      <div className="text-xs font-medium text-muted">{t('summary.events')}</div>
                      <StackBar subject={t('summary.events')} segments={eventSegments} />
                      <div className="flex flex-wrap gap-x-3 gap-y-1">
                        {eventSegments.map(seg => <LegendItem key={seg.label} segment={seg} />)}
                      </div>
                    </div>
                  )}
                </div>
              </div>
            </div>
          )
        ) : null}
      </InteractiveChartFrame>
    </div>
  );
}
