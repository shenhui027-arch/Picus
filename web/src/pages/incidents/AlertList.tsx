import { useTranslation } from 'react-i18next';
import { useTimezone } from '../../lib/session';
import { Panel, StatusPill, Tooltip } from '../../ui';
import { alertNote } from './annotations';
import type { Incident, IncidentAlert } from './api';
import { formatTime } from './time';

/** The alerts merged into the incident, firing first, each with what it says beyond the incident's own title and description. */
export function AlertsPanel({ incident, alerts }: { incident: Incident; alerts: IncidentAlert[] }) {
  const { t } = useTranslation('incidents');
  const timezone = useTimezone();
  if (alerts.length === 0) return null;
  return (
    <Panel title={<>{t('detail.alertList.title')} <span className="font-normal text-dim">· {alerts.length}</span></>}>
      <ul className="text-[13px] leading-5">
        {alerts.map(alert => {
          const note = alertNote(alert, incident);
          const recoveryUnknown = !!alert.reconciled_at && alert.ends_at === alert.reconciled_at;
          return (
            <li key={alert.fingerprint} className="flex flex-col gap-0.5 border-t border-panel-2 px-4 py-2.5 first:border-t-0">
              <div className="flex min-w-0 items-center gap-2">
                <StatusPill tone={alert.status === 'firing' ? 'bad' : 'ok'}>{t(`detail.alertList.status.${alert.status}`)}</StatusPill>
                <Tooltip content={alert.name} disabled={!alert.name}>
                  <span className="min-w-0 flex-1 truncate font-medium">{alert.name || t('detail.alertList.unnamed')}</span>
                </Tooltip>
                <time dateTime={alert.starts_at} className="shrink-0 tabular-nums text-xs text-dim">{formatTime(alert.starts_at, timezone)}</time>
              </div>
              {recoveryUnknown && (
                <span className="text-xs text-muted">{t('detail.reconciledRecovery')}</span>
              )}
              {note.summary && <p className="break-words">{note.summary}</p>}
              {note.description && (
                <Tooltip content={note.description}>
                  <p className="line-clamp-3 whitespace-pre-line break-words text-muted">{note.description}</p>
                </Tooltip>
              )}
            </li>
          );
        })}
      </ul>
    </Panel>
  );
}
