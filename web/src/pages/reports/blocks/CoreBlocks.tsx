import { useId } from 'react';
import { useChartMark } from '../../../../packages/ui/src/chartSelection.js';
import { RangePick } from '../../../ui/chart/RangePick';
import {
  AlertTriangle,
  ArrowDownRight,
  ArrowRight,
  ArrowUpRight,
  CheckCircle2,
  ExternalLink,
  HelpCircle,
  Info,
  LineChart,
  Minus,
  ShieldAlert,
  Terminal,
  XCircle,
} from 'lucide-react';
import type { TFunction } from 'i18next';
import { useEffect, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { dayKey, formatDateTime, formatPercent } from '../../../lib/format';
import { useTimezone } from '../../../lib/session';
import {
  Badge,
  buttonClass,
  CopyButton,
  Expand,
  StatusDot,
  Table,
  TBody,
  Td,
  Th,
  THead,
  Tooltip,
  Tr,
  type Tone,
} from '../../../ui';
import { cx } from '../../../ui/cx';
import {
  formatPercentLiteral,
  evidenceRowCount,
  formatAbsDateTime,
  formatMetricValue,
  formatRelativePercent,
  formatScaledValue,
  formatSignedDelta,
  pickScale,
  splitMetricValue,
} from '../format';
import { useEvidenceFinding, useEvidenceToolLabel, usePageLabels } from '../labels';
import {
  isActionItemOverdue,
  isPostmortemActionItemsTable,
  isPostmortemDisposalTable,
  POSTMORTEM_KPI_PICKS,
  POSTMORTEM_TIMING_PICKS,
} from './postmortemTables';
import { labelVisualLength } from './chart/buildOption';
import { BlockFold, InterpolatedText, RefChips, SafeMarkdown, usePageRenderContext, type RefSourceMeta } from './RichText';
import type {
  ActionListBlockData,
  CalloutBlockData,
  ChecklistBlockData,
  ComparisonBlockData,
  EvidenceBlockData,
  EvidenceRowData,
  Interpolation,
  KvBlockData,
  ResolvedBlock,
  ResolvedComparison,
  ResolvedField,
  ScorecardBlockData,
  StatsBlockData,
  TableBlockData,
  TextBlockData,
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

function resolveEffectiveTz(exportTz?: string, pageTz?: string, siteTz?: string): string {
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
      style={{ inset: 0 }} summarize={(from, to) => {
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

const calloutToneStyle: Record<string, { border: string; bg: string; icon: string; Icon: typeof Info }> = {
  ok: { border: 'border-l-ok', bg: 'bg-ok-soft/35 border-ok-line/60', icon: 'text-ok', Icon: CheckCircle2 },
  warn: { border: 'border-l-warn', bg: 'bg-warn-soft/45 border-warn/30', icon: 'text-warn', Icon: AlertTriangle },
  bad: { border: 'border-l-bad', bg: 'bg-bad-soft/50 border-bad-line/70', icon: 'text-bad', Icon: ShieldAlert },
  info: { border: 'border-l-info', bg: 'bg-info-soft/35 border-line', icon: 'text-info', Icon: Info },
};

/** Highlighted conclusion or risk banner with semantic left stripe, headline, <=2 bullets, and ref chips. */
export function CalloutBlock({
  title,
  data,
  refs,
  interpolations,
}: {
  title?: string;
  data: CalloutBlockData;
  refs?: string[];
  interpolations?: Interpolation[];
}) {
  const tone = data.tone && calloutToneStyle[data.tone] ? data.tone : 'info';
  const style = calloutToneStyle[tone];
  const points = data.points ?? [];

  return (
    <div className={cx('flex flex-col gap-2 rounded-lg border border-l-[3px] px-3.5 py-3', style.border, style.bg)}>
      <div className="flex flex-wrap items-start gap-2">
        <style.Icon size={16} aria-hidden className={cx('mt-0.5 shrink-0', style.icon)} />
        <div className="min-w-0 flex-1">
          {title && (
            <p className="m-0 break-words text-[14px] font-semibold leading-5 text-fg">
              <InterpolatedText text={title} interpolations={interpolations} at="title" />
            </p>
          )}
          {points.length === 1 ? (
            <p className={cx('m-0 break-words text-[13px] leading-5', title ? 'mt-1.5 text-muted' : 'text-fg')}>
              <InterpolatedText text={points[0]} interpolations={interpolations} at="points[0]" />
            </p>
          ) : points.length > 1 ? (
            <ul className={cx('m-0 flex list-disc flex-col gap-1 pl-4 text-[13px] leading-5 text-muted', title && 'mt-1.5')}>
              {points.map((point, idx) => (
                <li key={idx} className="break-words">
                  <InterpolatedText text={point} interpolations={interpolations} at={`points[${idx}]`} />
                </li>
              ))}
            </ul>
          ) : null}
        </div>
        <RefChips refs={refs} className="shrink-0" />
      </div>
    </div>
  );
}

const agreementTone: Record<string, Tone> = {
  top: 'ok',
  lower: 'warn',
  outside: 'warn',
  no_candidates: 'neutral',
};

function isCodeLikeValue(value: string, pick?: string): boolean {
  const trimmed = value.trim();
  if (!trimmed || /[\u4e00-\u9fff]/.test(trimmed)) return false;
  if (pick === 'image' || pick === 'mount' || pick === 'command' || pick === 'rule' || pick === 'id') return true;
  if (/\s/.test(trimmed)) return false;
  return /[/:@_\\]/.test(trimmed) || /^(?:v?\d+\.\d+[\w.-]*|[a-z0-9]+(?:[-_.][a-z0-9]+)+)$/i.test(trimmed);
}

/** Compact key-value pairs with tabular registered fields. */
export function KvBlock({
  data,
  interpolations,
}: {
  data: KvBlockData;
  interpolations?: Interpolation[];
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const { staticMode } = usePageRenderContext();
  const pairs = data.pairs ?? [];
  if (pairs.length === 0) return null;

  const isMultiCol = pairs.length >= 3;
  const listClass = isMultiCol
    ? cx(
        'm-0 grid grid-cols-1 gap-x-6 gap-y-2 @[480px]:grid-cols-2 @[720px]:grid-cols-3',
        pairs.length >= 4 && '@[920px]:grid-cols-4',
      )
    : 'm-0 flex flex-col gap-y-2 @[360px]:flex-row @[360px]:flex-wrap @[360px]:items-baseline @[360px]:gap-x-10';

  return (
    <div className="@container">
      <dl className={listClass}>
        {pairs.map((pair, idx) => {
          const field = pair.field;
          const pick = field?.pick ?? '';
          const rawStr = typeof field?.value === 'string' ? field.value : '';
          const isAgreement = pick === 'agreement' && rawStr in agreementTone;
          const isMissing = field && (field.state === 'missing' || field.value === null || field.value === undefined || field.value === '');
          const pairLabel = resolveLabel(pair.label_key, pair.key);
          const strVal = formatPercentLiteral(field ? String(field.value ?? '') : (pair.text ?? ''));
          const valueClass = isCodeLikeValue(strVal, pick)
            ? 'block truncate font-mono text-[12px] text-code-fg'
            : 'block truncate font-sans text-[13px] font-medium text-fg';

          return (
            <div
              key={`${pair.label_key ?? pair.key ?? idx}-${idx}`}
              className={cx(
                'flex min-w-0 flex-wrap gap-y-1 border-b border-line pb-1.5',
                isMultiCol
                  ? 'items-center justify-between gap-x-3 @[720px]:flex-col @[720px]:items-start @[720px]:justify-start @[720px]:gap-0.5 @[720px]:border-b-0 @[720px]:pb-0'
                  : 'items-baseline justify-between gap-x-3 last:border-b-0 last:pb-0 @[360px]:justify-start @[360px]:gap-x-2.5 @[360px]:border-b-0 @[360px]:pb-0',
              )}
            >
              <dt className="shrink-0 text-[13px] leading-5 text-dim">{pairLabel}</dt>
              <dd className={cx('m-0 min-w-0 max-w-full text-right text-[13px] leading-5 text-fg', isMultiCol ? '@[720px]:text-left' : '@[360px]:text-left')}>
                {field ? (
                  isMissing ? (
                    <span className="text-dim">—</span>
                  ) : isAgreement ? (
                    <Badge tone={agreementTone[rawStr]}>{t(`agreement.${rawStr}`, { defaultValue: rawStr })}</Badge>
                  ) : typeof field.value === 'number' ? (
                    <span className="font-semibold tabular-nums lining-nums">
                      {formatMetricValue(field.value, field.unit)}
                    </span>
                  ) : staticMode ? (
                    <span className={valueClass}>
                      {strVal}
                    </span>
                  ) : (
                    <Tooltip content={strVal}>
                      <span className={valueClass}>
                        {strVal}
                      </span>
                    </Tooltip>
                  )
                ) : pair.text ? (
                  staticMode ? (
                    <span className={valueClass}>
                      <InterpolatedText text={strVal} interpolations={interpolations} at={`pairs[${idx}].text`} />
                    </span>
                  ) : (
                    <Tooltip content={strVal}>
                      <span className={valueClass}>
                        <InterpolatedText text={strVal} interpolations={interpolations} at={`pairs[${idx}].text`} />
                      </span>
                    </Tooltip>
                  )
                ) : (
                  <span className="text-dim">—</span>
                )}
              </dd>
            </div>
          );
        })}
      </dl>
    </div>
  );
}

export function RefutationResult({ result }: { result: 'pass' | 'fail' | 'unknown' }) {
  const { t } = useTranslation('reports');
  return (
    <span className={cx('shrink-0 text-[12px] font-medium', result === 'fail' ? 'text-warn' : 'text-muted')}>
      {t(`refutation.${result}`)}
    </span>
  );
}

/** Verification / check list with pass / fail / unknown icons and superscript citations. */
export function ChecklistBlock({
  data,
  refutation,
  interpolations,
}: {
  data: ChecklistBlockData;
  refutation?: boolean;
  interpolations?: Interpolation[];
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const { staticMode } = usePageRenderContext();
  const items = data.items ?? [];
  if (items.length === 0) return <p className="m-0 text-[13px] text-dim">{t('blocks.missingData')}</p>;

  return (
    <ul className="m-0 flex list-none flex-col divide-y divide-line p-0">
      {items.map((item, idx) => {
        const result = item.result === 'pass' || item.result === 'fail' ? item.result : 'unknown';
        const Icon = result === 'pass' ? CheckCircle2 : result === 'fail' ? XCircle : HelpCircle;
        const iconColor = result === 'pass' ? 'text-ok' : result === 'fail' ? 'text-bad' : 'text-warn';
        const label = t(`checklist.${result}`);

        return (
          <li key={idx} className="flex items-start gap-2.5 py-2 text-[13px] leading-5 first:pt-0 last:pb-0">
            {refutation ? (
              <RefutationResult result={result} />
            ) : staticMode ? (
              <span className="mt-0.5 inline-flex shrink-0 rounded-full">
                <Icon size={15} aria-label={label} className={iconColor} />
              </span>
            ) : (
              <Tooltip content={label}>
                <span tabIndex={0} className="mt-0.5 inline-flex shrink-0 rounded-full outline-offset-2">
                  <Icon size={15} aria-label={label} className={iconColor} />
                </span>
              </Tooltip>
            )}
            <span className={cx('min-w-0 flex-1 break-words', result === 'unknown' ? 'text-muted' : 'text-fg')}>
              {item.label_key ? (
                resolveLabel(item.label_key, item.text, item.label_params)
              ) : (
                <InterpolatedText text={item.text ?? ''} interpolations={interpolations} at={`items[${idx}].text`} />
              )}
              <RefChips refs={item.refs} />
            </span>
          </li>
        );
      })}
    </ul>
  );
}

/** Concise restricted-Markdown prose block; folds past 4 lines by default. */
export function TextBlock({
  data,
  refs,
  interpolations,
}: {
  data: TextBlockData;
  refs?: string[];
  interpolations?: Interpolation[];
}) {
  const body = data.body ?? '';
  if (!body.trim()) return null;
  return (
    <div className="flex flex-col gap-2">
      <SafeMarkdown
        body={body}
        interpolations={interpolations}
        at="body"
        collapsible
        className="[&>.line-clamp-2]:line-clamp-4"
      />
      <RefChips refs={refs} />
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

export function actionKind(kind: string) {
  return kind === 'read_only' || kind === 'approval' ? kind : 'manual';
}

/** Suggested action items respecting approval boundaries (copy read-only, link approvals, label manual). */
export function ActionListBlock({
  data,
  interpolations,
}: {
  data: ActionListBlockData;
  interpolations?: Interpolation[];
}) {
  const { t } = useTranslation('reports');
  const { staticMode, reading } = usePageRenderContext();
  const items = data.items ?? [];
  if (items.length === 0) return null;

  return (
    <div className="flex flex-col gap-2">
      <ul className="m-0 flex list-none flex-col divide-y divide-line p-0">
        {items.map((item, idx) => {
          const kind = actionKind(item.kind);
          const badgeTone: Tone = kind === 'read_only' ? 'ok' : kind === 'approval' ? 'warn' : 'neutral';
          return (
            <li key={idx} className="flex flex-col gap-2 py-2.5 first:pt-0 last:pb-0">
              <div className="flex flex-wrap items-center gap-2">
                <Badge tone={badgeTone}>{t(`actions.kind.${kind}`)}</Badge>
                <span className="min-w-0 flex-[1_1_220px] whitespace-pre-wrap text-[13px] font-medium leading-5 text-fg [overflow-wrap:anywhere]">
                  <InterpolatedText text={item.title} interpolations={interpolations} at={`items[${idx}].title`} />
                </span>
                <RefChips refs={item.refs} />
                {!staticMode && !reading && kind === 'approval' && (item.path || item.request_id) && (
                  <Link
                    to={item.path ?? `/approvals?scope=all&id=${item.request_id}`}
                    data-export-hide=""
                    className={cx(buttonClass({ variant: 'secondary', size: 'sm' }), 'print:hidden')}
                  >
                    <span>{t('actions.openApproval')}</span>
                    <ExternalLink size={12} aria-hidden />
                  </Link>
                )}
              </div>
              {!reading && item.command && (
                <div className="flex items-center gap-2 rounded-md bg-code-bg px-3 py-2">
                  <Terminal size={12} aria-hidden className="shrink-0 text-dim" />
                  <code className="min-w-0 flex-1 whitespace-pre-wrap font-mono text-[12px] text-code-fg [overflow-wrap:anywhere]">
                    {item.command}
                  </code>
                  {!staticMode && (
                    <span className="print:hidden" data-export-hide="">
                      <CopyButton text={item.command} label={t('actions.copyCommand')} showText={false} />
                    </span>
                  )}
                </div>
              )}
            </li>
          );
        })}
      </ul>
      <p className="m-0 border-t border-line/50 pt-1.5 text-[10.5px] leading-3.5 text-dim/70">{t('actions.advisoryNotice')}</p>
    </div>
  );
}

/** Deterministic SVG health scorecard with sub-dimensions, real coverage counts, and missing-data state. */
export function ScorecardBlock({ data }: { data: ScorecardBlockData }) {
  const { t } = useTranslation('reports');
  const score = typeof data.score === 'number' && !Number.isNaN(data.score) ? Math.max(0, Math.min(100, data.score)) : null;
  const { staticMode } = usePageRenderContext();
  const title = t('blocks.defaultTitle.scorecard');
  const mark = useChartMark(staticMode ? undefined : title, useId());
  const dims = data.dimensions ?? [];
  const cov = data.coverage;
  const deductions = (data.deductions ?? []).filter(d => d.count > 0);

  const radius = 34;
  const circumference = 2 * Math.PI * radius;
  const dashOffset = score === null ? circumference : circumference * (1 - score / 100);
  const strokeColor =
    score === null
      ? 'stroke-line-strong'
      : score >= 85
        ? 'stroke-ok'
        : score >= 60
          ? 'stroke-warn'
          : 'stroke-bad';
  const textColor =
    score === null
      ? 'text-dim'
      : score >= 85
        ? 'text-ok'
        : score >= 60
          ? 'text-warn'
          : 'text-bad';

  const hasSummaryMeta = Boolean(cov) || deductions.length > 0;

  return (
    <div className="@container/scorecard flex flex-col gap-3 @[540px]/scorecard:flex-row @[540px]/scorecard:items-center">
      <div className="flex min-w-0 items-center gap-3.5 @[540px]/scorecard:shrink-0">
        <div {...(score === null ? {} : mark(title, Math.round(score) + ' / 100'))}
          className="relative grid size-[88px] shrink-0 place-items-center rounded-full aria-pressed:ring-2 aria-pressed:ring-accent-fg [&[role=button]]:cursor-pointer">
          <svg viewBox="0 0 88 88" className="size-full -rotate-90" aria-hidden>
            <circle
              cx="44"
              cy="44"
              r={radius}
              fill="none"
              strokeWidth="7"
              className="stroke-panel-2"
              strokeDasharray={score === null ? '4 4' : undefined}
            />
            {score !== null && (
              <circle
                cx="44"
                cy="44"
                r={radius}
                fill="none"
                strokeWidth="7"
                strokeLinecap="round"
                strokeDasharray={circumference}
                strokeDashoffset={dashOffset}
                className={strokeColor}
              />
            )}
          </svg>
          <div className="absolute inset-0 flex flex-col items-center justify-center">
            <span className={cx('text-[28px] font-semibold tabular-nums lining-nums leading-8', textColor)}>
              {score === null ? '—' : Math.round(score)}
            </span>
            <span className="mt-0.5 text-[11px] leading-4 text-dim">
              {score === null ? t('scorecard.insufficient') : t('scorecard.outOf100')}
            </span>
          </div>
        </div>

        {hasSummaryMeta && (
          <div className="flex min-w-0 flex-col gap-1 text-[12px] leading-4">
            {cov && (
              <>
                <span className="text-muted">
                  {t('scorecard.passedJudged', {
                    passed: cov.passed ?? 0,
                    judged: cov.judged ?? 0,
                  })}
                </span>
                {(cov.unknown ?? 0) > 0 && (
                  <span className="text-warn">{t('scorecard.noDataCount', { count: cov.unknown ?? 0 })}</span>
                )}
                {cov.devices !== undefined && cov.covered_devices !== undefined && (
                  <span className="text-dim">
                    {t('scorecard.deviceCoverage', { covered: cov.covered_devices, total: cov.devices })}
                  </span>
                )}
              </>
            )}
            {deductions.length > 0 && (
              <div className="mt-0.5 flex flex-wrap gap-1">
                {deductions.map(item => (
                  <Badge key={item.key} tone={item.key === 'fail' ? 'bad' : 'warn'}>
                    {t(`scorecard.dimensions.${item.key}`, {
                      count: item.count,
                      defaultValue: `${item.key} · ${item.count}`,
                    })}
                  </Badge>
                ))}
              </div>
            )}
          </div>
        )}
      </div>

      {dims.length > 0 && (
        <div className="@container/dims min-w-0 flex-1 border-t border-line pt-2.5 @[540px]/scorecard:border-l @[540px]/scorecard:border-t-0 @[540px]/scorecard:pl-4 @[540px]/scorecard:pt-0">
          <div
            className={cx(
              'grid grid-cols-1 gap-x-4 gap-y-2 @[260px]/dims:grid-cols-2',
              dims.length === 3 && !hasSummaryMeta && '@[420px]/dims:grid-cols-3',
            )}
          >
            {dims.map(dim => {
              const dimScore = typeof dim.score === 'number' ? Math.round(dim.score) : null;
              return (
                <div key={dim.key} className="flex min-w-0 flex-col gap-1 py-1">
                  <div className="flex min-w-0 items-center justify-between gap-1 text-[12px] leading-4">
                    <span className="min-w-0 truncate text-muted">{t(`scorecard.dimensions.${dim.key}`, { defaultValue: dim.key })}</span>
                    <span className="shrink-0 font-semibold tabular-nums lining-nums text-fg">
                      {formatPercent(dim.score, 'percent')}
                    </span>
                  </div>
                  <div className="h-1.5 overflow-hidden rounded-full bg-panel-2">
                    <div
                      className={cx(
                        'h-full rounded-full',
                        dimScore === null ? 'bg-line-strong' : dimScore >= 85 ? 'bg-ok' : dimScore >= 60 ? 'bg-warn' : 'bg-bad',
                      )}
                      style={{ width: `${dimScore ?? 0}%` }}
                    />
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      )}
    </div>
  );
}

const evidenceStateDot: Record<string, string> = {
  abnormal: 'bg-bad',
  error: 'bg-bad',
  ok: 'bg-info',
  normal: 'bg-ok',
  empty: 'bg-line-strong',
  unknown: 'bg-warn',
};

function EvidenceRowItem({ row }: { row: EvidenceRowData }) {
  const { t } = useTranslation('reports');
  const formatFinding = useEvidenceFinding();
  const toolLabel = useEvidenceToolLabel();
  const { staticMode, highlightedEvidence, sources, citation } = usePageRenderContext();
  const [open, setOpen] = useState(false);
  const dot = evidenceStateDot[row.state] ?? 'bg-warn';
  const hasDetail = Boolean(row.summary);
  const refs = [...new Set([row.ref, ...(row.refs ?? [])])];
  const mergedCount = row.count ?? (refs.length > 1 ? refs.length : 1);
  const showStaticSummary = staticMode && hasDetail && row.state === 'abnormal';
  const isHighlighted = row === highlightedEvidence?.row;

  useEffect(() => {
    if (isHighlighted && hasDetail) setOpen(true);
  }, [isHighlighted, hasDetail, highlightedEvidence]);

  return (
    <li
      tabIndex={staticMode ? undefined : -1}
      data-evidence-refs={refs.join(' ')}
      data-evidence-active={isHighlighted || undefined}
      className={cx(
        '@container scroll-my-4 py-2 text-[13px] leading-5 transition-colors first:pt-0 last:pb-0 hover:bg-panel-2/25 focus-visible:outline-2 focus-visible:outline-accent-fg',
        isHighlighted && 'bg-selected/70',
      )}
    >
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
        {staticMode ? (
          <span className="inline-flex shrink-0 rounded-full" aria-label={t(`evidence.state.${row.state}`, { defaultValue: row.state })}>
            <span aria-hidden className={cx('size-2 rounded-full', dot)} />
          </span>
        ) : (
          <Tooltip content={t(`evidence.state.${row.state}`, { defaultValue: row.state })}>
            <span tabIndex={0} className="inline-flex shrink-0 rounded-full">
              <span aria-hidden className={cx('size-2 rounded-full', dot)} />
            </span>
          </Tooltip>
        )}
        <span className="min-w-0 max-w-full break-words rounded bg-panel-2 px-1.5 py-px text-[11px] font-medium text-muted">
          {toolLabel(row.tool)}
        </span>
        {mergedCount > 1 && (
          <span className="shrink-0 text-[11px] tabular-nums lining-nums text-dim">
            ×{mergedCount}
          </span>
        )}
        <span className={cx(
          'min-w-0 flex-1 whitespace-pre-wrap leading-5 text-fg [overflow-wrap:anywhere]',
          !staticMode && '@max-[460px]:order-last @max-[460px]:flex-none @max-[460px]:w-full',
          !staticMode && hasDetail && !open && 'line-clamp-2 print:line-clamp-none',
        )}>
          {formatFinding(row)}
        </span>
        {!staticMode && refs.every(ref => sources.get(ref)?.summaryOnly) && (
          <span className="shrink-0 text-xs text-muted">{t('blocks.summaryOnly')}</span>
        )}
        <RefChips refs={refs} sourceRow className="shrink-0 @max-[460px]:ms-auto" />
        {refs.map(ref => {
          const chart = sources.get(ref)?.chart;
          return chart && (
            <button
              key={ref}
              type="button"
              data-export-hide=""
              data-chart-target={chart.key}
              aria-label={`${t('blocks.goToChart')} · ${ref} · ${chart.title}`}
              onClick={chart.open}
              className="inline-flex min-h-6 items-center gap-1 text-xs text-accent-fg hover:underline focus-visible:outline-accent-fg print:hidden"
            >
              <LineChart size={13} aria-hidden />
              {refs.length > 1 ? ref : t('blocks.goToChart')}
            </button>
          );
        })}
        {citation?.row === row && (
          <button
            type="button"
            data-return-citation=""
            data-export-hide=""
            onClick={() => {
              citation.origin.focus({ preventScroll: true });
              citation.origin.scrollIntoView({ block: 'center' });
            }}
            className="min-h-7 text-xs text-accent-fg hover:underline focus-visible:outline-accent-fg print:hidden"
          >
            {t('blocks.returnCitation')}
          </button>
        )}
        {!staticMode && hasDetail && (
          <button
            type="button"
            aria-expanded={open}
            data-export-hide=""
            onClick={() => setOpen(prev => !prev)}
            className="shrink-0 text-[12px] text-accent-fg hover:underline print:hidden"
          >
            {open ? t('blocks.collapse') : t('blocks.detail')}
          </button>
        )}
      </div>
      {row.summary && (showStaticSummary ? (
        <pre className="m-0 mt-2 max-h-40 overflow-auto whitespace-pre-wrap break-words rounded bg-code-bg px-2.5 py-2 font-mono text-[12px] leading-4 text-code-fg print:max-h-none">
          {row.summary}
        </pre>
      ) : !staticMode && (
        // On screen the detail opens and closes in place instead of popping in.
        <Expand open={open}>
          <pre className="m-0 mt-2 max-h-40 overflow-auto whitespace-pre-wrap break-words rounded bg-code-bg px-2.5 py-2 font-mono text-[12px] leading-4 text-code-fg print:max-h-none">
            {row.summary}
          </pre>
        </Expand>
      ))}
    </li>
  );
}

/** Evidence list: dense structured rows separated by hairlines, with normal/empty items folded. */
export function EvidenceBlock({ data }: { data: EvidenceBlockData }) {
  const { t } = useTranslation('reports');
  const { highlightedEvidence } = usePageRenderContext();
  const rows = data.rows ?? [];
  if (rows.length === 0) return null;

  const primary = rows.filter(r => r.state !== 'normal' && r.state !== 'empty');
  const normal = rows.filter(r => r.state === 'normal');
  const empty = rows.filter(r => r.state === 'empty');
  const countRows = (items: EvidenceRowData[]) =>
    items.reduce((acc, row) => acc + evidenceRowCount(row), 0);
  const normalCount = data.counts?.normal ?? countRows(normal);
  const emptyCount = data.counts?.empty ?? countRows(empty);
  const hasHighlighted = (items: EvidenceRowData[]) =>
    Boolean(highlightedEvidence && items.includes(highlightedEvidence.row));

  return (
    <div className="flex flex-col gap-2">
      {primary.length > 0 && (
        <ul className="m-0 flex list-none flex-col divide-y divide-line p-0">
          {primary.map((row, idx) => (
            <EvidenceRowItem key={`${row.ref}-${idx}`} row={row} />
          ))}
        </ul>
      )}
      {normal.length > 0 && (
        <BlockFold title={t('evidence.state.normal')} count={normalCount} tone="ok" borderless defaultOpen={hasHighlighted(normal)}>
          <ul className="m-0 flex list-none flex-col divide-y divide-line p-0">
            {normal.map((row, idx) => (
              <EvidenceRowItem key={`${row.ref}-${idx}`} row={row} />
            ))}
          </ul>
        </BlockFold>
      )}
      {empty.length > 0 && (
        <BlockFold title={t('evidence.state.empty')} count={emptyCount} borderless defaultOpen={hasHighlighted(empty)}>
          <ul className="m-0 flex list-none flex-col divide-y divide-line p-0">
            {empty.map((row, idx) => (
              <EvidenceRowItem key={`${row.ref}-${idx}`} row={row} />
            ))}
          </ul>
        </BlockFold>
      )}
    </div>
  );
}

const statusDotTone: Record<string, Tone> = {
  pass: 'ok',
  ok: 'ok',
  healthy: 'ok',
  fixed: 'ok',
  recovered: 'ok',
  done: 'ok',
  succeeded: 'ok',
  approved: 'ok',
  completed: 'ok',
  confirmed: 'ok',
  better: 'info',
  accepted: 'info',
  warn: 'warn',
  warning: 'warn',
  degraded: 'warn',
  affected: 'warn',
  pending: 'warn',
  running: 'warn',
  draft: 'warn',
  open: 'bad',
  fail: 'bad',
  bad: 'bad',
  down: 'bad',
  unhealthy: 'bad',
  critical: 'bad',
  failed: 'bad',
  rejected: 'bad',
  expired: 'bad',
  new: 'bad',
  worse: 'bad',
  high: 'bad',
  medium: 'warn',
  low: 'info',
  p1: 'bad',
  p2: 'warn',
  p3: 'info',
  p4: 'neutral',
  nodata: 'neutral',
  ignored: 'neutral',
  cancelled: 'neutral',
  canceled: 'neutral',
  unknown: 'neutral',
};

const nonNumericTableKeys = new Set(['at', 'finished_at', 'due', 'id', 'device_id', 'rule', 'check_id']);
const nowrapTableCols = new Set([
  'type',
  'kind',
  'owner',
  'status',
  'previous_status',
  'change',
  'at',
  'finished_at',
  'due',
  'severity',
  'level',
  'postmortem',
  'object',
]);
const wideTextTableCols = new Set(['title', 'text', 'root_cause', 'finding', 'summary', 'description', 'incident']);

function isNumericTableValue(val: unknown): boolean {
  if (typeof val === 'number') return Number.isFinite(val);
  if (typeof val !== 'string') return false;
  const trimmed = val.trim();
  if (!trimmed) return false;
  return /^[+\-\u2212]?\d[\d,]*(?:\.\d+)?(?:\s*(?:%|pp|ms|s|min|h|B|KiB|MiB|GiB|TiB|rps|\/s|\/min|x|×))?$/i.test(trimmed);
}

const SCREEN_TABLE_ROW_CAP = 10;

/** Compact §3.5 table: borderless outer wrap, strong header/footer rule, unified column unit, dot+text status, 10-row screen cap. */
/** Identifiers up to this visual length (CJK counts 2) stay on one line in a table cell. */
const MONO_ID_NOWRAP_MAX = 32;

export function TableBlock({
  data,
  blockKey,
  truncated,
}: {
  data: TableBlockData;
  blockKey?: string;
  truncated?: boolean;
}) {
  const { t } = useTranslation('reports');
  const { t: tInvestigate } = useTranslation('investigate', { useSuspense: false });
  const { staticMode, timezone, exportMeta } = usePageRenderContext();
  const siteTz = useTimezone();
  const effectiveTz = resolveEffectiveTz(exportMeta?.timezone, timezone, siteTz);
  const [expanded, setExpanded] = useState(false);
  const columns = data.columns ?? [];
  const rows = data.rows ?? [];
  if (columns.length === 0 || rows.length === 0) {
    return <p className="m-0 text-[13px] leading-5 text-dim">{t('blocks.emptyTable')}</p>;
  }

  const isActionItems = isPostmortemActionItemsTable(blockKey, columns);
  const isDisposal = isPostmortemDisposalTable(blockKey, columns);

  const canCap = !staticMode && rows.length > SCREEN_TABLE_ROW_CAP;
  const visibleRows = canCap && !expanded ? rows.slice(0, SCREEN_TABLE_ROW_CAP) : rows;

  const numericCols = new Set(
    columns
      .filter(col => {
        if (nonNumericTableKeys.has(col.key)) return false;
        const vals = rows
          .map(r => r[col.key])
          .filter(v => v !== null && v !== undefined && v !== '' && v !== '—' && v !== '-');
        return vals.length > 0 && vals.every(isNumericTableValue);
      })
      .map(col => col.key),
  );

  const errorRateValues = rows
    .map(row => row.error_rate)
    .filter((v): v is number => typeof v === 'number' && Number.isFinite(v));
  const p99Values = rows
    .map(row => row.p99_seconds)
    .filter((v): v is number => typeof v === 'number' && Number.isFinite(v));
  const p99Scale = p99Values.length > 0 ? pickScale(p99Values, 's') : null;

  const columnTitle = (col: { key: string; label?: string }) => {
    const pmHeader = isActionItems || isDisposal
      ? t(`pages.postmortem.columns.${col.key}`, { defaultValue: '' })
      : '';
    const base = pmHeader || col.label || t(`table.columns.${col.key}`, { defaultValue: col.key });
    if (col.key === 'error_rate' && errorRateValues.length > 0) {
      return `${base} (%)`;
    }
    if (col.key === 'p99_seconds' && p99Scale?.unit) {
      return `${base} (${p99Scale.unit})`;
    }
    return base;
  };

  const renderCell = (colKey: string, value: unknown, row: Record<string, unknown>) => {
    if (isActionItems && colKey === 'type' && (value === null || value === undefined || value === '')) {
      return <span className="text-dim">{t('pages.postmortem.noActionType')}</span>;
    }
    if (value === null || value === undefined || value === '') {
      return <span className="text-dim">—</span>;
    }
    if ((colKey === 'at' || colKey === 'finished_at') && (typeof value === 'number' || typeof value === 'string')) {
      const formatted = formatAbsDateTime(value, effectiveTz);
      if (formatted) return formatted;
      // An unparsable time never reaches a printed or exported page as raw text.
      if (isDisposal || staticMode) return '—';
    }
    if (typeof value === 'number') {
      if (colKey === 'error_rate') {
        return formatMetricValue(value, value > 1 ? '%' : 'ratio').replace(/%$/, '');
      }
      if (colKey === 'p99_seconds' && p99Scale) {
        return formatScaledValue(value, p99Scale, false);
      }
      return formatMetricValue(value);
    }
    if (typeof value === 'boolean') {
      return (
        <span className="inline-flex items-center gap-1.5 text-fg">
          <StatusDot tone={value ? 'ok' : 'neutral'} size="xs" />
          <span>{value ? t('table.yes') : t('table.no')}</span>
        </span>
      );
    }
    const text = formatPercentLiteral(String(value));
    if (isActionItems && colKey === 'type') {
      return t(`pages.postmortem.actionTypes.${text.toLowerCase()}`, { defaultValue: text });
    }
    if (isActionItems && colKey === 'due') {
      const overdue = isActionItemOverdue(text, row.status, effectiveTz);
      return (
        <span className="inline-flex flex-wrap items-center gap-1.5 tabular-nums lining-nums">
          <span>{text}</span>
          {overdue && (
            staticMode ? (
              <span className="font-semibold text-bad">{t('pages.postmortem.overdue')}</span>
            ) : (
              <Badge tone="bad">{t('pages.postmortem.overdue')}</Badge>
            )
          )}
        </span>
      );
    }
    if (isDisposal && colKey === 'kind') {
      return t(`pages.postmortem.disposalKinds.${text.toLowerCase()}`, { defaultValue: text });
    }
    if (colKey === 'kind') {
      const kind = text.toLowerCase();
      return t(`kinds.${kind}`, {
        defaultValue: tInvestigate(`rca.kind.${kind}`, { defaultValue: staticMode ? t('table.values.unknown') : text }),
      });
    }
    if (colKey === 'template') {
      return t(`templates.titles.${text}`, { defaultValue: text });
    }
    if (colKey === 'level') {
      return t(`table.values.${text.toLowerCase()}`, { defaultValue: staticMode ? t('table.values.unknown') : text });
    }
    if (colKey === 'status' || colKey === 'previous_status' || colKey === 'change' || colKey === 'severity' || colKey === 'postmortem') {
      const lower = text.toLowerCase();
      const dotTone = statusDotTone[lower] ?? 'neutral';
      if (/^p[1-4]$/.test(lower)) {
        return (
          <span className="inline-flex items-center gap-1.5 text-fg">
            <StatusDot tone={dotTone} size="xs" />
            <span>{text.toUpperCase()}</span>
          </span>
        );
      }
      const fallback = t(`doc.statuses.${lower}`, {
        defaultValue: t(`evidence.state.${lower}`, { defaultValue: staticMode ? t('table.values.unknown') : text }),
      });
      return (
        <span className="inline-flex items-center gap-1.5 text-fg">
          <StatusDot tone={dotTone} size="xs" />
          <span>{t(`table.values.${lower}`, { defaultValue: fallback })}</span>
        </span>
      );
    }
    if (colKey === 'check_id') {
      return t(`table.checks.${text}`, { defaultValue: text });
    }
    return text;
  };

  return (
    <div className="flex flex-col gap-1.5">
      <div className="w-full max-w-full overflow-x-auto print:overflow-visible">
        <Table className="text-[13px] leading-5">
          <THead className="border-b border-line-strong bg-transparent text-[13px] font-semibold text-muted">
            <Tr>
              {columns.map(col => (
                <Th
                  key={col.key}
                  className={cx(
                    'px-3 py-2 font-semibold',
                    !staticMode && 'whitespace-nowrap',
                    numericCols.has(col.key) ? 'text-right' : 'text-left',
                  )}
                >
                  {columnTitle(col)}
                </Th>
              ))}
            </Tr>
          </THead>
          <TBody className="border-b border-line-strong">
            {visibleRows.map((row, rowIdx) => (
              <Tr key={rowIdx} className="border-t border-line first:border-t-0">
                {columns.map(col => {
                  const val = row[col.key];
                  const isNumeric = numericCols.has(col.key);
                  const isTime = col.key === 'at' || col.key === 'finished_at' || col.key === 'due';
                  const isNowrap = nowrapTableCols.has(col.key);
                  const isWideText = wideTextTableCols.has(col.key);
                  const isMonoId =
                    col.key === 'device_name' ||
                    col.key === 'device_id' ||
                    col.key === 'host' ||
                    col.key === 'service' ||
                    col.key === 'mount' ||
                    col.key === 'rule' ||
                    col.key === 'id' ||
                    (col.key.endsWith('_id') && col.key !== 'check_id');
                  const rowStatus = typeof row.status === 'string' ? row.status.toLowerCase() : '';
                  const emphasizeMetric =
                    (col.key === 'p99_seconds' || col.key === 'error_rate') &&
                    (rowStatus === 'degraded' || rowStatus === 'down' || rowStatus === 'unhealthy' || rowStatus === 'fail' || rowStatus === 'bad');
                  const metricHighlightClass =
                    rowStatus === 'down' || rowStatus === 'unhealthy' || rowStatus === 'fail' || rowStatus === 'bad'
                      ? 'font-semibold text-bad'
                      : 'font-semibold text-warn';
                  return (
                    <Td
                      key={col.key}
                      className={cx(
                        'h-9 px-3 py-2',
                        !staticMode && isNowrap && 'whitespace-nowrap',
                        !staticMode && isWideText && 'min-w-[160px]',
                        isNumeric
                          ? cx('whitespace-nowrap text-right tabular-nums lining-nums', emphasizeMetric ? metricHighlightClass : 'text-fg')
                          : isTime
                            ? 'whitespace-nowrap text-left tabular-nums lining-nums text-muted'
                            : isMonoId
                              ? cx(
                                  // A long identifier wraps rather than pushing the table past the page.
                                  !(typeof val === 'string' && labelVisualLength(val) > MONO_ID_NOWRAP_MAX) && 'whitespace-nowrap',
                                  'font-mono text-[12px] text-code-fg',
                                )
                              : 'text-muted',
                      )}
                    >
                      {renderCell(col.key, val, row)}
                    </Td>
                  );
                })}
              </Tr>
            ))}
          </TBody>
        </Table>
      </div>
      {canCap && (
        <div className="flex items-center justify-between pt-1 print:hidden" data-export-hide="">
          <button
            type="button"
            onClick={() => setExpanded(prev => !prev)}
            className="text-[12px] font-medium text-accent-fg hover:underline"
          >
            {expanded
              ? t('blocks.collapseRows', { shown: SCREEN_TABLE_ROW_CAP })
              : t('blocks.showAllRows', { total: rows.length })}
          </button>
        </div>
      )}
      {(truncated || (typeof data.total === 'number' && data.total > rows.length)) && (
        <p className="m-0 text-[12px] leading-4 text-dim">
          {t('blocks.showingRows', { shown: rows.length, total: data.total ?? rows.length })}
        </p>
      )}
    </div>
  );
}

export function blockCountLabel(block: ResolvedBlock): string | null {
  const data = (block.data ?? {}) as Record<string, unknown>;
  if (block.type === 'evidence' && typeof data.total === 'number') {
    const counts = (data.counts ?? {}) as Record<string, number>;
    const abnormal = counts.abnormal ?? 0;
    return abnormal > 0 ? `${abnormal}/${data.total}` : String(data.total);
  }
  if (block.type === 'checklist' && block.key !== 'verification' && Array.isArray(data.items) && data.items.length > 0) {
    const items = data.items as { result?: string }[];
    const passed = items.filter(i => i.result === 'pass').length;
    return `${passed}/${items.length}`;
  }
  if (Array.isArray(data.items)) return String(data.items.length);
  if (Array.isArray(data.rows)) return String(data.rows.length);
  if (Array.isArray(data.events)) return String(data.events.length);
  if (Array.isArray(data.lines)) return String(data.lines.length);
  if (Array.isArray(data.pairs)) return String(data.pairs.length);
  return null;
}
