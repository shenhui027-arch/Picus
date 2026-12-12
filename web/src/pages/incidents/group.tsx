import type { TFunction } from 'i18next';
import { ChevronRight, Crown, GitMerge, Repeat2, Undo2 } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { GroupSummary } from '../../../packages/ui/src/detail.js';
import { formatDuration } from '../../lib/format';
import { useCanOperate } from '../../lib/session';
import { Badge, BlockError, Button, Expand, Input, Popover, PopoverContent, PopoverTrigger, SkeletonRows, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { useGroupAction, useIncidentGroups, type GroupMember, type Incident, type IncidentGroup, type Reason } from './api';
import { useIncidentOrigin } from './origin';
import { incidentTitle, IncidentStatusPill, SeverityBadge } from './parts';

/** One reason in the reader's language. `t` is the incidents namespace. */
export function reasonText(reason: Reason, t: TFunction): string {
  const params = reason.params ?? {};
  const path = Array.isArray(params.path) ? (params.path as string[]).join(' → ') : '';
  const labels = Array.isArray(params.labels) ? (params.labels as string[]).join(', ') : '';
  const seconds = typeof params.seconds === 'number' ? params.seconds : 0;
  return t(`group.reason.${reason.code}`, {
    defaultValue: reason.code,
    path,
    labels,
    label: params.label ?? '',
    value: params.value ?? '',
    gap: formatDuration(seconds * 1000),
    count: typeof params.dependents === 'number' ? params.dependents : 0,
    id: params.via ?? '',
    ref: params.ref ?? '',
  });
}

/** The main reason of a membership: its strongest signal (the others only add to it). */
function mainReason(member: GroupMember): Reason | undefined {
  return member.reasons.find(r => !['shared_labels', 'close_in_time', 'topology_unknown'].includes(r.code)) ?? member.reasons[0];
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

/** Why a member is in the group, in one line, with the member it relates to. */
function Why({ group, member }: { group: IncidentGroup; member: GroupMember }) {
  const { t } = useTranslation('incidents');
  const origin = useIncidentOrigin();
  const main = mainReason(member);
  const unknown = member.reasons.some(r => r.code === 'topology_unknown');
  if (!main) return null;
  const other = group.members.find(m => m.id === member.related_to);
  return (
    <span className="text-muted">
      {reasonText(main, t)}
      {other && <> · <Link to={`/incidents/${other.id}`} state={origin} className="relative z-10 text-muted underline decoration-line-strong underline-offset-2 hover:text-fg">#{other.id}</Link></>}
      {member.source === 'manual' && <> · {t('group.source.manual')}</>}
      {member.source === 'investigation' && <> · {t('group.source.investigation')}</>}
      {unknown && main.code !== 'topology_unknown' && <> · <span className="text-dim">{t('group.reason.topology_unknown')}</span></>}
    </span>
  );
}

/** The members of a group as compact rows; the current incident (on its detail page) is marked, not linked. */
export function GroupMembers({ group, current, className }: { group: IncidentGroup; current?: number; className?: string }) {
  const { t } = useTranslation('incidents');
  const origin = useIncidentOrigin();
  return (
    <ul className={cx('text-[13px] leading-5', className)}>
      {group.members.map(member => {
        const primary = member.id === group.primary_id;
        const title = incidentTitle(member, t);
        return (
          <li key={member.id} className={cx('ui-reveal relative flex items-start gap-2.5 border-t border-panel-2 px-4 py-2 first:border-t-0', member.id === current && 'bg-selected')}>
            <span className="incident-severity mt-px shrink-0"><SeverityBadge severity={member.severity} /></span>
            <span className="min-w-0 flex-1">
              <span className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                {member.id === current
                  ? <span className="font-medium">{title}</span>
                  : <Link to={`/incidents/${member.id}`} state={origin} className="font-medium text-fg hover:underline">{title}</Link>}
                {primary && (
                  <Tooltip content={group.primary_pinned ? t('group.pinned') : t('group.primaryTip')}>
                    <span tabIndex={0} className="inline-flex rounded"><Badge tone="accent"><Crown size={11} aria-hidden className="mr-0.5 inline align-[-1px]" />{t('group.primary')}</Badge></span>
                  </Tooltip>
                )}
                <FlappingBadge member={member} />
              </span>
              {(member.reasons.length > 0 || member.source !== 'auto') && <span className="block text-xs"><Why group={group} member={member} /></span>}
            </span>
            <span className="flex max-w-[55%] shrink-0 flex-wrap items-center justify-end gap-2 text-xs tabular-nums text-dim">
              {offset(group, member)}
              <IncidentStatusPill status={member.status} incident={member} />
            </span>
          </li>
        );
      })}
      {group.member_count > group.members.length && (
        <li className="border-t border-panel-2 px-4 py-2 text-xs text-dim">{t('group.more', { count: group.member_count - group.members.length })}</li>
      )}
    </ul>
  );
}

/** Picks another going-on group to put the incident into. */
function MoveTo({ incident, group }: { incident: Incident; group: IncidentGroup | null }) {
  const { t } = useTranslation('incidents');
  const [open, setOpen] = useState(false);
  const groups = useIncidentGroups({ status: 'firing,acknowledged', severity: '', page: 1 }, open);
  const action = useGroupAction(incident.id);
  const [typed, setTyped] = useState('');
  const choices = (groups.data?.items ?? []).filter(g => g.id !== group?.id);
  const typedId = /^#?\d+$/.test(typed.trim()) ? Number(typed.trim().replace('#', '')) : 0;
  const moveTo = (groupId: number) => action.mutate({ action: 'move', groupId }, { onSuccess: () => { setOpen(false); setTyped(''); } });
  return (
    <Popover open={open} onOpenChange={next => { action.reset(); setOpen(next); }}>
      <PopoverTrigger asChild>
        <Button size="sm" variant="ghost"><GitMerge size={14} aria-hidden />{t('group.move')}</Button>
      </PopoverTrigger>
      <PopoverContent className="w-80 p-1.5">
        {/* Any group by its number, also one not going on or not on the first page. */}
        <form
          className="flex items-center gap-1.5 p-1"
          onSubmit={event => { event.preventDefault(); if (typedId > 0) moveTo(typedId); }}
        >
          <Input
            value={typed}
            onChange={event => { action.reset(); setTyped(event.target.value); }}
            inputMode="numeric"
            placeholder={t('group.groupNumber')}
            aria-label={t('group.groupNumber')}
            aria-invalid={typed.trim() !== '' && typedId === 0}
            className="tabular-nums"
          />
          <Button type="submit" disabled={typedId === 0 || action.isPending}>{t('group.moveConfirm')}</Button>
        </form>
        {groups.isPending && <SkeletonRows rows={2} />}
        {groups.isError && !groups.data && (
          <BlockError message={groups.error.message} retryLabel={t('list.retry')} onRetry={() => void groups.refetch()} />
        )}
        {groups.data && choices.length === 0 && <p className="px-2 py-1.5 text-muted">{t('group.noTargets')}</p>}
        <ul className="max-h-72 overflow-y-auto">
          {choices.map(g => {
            const primary = g.members[0];
            return (
              <li key={g.id}>
                <button
                  type="button"
                  disabled={action.isPending}
                  onClick={() => moveTo(g.id)}
                  className="motion-fast flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left transition-colors hover:bg-panel-2 disabled:opacity-50"
                >
                  <SeverityBadge severity={g.severity} />
                  <span className="min-w-0 flex-1 truncate">{primary ? incidentTitle(primary, t) : `#${g.id}`}</span>
                  {g.member_count > 1 && <span className="shrink-0 text-xs text-dim">{t('group.members', { count: g.member_count })}</span>}
                </button>
              </li>
            );
          })}
        </ul>
        {action.isError && <p role="alert" className="px-2 py-1.5 text-bad">{action.error.message}</p>}
      </PopoverContent>
    </Popover>
  );
}

// The list may return a prefix of the group. Only report totals for a complete set.
export function memberProgress<T extends Pick<GroupMember, 'status'>>(members: readonly T[], total: number) {
  const active = members.filter(m => m.status === 'firing' || m.status === 'acknowledged');
  const counts = members.length === total ? {
    active: active.length,
    resolved: members.filter(m => m.status === 'resolved').length,
    closed: members.filter(m => m.status === 'closed').length,
  } : null;
  return { firstActive: active[0], counts };
}

export function GroupPanel({ incident, group }: { incident: Incident; group: IncidentGroup | null }) {
  const { t } = useTranslation('incidents');
  const action = useGroupAction(incident.id);
  const canOperate = useCanOperate();
  const origin = useIncidentOrigin();
  const [open, setOpen] = useState(false);
  if (!group || group.member_count <= 1) return null;
  const primary = incident.id === group.primary_id;
  const lead = group.members.find(m => m.id === group.primary_id);
  const { firstActive, counts } = memberProgress(group.members, group.member_count);
  const lastPrimary = group.log?.find(entry => entry.kind === 'primary');
  const title = t('group.title', { id: group.id });
  const leadLabel = t('group.primarySummary', { id: group.primary_id });
  return (
    <section aria-label={title} className="rounded-[var(--radius-panel)] border border-line bg-panel">
      <GroupSummary
        className="px-4 py-3"
        title={<h2 className="m-0 text-sm font-semibold">{title}</h2>}
        count={t('group.members', { count: group.member_count })}
        metadata={<>
          {primary ? <span>{leadLabel}</span> : <Link to={`/incidents/${group.primary_id}`} state={origin} className="text-accent-fg hover:underline">{leadLabel}</Link>}
          {lead && <span>{t(`status.${lead.status}`)}</span>}
          <span>· {formatDuration(groupDuration(group))}</span>
        </>}
        status={counts && <>
          {counts.active > 0 && <Badge tone="warn">{t('group.activeCount', { count: counts.active })}</Badge>}
          {counts.resolved > 0 && <span className="text-xs text-muted">{t('group.resolvedCount', { count: counts.resolved })}</span>}
          {counts.closed > 0 && <span className="text-xs text-muted">{t('group.closedCount', { count: counts.closed })}</span>}
        </>}
        actions={<Button variant="ghost" size="sm" aria-expanded={open} onClick={() => setOpen(prev => !prev)}>
          <ChevronRight size={14} aria-hidden className={cx('motion-base transition-transform', open && 'rotate-90')} />
          {open ? t('group.collapse') : t('group.expand')}
        </Button>}
      >
        {firstActive && firstActive.id !== group.primary_id && firstActive.id !== incident.id && (
          <Link to={`/incidents/${firstActive.id}`} state={origin} className="block text-accent-fg hover:underline">
            {t('group.activeMember', { id: firstActive.id })} · {incidentTitle(firstActive, t)}
          </Link>
        )}
      </GroupSummary>
      <Expand open={open}>
        <div className="border-t border-line">
          <GroupMembers group={group} current={incident.id} />
          {lastPrimary?.detail.reason && (
            <p className="border-t border-panel-2 px-4 py-2 text-xs text-muted">
              {t('group.primaryBecause', { reason: reasonText(lastPrimary.detail.reason, t) })}
            </p>
          )}
          {canOperate && (
            <div className="flex flex-wrap justify-end gap-1 border-t border-line px-3 py-2">
              {!primary && <Button size="sm" variant="ghost" disabled={action.isPending} onClick={() => action.mutate({ action: 'primary' })}><Crown size={14} aria-hidden />{t('group.makePrimary')}</Button>}
              <MoveTo incident={incident} group={group} />
              <Button size="sm" variant="ghost" disabled={action.isPending} onClick={() => action.mutate({ action: 'remove' })}><Undo2 size={14} aria-hidden />{t('group.remove')}</Button>
            </div>
          )}
        </div>
      </Expand>
      {action.isError && <p role="alert" className="border-t border-panel-2 px-4 py-2 text-[13px] text-bad">{action.error.message}</p>}
    </section>
  );
}
