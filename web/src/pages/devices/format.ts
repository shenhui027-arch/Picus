import { formatBytes as sharedFormatBytes, formatDateTime } from '../../lib/format';

/** Bytes in 1024-based units, with one decimal below 10 and none above, e.g. "7.8 GB", "128 GB". */
export function formatBytes(bytes: number): string {
  return sharedFormatBytes(bytes, { unitStyle: 'jedec' });
}

/** An absolute time in the site's time zone; before the system info has loaded it falls back to the browser's. */
export function formatAt(iso: string, timeZone: string | undefined): string {
  return formatDateTime(iso, timeZone ?? Intl.DateTimeFormat().resolvedOptions().timeZone);
}
