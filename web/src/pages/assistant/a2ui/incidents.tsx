import { ArrowUpRight, Bot, Siren, User, Wrench } from 'lucide-react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatDuration } from '../../../lib/format';
import { useTimezone } from '../../../lib/session';
import { SkeletonRows } from '../../../ui/SkeletonRows';
import { useIncident, type TimelineEntry } from '../../incidents/api';
import { assigneeName, incidentDuration, incidentTitle, IncidentStatusPill, SeverityBadge } from '../../incidents/parts';
import { formatTime } from '../../incidents/time';
import { figureTarget, useFigureRows } from './figureTarget';
import { timelineOrder } from './timelineOrder';
import { useFigureSelection } from './useFigureSelection';
import { timelineLine } from '../../incidents/timeline';

/**
 * Incidents in an interface. Both read the incident itself by its number, so what the reader sees is
 * the incident as it is now, not as the model last saw it.
 */

function Frame({ children, live, title, choice, list }: {
  children: ReactNode; live?: boolean; title?: string;
  choice?: ReturnType<typeof useFigureSelection>;
  list?: ReturnType<typeof useFigureRows>;
}) {
  const { t } = useTranslation('assistant');
  return (
    <div {...(choice && figureTarget(choice, undefined, true))} {...list?.frame} className="@container flex min-w-0 flex-col gap-2.5 rounded-xl border border-panel-2 bg-bg/45 px-3 py-2.5">
      {(title || live) && (
        <div className="flex items-center gap-2">
          {title && <span className="min-w-0 text-[13px] font-medium text-fg">{title}</span>}
          {live && <span className="shrink-0 rounded-full bg-ok-soft px-1.5 text-[11px] font-medium leading-4 text-ok">{t('a2ui.live')}</span>}
        </div>
      )}
      {children}
      {live && choice?.enabled && <span className="text-xs text-dim">{t('a2ui.figure.liveReference')}</span>}
    </div>
  );
}

function Missing({ id, error }: { id: number; error?: string }) {
  const { t } = useTranslation('assistant');
  return <p className="m-0 py-3 text-center text-xs text-dim">{error ? t('a2ui.incidentFailed', { id, error }) : t('a2ui.incidentMissing', { id })}</p>;
}

/** One incident at a glance: severity, title, status, and what it touches. */
export function IncidentCardView({ componentId = '', incident: id }: { componentId?: string; incident: number }) {
  const { t } = useTranslation('assistant');
  const { t: tIncidents } = useTranslation('incidents');
  const choice = useFigureSelection(componentId, t('a2ui.figure.incident', { id }) + ' · ' + t('a2ui.figure.liveReference'));
  const detail = useIncident(String(id));
  if (detail.isPending) return <Frame><SkeletonRows rows={2} /></Frame>;
  if (detail.isError || !detail.data) return <Frame><Missing id={id} error={detail.error?.message} /></Frame>;
  const incident = detail.data.incident;
  const facts: [string, string][] = [
    [t('a2ui.incident.service'), incident.service || incident.object || '—'],
    [t('a2ui.incident.duration'), formatDuration(incidentDuration(incident))],
    [t('a2ui.incident.alerts'), String(incident.alert_count)],
    [t('a2ui.incident.assignee'), assigneeName(incident) || '—'],
  ];
  return (
    <Frame live choice={choice}>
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
          <Link to={`/incidents/${incident.id}`} className="flex items-start justify-between gap-2 rounded-sm text-sm font-semibold leading-5 text-fg hover:text-accent-text hover:underline focus-visible:text-accent-text">
            <span className="min-w-0">{incidentTitle(incident, tIncidents)}</span>
            <ArrowUpRight size={15} aria-hidden className="mt-0.5 shrink-0 text-accent-fg" />
          </Link>
        </div>
      </div>
      <dl className="m-0 grid grid-cols-2 gap-x-4 gap-y-1.5 @min-[30rem]:grid-cols-4">
        {facts.map(([label, value]) => (
          <div key={label} className="flex min-w-0 flex-col">
            <dt className="text-xs text-muted">{label}</dt>
            <dd className="m-0 text-[13px] font-medium tabular-nums text-fg">{value}</dd>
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
function Rows({ rows, list }: { list?: ReturnType<typeof useFigureRows>; rows: { key: number; time: string; title: string; detail?: string; tone: TimelineTone; icon?: typeof Siren }[] }) {
  const backwardsClock = list && rows.some(({ time }, i) => i > 0 && /^\d\d:\d\d(:\d\d)?$/.test(time) && time < rows[i - 1].time);
  return (
    <ol className="m-0 grid list-none grid-cols-[fit-content(7rem)_1rem_minmax(0,1fr)] gap-x-2 p-0">
      {rows.map((row, index) => (
        <li key={row.key} {...list?.row(row.key)} className="relative col-span-full grid grid-cols-subgrid pb-3 last:pb-0">
          <time className="text-right text-xs leading-5 tabular-nums text-muted [overflow-wrap:anywhere]">{row.time}</time>
          <span className="relative flex justify-center">
            {!backwardsClock && index < rows.length - 1 && <span className="absolute bottom-[-0.75rem] top-5 w-px bg-line" aria-hidden />}
            <span className={`mt-[7px] size-2 rounded-full ring-4 ring-panel ${toneDot[row.tone]}`} aria-hidden />
          </span>
          <div className="flex min-w-0 flex-col gap-0.5">
            <span className="flex items-start gap-1.5 text-[13px] leading-5 text-fg">
              {row.icon && <row.icon size={13} aria-hidden className="mt-[3px] shrink-0 text-dim" />}
              <span className="min-w-0 break-words">{row.title}</span>
            </span>
            {row.detail && <span className="text-xs leading-5 text-muted">{row.detail}</span>}
          </div>
        </li>
      ))}
    </ol>
  );
}

/** An incident's history as the console recorded it, newest last. */
function IncidentTimeline({ componentId, id, limit, title }: { componentId: string; id: number; limit: number; title?: string }) {
  const { t } = useTranslation('incidents');
  const { t: assistant } = useTranslation('assistant');
  const label = title || assistant('a2ui.figure.timeline') + ' #' + id;
  const choice = useFigureSelection(componentId, label + ' · ' + assistant('a2ui.figure.liveReference'));
  const timezone = useTimezone();
  const detail = useIncident(String(id));
  if (detail.isPending) return <Frame title={title}><SkeletonRows rows={3} /></Frame>;
  if (detail.isError || !detail.data) return <Frame title={title}><Missing id={id} error={detail.error?.message} /></Frame>;
  const entries = [...detail.data.timeline].sort((a, b) => Date.parse(a.at) - Date.parse(b.at)).slice(-limit);
  return (
    <Frame live title={title} choice={choice}>
      {entries.length === 0 && <span className="text-xs text-dim">{t('detail.timeline.empty')}</span>}
      {entries.length < detail.data.timeline.length && (
        <span className="text-xs text-dim">{t('assistant:steps.truncated')} · {entries.length} / {detail.data.timeline.length}</span>
      )}
      <Rows rows={entries.map(e => ({ key: e.id, time: formatTime(e.at, timezone), title: timelineLine(e, t), tone: kindTone[e.kind], icon: kindIcon[e.kind] }))} />
    </Frame>
  );
}

export interface TimelineProps {
  componentId?: string;
  title?: string;
  incident?: number;
  limit?: number;
  items?: TimelineItem[];
}

/** What happened, in order: an incident's own history, or events the model found and lists. */
export function TimelineView({ componentId = '', title, incident, limit, items = [] }: TimelineProps) {
  const { t } = useTranslation('assistant');
  const order = timelineOrder(items);
  const list = useFigureRows(incident ? '' : componentId, title || t('a2ui.figure.timeline'), 'items', order);
  if (incident) return <IncidentTimeline componentId={componentId} id={incident} limit={limit ?? 12} title={title} />;
  return (
    <Frame title={title} list={list}>
      <Rows list={list} rows={order.map(index => ({ ...items[index], key: index, tone: items[index].tone ?? 'neutral' }))} />
    </Frame>
  );
}
