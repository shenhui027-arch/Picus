import { DetailHeader, Disclosure, Timeline, TimelineItem } from '../../../packages/ui/src/detail';
import { Bell, BellOff, BookOpen, Box, Check, ChevronLeft, Clock3, Copy, FileSearch, GitMerge, History, MoreHorizontal, Network, Sparkles, UserRound } from 'lucide-react';
import { Suspense, useEffect, useMemo, useRef, useState, type ReactElement, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { lazyRetry } from '../../app/ErrorBoundary';
import { copyToClipboard } from '../../lib/clipboard';
import { Link, useLocation, useNavigate, useParams, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { usePageSubject, type PageSubject } from '../../lib/assistantDock';
import { formatAgo, formatDateTime, formatDuration } from '../../lib/format';
import { useCanOperate, useMe, useTimezone } from '../../lib/session';
import {
  AskAssistant,
  Button,
  ConfirmDialog,
  Dialog,
  DialogContent,
  DialogFooter,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
  EmptyState,
  Field,
  Labels,
  Panel,
  SkeletonRows,
  StatusPill,
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
  Textarea,
  Tooltip,
  toast,
  type Tone,
} from '../../ui';
import { cx } from '../../ui/cx';
import { useAssetReturn } from '../devices/AssetReturn';
import { ReportPanel } from '../investigate/ReportPanel';
import { useReviewReturn } from '../postmortem/ReviewReturn';
import { usePostmortemStatuses, usePostmortemView } from '../postmortem/api';
import { PostmortemBadge } from '../postmortem/PostmortemBadge';
import { incidentTopologyHref } from '../telemetry/links';
import { useSilences } from '../silences/api';
import { alertSeed, SilenceDialog } from '../silences/SilenceDialog';
import { AlertsPanel } from './AlertList';
import { useIncidentReports } from '../investigate/api';
import { runbooksOf } from './annotations';
import {
  takeoverInput,
  useIncident,
  useIncidentAction,
  type AlertRoute,
  type Incident,
  type IncidentActionInput,
  type IncidentAlert,
  type IncidentGroup,
  type TimelineEntry,
} from './api';
import { FlappingBadge, GroupPanel, MoveGroupDialog } from './group';
import { GroupImpact, impactEntries } from './Impact';
import { isHomeOrigin, useIncidentOrigin } from './origin';
import { assigneeName, incidentDuration, incidentTitle, IncidentStatusPill, SeverityBadge } from './parts';
import { formatTime } from './time';
import { timelineLine } from './timeline';
import './incidents.css';

const IncidentHistory = lazyRetry(async () => ({ default: (await import('../postmortem/ReviewHistory')).IncidentHistory }));

const kindIcon = { alert: Bell, human: UserRound, system: History, ai: Sparkles };

function Activity({ entries }: { entries: TimelineEntry[] }) {
  const { t } = useTranslation('incidents');
  const timezone = useTimezone();
  return (
    <Panel actions={<History size={15} aria-hidden className="text-muted" />} title={<>{t('detail.timeline.title')} <span className="incident-count">{entries.length}</span></>}>
      {entries.length === 0 ? <p className="incident-empty">{t('detail.timeline.empty')}</p> : (
        <Timeline className="incident-history">
          {entries.map(entry => {
            const Icon = kindIcon[entry.kind];
            const kind = t(`detail.kind.${entry.kind}`);
            return (
              <TimelineItem
                key={entry.id}
                data-kind={entry.kind}
                icon={<Icon size={15} />}
                time={(
                  <Tooltip content={formatDateTime(entry.at, timezone)}>
                    <time dateTime={entry.at} tabIndex={0}>{formatTime(entry.at, timezone)}</time>
                  </Tooltip>
                )}
              >
                <span className="sr-only">{kind} </span>
                {entry.kind === 'human' && entry.actor && <strong className="font-semibold text-fg">{entry.actor} </strong>}
                <span className="whitespace-pre-line">{timelineLine(entry, t)}</span>
              </TimelineItem>
            );
          })}
        </Timeline>
      )}
    </Panel>
  );
}

function groupLabels(groupKey: string): Record<string, string> | null {
  try {
    const value: unknown = JSON.parse(groupKey);
    if (value && typeof value === 'object' && !Array.isArray(value) && Object.values(value).every(item => typeof item === 'string')) return value as Record<string, string>;
  } catch { /* not JSON: shown as it is */ }
  return null;
}

function identityParts(groupKey: string): string[] | null {
  if (!groupKey.startsWith('obj:')) return null;
  try {
    const value: unknown = JSON.parse(groupKey.slice(4));
    if (Array.isArray(value) && value.length > 0 && value.every(item => typeof item === 'string')) return value;
  } catch { /* shown as it is */ }
  return null;
}

function GroupKey({ value, compact = false }: { value: string; compact?: boolean }) {
  const { t } = useTranslation('incidents');
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<number>(undefined);
  useEffect(() => () => window.clearTimeout(timerRef.current), []);

  if (compact) {
    const copy = async () => {
      if (!await copyToClipboard(value)) {
        toast({ title: t('common:copyFailed'), tone: 'bad' });
        return;
      }
      setCopied(true);
      window.clearTimeout(timerRef.current);
      timerRef.current = window.setTimeout(() => setCopied(false), 1500);
    };
    return (
      <Tooltip content={copied ? t('detail.labels.copied') : value}>
        <button
          type="button"
          onClick={copy}
          aria-label={t('detail.labels.copyGroupKey')}
          className="motion-fast inline-flex max-w-full items-center gap-1.5 rounded bg-panel-2 px-1.5 py-0.5 font-mono text-xs text-code-fg transition-colors hover:bg-panel-2/80"
        >
          <span className="min-w-0 truncate">{value}</span>
          {copied ? <Check size={11} aria-hidden className="shrink-0 text-ok" /> : <Copy size={11} aria-hidden className="shrink-0 text-dim" />}
        </button>
      </Tooltip>
    );
  }

  const labels = groupLabels(value);
  if (labels) return <Labels labels={labels} />;
  const parts = identityParts(value);
  if (parts) {
    return (
      <span className="flex flex-wrap gap-1">
        {parts.map((part, index) => {
          const eq = part.indexOf('=');
          return (
            <Tooltip key={`${index}:${part}`} content={part}>
              <span className="max-w-full truncate rounded bg-panel-2 px-1.5 font-mono text-xs leading-5 text-code-fg">
                {eq > 0 ? <>{part.slice(0, eq)}<span className="text-dim">=</span>{part.slice(eq + 1)}</> : part}
              </span>
            </Tooltip>
          );
        })}
      </span>
    );
  }
  return <span className="font-mono text-xs leading-5 [overflow-wrap:anywhere]">{value}</span>;
}

function BackLink() {
  const { t } = useTranslation('incidents');
  const origin = useIncidentOrigin();
  const back = useAssetReturn();
  const review = useReviewReturn();
  if (back) return back;
  if (review) return review;
  const view = origin && new URLSearchParams(origin.from.split('?')[1]).get('view');
  return (
    <Link to={origin?.from ?? '/incidents'} className="motion-fast inline-flex items-center gap-1 text-[13px] text-muted transition-colors hover:text-fg">
      <ChevronLeft size={14} aria-hidden />{origin && isHomeOrigin(origin.from) ? t('common:nav.home') : t(view === 'alerts' ? 'detail.backAlerts' : view === 'actions' ? 'detail.backActions' : 'detail.back')}
    </Link>
  );
}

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

function WithReason({ reason, children }: { reason: string | null; children: ReactElement }) {
  if (!reason) return children;
  return <Tooltip content={reason}><span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">{children}</span></Tooltip>;
}

/** The alerts' runbooks as small links; they sit at the end of the header's facts line. */
function RunbookLinks({ alerts }: { alerts: IncidentAlert[] }) {
  const { t } = useTranslation('incidents');
  const runbooks = runbooksOf(alerts);
  return (
    <>
      {runbooks.map(item => (
        <Tooltip key={item.url} content={item.url}>
          <a
            href={item.url}
            target="_blank"
            rel="noreferrer noopener"
            className="motion-fast inline-flex max-w-full items-center gap-1 rounded-md border border-line bg-panel px-2 py-0.5 text-xs font-medium text-fg no-underline transition-colors hover:border-line-strong hover:text-accent-fg"
          >
            <BookOpen size={12} aria-hidden className="shrink-0 text-dim" />
            <span className="truncate">{runbooks.length > 1 && item.alert ? `${t('detail.runbook')} · ${item.alert}` : t('detail.runbook')}</span>
            <span className="sr-only">{t('detail.newWindow')}</span>
          </a>
        </Tooltip>
      ))}
    </>
  );
}

/** Focused header toolbar: 1 primary action + Ask Picus + "More" dropdown menu. */
function HeaderActions({
  incident,
  group,
  alertRouteLabels,
  subject,
  onInvestigationSlot,
}: {
  incident: Incident;
  group: IncidentGroup | null;
  alertRouteLabels?: Record<string, string>;
  subject: PageSubject | null;
  onInvestigationSlot: (element: HTMLDivElement | null) => void;
}) {
  const { t } = useTranslation('incidents');
  const { t: tSilence } = useTranslation('silences');
  const navigate = useNavigate();
  const [params] = useSearchParams();
  const me = useMe();
  const silences = useSilences();
  const action = useIncidentAction(String(incident.id));

  const [finishing, setFinishing] = useState<'resolve' | 'close' | null>(null);
  const [note, setNote] = useState('');
  const [takeoverFrom, setTakeoverFrom] = useState('');
  const [silenceOpen, setSilenceOpen] = useState(false);
  const [moveOpen, setMoveOpen] = useState(false);

  const canOperate = useCanOperate();
  const conflictCount = action.error instanceof ApiError && action.error.status === 409 && action.error.code === 'incidents.alerts_still_firing'
    && typeof action.error.details?.count === 'number' ? action.error.details.count : null;
  const closing = finishing === 'close';
  const firing = conflictCount ?? incident.firing_count;
  const resetFinish = () => {
    setFinishing(null);
    setNote('');
    action.reset();
  };
  const run = (input: IncidentActionInput) =>
    action.mutate(input, {
      onSuccess: () => {
        setTakeoverFrom('');
        resetFinish();
      },
      onError: error => {
        if (error instanceof ApiError && error.status === 409) setTakeoverFrom('');
      },
    });

  const mine = !!incident.assignee && me.data?.username === incident.assignee;
  const takeover = !!incident.assignee && !mine;
  const confirmation = takeover ? takeoverInput(takeoverFrom, incident.assignee) : null;
  const ownerLabel = incident.assignee_name && incident.assignee_name !== incident.assignee
    ? t('actions.ownerIdentity', { name: incident.assignee_name, username: incident.assignee })
    : incident.assignee;
  let actionError = action.isError && conflictCount === null ? action.error.message : undefined;
  // The refreshed detail can be newer than the 409, and different accounts can share a name.
  if (action.error instanceof ApiError && action.error.code === 'incidents.assigned_to_other') {
    actionError = takeover ? t('errors.assigned_to_other', { assignee_name: ownerLabel })
      : t(mine ? 'errors.already_assignee' : 'errors.assignee_cleared');
  }
  const closed = incident.status === 'closed';
  const ackReason = closed ? t('actions.reason.closed') : mine && incident.status !== 'firing' ? t('actions.reason.alreadyMine') : null;
  const closedReason = closed ? t('actions.reason.closed') : null;
  const resolvedReason = closedReason ?? (incident.status === 'resolved' ? t('actions.reason.alreadyResolved') : null);
  const reasonFor = (stateReason: string | null) => (canOperate ? stateReason : t('actions.reason.forbidden'));

  const ackDisabledReason = reasonFor(ackReason);
  const acknowledge = () => {
    if (takeover) {
      action.reset();
      setTakeoverFrom(incident.assignee);
    } else {
      run({ action: 'acknowledge' });
    }
  };
  const resolveDisabledReason = reasonFor(resolvedReason);
  const closeDisabledReason = reasonFor(closedReason);
  const finishDisabled = closing ? closeDisabledReason : resolveDisabledReason;
  const silenceDisabled = silences.data?.configured === false || !canOperate || silences.isPending;

  // Primary action: Acknowledge when firing & unassigned, Resolve when active & assigned; hidden once resolved/closed.
  const isActiveIncident = incident.status === 'firing' || incident.status === 'acknowledged';
  const primaryIsAck = incident.status === 'firing' && !incident.assignee;
  // While a root cause waits for review, confirming it is the one call to action on screen.
  const reviewPending = useIncidentReports(incident.id).data?.report?.status === 'awaiting_review' && canOperate;
  const loneIncident = canOperate && (!group || group.member_count <= 1);

  return (
    <div className="flex flex-wrap items-center gap-2">
      {isActiveIncident && (primaryIsAck ? (
        <WithReason reason={ackDisabledReason}>
          <Button
            size="sm"
            variant={reviewPending ? 'secondary' : 'primary'}
            disabled={!!ackDisabledReason || action.isPending}
            onClick={acknowledge}
          >
            <Check size={15} aria-hidden />
            {t('actions.acknowledge')}
          </Button>
        </WithReason>
      ) : (
        <WithReason reason={resolveDisabledReason}>
          <Button
            size="sm"
            variant={reviewPending ? 'secondary' : 'success'}
            disabled={!!resolveDisabledReason || action.isPending}
            onClick={() => { action.reset(); setFinishing('resolve'); }}
          >
            {t('actions.resolve')}
          </Button>
        </WithReason>
      ))}

      <Button size="sm" onClick={() => void navigate(incidentTopologyHref(incident.id, params))}>
        <Network size={14} aria-hidden />{t('detail.topology')}
      </Button>
      <div className="flex items-center empty:hidden" ref={onInvestigationSlot} />
      {subject && <AskAssistant variant="button" subject={subject} />}

      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button size="sm" variant="secondary" aria-label={t('detail.moreActions')}>
            <MoreHorizontal size={14} aria-hidden />
            <span>{t('detail.moreActions')}</span>
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent>
          {primaryIsAck ? (
            <DropdownMenuItem
              disabled={!!resolveDisabledReason || action.isPending}
              onSelect={() => { action.reset(); setFinishing('resolve'); }}
            >
              {t('actions.resolve')}
            </DropdownMenuItem>
          ) : (
            <DropdownMenuItem
              disabled={!!ackDisabledReason || action.isPending}
              onSelect={acknowledge}
            >
              {takeover ? t('actions.takeover') : t('actions.acknowledge')}
            </DropdownMenuItem>
          )}
          <DropdownMenuItem
            disabled={!!closeDisabledReason || action.isPending}
            tone="danger"
            onSelect={() => { action.reset(); setFinishing('close'); }}
          >
            {t('actions.close')}
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          {loneIncident && (
            <DropdownMenuItem onSelect={() => setMoveOpen(true)}>
              <GitMerge size={14} aria-hidden />
              <span>{t('group.move')}</span>
            </DropdownMenuItem>
          )}
          <DropdownMenuItem disabled={silenceDisabled} onSelect={() => setSilenceOpen(true)}>
            <BellOff size={14} aria-hidden />
            <span>{tSilence('button.label')}</span>
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>

      {actionError && !finishing && !takeoverFrom && <p role="alert" className="min-w-0 basis-full text-[13px] text-bad [overflow-wrap:anywhere]">{actionError}</p>}

      <Dialog open={finishing !== null} onOpenChange={open => { if (!open && !action.isPending) resetFinish(); }}>
        <DialogContent size="sm" title={t(closing ? 'actions.close' : 'actions.resolve') + ' · #' + incident.id}
          description={t(closing ? 'actions.closePrompt' : 'actions.resolvePrompt')}>
          {firing > 0 && (
            <p role="alert" className="m-0 flex items-start gap-2 text-[13px] text-bad-text">
              <Bell size={15} className="mt-0.5 shrink-0" aria-hidden />
              {t(closing ? 'group.firingAlerts' : 'errors.alerts_still_firing', { count: firing })}
            </p>
          )}
          <Field label={t('actions.note')}>
            {control => <Textarea {...control} rows={3} maxLength={500} value={note} disabled={action.isPending}
              placeholder={t('actions.noteHint')} onChange={event => setNote(event.target.value)} />}
          </Field>
          {(actionError || finishDisabled) && <p role="alert" className="m-0 text-[13px] text-bad">{actionError || finishDisabled}</p>}
          <DialogFooter>
            <Button data-autofocus disabled={action.isPending} onClick={resetFinish}>{t('actions.cancel')}</Button>
            <Button variant={closing || firing > 0 ? 'danger' : 'primary'} loading={action.isPending}
              disabled={!!finishDisabled}
              onClick={() => finishing && run({ action: finishing, note: note.trim() || undefined, confirm_firing: !closing && firing > 0 ? true : undefined })}>
              {t(closing ? 'actions.confirmClose' : firing > 0 ? 'actions.resolveAnyway' : 'actions.confirmResolve')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={!!takeoverFrom}
        error={ackDisabledReason ?? (confirmation ? actionError : t('actions.ownerChanged'))}
        onOpenChange={open => { if (!open && !action.isPending) setTakeoverFrom(''); }}
        title={t('actions.takeover')}
        confirm={t('actions.confirmTakeover')}
        tone="primary"
        pending={action.isPending}
        disabled={!!ackDisabledReason || !confirmation}
        onConfirm={() => { if (confirmation && !ackDisabledReason) run(confirmation); }}
      >
        <span className="[overflow-wrap:anywhere]">
          {confirmation ? t('actions.takeoverPrompt', { name: ownerLabel }) : ownerLabel || t('unassigned')}
        </span>
      </ConfirmDialog>

      {!silenceDisabled && (
        <SilenceDialog
          open={silenceOpen}
          onOpenChange={setSilenceOpen}
          seed={alertSeed(alertRouteLabels ?? incident.labels ?? {})}
          subject={incidentTitle(incident, t)}
        />
      )}

      {loneIncident && (
        <MoveGroupDialog
          open={moveOpen}
          onOpenChange={setMoveOpen}
          incident={incident}
          group={group}
        />
      )}
    </div>
  );
}

export function IncidentDetailPage() {
  const { t } = useTranslation('incidents');
  const [investigationSlot, setInvestigationSlot] = useState<HTMLDivElement | null>(null);
  const { id = '' } = useParams();
  const [params] = useSearchParams();
  const detail = useIncident(id);
  const timezone = useTimezone();
  const incidentData = detail.data?.incident;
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
      <div role="status" aria-label={t('detail.loading')} className="incident-detail flex flex-col gap-3">
        <div className="ui-skeleton h-6 w-72 max-w-full rounded-md" />
        <div className="ui-skeleton h-4 w-96 max-w-full rounded-md" />
        <div className="ui-skeleton h-40 rounded-[10px]" />
      </div>
    );
  }
  if (detail.isError) {
    const missing = detail.error instanceof ApiError && detail.error.status === 404;
    return (
      <div className="incident-detail flex flex-col gap-3">
        <BackLink />
        <Panel>
          {missing
            ? <EmptyState icon={<FileSearch size={20} />} title={t('detail.notFound')} />
            : <EmptyState tone="bad" title={t('detail.failed')} action={<Button size="sm" onClick={() => void detail.refetch()}>{t('detail.retry')}</Button>}>{detail.error.message}</EmptyState>}
        </Panel>
      </div>
    );
  }

  const { incident, timeline, group } = detail.data;
  const alerts = detail.data.alerts ?? [];
  const self = group?.members.find(member => member.id === incident.id);
  const labels = Object.entries(incident.labels ?? {}).sort(([a], [b]) => a.localeCompare(b));
  const resolution = timeline.find(entry => entry.code === 'auto_reconciled' || entry.code === 'auto_resolved'
    || entry.code === 'marked_resolved' || entry.code === 'marked_resolved_while_firing' || entry.code === 'reopened')?.code;
  const reopened = timeline.find(entry => entry.kind === 'system' && entry.code === 'reopened');
  const recoveryUnknown = resolution === 'auto_reconciled';
  const manual = resolution === 'marked_resolved' || resolution === 'marked_resolved_while_firing';
  const duration = formatDuration(incidentDuration(incident));
  const over = incident.status === 'resolved' || incident.status === 'closed';
  const stillFiring = over && incident.firing_count > 0;
  const impactCount = impactEntries(group?.impact ?? null).length;

  return (
    <div className="incident-detail">
      <Sections
        key={incident.id}
        incident={incident}
        header={tabs => (
          <DetailHeader
            className="incident-header"
            back={<><BackLink /><span className="font-medium text-fg">#{incident.id}</span>{tabs}</>}
            title={incidentTitle(incident, t)}
            status={(
              <>
                <SeverityBadge severity={incident.severity} />
                <IncidentStatusPill status={incident.status} incident={incident} />
              </>
            )}
            actions={(
              <HeaderActions
                key={incident.id}
                incident={incident}
                group={group}
                alertRouteLabels={detail.data.alert_route?.labels}
                subject={subject}
                onInvestigationSlot={setInvestigationSlot}
              />
            )}
            metadata={(
              <>
                {stillFiring && (
                  <StatusPill tone="bad">{t('detail.stillFiring', { count: incident.firing_count })}</StatusPill>
                )}
                {incident.group_id > 0 && (!group || group.member_count <= 1) && <span>{t('group.title', { id: incident.group_id })}</span>}
                {self && <FlappingBadge member={self} />}
                {detail.data.alert_route && <RouteBadge route={detail.data.alert_route} />}
                {incident.object ? (
                  <span className="incident-object"><Box size={13} aria-hidden />{[incident.rule, incident.object].filter(Boolean).join(' · ')}</span>
                ) : incident.group_key && <GroupKey value={incident.group_key} compact />}
                {incident.service && incident.service !== incident.object && <span className="incident-object"><Box size={13} aria-hidden />{incident.service}</span>}
                <Tooltip content={`${formatDateTime(incident.started_at, timezone)} · ${t('detail.lastSeen')} ${formatAgo(incident.last_seen_at)}`}>
                  <span tabIndex={0} className="inline-flex flex-wrap items-center gap-x-1.5 rounded">
                    <Clock3 size={13} aria-hidden />
                    <time dateTime={incident.started_at}>{t('list.startedAt', { time: formatTime(incident.started_at, timezone) })}</time>
                    <span>{recoveryUnknown ? t('detail.reconciledRecovery') : t('detail.durationChip', { duration })}</span>
                  </span>
                </Tooltip>
                {reopened && <time className="tabular-nums" dateTime={reopened.at}>
                  {t('detail.reopenedAt', { time: formatTime(reopened.at, timezone) })}
                </time>}
                {over && incident.resolved_at && !recoveryUnknown && (
                  <time className="tabular-nums" dateTime={incident.resolved_at}>{manual
                    ? t('detail.markedAt', { time: formatTime(incident.resolved_at, timezone) })
                    : t('detail.resolvedAt', { time: formatTime(incident.resolved_at, timezone) })}</time>
                )}
                {incident.closed_at && <time className="tabular-nums" dateTime={incident.closed_at}>{t('detail.closedAt', { time: formatTime(incident.closed_at, timezone) })}</time>}
                <span className="inline-flex flex-wrap items-center gap-x-1.5">
                  <Bell size={13} aria-hidden />
                  {t('list.triggers', { count: incident.alert_count })}
                  {!stillFiring && (
                    <span className={cx(incident.firing_count > 0 && 'text-bad-text')}>{t('group.firingAlerts', { count: incident.firing_count })}</span>
                  )}
                </span>
                <span className="inline-flex items-center gap-1.5">
                  <UserRound size={13} aria-hidden />
                  <span className="sr-only">{t('detail.assignee')} </span>
                  {assigneeName(incident) || t('unassigned')}
                </span>
                {impactCount > 0 && params.get('tab') !== postmortemTab && (
                  <a className="inline-flex items-center gap-1 text-accent-fg hover:underline" href="#incident-impact">
                    <Network size={13} aria-hidden />
                    {t(group?.impact?.truncated ? 'group.impactAtLeast' : 'group.impactCount', { count: impactCount })}
                  </a>
                )}
                <RunbookLinks alerts={alerts} />
                {params.get('tab') !== postmortemTab && (
                  <a className="incident-jump" href="#incident-activity"><History size={13} aria-hidden />{t('detail.timeline.title')}</a>
                )}
              </>
            )}
          />
        )}
      >
        <div className="incident-workspace">
          <div className="incident-main">
            <ReportPanel incidentId={incident.id} actionHost={investigationSlot} />
            <GroupImpact key={group?.id} impact={group?.impact ?? null} current={incident.id} group={group} timezone={timezone}
              resolved={over && !recoveryUnknown ? incident.resolved_at : null} manual={manual}
              firing={incident.firing_count} signalResolved={resolution === 'auto_resolved' && incident.firing_count === 0} />
            <HistoryDisclosure incidentId={incident.id} />
          </div>
          <aside className="incident-context">
            <div id="incident-activity" tabIndex={-1} aria-label={t('detail.timeline.activityTitle')} role="region" className="incident-activity">
              <Activity entries={timeline} />
            </div>
            <AlertsPanel incident={incident} alerts={alerts} />
            <GroupPanel key={`${incident.id}:${group?.id}`} incident={incident} group={group} />
            <ContextDisclosure key={incident.id} description={incident.description} groupKey={incident.group_key} labels={labels} />
          </aside>
        </div>
      </Sections>
    </div>
  );
}

function HistoryDisclosure({ incidentId }: { incidentId: number }) {
  const { t } = useTranslation('postmortem');
  const { hash, state } = useLocation();
  const anchored = hash.startsWith('#overview-history-');
  const [open, setOpen] = useState(anchored);
  const episode = state?.historyEpisode;
  const selection = Number.isSafeInteger(episode) && episode > 0 ? `episode_id=${episode}` : '';
  const view = usePostmortemView(incidentId, selection);
  if (!anchored && !view.data?.history?.length) return null;
  return (
    <Disclosure title={t('history.overview')} open={open} onOpenChange={setOpen}>
      {open && (
        <Suspense fallback={<SkeletonRows rows={2} />}>
          <IncidentHistory incidentId={incidentId} />
        </Suspense>
      )}
    </Disclosure>
  );
}

function ContextDisclosure({ description, groupKey, labels }: { description: string; groupKey: string; labels: [string, string][] }) {
  const { t } = useTranslation('incidents');
  const hasDesc = Boolean(description.trim());
  const totalCount = labels.length + (groupKey ? 1 : 0);
  if (!hasDesc && !totalCount) return null;
  const title = hasDesc ? t('detail.background') : t('detail.labels.title');
  const summary = totalCount > 0
    ? (hasDesc ? `${t('detail.labels.title')} · ${t('detail.labels.count', { count: totalCount })}` : t('detail.labels.count', { count: totalCount }))
    : undefined;
  return (
    <Disclosure className="incident-labels" title={title} summary={summary}>
      {hasDesc && (
        <p className={cx('m-0 whitespace-pre-wrap px-4 text-[13px] leading-5 text-muted', totalCount > 0 && 'mb-3 border-b border-panel-2 pb-3')}>
          {description}
        </p>
      )}
      {totalCount > 0 && (
        <dl>
          {groupKey && <><dt>{t('detail.labels.groupKey')}</dt><dd><GroupKey value={groupKey} /></dd></>}
          {labels.map(([key, value]) => (
            <div key={key} className="contents font-mono">
              <dt>{key}</dt>
              <dd>{value}</dd>
            </div>
          ))}
        </dl>
      )}
    </Disclosure>
  );
}

const postmortemTab = 'postmortem';
const PostmortemPanel = lazyRetry(async () => ({ default: (await import('../postmortem/PostmortemPanel')).PostmortemPanel }));

function Sections({ incident, header, children }: { incident: Incident; header: (tabs: ReactNode) => ReactNode; children: ReactNode }) {
  const { t } = useTranslation('postmortem');
  const [params, setParams] = useSearchParams();
  const { state } = useLocation();
  const over = incident.status === 'resolved' || incident.status === 'closed';
  const marks = usePostmortemStatuses([incident.id]);
  const status = marks.data?.get(incident.id);
  const [visited, setVisited] = useState(false);
  // A direct review link still needs an authoritative response when the incident has reopened.
  const available = visited || over || !!incident.service?.trim() || status !== undefined || params.get('tab') === postmortemTab;
  const tab = available && params.get('tab') === postmortemTab ? postmortemTab : 'overview';
  // Fetch the editor only on first visit, then preserve unsaved changes across tab switches.
  useEffect(() => {
    if (tab === postmortemTab) setVisited(true);
  }, [tab]);

  const select = (value: string) => {
    const next = new URLSearchParams(params);
    if (value === postmortemTab) next.set('tab', value);
    else next.delete('tab');
    setParams(next, { replace: true, state });
  };
  // Keep the header mounted if a poll unlocks the review while an action dialog is open.
  return (
    <Tabs value={tab} onValueChange={select}>
      {header(available && (
        <TabsList className="incident-sections" aria-label={incidentTitle(incident, t)}>
          <TabsTrigger value="overview">{t('tabs.overview')}</TabsTrigger>
          <TabsTrigger value={postmortemTab}>{t('tabs.postmortem')}{status && <PostmortemBadge status={status.status} previous={!over || status.previous} />}</TabsTrigger>
        </TabsList>
      ))}
      {available ? <TabsContent value="overview" className="page-enter !pt-0">{children}</TabsContent> : children}
      {available && (
        <TabsContent value={postmortemTab} forceMount className="page-enter data-[state=inactive]:hidden">
          {(tab === postmortemTab || visited) && (
            <Suspense fallback={<SkeletonRows rows={3} />}>
              <PostmortemPanel incidentId={incident.id} over={over} />
            </Suspense>
          )}
        </TabsContent>
      )}
    </Tabs>
  );
}
