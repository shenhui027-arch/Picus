/**
 * A `datetime-local` field holds a wall-clock time with no zone. Times on this page are the site's,
 * not the browser's, so the field's value is read and written in the site's zone.
 */

function wallClock(at: number, timeZone: string): Record<string, number> {
  const parts = new Intl.DateTimeFormat('en-US', {
    timeZone, hourCycle: 'h23', year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit',
  }).formatToParts(new Date(at));
  return Object.fromEntries(parts.filter(part => part.type !== 'literal').map(part => [part.type, Number(part.value)]));
}

const pad = (value: number) => String(value).padStart(2, '0');

/** "2026-11-13T09:30" for the field, from a moment. */
export function toFieldValue(at: string | number, timeZone: string): string {
  const c = wallClock(new Date(at).getTime(), timeZone);
  return `${c.year}-${pad(c.month)}-${pad(c.day)}T${pad(c.hour)}:${pad(c.minute)}`;
}

/** The moment a field value names in the site's zone, as RFC 3339; null for an empty or broken value. */
export function fromFieldValue(value: string, timeZone: string): string | null {
  const match = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})/.exec(value);
  if (!match) return null;
  const [year, month, day, hour, minute] = match.slice(1).map(Number);
  if (year < 1970) return null;
  const asUtc = Date.UTC(year, month - 1, day, hour, minute);
  // The zone's offset at that moment: how far its wall clock is from UTC. Checked twice for a DST edge.
  const offsetAt = (at: number) => {
    const c = wallClock(at, timeZone);
    return Date.UTC(c.year, c.month - 1, c.day, c.hour, c.minute, c.second) - at;
  };
  let at = asUtc - offsetAt(asUtc);
  at = asUtc - offsetAt(at);
  return new Date(at).toISOString();
}
