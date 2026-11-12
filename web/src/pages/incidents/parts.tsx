import { StatusPill, type Tone } from '../../ui';
import type { Incident, IncidentStatus, Severity } from './api';

const statusLabel: Record<IncidentStatus, string> = { firing: '进行中', acknowledged: '已认领', resolved: '已恢复', closed: '已关闭' };
const statusTone: Record<IncidentStatus, Tone> = { firing: 'bad', acknowledged: 'info', resolved: 'ok', closed: 'neutral' };
const severityTone: Record<Severity, Tone> = { P1: 'bad', P2: 'bad', P3: 'warn', P4: 'neutral' };

export function IncidentStatusPill({ status }: { status: IncidentStatus }) {
  return <StatusPill tone={statusTone[status]}>{statusLabel[status]}</StatusPill>;
}

/** P1 is a solid block so it stands out in a list; the other levels are tinted labels. */
export function SeverityBadge({ severity }: { severity: Severity }) {
  if (severity !== 'P1') return <StatusPill tone={severityTone[severity]}>{severity}</StatusPill>;
  return <span className="inline-block shrink-0 rounded bg-crit px-1.5 text-xs font-semibold leading-5 text-white">P1</span>;
}

/** From the start to the recovery, the close, or now while it is still going. */
export function incidentDuration(incident: Incident): number {
  const end = incident.resolved_at ?? incident.closed_at;
  return (end ? new Date(end).getTime() : Date.now()) - new Date(incident.started_at).getTime();
}

export function assigneeName(incident: Incident): string {
  return incident.assignee_name || incident.assignee;
}
