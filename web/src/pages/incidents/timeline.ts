import type { TFunction } from 'i18next';
import { formatDuration } from '../../lib/format';
import type { TimelineEntry } from './api';

type Params = Record<string, unknown>;

/** The values some lines need worded before they go into their sentence. */
const prepare: Record<string, (params: Params, t: TFunction<'incidents'>) => Params> = {
  // A restart: the times (empty when not known), why it went down, with its exit code or signal.
  restart_recorded: (params, t) => {
    let cause = t(`detail.timeline.restart.cause.${String(params.cause ?? 'unknown')}`, { defaultValue: t('detail.timeline.restart.cause.unknown') });
    if (typeof params.exit_code === 'number') cause += t('detail.timeline.restart.exitCode', { code: params.exit_code });
    if (params.signal) cause += t('detail.timeline.restart.signal', { signal: params.signal });
    return { ...params, cause, down: params.down || t('detail.timeline.restart.unknownTime'), up: params.up || t('detail.timeline.restart.notUp') };
  },
  restart_stable: params => ({ ...params, duration: formatDuration(Number(params.minutes ?? 0) * 60_000) }),
  alert_direct: (params, t) => ({ ...params, reason: t(`detail.timeline.direct.${String(params.reason ?? '')}`, { defaultValue: String(params.reason ?? '') }) }),
};

/** A timeline line in the reader's language: the platform's line from its code, followed by what was
 * written with it; a line without a code, or with one this console does not know, is its text. */
export function timelineLine(entry: TimelineEntry, t: TFunction<'incidents'>): string {
  const params = entry.params ?? {};
  const values = entry.code && prepare[entry.code] ? prepare[entry.code](params, t) : params;
  const line = entry.code ? t(`detail.timeline.code.${entry.code}`, { ...values, defaultValue: '' }) : '';
  if (!line) return entry.text || entry.code || '';
  return entry.text ? t('detail.timeline.withText', { line, text: entry.text }) : line;
}
