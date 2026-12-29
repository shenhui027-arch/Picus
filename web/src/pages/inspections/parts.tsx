import type { TFunction } from 'i18next';
import { LoaderCircle, Play } from 'lucide-react';
import { useCallback } from 'react';
import { useTranslation } from 'react-i18next';
import { StatusLabel } from '../../../packages/ui/src/data.js';
import { formatClock, formatDateTime, formatNumber, formatPercent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { IconButton, StatusDot, Tooltip, type Tone } from '../../ui';
import type { CheckStatus, Counts, Reading, Unit } from './api';

/** The schedule presets, in minutes. */
export const intervals = [15, 60, 360, 1440, 10080];

export function useIntervalLabel(): (minutes: number) => string {
  const { t } = useTranslation('inspections', { keyPrefix: 'interval' });
  return minutes => {
    if (intervals.includes(minutes)) return t(`m${minutes}`);
    if (minutes % 1440 === 0) return t('days', { count: minutes / 1440 });
    if (minutes % 60 === 0) return t('hours', { count: minutes / 60 });
    return t('minutes', { count: minutes });
  };
}

/** Worst first: what needs a person, then what could not be read, then what passed. */
export const statusRank: Record<CheckStatus, number> = { fail: 3, warn: 2, nodata: 1, pass: 0 };
const statusOrder: CheckStatus[] = ['fail', 'warn', 'nodata', 'pass'];

const fills: Record<CheckStatus, string> = { fail: 'bg-bad', warn: 'bg-warn', nodata: 'bg-line-strong', pass: 'bg-ok' };
const texts: Record<CheckStatus, string> = { fail: 'text-bad', warn: 'text-warn', nodata: 'text-dim', pass: 'text-ok' };
export const checkStatusTone: Record<CheckStatus, Tone> = { fail: 'bad', warn: 'warn', nodata: 'neutral', pass: 'ok' };

/** pass / warn / fail / nodata at a glance: a segmented bar and the non-zero counts, worst first; the full breakdown on hover. */
export function CountBar({ counts, wide, interactive = true }: { counts: Counts; wide?: boolean; interactive?: boolean }) {
  const { t } = useTranslation('inspections', { keyPrefix: 'counts' });
  const total = statusOrder.reduce((sum, status) => sum + counts[status], 0);
  const label = statusOrder.map(status => t(status, { count: counts[status] })).join(' · ');
  return (
    <Tooltip content={label}>
      <span tabIndex={interactive ? 0 : undefined} role="img" aria-label={label} className={`${wide ? 'flex w-full' : 'inline-flex'} items-center gap-2.5 rounded-sm outline-offset-2`}>
        <span className={`flex h-1.5 gap-px overflow-hidden rounded-full bg-panel-2 ${wide ? 'min-w-40 flex-1' : 'w-20'}`}>
          {total > 0 && statusOrder.map(status => counts[status] > 0 && (
            <span key={status} className={`h-full basis-0 ${fills[status]}`} style={{ flexGrow: counts[status] }} />
          ))}
        </span>
        <span className="flex items-center gap-2 text-xs font-semibold tabular-nums">
          {statusOrder.map(status => counts[status] > 0 && (
            <span key={status} className={`inline-flex items-center gap-1 ${texts[status]}`}><StatusDot tone={checkStatusTone[status]} size="xs" />{formatNumber(counts[status])}</span>
          ))}
        </span>
      </span>
    </Tooltip>
  );
}

/** Readable without a tooltip, including on touch screens. */
export function RunCounts({ counts }: { counts: Counts }) {
  const { t } = useTranslation('inspections');
  const statuses = statusOrder.filter(status => counts[status] > 0);
  if (!statuses.length) return <span className="text-xs text-muted">{t('summary.empty')}</span>;
  return (
    <span className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-xs tabular-nums text-muted">
      {statuses.map(status => (
        <StatusLabel key={status} tone={checkStatusTone[status]}>
          {t(`status.${status}`)} <strong className="font-semibold text-fg">{formatNumber(counts[status])}</strong>
        </StatusLabel>
      ))}
    </span>
  );
}

/** A reading in its unit: "83.10%", "12 天", "0.42", "0.8 秒", "active". Null means missing, never zero. */
export function formatReading(t: TFunction, unit: Unit, reading: Pick<Reading, 'value' | 'text'>): string {
  const { value, text } = reading;
  if (unit === 'state') return text || (value === 1 ? t('value.active') : value === null ? '—' : t('value.inactive'));
  if (value === null) return '—';
  switch (unit) {
    case 'percent': return formatPercent(value, 'percent');
    case 'days': return value < 0 ? t('value.expired', { count: Math.ceil(-value) }) : t('value.days', { count: Math.floor(value) });
    case 'seconds': return Math.abs(value) < 1 ? t('value.underSecond') : t('value.seconds', { value: formatNumber(value, { maximumFractionDigits: value < 10 ? 1 : 0 }) });
    case 'ratio': return formatNumber(value, { minimumFractionDigits: 2, maximumFractionDigits: 2 });
  }
}

/** The thresholds in one line: "警告 ≥ 80.00% · 失败 ≥ 90.00%". */
export function thresholdText(t: TFunction, unit: Unit, warn: number | null, fail: number | null): string {
  if (unit === 'state') return t('threshold.state');
  const sign = unit === 'days' ? '≤' : '≥';
  const show = (value: number) => (unit === 'days' ? t('threshold.days', { count: value }) : formatReading(t, unit, { value, text: '' }));
  return [warn !== null && t('threshold.warn', { value: `${sign} ${show(warn)}` }), fail !== null && t('threshold.fail', { value: `${sign} ${show(fail)}` })].filter(Boolean).join(' · ');
}

/** Runs a task now; spins while a run is under way. Read-only accounts see why it is off. */
export function RunButton({ name, running, canOperate, onRun }: { name: string; running: boolean; canOperate: boolean; onRun: () => void }) {
  const { t } = useTranslation('inspections');
  const button = (
    <IconButton label={t('runNamed', { name })} disabled={!canOperate || running} onClick={event => { event.stopPropagation(); onRun(); }}>
      {running ? <LoaderCircle size={15} aria-hidden className="animate-spin text-accent-fg" /> : <Play size={15} aria-hidden />}
    </IconButton>
  );
  if (canOperate) return button;
  return <Tooltip content={t('readOnly')}><span tabIndex={0} className="inline-flex rounded-lg">{button}</span></Tooltip>;
}

const isoMoment = /\d{4}-\d\d-\d\dT[\d:.]+(?:Z|[+-]\d\d:?\d\d)/;

/**
 * The Edge's note on a reading, said for people. The text is data the Edge wrote (a certificate's
 * NotAfter, its own clock, the raw load), so how it reads is decided here by check, not shown as it came.
 */
export function useReadingNote(): (checkID: string, text: string) => string {
  const { t } = useTranslation('inspections', { keyPrefix: 'evidence' });
  const timezone = useTimezone();
  const moment = (iso: string, withSeconds: boolean) =>
    withSeconds ? formatClock(iso, timezone, true) : formatDateTime(iso, timezone, { dateStyle: 'medium', timeStyle: 'short' });
  return (checkID, text) => {
    const iso = text.match(isoMoment)?.[0];
    if (checkID === 'cert' && iso) return t('expiresAt', { time: moment(iso, false) });
    if (checkID === 'time' && iso) return t('edgeClock', { time: moment(iso, true) });
    const load = checkID === 'load' ? text.match(/load1\s+([\d.]+)\s*\/\s*(\d+)/) : null;
    if (load) return t('load', { load: load[1], cores: load[2], count: Number(load[2]) });
    return text;
  };
}

/** A reading's error: the Edge's codes in words; anything else (a dial error, say) is data and shows as it came. */
export function useReadingError(): (error: string) => string {
  const { t } = useTranslation('inspections', { keyPrefix: 'readingError' });
  return error => t(error, { defaultValue: error });
}

export function useCheckName(): (id: string) => string {
  const { t } = useTranslation('inspections');
  return useCallback((id: string) => t(`checks.${id}.name`, { defaultValue: id }), [t]);
}
