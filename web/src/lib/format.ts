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

export function formatNumber(value: number, options?: Intl.NumberFormatOptions): string {
  return new Intl.NumberFormat(i18n.language, options).format(value);
}
