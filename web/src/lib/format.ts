import i18n from '../i18n';

const dateFormats = new Map<string, Intl.DateTimeFormat>();
const relativeFormats = new Map<string, Intl.RelativeTimeFormat>();
const numberFormats = new Map<string, Intl.NumberFormat>();

function dateFormat(locale: string, options: Intl.DateTimeFormatOptions): Intl.DateTimeFormat {
  const key = `${locale}\n${JSON.stringify(options)}`;
  let formatter = dateFormats.get(key);
  if (!formatter) {
    formatter = new Intl.DateTimeFormat(locale, options);
    dateFormats.set(key, formatter);
  }
  return formatter;
}

function relativeFormat(locale: string): Intl.RelativeTimeFormat {
  let formatter = relativeFormats.get(locale);
  if (!formatter) {
    formatter = new Intl.RelativeTimeFormat(locale, { numeric: 'auto', style: 'short' });
    relativeFormats.set(locale, formatter);
  }
  return formatter;
}

function numberFormat(locale: string, options?: Intl.NumberFormatOptions): Intl.NumberFormat {
  const key = options ? `${locale}\n${JSON.stringify(options)}` : locale;
  let formatter = numberFormats.get(key);
  if (!formatter) {
    formatter = new Intl.NumberFormat(locale, options);
    numberFormats.set(key, formatter);
  }
  return formatter;
}

/** Formats a moment in the site's time zone (not the browser's), in the language the user picked. */
export function formatDateTime(value: string | number | Date, timeZone: string | undefined, options: Intl.DateTimeFormatOptions = { dateStyle: 'medium', timeStyle: 'medium' }): string {
  const date = new Date(value);
  // A missing or malformed time shows a dash rather than taking the page down.
  if (Number.isNaN(date.getTime())) return '—';
  return dateFormat(i18n.language, { ...options, timeZone }).format(date);
}

/** "3 分钟", "2 小时 14 分", "1 天 3 小时": how long something has been going on, to the precision a person cares about. */
export function formatDuration(ms: number): string {
  if (!Number.isFinite(ms)) return '—';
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
  const nowMs = new Date(now).getTime();
  const valueMs = new Date(value).getTime();
  if (!Number.isFinite(nowMs) || !Number.isFinite(valueMs)) return '—';
  const seconds = Math.max(0, Math.floor((nowMs - valueMs) / 1000));
  const [unit, size] = agoUnits.find(([, size]) => seconds >= size) ?? agoUnits[3];
  return relativeFormat(i18n.language).format(-Math.floor(seconds / size), unit);
}

export function formatNumber(value: number, options?: Intl.NumberFormatOptions): string {
  return numberFormat(i18n.language, options).format(value);
}

/** A ratio (0.25) or an already scaled percentage (25), both shown as 25.00%. */
export function formatPercent(value: number | null | undefined, scale: 'ratio' | 'percent' = 'ratio'): string {
  if (value == null || !Number.isFinite(value)) return '—';
  // Keep each input in its native scale so rounding at half a digit is stable.
  const digits = { minimumFractionDigits: 2, maximumFractionDigits: 2 };
  if (scale === 'percent') {
    return formatNumber(Math.abs(value) < 0.005 ? 0 : value, { ...digits, style: 'unit', unit: 'percent', unitDisplay: 'narrow' });
  }
  return formatNumber(Math.abs(value) < 0.00005 ? 0 : value, { ...digits, style: 'percent' });
}

/** The calendar day of a moment in the site's time zone, as "2026-11-13"; for comparing days, not for showing. */
export function dayKey(value: string | number | Date, timeZone: string | undefined): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return '';
  return dateFormat('en-CA', { timeZone, year: 'numeric', month: '2-digit', day: '2-digit' }).format(date);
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

const iecByteUnits = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'] as const;
const jedecByteUnits = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'] as const;

/** Escapes special XML characters in attribute and text nodes. */
export function escapeXml(raw: string): string {
  return raw
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;');
}

/** 1024-based byte formatter (`KiB`/`MiB` by default, or `KB`/`GB` when `unitStyle: 'jedec'`). */
export function formatBytes(bytes: number, options?: { unitStyle?: 'iec' | 'jedec'; signed?: boolean }): string {
  const units = options?.unitStyle === 'jedec' ? jedecByteUnits : iecByteUnits;
  if (!Number.isFinite(bytes)) return '0 B';
  if (!options?.signed && bytes <= 0) return '0 B';
  if (options?.signed && bytes === 0) return '0 B';
  const abs = Math.abs(bytes);
  let index = abs < 1 ? 0 : Math.min(Math.floor(Math.log(abs) / Math.log(1024)), units.length - 1);
  let value = abs / 1024 ** index;
  const checkDigits = index === 0 ? 0 : value < 10 ? 1 : 0;
  if (Number(value.toFixed(checkDigits)) >= 1024 && index < units.length - 1) {
    index += 1;
    value = abs / 1024 ** index;
  }
  const maxDigits = index === 0 ? 0 : options?.signed ? 1 : value < 10 ? 1 : 0;
  const signed = bytes < 0 ? -value : value;
  const formatted = formatNumber(signed, {
    maximumFractionDigits: maxDigits,
    useGrouping: Math.abs(signed) >= 10_000,
  });
  return `${formatted.startsWith('-') ? `\u2212${formatted.slice(1)}` : formatted} ${units[index]}`;
}

export function formatPercentLiteral(text: string): string {
  const match = /^([+-]?(?:\d+(?:\.\d+)?|\.\d+))\s*%$/.exec(text.trim());
  return match ? (match[1].startsWith('+') ? '+' : '') + formatPercent(Number(match[1]), 'percent') : text;
}

/** Series name from the panel's `{{label}}` template; falls back to the label set when that renders empty. */
export function seriesName(legend: string, labels: Record<string, string>): string {
  const rendered = legend.replace(/\{\{\s*([\w.]+)\s*\}\}/g, (_, key: string) => labels[key] ?? '').trim();
  if (rendered) return rendered;
  const pairs = Object.entries(labels).map(([key, value]) => `${key}="${value}"`);
  return `{${pairs.join(', ')}}`;
}
