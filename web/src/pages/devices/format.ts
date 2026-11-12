const UNITS = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];

/** Bytes in 1024-based units, with one decimal below 10 and none above, e.g. "7.8 GB", "128 GB". */
export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  let index = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), UNITS.length - 1);
  let value = bytes / 1024 ** index;
  // 1023.96 would print as "1024"; move to the next unit instead.
  if (Number(value.toFixed(value < 10 ? 1 : 0)) >= 1024 && index < UNITS.length - 1) {
    index += 1;
    value = bytes / 1024 ** index;
  }
  const text = index === 0 ? String(Math.round(value)) : value.toFixed(value < 10 ? 1 : 0).replace(/\.0$/, '');
  return `${text} ${UNITS[index]}`;
}

/** "12 秒前" style age of `iso`, measured against the server clock `nowIso`. */
export function formatAge(iso: string, nowIso: string): string {
  const seconds = Math.max(0, Math.floor((Date.parse(nowIso) - Date.parse(iso)) / 1000));
  if (seconds < 60) return `${seconds} 秒前`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)} 分钟前`;
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} 小时前`;
  return `${Math.floor(seconds / 86400)} 天前`;
}

/** An absolute time such as "2026-11-12 16:00:05" in the site's time zone. */
export function formatTime(iso: string, timeZone: string | undefined): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return '未知';
  const options: Intl.DateTimeFormatOptions = { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' };
  let parts: Intl.DateTimeFormatPart[];
  try {
    parts = new Intl.DateTimeFormat('en-CA', { ...options, timeZone }).formatToParts(date);
  } catch {
    // An unknown time zone name: fall back to the browser's.
    parts = new Intl.DateTimeFormat('en-CA', options).formatToParts(date);
  }
  const get = (type: string) => parts.find(part => part.type === type)?.value ?? '';
  return `${get('year')}-${get('month')}-${get('day')} ${get('hour')}:${get('minute')}:${get('second')}`;
}
