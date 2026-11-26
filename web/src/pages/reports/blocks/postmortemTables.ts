export const POSTMORTEM_KPI_PICKS = new Set([
  'duration_seconds',
  'metric_peak',
  'detect_seconds',
  'recover_seconds',
]);

export const POSTMORTEM_TIMING_PICKS = new Set([
  'duration_seconds',
  'detect_seconds',
  'recover_seconds',
]);

/** Formats a Date as YYYY-MM-DD in the given IANA timezone, falling back cleanly to UTC. */
export function todayYmdInTimezone(timezone?: string, now: Date = new Date()): string {
  const candidate = (timezone ?? '').trim() || 'UTC';
  try {
    return new Intl.DateTimeFormat('en-CA', {
      timeZone: candidate,
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
    }).format(now);
  } catch {
    return new Intl.DateTimeFormat('en-CA', {
      timeZone: 'UTC',
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
    }).format(now);
  }
}

/** True when `due` is a past YYYY-MM-DD date relative to site timezone and item is not done. */
export function isActionItemOverdue(
  due: unknown,
  status: unknown,
  timezone?: string,
  now: Date = new Date(),
): boolean {
  if (typeof due !== 'string') return false;
  const trimmed = due.trim();
  if (!/^\d{4}-\d{2}-\d{2}$/.test(trimmed)) return false;
  if (String(status ?? '').trim().toLowerCase() === 'done') return false;
  return trimmed < todayYmdInTimezone(timezone, now);
}

export function isPostmortemActionItemsTable(
  blockKey?: string,
  columns?: { key: string }[],
): boolean {
  if (blockKey === 'action_items') return true;
  if (!columns || columns.length === 0) return false;
  const keys = new Set(columns.map(c => c.key));
  return keys.has('type') && keys.has('due') && keys.has('status');
}

export function isPostmortemDisposalTable(
  blockKey?: string,
  columns?: { key: string }[],
): boolean {
  if (blockKey === 'disposal') return true;
  if (!columns || columns.length === 0) return false;
  const keys = new Set(columns.map(c => c.key));
  return keys.has('finished_at') && keys.has('kind');
}
