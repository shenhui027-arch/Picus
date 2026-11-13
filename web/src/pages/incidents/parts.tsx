import type { TFunction } from 'i18next';
import { useTranslation } from 'react-i18next';
import { StatusPill, type Tone } from '../../ui';
import type { Incident, IncidentStatus, Severity } from './api';

const statusTone: Record<IncidentStatus, Tone> = { firing: 'bad', acknowledged: 'info', resolved: 'ok', closed: 'neutral' };
const severityTone: Record<Severity, Tone> = { P1: 'bad', P2: 'bad', P3: 'warn', P4: 'neutral' };

export function IncidentStatusPill({ status }: { status: IncidentStatus }) {
  const { t } = useTranslation('incidents');
  return <StatusPill tone={statusTone[status]}>{t(`status.${status}`)}</StatusPill>;
}

/** P1 is a solid block so it stands out in a list; the other levels are tinted labels. */
export function SeverityBadge({ severity }: { severity: Severity }) {
  if (severity !== 'P1') return <StatusPill tone={severityTone[severity]}>{severity}</StatusPill>;
  return <span className="inline-block shrink-0 rounded bg-crit px-1.5 text-xs font-semibold leading-5 text-white">P1</span>;
}

/**
 * The incident's title as shown. One an inspection raised carries its facts in labels (the stored title is
 * plain data), so it reads in the user's language; any other incident shows its own title.
 * `t` is the incidents namespace.
 */
export function incidentTitle(incident: Pick<Incident, 'title' | 'labels'>, t: TFunction): string {
  const labels = incident.labels ?? {};
  if (labels.source !== 'inspection' || !labels.inspection_device || !labels.inspection_check) return incident.title;
  return t('inspection.title', {
    device: labels.inspection_device,
    check: t(`inspection.checks.${labels.inspection_check}`, { defaultValue: labels.inspection_check }),
    status: t(`inspection.status.${labels.inspection_status}`, { defaultValue: labels.inspection_status ?? '' }),
  });
}

/** From the start to the recovery, the close, or now while it is still going. */
export function incidentDuration(incident: Incident): number {
  const end = incident.resolved_at ?? incident.closed_at;
  return (end ? new Date(end).getTime() : Date.now()) - new Date(incident.started_at).getTime();
}

export function assigneeName(incident: Incident): string {
  return incident.assignee_name || incident.assignee;
}
