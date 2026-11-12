import i18n from '../i18n';

/** Formats a moment in the site's time zone (not the browser's), in the language the user picked. */
export function formatDateTime(value: string | number | Date, timeZone: string, options: Intl.DateTimeFormatOptions = { dateStyle: 'medium', timeStyle: 'medium' }): string {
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

const agoUnits: [Intl.RelativeTimeFormatUnit, number][] = [['day', 86_400], ['hour', 3600], ['minute', 60], ['second', 1]];

/** "3 分钟前", "2 小时前": how long ago something happened. Pass the server's clock as `now` when the page has it. */
export function formatAgo(value: string | number | Date, now: string | number | Date = Date.now()): string {
  const seconds = Math.max(0, Math.floor((new Date(now).getTime() - new Date(value).getTime()) / 1000));
  const [unit, size] = agoUnits.find(([, size]) => seconds >= size) ?? agoUnits[3];
  return new Intl.RelativeTimeFormat(i18n.language, { numeric: 'always', style: 'short' }).format(-Math.floor(seconds / size), unit);
}

export function formatNumber(value: number, options?: Intl.NumberFormatOptions): string {
  return new Intl.NumberFormat(i18n.language, options).format(value);
}
