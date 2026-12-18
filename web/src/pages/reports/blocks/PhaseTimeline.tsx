import { useTranslation } from 'react-i18next';
import { formatClock, formatDateTime } from '../../../lib/format';
import { useTimezone } from '../../../lib/session';
import { Badge, Table, TBody, Td, Th, THead, Tooltip, Tr, type Tone } from '../../../ui';
import { cx } from '../../../ui/cx';
import { REPORT_PALETTE } from '../layoutTokens';
import { usePageLabels } from '../labels';
import { formatAbsDateTime } from '../format';
import type { TimelineBlockData } from '../types';
import {
  buildPhaseTimeline,
  formatPhaseDuration,
  isPostmortemPhase,
  resolveEventSourceKey,
  resolvePhaseEventLabel,
  type PostmortemPhase,
} from './phaseModel';
import { RefChips, usePageRenderContext } from './RichText';

const PHASE_BAR_COLOR: Record<PostmortemPhase, string> = {
  onset: 'bg-warn',
  detect: 'bg-bad',
  diagnose: 'bg-accent-fg',
  mitigate: 'bg-info',
  recover: 'bg-ok',
  review: 'bg-fg/70',
};

const PHASE_STATIC_COLOR: Record<PostmortemPhase, string> = {
  onset: REPORT_PALETTE.warn,
  detect: REPORT_PALETTE.danger,
  diagnose: REPORT_PALETTE.accent,
  mitigate: REPORT_PALETTE.info,
  recover: REPORT_PALETTE.ok,
  review: REPORT_PALETTE.muted,
};

const PHASE_BADGE_TONE: Record<PostmortemPhase, Tone> = {
  onset: 'warn',
  detect: 'bad',
  diagnose: 'accent',
  mitigate: 'info',
  recover: 'ok',
  review: 'neutral',
};

/**
 * Postmortem phase bar + key nodes table: segments events into onset -> detect -> diagnose ->
 * mitigate -> recover -> review, marks empty phases as missing, and lists up to 12 key nodes.
 */
export function PhaseTimeline({
  data,
  variant = 'dashboard',
  maxRows = 12,
}: {
  data: TimelineBlockData;
  variant?: 'dashboard' | 'document' | 'deck';
  maxRows?: number;
}) {
  const { t, i18n } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const { timezone: pageTz, staticMode, exportMeta } = usePageRenderContext();
  const siteTz = useTimezone();
  const timezone = exportMeta?.timezone || pageTz || siteTz || Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  const isStatic = Boolean(staticMode) || variant !== 'dashboard';
  const isEn = /^en\b/i.test(i18n.resolvedLanguage || i18n.language || '');

  const events = data.events ?? [];
  if (events.length === 0) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }

  const model = buildPhaseTimeline(events, maxRows);
  const distinctDays = new Set<string>();
  const distinctYears = new Set<string>();
  for (const ev of model.nodes) {
    const abs = formatAbsDateTime(ev.at, timezone);
    if (abs.length >= 10) {
      distinctDays.add(abs.slice(0, 10));
      distinctYears.add(abs.slice(0, 4));
    }
  }
  const sameDay = distinctDays.size <= 1;
  const sameYear = distinctYears.size <= 1;

  return (
    <div className={cx('report-phase-timeline @container flex flex-col gap-3', variant !== 'dashboard' && 'is-static')}>
      <ol
        className={cx(
          'report-phase-bar m-0 grid list-none gap-2 p-0',
          variant === 'dashboard'
            ? 'grid-cols-2 sm:grid-cols-3 @[560px]:grid-cols-6'
            : 'grid-cols-6',
        )}
        aria-label={t('pages.postmortemSlots.timeline')}
      >
        {model.segments.map(seg => {
          const phaseLabel = t(`pages.postmortem.phases.${seg.phase}`);
          let metricText: string;
          let metricTitle: string | undefined;
          if (!seg.present) {
            metricText = t('pages.postmortem.phaseMissing');
          } else if (seg.durationMs !== null) {
            metricText = formatPhaseDuration(seg.durationMs, isEn);
          } else if (seg.firstAt !== null) {
            const iso = new Date(seg.firstAt).toISOString();
            metricText = formatDateTime(iso, timezone, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
            metricTitle = formatClock(iso, timezone, true);
          } else {
            metricText = t('pages.postmortem.phaseMissing');
          }

          return (
            <li
              key={seg.phase}
              data-phase={seg.phase}
              data-missing={seg.present ? 'false' : 'true'}
              className="report-phase-seg flex min-w-0 flex-col gap-1"
            >
              <div
                aria-hidden
                className={cx(
                  'report-phase-track h-1.5 w-full rounded-full',
                  seg.present
                    ? PHASE_BAR_COLOR[seg.phase]
                    : 'border border-dashed border-line-strong bg-transparent',
                )}
                style={
                  isStatic && seg.present
                    ? { backgroundColor: PHASE_STATIC_COLOR[seg.phase] }
                    : undefined
                }
              />
              <div className="flex items-baseline justify-between gap-1">
                <span className={cx('text-[12px] font-semibold leading-4', seg.present ? 'text-fg' : 'text-dim')}>
                  {phaseLabel}
                </span>
              </div>
              <span
                className={cx(
                  'report-phase-dur truncate text-[12px] leading-4 tabular-nums lining-nums',
                  seg.present ? 'text-muted' : 'text-dim',
                )}
                title={metricTitle ?? metricText}
              >
                {metricText}
              </span>
            </li>
          );
        })}
      </ol>

      {model.nodes.length > 0 && (
        <div className="report-phase-table-wrap w-full overflow-x-auto print:overflow-visible">
          <Table className="report-phase-table text-[12px] leading-5">
            <THead className="border-b border-line-strong bg-transparent text-[12px] font-semibold text-muted">
              <Tr>
                <Th className={cx('px-2.5 py-1.5 text-left font-semibold', isStatic ? 'w-[140px]' : sameDay ? 'w-[76px]' : 'w-[120px]')}>
                  {t('pages.postmortem.columns.at')}
                </Th>
                <Th className="px-2.5 py-1.5 text-left font-semibold">
                  {t('pages.postmortem.columns.event')}
                </Th>
                <Th className="w-[108px] px-2.5 py-1.5 text-left font-semibold">
                  {t('pages.postmortem.columns.source')}
                </Th>
              </Tr>
            </THead>
            <TBody className="border-b border-line-strong">
              {model.nodes.map((ev, idx) => {
                const iso = Number.isFinite(ev.at) ? new Date(ev.at).toISOString() : '';
                const absTime = formatAbsDateTime(ev.at, timezone) || '—';
                const rawLabel = ev.label_key
                  ? resolveLabel(ev.label_key, ev.label, ev.label_params)
                  : ev.label;
                const eventText = resolvePhaseEventLabel(ev, rawLabel, key => t(key));
                const sourceText = t(resolveEventSourceKey(ev.source));
                const validPhase = isPostmortemPhase(ev.phase) ? ev.phase : null;
                const compactTime =
                  absTime.length >= 16
                    ? sameDay
                      ? absTime.slice(11, 16)
                      : sameYear
                        ? absTime.slice(5, 16)
                        : absTime
                    : '—';
                const timeContent = isStatic ? absTime : compactTime;

                return (
                  <Tr key={`${ev.at}-${idx}`} className="border-t border-line first:border-t-0">
                    <Td className="px-2.5 py-1.5 whitespace-nowrap tabular-nums lining-nums text-muted">
                      {!isStatic && iso ? (
                        <Tooltip content={formatClock(iso, timezone, true)}>
                          <time dateTime={iso} title={formatClock(iso, timezone, true)}>{timeContent}</time>
                        </Tooltip>
                      ) : (
                        <time dateTime={iso || undefined} title={iso ? formatClock(iso, timezone, true) : undefined}>{timeContent}</time>
                      )}
                    </Td>
                    <Td className="px-2.5 py-1.5 text-fg">
                      <span className="inline-flex flex-wrap items-center gap-1.5">
                        {validPhase && (
                          isStatic ? (
                            <span className="report-phase-pill">
                              {t(`pages.postmortem.phases.${validPhase}`)}
                            </span>
                          ) : (
                            <Badge tone={PHASE_BADGE_TONE[validPhase]}>
                              {t(`pages.postmortem.phases.${validPhase}`)}
                            </Badge>
                          )
                        )}
                        <span className="min-w-0 break-words">{eventText}</span>
                        {!isStatic && ev.ref && <RefChips refs={[ev.ref]} />}
                      </span>
                    </Td>
                    <Td className="px-2.5 py-1.5 whitespace-nowrap text-muted">
                      {sourceText}
                    </Td>
                  </Tr>
                );
              })}
            </TBody>
          </Table>
        </div>
      )}

      {(model.omittedNodes > 0 || (data.omitted ?? 0) > 0) && (
        <p className="m-0 text-[11px] leading-4 text-dim">
          {t('timeline.omitted', { count: model.omittedNodes + (data.omitted ?? 0) })}
        </p>
      )}
    </div>
  );
}
