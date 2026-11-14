import type { UseQueryResult } from '@tanstack/react-query';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import i18n from '../../i18n';
import { dayKey, formatDateTime } from '../../lib/format';
import { Tooltip, useArrivals, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { settingsSections } from '../../app/settings';
import { useMe } from '../../lib/session';
import { useActionName } from '../actions/parts';
import { useTimezone } from '../incidents/time';
import type { Change, HomeChanges } from './api';
import { Dot, HomePanel, PanelError, panelLink, Quiet, SkeletonRows, useDepartures } from './parts';

/** How many changes show before "more"; the feed holds up to 30. */
const folded = 10;

/** The page a configuration change belongs to, by the prefix of its audit action; null when there is nowhere to go. */
const configPages: [prefix: string, page: (id: number) => string | null][] = [
  ['datasource.', () => '/settings/datasources'],
  ['workflow.', id => (id > 0 ? `/workflows/${id}` : '/workflows')],
  ['inspection.task.', id => (id > 0 ? `/inspections?task=${id}` : '/inspections')],
  ['alertrule.', () => '/alert-rules'],
  ['device.', id => (id > 0 ? `/devices/hosts/${id}` : '/devices')],
  ['kube.cluster.', () => '/settings/kubernetes'],
  ['llm.', () => '/settings/models'],
  ['user.', () => '/settings/users'],
  ['notify.channel.', () => '/settings/channels'],
  ['mcp.', () => '/mcp'],
  ['skills.', () => '/skills'],
  ['topology.snmp_profile.', () => '/settings/discovery'],
  ['topology.', () => '/topology'],
  ['imbot.', () => '/settings/imbot'],
  ['investigation.settings', () => '/settings/investigation'],
  ['postmortem.', id => (id > 0 ? `/incidents/${id}?tab=postmortem` : '/incidents')],
];

/** Settings sections only admins can open, by path ("/settings/kubernetes"). */
const adminSettings = new Set(settingsSections.filter(section => section.adminOnly).map(section => `/settings/${section.path}`));

/** Where a non-admin goes instead of an admin-only settings section; absent means no link. */
const readerPages: Record<string, string> = { '/settings/kubernetes': '/kube' };

function target(change: Change, admin: boolean): string | null {
  switch (change.kind) {
    case 'action': return `/approvals?scope=all&id=${change.id}`;
    case 'workflow': return `/workflows/${change.parent_id}/runs/${change.id}`;
    // An open window is worked in; an ended one only has its recordings, listed on the terminal page.
    case 'terminal': return change.status === 'active' ? `/terminal/w/${change.id}` : '/terminal';
    // Only in a machine's own feed, on its own page.
    case 'edge': return null;
    case 'config': {
      // A deleted object has no page of its own left; its list does, but a removed device has nowhere to go.
      if (change.action === 'device.remove') return null;
      const deleted = change.action.endsWith('.delete');
      const page = configPages.find(([prefix]) => change.action.startsWith(prefix))?.[1](deleted ? 0 : change.id) ?? null;
      // The feed shows some configuration changes to every role; their settings page may still be admin-only.
      if (page && !admin && adminSettings.has(page)) return readerPages[page] ?? null;
      return page;
    }
  }
}

/** An Edge going silent is worth a glance; its other events are routine. */
const edgeTone: Record<string, Tone> = { 'edge.offline': 'warn' };

const statusTone: Record<string, Tone> = { failed: 'bad', unknown: 'warn', interrupted: 'warn', running: 'info', queued: 'info', waiting: 'info', active: 'info' };

/** The clock for today, a relative day before that ("昨天", "3 天前"); the full moment on hover. */
function When({ at, timezone }: { at: string; timezone: string | undefined }) {
  const today = dayKey(new Date(), timezone);
  const day = dayKey(at, timezone);
  const days = Math.round((Date.parse(today) - Date.parse(day)) / 86_400_000);
  const text = days === 0
    ? formatDateTime(at, timezone, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
    : new Intl.RelativeTimeFormat(i18n.language, { numeric: 'auto', style: 'short' }).format(-days, 'day');
  return (
    <Tooltip content={formatDateTime(at, timezone)}>
      <time dateTime={at} tabIndex={0} className={cx('relative z-10 shrink-0 truncate rounded-sm pt-px text-right text-xs tabular-nums text-dim outline-offset-2', i18n.language.startsWith('en') ? 'w-[62px]' : 'w-10')}>{text}</time>
    </Tooltip>
  );
}

function Row({ change, here, timezone, arrived, gone, onGone }: { change: Change; here?: string; timezone: string | undefined; arrived: boolean; gone: boolean; onGone: () => void }) {
  const { t } = useTranslation(['home', 'actions', 'workflows']);
  const actionName = useActionName();
  const link = target(change, useMe().data?.role === 'admin');
  // A change that points at the page it is listed on has nowhere new to go.
  const to = link === here ? null : link;
  // An Edge acting for itself (enrolling) is named by the subject already; the sentence goes without it.
  const actor = change.kind === 'edge' || change.actor.startsWith('edge') ? '' : change.actor_name || change.actor || t(change.kind === 'workflow' && change.action === 'schedule' ? 'changes.schedule' : 'changes.system');
  const what = change.kind === 'action'
    ? actionName(change.action)
    : change.kind === 'workflow'
      ? t(`changes.workflow.${change.action}`, { defaultValue: t('changes.workflow.other') })
      : change.kind === 'terminal'
        ? t('changes.terminal.window')
        : change.kind === 'edge'
          ? t(`changes.edge.${change.action.slice('edge.'.length)}`, { defaultValue: change.action })
          : t(`changes.config.${change.action.replaceAll('.', '_')}`, { defaultValue: change.action });
  const tone = change.kind === 'edge' ? edgeTone[change.action] : statusTone[change.status];
  const status = tone && change.kind !== 'edge' && (change.kind === 'workflow'
    ? t(`workflows:runStatus.${change.status}`, { defaultValue: change.status })
    : change.kind === 'terminal'
      ? t(`changes.terminal.${change.status}`, { defaultValue: change.status })
      : t(`actions:status.${change.status}`, { defaultValue: change.status }));
  // Most audit entries name their object by id only.
  const grants = (change.changed ?? []).map(grant => t(`changes.edge.grants.${grant}`, { defaultValue: grant })).join(t('todo.listSeparator'));
  const subject = change.subject || (change.kind === 'config' && change.id > 0 ? `#${change.id}` : '');
  const sentence = (
    <>
      {actor && <><span className="font-medium text-fg">{actor}</span> </>}<span className="text-muted">{what}</span>
      {subject && <> <span className="break-words font-mono text-xs text-fg">{subject}</span></>}
      {grants && <> <span className="text-fg">{grants}</span></>}
    </>
  );
  return (
    <li
      className={cx('group relative flex gap-2 px-4 py-2 text-[13px] leading-5', to && 'motion-fast transition-colors hover:bg-panel-2 has-[a:focus-visible]:bg-panel-2', arrived && 'ui-reveal', gone && 'ui-leave')}
      onAnimationEnd={gone ? onGone : undefined}
    >
      <When at={change.at} timezone={timezone} />
      {/* The rail: a dot per change on a thin line, coloured when the change failed or is still going. */}
      <span aria-hidden className="relative flex w-1.5 shrink-0 justify-center">
        <span className="absolute -bottom-2 -top-2 w-px bg-line group-first:top-2.5 group-last:bottom-auto group-last:h-4.5" />
        <Dot tone={tone ?? 'neutral'} className="relative mt-[7px]" />
      </span>
      <span className="line-clamp-2 min-w-0 flex-1">
        {to ? <Link to={to} data-quiet-focus className="after:absolute after:inset-0 after:content-['']">{sentence}</Link> : sentence}
        {status && <span className={cx('ml-1.5 whitespace-nowrap text-xs', tone === 'bad' ? 'text-bad' : tone === 'warn' ? 'text-warn' : 'text-info')}>{status}</span>}
      </span>
    </li>
  );
}

/** The change feed: the site's on the home page, one machine's on its page (`here` is that page, `hint` what the feed covers). */
export function ChangesPanel({ query, className, hint, here }: { query: UseQueryResult<HomeChanges>; className?: string; hint?: string; here?: string }) {
  const { t } = useTranslation('home');
  const timezone = useTimezone();
  const [open, setOpen] = useState(false);
  const { data } = query;
  const items = data ? (data.items ?? []).slice(0, open ? undefined : folded) : undefined;
  const key = (change: Change) => `${change.kind}:${change.id}:${change.action}:${change.at}`;
  const arrived = useArrivals(items?.map(key));
  const { rows, done } = useDepartures(items, key);
  const failed = (data?.sources ?? []).filter(source => source.state === 'error').map(source => t(`changes.sources.${source.name}`));
  const hidden = (data?.items?.length ?? 0) - folded;
  return (
    <HomePanel
      title={t('changes.title')}
      hint={hint}
      warning={failed.length > 0 ? t('changes.sourcesFailed', { sources: failed.join(t('todo.listSeparator')) }) : data && query.isError ? t('stale') : undefined}
      action={hidden > 0 && <button type="button" onClick={() => setOpen(value => !value)} className={panelLink}>{open ? t('changes.less') : t('changes.more', { count: hidden })}</button>}
      className={className}
    >
      {items ? (
        rows.length === 0 ? (
          failed.length > 0 ? <PanelError onRetry={() => void query.refetch()} /> : <Quiet>{t('changes.none')}</Quiet>
        ) : (
          <ul className="py-1.5">
            {rows.map(({ item, key: id, gone }) => <Row key={id} change={item} here={here} timezone={timezone} arrived={arrived(id)} gone={gone} onGone={() => done(id)} />)}
          </ul>
        )
      ) : query.isError ? (
        <PanelError onRetry={() => void query.refetch()} />
      ) : (
        <SkeletonRows rows={4} />
      )}
    </HomePanel>
  );
}
