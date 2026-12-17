import { Bot, Siren, User, Wrench } from 'lucide-react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatDuration } from '../../../lib/format';
import { useTimezone } from '../../../lib/session';
import { SkeletonRows } from '../../../ui/SkeletonRows';
import { useIncident, type TimelineEntry } from '../../incidents/api';
import { assigneeName, incidentDuration, incidentTitle, IncidentStatusPill, SeverityBadge } from '../../incidents/parts';
import { formatTime } from '../../incidents/time';
import { timelineLine } from '../../incidents/timeline';

/**
 * Incidents in an interface. Both read the incident itself by its number, so what the reader sees is
 * the incident as it is now, not as the model last saw it.
 */

function Frame({ children, live = true }: { children: ReactNode; live?: boolean }) {
  const { t } = useTranslation('assistant');
  return (
    <div className="flex min-w-0 flex-col gap-2.5 rounded-xl border border-panel-2 bg-bg/45 px-3 py-2.5">
      {live && <span className="self-start rounded-full bg-ok-soft px-1.5 text-[10px] font-medium leading-4 text-ok">{t('a2ui.live')}</span>}
      {children}
    </div>
  );
}

function Missing({ id, error }: { id: number; error?: string }) {
  const { t } = useTranslation('assistant');
  return <p className="m-0 py-3 text-center text-xs text-dim">{error ? t('a2ui.incidentFailed', { id, error }) : t('a2ui.incidentMissing', { id })}</p>;
}

/** One incident at a glance: severity, title, status, and what it touches. */
export function IncidentCardView({ incident: id }: { incident: number }) {
  const { t } = useTranslation('assistant');
  const { t: tIncidents } = useTranslation('incidents');
  const detail = useIncident(String(id));
  if (detail.isPending) return <Frame><SkeletonRows rows={2} /></Frame>;
  if (detail.isError || !detail.data) return <Frame><Missing id={id} error={detail.error?.message} /></Frame>;
  const incident = detail.data.incident;
  const facts: [string, string][] = [
    [t('a2ui.incident.service'), incident.service || incident.object || '—'],
    [t('a2ui.incident.duration'), formatDuration(incidentDuration(incident))],
    [t('a2ui.incident.alerts'), String(incident.firing_count || incident.alert_count)],
    [t('a2ui.incident.assignee'), assigneeName(incident) || '—'],
  ];
  return (
    <Frame>
      <div className="flex items-start gap-2.5">
        <span className={`mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-lg ${incident.status === 'firing' ? 'bg-bad-soft text-bad' : 'bg-panel-2 text-muted'}`}>
          <Siren size={16} aria-hidden />
        </span>
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-1.5">
            <SeverityBadge severity={incident.severity} />
            <IncidentStatusPill status={incident.status} incident={incident} />
            <span className="text-xs text-dim">#{incident.id}</span>
          </div>
          <Link to={`/incidents/${incident.id}`} className="text-sm font-semibold leading-5 text-fg hover:text-accent-text hover:underline">
            {incidentTitle(incident, tIncidents)}
          </Link>
        </div>
      </div>
      <dl className="m-0 grid grid-cols-2 gap-x-4 gap-y-1.5 sm:grid-cols-4">
        {facts.map(([label, value]) => (
          <div key={label} className="flex min-w-0 flex-col">
            <dt className="text-[11px] text-dim">{label}</dt>
            <dd className="m-0 truncate text-[13px] font-medium tabular-nums text-fg" title={value}>{value}</dd>
          </div>
        ))}
      </dl>
    </Frame>
  );
}

export type TimelineTone = 'good' | 'warn' | 'bad' | 'neutral' | 'info';

export interface TimelineItem {
  time: string;
  title: string;
  detail?: string;
  tone?: TimelineTone;
}

const toneDot: Record<TimelineTone, string> = {
  good: 'bg-ok',
  warn: 'bg-warn',
  bad: 'bg-bad',
  info: 'bg-info',
  neutral: 'bg-line-strong',
};

const kindIcon: Record<TimelineEntry['kind'], typeof Siren> = { alert: Siren, human: User, system: Wrench, ai: Bot };
const kindTone: Record<TimelineEntry['kind'], TimelineTone> = { alert: 'bad', human: 'info', system: 'neutral', ai: 'info' };

/** A row of a timeline: time on the left, a dot on the rail, the event on the right. */
function Rows({ rows }: { rows: { key: string | number; time: string; title: string; detail?: string; tone: TimelineTone; icon?: typeof Siren }[] }) {
  return (
    <ol className="m-0 flex list-none flex-col p-0">
      {rows.map((row, index) => (
        <li key={row.key} className="relative grid grid-cols-[3.25rem_1rem_1fr] gap-x-2 pb-3 last:pb-0">
          <time className="pt-px text-right font-mono text-[11px] leading-5 tabular-nums text-dim">{row.time}</time>
          <span className="relative flex justify-center">
            {index < rows.length - 1 && <span className="absolute bottom-[-0.75rem] top-5 w-px bg-line" aria-hidden />}
            <span className={`mt-[7px] size-2 rounded-full ring-4 ring-panel ${toneDot[row.tone]}`} aria-hidden />
          </span>
          <div className="flex min-w-0 flex-col gap-0.5">
            <span className="flex items-start gap-1.5 text-[13px] leading-5 text-fg">
              {row.icon && <row.icon size={13} aria-hidden className="mt-[3px] shrink-0 text-dim" />}
              <span className="min-w-0 break-words">{row.title}</span>
            </span>
            {row.detail && <span className="text-xs leading-4 text-dim">{row.detail}</span>}
          </div>
        </li>
      ))}
    </ol>
  );
}

/** An incident's history as the console recorded it, newest last. */
function IncidentTimeline({ id, limit }: { id: number; limit: number }) {
  const { t } = useTranslation('incidents');
  const timezone = useTimezone();
  const detail = useIncident(String(id));
  if (detail.isPending) return <SkeletonRows rows={3} />;
  if (detail.isError || !detail.data) return <Missing id={id} error={detail.error?.message} />;
  const entries = [...detail.data.timeline].sort((a, b) => Date.parse(a.at) - Date.parse(b.at)).slice(-limit);
  return <Rows rows={entries.map(e => ({ key: e.id, time: formatTime(e.at, timezone), title: timelineLine(e, t), tone: kindTone[e.kind], icon: kindIcon[e.kind] }))} />;
}

export interface TimelineProps {
  title?: string;
  incident?: number;
  limit?: number;
  items?: TimelineItem[];
}

/** What happened, in order: an incident's own history, or events the model found and lists. */
export function TimelineView({ title, incident, limit, items }: TimelineProps) {
  return (
    <Frame live={!!incident}>
      {title && <span className="text-xs font-medium text-muted">{title}</span>}
      {incident ? (
        <IncidentTimeline id={incident} limit={limit ?? 12} />
      ) : (
        <Rows rows={(items ?? []).map((item, index) => ({ key: index, time: item.time, title: item.title, detail: item.detail, tone: item.tone ?? 'neutral' }))} />
      )}
    </Frame>
  );
}
