import { useEffect, useState } from 'react';
import { strings } from './strings';

const formats = new Map<string, Intl.DateTimeFormat>();

function parts(iso: string, timezone: string | undefined): Record<string, string> {
  let format = formats.get(timezone ?? '');
  if (!format) {
    format = new Intl.DateTimeFormat('zh-CN', { timeZone: timezone, year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' });
    formats.set(timezone ?? '', format);
  }
  return Object.fromEntries(format.formatToParts(new Date(iso)).map(part => [part.type, part.value]));
}

/** "02:05:00", or "2026-11-13 02:05:00" when `withDate`; in the site's time zone. */
export function formatClock(iso: string, timezone: string | undefined, withDate = false): string {
  const at = parts(iso, timezone);
  const clock = `${at.hour}:${at.minute}:${at.second}`;
  return withDate ? `${at.year}-${at.month}-${at.day} ${clock}` : clock;
}

/** The time window of a report; dates appear only when it crosses midnight, so the common case stays short. */
export function formatWindow(start: string | null, end: string | null, timezone: string | undefined): string | null {
  if (!start && !end) return null;
  if (!start || !end) return formatClock((start ?? end) as string, timezone, true);
  const crossesDay = formatClock(start, timezone, true).slice(0, 10) !== formatClock(end, timezone, true).slice(0, 10);
  return `${formatClock(start, timezone, crossesDay)} → ${formatClock(end, timezone, crossesDay)}`;
}

/** "48 秒", "1 分 48 秒", "1 小时 5 分". */
export function formatSpan(ms: number): string {
  const seconds = Math.max(0, Math.round(ms / 1000));
  if (seconds < 60) return strings.spanSeconds(seconds);
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return strings.spanMinutes(minutes, seconds % 60);
  return strings.spanHours(Math.floor(minutes / 60), minutes % 60);
}

/** The current time, re-read every second while `active`; lets elapsed-time labels tick between polls. */
export function useNow(active: boolean): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!active) return;
    setNow(Date.now());
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [active]);
  return now;
}
