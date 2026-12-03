import type { TFunction } from 'i18next';
import { ChevronRight, Crown, GitMerge, Repeat2, Undo2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatDuration } from '../../lib/format';
import { useMe } from '../../lib/session';
import { Badge, Button, Input, Popover, PopoverContent, PopoverTrigger, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { Expand } from '../mcp/parts';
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
  const main = mainReason(member);
  const unknown = member.reasons.some(r => r.code === 'topology_unknown');
  if (!main) return null;
  const other = group.members.find(m => m.id === member.related_to);
  const origin = useIncidentOrigin();
  return (
    <span className="text-muted">
      {reasonText(main, t)}
      {other && <> · <Link to={`/incidents/${other.id}`} state={origin} className="relative z-10 text-muted underline decoration-line-strong underline-offset-2 hover:text-fg">#{other.id}</Link></>}
      {member.source === 'manual' && <> · {t('group.source.manual')}</>}
      {member.source === 'investigation' && <> · {t('group.source.investigation')}</>}
      {unknown && <> · <span className="text-dim">{t('group.reason.topology_unknown')}</span></>}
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
          <li key={member.id} className={cx('ui-reveal relative flex items-start gap-2.5 border-t border-panel-2 px-4 py-2 first:border-t-0', member.id === current && 'bg-panel-2/50 shadow-[inset_2px_0_0_var(--color-accent-fg)]')}>
            <span className="mt-px w-[26px] shrink-0"><SeverityBadge severity={member.severity} /></span>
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
function MoveTo({ incident, group, variant = 'ghost' }: { incident: Incident; group: IncidentGroup | null; variant?: 'ghost' | 'secondary' }) {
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
        <Button size="sm" variant={variant}><GitMerge size={14} aria-hidden />{t('group.move')}</Button>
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
          <Button type="submit" size="sm" disabled={typedId === 0 || action.isPending}>{t('group.moveConfirm')}</Button>
        </form>
        {groups.isPending && <div className="ui-skeleton m-1.5 h-5 rounded-md" />}
        {groups.isError && !groups.data && (
          <div role="alert" className="flex items-center justify-between gap-2 px-2 py-1.5 text-xs text-bad">
            <span className="min-w-0 break-words">{groups.error.message}</span>
            <Button size="sm" variant="ghost" onClick={() => void groups.refetch()}>{t('list.retry')}</Button>
          </div>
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

/**
 * The fault group on an incident's page. A group of one shows nothing but, for those who may, a way
 * to put the incident into another group.
 */
export function GroupPanel({ incident, group }: { incident: Incident; group: IncidentGroup | null }) {
  const { t } = useTranslation('incidents');
  const me = useMe();
  const action = useGroupAction(incident.id);
  const canOperate = me.data?.role === 'admin' || me.data?.role === 'operator';
  const alone = !group || group.member_count <= 1;
  const primary = Boolean(group && incident.id === group.primary_id);
  const [open, setOpen] = useState(!primary);
  useEffect(() => {
    setOpen(!primary);
  }, [incident.id, primary]);
  if (alone) return null;
  const lastPrimary = group.log?.find(entry => entry.kind === 'primary');
  return (
    <section aria-label={t('group.title', { id: group.id })} className="rounded-[10px] border border-line bg-panel">
      <div className="flex flex-wrap items-center gap-2 px-4 py-2.5">
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen(prev => !prev)}
          className="motion-fast flex min-w-0 flex-1 items-center gap-2 rounded-md py-0.5 text-left transition-colors hover:text-accent-fg"
        >
          <ChevronRight size={14} aria-hidden className={cx('motion-base shrink-0 text-dim transition-transform', open && 'rotate-90')} />
          <h2 className="m-0 text-sm font-semibold text-fg">{t('group.title', { id: group.id })}</h2>
          <span className="truncate text-xs font-normal text-dim">
            · {t('group.members', { count: group.member_count })} · {formatDuration(groupDuration(group))}
          </span>
          <Badge tone="accent">{t('group.primarySummary', { id: group.primary_id })}</Badge>
          <span className="sr-only">{open ? t('group.collapse') : t('group.expand')}</span>
        </button>
        {canOperate && open && (
          <span className="flex flex-wrap items-center gap-1">
            {!primary && <Button size="sm" variant="ghost" disabled={action.isPending} onClick={() => action.mutate({ action: 'primary' })}><Crown size={14} aria-hidden />{t('group.makePrimary')}</Button>}
            <MoveTo incident={incident} group={group} />
            <Button size="sm" variant="ghost" disabled={action.isPending} onClick={() => action.mutate({ action: 'remove' })}><Undo2 size={14} aria-hidden />{t('group.remove')}</Button>
          </span>
        )}
      </div>
      <Expand open={open}>
        <div className="border-t border-panel-2">
          <GroupMembers group={group} current={incident.id} />
          {lastPrimary?.detail.reason && (
            <p className="border-t border-panel-2 px-4 py-2 text-xs text-dim">
              {t('group.primaryBecause', { reason: reasonText(lastPrimary.detail.reason, t) })}
            </p>
          )}
        </div>
      </Expand>
      {action.isError && <p role="alert" className="border-t border-panel-2 px-4 py-2 text-[13px] text-bad">{action.error.message}</p>}
    </section>
  );
}

/** For a lone incident: the one correction that makes sense, putting it into another group. */
export function JoinGroup({ incident, group }: { incident: Incident; group: IncidentGroup | null }) {
  const me = useMe();
  const canOperate = me.data?.role === 'admin' || me.data?.role === 'operator';
  if (!canOperate || (group && group.member_count > 1)) return null;
  return <MoveTo incident={incident} group={group} variant="secondary" />;
}
