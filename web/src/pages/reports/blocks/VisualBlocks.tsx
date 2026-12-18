import { ChevronRight, ExternalLink, LineChart, Search } from 'lucide-react';
import { Suspense, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type ReactElement } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { lazyRetry as lazy } from '../../../app/ErrorBoundary';
import { dayKey, formatClock, formatDateTime } from '../../../lib/format';
import { useTimezone } from '../../../lib/session';
import { Badge, CopyButton, Expand, Table, TableScroll, TBody, Td, Th, THead, Tooltip, Tr, type Tone } from '../../../ui';
import { cx } from '../../../ui/cx';
import { useChartPick } from '../../../ui/chart/useChartPick';
import { bindRangeGesture } from '../../../ui/rangeGesture';
import { hasMixedEvidence } from '../../investigate/RcaEvidence';
import { formatSpan } from '../../investigate/format';
import { rcaVerdictNote, rcaVerdictText } from '../../investigate/rcaVerdict';
import { TraceWaterfall } from '../../telemetry/TraceWaterfall';
import { cleanSeriesLabel, extractInlineRefs, formatAbsDateTime, formatMetricValue, formatUnitLabel } from '../format';
import { usePageLabels } from '../labels';
import { layerTierTone, tierTokens } from '../../topology/map/visual';
import { PreviewChartSvg } from './chart/PreviewChartSvg';
import { reportSelection, reportTitle } from './chart/reportPick';
import type { LineSeriesVisual } from './chart/buildOption';
import type { PrerenderedChart } from './chart/ssrChart';
import {
  canUseTimelineRail,
  isRcaRanking,
  TIMELINE_VERTICAL_CAP,
  topologyShape,
} from './dashLayout';
import { useNarrowWidth } from './useNarrowWidth';
import { PhaseTimeline } from './PhaseTimeline';
import { hasPhaseTimeline } from './phaseModel';
import { BlockFold, RefChips, usePageRenderContext } from './RichText';
import type {
  ChartBlockData,
  ChartSeries,
  LogExcerptBlockData,
  RankingBlockData,
  RcaCandidateItem,
  RcaSupportItem,
  TimelineBlockData,
  TimelineEvent,
  TopologyBlockData,
  TopologyNodeCard,
  ValueRankingItem,
  WaterfallBlockData,
} from '../types';

const LazyChartBlock = lazy(() => import('./chart/ChartBlock'));

const seriesStrokes = [
  'var(--color-series-1)',
  'var(--color-series-2)',
  'var(--color-series-3)',
  'var(--color-series-4)',
  'var(--color-series-5)',
  'var(--color-series-6)',
];

const rcaDims = ['strength', 'trace', 'order', 'change', 'log'] as const;

function asSupport(item: RcaSupportItem | string): RcaSupportItem {
  return typeof item === 'string' ? { text: item } : item;
}

function signalRank(item: RcaCandidateItem, signal: string) {
  const rank = item.ranks?.[signal];
  return rank && rank > 0 && !item.neutral_signals?.includes(signal) ? rank : undefined;
}

/** Only compare differing observations. A neutral signal's rank is a placeholder. */
function CandidateComparison({ items }: { items: RcaCandidateItem[] }) {
  const { t: tInv } = useTranslation('investigate', { keyPrefix: 'rca' });
  const { timezone, exportMeta } = usePageRenderContext();
  const siteTz = useTimezone();
  const tz = exportMeta?.timezone || timezone || siteTz;
  const starts = items.map(item => item.onset?.start && Number.isFinite(Date.parse(item.onset.start)) ? item.onset.start : undefined);
  const crossDay = new Set(starts.flatMap(at => at ? [dayKey(at, tz)] : [])).size > 1;
  const columns = [
    { label: tInv('onset'), values: starts.map(at => at && formatClock(at, tz, crossDay)) },
    ...rcaDims.map(dim => ({
      label: tInv(`signal.${dim}`),
      values: items.map(item => {
        const rank = signalRank(item, dim);
        return rank ? `#${rank}` : undefined;
      }),
    })),
    { label: tInv('supports'), values: items.map(item => item.supports?.length) },
    { label: tInv('against'), values: items.map(item => item.against?.length) },
  ].filter(column => column.values.some(value => value !== column.values[0]));
  if (!columns.length) return null;
  const names = items.map(item => item.object || item.id || tInv('unknown'));
  return <CandidateTable names={names} columns={columns} />;
}

function CandidateTable({ names, columns }: {
  names: string[];
  columns: { label: string; values: (string | number | undefined)[] }[];
}) {
  const { t } = useTranslation('reports');
  const frame = useRef<HTMLDivElement>(null);
  const compact = useNarrowWidth(frame, 576);
  // On small screens keep two candidates side by side, with one observation per row.
  const size = compact ? 2 : names.length;
  return (
    <TableScroll ref={frame} aria-label={t('ranking.comparison')} className="space-y-3">
      {Array.from({ length: Math.ceil(names.length / size) }, (_, group) => {
        const start = group * size;
        const labels = compact ? names.slice(start, start + size) : columns.map(col => col.label);
        const rows = compact
          ? columns.map(col => ({ label: col.label, values: col.values.slice(start, start + size) }))
          : names.map((label, i) => ({ label, values: columns.map(col => col.values[i]) }));
        return (
          <Table key={start} data-candidate-comparison="" density="compact" className={compact ? 'table-fixed' : undefined}>
            <THead>
              <Tr>
                <Th scope="col" className={compact ? 'px-2 whitespace-normal!' : 'sticky left-0 bg-panel-2'}>
                  {t(compact ? 'ranking.measure' : 'ranking.candidate')}
                </Th>
                {labels.map((label, i) => (
                  <Th key={i} scope="col" align="right" className={compact ? 'px-2 whitespace-normal! [overflow-wrap:anywhere]' : undefined}>
                    {label}
                  </Th>
                ))}
              </Tr>
            </THead>
            <TBody>
              {rows.map(({ label, values }, i) => (
                <Tr key={i}>
                  <Th scope="row" className={cx('text-left font-medium whitespace-normal! [overflow-wrap:anywhere]',
                    compact ? 'h-auto px-2 py-1 text-xs text-muted' : 'sticky left-0 min-w-24 max-w-40 bg-panel')}>
                    {label}
                  </Th>
                  {values.map((value, j) => (
                    <Td key={j} className={cx('text-right', compact && 'h-auto px-2 py-1 [overflow-wrap:anywhere]')}>{value ?? '—'}</Td>
                  ))}
                </Tr>
              ))}
            </TBody>
          </Table>
        );
      })}
    </TableScroll>
  );
}

function RcaCandidateRow({
  index,
  item,
  maxBar,
}: {
  index: number;
  item: RcaCandidateItem;
  maxBar: number;
}) {
  const { t } = useTranslation('reports');
  const { t: tInv } = useTranslation('investigate', { keyPrefix: 'rca' });
  const { timezone: pageTz, staticMode, exportMeta } = usePageRenderContext();
  const siteTz = useTimezone();
  const timezone = exportMeta?.timezone || pageTz || siteTz || Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  const hasRanks =
    (item.coverage ?? 0) > 0 ||
    Boolean(item.ranks && Object.values(item.ranks).some(v => typeof v === 'number' && v > 0));
  const [open, setOpen] = useState(item.status === 'adopted');
  const barVal = typeof item.bar === 'number' && item.bar > 0 ? item.bar : null;
  const barPct = barVal !== null && maxBar > 0 ? Math.max(8, Math.round((barVal / maxBar) * 100)) : 0;

  const statusTone: Tone =
    item.status === 'adopted' ? 'accent' : item.status === 'excluded' ? 'neutral' : 'warn';
  const statusLabel =
    item.status === 'adopted'
      ? t('ranking.adopted')
      : item.status === 'excluded'
        ? t('ranking.excluded')
        : t('ranking.undecided');

  const reasonParts = extractInlineRefs(item.reason ?? '');
  const mergedRefs = [...new Set([...(item.refs ?? []), ...reasonParts.refs])];
  const supports = (item.supports ?? []).map(asSupport);
  const against = (item.against ?? []).map(asSupport);
  const onsetValid = Boolean(item.onset?.start && !Number.isNaN(Date.parse(item.onset.start)));
  const onsetStr = onsetValid
    ? formatDateTime(item.onset!.start!, timezone, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
    : item.onset?.start;
  const onsetFull = onsetValid ? formatClock(item.onset!.start!, timezone, true) : undefined;
  const firstFailure = item.first_failure?.service
    ? `${item.first_failure.service}${item.first_failure.operation ? ` · ${item.first_failure.operation}` : ''}${item.first_failure.peer ? ` → ${item.first_failure.peer}` : ''}`
    : null;
  const hasDetails = hasRanks || Boolean(firstFailure || onsetStr) || supports.length + against.length > 0;
  const expanded = hasDetails && (Boolean(staticMode) || open);

  const headerInner = (
    <>
      <span className="w-4 shrink-0 text-[12px] tabular-nums lining-nums text-dim">{index + 1}</span>
      <span className="min-w-0 max-w-full break-all font-mono text-[13px] font-semibold text-fg">
        {item.object ?? tInv('unknown')}
      </span>
      {item.kind && (
        <Badge tone="neutral">{tInv(`kind.${item.kind}`, { defaultValue: item.kind })}</Badge>
      )}
      <div className="flex min-w-[100px] flex-1 items-center gap-2">
        <div className="h-2 min-w-[72px] max-w-[180px] flex-1 overflow-hidden rounded-full bg-panel-2">
          {barVal !== null ? (
            <div
              className={cx(
                'h-full rounded-full transition-[width] motion-base',
                item.status === 'excluded' ? 'bg-dim/70' : 'bg-accent-fg',
              )}
              style={{ width: `${barPct}%` }}
            />
          ) : (
            <div className="h-full w-full border border-dashed border-line-strong/60 bg-transparent" />
          )}
        </div>
        {hasRanks && (
          <div className="hidden items-center gap-1 sm:flex" aria-hidden>
            {rcaDims.map(dim => {
              const rank = signalRank(item, dim);
              const dotEl = (
                <span
                  key={dim}
                  className={cx(
                    'size-1.5 rounded-full',
                    rank ? 'bg-accent-fg' : 'bg-line-strong',
                  )}
                />
              );
              if (staticMode) return dotEl;
              return (
                <Tooltip
                  key={dim}
                  content={`${tInv(`signal.${dim}`)}: ${rank ? `#${rank}` : tInv('unknown')}`}
                >
                  {dotEl}
                </Tooltip>
              );
            })}
          </div>
        )}
      </div>
      {hasMixedEvidence(item) && <Badge tone="warn">{tInv('mixedEvidence')}</Badge>}
      <Badge tone={statusTone}>{statusLabel}</Badge>
      {!staticMode && hasDetails && (
        <ChevronRight
          size={14}
          aria-hidden
          className={cx('motion-base shrink-0 text-dim transition-transform', expanded && 'rotate-90')}
        />
      )}
    </>
  );

  const detailContent = hasDetails ? (
    <div className="mt-2 flex flex-col gap-2 border-t border-line pt-2 pl-6 text-[12px]">
      {hasRanks && (
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-muted">
          <span className="text-[11px] tabular-nums lining-nums text-dim">
            {t('ranking.coverage', { count: item.coverage ?? 0, total: 5 })}
          </span>
          {rcaDims.map(dim => {
            const rank = signalRank(item, dim);
            return (
              <span key={dim} className="inline-flex items-center gap-1">
                <span className="text-dim">{tInv(`signal.${dim}`)}</span>
                <span className={cx('tabular-nums lining-nums', rank ? 'font-semibold text-fg' : 'text-dim')}>
                  {rank ? `#${rank}` : tInv('unknown')}
                </span>
              </span>
            );
          })}
        </div>
      )}
      {(firstFailure || onsetStr) && (
        <div className="flex flex-wrap gap-x-4 gap-y-1 text-muted">
          {firstFailure && (
            <span>
              {tInv('firstFailure')} <span className="font-mono text-code-fg">{firstFailure}</span>
            </span>
          )}
          {onsetStr && (
            <span title={onsetFull}>
              {tInv('onset')} <span className="font-mono text-code-fg">{onsetStr}</span>
            </span>
          )}
        </div>
      )}
      {supports.length + against.length > 0 && (
        <ul className="m-0 flex list-none flex-col gap-1 p-0">
          {supports.map((s, idx) => (
            <li key={`s-${idx}`} className="flex items-start gap-1.5 text-muted">
              <Badge tone="ok">{tInv('supports')}</Badge>
              <span className="min-w-0 flex-1 break-words">{s.text}</span>
            </li>
          ))}
          {against.map((a, idx) => (
            <li key={`a-${idx}`} className="flex items-start gap-1.5 text-muted">
              <Badge tone="warn">{tInv('against')}</Badge>
              <span className="min-w-0 flex-1 break-words">{a.text}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  ) : null;

  return (
    <li className="py-2.5 first:pt-0 last:pb-0">
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
        {staticMode || !hasDetails ? (
          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1.5 text-left">
            {headerInner}
          </div>
        ) : (
          <button
            type="button"
            aria-expanded={expanded}
            onClick={() => setOpen(prev => !prev)}
            className="motion-fast flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1.5 text-left transition-colors hover:text-accent-fg"
          >
            {headerInner}
          </button>
        )}
        <RefChips refs={mergedRefs} />
      </div>

      {reasonParts.clean && (
        staticMode ? (
          <p className="m-0 mt-1 truncate pl-6 text-[12px] text-muted">{reasonParts.clean}</p>
        ) : (
          <Tooltip content={reasonParts.clean}>
            <p className="m-0 mt-1 truncate pl-6 text-[12px] text-muted">{reasonParts.clean}</p>
          </Tooltip>
        )
      )}

      {detailContent && (staticMode ? detailContent : <Expand open={expanded}>{detailContent}</Expand>)}
    </li>
  );
}

type ValueRankingItemExt = ValueRankingItem & { semantic?: string; threshold?: number };

function rankingLevelBadgeTone(level?: string): Tone {
  switch ((level ?? '').toLowerCase()) {
    case 'error':
    case 'fatal':
    case 'critical':
      return 'bad';
    case 'warn':
    case 'warning':
      return 'warn';
    case 'info':
      return 'info';
    default:
      return 'neutral';
  }
}

function rankingBarClass(item: ValueRankingItemExt, isWaterline: boolean): string {
  const sem = (item.semantic ?? '').toLowerCase();
  if (sem === 'error' || sem === 'bad') return 'bg-bad';
  if (sem === 'warn' || sem === 'warning') return 'bg-warn';
  if (sem === 'ok') return 'bg-ok';

  const lvl = (item.level ?? '').toLowerCase();
  if (lvl === 'error' || lvl === 'fatal' || lvl === 'critical' || lvl === 'bad' || lvl === 'high') return 'bg-bad';
  if (lvl === 'warn' || lvl === 'warning' || lvl === 'medium') return 'bg-warn';
  if (lvl === 'ok' || lvl === 'pass') return 'bg-ok';

  if (typeof item.threshold === 'number' && item.value >= item.threshold) return 'bg-bad';

  if (isWaterline) {
    const pctVal = item.unit === 'ratio' ? item.value * 100 : item.value;
    if (pctVal >= 90) return 'bg-bad';
    if (pctVal >= 80) return 'bg-warn';
    return 'bg-series-1';
  }
  return 'bg-series-1';
}

/** RCA 5-dimension ranking or generic metric/log ranking with horizontal bars. */
export function RankingBlock({ data }: { data: RankingBlockData }) {
  const pick = useChartPick('report:rank:' + useId());
  const { t } = useTranslation('reports');
  const { t: tInv } = useTranslation('investigate', { keyPrefix: 'rca' });
  const { staticMode } = usePageRenderContext();

  if (isRcaRanking(data)) {
    const items = (data.items ?? []) as RcaCandidateItem[];
    if (data.verdict === 'insufficient_evidence') {
      return <p className="m-0 text-[13px] leading-5 text-warn">{rcaVerdictText(data, tInv)}</p>;
    }
    if (data.verdict === 'no_anomaly') {
      const note = rcaVerdictNote(data);
      return (
        <div className="flex flex-col gap-0.5">
          <p className="m-0 text-[13px] leading-5 text-muted">{rcaVerdictText(data, tInv)}</p>
          {note && (
            staticMode ? (
              <p className="m-0 truncate text-[12px] text-dim">{note}</p>
            ) : (
              <Tooltip content={note}>
                <p className="m-0 truncate text-[12px] text-dim">{note}</p>
              </Tooltip>
            )
          )}
        </div>
      );
    }
    const maxBar = Math.max(
      1,
      ...items.map(item => (typeof item.bar === 'number' && item.bar > 0 ? item.bar : 0)),
    );
    return (
      <div className="flex flex-col gap-2">
        {data.verdict === 'insufficient_baseline' && (
          <p className="m-0 border-l-2 border-warn pl-2.5 text-[12px] text-warn">
            {tInv('insufficientBaseline', {
              have: data.baseline_minutes ?? tInv('missing'),
              need: data.baseline_required_minutes ?? 30,
            })}
          </p>
        )}
        {data.ambiguous_scope && data.ambiguous_scope.length > 0 && (
          <p className="m-0 text-[12px] text-warn">{tInv('reason.ambiguous_scope')}</p>
        )}
        {!staticMode && data.verdict === 'candidates' && items.length > 1 && <CandidateComparison items={items} />}
        {items.length === 0 ? (
          <p className="m-0 text-[13px] text-dim">{tInv('noCandidates')}</p>
        ) : (
          <ol className="m-0 flex list-none flex-col divide-y divide-line p-0">
            {items.map((item, idx) => (
              <RcaCandidateRow key={item.id ?? idx} index={idx} item={item} maxBar={maxBar} />
            ))}
          </ol>
        )}
      </div>
    );
  }

  const items = (data.items ?? []) as ValueRankingItemExt[];
  if (items.length === 0) {
    return <p className="m-0 text-[13px] text-dim">{t('blocks.missingData')}</p>;
  }
  const pctUnits = items.every(i => i.unit === '%' || i.unit === 'ratio');
  const pctVals = items.map(i => (i.unit === 'ratio' ? i.value * 100 : i.value)).filter(Number.isFinite);
  const isPercentWaterline =
    pctUnits && pctVals.length > 0 && Math.min(...pctVals) >= 0 && Math.max(...pctVals) <= 100 && Math.max(...pctVals) >= 25;
  const maxVal = isPercentWaterline
    ? (items[0]?.unit === 'ratio' ? 1 : 100)
    : Math.max(1e-9, ...items.map(item => Math.abs(item.value || 0)));

  return (
    <ol className="m-0 flex list-none flex-col gap-2.5 p-0">
      {items.map((item, idx) => {
        const pct = item.value === 0 ? 0 : Math.max(2, Math.min(100, Math.round((Math.abs(item.value) / maxVal) * 100)));
        const barColor = rankingBarClass(item, isPercentWaterline);
        return (
          <li key={`${item.label}-${idx}`} className="flex flex-col gap-1">
            <div className="flex items-center justify-between gap-2 text-[13px] leading-5">
              <span className="flex min-w-0 items-center gap-1.5">
                <span className="w-4 shrink-0 text-[12px] tabular-nums lining-nums text-dim">{idx + 1}</span>
                {item.level && (
                  <Badge tone={rankingLevelBadgeTone(item.level)}>
                    {t(`table.values.${item.level.toLowerCase()}`, { defaultValue: staticMode ? t('table.values.unknown') : item.level })}
                  </Badge>
                )}
                {staticMode ? (
                  <span className="truncate font-mono text-[12px] text-fg">{item.label}</span>
                ) : (
                  <Tooltip content={item.label}>
                    <span className="truncate font-mono text-[12px] text-fg">{item.label}</span>
                  </Tooltip>
                )}
              </span>
              <span className="shrink-0 font-semibold tabular-nums lining-nums text-fg">
                {formatMetricValue(item.value, item.unit)}
              </span>
            </div>
            <div className={cx('h-1.5 rounded-full bg-panel-2', !staticMode && pick.enabled ? 'relative' : 'overflow-hidden')}>
              {pct > 0 && <div className={cx('h-full rounded-full', barColor)} style={{ width: `${pct}%` }} />}
              {!staticMode && pick.enabled && Number.isFinite(item.value) && (
                <button type="button" data-export-hide="" aria-label={item.label}
                  aria-pressed={pick.items.some(p => p.key === String(idx))}
                  className="absolute inset-x-0 -inset-y-1.5 cursor-pointer rounded-sm hover:bg-accent-fg/10 aria-pressed:ring-1 aria-pressed:ring-accent-fg print:hidden"
                  onClick={e => pick.select({
                    key: String(idx), label: reportTitle(e.currentTarget, item.label),
                    detail: item.label + ' · ' + formatMetricValue(item.value, item.unit),
                  }, e.shiftKey)}
                  onContextMenu={e => {
                    if (!e.altKey || !pick.items.length) return;
                    e.preventDefault();
                    pick.clear();
                  }} />
              )}
            </div>
          </li>
        );
      })}
    </ol>
  );
}

function eventDotClass(kind: string): string {
  switch (kind) {
    case 'first_alert':
    case 'alert':
    case 'alert_fired':
    case 'alert_fired_created':
      return 'bg-bad ring-bad/25';
    case 'onset':
    case 'root_cause':
    case 'restart':
      return 'bg-warn ring-warn/25';
    case 'recovery':
    case 'resolved':
    case 'alert_recovered':
      return 'bg-ok ring-ok/25';
    case 'investigation_started':
    case 'investigation_finished':
      return 'bg-accent-fg ring-accent-fg/25';
    default:
      return 'bg-info ring-info/25';
  }
}

export function isQueryBoundary(event: { kind: string }) {
  return event.kind === 'window_start' || event.kind === 'window_end';
}

/** Keep cited events in a single reading order; adjacent events share a minute label. */
export function TimelineBlock({ data }: { data: TimelineBlockData }) {
  const { t } = useTranslation('reports');
  const { resolveTimelineEvent } = usePageLabels();
  const { timezone: pageTz, staticMode, exportMeta, investigation, eventLinks, selectedEvent } = usePageRenderContext();
  const siteTz = useTimezone();
  const timezone = exportMeta?.timezone || pageTz || siteTz || Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  const [showAll, setShowAll] = useState(false);
  const all = data.events ?? [];
  if (all.length === 0) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }
  if (hasPhaseTimeline(all)) {
    return <PhaseTimeline data={data} variant="dashboard" />;
  }

  // Query boundaries are metadata. Keep both clocks when sources differ even by a second.
  const windows = new Map<string, { at: number; label: string; refs: string[] }>();
  const events = !investigation || staticMode ? all : all.filter(event => {
    if (!isQueryBoundary(event)) return true;
    const label = resolveTimelineEvent(event);
    const key = [event.at, event.kind, label].join('|');
    const row = windows.get(key) ?? { at: event.at, label, refs: [] };
    if (event.ref) row.refs.push(event.ref);
    windows.set(key, row);
    return false;
  });

  const distinctDays = new Set<string>();
  const distinctYears = new Set<string>();
  for (const ev of events) {
    const abs = formatAbsDateTime(ev.at, timezone);
    if (abs.length >= 10) {
      distinctDays.add(abs.slice(0, 10));
      distinctYears.add(abs.slice(0, 4));
    }
  }
  const sameDay = distinctDays.size <= 1;
  const sameYear = distinctYears.size <= 1;
  const formatEventTime = (at: number): string => {
    const abs = formatAbsDateTime(at, timezone);
    if (abs.length < 16) return '—';
    return sameDay ? abs.slice(11, 16) : sameYear ? abs.slice(5, 16) : abs;
  };

  const useHorizontal = events.length > 0 && canUseTimelineRail(events);
  const showHoriz = events.length >= 5 ? 'hidden @[560px]:block' : 'hidden @[460px]:block';
  const showVert = events.length >= 5 ? '@[560px]:hidden' : '@[460px]:hidden';
  const verticalCap = TIMELINE_VERTICAL_CAP;
  const canFoldVertical = !staticMode && !useHorizontal && events.length > verticalCap;
  const selectedIndex = selectedEvent ? events.indexOf(selectedEvent) : -1;
  const visibleVertical = canFoldVertical && !showAll ? events.slice(0, Math.max(verticalCap, selectedIndex + 1)) : events;
  const eventFallback = staticMode ? t('table.values.unknown') : undefined;
  const eventTime = (event: TimelineEvent, sameMinute = false) => {
    const link = eventLinks?.get(event);
    const fullTime = formatClock(event.at, timezone, true);
    const time = (
      <time dateTime={new Date(event.at).toISOString()} title={fullTime} aria-label={fullTime}
        className={cx(sameMinute && !link && 'sr-only', 'whitespace-nowrap tabular-nums')}>
        {formatEventTime(event.at)}
      </time>
    );
    return link ? (
      <button
        type="button"
        data-event-id={link.id}
        data-event-at={event.at}
        aria-label={`${t('blocks.goToChart')} · ${fullTime} · ${resolveTimelineEvent(event)}`}
        aria-pressed={event === selectedEvent}
        onClick={link.showChart}
        className="inline-flex min-h-6 items-center gap-1 rounded text-accent-fg hover:underline focus-visible:outline-accent-fg aria-pressed:bg-selected"
      >
        {time}<LineChart size={12} aria-hidden />
      </button>
    ) : time;
  };

  return (
    <div className="@container flex flex-col gap-2">
      {useHorizontal && (
        <div className={showHoriz}>
          <div className="relative flex w-full items-start justify-between gap-2 pt-1">
            <div aria-hidden className="absolute left-4 right-4 top-[13px] h-px bg-line-strong" />
            {events.map((event, idx) => {
              const fullClock = formatClock(event.at, timezone, true);
              const label = resolveTimelineEvent(event, eventFallback);
              const dot = (
                <span
                  tabIndex={staticMode || eventLinks?.has(event) ? undefined : 0}
                  className={cx('mt-1.5 size-2.5 rounded-full ring-4', eventDotClass(event.kind))}
                />
              );
              return (
                <div key={`${event.at}-${idx}`} className="relative z-[1] flex min-w-0 flex-1 flex-col items-center text-center">
                  {staticMode ? dot : (
                    <Tooltip content={fullClock}>
                      {dot}
                    </Tooltip>
                  )}
                  <span className="mt-1.5 text-[11px] leading-6 text-fg">{eventTime(event)}</span>
                  {staticMode ? (
                    <span className="mt-0.5 line-clamp-2 max-w-[160px] break-words text-[11px] leading-4 text-muted">
                      {label}
                    </span>
                  ) : (
                    <Tooltip content={label}>
                      <span className="mt-0.5 line-clamp-2 max-w-[160px] break-words text-[11px] leading-4 text-muted">
                        {label}
                      </span>
                    </Tooltip>
                  )}
                </div>
              );
            })}
          </div>
        </div>
      )}

      <ol className={cx('m-0 list-none p-0', useHorizontal && showVert)}>
        {visibleVertical.map((event, idx) => {
          const fullTime = formatClock(event.at, timezone, true);
          const sameMinute = idx > 0 && Math.floor(event.at / 60000) === Math.floor(visibleVertical[idx - 1].at / 60000);
          const label = resolveTimelineEvent(event, eventFallback);
          return (
            <li
              key={`${event.at}-${idx}`}
              title={fullTime}
              className={cx(
                'flex items-start gap-2.5 text-[13px] leading-6',
                idx > 0 && !sameMinute && 'mt-1.5 border-t border-line pt-1.5',
              )}
            >
              <span className={cx('shrink-0 text-[12px] font-medium tabular-nums text-muted', sameDay ? 'w-14' : sameYear ? 'w-24' : 'w-32')}>
                {eventTime(event, sameMinute)}
              </span>
              <span aria-hidden className={cx('mt-2 size-2 shrink-0 rounded-full', eventDotClass(event.kind))} />
              <span className={cx('min-w-0 flex-1 [overflow-wrap:anywhere] text-fg @[400px]:flex @[400px]:items-start @[400px]:gap-3', !investigation && '@[400px]:max-w-[76ch]')}>
                <span className="min-w-0 flex-1">{label}</span>
                {event.ref && (
                  <RefChips refs={[event.ref]} compact={investigation} className="text-muted! hover:text-accent-fg! focus-visible:text-accent-fg! @[400px]:shrink-0 @[400px]:justify-end" />
                )}
              </span>
            </li>
          );
        })}
      </ol>

      {canFoldVertical && (showAll || visibleVertical.length < events.length) && (
        <button
          type="button"
          aria-expanded={showAll}
          onClick={() => setShowAll(prev => !prev)}
          className="inline-flex w-fit items-center gap-1 text-xs font-medium text-accent-fg hover:underline"
        >
          <ChevronRight size={12} aria-hidden className={cx('motion-base transition-transform', showAll && 'rotate-90')} />
          {showAll ? t('timeline.showLess') : t('timeline.showMore', { count: events.length - visibleVertical.length })}
        </button>
      )}

      {windows.size > 0 && (
        <BlockFold title={t('timeline.queryBounds')} borderless defaultOpen={!events.length}>
          <ul className="m-0 list-none p-0">
            {[...windows].map(([key, row]) => (
              <li key={key} className="flex flex-wrap items-baseline gap-x-2 text-xs leading-6 text-muted">
                <time dateTime={new Date(row.at).toISOString()} className="tabular-nums">{formatClock(row.at, timezone, true)}</time>
                <span>{row.label}</span>
                <RefChips refs={row.refs} />
              </li>
            ))}
          </ul>
        </BlockFold>
      )}
      {(data.omitted ?? 0) > 0 && (
        <p className="m-0 text-[11px] text-dim">{t('timeline.omitted', { count: data.omitted })}</p>
      )}
    </div>
  );
}

function clipTopologyLabel(text: string, maxPx: number): string {
  let px = 0;
  for (let i = 0; i < text.length; i += 1) {
    const w = text.charCodeAt(i) > 0x2e7f ? 10 : 6;
    if (px + w > maxPx - 6) return `${text.slice(0, Math.max(1, i))}…`;
    px += w;
  }
  return text;
}

/** Pure SVG 1–2 hop mini topology graph reusing the console's tier tokens. */
/** Below this share of its natural width a left-to-right path is redrawn top to bottom. */
const TOPOLOGY_MIN_SCALE = 0.85;
const TOPOLOGY_SLOT_W = 148;
const TOPOLOGY_VERTICAL_GAP = 52;
const TOPOLOGY_VERTICAL_PAD = 12;

export function TopologyBlock({ data }: { data: TopologyBlockData }) {
  const { t } = useTranslation('reports');
  const { t: tTopology } = useTranslation('topology', { useSuspense: false });
  const { staticMode, reading } = usePageRenderContext();
  const nodes = data.nodes ?? [];
  const edges = data.edges ?? [];
  const { hops, byHop, width: wideW, height: wideH, rowHeight: rowH, maxScale } = topologyShape(data);

  // In a narrow rail a path of three or more hops would shrink its names past reading; there it runs
  // top to bottom instead. Exports keep the left-to-right drawing they were laid out for.
  const frame = useRef<HTMLDivElement | null>(null);
  const [vertical, setVertical] = useState(false);
  useLayoutEffect(() => {
    const el = frame.current;
    if (!el || staticMode || hops.length < 3) {
      setVertical(false);
      return;
    }
    const measure = () => setVertical(el.clientWidth - 16 < wideW * TOPOLOGY_MIN_SCALE);
    measure();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [staticMode, hops.length, wideW]);

  if (nodes.length === 0) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }

  const cardH = 28;
  const pos = new Map<string, { x: number; y: number; w: number; h: number; node: TopologyNodeCard }>();
  let svgW = wideW;
  let svgH = wideH;
  if (vertical) {
    const slotW = TOPOLOGY_SLOT_W;
    const cardW = slotW - 24;
    const widest = Math.max(2, ...hops.map(hop => byHop.get(hop)!.length));
    svgW = widest * slotW;
    svgH = TOPOLOGY_VERTICAL_PAD * 2 + (hops.length - 1) * TOPOLOGY_VERTICAL_GAP + cardH;
    hops.forEach((hop, rowIdx) => {
      const list = byHop.get(hop)!;
      const startX = (svgW - list.length * slotW) / 2;
      list.forEach((node, colIdx) => {
        pos.set(String(node.id), {
          x: startX + colIdx * slotW + (slotW - cardW) / 2,
          y: TOPOLOGY_VERTICAL_PAD + rowIdx * TOPOLOGY_VERTICAL_GAP,
          w: cardW,
          h: cardH,
          node,
        });
      });
    });
  } else {
    const colW = svgW / Math.max(1, hops.length);
    const cardW = Math.min(124, Math.max(88, colW - 22));
    hops.forEach((hop, colIdx) => {
      const list = byHop.get(hop)!;
      const totalH = list.length * rowH;
      const startY = (svgH - totalH) / 2 + (rowH - cardH) / 2;
      list.forEach((node, rowIdx) => {
        const id = String(node.id);
        const x = colIdx * colW + (colW - cardW) / 2;
        const y = startY + rowIdx * rowH;
        pos.set(id, { x, y, w: cardW, h: cardH, node });
      });
    });
  }

  return (
    <div className="flex h-full flex-col gap-2">
      <div ref={frame} className="flex flex-1 items-center justify-center rounded-lg border border-panel-2 bg-bg/50 p-2">
        {/* Drawn near its natural size: a two-node path stays a short band instead of being blown up to the card width. */}
        <svg
          viewBox={`0 0 ${svgW} ${svgH}`}
          role="img"
          aria-label={t('topology.aria')}
          className="block h-auto w-full select-none"
          style={{ maxWidth: svgW * maxScale }}
        >
          {edges.map((edge, idx) => {
            const from = pos.get(edge.from);
            const to = pos.get(edge.to);
            if (!from || !to) return null;
            // Leave from the side that faces the target, whichever way the columns (or rows) fell.
            let d: string;
            if (vertical) {
              const down = from.y <= to.y;
              const x1 = from.x + from.w / 2;
              const y1 = down ? from.y + from.h : from.y;
              const x2 = to.x + to.w / 2;
              const y2 = down ? to.y : to.y + to.h;
              d = `M${x1} ${y1} C${x1} ${(y1 + y2) / 2}, ${x2} ${(y1 + y2) / 2}, ${x2} ${y2}`;
            } else {
              const forward = from.x <= to.x;
              const x1 = forward ? from.x + from.w : from.x;
              const y1 = from.y + from.h / 2;
              const x2 = forward ? to.x : to.x + to.w;
              const y2 = to.y + to.h / 2;
              d = `M${x1} ${y1} C${(x1 + x2) / 2} ${y1}, ${(x1 + x2) / 2} ${y2}, ${x2} ${y2}`;
            }
            const stroke =
              edge.state === 'bad'
                ? 'var(--color-bad)'
                : edge.state === 'warn'
                  ? 'var(--color-warn)'
                  : 'var(--color-topo-flow)';
            return (
              <path
                key={`${edge.from}-${edge.to}-${idx}`}
                d={d}
                fill="none"
                stroke={stroke}
                strokeWidth={edge.state === 'bad' ? 1.8 : 1.25}
                strokeOpacity={0.75}
              />
            );
          })}
          {[...pos.entries()].map(([id, box]) => {
            const { node } = box;
            const kindLabel = node.kind
              ? tTopology(`kind.${node.kind}`, { defaultValue: staticMode ? t('table.values.unknown') : node.kind })
              : node.kind;
            const tierStyle = tierTokens(layerTierTone(node.kind ?? 'service'));
            const bad = node.status === 'bad' || node.status === 'down';
            const warn = node.status === 'warn' || node.status === 'degraded';
            const fill = bad
              ? 'var(--color-bad-soft)'
              : warn
                ? 'var(--color-warn-soft)'
                : 'var(--color-topo-card)';
            const stroke = bad
              ? 'var(--color-bad)'
              : node.highlight
                ? 'var(--color-accent-fg)'
                : warn
                  ? 'var(--color-warn)'
                  : 'var(--color-topo-card-line)';
            const dotColor = bad ? 'var(--color-bad)' : warn ? 'var(--color-warn)' : 'var(--color-ok)';
            const isCenter = id === String(data.center) || (Boolean(data.center) && node.name === data.center);
            return (
              <g key={id}>
                <title>{`${node.name}${kindLabel ? ` (${kindLabel})` : ''}`}</title>
                <rect
                  x={box.x}
                  y={box.y}
                  width={box.w}
                  height={box.h}
                  rx={6}
                  fill={fill}
                  stroke={stroke}
                  strokeWidth={isCenter || node.highlight ? 1.8 : 1.1}
                />
                <rect
                  x={box.x + 6}
                  y={box.y + (box.h - 10) / 2}
                  width={10}
                  height={10}
                  rx={3}
                  fill={tierStyle.soft}
                  stroke={tierStyle.fg}
                  strokeWidth={1.25}
                />
                <text
                  x={box.x + 21}
                  y={box.y + box.h / 2 + 3.5}
                  fill="var(--color-fg)"
                  fontSize="10.5"
                  fontWeight={isCenter ? 600 : 400}
                >
                  {clipTopologyLabel(node.name, box.w - 34)}
                </text>
                <circle cx={box.x + box.w - 9} cy={box.y + box.h / 2} r={3} fill={dotColor} />
              </g>
            );
          })}
        </svg>
      </div>
      {!staticMode && !reading && data.path && (
        <div className="flex justify-end print:hidden" data-export-hide="">
          <Link to={data.path} className="inline-flex items-center gap-1 text-xs font-medium text-accent-fg hover:underline">
            <span>{t('topology.openFull')}</span>
            <ExternalLink size={12} aria-hidden />
          </Link>
        </div>
      )}
    </div>
  );
}

/** Shared pure React/CSS span or time-range waterfall powered by TraceWaterfall. */
export function WaterfallBlock({
  data,
  truncated,
}: {
  data: WaterfallBlockData;
  truncated?: boolean;
}) {
  const { t } = useTranslation('reports');
  const { staticMode, reading } = usePageRenderContext();
  const rows = data.rows ?? [];
  const isRanges = data.pick === 'ranges';

  const spans = useMemo(() => {
    return rows.map((row, idx) => ({
      key: `${idx}-${row.span_id ?? row.id ?? idx}`,
      span_id: row.span_id ?? String(row.id ?? idx),
      parent_id: row.parent_id,
      service: row.service || '',
      name: isRanges
        ? row.label || row.service || String(row.id ?? '')
        : row.operation || row.label || '',
      start: isRanges ? (row.start ?? 0) : Math.max(0, row.offset_ms ?? 0),
      duration_ms: row.duration_ms,
      status: row.status ?? 'ok',
      status_message: row.status_message,
      attributes: row.attributes,
      highlight: row.highlight,
    }));
  }, [isRanges, rows]);

  if (rows.length === 0) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }

  const baseStart = isRanges ? Math.min(...rows.map(r => r.start ?? 0)) : 0;
  const totalDuration = isRanges
    ? Math.max(1, Math.max(...rows.map(r => r.end ?? baseStart)) - baseStart)
    : Math.max(1, data.duration_ms ?? Math.max(...rows.map(r => (r.offset_ms ?? 0) + r.duration_ms)));

  return (
    <div className="flex flex-col gap-2">
      {!reading && (data.trace_id || (!staticMode && data.path)) && (
        <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-muted">
          <span className="inline-flex items-baseline gap-2">
            {data.trace_id && <span className="font-mono">{data.trace_id.slice(0, 16)}</span>}
            {data.duration_ms !== undefined && <span className="font-semibold tabular-nums lining-nums text-fg">{formatSpan(data.duration_ms)}</span>}
          </span>
          {!staticMode && data.path && (
            <Link to={data.path} data-export-hide="" className="inline-flex items-center gap-1 font-medium text-accent-fg hover:underline print:hidden">
              <span>{t('waterfall.openTrace')}</span>
              <ExternalLink size={12} aria-hidden />
            </Link>
          )}
        </div>
      )}

      <div className="overflow-x-auto print:overflow-visible">
        <div className={cx(!staticMode && 'min-w-[460px] print:min-w-0')}>
          <TraceWaterfall
            spans={spans}
            startTime={baseStart}
            totalDurationMs={totalDuration}
            flat={isRanges}
            compact
            maxAttributes={8}
            operationHeader={t('waterfall.operation')}
            formatSpanDuration={(ms) => formatMetricValue(ms, 'ms')}
            emptyDetailsLabel={t('waterfall.durationLabel', { value: '' }).trim()}
          />
        </div>
      </div>

      {(truncated || (typeof data.total === 'number' && data.total > rows.length)) && (
        <p className="m-0 text-[11px] text-dim">
          {t('blocks.showingRows', { shown: rows.length, total: data.total ?? rows.length })}
        </p>
      )}
    </div>
  );
}

const levelTone: Record<string, Tone> = {
  error: 'bad',
  fatal: 'bad',
  warn: 'warn',
  warning: 'warn',
  info: 'info',
  debug: 'neutral',
};

function HighlightedText({ text, highlight }: { text: string; highlight?: string }) {
  if (!highlight) return <>{text}</>;
  const idx = text.indexOf(highlight);
  if (idx < 0) return <>{text}</>;
  return (
    <>
      {text.slice(0, idx)}
      <mark className="rounded bg-mark px-0.5 text-fg">{highlight}</mark>
      {text.slice(idx + highlight.length)}
    </>
  );
}

/** Masked raw log lines in a code surface with level badges, site-timezone clock, and safe substring highlight. */
export function LogExcerptBlock({
  data,
  truncated,
}: {
  data: LogExcerptBlockData;
  truncated?: boolean;
}) {
  const { t } = useTranslation('reports');
  const { timezone: pageTz, staticMode, exportMeta } = usePageRenderContext();
  const siteTz = useTimezone();
  const timezone = exportMeta?.timezone || pageTz || siteTz || Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  const lines = data.lines ?? [];
  if (lines.length === 0) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }

  return (
    <div className="flex flex-col gap-1.5">
      <div className="overflow-x-auto rounded-lg bg-code-bg p-2.5 font-mono text-[12px] leading-5 text-code-fg">
        {lines.map((entry, idx) => {
          const level = (entry.level ?? '').toLowerCase();
          return (
            <div
              key={`${entry.index}-${idx}`}
              className="flex items-start gap-2 rounded px-1.5 py-0.5 hover:bg-panel-2/40"
            >
              {entry.at !== undefined && (
                <span className="shrink-0 tabular-nums text-dim">
                  {staticMode ? formatAbsDateTime(entry.at, timezone) : formatClock(entry.at, timezone)}
                </span>
              )}
              {entry.level && (
                <Badge tone={levelTone[level] ?? 'neutral'}>
                  {t(`table.values.${level}`, { defaultValue: staticMode ? t('table.values.unknown') : entry.level })}
                </Badge>
              )}
              {(entry.service || entry.host) && (
                <span className="shrink-0 text-muted">{entry.service || entry.host}</span>
              )}
              <span className="min-w-0 flex-1 whitespace-pre-wrap break-all">
                <HighlightedText text={entry.line ?? ''} highlight={entry.highlight} />
              </span>
            </div>
          );
        })}
      </div>
      {(truncated || (typeof data.total === 'number' && data.total > lines.length)) && (
        <p className="m-0 text-[11px] text-dim">
          {t('blocks.showingRows', { shown: lines.length, total: data.total ?? lines.length })}
        </p>
      )}
    </div>
  );
}

function buildLinePaths(
  series: ChartSeries[],
  minT: number,
  maxT: number,
  minV: number,
  maxV: number,
  w: number,
  h: number,
  padX: number,
  padY: number,
): { d: string; areaD: string }[] {
  const spanT = Math.max(1, maxT - minT);
  const spanV = Math.max(1e-9, maxV - minV);
  const innerW = w - padX * 2;
  const innerH = h - padY * 2;
  const xOf = (t: number) => padX + ((t - minT) / spanT) * innerW;
  const yOf = (v: number) => padY + (1 - (v - minV) / spanV) * innerH;

  return series.map(s => {
    const segments: string[] = [];
    const areaSegments: string[] = [];
    let current: [number, number][] = [];
    const flush = () => {
      if (current.length === 0) return;
      const lineCmds = current
        .map(([x, y], i) => `${i === 0 ? 'M' : 'L'}${x.toFixed(1)} ${y.toFixed(1)}`)
        .join(' ');
      segments.push(lineCmds);
      if (current.length > 1) {
        const first = current[0];
        const last = current[current.length - 1];
        const base = padY + innerH;
        areaSegments.push(`${lineCmds} L${last[0].toFixed(1)} ${base.toFixed(1)} L${first[0].toFixed(1)} ${base.toFixed(1)} Z`);
      }
      current = [];
    };
    for (const [t, val] of s.points) {
      if (val === null || Number.isNaN(val)) {
        flush();
      } else {
        current.push([xOf(t), yOf(val)]);
      }
    }
    flush();
    return { d: segments.join(' '), areaD: areaSegments.join(' ') };
  });
}

function LineOrAreaChart({
  data,
  filled,
  compact,
}: {
  data: ChartBlockData;
  filled: boolean;
  compact?: boolean;
}) {
  const { t } = useTranslation('reports');
  const { timezone: pageTz, staticMode, exportMeta } = usePageRenderContext();
  const { resolveSliceLabel } = usePageLabels();
  const siteTz = useTimezone();
  const timezone = pageTz || siteTz || Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  const gradId = useId();
  const pick = useChartPick('report:spark:' + gradId);
  const plot = useRef<HTMLDivElement>(null);
  const band = useRef<HTMLDivElement>(null);
  const series = data.series ?? [];
  const allPoints = series.flatMap(s => s.points);
  const validVals = allPoints.map(([, v]) => v).filter((v): v is number => v !== null && !Number.isNaN(v));
  const times = allPoints.map(([ts]) => ts);

  if (series.length === 0 || validVals.length === 0 || times.length === 0) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }

  const thresholdVal =
    data.threshold && data.threshold.state === 'ok' && typeof data.threshold.value === 'number'
      ? data.threshold.value
      : null;

  const minT = Math.min(...times);
  const maxT = Math.max(...times);
  const rawMinV = Math.min(...validVals, ...(thresholdVal !== null ? [thresholdVal] : []));
  const rawMaxV = Math.max(...validVals, ...(thresholdVal !== null ? [thresholdVal] : []));
  const minV = rawMinV > 0 && rawMinV < rawMaxV * 0.25 ? 0 : rawMinV;
  const maxV = rawMaxV === minV ? minV + 1 : rawMaxV;

  const w = 640;
  const h = compact ? 116 : 148;
  const padX = 8;
  const padY = 12;
  const paths = buildLinePaths(series, minT, maxT, minV, maxV, w, h, padX, padY);
  const unit = data.unit || series[0]?.unit;

  const hlStart = data.highlight?.start;
  const hlEnd = data.highlight?.end;
  const spanT = Math.max(1, maxT - minT);
  const xOf = (ts: number) => padX + ((ts - minT) / spanT) * (w - padX * 2);
  const wrapPlot = (svg: ReactElement) => {
    if (staticMode || !pick.enabled) return svg;
    const selection = reportSelection(data, pick, {
      title: () => reportTitle(plot.current, t('chart.kinds.line'), exportMeta?.object), timezone, resolveSliceLabel,
    }).timeSelection;
    if (!selection) return svg;
    return (
      <div ref={plot} className="relative">
        {svg}
        <div data-export-hide="" aria-hidden className="absolute inset-0 cursor-crosshair touch-pan-y select-none print:hidden"
          onContextMenu={e => {
            if (!e.altKey || !pick.items.length) return;
            e.preventDefault();
            pick.clear();
          }}
          ref={host => host && bindRangeGesture(host, down => {
            const rect = host.getBoundingClientRect();
            const x = (e: PointerEvent) => Math.max(padX, Math.min(w - padX, (e.clientX - rect.left) / rect.width * w));
            const time = (pos: number) => minT + (pos - padX) / (w - 2 * padX) * spanT;
            const start = x(down);
            return {
              move(event) {
                if (band.current) {
                  band.current.hidden = false;
                  band.current.style.left = Math.min(start, x(event)) / w * 100 + '%';
                  band.current.style.width = Math.abs(start - x(event)) / w * 100 + '%';
                }
                return true;
              },
              finish(event) {
                if (band.current) band.current.hidden = true;
                if (event) selection.onSelect(time(start), time(Math.abs(event.clientX - down.clientX) < 3 ? start : x(event)), down.shiftKey);
              },
            };
          }) || undefined}>
          <div hidden ref={band} className="absolute inset-y-0 border-x border-accent-fg bg-accent-fg/15" />
          {selection.ranges?.map(([a, b]) => (
            <div key={a + '-' + b} className="absolute inset-y-0 min-w-0.5 border-x border-accent-fg/70 bg-accent-fg/15"
              style={{ left: xOf(a) / w * 100 + '%', width: (xOf(b) - xOf(a)) / w * 100 + '%' }} />
          ))}
        </div>
      </div>
    );
  };
  const yOf = (val: number) => padY + (1 - (val - minV) / Math.max(1e-9, maxV - minV)) * (h - padY * 2);
  const sameDay = dayKey(minT, timezone) === dayKey(maxT, timezone);
  const timeFmt: Intl.DateTimeFormatOptions = sameDay
    ? { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }
    : { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' };

  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          {series.map((s, idx) => {
            const nums = s.points.map(([, v]) => v).filter((v): v is number => v !== null);
            const last = nums.length > 0 ? nums[nums.length - 1] : null;
            const sUnit = s.unit || unit;
            const label = cleanSeriesLabel(s.label, s.labels, sUnit, idx);
            return (
              <span key={`${label}-${idx}`} className="inline-flex items-center gap-1.5">
                <span aria-hidden className="size-2 rounded-full" style={{ background: seriesStrokes[idx % seriesStrokes.length] }} />
                <span className="max-w-[160px] truncate text-muted">{label}</span>
                {last !== null && (
                  <span className="font-mono font-semibold tabular-nums text-fg">
                    {formatMetricValue(last, sUnit)}
                  </span>
                )}
              </span>
            );
          })}
        </div>
        {thresholdVal !== null && (
          <span className="text-[11px] tabular-nums lining-nums text-bad">
            {t('chart.threshold', { value: formatMetricValue(thresholdVal, data.threshold?.unit || unit) })}
          </span>
        )}
      </div>

      {wrapPlot(<svg
        viewBox={`0 0 ${w} ${h}`}
        preserveAspectRatio="none"
        style={{ height: h }}
        className="block w-full overflow-visible"
        role="img"
        aria-label={t('chart.seriesAria')}
      >
        <defs>
          <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor={seriesStrokes[0]} stopOpacity="0.22" />
            <stop offset="100%" stopColor={seriesStrokes[0]} stopOpacity="0.01" />
          </linearGradient>
        </defs>
        {[0, 0.5, 1].map(ratio => {
          const y = padY + ratio * (h - padY * 2);
          return (
            <line
              key={ratio}
              className="report-chart-grid"
              x1={padX}
              y1={y}
              x2={w - padX}
              y2={y}
              stroke="var(--color-panel-2)"
              strokeWidth="1"
              vectorEffect="non-scaling-stroke"
            />
          );
        })}
        {hlStart !== undefined && hlEnd !== undefined && (
          <rect
            x={Math.max(padX, xOf(hlStart))}
            y={padY}
            width={Math.max(2, Math.min(w - padX, xOf(hlEnd)) - Math.max(padX, xOf(hlStart)))}
            height={h - padY * 2}
            fill="var(--color-warn-soft)"
            fillOpacity="0.55"
          />
        )}
        {hlStart !== undefined && hlEnd === undefined && (
          <line
            x1={xOf(hlStart)}
            y1={padY}
            x2={xOf(hlStart)}
            y2={h - padY}
            stroke="var(--color-warn)"
            strokeDasharray="3 3"
            strokeWidth="1.2"
            vectorEffect="non-scaling-stroke"
          />
        )}
        {thresholdVal !== null && (
          <line
            x1={padX}
            y1={yOf(thresholdVal)}
            x2={w - padX}
            y2={yOf(thresholdVal)}
            stroke="var(--color-bad)"
            strokeDasharray="4 3"
            strokeWidth="1.2"
            vectorEffect="non-scaling-stroke"
          />
        )}
        {(filled || series.length === 1) && paths[0]?.areaD && (
          <path d={paths[0].areaD} fill={`url(#${gradId})`} />
        )}
        {paths.map((p, idx) => (
          <path
            key={idx}
            d={p.d}
            fill="none"
            stroke={seriesStrokes[idx % seriesStrokes.length]}
            strokeWidth="1.8"
            strokeLinejoin="round"
            strokeLinecap="round"
            vectorEffect="non-scaling-stroke"
          />
        ))}
      </svg>)}

      <div className="flex items-center justify-between text-[11px] tabular-nums lining-nums text-dim">
        <span>{formatDateTime(minT, timezone, timeFmt)}</span>
        <span>
          {formatMetricValue(minV, unit)} – {formatMetricValue(maxV, unit)}
        </span>
        <span>{formatDateTime(maxT, timezone, timeFmt)}</span>
      </div>
    </div>
  );
}

/** Pure SVG sparkline block (<=3 series, threshold line, highlight window). */
export function SparklineBlock({ data, compact }: { data: ChartBlockData; compact?: boolean }) {
  return <LineOrAreaChart data={data} filled={(data.series?.length ?? 0) <= 1} compact={compact} />;
}

function StaticSeriesLegend({
  visuals,
  axisUnits,
}: {
  visuals: LineSeriesVisual[];
  axisUnits?: [string, string];
}) {
  const { t } = useTranslation('reports');
  if (visuals.length === 0) return null;

  return (
    <div className="report-static-legend overflow-x-auto border-t border-line pt-2">
      <table className="w-full border-collapse text-[12px]">
        <thead>
          <tr className="text-left text-[11px] font-medium text-dim">
            <th className="py-0.5 pr-3 font-medium">{t('chart.legend.series')}</th>
            <th className="py-0.5 px-2 text-right font-medium">{t('chart.legend.last')}</th>
            <th className="py-0.5 px-2 text-right font-medium">{t('chart.legend.peak')}</th>
            <th className="py-0.5 pl-2 text-right font-medium">{t('chart.legend.avg')}</th>
          </tr>
        </thead>
        <tbody>
          {visuals.map(vis => {
            const unitTag = axisUnits ? formatUnitLabel(vis.unit) : '';
            return (
              <tr key={vis.name} className="border-t border-line/60">
                <td className="py-1 pr-3">
                  <span className="inline-flex items-center gap-2">
                    <span
                      aria-hidden
                      className="inline-block h-0.5 w-3.5 shrink-0 rounded-full"
                      style={{
                        backgroundColor: vis.dash === 'solid' ? vis.color : 'transparent',
                        borderTop: vis.dash !== 'solid' ? `2px ${vis.dash} ${vis.color}` : undefined,
                      }}
                    />
                    <span className="font-medium text-muted">{vis.name}</span>
                    {unitTag && (
                      <span className="text-[11px] text-dim">{`(${unitTag})`}</span>
                    )}
                  </span>
                </td>
                <td className="py-1 px-2 text-right font-semibold tabular-nums lining-nums text-fg">
                  {vis.lastValue === null ? '—' : formatMetricValue(vis.lastValue, vis.unit)}
                </td>
                <td className="py-1 px-2 text-right tabular-nums lining-nums text-muted">
                  {vis.maxValue === null ? '—' : formatMetricValue(vis.maxValue, vis.unit)}
                </td>
                <td className="py-1 pl-2 text-right tabular-nums lining-nums text-muted">
                  {vis.avgValue === null ? '—' : formatMetricValue(vis.avgValue, vis.unit)}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

function StaticChartView({
  data,
  blockKey,
  compact,
}: {
  data: ChartBlockData;
  blockKey?: string;
  compact?: boolean;
}) {
  const { i18n } = useTranslation('reports');
  const { resolveSliceLabel } = usePageLabels();
  const { prerenderedCharts, exportTheme = 'light', timezone: pageTz } = usePageRenderContext();
  const siteTz = useTimezone();
  const timezone = pageTz || siteTz;
  const language = i18n.resolvedLanguage || i18n.language;

  const pre = blockKey ? prerenderedCharts?.get(blockKey) : undefined;
  const [asyncChart, setAsyncChart] = useState<PrerenderedChart | null>(null);

  useEffect(() => {
    if (pre) return;
    let cancelled = false;
    void import('./chart/ssrChart')
      .then(({ renderSingleChartSvg }) =>
        renderSingleChartSvg(data, {
          theme: exportTheme,
          width: 720,
          compact,
          timezone,
          language,
          resolveSliceLabel,
        }),
      )
      .then(rendered => {
        if (!cancelled) setAsyncChart(rendered);
      })
      .catch(() => {
        // Fallback to PreviewChartSvg below if SSR fails.
      });
    return () => {
      cancelled = true;
    };
  }, [pre, data, exportTheme, compact, timezone, language, resolveSliceLabel]);

  const rendered = pre ?? asyncChart;
  if (!rendered) {
    return <PreviewChartSvg data={data} compact={compact} staticMode />;
  }

  const isTimeSeries = rendered.kind === 'line' || rendered.kind === 'area';
  return (
    <div className="flex flex-col gap-2">
      <div
        className="report-ssr-chart w-full"
        // Safe: SVG is produced locally by ECharts SVGRenderer from validated snapshot data.
        dangerouslySetInnerHTML={{ __html: rendered.svg }}
      />
      {isTimeSeries && rendered.visuals.length > 0 && (
        <StaticSeriesLegend visuals={rendered.visuals} axisUnits={data.axis_units} />
      )}
    </div>
  );
}

/** Lazy-loaded full ECharts chart block (or synchronous SVG in thumbnail preview / static mode). */
export function ChartBlock({
  data,
  blockKey,
  compact,
  viewMode,
  onViewModeChange,
  hideToolbar,
  preview,
  staticMode,
}: {
  data: ChartBlockData;
  blockKey?: string;
  compact?: boolean;
  viewMode?: 'chart' | 'table';
  onViewModeChange?: (mode: 'chart' | 'table') => void;
  hideToolbar?: boolean;
  preview?: boolean;
  staticMode?: boolean;
}) {
  if (preview) {
    return <PreviewChartSvg data={data} compact={compact} />;
  }
  if (staticMode) {
    return <StaticChartView data={data} blockKey={blockKey} compact={compact} />;
  }
  return (
    <Suspense
      fallback={
        <div
          aria-hidden="true"
          className="ui-skeleton w-full rounded-md"
          style={{ height: compact ? 184 : 238 }}
        />
      }
    >
      <LazyChartBlock
        pickable
        data={data}
        blockKey={blockKey}
        compact={compact}
        viewMode={viewMode}
        onViewModeChange={onViewModeChange}
        hideToolbar={hideToolbar}
      />
    </Suspense>
  );
}

export function CopyQueryInline({ query, label }: { query: string; label: string }) {
  return (
    <span className="inline-flex items-center gap-1 text-xs text-dim">
      <Search size={12} aria-hidden />
      <CopyButton text={query} label={label} showText={false} />
    </span>
  );
}
