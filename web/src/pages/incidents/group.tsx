import type { TFunction } from 'i18next';
import { ChevronRight, Crown, GitMerge, Repeat2, Undo2 } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate } from 'react-router';
import { FactList, GroupSummary } from '../../../packages/ui/src/detail.js';
import { formatDuration } from '../../lib/format';
import { useCanOperate } from '../../lib/session';
import { Badge, BlockError, Button, Dialog, DialogContent, DialogFooter, Expand, Input, SkeletonRows, TimelineWaterfallChart, Tooltip, type WaterfallRow } from '../../ui';
import { cx } from '../../ui/cx';
import { useGroupAction, useIncidentGroups, type GroupMember, type Incident, type IncidentGroup, type Reason } from './api';
import { postmortemPath, usePostmortemStatuses } from '../postmortem/api';
import { PostmortemBadge } from '../postmortem/PostmortemBadge';
import { useIncidentOrigin } from './origin';
import { incidentTitle, IncidentStatusPill, SeverityBadge } from './parts';

/** One reason in the reader's language. `t` is the incidents namespace. */
export function reasonText(reason: Reason, t: TFunction): string {
  const params = reason.params ?? {};
  // A saved topology path gives node order, but does not give the direction of a call.
  const path = Array.isArray(params.path) && params.path.every(node => typeof node === 'string' && node.trim())
    ? params.path.join(' — ') : '';
  const labels = Array.isArray(params.labels) ? params.labels.join(', ') : '';
  const missing = t('group.incomplete');
  if (reason.code === 'close_in_time' && typeof params.seconds !== 'number'
    || reason.code === 'shared_labels' && !labels
    || reason.code === 'peer_label' && (!params.label || !params.value)
    || reason.code === 'bridged' && !params.via
    || reason.code === 'observed' && !params.ref
    || reason.code === 'primary_cause' && !params.dependents) return missing;
  return t(`group.reason.${reason.code}`, {
    defaultValue: missing,
    path: path || t('group.pathMissing'),
    labels,
    label: params.label,
    value: params.value,
    gap: typeof params.seconds === 'number' ? formatDuration(params.seconds * 1000) : '',
    count: typeof params.dependents === 'number' ? params.dependents : undefined,
    id: params.via,
    ref: params.ref,
  });
}

/** A manual placement has no inferred link. A bridge records a merge, not a direct match. */
export function membershipEvidence(member: Pick<GroupMember, 'source' | 'reasons' | 'related_to' | 'id'>, t: TFunction) {
  if (member.source === 'manual') return { text: t('group.reason.manual') };
  const bridge = member.reasons.find(r => r.code === 'bridged');
  if (bridge) {
    const via = bridge.params?.via;
    return { text: reasonText(bridge, t), related: typeof via === 'number' && via !== member.id ? via : undefined };
  }
  const parts: string[] = [];
  if (member.source === 'investigation') {
    const report = member.reasons.find(r => r.code === 'investigation')?.params?.report;
    parts.push(report ? t('group.investigationReport', { report }) : t('group.reason.investigation'));
  }
  for (const reason of member.reasons) {
    if (reason.code !== 'investigation' && reason.code !== 'manual') parts.push(reasonText(reason, t));
  }
  const related = member.related_to !== member.id ? member.related_to : null;
  const evidence = parts.join(' · ') || t('group.incomplete');
  return related ? { related, text: t('group.relatedTo', { id: related }), evidence } : { text: evidence };
}

export function FlappingBadge({ member }: { member: Pick<GroupMember, 'flapping'> }) {
  const { t } = useTranslation('incidents');
  if (!member.flapping.flapping) return null;
  return (
    <Tooltip content={t('group.flappingTip', { count: member.flapping.count, typical: formatDuration(member.flapping.typical_seconds * 1000) })}>
      <span tabIndex={0} className="relative z-10 inline-flex rounded"><Badge tone="warn"><Repeat2 size={11} aria-hidden className="mr-0.5 inline align-[-1px]" />{t('group.flapping')}</Badge></span>
    </Tooltip>
  );
}

/** From the group's start to its end, or now while it goes on. */
export function groupDuration(group: IncidentGroup): number {
  return (group.ended_at ? new Date(group.ended_at).getTime() : Date.now()) - new Date(group.started_at).getTime();
}

/** How long after the group started the member did, as "+3m". */
function offset(group: IncidentGroup, incident: Incident): string {
  const ms = new Date(incident.started_at).getTime() - new Date(group.started_at).getTime();
  return ms < 60_000 ? '' : `+${formatDuration(ms)}`;
}

/** The members of a group as compact rows; the current incident (on its detail page) is marked, not linked. */
export function GroupMembers({ group, current, className }: { group: IncidentGroup; current?: number; className?: string }) {
  const { t } = useTranslation('incidents');
  const origin = useIncidentOrigin();
  const memberIds = new Set(group.members.map(m => m.id));
  const postmortems = usePostmortemStatuses([...memberIds]);
  const decision = group.log?.find(entry => entry.kind === 'primary');
  const reason = decision?.incident_id === group.primary_id ? decision.detail.reason : undefined;
  const basis = group.primary_pinned ? t('group.pinned')
    : reason && reason.code !== 'primary_only' ? reasonText(reason, t) : null;
  return (
    <div className={className}>
      <div className="flex flex-wrap items-baseline gap-x-4 gap-y-1 border-b border-line px-4 py-2 text-xs text-muted">
        {basis && <FactList layout="inline" facts={[{ label: t('group.primaryBecause'), value: <span className="text-fg">{basis}</span> }]} />}
        <span>{t('group.correlationOnly')}</span>
      </div>
      <ul className="text-[13px] leading-5">
        {group.members.map(member => {
          const primary = member.id === group.primary_id;
          const postmortem = postmortems.data?.get(member.id);
          const over = member.status === 'resolved' || member.status === 'closed';
          const { related, text, evidence } = membershipEvidence(member, t);
          const title = <><span className="tabular-nums text-muted">#{member.id}</span> {incidentTitle(member, t)}</>;
          return (
            <li key={member.id} className={cx('incident-member grid items-start gap-x-2.5 gap-y-0.5 border-t border-panel-2 px-4 py-2 first:border-t-0', member.id === current && 'bg-selected')}>
              <span className="incident-severity mt-px shrink-0"><SeverityBadge severity={member.severity} /></span>
              <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
                {member.id === current
                  ? <span className="font-medium">{title}</span>
                  : <Link id={`incident-member-${member.id}`} to={`/incidents/${member.id}`} state={origin} className="font-medium text-fg hover:text-accent-fg hover:underline">{title}</Link>}
                {member.id === current && <span className="text-xs font-medium text-accent-fg">{t('group.current')}</span>}
                {primary && (
                  <Tooltip content={group.primary_pinned ? t('group.pinned') : t('group.primaryTip')}>
                    <span tabIndex={0} className="inline-flex rounded"><Badge tone="accent"><Crown size={11} aria-hidden className="mr-0.5 inline align-[-1px]" />{t('group.primary')}</Badge></span>
                  </Tooltip>
                )}
                <FlappingBadge member={member} />
              </span>
              <span className="incident-member-state flex flex-wrap items-center justify-end gap-x-2 gap-y-0.5 text-xs tabular-nums text-muted">
                {offset(group, member)}
                {member.firing_count > 0 && <span className="text-bad-text">{t('group.firingAlerts', { count: member.firing_count })}</span>}
                <IncidentStatusPill status={member.status} incident={member} />
              </span>
              <span className="incident-member-basis col-start-2 col-end-[-1] min-w-0 text-xs text-muted">
                <Link id={`incident-member-report-${member.id}`} to={`/incidents/${member.id}#investigation`} state={origin} className="incident-jump me-2">
                  {t('group.investigation', { id: member.id })}
                </Link>
                {(postmortem || over) && (
                  <Link id={`incident-member-review-${member.id}`} to={postmortemPath(member.id, postmortem?.postmortem_id)} state={origin}
                    aria-label={t('list.openPostmortem', { id: member.id })} className="incident-jump me-2">
                    {postmortem ? <PostmortemBadge named status={postmortem.status} previous={!over || postmortem.previous} /> : t('list.postmortem')}
                  </Link>
                )}
                {related && memberIds.has(related) && related !== current
                  ? <Link to={`/incidents/${related}`} state={origin} className="underline decoration-line-strong underline-offset-2 hover:text-fg">{text}</Link>
                  : text}
                {evidence && <> · {evidence}</>}
              </span>
            </li>
          );
        })}
        {group.member_count > group.members.length && (
          <li className="border-t border-panel-2 px-4 py-2 text-xs text-dim">{t(current ? 'group.notListed' : 'group.more', { count: group.member_count - group.members.length })}</li>
        )}
      </ul>
    </div>
  );
}

export function moveTarget(value: string, current: number) {
  const id = /^#?\d+$/.test(value.trim()) ? Number(value.trim().replace('#', '')) : 0;
  return Number.isSafeInteger(id) && id > 0 && id !== current ? id : 0;
}

export function MoveGroupDialog({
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
  const current = group?.id ?? incident.group_id;
  const choices = (groups.data?.items ?? []).filter(g => g.id !== current);
  const typedId = moveTarget(typed, current);
  const changeOpen = (next: boolean) => {
    if (action.isPending) return;
    action.reset();
    setTyped('');
    onOpenChange(next);
  };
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
    <Dialog open={open} onOpenChange={changeOpen}>
      <DialogContent size="sm" title={t('group.moveIncident', { id: incident.id })}>
        <form
          className="flex items-center gap-1.5"
          onSubmit={event => {
            event.preventDefault();
            if (typedId > 0 && !action.isPending) moveTo(typedId);
          }}
        >
          <Input
            data-autofocus
            disabled={action.isPending}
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
            const primary = g.members.find(member => member.id === g.primary_id);
            return (
              <li key={g.id}>
                <button
                  type="button"
                  disabled={action.isPending}
                  onClick={() => moveTo(g.id)}
                  className="motion-fast flex w-full items-center gap-2 rounded-md border border-panel-2 px-2.5 py-1.5 text-left text-[13px] transition-colors hover:bg-panel-2 disabled:opacity-50"
                >
                  <SeverityBadge severity={g.severity} />
                  <span className="shrink-0 tabular-nums text-muted">#{g.id}</span>
                  <span className="min-w-0 flex-1 truncate">{primary && incidentTitle(primary, t)}</span>
                  {g.member_count > 1 && <span className="shrink-0 text-xs text-dim">{t('group.members', { count: g.member_count })}</span>}
                </button>
              </li>
            );
          })}
        </ul>
        {action.isError && <p role="alert" className="m-0 text-xs text-bad">{action.error.message}</p>}
        <DialogFooter>
          <Button size="sm" variant="ghost" disabled={action.isPending} onClick={() => changeOpen(false)}>{t('actions.cancel')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// The list may return a prefix of the group. Only report totals for a complete set.
export function memberProgress<T extends Pick<GroupMember, 'status' | 'firing_count'>>(members: readonly T[], total: number) {
  const active = members.filter(m => m.status === 'firing' || m.status === 'acknowledged');
  const counts = members.length === total ? {
    active: active.length,
    resolved: members.filter(m => m.status === 'resolved').length,
    closed: members.filter(m => m.status === 'closed').length,
  } : null;
  return { firstActive: members.find(m => m.firing_count > 0) ?? active[0], counts };
}

/** Alert activity is independent of incident handling, including after a manual resolution. */
export function ActiveMember({ member, current }: { member: GroupMember; current?: number }) {
  const { t } = useTranslation('incidents');
  const origin = useIncidentOrigin();
  const label = t(member.firing_count > 0 ? 'group.firingMember' : 'group.activeMember', { id: member.id });
  if (member.id === current) return <div className={member.firing_count > 0 ? 'text-bad-text' : 'text-muted'}>{label}</div>;
  return (
    <Link to={`/incidents/${member.id}`} state={origin} title={incidentTitle(member, t)} className="relative z-10 block text-accent-fg hover:underline">
      {label} · {incidentTitle(member, t)}
    </Link>
  );
}

export function GroupPanel({ incident, group }: { incident: Incident; group: IncidentGroup | null }) {
  const { t } = useTranslation('incidents');
  const navigate = useNavigate();
  const action = useGroupAction(incident.id);
  const canOperate = useCanOperate();
  const origin = useIncidentOrigin();
  const [open, setOpen] = useState(false);
  const [moving, setMoving] = useState(false);
  if (!group || group.member_count <= 1) return null;
  const primary = incident.id === group.primary_id;
  const lead = group.members.find(m => m.id === group.primary_id);
  const { firstActive, counts } = memberProgress(group.members, group.member_count);
  const title = t('group.title', { id: group.id });
  const leadLabel = t('group.primarySummary', { id: group.primary_id });
  const nowMs = Date.now();
  const swimlaneRows: WaterfallRow[] = group.members.flatMap(member => {
    const startMs = Date.parse(member.started_at);
    if (!Number.isFinite(startMs)) return [];
    const parsedEnd = Date.parse(member.resolved_at ?? member.closed_at ?? '');
    const endMs = Number.isFinite(parsedEnd) ? Math.max(startMs + 1, parsedEnd) : Math.max(startMs + 1, nowMs);
    const tone = member.status === 'firing' ? ('bad' as const) : member.status === 'acknowledged' ? ('warn' as const) : ('ok' as const);
    return [{
      key: String(member.id),
      label: `#${member.id} ${incidentTitle(member, t)}`,
      startMs,
      endMs,
      tone,
      detail: `${member.severity} · ${t(`status.${member.status}`)}`,
    }];
  });
  const swimlaneOrigin = swimlaneRows.length > 0 ? Math.min(...swimlaneRows.map(r => r.startMs)) : 0;
  return (
    <section aria-label={title} className="incident-membership">
      <GroupSummary
        className="py-1"
        title={<h2 className="m-0 text-sm font-semibold">{title}</h2>}
        count={<>
          {t('group.members', { count: group.member_count })}
          {counts && counts.active > 0 && <Badge tone="warn">{t('group.activeCount', { count: counts.active })}</Badge>}
        </>}
        metadata={<>
          {primary ? <span>{leadLabel}</span> : <Link to={`/incidents/${group.primary_id}`} state={origin} className="text-accent-fg hover:underline">{leadLabel}</Link>}
          {lead && <span>{t(`status.${lead.status}`)}</span>}
          <span>· {formatDuration(groupDuration(group))}</span>
          {counts && counts.resolved > 0 && <span>{t('group.resolvedCount', { count: counts.resolved })}</span>}
          {counts && counts.closed > 0 && <span>{t('group.closedCount', { count: counts.closed })}</span>}
        </>}
        actions={<Button variant="ghost" size="sm" aria-expanded={open} onClick={() => setOpen(prev => !prev)}>
          <ChevronRight size={14} aria-hidden className={cx('motion-base transition-transform', open && 'rotate-90')} />
          {open ? t('group.collapse') : t('group.expand')}
        </Button>}
      >
        {firstActive && (firstActive.id !== group.primary_id || firstActive.firing_count > 0 && firstActive.status !== 'firing') && (
          <ActiveMember member={firstActive} current={incident.id} />
        )}
      </GroupSummary>
      <Expand open={open}>
        <div className="mt-2 border-y border-line">
          {open && swimlaneRows.length > 0 && (
            <div className="border-b border-line px-4 py-2">
              <TimelineWaterfallChart
                sourceKey={`incident-group-${group.id}`}
                ariaLabel={t('charts.groupSwimlane')}
                title={t('charts.groupSwimlane')}
                rows={swimlaneRows}
                originMs={swimlaneOrigin}
                onRowClick={id => void navigate(`/incidents/${id}`, { state: origin })}
              />
            </div>
          )}
          <GroupMembers group={group} current={incident.id} />
          {canOperate && (
            <div className="flex flex-wrap justify-end gap-1 border-t border-line px-3 py-2">
              {!primary && <Button size="sm" variant="ghost" disabled={action.isPending} onClick={() => action.mutate({ action: 'primary' })}><Crown size={14} aria-hidden />{t('group.makePrimary')}</Button>}
              <Button size="sm" variant="ghost" disabled={action.isPending} onClick={() => setMoving(true)}><GitMerge size={14} aria-hidden />{t('group.move')}</Button>
              <MoveGroupDialog open={moving} onOpenChange={setMoving} incident={incident} group={group} />
              <Button size="sm" variant="ghost" disabled={action.isPending} onClick={() => action.mutate({ action: 'remove' })}><Undo2 size={14} aria-hidden />{t('group.remove')}</Button>
            </div>
          )}
        </div>
      </Expand>
      {action.isError && <p role="alert" className="border-t border-panel-2 px-4 py-2 text-[13px] text-bad">{action.error.message}</p>}
    </section>
  );
}
