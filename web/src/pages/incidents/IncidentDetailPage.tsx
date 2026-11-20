import { ChevronLeft, Network } from 'lucide-react';
import { useMemo, useState, type ReactElement, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useParams, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { usePageSubject, type PageSubject } from '../../lib/assistantDock';
import { formatAgo } from '../../lib/format';
import { useMe } from '../../lib/session';
import { AskAssistant, Button, buttonClass, EmptyState, Labels, Panel, StatusPill, Tabs, TabsContent, TabsList, TabsTrigger, Tooltip, type Tone } from '../../ui';
import { ReportPanel } from '../investigate/ReportPanel';
import { usePostmortemStatuses, usePostmortemView } from '../postmortem/api';
import { PostmortemBadge } from '../postmortem/parts';
import { PostmortemPanel } from '../postmortem/PostmortemPanel';
import { AlertsPanel, IncidentBrief } from './AlertList';
import { SilenceButton } from '../silences/SilenceButton';
import { alertSeed } from '../silences/SilenceDialog';
import { useIncident, useIncidentAction, type AlertRoute, type Incident, type IncidentActionInput, type TimelineEntry } from './api';
import { FlappingBadge, GroupPanel, JoinGroup } from './group';
import { assigneeName, incidentTitle, IncidentStatusPill, SeverityBadge } from './parts';
import { formatTime, useTimezone } from './time';
import { timelineLine } from './timeline';

const kindTone: Record<TimelineEntry['kind'], Tone> = { alert: 'bad', human: 'neutral', system: 'neutral', ai: 'accent' };

function KindChip({ kind }: { kind: TimelineEntry['kind'] }) {
  const { t } = useTranslation('incidents');
  return <StatusPill tone={kindTone[kind]}>{t(`detail.kind.${kind}`)}</StatusPill>;
}

/** The labels an alert group key is made of when it is a JSON object of strings (Alertmanager's); null for any other key. */
function groupLabels(groupKey: string): Record<string, string> | null {
  try {
    const value: unknown = JSON.parse(groupKey);
    if (value && typeof value === 'object' && !Array.isArray(value) && Object.values(value).every(item => typeof item === 'string')) return value as Record<string, string>;
  } catch { /* not JSON: shown as it is */ }
  return null;
}

/** The rule and scope/object pairs of Picus's own `obj:[...]` identity key; null for any other key. */
function identityParts(groupKey: string): string[] | null {
  if (!groupKey.startsWith('obj:')) return null;
  try {
    const value: unknown = JSON.parse(groupKey.slice(4));
    if (Array.isArray(value) && value.length > 0 && value.every(item => typeof item === 'string')) return value;
  } catch { /* shown as it is */ }
  return null;
}

function GroupKey({ value }: { value: string }) {
  const labels = groupLabels(value);
  if (labels) return <Labels labels={labels} />;
  const parts = identityParts(value);
  if (parts) {
    return (
      <span className="flex flex-wrap gap-1">
        {parts.map((part, index) => {
          const eq = part.indexOf('=');
          return (
            <span key={`${index}:${part}`} className="max-w-full truncate rounded bg-panel-2 px-1.5 font-mono text-[11.5px] leading-5 text-code-fg" title={part}>
              {eq > 0 ? <>{part.slice(0, eq)}<span className="text-dim">=</span>{part.slice(eq + 1)}</> : part}
            </span>
          );
        })}
      </span>
    );
  }
  return <span className="font-mono text-xs leading-5 [overflow-wrap:anywhere]">{value}</span>;
}

function BackLink() {
  const { t } = useTranslation('incidents');
  return (
    <Link to="/incidents" className="motion-fast inline-flex items-center gap-1 text-[13px] text-muted transition-colors hover:text-fg">
      <ChevronLeft size={14} aria-hidden />{t('detail.back')}
    </Link>
  );
}

/**
 * Where an alert Picus detected itself stands with Alertmanager, shown only while it says something:
 * held for routing, held by a silence or inhibition, or raised without Alertmanager.
 */
function RouteBadge({ route }: { route: AlertRoute }) {
  const { t } = useTranslation('incidents');
  if (route.state === 'routed' || route.state === 'dropped') return null;
  const tone: Tone = route.state === 'direct' ? 'warn' : 'neutral';
  const tip = route.state === 'direct'
    ? t(`detail.timeline.direct.${route.reason}`, { defaultValue: route.reason })
    : route.state === 'suppressed' ? t('detail.route.suppressedTip', { count: route.suppressed_by.length })
      : route.state === 'muted' ? t('detail.route.mutedTip', { intervals: route.suppressed_by.join(', ') }) : t('detail.route.pendingTip');
  return (
    <Tooltip content={route.push_error ? `${tip} · ${route.push_error}` : tip}>
      <span tabIndex={0} className="inline-flex rounded-full outline-offset-2"><StatusPill tone={tone}>{t(`detail.route.${route.state}`)}</StatusPill></span>
    </Tooltip>
  );
}

/** A disabled button shows no tooltip of its own, so the reason hangs on a focusable wrapper. */
function WithReason({ reason, children }: { reason: string | null; children: ReactElement }) {
  if (!reason) return children;
  return <Tooltip content={reason}><span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">{children}</span></Tooltip>;
}

/** The actions a person can take on an incident; each is enabled only where its state allows it. */
function Actions({ incident }: { incident: Incident }) {
  const { t } = useTranslation('incidents');
  const me = useMe();
  const action = useIncidentAction(String(incident.id));
  const [confirmingClose, setConfirmingClose] = useState(false);
  const [confirmingTakeover, setConfirmingTakeover] = useState(false);
  const canOperate = me.data?.role === 'admin' || me.data?.role === 'operator';
  const run = (input: IncidentActionInput) => action.mutate(input, { onSuccess: () => { setConfirmingClose(false); setConfirmingTakeover(false); } });

  // Taking an incident from someone else needs a confirmation; the server refuses it otherwise.
  const mine = !!incident.assignee && me.data?.username === incident.assignee;
  const takeover = !!incident.assignee && !mine;
  const closed = incident.status === 'closed';
  const ackReason = closed ? t('actions.reason.closed') : mine && incident.status !== 'firing' ? t('actions.reason.alreadyMine') : null;
  const closedReason = closed ? t('actions.reason.closed') : null;
  const resolvedReason = closedReason ?? (incident.status === 'resolved' ? t('actions.reason.alreadyResolved') : null);
  const reasonFor = (stateReason: string | null) => (canOperate ? stateReason : t('actions.reason.forbidden'));
  const disabled = (reason: string | null) => !!reason || action.isPending;
  const ack = reasonFor(ackReason);
  const resolve = reasonFor(resolvedReason);
  const close = reasonFor(closedReason);

  return (
    <div className="flex flex-wrap items-center gap-2">
      {confirmingTakeover ? (
        <span className="ui-reveal inline-flex flex-wrap items-center gap-2 text-[13px]">
          <span className="text-muted">{t('actions.takeoverPrompt', { name: assigneeName(incident) })}</span>
          <Button size="sm" disabled={action.isPending} onClick={() => run({ action: 'acknowledge', takeover: true })}>{t('actions.confirmTakeover')}</Button>
          <Button size="sm" variant="ghost" onClick={() => setConfirmingTakeover(false)}>{t('actions.cancel')}</Button>
        </span>
      ) : (
        <WithReason reason={ack}>
          <Button size="sm" disabled={disabled(ack)} onClick={() => (takeover ? setConfirmingTakeover(true) : run({ action: 'acknowledge' }))}>{takeover ? t('actions.takeover') : t('actions.acknowledge')}</Button>
        </WithReason>
      )}
      <WithReason reason={resolve}>
        <Button size="sm" variant="success" disabled={disabled(resolve)} onClick={() => run({ action: 'resolve' })}>{t('actions.resolve')}</Button>
      </WithReason>
      {confirmingClose ? (
        <span className="ui-reveal inline-flex flex-wrap items-center gap-2 text-[13px]">
          <span className="text-muted">{t('actions.closePrompt')}</span>
          <Button size="sm" variant="danger" disabled={action.isPending} onClick={() => run({ action: 'close' })}>{t('actions.confirmClose')}</Button>
          <Button size="sm" variant="ghost" onClick={() => setConfirmingClose(false)}>{t('actions.cancel')}</Button>
        </span>
      ) : (
        <WithReason reason={close}>
          <Button size="sm" disabled={disabled(close)} onClick={() => setConfirmingClose(true)}>{t('actions.close')}</Button>
        </WithReason>
      )}
      {action.isError && <p role="alert" className="basis-full text-[13px] text-bad">{action.error.message}</p>}
    </div>
  );
}

export function IncidentDetailPage() {
  const { t } = useTranslation('incidents');
  const { id = '' } = useParams();
  const [params] = useSearchParams();
  const rawReport = Number(params.get('report'));
  const reportId = Number.isSafeInteger(rawReport) && rawReport > 0 ? rawReport : null;
  const detail = useIncident(id);
  const timezone = useTimezone();
  const incidentData = detail.data?.incident;
  // The window runs from half an hour before the incident to its end (or now while it is open).
  const subject = useMemo<PageSubject | null>(() => {
    if (!incidentData) return null;
    const started = Date.parse(incidentData.started_at);
    const ended = Date.parse(incidentData.resolved_at ?? incidentData.closed_at ?? '') || Date.now();
    const range = Number.isNaN(started) ? undefined : { from: new Date(started - 30 * 60_000).toISOString(), to: new Date(Math.max(ended, started)).toISOString() };
    return { kind: 'incident', id: String(incidentData.id), name: incidentTitle(incidentData, t), range };
  }, [incidentData, t]);
  usePageSubject(subject);

  if (detail.isPending) {
    return (
      <div role="status" aria-label={t('detail.loading')} className="flex flex-col gap-3 px-4 py-5 md:px-7">
        <div className="ui-skeleton h-6 w-72 max-w-full rounded-md" />
        <div className="ui-skeleton h-4 w-96 max-w-full rounded-md" />
        <div className="ui-skeleton h-40 rounded-[10px]" />
      </div>
    );
  }
  if (detail.isError) {
    const missing = detail.error instanceof ApiError && detail.error.status === 404;
    return (
      <div className="flex flex-col gap-3 px-4 py-5 md:px-7">
        <BackLink />
        <Panel>
          {missing
            ? <EmptyState title={t('detail.notFound')} />
            : <EmptyState tone="bad" title={t('detail.failed')} action={<Button size="sm" onClick={() => void detail.refetch()}>{t('detail.retry')}</Button>}>{detail.error.message}</EmptyState>}
        </Panel>
      </div>
    );
  }

  const { incident, timeline, group } = detail.data;
  const alerts = detail.data.alerts ?? [];
  const self = group?.members.find(member => member.id === incident.id);
  const labels = Object.entries(incident.labels ?? {}).sort(([a], [b]) => a.localeCompare(b));
  const times = timeline.map(entry => formatTime(entry.at, timezone));
  const timeWidth = times.some(time => time.length > 5) ? 'w-[84px]' : 'w-11';

  return (
    <div>
      <header className="flex flex-col gap-2 border-b border-panel-2 px-4 py-4 md:px-7">
        <div><BackLink /></div>
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2.5">
          <h1 className="min-w-0 flex-[1_1_280px] text-xl font-semibold leading-7">{incidentTitle(incident, t)}</h1>
          <div className="flex flex-wrap items-start gap-2">
            <Actions key={incident.id} incident={incident} />
            <JoinGroup incident={incident} group={group} />
            <SilenceButton seed={alertSeed(detail.data.alert_route?.labels ?? incident.labels ?? {})} subject={incidentTitle(incident, t)} />
            {subject && <AskAssistant variant="button" subject={subject} />}
            <Link to={`/topology?incident=${incident.id}`} className={buttonClass({ size: 'sm' })}>
              <Network size={14} aria-hidden />{t('detail.topology')}
            </Link>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2 text-xs leading-5">
          <SeverityBadge severity={incident.severity} />
          <IncidentStatusPill status={incident.status} />
          <span className="text-muted">#{incident.id}</span>
          {self && <FlappingBadge member={self} />}
          {detail.data.alert_route && <RouteBadge route={detail.data.alert_route} />}
          {incident.object
            ? <span className="font-mono text-xs text-muted">{incident.rule} · {incident.object}</span>
            : incident.group_key && <span className="min-w-0 max-w-full"><GroupKey value={incident.group_key} /></span>}
        </div>
        <div className="flex flex-wrap gap-x-5 gap-y-1 text-[13px] text-muted">
          <span>{t('detail.service')} <span className="font-mono text-xs text-fg">{incident.service || '—'}</span></span>
          <span>{t('detail.started')} {formatTime(incident.started_at, timezone)}</span>
          <span>{t('detail.lastSeen')} {formatAgo(incident.last_seen_at)}</span>
          <span>{t('detail.alerts', { count: incident.alert_count, firing: incident.firing_count })}</span>
          <span>{t('detail.assignee')} {assigneeName(incident) ? <span className="text-fg">{assigneeName(incident)}</span> : t('unassigned')}</span>
        </div>
        <IncidentBrief incident={incident} alerts={alerts} />
      </header>

      <Sections incident={incident}>
        <GroupPanel incident={incident} group={group} />
        <ReportPanel incidentId={incident.id} reportId={reportId} />
        <div className="flex flex-wrap items-start gap-4">
          <Panel title={<>{t('detail.timeline.title')} <span className="font-normal text-dim">· {t('detail.timeline.count', { count: timeline.length })}</span></>} className="min-w-0 flex-[999_1_520px]">
            <ul className="text-[13px] leading-5">
              {timeline.map((entry, index) => (
                <li key={entry.id} className="flex gap-3 border-t border-panel-2 px-4 py-2.5 first:border-t-0">
                  <time dateTime={entry.at} className={`${timeWidth} shrink-0 tabular-nums text-dim`}>{times[index]}</time>
                  <span className="self-start"><KindChip kind={entry.kind} /></span>
                  <span className="min-w-0 flex-1 break-words">{entry.kind === 'human' && entry.actor && <span className="font-medium">{entry.actor} </span>}{timelineLine(entry, t)}</span>
                </li>
              ))}
            </ul>
          </Panel>
          <div className="flex min-w-0 flex-[1_1_320px] flex-col gap-4">
            <AlertsPanel incident={incident} alerts={alerts} />
            <Panel title={t('detail.labels.title')}>
              <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-5 gap-y-1.5 px-4 py-3 text-[13px]">
                <dt className="text-muted">{t('detail.labels.groupKey')}</dt>
                <dd className="min-w-0"><GroupKey value={incident.group_key} /></dd>
                {labels.map(([key, value]) => (
                  <div key={key} className="contents">
                    <dt className="font-mono text-xs leading-5 text-muted">{key}</dt>
                    <dd className="font-mono text-xs leading-5 [overflow-wrap:anywhere]">{value}</dd>
                  </div>
                ))}
              </dl>
            </Panel>
          </div>
        </div>
      </Sections>
    </div>
  );
}

const postmortemTab = 'postmortem';

/**
 * The page body. Once the incident is over (or already has a postmortem) it splits into the
 * overview and the postmortem, with `?tab=postmortem` opening the second directly. The postmortem
 * stays mounted while hidden, so unsaved edits survive a look back at the overview.
 */
function Sections({ incident, children }: { incident: Incident; children: ReactNode }) {
  const { t } = useTranslation('postmortem');
  const [params, setParams] = useSearchParams();
  const over = incident.status === 'resolved' || incident.status === 'closed';
  // An open incident is asked about only if it has a postmortem (a reopened one); a finished one always is.
  const marks = usePostmortemStatuses(over ? [] : [incident.id]);
  const existing = over || marks.data?.has(incident.id) === true;
  const view = usePostmortemView(incident.id, existing);
  const status = view.data?.postmortem?.status ?? marks.data?.get(incident.id);
  const available = over || existing;
  const tab = available && params.get('tab') === postmortemTab ? postmortemTab : 'overview';

  if (!available) return <div className="flex flex-col gap-4 px-4 pb-7 pt-5 md:px-7">{children}</div>;
  const select = (value: string) => {
    const next = new URLSearchParams(params);
    if (value === postmortemTab) next.set('tab', value);
    else next.delete('tab');
    setParams(next, { replace: true });
  };
  return (
    <Tabs value={tab} onValueChange={select} className="px-4 pb-7 pt-2 md:px-7">
      <TabsList>
        <TabsTrigger value="overview">{t('tabs.overview')}</TabsTrigger>
        <TabsTrigger value={postmortemTab}>{t('tabs.postmortem')}{status && <PostmortemBadge status={status} />}</TabsTrigger>
      </TabsList>
      <TabsContent value="overview" className="page-enter flex flex-col gap-4">{children}</TabsContent>
      <TabsContent value={postmortemTab} forceMount className="page-enter data-[state=inactive]:hidden">
        <PostmortemPanel incidentId={incident.id} />
      </TabsContent>
    </Tabs>
  );
}
