import { useSystemInfo } from '../../lib/session';

/** The site's time zone; times are shown in it, not in the browser's. */
export function useTimezone(): string | undefined {
  return useSystemInfo().data?.site.timezone;
}

const formats = new Map<string, Intl.DateTimeFormat>();

function dateParts(date: Date, timezone: string | undefined): Record<string, string> {
  let format = formats.get(timezone ?? '');
  if (!format) {
    format = new Intl.DateTimeFormat('zh-CN', { timeZone: timezone, year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
    formats.set(timezone ?? '', format);
  }
  return Object.fromEntries(format.formatToParts(date).map(part => [part.type, part.value]));
}

/** "09:30" for today, "11-12 09:30" for another day this year, "2025-11-12 09:30" before that. */
export function formatTime(iso: string, timezone: string | undefined): string {
  const at = dateParts(new Date(iso), timezone);
  const now = dateParts(new Date(), timezone);
  const clock = `${at.hour}:${at.minute}`;
  if (at.year === now.year && at.month === now.month && at.day === now.day) return clock;
  return `${at.year === now.year ? '' : `${at.year}-`}${at.month}-${at.day} ${clock}`;
}

/** "3 分钟", "2 小时 14 分", "1 天 3 小时". */
export function formatDuration(ms: number): string {
  const minutes = Math.max(0, Math.floor(ms / 60_000));
  if (minutes < 1) return '不到 1 分钟';
  if (minutes < 60) return `${minutes} 分钟`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return minutes % 60 ? `${hours} 小时 ${minutes % 60} 分` : `${hours} 小时`;
  return hours % 24 ? `${Math.floor(hours / 24)} 天 ${hours % 24} 小时` : `${Math.floor(hours / 24)} 天`;
}

/** "12 秒前", "3 分钟前", "2 小时前", "1 天前". */
export function formatAgo(iso: string): string {
  const seconds = Math.max(0, Math.floor((Date.now() - new Date(iso).getTime()) / 1000));
  if (seconds < 60) return `${seconds} 秒前`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)} 分钟前`;
  if (seconds < 86_400) return `${Math.floor(seconds / 3600)} 小时前`;
  return `${Math.floor(seconds / 86_400)} 天前`;
}
