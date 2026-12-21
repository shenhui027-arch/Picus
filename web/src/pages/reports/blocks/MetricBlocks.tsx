import { RangePick } from '../../../ui/chart/RangePick';
import { ArrowDownRight, ArrowRight, ArrowUpRight, Minus } from 'lucide-react';
import type { TFunction } from 'i18next';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { dayKey, formatDateTime } from '../../../lib/format';
import { useTimezone } from '../../../lib/session';
import { Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';
import { formatMetricValue, formatRelativePercent, formatSignedDelta, splitMetricValue } from '../format';
import { usePageLabels } from '../labels';
import { POSTMORTEM_KPI_PICKS, POSTMORTEM_TIMING_PICKS } from './postmortemTables';
import { RefChips, usePageRenderContext, type RefSourceMeta } from './RichText';
import type {
  ComparisonBlockData,
  ResolvedBlock,
  ResolvedComparison,
  ResolvedField,
  StatsBlockData,
} from '../types';

function fieldDisplay(field: ResolvedField | undefined, missingLabel: string) {
  if (!field || field.state === 'missing' || field.value === null || field.value === undefined) {
    return { text: missingLabel, missing: true };
  }
  return { text: formatMetricValue(field.value, field.unit, missingLabel), missing: false };
}

/** Returns true when a stats block represents a single-series rollup (latest, peak, average, delta). */
export function isSeriesRollupItems(items?: ResolvedField[]): boolean {
  if (!items || items.length < 2) return false;
  const hasLast = items.some(i => i.pick === 'series.last');
  const hasRollup = items.some(i => i.pick === 'series.max' || i.pick === 'series.avg' || i.pick === 'series.delta');
  return hasLast && hasRollup;
}

function compareToneClass(tone?: string): string {
  if (tone === 'bad') return 'text-bad';
  if (tone === 'ok') return 'text-ok';
  return 'text-muted';
}

export function resolveEffectiveTz(exportTz?: string, pageTz?: string, siteTz?: string): string {
  return exportTz || pageTz || siteTz || Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
}

function formatSignedDeltaWithPp(delta: number, rawUnit: string | undefined, t: TFunction<'reports'>): string {
  const u = (rawUnit ?? '').trim();
  const isPct = u === 'ratio' || u === '%' || u === 'pp';
  const val = u === 'ratio' ? delta * 100 : delta;
  const unit = isPct ? 'pp' : u;
  let text = formatSignedDelta(val, unit);
  if (unit === 'pp') {
    const ppUnit = t('kpiCompare.ppUnit');
    if (ppUnit && ppUnit !== 'kpiCompare.ppUnit') {
      text = text.replace(/ pp$/, ppUnit === 'pp' ? ' pp' : ` ${ppUnit}`);
    }
  }
  return text;
}

function kpiValueColorClass(item: ResolvedField | undefined, missing: boolean, isWarnGap = false): string {
  if (missing || !item) return 'text-dim';
  if (isWarnGap) return 'text-warn';
  if (item.compare?.tone === 'bad') return 'text-bad';
  if (item.compare?.tone === 'ok') {
    // Stock-risk counters (> 0) must not turn green just because they dropped vs prior/baseline; keep delta line green instead.
    if (
      item.polarity === 'lower_better' &&
      typeof item.value === 'number' &&
      item.value > 0 &&
      item.compare.kind !== 'threshold' &&
      item.compare.kind !== 'target'
    ) {
      return 'text-fg';
    }
    return 'text-ok';
  }
  return 'text-fg';
}

function formatCompareLine(
  item: ResolvedField,
  compare: ResolvedComparison,
  resolveLabel: (key?: string, fallback?: string, params?: Record<string, unknown>) => string,
  t: TFunction<'reports'>,
): { text: string; toneClass: string } {
  const targetName = resolveLabel(compare.label_key, compare.kind) || compare.kind;
  const targetVal = formatMetricValue(compare.value, compare.unit || item.unit);
  if (compare.delta === 0 || compare.direction === 'flat') {
    return {
      text: `${targetName} ${targetVal} · ${t('kpiCompare.flat')}`,
      toneClass: 'text-muted',
    };
  }
  const deltaUnit = compare.delta_unit || compare.unit || item.unit;
  const deltaText = formatSignedDeltaWithPp(compare.delta, deltaUnit, t);
  let suffix = '';
  if (
    compare.kind === 'threshold' &&
    compare.value > 0 &&
    typeof item.value === 'number' &&
    Number.isFinite(item.value) &&
    item.value > compare.value &&
    item.value / compare.value >= 1.5
  ) {
    suffix = ` (${t('kpiCompare.exceedMultiple', { ratio: (item.value / compare.value).toFixed(1) })})`;
  }
  return {
    text: `${targetName} ${targetVal} · ${deltaText}${suffix}`,
    toneClass: compareToneClass(compare.tone),
  };
}

function formatCompactWindow(startRaw?: string, endRaw?: string, timezone?: string): string {
  if (!startRaw || !endRaw) return '';
  const startMs = Date.parse(startRaw);
  const endMs = Date.parse(endRaw);
  if (!Number.isFinite(startMs) || !Number.isFinite(endMs)) return '';
  const sameDay = dayKey(startMs, timezone) === dayKey(endMs, timezone);
  const timeOpts: Intl.DateTimeFormatOptions = { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' };
  const dateOpts: Intl.DateTimeFormatOptions = { month: '2-digit', day: '2-digit', ...timeOpts };
  const startStr = formatDateTime(startMs, timezone, sameDay ? timeOpts : dateOpts);
  const endStr = formatDateTime(endMs, timezone, sameDay ? timeOpts : dateOpts);
  return `${startStr}–${endStr}`;
}

function formatKpiScopeLine(
  item: ResolvedField,
  sources: Map<string, RefSourceMeta>,
  period: { start: string; end: string } | undefined,
  subject: ResolvedBlock['subject'] | undefined,
  timezone: string | undefined,
): string {
  const periodWin = formatCompactWindow(period?.start, period?.end, timezone);
  const meta = item.ref ? sources.get(item.ref)?.meta : undefined;
  const metaWin = formatCompactWindow(meta?.window_start, meta?.window_end, timezone);
  if (metaWin && metaWin !== periodWin) {
    return meta?.step_seconds ? `${metaWin} · ${meta.step_seconds}s` : metaWin;
  }
  if (subject?.window && subject.window !== periodWin) return subject.window;
  return '';
}

function KpiSparkline({ points, color, title, unit, zone }: { title?: string; unit?: string; zone?: string; points: [number, number | null][]; color: string }) {
  const valid = points.filter(
    (p): p is [number, number] => typeof p[0] === 'number' && typeof p[1] === 'number' && Number.isFinite(p[1]),
  );
  if (valid.length < 2) return null;
  const minT = valid[0][0];
  const maxT = valid[valid.length - 1][0];
  const spanT = Math.max(1, maxT - minT);
  const vals = valid.map(p => p[1]);
  const minV = Math.min(...vals);
  const maxV = Math.max(...vals);
  const spanV = Math.max(1e-9, maxV - minV);
  const w = 140;
  const h = 24;
  const padY = 3;
  const d = valid
    .map(([ts, v], i) => {
      const x = ((ts - minT) / spanT) * w;
      const y = padY + (1 - (v - minV) / spanV) * (h - padY * 2);
      return `${i === 0 ? 'M' : 'L'}${x.toFixed(1)} ${y.toFixed(1)}`;
    })
    .join(' ');
  return (
    <div className="relative">
    <svg viewBox={`0 0 ${w} ${h}`} className="h-6 w-full overflow-visible" aria-hidden="true" preserveAspectRatio="none">
      <path d={d} fill="none" stroke={color} strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
    {title && maxT > minT && <RangePick source={'kpi:' + title} title={title} timeZone={zone} start={minT} end={maxT}
      style={{ inset: 0 }} unit={unit}
      samples={(from, to) => valid.filter(([at]) => at >= from && at <= to).map(([at, value]) => ({ at, value, series: title }))}
      summarize={(from, to) => {
        const selected = valid.filter(([at]) => at >= from && at <= to).map(([, value]) => value);
        if (!selected.length) return '';
        return `n=${selected.length} · min=${formatMetricValue(Math.min(...selected), unit)} · max=${formatMetricValue(Math.max(...selected), unit)}`;
      }} />}
    </div>
  );
}

/** Hero KPI card following the 4-row anatomy (label, value+unit, compare/rollup, mini-trend or window). */
export function SeriesMetricCard({
  blockKey,
  title,
  items,
  refs,
  accentColor,
  sparklinePoints,
  subject,
  compact = false,
}: {
  blockKey?: string;
  title: string;
  items: ResolvedField[];
  refs?: string[];
  accentColor?: string;
  sparklinePoints?: [number, number | null][];
  subject?: ResolvedBlock['subject'];
  compact?: boolean;
}) {
  const { t } = useTranslation('reports');
  const { staticMode, sources, period, timezone, exportMeta } = usePageRenderContext();
  const siteTz = useTimezone();
  const effectiveTz = resolveEffectiveTz(exportMeta?.timezone, timezone, siteTz);
  const { resolveLabel } = usePageLabels(effectiveTz);
  const last = items.find(i => i.pick === 'series.last') ?? items.find(i => i.pick !== 'series.delta') ?? items[0];
  const secondary = items.filter(i => i !== last && i.pick !== 'series.delta');
  const lastMissing = !last || last.state === 'missing' || last.value === null || last.value === undefined;
  const split = splitMetricValue(last?.value, last?.unit, '—');

  const compareInfo = !lastMissing && last?.compare
    ? formatCompareLine(last, last.compare, resolveLabel, t)
    : null;

  const secondaryEntries = secondary
    .map((item, idx) => {
      const lbl = resolveLabel(item.label_key, item.label, item.label_params) || item.pick;
      const val = fieldDisplay(item, '—');
      return val.missing
        ? null
        : {
            key: `${item.label_key ?? item.label ?? item.pick}-${idx}`,
            label: lbl,
            value: val.text,
          };
    })
    .filter((v): v is { key: string; label: string; value: string } => Boolean(v));

  const valueColorClass = kpiValueColorClass(last, lastMissing);
  const scopeLine = last ? formatKpiScopeLine(last, sources, period, subject, effectiveTz) : '';
  const hasFooter = (sparklinePoints && sparklinePoints.length >= 2) || Boolean(scopeLine);

  return (
    <article data-block-key={blockKey} tabIndex={blockKey ? -1 : undefined}
      className={cx(
        'flex h-full min-w-0 flex-col justify-start gap-2 rounded-lg border border-line bg-panel',
        compact ? 'p-3' : 'p-3.5 @[480px]/dash:p-4',
      )}
    >
      <div className="flex items-center justify-between gap-2">
        <span className="flex min-w-0 items-center gap-2">
          {accentColor && (
            <span aria-hidden className="size-2 shrink-0 rounded-full" style={{ backgroundColor: accentColor }} />
          )}
          {staticMode ? (
            <span className="truncate text-[13px] font-medium leading-5 text-muted">{title}</span>
          ) : (
            <Tooltip content={title}>
              <span className="truncate text-[13px] font-medium leading-5 text-muted">{title}</span>
            </Tooltip>
          )}
        </span>
        <RefChips refs={refs} className="shrink-0" />
      </div>

      <div className={cx('flex min-w-0 flex-wrap items-baseline gap-y-0.5', split.unit === '%' ? 'gap-0' : 'gap-1')}>
        <span
          className={cx(
            'font-semibold tracking-tight tabular-nums lining-nums',
            compact ? 'text-[22px] leading-7' : 'text-[22px] leading-7 @[480px]/dash:text-[28px] @[480px]/dash:leading-8',
            valueColorClass,
          )}
        >
          {split.num}
        </span>
        {!lastMissing && split.unit && (
          <span className="shrink-0 text-[14px] font-medium leading-5 text-muted">{split.unit}</span>
        )}
      </div>

      {lastMissing ? (
        <p className="m-0 truncate text-[12px] leading-4 text-dim">{t('doc.kpi.compareMissing')}</p>
      ) : compareInfo ? (
        staticMode ? (
          <p className={cx('m-0 line-clamp-2 break-words text-[12px] font-medium leading-4 tabular-nums lining-nums', compareInfo.toneClass)}>
            {compareInfo.text}
          </p>
        ) : (
          <Tooltip content={compareInfo.text}>
            <p className={cx('m-0 line-clamp-2 break-words text-[12px] font-medium leading-4 tabular-nums lining-nums', compareInfo.toneClass)}>
              {compareInfo.text}
            </p>
          </Tooltip>
        )
      ) : secondaryEntries.length > 0 ? (
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 text-[12px] leading-4 tabular-nums lining-nums">
          {secondaryEntries.map(entry => (
            <span key={entry.key} className="inline-flex items-baseline gap-1">
              <span className="text-dim">{entry.label}</span>
              <span className="font-medium text-muted">{entry.value}</span>
            </span>
          ))}
        </div>
      ) : null}

      {hasFooter && (
        <div className="mt-auto pt-0.5">
          {sparklinePoints && sparklinePoints.length >= 2 ? (
            <KpiSparkline title={staticMode || compact ? undefined : title} unit={last?.unit} zone={effectiveTz} points={sparklinePoints} color={accentColor || 'var(--chart-cat-1)'} />
          ) : (
            <p className="m-0 truncate text-[12px] leading-4 text-dim tabular-nums lining-nums">{scopeLine}</p>
          )}
        </div>
      )}
    </article>
  );
}

/** True when a stats strip holds plain figures only (no comparison tiles), so it renders as one slim band. */
export function isPlainStatsBand(data: StatsBlockData): boolean {
  const items = data.items ?? [];
  return items.length > 0 && items.every(item => !item.compare && !POSTMORTEM_KPI_PICKS.has(item.pick));
}

/** 1–4 KPI stat cards with 4-row anatomy (label, value+unit, compare, scope); items without compare degrade to key-value rows (§3.4). */
export function StatsBlock({
  data,
  subject,
  compact = false,
  variant = 'panel',
  canClickItem,
  onItemClick,
  trailing,
}: {
  data: StatsBlockData;
  subject?: ResolvedBlock['subject'];
  compact?: boolean;
  variant?: 'panel' | 'strip';
  /** Panel actions shown at the end of the band when the strip holds plain figures only. */
  trailing?: ReactNode;
  canClickItem?: (item: ResolvedField) => boolean;
  onItemClick?: (item: ResolvedField) => void;
}) {
  const { t } = useTranslation('reports');
  const { staticMode, timezone, exportMeta, sources, period } = usePageRenderContext();
  const siteTz = useTimezone();
  const effectiveTz = resolveEffectiveTz(exportMeta?.timezone, timezone, siteTz);
  const { resolveLabel } = usePageLabels(effectiveTz);
  const rawItems = data.items ?? [];
  const items = rawItems.some(i => i.pick !== 'series.delta')
    ? rawItems.filter(i => i.pick !== 'series.delta')
    : rawItems;

  if (items.length === 0) {
    return <p className="m-0 text-[13px] leading-5 text-dim">{t('blocks.missingData')}</p>;
  }

  const hasAnyCompare = items.some(item => Boolean(item.compare));
  const kpiItems: ResolvedField[] = [];
  const kvItems: ResolvedField[] = [];
  for (const item of items) {
    const missing = item.state === 'missing' || item.value === null || item.value === undefined;
    const isPostmortemKpi = POSTMORTEM_KPI_PICKS.has(item.pick);
    if (item.compare || isPostmortemKpi || (hasAnyCompare && missing)) {
      kpiItems.push(item);
    } else {
      kvItems.push(item);
    }
  }

  const isStrip = variant === 'strip';

  const colsClass =
    kpiItems.length === 1
      ? 'grid-cols-1'
      : kpiItems.length === 2
        ? 'grid-cols-1 @[300px]:grid-cols-2'
        : kpiItems.length === 3
          ? 'grid-cols-1 @[300px]:grid-cols-2 @[520px]:grid-cols-3 @[300px]:[&>*:last-child:nth-child(odd)]:col-span-2 @[520px]:[&>*:last-child:nth-child(odd)]:col-span-1'
          : 'grid-cols-1 @[300px]:grid-cols-2 @[640px]:grid-cols-4';

  const renderKvFallback = (entries: ResolvedField[]) => {
    // Up to four figures read as one band: label and value sit together and the group keeps to the left,
    // so two numbers are not pushed to opposite ends of a full-width row.
    const band = isStrip && entries.length <= 4;
    const kvGridClass = band
      ? 'grid-cols-1 gap-y-2 @[420px]:flex @[420px]:flex-wrap @[420px]:items-baseline @[420px]:gap-x-10'
      : 'grid-cols-1 gap-x-6 gap-y-2 @[420px]:grid-cols-2 @[720px]:grid-cols-4';

    const dlBody = (
      <dl
        className={cx(
          'm-0 grid',
          isStrip ? kvGridClass : 'grid-cols-1 divide-y divide-line',
        )}
      >
        {entries.map((item, idx) => {
          const { text, missing } = fieldDisplay(item, '—');
          const label = resolveLabel(item.label_key, item.label, item.label_params) || item.pick;
          const isWarnGap = (item.pick === 'gaps' || item.pick === 'gap_count') && !missing && typeof item.value === 'number' && item.value > 0;
          const clickable = Boolean(!staticMode && onItemClick && canClickItem?.(item));
          const valClass = cx(
            'text-[14px] font-semibold leading-5 tabular-nums lining-nums',
            isWarnGap ? 'text-warn' : missing ? 'text-dim' : 'text-fg',
          );
          return (
            <div
              key={`${item.label_key ?? item.label ?? item.pick}-${idx}`}
              className={cx(
                'flex min-w-0 items-baseline justify-between gap-3',
                band && '@[420px]:justify-start @[420px]:gap-2.5',
                isStrip
                  ? 'border-b border-line pb-1.5 last:border-b-0 last:pb-0 @[420px]:border-b-0 @[420px]:pb-0'
                  : 'py-2 first:pt-0 last:pb-0',
              )}
            >
              {staticMode ? (
                <dt className="min-w-0 truncate text-[13px] leading-5 text-muted">{label}</dt>
              ) : (
                <Tooltip content={label}>
                  <dt className="min-w-0 truncate text-[13px] leading-5 text-muted">{label}</dt>
                </Tooltip>
              )}
              <dd className="m-0 shrink-0">
                {clickable && onItemClick ? (
                  <button
                    type="button"
                    onClick={() => onItemClick(item)}
                    className={cx(valClass, 'cursor-pointer hover:text-accent-fg hover:underline')}
                  >
                    {text}
                  </button>
                ) : (
                  <span className={valClass}>{text}</span>
                )}
              </dd>
            </div>
          );
        })}
      </dl>
    );

    if (isStrip) {
      return (
        <div className="report-stats-band flex items-center gap-3 rounded-lg border border-line bg-panel px-4 py-3">
          <div className="min-w-0 flex-1">{dlBody}</div>
          {kpiItems.length === 0 && trailing}
        </div>
      );
    }
    return kpiItems.length > 0 ? (
      <div className="mt-3 border-t border-line pt-2.5">{dlBody}</div>
    ) : (
      dlBody
    );
  };

  return (
    <div className="@container flex flex-col gap-3">
      {kpiItems.length > 0 && (
        <div className={cx('grid gap-3', colsClass)}>
          {kpiItems.map((item, idx) => {
            const { missing } = fieldDisplay(item, '—');
            const split = splitMetricValue(item.value, item.unit, '—');
            const isWarnGap = (item.pick === 'gaps' || item.pick === 'gap_count') && !missing && typeof item.value === 'number' && item.value > 0;
            const label = resolveLabel(item.label_key, item.label, item.label_params) || item.pick;
            const tip = item.ref ? `${item.ref}${item.pick ? ` · ${item.pick}` : ''}` : '';
            const clickable = Boolean(!staticMode && onItemClick && canClickItem?.(item));
            const compareInfo = !missing && item.compare ? formatCompareLine(item, item.compare, resolveLabel, t) : null;
            const scopeLine = formatKpiScopeLine(item, sources, period, subject, effectiveTz);

            const valueColorClass = kpiValueColorClass(item, missing, isWarnGap);

            const valueNode = (
              <div
                tabIndex={!staticMode && !clickable && tip ? 0 : undefined}
                className={cx('flex min-w-0 flex-wrap items-baseline gap-y-0.5 outline-offset-2', split.unit === '%' ? 'gap-0' : 'gap-1')}
              >
                <span
                  className={cx(
                    'font-semibold tracking-tight tabular-nums lining-nums',
                    compact ? 'text-[22px] leading-7' : 'text-[22px] leading-7 @[480px]:text-[28px] @[480px]:leading-8',
                    valueColorClass,
                  )}
                >
                  {split.num}
                </span>
                {!missing && split.unit && (
                  <span className="shrink-0 text-[14px] font-medium leading-5 text-muted">{split.unit}</span>
                )}
              </div>
            );

            const cellClass = cx(
              'flex min-w-0 flex-col justify-start gap-1.5 text-left',
              isStrip
                ? cx('report-stats-cell rounded-lg border border-line bg-panel', compact ? 'p-3' : 'p-3 @[480px]:p-4')
                : 'border-t border-line py-2 first:border-t-0 @[520px]:border-t-0 @[520px]:py-1',
              clickable && 'motion-fast cursor-pointer transition-colors hover:border-line-strong hover:bg-panel-2/40',
            );

            const missingHint = POSTMORTEM_TIMING_PICKS.has(item.pick)
              ? t('pages.postmortem.noReliableTime')
              : t('doc.kpi.compareMissing');
            const postmortemHint = !missing
              ? item.pick === 'detect_seconds'
                ? t('pages.postmortem.detectHint')
                : item.pick === 'recover_seconds'
                  ? t('pages.postmortem.recoverHint')
                  : item.pick === 'duration_seconds'
                    ? t(
                        item.label_key === 'pages.postmortem.durationFromDetect'
                          ? 'pages.postmortem.durationFrom.detected'
                          : 'pages.postmortem.durationFrom.onset',
                      )
                    : null
              : null;

            const inner = (
              <>
                <div className="flex w-full items-center justify-between gap-1.5">
                  {staticMode ? (
                    <span className="truncate text-[13px] font-medium leading-5 text-muted">{label}</span>
                  ) : (
                    <Tooltip content={label}>
                      <span className="truncate text-[13px] font-medium leading-5 text-muted">{label}</span>
                    </Tooltip>
                  )}
                  {missing && (
                    staticMode ? (
                      <span className="shrink-0 text-[11px] text-dim">{t('blocks.missingShort')}</span>
                    ) : (
                      <Tooltip content={t('blocks.missingData')}>
                        <span tabIndex={clickable ? undefined : 0} className="shrink-0 text-[11px] text-dim">{t('blocks.missingShort')}</span>
                      </Tooltip>
                    )
                  )}
                </div>

                {staticMode ? (
                  valueNode
                ) : (
                  <Tooltip content={tip || undefined} disabled={!tip}>
                    {valueNode}
                  </Tooltip>
                )}

                {missing ? (
                  <p className="m-0 truncate text-[12px] leading-4 text-dim">{missingHint}</p>
                ) : compareInfo ? (
                  staticMode ? (
                    <p className={cx('m-0 line-clamp-2 break-words text-[12px] font-medium leading-4 tabular-nums lining-nums', compareInfo.toneClass)}>
                      {compareInfo.text}
                    </p>
                  ) : (
                    <Tooltip content={compareInfo.text}>
                      <p className={cx('m-0 line-clamp-2 break-words text-[12px] font-medium leading-4 tabular-nums lining-nums', compareInfo.toneClass)}>
                        {compareInfo.text}
                      </p>
                    </Tooltip>
                  )
                ) : postmortemHint ? (
                  <p className="m-0 truncate text-[12px] leading-4 text-muted">{postmortemHint}</p>
                ) : null}

                {scopeLine && (
                  staticMode ? (
                    <p className="m-0 truncate text-[12px] leading-4 text-dim tabular-nums lining-nums">
                      {scopeLine}
                    </p>
                  ) : (
                    <Tooltip content={scopeLine}>
                      <p className="m-0 truncate text-[12px] leading-4 text-dim tabular-nums lining-nums">
                        {scopeLine}
                      </p>
                    </Tooltip>
                  )
                )}
              </>
            );

            if (clickable && onItemClick) {
              return (
                <button
                  key={`${item.label_key ?? item.label ?? item.pick}-${idx}`}
                  type="button"
                  onClick={() => onItemClick(item)}
                  className={cellClass}
                >
                  {inner}
                </button>
              );
            }
            return (
              <div
                key={`${item.label_key ?? item.label ?? item.pick}-${idx}`}
                className={cellClass}
              >
                {inner}
              </div>
            );
          })}
        </div>
      )}

      {kvItems.length > 0 && renderKvFallback(kvItems)}
    </div>
  );
}

/** Before / after or baseline comparison rows with delta, relative change, and direction coloring. */
export function ComparisonBlock({ data }: { data: ComparisonBlockData }) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const items = data.items ?? [];
  if (items.length === 0) return null;

  return (
    <div className="grid grid-cols-1 gap-x-6 gap-y-3 sm:grid-cols-2 lg:grid-cols-3">
      {items.map((item, idx) => {
        const missing = item.state === 'missing' || item.delta === undefined;
        const toneColor =
          item.tone === 'ok'
            ? 'text-ok'
            : item.tone === 'bad'
              ? 'text-bad'
              : 'text-info';
        const Arrow =
          missing || item.delta === 0
            ? Minus
            : (item.delta ?? 0) > 0
              ? ArrowUpRight
              : ArrowDownRight;

        return (
          <div key={`${item.label}-${idx}`} className="flex min-w-0 flex-col gap-1 border-t border-line pt-2.5">
            <div className="flex items-center justify-between gap-2">
              <span className="truncate text-[13px] font-medium leading-5 text-muted">
                {resolveLabel(item.label_key ?? (item.label === '观测值' ? 'pages.metrics.observed' : undefined), item.label)}
              </span>
              {missing ? (
                <span className="text-[12px] text-dim">{t('blocks.unknown')}</span>
              ) : (
                <span className={cx('inline-flex items-center gap-0.5 text-[12px] font-semibold tabular-nums lining-nums', toneColor)}>
                  <Arrow size={13} aria-hidden />
                  {item.change !== undefined
                    ? formatRelativePercent(item.change)
                    : formatSignedDeltaWithPp(item.delta!, item.after.unit || item.before.unit, t)}
                </span>
              )}
            </div>
            <div className="flex flex-wrap items-baseline gap-1.5 text-[14px] leading-5 tabular-nums lining-nums">
              <span className="text-muted">
                {fieldDisplay(item.before, '—').text}
              </span>
              <ArrowRight size={12} aria-hidden className="shrink-0 text-dim" />
              <span className="font-semibold text-fg">
                {fieldDisplay(item.after, '—').text}
              </span>
            </div>
            {!missing && item.change !== undefined && (
              <span className="text-[12px] leading-4 tabular-nums lining-nums text-dim">
                {`${t('blocks.delta')} ${formatSignedDeltaWithPp(item.delta!, item.after.unit || item.before.unit, t)}`}
              </span>
            )}
          </div>
        );
      })}
    </div>
  );
}
