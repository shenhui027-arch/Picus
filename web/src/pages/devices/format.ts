import { formatDateTime } from '../../lib/format';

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

/** An absolute time in the site's time zone; before the system info has loaded it falls back to the browser's. */
export function formatAt(iso: string, timeZone: string | undefined): string {
  return formatDateTime(iso, timeZone ?? Intl.DateTimeFormat().resolvedOptions().timeZone);
}
