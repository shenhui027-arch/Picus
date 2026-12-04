import type { UseQueryResult } from '@tanstack/react-query';
import { Activity, Bell, ClipboardCheck, Flame, Server, type LucideIcon } from 'lucide-react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import type { ComponentStatus } from '../../lib/session';
import { Count, Swap } from '../../ui';
import { cx } from '../../ui/cx';
import { useRestartSummary } from '../restarts/api';
import type { HomeAssets, HomeIncidents, HomeTodo } from './api';

type Note = { text: string; tone?: 'bad' | 'warn' | 'quiet' } | null;
const noteColor = { bad: 'text-bad-text', warn: 'text-warn', quiet: 'text-muted' };

const tileSurface = {
  bad: 'border-bad-line bg-bad-soft hover:border-bad',
  warn: 'border-warn/40 bg-warn-soft/20 hover:border-warn/70',
  accent: 'border-accent-fg/40 bg-accent-soft/25 hover:border-accent-fg/70',
  neutral: 'border-line bg-panel hover:border-line-strong hover:bg-panel-2/50',
};
const tileLabelColor = {
  bad: 'text-bad-text',
  warn: 'text-warn',
  accent: 'text-accent-text',
  neutral: 'text-muted',
};

/**
 * One headline figure. `value` is undefined while it loads and null when it could not be read; a
 * string stands in for a figure that does not apply (nothing connected).
 */
function Tile({ to, onClick, icon: Icon, label, value, total, note, tone = 'neutral' }: {
  to?: string;
  onClick?: () => void;
  icon?: LucideIcon;
  label: string;
  value: number | string | null | undefined;
  total?: number;
  note?: Note;
  tone?: 'bad' | 'warn' | 'accent' | 'neutral';
}) {
  const { t } = useTranslation('home');
  const shownNote: Note = value === null ? { text: t('loadFailed'), tone: 'warn' } : note ?? null;
  const body = (
    <>
      <span className="flex items-center justify-between gap-2">
        <span className={cx('motion-base truncate text-xs transition-colors', tileLabelColor[tone])}>{label}</span>
        {Icon && <Icon size={14} strokeWidth={1.8} aria-hidden className={cx('shrink-0 transition-colors', tone === 'neutral' ? 'text-dim/70 group-hover:text-muted' : tileLabelColor[tone])} />}
      </span>
      <span className="flex min-w-0 flex-wrap items-baseline gap-x-2">
        {value === undefined ? (
          <span aria-hidden className="ui-skeleton my-1 h-6 w-12 rounded-md" />
        ) : typeof value === 'string' ? (
          <span className="text-base font-medium leading-8 text-dim">{value}</span>
        ) : (
          <span className={cx('motion-base text-2xl font-semibold leading-8 tracking-tight tabular-nums transition-colors', value === 0 && total === undefined && 'text-dim')}>
            {value === null ? <span className="text-dim">—</span> : <Count value={value} />}
            {total !== undefined && value !== null && <span className="text-sm font-normal text-muted"> / <Count value={total} /></span>}
          </span>
        )}
        {shownNote && (
          <Swap token={shownNote.text} className={cx('min-w-0 truncate text-xs', noteColor[shownNote.tone ?? 'quiet'])}>{shownNote.text}</Swap>
        )}
      </span>
    </>
  );
  const frame = cx(
    'group motion-fast flex min-w-0 flex-col gap-0.5 rounded-[10px] border px-3.5 py-3 text-left transition-[background-color,border-color,transform] active:scale-[0.99]',
    tileSurface[tone],
  );
  if (to) return <Link to={to} className={frame}>{body}</Link>;
  return <button type="button" onClick={onClick} className={frame}>{body}</button>;
}

export function Tiles({ incidents, assets, todo, components, viewer, onTodo, onComponents }: {
  incidents: UseQueryResult<HomeIncidents>;
  assets: UseQueryResult<HomeAssets>;
  todo: UseQueryResult<HomeTodo>;
  components: UseQueryResult<ComponentStatus[]>;
  viewer: boolean;
  onTodo: () => void;
  onComponents: () => void;
}) {
  const { t } = useTranslation(['home', 'restarts']);
  // Objects that restarted abnormally in the last day: a quiet note on the hosts, never a tile of its own.
  const restarted = (useRestartSummary(24).data?.objects ?? []).filter(object => object.abnormal > 0).length;

  // A block counts as unread when the request failed with nothing kept, or the server could not read its source.
  const active = incidents.data ? (incidents.data.state === 'ok' ? incidents.data : null) : incidents.isError ? null : undefined;
  const p1 = active?.by_severity.P1 ?? 0;
  const p2 = active?.by_severity.P2 ?? 0;
  const pendingReviews = (active?.items ?? []).filter(item => item.finding?.status === 'awaiting_review').length;

  const hosts = assets.data?.items.find(asset => asset.kind === 'hosts');
  const hostValue = hosts ? (hosts.state === 'ok' ? hosts.ok + hosts.warn : hosts.state === 'absent' ? t('assets.absent') : null) : assets.isError ? null : undefined;
  const hostsTo = hosts?.state === 'absent' ? '/settings/edge' : hosts && hosts.warn + hosts.bad > 0 ? '/devices?health=abnormal' : '/devices';
  const hostsUnknownMajority = hosts?.state === 'ok' && (hosts.health === 'unknown_majority' || (hosts.total > 0 && hosts.unknown > hosts.total / 2));
  const hostsNote = hosts?.state === 'ok' && (hosts.bad + hosts.warn > 0 || hostsUnknownMajority)
    ? {
        text: [
          hosts.bad > 0 && t('notes.offline', { count: hosts.bad }),
          hosts.warn > 0 && t('notes.load', { count: hosts.warn }),
          hosts.unknown > 0 && t('notes.unknown', { count: hosts.unknown }),
        ].filter(Boolean).join(' · '),
        tone: hosts.bad > 0 ? ('bad' as const) : ('warn' as const),
      }
    : hosts?.state === 'ok' && hosts.unknown > 0
      ? { text: t('notes.unknown', { count: hosts.unknown }), tone: 'quiet' as const }
      : restarted > 0
        ? { text: t('restarts:home.note', { count: restarted }), tone: 'warn' as const }
        : null;

  const activeAlertsTotal = active ? (active.active_alert_total ?? active.firing_alerts) : undefined;
  const unmergedCount = active?.unmerged_alerts?.length ?? 0;

  let last: ReactNode;
  if (viewer) {
    const list = components.data;
    const down = list?.filter(component => component.status === 'down').length ?? 0;
    last = (
      <Tile
        onClick={onComponents} icon={Activity} label={t('tiles.components')}
        value={list ? list.filter(component => component.status === 'ok').length : components.isError ? null : undefined} total={list?.length}
        note={down > 0 ? { text: t('notes.down', { count: down }), tone: 'bad' } : null}
        tone={down > 0 ? 'bad' : 'neutral'}
      />
    );
  } else {
    const sources = todo.data?.sources ?? [];
    const failed = sources.some(source => source.state === 'error');
    const approvals = sources.find(source => source.name === 'approvals')?.total ?? 0;
    const todoIncidents = sources.find(source => source.name === 'incidents')?.total ?? 0;
    const hasP1Todo = todo.data?.items?.some(item => (item.kind === 'unclaimed' || item.kind === 'mine') && item.severity === 'P1');
    const todoInspections = sources.find(source => source.name === 'inspections')?.total ?? 0;
    const requestsTotal = sources.find(source => source.name === 'requests')?.total ?? 0;
    const actionableTotal =
      sources
        .filter(source => source.name !== 'requests')
        .reduce((sum, source) => sum + source.total, 0);
    const todoValue = todo.data ? (todo.data.actionable_total ?? actionableTotal) : todo.isError ? null : undefined;
    last = (
      <Tile
        onClick={onTodo} icon={ClipboardCheck} label={t('tiles.todo')}
        value={todoValue}
        tone={typeof todoValue === 'number' && todoValue > 0 ? 'accent' : 'neutral'}
        note={
          failed
            ? { text: t('notes.partial'), tone: 'warn' }
            : approvals > 0
              ? { text: t('notes.approvals', { count: approvals }) }
              : todoIncidents > 0
                ? { text: t('notes.todoIncidents', { count: todoIncidents }), tone: hasP1Todo ? 'bad' : 'quiet' }
                : todoInspections > 0
                  ? { text: t('notes.todoInspections', { count: todoInspections }), tone: 'warn' }
                  : pendingReviews > 0
                    ? { text: t('notes.pendingReviews', { count: pendingReviews }) }
                    : requestsTotal > 0
                      ? { text: t('notes.requests', { count: requestsTotal }) }
                      : null
        }
      />
    );
  }

  return (
    <div className="grid grid-cols-2 gap-3 @[720px]:grid-cols-4">
      <Tile
        to="/incidents" icon={Bell} label={t('tiles.incidents')} value={active === undefined ? undefined : active && active.total}
        note={
          p1 > 0
            ? { text: t('notes.p1', { count: p1 }), tone: 'bad' }
            : p2 > 0
              ? { text: t('notes.p2', { count: p2 }), tone: 'warn' }
              : active && active.total === 0 && activeAlertsTotal === 0 && !active.stale && !incidents.isError
                ? { text: t('notes.allClear'), tone: 'quiet' }
                : null
        }
        tone={p1 > 0 ? 'bad' : p2 > 0 ? 'warn' : 'neutral'}
      />
      <Tile
        to="/incidents?view=alerts" icon={Flame} label={t('tiles.alerts')} value={active === undefined ? undefined : active && activeAlertsTotal}
        note={
          active && (activeAlertsTotal ?? 0) > 0
            ? {
                text: unmergedCount > 0
                  ? t('notes.unmerged', { count: unmergedCount })
                  : t('notes.merged', { count: active.total }),
              }
            : null
        }
      />
      <Tile
        to={hostsTo} icon={Server} label={t('tiles.hosts')} value={hostValue} total={hosts?.state === 'ok' ? hosts.total : undefined}
        note={hostsNote}
        tone={hosts?.state === 'ok' ? (hosts.bad > 0 ? 'bad' : hosts.warn > 0 ? 'warn' : 'neutral') : 'neutral'}
      />
      {last}
    </div>
  );
}
