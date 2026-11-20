import type { IncidentAlert } from './api';

/** The address when it is an absolute http(s) URL with a host and no user info; null otherwise (javascript:, data:, relative...). */
export function safeLink(raw: string | undefined): string | null {
  if (!raw) return null;
  try {
    const url = new URL(raw.trim());
    if ((url.protocol !== 'http:' && url.protocol !== 'https:') || !url.host || url.username || url.password) return null;
    return url.href;
  } catch {
    return null;
  }
}

export interface Runbook {
  url: string;
  /** The alert it came from; shown only when the incident has more than one runbook. */
  alert: string;
}

/** The distinct runbooks of the incident's alerts, in the order the API lists them (firing first). */
export function runbooksOf(alerts: IncidentAlert[]): Runbook[] {
  const out: Runbook[] = [];
  for (const alert of alerts) {
    const url = safeLink(alert.runbook_url);
    if (url && !out.some(item => item.url === url)) out.push({ url, alert: alert.name });
  }
  return out;
}

const normal = (s: string | undefined) => (s ?? '').split(/\s+/).filter(Boolean).join(' ');

/** What an alert says beyond the incident itself: its summary unless it is the title, its description unless it is the incident's. */
export function alertNote(alert: IncidentAlert, incident: { title: string; description: string }): { summary: string; description: string } {
  const summary = normal(alert.summary);
  const description = (alert.description ?? '').trim();
  return {
    summary: summary && summary !== normal(incident.title) ? summary : '',
    description: description && normal(description) !== normal(incident.description) ? description : '',
  };
}
