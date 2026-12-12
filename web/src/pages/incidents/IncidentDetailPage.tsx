import { BellOff, BookOpen, Check, ChevronLeft, ChevronRight, Copy, FileSearch, GitMerge, MoreHorizontal, Network } from 'lucide-react';
import { useEffect, useMemo, useRef, useState, type ReactElement, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { copyToClipboard } from '../../lib/clipboard';
import { Link, useLocation, useNavigate, useParams, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { usePageSubject, type PageSubject } from '../../lib/assistantDock';
import { formatAgo, formatDuration } from '../../lib/format';
import { useCanOperate, useMe, useTimezone } from '../../lib/session';
import {
  AskAssistant,
  Badge,
  BlockError,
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
  Expand,
  Input,
  Labels,
  Panel,
  SkeletonRows,
  StatusPill,
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
  Tooltip,
  toast,
  type Tone,
  gridRow,
  TagCell,
} from '../../ui';
import { cx } from '../../ui/cx';
import { ReportPanel } from '../investigate/ReportPanel';
import { usePostmortemStatuses, usePostmortemView } from '../postmortem/api';
import { PostmortemBadge } from '../postmortem/parts';
import { PostmortemPanel } from '../postmortem/PostmortemPanel';
import { useSilences } from '../silences/api';
import { alertSeed, SilenceDialog } from '../silences/SilenceDialog';
import { AlertsPanel } from './AlertList';
import { useIncidentReports } from '../investigate/api';
import { runbooksOf } from './annotations';
import {
  useGroupAction,
  useIncident,
  useIncidentAction,
  useIncidentGroups,
  type AlertRoute,
  type Incident,
  type IncidentActionInput,
  type IncidentAlert,
  type IncidentGroup,
  type TimelineEntry,
} from './api';
import { FlappingBadge, GroupPanel } from './group';
import { isHomeOrigin, useIncidentOrigin } from './origin';
import { assigneeName, incidentDuration, incidentTitle, IncidentStatusPill, SeverityBadge } from './parts';
import { formatTime } from './time';
import { timelineLine } from './timeline';

const kindTone: Record<TimelineEntry['kind'], Tone> = { alert: 'bad', human: 'neutral', system: 'neutral', ai: 'accent' };

function KindChip({ kind }: { kind: TimelineEntry['kind'] }) {
  const { t } = useTranslation('incidents');
  return <StatusPill tone={kindTone[kind]}>{t(`detail.kind.${kind}`)}</StatusPill>;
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
          className="motion-fast inline-flex max-w-[260px] items-center gap-1.5 rounded bg-panel-2 px-1.5 py-0.5 font-mono text-[11.5px] text-code-fg transition-colors hover:bg-panel-2/80"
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
              <span className="max-w-full truncate rounded bg-panel-2 px-1.5 font-mono text-[11.5px] leading-5 text-code-fg">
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
  return (
    <Link to={origin?.from ?? '/incidents'} className="motion-fast inline-flex items-center gap-1 text-[13px] text-muted transition-colors hover:text-fg">
      <ChevronLeft size={14} aria-hidden />{origin && isHomeOrigin(origin.from) ? t('common:nav.home') : t('detail.back')}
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

/** Deduplicates a first line identical to the incident title and folds long descriptions past 2 lines. */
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

function CompactIncidentBrief({ incident }: { incident: Incident }) {
  const { t } = useTranslation('incidents');
  const [expanded, setExpanded] = useState(false);
  const [clipped, setClipped] = useState(false);
  const descRef = useRef<HTMLParagraphElement>(null);

  const titleNorm = incidentTitle(incident, t).replace(/\s+/g, ' ').trim();
  const description = useMemo(() => {
    const raw = incident.description.trim();
    if (!raw) return '';
    const lines = raw.split(/\r?\n/);
    const firstClean = lines[0]
      .replace(/^\[(?:critical|high|medium|low|info|p[1-4])\]\s*/i, '')
      .replace(/\s+/g, ' ')
      .trim();
    if (firstClean && titleNorm && (firstClean === titleNorm || titleNorm.includes(firstClean) || firstClean.includes(titleNorm))) {
      return lines.slice(1).join('\n').trim();
    }
    return raw;
  }, [incident.description, titleNorm]);

  useEffect(() => {
    const el = descRef.current;
    if (!el || expanded) return;
    const check = () => setClipped(el.scrollHeight > el.clientHeight + 2);
    check();
    const observer = new ResizeObserver(check);
    observer.observe(el);
    return () => observer.disconnect();
  }, [description, expanded]);

  if (!description) return null;

  return (
    <div className="flex flex-col gap-1.5">
      {description && (
        <div className="flex flex-col gap-1">
          <p
            ref={descRef}
            className={cx(
              'm-0 max-w-4xl whitespace-pre-line break-words text-[13px] leading-5 text-muted',
              !expanded && 'line-clamp-2',
            )}
          >
            {description}
          </p>
          {(clipped || expanded) && (
            <button
              type="button"
              aria-expanded={expanded}
              onClick={() => setExpanded(prev => !prev)}
              className="inline-flex w-fit items-center gap-1 text-xs font-medium text-accent-fg hover:underline"
            >
              <ChevronRight size={12} aria-hidden className={cx('motion-base transition-transform', expanded && 'rotate-90')} />
              {expanded ? t('detail.collapseBrief') : t('detail.expandBrief')}
            </button>
          )}
        </div>
      )}
    </div>
  );
}

function MoveGroupDialog({
  open,
  onOpenChange,
  incident,
  group,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  incident: Incident;
  group: IncidentGroup | null;
}) {
  const { t } = useTranslation('incidents');
  const groups = useIncidentGroups({ status: 'firing,acknowledged', severity: '', page: 1 }, open);
  const action = useGroupAction(incident.id);
  const [typed, setTyped] = useState('');
  const choices = (groups.data?.items ?? []).filter(g => g.id !== group?.id);
  const typedId = /^#?\d+$/.test(typed.trim()) ? Number(typed.trim().replace('#', '')) : 0;
  const moveTo = (groupId: number) =>
    action.mutate(
      { action: 'move', groupId },
      {
        onSuccess: () => {
          onOpenChange(false);
          setTyped('');
        },
      },
    );

  return (
    <Dialog open={open} onOpenChange={next => { action.reset(); onOpenChange(next); }}>
      <DialogContent size="sm" title={t('group.move')}>
        <form
          className="flex items-center gap-1.5"
          onSubmit={event => {
            event.preventDefault();
            if (typedId > 0) moveTo(typedId);
          }}
        >
          <Input
            data-autofocus
            value={typed}
            onChange={event => { action.reset(); setTyped(event.target.value); }}
            inputMode="numeric"
            placeholder={t('group.groupNumber')}
            aria-label={t('group.groupNumber')}
            aria-invalid={typed.trim() !== '' && typedId === 0}
            className="tabular-nums"
          />
          <Button type="submit" variant="primary" disabled={typedId === 0 || action.isPending}>
            {t('group.moveConfirm')}
          </Button>
        </form>
        {groups.isPending && <SkeletonRows rows={2} />}
        {groups.isError && !groups.data && (
          <BlockError message={groups.error.message} onRetry={() => void groups.refetch()} />
        )}
        {groups.data && choices.length === 0 && <p className="m-0 text-xs text-muted">{t('group.noTargets')}</p>}
        <ul className="m-0 flex max-h-60 list-none flex-col gap-1 overflow-y-auto p-0">
          {choices.map(g => {
            const primary = g.members[0];
            return (
              <li key={g.id}>
                <button
                  type="button"
                  disabled={action.isPending}
                  onClick={() => moveTo(g.id)}
                  className="motion-fast flex w-full items-center gap-2 rounded-md border border-panel-2 px-2.5 py-1.5 text-left text-[13px] transition-colors hover:bg-panel-2 disabled:opacity-50"
                >
                  <SeverityBadge severity={g.severity} />
                  <span className="min-w-0 flex-1 truncate">{primary ? incidentTitle(primary, t) : `#${g.id}`}</span>
                  {g.member_count > 1 && <span className="shrink-0 text-xs text-dim">{t('group.members', { count: g.member_count })}</span>}
                </button>
              </li>
            );
          })}
        </ul>
        {action.isError && <p role="alert" className="m-0 text-xs text-bad">{action.error.message}</p>}
        <DialogFooter>
          <Button size="sm" variant="ghost" onClick={() => onOpenChange(false)}>{t('actions.cancel')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** Focused header toolbar: 1 primary action + Ask Picus + "More" dropdown menu. */
function HeaderActions({
  incident,
  group,
  alertRouteLabels,
  subject,
}: {
  incident: Incident;
  group: IncidentGroup | null;
  alertRouteLabels?: Record<string, string>;
  subject: PageSubject | null;
}) {
  const { t } = useTranslation('incidents');
  const { t: tSilence } = useTranslation('silences');
  const navigate = useNavigate();
  const me = useMe();
  const silences = useSilences();
  const action = useIncidentAction(String(incident.id));

  const [confirmingClose, setConfirmingClose] = useState(false);
  const [confirmingTakeover, setConfirmingTakeover] = useState(false);
  const [confirmingFiring, setConfirmingFiring] = useState<number | null>(null);
  const [silenceOpen, setSilenceOpen] = useState(false);
  const [moveOpen, setMoveOpen] = useState(false);

  const canOperate = useCanOperate();
  const firingConflict = action.error instanceof ApiError && action.error.status === 409 && action.error.code === 'incidents.alerts_still_firing';
  const actionError = action.isError && !firingConflict ? action.error.message : undefined;
  const run = (input: IncidentActionInput) =>
    action.mutate(input, {
      onSuccess: () => {
        setConfirmingClose(false);
        setConfirmingTakeover(false);
        setConfirmingFiring(null);
      },
      onError: error => {
        if (input.action === 'resolve' && error instanceof ApiError && error.status === 409 && error.code === 'incidents.alerts_still_firing'
            && typeof error.details?.count === 'number') {
          setConfirmingFiring(error.details.count);
        }
      },
    });

  const mine = !!incident.assignee && me.data?.username === incident.assignee;
  const takeover = !!incident.assignee && !mine;
  const closed = incident.status === 'closed';
  const ackReason = closed ? t('actions.reason.closed') : mine && incident.status !== 'firing' ? t('actions.reason.alreadyMine') : null;
  const closedReason = closed ? t('actions.reason.closed') : null;
  const resolvedReason = closedReason ?? (incident.status === 'resolved' ? t('actions.reason.alreadyResolved') : null);
  const reasonFor = (stateReason: string | null) => (canOperate ? stateReason : t('actions.reason.forbidden'));

  const ackDisabledReason = reasonFor(ackReason);
  const resolveDisabledReason = reasonFor(resolvedReason);
  const closeDisabledReason = reasonFor(closedReason);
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
            onClick={() => (takeover ? setConfirmingTakeover(true) : run({ action: 'acknowledge' }))}
          >
            {takeover ? t('actions.takeover') : t('actions.acknowledge')}
          </Button>
        </WithReason>
      ) : (
        <WithReason reason={resolveDisabledReason}>
          <Button
            size="sm"
            variant="success"
            disabled={!!resolveDisabledReason || action.isPending}
            onClick={() => run({ action: 'resolve' })}
          >
            {t('actions.resolve')}
          </Button>
        </WithReason>
      ))}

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
              onSelect={() => run({ action: 'resolve' })}
            >
              {t('actions.resolve')}
            </DropdownMenuItem>
          ) : (
            <DropdownMenuItem
              disabled={!!ackDisabledReason || action.isPending}
              onSelect={() => (takeover ? setConfirmingTakeover(true) : run({ action: 'acknowledge' }))}
            >
              {takeover ? t('actions.takeover') : t('actions.acknowledge')}
            </DropdownMenuItem>
          )}
          <DropdownMenuItem
            disabled={!!closeDisabledReason || action.isPending}
            tone="danger"
            onSelect={() => setConfirmingClose(true)}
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
          <DropdownMenuItem onSelect={() => void navigate(`/topology?incident=${incident.id}`)}>
            <Network size={14} aria-hidden />
            <span>{t('detail.topology')}</span>
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>

      {actionError && confirmingFiring === null && <p role="alert" className="basis-full text-[13px] text-bad">{actionError}</p>}

      <ConfirmDialog
        open={confirmingFiring !== null}
        onOpenChange={open => {
          if (!open) {
            setConfirmingFiring(null);
            action.reset();
          }
        }}
        title={t('actions.resolve')}
        confirm={t('actions.confirmResolve')}
        tone="primary"
        pending={action.isPending}
        error={actionError}
        onConfirm={() => run({ action: 'resolve', confirm_firing: true })}
      >
        {t('errors.alerts_still_firing', { count: confirmingFiring ?? 0 })}
      </ConfirmDialog>

      <ConfirmDialog
        open={confirmingTakeover}
        onOpenChange={setConfirmingTakeover}
        title={takeover ? t('actions.takeover') : t('actions.acknowledge')}
        confirm={t('actions.confirmTakeover')}
        tone="primary"
        pending={action.isPending}
        onConfirm={() => run({ action: 'acknowledge', takeover: true })}
      >
        {t('actions.takeoverPrompt', { name: assigneeName(incident) })}
      </ConfirmDialog>

      <ConfirmDialog
        open={confirmingClose}
        onOpenChange={setConfirmingClose}
        title={t('actions.close')}
        confirm={t('actions.confirmClose')}
        tone="danger"
        pending={action.isPending}
        onConfirm={() => run({ action: 'close' })}
      >
        {t('actions.closePrompt')}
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
  const { id = '' } = useParams();
  const [params] = useSearchParams();
  const rawReport = Number(params.get('report'));
  const reportId = Number.isSafeInteger(rawReport) && rawReport > 0 ? rawReport : null;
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
  const times = timeline.map(entry => formatTime(entry.at, timezone));
  const recoveryUnknown = timeline.find(entry => entry.code === 'auto_reconciled' || entry.code === 'auto_resolved' || entry.code === 'reopened')?.code === 'auto_reconciled';
  const duration = formatDuration(incidentDuration(incident));

  return (
    <div>
      <Sections
        incident={incident}
        header={hasTabs => (
          <header className={cx('flex flex-col gap-2.5 px-4 py-4 md:px-7', !hasTabs && 'border-b border-panel-2')}>
            <div><BackLink /></div>
            <div className="flex flex-wrap items-center gap-x-4 gap-y-2.5">
              <h1 className="min-w-0 flex-[1_1_280px] text-xl font-semibold leading-7">{incidentTitle(incident, t)}</h1>
              <HeaderActions
                key={incident.id}
                incident={incident}
                group={group}
                alertRouteLabels={detail.data.alert_route?.labels}
                subject={subject}
              />
            </div>
            <div className="flex flex-wrap items-center gap-2 text-xs leading-5">
              <SeverityBadge severity={incident.severity} />
              <IncidentStatusPill status={incident.status} incident={incident} />
              <span className="font-mono text-muted">#{incident.id}</span>
              {self && <FlappingBadge member={self} />}
              {detail.data.alert_route && <RouteBadge route={detail.data.alert_route} />}
              {incident.object ? (
                <Tooltip content={`${incident.rule} · ${incident.object}`}>
                  <span className="max-w-[280px] truncate rounded bg-panel-2 px-1.5 font-mono text-[11.5px] text-code-fg">
                    {incident.rule} · {incident.object}
                  </span>
                </Tooltip>
              ) : (
                incident.group_key && <GroupKey value={incident.group_key} compact />
              )}
              <span className="inline-flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted">
                {incident.service && incident.service !== incident.object && (
                  <span className="font-mono text-fg">{incident.service}</span>
                )}
                <Tooltip content={`${t('detail.started')} ${formatTime(incident.started_at, timezone)} · ${t('detail.lastSeen')} ${formatAgo(incident.last_seen_at)}`}>
                  <span tabIndex={0} className="rounded tabular-nums text-muted">
                    {recoveryUnknown ? t('detail.reconciledRecovery') : t('detail.durationChip', { duration })}
                  </span>
                </Tooltip>
                <span aria-hidden className="text-dim">·</span>
                {incident.firing_count > 0 ? (
                  <Badge tone="bad">
                    {t('detail.alerts', { count: incident.alert_count, firing: incident.firing_count })}
                  </Badge>
                ) : (
                  <span className="text-dim">
                    {t('detail.alerts', { count: incident.alert_count, firing: incident.firing_count })}
                  </span>
                )}
                <span aria-hidden className="text-dim">·</span>
                <span className={assigneeName(incident) ? 'font-medium text-fg' : 'text-dim'}>
                  {assigneeName(incident) ? assigneeName(incident) : t('unassigned')}
                </span>
              </span>
              <RunbookLinks alerts={alerts} />
            </div>
            <CompactIncidentBrief incident={incident} />
          </header>
        )}
      >
        <ReportPanel incidentId={incident.id} reportId={reportId} />
        <GroupPanel incident={incident} group={group} />
        <div className="flex flex-wrap items-start gap-4">
          <Panel title={<>{t('detail.timeline.activityTitle')} <span className="font-normal text-dim">· {t('detail.timeline.count', { count: timeline.length })}</span></>} className="min-w-0 flex-[999_1_520px]">
            <ul className="grid grid-cols-[auto_auto_minmax(0,1fr)] gap-x-3 text-[13px] leading-5">
              {timeline.map((entry, index) => (
                <li key={entry.id} className={cx(gridRow, 'items-start border-t border-panel-2 px-4 py-2.5 first:border-t-0')}>
                  <time dateTime={entry.at} className="tabular-nums text-dim">{times[index]}</time>
                  <TagCell><KindChip kind={entry.kind} /></TagCell>
                  <span className="min-w-0 break-words">{entry.kind === 'human' && entry.actor && <span className="font-medium">{entry.actor} </span>}{timelineLine(entry, t)}</span>
                </li>
              ))}
            </ul>
          </Panel>
          <div className="flex min-w-0 flex-[1_1_320px] flex-col gap-4">
            <AlertsPanel incident={incident} alerts={alerts} />
            <LabelsPanel groupKey={incident.group_key} labels={labels} />
          </div>
        </div>
      </Sections>
    </div>
  );
}

function LabelsPanel({ groupKey, labels }: { groupKey: string; labels: [string, string][] }) {
  const { t } = useTranslation('incidents');
  const [open, setOpen] = useState(false);
  const totalCount = labels.length + (groupKey ? 1 : 0);

  return (
    <section aria-label={t('detail.labels.title')} className="rounded-[10px] border border-line bg-panel">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(prev => !prev)}
        className="motion-fast flex w-full items-center gap-2 px-4 py-3 text-left transition-colors hover:bg-panel-2/40"
      >
        <ChevronRight size={14} aria-hidden className={cx('motion-base shrink-0 text-dim transition-transform', open && 'rotate-90')} />
        <span className="min-w-0 flex-1 text-sm font-semibold text-fg">{t('detail.labels.title')}</span>
        <span className="font-mono text-xs tabular-nums text-dim">{t('detail.labels.count', { count: totalCount })}</span>
      </button>
      <Expand open={open}>
        <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-5 gap-y-1.5 border-t border-panel-2 px-4 py-3 text-[13px]">
          <dt className="text-muted">{t('detail.labels.groupKey')}</dt>
          <dd className="min-w-0"><GroupKey value={groupKey} /></dd>
          {labels.map(([key, value]) => (
            <div key={key} className="contents">
              <dt className="font-mono text-xs leading-5 text-muted">{key}</dt>
              <dd className="font-mono text-xs leading-5 [overflow-wrap:anywhere]">{value}</dd>
            </div>
          ))}
        </dl>
      </Expand>
    </section>
  );
}

const postmortemTab = 'postmortem';

function Sections({ incident, header, children }: { incident: Incident; header: (hasTabs: boolean) => ReactNode; children: ReactNode }) {
  const { t } = useTranslation('postmortem');
  const [params, setParams] = useSearchParams();
  const { state } = useLocation();
  const over = incident.status === 'resolved' || incident.status === 'closed';
  const marks = usePostmortemStatuses(over ? [] : [incident.id]);
  const existing = over || marks.data?.has(incident.id) === true;
  const view = usePostmortemView(incident.id, existing);
  const status = view.data?.postmortem?.status ?? marks.data?.get(incident.id);
  const available = over || existing;
  const tab = available && params.get('tab') === postmortemTab ? postmortemTab : 'overview';

  if (!available) {
    return (
      <>
        {header(false)}
        <div className="flex flex-col gap-4 px-4 pb-7 pt-5 md:px-7">{children}</div>
      </>
    );
  }
  const select = (value: string) => {
    const next = new URLSearchParams(params);
    if (value === postmortemTab) next.set('tab', value);
    else next.delete('tab');
    setParams(next, { replace: true, state });
  };
  return (
    <>
      {header(true)}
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
    </>
  );
}
