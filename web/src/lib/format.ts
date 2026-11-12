import i18n from '../i18n';

/** Formats a moment in the site's time zone (not the browser's), in the language the user picked. */
export function formatDateTime(value: string | number | Date, timeZone: string, options: Intl.DateTimeFormatOptions = { dateStyle: 'medium', timeStyle: 'medium' }): string {
  return new Intl.DateTimeFormat(i18n.language, { ...options, timeZone }).format(new Date(value));
}

export function formatNumber(value: number, options?: Intl.NumberFormatOptions): string {
  return new Intl.NumberFormat(i18n.language, options).format(value);
}
