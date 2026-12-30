import { Bell } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { useTimezone } from '../../lib/session';
import { InteractiveChartFrame, Panel, StatusPill, TimelineWaterfallChart, type WaterfallRow } from '../../ui';
import { alertNote } from './annotations';
import type { Incident, IncidentAlert } from './api';
import { formatTime } from './time';

/** The alerts merged into the incident, firing first, each with what it says beyond the incident's own title and description. */
export function AlertsPanel({ incident, alerts }: { incident: Incident; alerts: IncidentAlert[] }) {
  const { t } = useTranslation('incidents');
  const timezone = useTimezone();
  const unavailable = alerts.length === 0 && (incident.alert_count > 0 || incident.firing_count > 0);
  const swimlane = useMemo(() => {
    const nowMs = Date.now();
    const rows: WaterfallRow[] = alerts.flatMap(alert => {
      const startMs = Date.parse(alert.starts_at);
      if (!Number.isFinite(startMs)) return [];
      const parsedEnd = alert.ends_at ? Date.parse(alert.ends_at) : NaN;
      const endMs = Number.isFinite(parsedEnd) ? Math.max(startMs + 1, parsedEnd) : Math.max(startMs + 1, nowMs);
      return [{
        key: alert.fingerprint,
        label: alert.name || t('detail.alertList.unnamed'),
        startMs,
        endMs,
        tone: alert.status === 'firing' ? ('bad' as const) : ('ok' as const),
        detail: `${t(`detail.alertList.status.${alert.status}`)} · ${formatTime(alert.starts_at, timezone)}`,
      }];
    });
    if (rows.length === 0) return null;
    return { rows, originMs: Math.min(...rows.map(r => r.startMs)) };
  }, [alerts, t, timezone]);
  if (alerts.length === 0) {
    return (
      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 px-1 text-xs text-muted">
        <span className="inline-flex items-center gap-1.5 font-medium text-fg/80">
          <Bell size={13} aria-hidden className="text-dim" />
          <span>{t('detail.alertList.title')}</span>
          {!unavailable && <span className="tabular-nums text-dim">0</span>}
        </span>
        <span className="text-dim">{t(unavailable ? 'detail.alertList.unavailable' : 'detail.alertList.empty')}</span>
      </div>
    );
  }
  return (
    <Panel actions={<Bell size={15} aria-hidden className="text-muted" />} title={<>{t('detail.alertList.title')} <span className="incident-count">{alerts.length}</span></>}>
      {incident.alert_count > alerts.length && (
        <p className="px-[var(--panel-gutter,16px)] pt-3 text-xs leading-5 text-muted">{t('detail.alertList.scope')}</p>
      )}
      {swimlane && (
        <div className="border-b border-line px-[var(--panel-gutter,16px)] py-2">
          <InteractiveChartFrame title={t('charts.alertSwimlane')} collapsible defaultCollapsed={swimlane.rows.length <= 2} showTableToggle={false}>
            <TimelineWaterfallChart
              sourceKey={`incident-alerts-${incident.id}`}
              ariaLabel={t('charts.alertSwimlane')}
              rows={swimlane.rows}
              originMs={swimlane.originMs}
              height={Math.max(120, Math.min(200, swimlane.rows.length * 24 + 32))}
            />
          </InteractiveChartFrame>
        </div>
      )}
      <ul className="incident-alerts">
        {alerts.map(alert => {
          const note = alertNote(alert, incident);
          const recoveryUnknown = !alert.resolved_received_at && !!alert.reconciled_at && alert.ends_at === alert.reconciled_at;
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
    </Panel>
  );
}
