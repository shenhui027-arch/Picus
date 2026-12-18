import type { TFunction } from 'i18next';
import { useTranslation } from 'react-i18next';
import { useTimezone } from '../../lib/session';
import { StatusPill, type Tone } from '../../ui';
import { useSilences } from '../silences/api';
import type { Incident, IncidentStatus, IncidentTitle, Severity } from './api';
import { formatTime } from './time';

const statusTone: Record<IncidentStatus, Tone> = { firing: 'bad', acknowledged: 'info', resolved: 'ok', closed: 'neutral' };
const severityTone: Record<Severity, Tone> = { P1: 'bad', P2: 'bad', P3: 'warn', P4: 'neutral' };

export function IncidentStatusPill({ status, incident, firing = (incident?.firing_count ?? 0) > 0 }: {
  status: IncidentStatus;
  incident?: Incident;
  firing?: boolean;
}) {
  const { t } = useTranslation('incidents');
  const stillFiring = status === 'resolved' && firing;
  return (
    <>
      <StatusPill tone={stillFiring ? 'warn' : statusTone[status]}>{t(`status.${status}`)}</StatusPill>
      {incident?.suppressed && <IncidentSuppressionPill incident={incident} />}
    </>
  );
}

export function IncidentSuppressionPill({ incident }: { incident: Incident }) {
  const { t } = useTranslation('incidents');
  const timezone = useTimezone();
  const ids = incident.silenced_by ?? [];
  const silences = useSilences(ids.length > 0);
  const now = Date.now();
  const end = Math.min(...(silences.data?.silences ?? [])
    .filter(silence => silence.status === 'active' && ids.includes(silence.id))
    .map(silence => Date.parse(silence.ends_at))
    .filter(at => at > now));
  return (
    <StatusPill tone="neutral">
      {Number.isFinite(end) ? t('suppression.until', { time: formatTime(new Date(end).toISOString(), timezone) }) : t('suppression.label')}
    </StatusPill>
  );
}

/** P1 is a solid block so it stands out in a list; the other levels are tinted labels. */
export function SeverityBadge({ severity }: { severity: Severity }) {
  if (severity !== 'P1') return <StatusPill tone={severityTone[severity]}>{severity}</StatusPill>;
  return <span className="inline-block shrink-0 rounded bg-crit px-1.5 text-xs font-semibold leading-5 text-on-accent">P1</span>;
}

/** Renders system titles in the current language, with the recorded title as a fallback. */
export function incidentTitle(incident: IncidentTitle, t: TFunction): string {
  const labels = incident.labels ?? {};
  let message = incident.title_key;
  let params = incident.title_params ?? {};
  if (!message && labels.source === 'inspection' && labels.inspection_device && labels.inspection_check) {
    message = 'inspection.title';
    params = { device: labels.inspection_device, check: labels.inspection_check, status: labels.inspection_status ?? '' };
  }
  if (!message) return incident.title;
  if (message === 'inspection.title' && params.check) {
    const status = params.status ?? '';
    params = {
      ...params,
      check: t(`inspection.checks.${params.check}`, { ns: 'incidents', defaultValue: params.check }),
      status: t(`inspection.status.${status}`, { ns: 'incidents', defaultValue: status }),
    };
  } else if (message === 'hostSecurity.title' && params.check) {
    params = { ...params, check: t(`hostCheckTitles.${params.check}`, { ns: 'incidents', defaultValue: params.check }) };
  }
  return t(message, { ns: 'incidents', replace: params, defaultValue: incident.title });
}

/** From the start to the recovery, the close, or now while it is still going. */
export function incidentDuration(incident: Incident): number {
  const end = incident.resolved_at ?? incident.closed_at;
  return (end ? new Date(end).getTime() : Date.now()) - new Date(incident.started_at).getTime();
}

export function assigneeName(incident: Incident): string {
  return incident.assignee_name || incident.assignee;
}
