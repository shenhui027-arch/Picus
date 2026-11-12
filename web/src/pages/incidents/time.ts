import { formatDateTime } from '../../lib/format';
import { useSystemInfo } from '../../lib/session';

/** The site's time zone; times are shown in it, not in the browser's. */
export function useTimezone(): string | undefined {
  return useSystemInfo().data?.site.timezone;
}

const day = { year: 'numeric', month: 'numeric', day: 'numeric' } as const;
const clock = { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' } as const;

/**
 * Short time for lists and timelines: the clock for today, month and day for this year, the year as well before that.
 * Other pages import this one too, so it keeps the "zone may not be loaded yet" signature.
 */
export function formatTime(iso: string, timezone: string | undefined): string {
  // Until the site info loads, fall back to the browser's zone rather than failing.
  const zone = timezone ?? Intl.DateTimeFormat().resolvedOptions().timeZone;
  const now = Date.now();
  if (formatDateTime(iso, zone, day) === formatDateTime(now, zone, day)) return formatDateTime(iso, zone, clock);
  const sameYear = formatDateTime(iso, zone, { year: 'numeric' }) === formatDateTime(now, zone, { year: 'numeric' });
  return formatDateTime(iso, zone, sameYear ? { month: '2-digit', day: '2-digit', ...clock } : { year: 'numeric', month: '2-digit', day: '2-digit', ...clock });
}
