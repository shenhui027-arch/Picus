import { Bell } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useTimezone } from '../../lib/session';
import { Panel, ScrollFade, StatusPill } from '../../ui';
import { alertNote } from './annotations';
import type { Incident, IncidentAlert } from './api';
import { formatTime } from './time';

/** The alerts merged into the incident, firing first, each with what it says beyond the incident's own title and description. */
export function AlertsPanel({ incident, alerts }: { incident: Incident; alerts: IncidentAlert[] }) {
  const { t } = useTranslation('incidents');
  const timezone = useTimezone();
  const unavailable = alerts.length === 0 && (incident.alert_count > 0 || incident.firing_count > 0);
  return (
    <Panel actions={<Bell size={15} aria-hidden className="text-muted" />} title={<>{t('detail.alertList.title')} {!unavailable && <span className="incident-count">{alerts.length}</span>}</>}>
      {alerts.length === 0 && (
        <p className="incident-empty">{t(unavailable ? 'detail.alertList.unavailable' : 'detail.alertList.empty')}</p>
      )}
      {alerts.length > 0 && incident.alert_count > alerts.length && (
        <p className="px-[var(--panel-gutter,16px)] pt-3 text-xs leading-5 text-muted">{t('detail.alertList.scope')}</p>
      )}
      <ScrollFade className="incident-scroll">
        <ul className="incident-alerts">
          {alerts.map(alert => {
            const note = alertNote(alert, incident);
            const recoveryUnknown = !!alert.reconciled_at && alert.ends_at === alert.reconciled_at;
            return (
              <li key={alert.fingerprint} className="flex flex-col gap-1.5">
                <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
                  <span className="min-w-0 flex-1 font-semibold">{alert.name || t('detail.alertList.unnamed')}</span>
                  <StatusPill tone={alert.status === 'firing' ? 'bad' : 'ok'}>{t(`detail.alertList.status.${alert.status}`)}</StatusPill>
                </div>
                <div className="flex flex-wrap gap-x-3 text-xs tabular-nums text-muted">
                  <time dateTime={alert.starts_at}>{t('list.startedAt', { time: formatTime(alert.starts_at, timezone) })}</time>
                  {recoveryUnknown ? <span>{t('detail.reconciledRecovery')}</span> : alert.status === 'resolved' && alert.ends_at && (
                    <time dateTime={alert.ends_at}>{t('detail.resolvedAt', { time: formatTime(alert.ends_at, timezone) })}</time>
                  )}
                </div>
                {note.summary && <p className="break-words">{note.summary}</p>}
                {note.description && (
                  <p className="whitespace-pre-line break-words text-muted">{note.description}</p>
                )}
              </li>
            );
          })}
        </ul>
      </ScrollFade>
    </Panel>
  );
}
