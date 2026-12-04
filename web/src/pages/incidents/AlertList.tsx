import { BookOpen } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useTimezone } from '../../lib/session';
import { Panel, StatusPill } from '../../ui';
import { alertNote, runbooksOf } from './annotations';
import type { Incident, IncidentAlert } from './api';
import { formatTime } from './time';

const runbookLink = 'motion-fast inline-flex max-w-full items-center gap-1 rounded-md border border-line bg-panel px-2 py-0.5 text-xs font-medium text-fg no-underline transition-colors hover:border-line-strong hover:text-accent-fg';

/** The incident's description and its alerts' runbooks, under the header; nothing when there are neither. */
export function IncidentBrief({ incident, alerts }: { incident: Incident; alerts: IncidentAlert[] }) {
  const { t } = useTranslation('incidents');
  const runbooks = runbooksOf(alerts);
  const description = incident.description.trim();
  if (!description && runbooks.length === 0) return null;
  return (
    <div className="flex flex-col gap-2">
      {description && <p className="line-clamp-3 max-w-4xl whitespace-pre-line break-words text-[13px] leading-5 text-muted" title={description}>{description}</p>}
      {runbooks.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {runbooks.map(item => (
            <a key={item.url} href={item.url} target="_blank" rel="noreferrer noopener" className={runbookLink} title={item.url}>
              <BookOpen size={12} aria-hidden className="shrink-0 text-dim" />
              <span className="truncate">{runbooks.length > 1 && item.alert ? `${t('detail.runbook')} · ${item.alert}` : t('detail.runbook')}</span>
              <span className="sr-only">{t('detail.newWindow')}</span>
            </a>
          ))}
        </div>
      )}
    </div>
  );
}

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
                <span className="min-w-0 flex-1 truncate font-medium" title={alert.name}>{alert.name || t('detail.alertList.unnamed')}</span>
                <time dateTime={alert.starts_at} className="shrink-0 tabular-nums text-xs text-dim">{formatTime(alert.starts_at, timezone)}</time>
              </div>
              {recoveryUnknown && (
                <span className="text-xs text-muted">{t('detail.reconciledRecovery')}</span>
              )}
              {note.summary && <p className="break-words">{note.summary}</p>}
              {note.description && <p className="line-clamp-3 whitespace-pre-line break-words text-muted" title={note.description}>{note.description}</p>}
            </li>
          );
        })}
      </ul>
    </Panel>
  );
}
