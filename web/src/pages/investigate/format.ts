import { useEffect, useState } from 'react';
import i18n from '../../i18n';
import { dayKey, formatClock } from '../../lib/format';

/** The time window of a report; dates appear only when it crosses midnight, so the common case stays short. */
export function formatWindow(start: string | null, end: string | null, timezone: string | undefined): string | null {
  if (!start && !end) return null;
  if (!start || !end) return formatClock((start ?? end) as string, timezone, true);
  const crossesDay = dayKey(start, timezone) !== dayKey(end, timezone);
  return `${formatClock(start, timezone, crossesDay)} → ${formatClock(end, timezone, crossesDay)}`;
}

/** "<1 s", "48 s", "1 min 48 s", "1 h 5 min": how long a run took, in the language the user picked. */
export function formatSpan(ms: number): string {
  if (ms < 1000) return i18n.t('duration.underSecond');
  const seconds = Math.round(ms / 1000);
  if (seconds < 60) return i18n.t('duration.seconds', { seconds });
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return i18n.t('duration.minutesSeconds', { minutes, seconds: seconds % 60 });
  return i18n.t('duration.hoursMinutes', { hours: Math.floor(minutes / 60), minutes: minutes % 60 });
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
