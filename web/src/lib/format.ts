import i18n from '../i18n';

/** Formats a moment in the site's time zone (not the browser's), in the language the user picked. */
export function formatDateTime(value: string | number | Date, timeZone: string | undefined, options: Intl.DateTimeFormatOptions = { dateStyle: 'medium', timeStyle: 'medium' }): string {
  return new Intl.DateTimeFormat(i18n.language, { ...options, timeZone }).format(new Date(value));
}

/** "3 分钟", "2 小时 14 分", "1 天 3 小时": how long something has been going on, to the precision a person cares about. */
export function formatDuration(ms: number): string {
  const minutes = Math.max(0, Math.floor(ms / 60_000));
  const hours = Math.floor(minutes / 60);
  if (minutes < 1) return i18n.t('duration.underMinute');
  if (hours < 1) return i18n.t('duration.minutes', { minutes });
  if (hours < 24) return i18n.t(minutes % 60 ? 'duration.hoursMinutes' : 'duration.hours', { hours, minutes: minutes % 60 });
  return i18n.t(hours % 24 ? 'duration.daysHours' : 'duration.days', { days: Math.floor(hours / 24), hours: hours % 24 });
}

export function formatNumber(value: number, options?: Intl.NumberFormatOptions): string {
  return new Intl.NumberFormat(i18n.language, options).format(value);
}

/** "3 minutes ago", "3分钟前": how long ago something happened, in the language the user picked. */
export function formatAgo(value: string | number | Date): string {
  const seconds = Math.max(0, Math.floor((Date.now() - new Date(value).getTime()) / 1000));
  const format = new Intl.RelativeTimeFormat(i18n.language, { numeric: 'always' });
  if (seconds < 60) return format.format(-seconds, 'second');
  if (seconds < 3600) return format.format(-Math.floor(seconds / 60), 'minute');
  if (seconds < 86_400) return format.format(-Math.floor(seconds / 3600), 'hour');
  return format.format(-Math.floor(seconds / 86_400), 'day');
}

/** The calendar day of a moment in the site's time zone, as "2026-11-13"; for comparing days, not for showing. */
export function dayKey(value: string | number | Date, timeZone: string | undefined): string {
  return new Intl.DateTimeFormat('en-CA', { timeZone, year: 'numeric', month: '2-digit', day: '2-digit' }).format(new Date(value));
}

/** The time of day for today, the date and time for another day this year, with the year before that. */
export function formatRecent(value: string | number | Date, timeZone: string | undefined): string {
  const clock: Intl.DateTimeFormatOptions = { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' };
  const day = dayKey(value, timeZone);
  const today = dayKey(new Date(), timeZone);
  if (day === today) return formatDateTime(value, timeZone, clock);
  const sameYear = day.slice(0, 4) === today.slice(0, 4);
  return formatDateTime(value, timeZone, { ...clock, month: 'short', day: 'numeric', ...(sameYear ? {} : { year: 'numeric' }) });
}

/** A moment with seconds, 24-hour; the date comes first when `withDate`. */
export function formatClock(value: string | number | Date, timeZone: string | undefined, withDate = false): string {
  const clock: Intl.DateTimeFormatOptions = { hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' };
  return formatDateTime(value, timeZone, withDate ? { ...clock, year: 'numeric', month: 'short', day: 'numeric' } : clock);
}
