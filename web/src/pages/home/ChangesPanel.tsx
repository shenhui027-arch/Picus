import type { UseQueryResult } from '@tanstack/react-query';
import type { TFunction } from 'i18next';
import { useMemo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import i18n from '../../i18n';
import { ApiError } from '../../lib/api';
import { dayKey, formatDateTime } from '../../lib/format';
import { BlockError, ChartSkeleton, InteractiveChartFrame, StatusDot, Tooltip, TrendComboChart, useArrivals, type PanelHeight, type PanelHeightBreak, type Tone, type TrendSeries } from '../../ui';
import { cx } from '../../ui/cx';
import { canVisitPath } from '../../app/nav';
import { settingsSections } from '../../app/settings';
import { useMe, useTimezone, type User } from '../../lib/session';
import { isManagedAction, useActionName } from '../actions/parts';
import { postmortemPath } from '../postmortem/api';
import { useHomeChangesSummary, type Change, type ChangeDailyPoint, type HomeChanges } from './api';
import { HomePanel, PanelFooter, panelLink, SkeletonRows, useAuditActionName, useDepartures } from './parts';

/** How many changes show before "more"; the feed holds up to 30. */
const folded = 10;

/** The page a configuration change belongs to, by the prefix of its audit action; null when there is nowhere to go. */
const configPages: [prefix: string, page: (id: number, postmortemId?: number) => string | null][] = [
  ['datasource.', () => '/settings/datasources'],
  ['workflow.', id => (id > 0 ? `/workflows/${id}` : '/workflows')],
  ['inspection.task.', id => (id > 0 ? `/inspections?task=${id}` : '/inspections')],
  ['alertrule.', () => '/incidents?view=rules'],
  ['device.', id => (id > 0 ? `/devices/hosts/${id}` : '/devices')],
  ['kube.cluster.', () => '/settings/kubernetes'],
  ['llm.', () => '/settings/models'],
  ['user.', () => '/settings/users'],
  ['notify.channel.', () => '/incidents?view=channels'],
  ['mcp.', () => '/mcp'],
  ['skills.', () => '/skills'],
  ['topology.snmp_profile.', () => '/settings/discovery'],
  ['topology.', () => '/topology'],
  ['imbot.', () => '/settings/imbot'],
  ['investigation.settings', () => '/settings/investigation'],
  ['postmortem.', (id, postmortemId) => (id > 0 ? postmortemPath(id, postmortemId) : '/incidents')],
];

/** Settings sections only admins can open, by path ("/settings/kubernetes"). */
const adminSettings = new Set(settingsSections.filter(section => section.adminOnly).map(section => `/settings/${section.path}`));

/** Where a non-admin goes instead of an admin-only settings section; absent means no link. */
const readerPages: Record<string, string> = { '/settings/kubernetes': '/kube' };

function target(change: Change, me: User | null | undefined): string | null {
  switch (change.kind) {
    case 'action': return `/approvals?scope=all&id=${change.id}`;
    case 'workflow': return `/workflows/${change.parent_id}/runs/${change.id}`;
    // Only the requester can work inside an open window; other operators go to the session list, and viewers have no terminal page.
    case 'terminal':
      if (!me || me.role === 'viewer') return null;
      return change.status === 'active' && change.actor === me.username ? `/terminal/w/${change.id}` : '/terminal';
    // Only in a machine's own feed, on its own page.
    case 'edge': return null;
    case 'config': {
      // A deleted object has no page of its own left; its list does, but a removed device has nowhere to go.
      if (change.action === 'device.remove') return null;
      const deleted = change.action.endsWith('.delete');
      const page = configPages.find(([prefix]) => change.action.startsWith(prefix))?.[1](deleted ? 0 : change.id, change.postmortem_id) ?? null;
      // The feed shows some configuration changes to every role; their settings page may still be admin-only.
      if (page && me?.role !== 'admin' && adminSettings.has(page)) return readerPages[page] ?? null;
      if (page && !canVisitPath(page, me?.role)) return null;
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
  const todayMs = Date.parse(today);
  const dayMs = Date.parse(day);
  const days = Number.isFinite(todayMs) && Number.isFinite(dayMs) ? Math.round((todayMs - dayMs) / 86_400_000) : NaN;
  const text = !Number.isFinite(days)
    ? formatDateTime(at, timezone) || '—'
    : days === 0
      ? formatDateTime(at, timezone, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
      : new Intl.RelativeTimeFormat(i18n.language, { numeric: 'auto', style: 'short' }).format(-days, 'day');
  return (
    <Tooltip content={formatDateTime(at, timezone)}>
      <time dateTime={at} tabIndex={0} className={cx('relative z-10 shrink-0 rounded-sm pt-px text-right text-xs tabular-nums text-dim outline-offset-2', i18n.language.startsWith('en') ? 'min-w-[62px]' : 'min-w-[52px]')}>{text}</time>
    </Tooltip>
  );
}

/** An Edge acting for itself (enrolling) is named by the subject already; system actors get localized names. */
function actorLabel(change: Change, t: TFunction<['home', 'actions', 'workflows']>): string {
  if (change.kind === 'edge' || change.actor.startsWith('edge')) return '';
  if (change.actor_name) return change.actor_name;
  switch (change.actor) {
    case '':
    case 'system':
      return t(change.kind === 'workflow' && change.action === 'schedule' ? 'changes.schedule' : 'changes.system');
    case 'ai':
      return t('changes.actors.ai');
    case 'workflow':
    case 'picus-workflow':
      return t('changes.actors.workflow');
    case 'picus-investigator':
      return t('changes.actors.investigator');
    default:
      return change.actor;
  }
}

/** Renders a localized sentence template while keeping each token's visual emphasis. */
function renderTemplate(template: string, tokens: { actor: string; what: string; subject: string; grants: string }): ReactNode {
  return template.split(/(\{\{(?:actor|what|subject|grants)\}\})/g).map((part, index) => {
    switch (part) {
      case '{{actor}}': return tokens.actor ? <span key={index} className="font-medium text-fg">{tokens.actor}</span> : null;
      case '{{what}}': return tokens.what ? <span key={index} className="text-muted">{tokens.what}</span> : null;
      case '{{subject}}': return tokens.subject ? <span key={index} className="break-words font-mono text-xs text-fg">{tokens.subject}</span> : null;
      case '{{grants}}': return tokens.grants ? <span key={index} className="text-fg">{tokens.grants}</span> : null;
      default: return part ? <span key={index} className="text-muted">{part}</span> : null;
    }
  });
}

function Row({ change, here, timezone, arrived, gone, onGone }: { change: Change; here?: string; timezone: string | undefined; arrived: boolean; gone: boolean; onGone: () => void }) {
  const { t } = useTranslation(['home', 'actions', 'workflows']);
  const actionName = useActionName();
  const auditName = useAuditActionName();
  const me = useMe().data;
  const link = target(change, me);
  // A change that points at the page it is listed on has nowhere new to go.
  const to = link === here ? null : link;
  const actor = actorLabel(change, t);
  // Most audit entries name their object by id only.
  const grants = (change.changed ?? []).map(grant => t(`changes.edge.grants.${grant}`, { defaultValue: grant })).join(t('todo.listSeparator'));
  const subject = change.subject || (change.kind === 'config' && change.id > 0 ? `#${change.id}` : '');
  const managed = change.kind === 'action' && isManagedAction(change.action);

  let what = '';
  let template = '{{what}}';
  switch (change.kind) {
    case 'edge':
      if (change.action === 'edge.scope' && grants) {
        template = t('changes.edge.scopeGrants');
      } else {
        what = auditName(change.action) ?? change.action;
      }
      break;
    case 'workflow': {
      const wfKey = ['manual', 'incident', 'schedule'].includes(change.action) ? change.action : 'other';
      if (subject) {
        template = t(`changes.workflowSentence.${wfKey}`);
      } else {
        what = t(`changes.workflow.${wfKey}`);
        template = t('changes.sentence.withoutSubject');
      }
      break;
    }
    case 'terminal':
      template = subject ? t('changes.terminal.onHost') : t('changes.terminal.withoutHost');
      break;
    case 'action': {
      if (managed) {
        what = actionName(change.action);
        template = t('changes.action.managedDecision');
      } else if (change.action === 'mcp.call') {
        template = subject ? t('changes.action.mcpCallSubject') : t('changes.action.mcpCall');
      } else {
        const verb = t(`changes.action.verbs.${change.action.replaceAll('.', '_')}`, { defaultValue: '' });
        if (verb) {
          what = verb;
          template = subject ? t('changes.action.onHost') : t('changes.sentence.withoutSubject');
        } else {
          what = actionName(change.action);
          template = subject ? t('changes.action.otherOnHost') : t('changes.action.otherWithoutHost');
        }
      }
      break;
    }
    case 'config': {
      what = auditName(change.action) ?? change.action;
      const custom = subject ? t(`changes.configSentence.${change.action.replaceAll('.', '_')}`, { defaultValue: '' }) : '';
      if (custom && (actor || !custom.includes('{{actor}}'))) template = custom;
      else if (actor && subject) template = t('changes.sentence.withSubject');
      else if (actor) template = t('changes.sentence.withoutSubject');
      else if (subject) template = t('changes.sentence.subjectOnly');
      break;
    }
  }

  const tone = managed ? (change.status === 'approved' ? 'ok' : 'bad') : change.kind === 'edge' ? edgeTone[change.action] : statusTone[change.status];
  const status = tone && change.kind !== 'edge' && (change.kind === 'workflow'
    ? t(`workflows:runStatus.${change.status}`, { defaultValue: change.status })
    : change.kind === 'terminal'
      ? t(`changes.terminal.${change.status}`, { defaultValue: change.status })
      : t(`actions:status.${change.status}`, { defaultValue: change.status }));
  const sentence = renderTemplate(template, { actor, what, subject, grants });
  return (
    <li
      className={cx(
        'group relative flex gap-2 px-4 py-2 text-[13px] leading-5',
        to && 'motion-fast transition-colors hover:bg-panel-2 has-[a:focus-visible]:bg-panel-2 has-[a:focus-visible]:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]',
        arrived && 'ui-reveal',
        gone && 'ui-leave',
      )}
      onAnimationEnd={gone ? event => { if (event.target === event.currentTarget) onGone(); } : undefined}
    >
      <When at={change.at} timezone={timezone} />
      {/* The rail: a dot per change on a thin line, coloured when the change failed or is still going. */}
      <span aria-hidden className="relative flex w-1.5 shrink-0 justify-center">
        <span className="absolute -bottom-2 -top-2 w-px bg-line group-first:top-2.5 group-last:bottom-auto group-last:h-4.5" />
        <StatusDot tone={tone ?? 'neutral'} size="xs" className="relative mt-[7px]" />
      </span>
      <span className="line-clamp-2 min-w-0 flex-1">
        {to ? <Link to={to} data-quiet-focus className="after:absolute after:inset-0 after:content-['']">{sentence}</Link> : sentence}
        {status && <span className={cx('ml-1.5 whitespace-nowrap text-xs', tone === 'bad' ? 'text-bad' : tone === 'warn' ? 'text-warn' : tone === 'ok' ? 'text-ok' : 'text-info')}>{status}</span>}
      </span>
    </li>
  );
}

const maxFeedItems = 30;

function deriveChangesDaily(
  data: HomeChanges | undefined,
  timezone: string | undefined,
  days = 7,
  now = new Date(),
): ChangeDailyPoint[] | null {
  if (!data?.items) return null;
  if ((data.sources ?? []).some(s => s.state === 'error')) return null;
  if (data.items.length >= maxFeedItems) return null;
  const dates: string[] = [];
  for (let i = days - 1; i >= 0; i--) {
    dates.push(dayKey(new Date(now.getTime() - i * 86_400_000), timezone));
  }
  const byDate = new Map(dates.map(date => [date, { date, action: 0, workflow: 0, config: 0, failed: 0 }]));
  for (const item of data.items) {
    const pt = byDate.get(dayKey(item.at, timezone));
    if (!pt) continue;
    if (item.kind === 'action') pt.action += 1;
    else if (item.kind === 'workflow') pt.workflow += 1;
    else if (item.kind === 'config') pt.config += 1;
    if (item.status === 'failed' || item.status === 'rejected') pt.failed += 1;
  }
  return dates.map(d => byDate.get(d)!);
}

function ChangesTrend({ data, timezone, defaultCollapsed = false }: { data: HomeChanges | undefined; timezone: string | undefined; defaultCollapsed?: boolean }) {
  const { t } = useTranslation('home');
  const summary = useHomeChangesSummary(7, timezone, true);
  const missingApi = summary.error instanceof ApiError && summary.error.status === 404;
  const fallback = useMemo(
    () => (missingApi ? deriveChangesDaily(data, timezone, 7) : null),
    [data, missingApi, timezone],
  );
  const daily = summary.data?.daily ?? fallback;
  const dates = useMemo(() => daily?.map(p => (p.date.length >= 10 ? p.date.slice(5) : p.date)) ?? [], [daily]);
  const series = useMemo<TrendSeries[]>(() => {
    if (!daily) return [];
    return [
      { name: t('charts.series.action'), type: 'bar', stack: 'chg', tone: 'accent', data: daily.map(p => p.action) },
      { name: t('charts.series.workflow'), type: 'bar', stack: 'chg', tone: 'info', data: daily.map(p => p.workflow) },
      { name: t('charts.series.config'), type: 'bar', stack: 'chg', tone: 'neutral', data: daily.map(p => p.config) },
      { name: t('charts.series.failed'), type: 'line', tone: 'bad', data: daily.map(p => p.failed), showSymbol: true },
    ];
  }, [daily, t]);

  if (summary.isError && !missingApi && !summary.data) return null;
  return (
    <div className="border-b border-line px-4 py-2.5">
      <InteractiveChartFrame title={t('charts.changesTrend')} collapsible defaultCollapsed={defaultCollapsed} showTableToggle={false}>
        {summary.isPending && !summary.data ? (
          <ChartSkeleton variant="bar" height={165} />
        ) : missingApi && !fallback ? (
          <p className="m-0 py-1 text-xs text-muted">{t('charts.changesUnavailable')}</p>
        ) : daily ? (
          <>
            {missingApi && fallback && (
              <p className="mb-1.5 text-xs text-muted">{t('charts.changesFallback')}</p>
            )}
            <TrendComboChart
              sourceKey="home-changes-7d"
              ariaLabel={t('charts.changesTrend')}
              dates={dates}
              series={series}
              height={165}
              yAxis={[{ minInterval: 1 }]}
            />
          </>
        ) : null}
      </InteractiveChartFrame>
    </div>
  );
}

/** The change feed: the site's on the home page, one machine's on its page (`here` is that page, `hint` what the feed covers). */
export function ChangesPanel({ query, scrollHeight, scrollAt, className, hint, here, limit = folded, showTrend = false, defaultTrendCollapsed }: {
  query: UseQueryResult<HomeChanges>;
  scrollHeight?: PanelHeight;
  scrollAt?: PanelHeightBreak;
  className?: string;
  hint?: string;
  here?: string;
  limit?: number;
  showTrend?: boolean;
  defaultTrendCollapsed?: boolean;
}) {
  const { t } = useTranslation('home');
  const timezone = useTimezone();
  const [open, setOpen] = useState(false);
  const { data } = query;
  const items = data ? (data.items ?? []).slice(0, scrollHeight || open ? undefined : limit) : undefined;
  const key = (change: Change) => `${change.kind}:${change.id}:${change.action}:${change.at}`;
  const arrived = useArrivals(items?.map(key));
  const { rows, done } = useDepartures(items, key);
  const failed = (data?.sources ?? []).filter(source => source.state === 'error').map(source => t(`changes.sources.${source.name}`));
  const hidden = scrollHeight ? 0 : Math.max(0, (data?.items?.length ?? 0) - limit);
  return (
    <HomePanel
      title={t('changes.title')}
      hint={hint}
      scrollHeight={scrollHeight}
      scrollAt={scrollAt}
      warning={failed.length > 0 ? t('changes.sourcesFailed', { sources: failed.join(t('todo.listSeparator')) }) : data && query.isError ? t('stale') : undefined}
      action={!scrollHeight && hidden > 0 && open ? (
        <button type="button" onClick={() => setOpen(false)} className={cx(panelLink, 'text-xs')}>
          {t('changes.less')}
        </button>
      ) : undefined}
      className={className}
    >
      {showTrend && <ChangesTrend data={data} timezone={timezone} defaultCollapsed={defaultTrendCollapsed ?? scrollHeight === 'fill'} />}
      {items ? (
        rows.length === 0 ? (
          failed.length > 0 || query.isError ? <BlockError message={t('loadFailed')} retryLabel={t('retry')} onRetry={() => void query.refetch()} /> : <p role="status" className="px-4 py-4 text-[13px] text-muted">{t('changes.none')}</p>
        ) : (
          <div className="flex flex-1 flex-col">
            <ul className={cx('py-1.5', scrollAt === 'max' && 'flex grow flex-col [&>li]:max-h-16 [&>li]:grow')}>
              {rows.map(({ item, key: id, gone }) => <Row key={id} change={item} here={here} timezone={timezone} arrived={arrived(id)} gone={gone} onGone={() => done(id)} />)}
            </ul>
            {hidden > 0 && (
              <PanelFooter className={open ? 'justify-end' : undefined}>
                {!open && <span className="tabular-nums text-dim">{t('moreCount', { count: hidden })}</span>}
                <button
                  type="button"
                  onClick={() => setOpen(value => !value)}
                  className={cx(panelLink, 'text-xs whitespace-nowrap')}
                >
                  {open ? t('changes.less') : t('viewAll')}
                </button>
              </PanelFooter>
            )}
          </div>
        )
      ) : query.isError ? (
        <BlockError message={t('loadFailed')} retryLabel={t('retry')} onRetry={() => void query.refetch()} />
      ) : (
        <SkeletonRows rows={3} />
      )}
    </HomePanel>
  );
}
