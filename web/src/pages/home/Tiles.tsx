import type { UseQueryResult } from '@tanstack/react-query';
import { ChevronRight } from 'lucide-react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import type { ComponentStatus } from '../../lib/session';
import { Count, Swap } from '../../ui';
import { cx } from '../../ui/cx';
import { useRestartSummary } from '../restarts/api';
import type { HomeAssets, HomeTodo } from './api';
import type { Situation } from './situation';

type Note = { text: string; tone?: 'bad' | 'warn' | 'quiet' } | null;
const noteColor = { bad: 'text-bad-text', warn: 'text-warn', quiet: 'text-muted' };

const ink = { bad: 'text-bad-text', warn: 'text-warn', accent: 'text-accent-text', neutral: 'text-fg' };

function Tile({ to, label, value, total, note, tone = 'neutral' }: {
  to?: string;
  label: string;
  value: number | string | null | undefined;
  total?: number;
  note?: Note;
  tone?: keyof typeof ink;
}) {
  const { t } = useTranslation('home');
  const shownNote: Note = value === null ? { text: t('loadFailed'), tone: 'warn' } : note ?? null;
  const body = (
    <>
      <span className="flex items-center justify-between gap-2 text-xs leading-4 text-muted">
        {label}
        {to && <ChevronRight size={14} aria-hidden className="shrink-0 motion-fast transition-transform motion-safe:group-hover:translate-x-0.5" />}
      </span>
      <span className="flex min-w-0 flex-wrap items-baseline gap-x-2">
        {value === undefined ? <span aria-hidden className="ui-skeleton my-1 h-6 w-12 rounded" />
          : typeof value === 'string' ? <span className="text-sm font-medium leading-8 text-muted">{value}</span>
          : <span className={cx('text-[26px] font-semibold leading-8 tracking-tight tabular-nums', ink[tone])}>
            {value === null ? '—' : <Count value={value} />}
            {total !== undefined && value !== null && <span className="text-sm font-normal text-muted"> / <Count value={total} /></span>}
          </span>}
        {shownNote && <Swap token={shownNote.text} className={cx('text-xs', noteColor[shownNote.tone ?? 'quiet'])}>{shownNote.text}</Swap>}
      </span>
    </>
  );
  const frame = cx('group flex min-w-0 flex-col gap-0.5 px-4 py-2.5 @[720px]:px-5', to && 'motion-fast transition-colors hover:bg-panel-2 focus-visible:bg-panel-2 focus-visible:-outline-offset-2');
  if (!to) return <div className={frame}>{body}</div>;
  if (to.startsWith('#')) return <a href={to} className={frame}>{body}</a>;
  return <Link to={to} className={frame}>{body}</Link>;
}

export function Tiles({ status, assets, todo, components, viewer, showTodo }: {
  status: Situation;
  assets: UseQueryResult<HomeAssets>;
  todo: UseQueryResult<HomeTodo>;
  components: UseQueryResult<ComponentStatus[]>;
  viewer: boolean;
  showTodo: boolean;
}) {
  const { t } = useTranslation(['home', 'restarts']);
  // Objects that restarted abnormally in the last day: a quiet note on the hosts, never a tile of its own.
  const restarted = (useRestartSummary(24).data?.objects ?? []).filter(object => object.abnormal > 0).length;

  const { active, alerts, stale, state } = status;
  const p1 = active?.by_severity.P1 ?? 0;
  const p2 = active?.by_severity.P2 ?? 0;
  const pendingReviews = (active?.items ?? []).filter(item => item.finding?.status === 'awaiting_review').length;

  const hosts = assets.data?.items.find(asset => asset.kind === 'hosts');
  const hostValue = hosts ? (hosts.state === 'ok' ? hosts.ok + hosts.warn : hosts.state === 'absent' ? t('assets.absent') : null) : assets.isError ? null : undefined;
  const hostsTo = hosts?.state === 'absent' ? '/settings/edge' : hosts && hosts.warn + hosts.bad > 0 ? '/devices?health=abnormal' : '/devices';
  const hostsUnknownMajority = hosts?.state === 'ok' && (hosts.health === 'unknown_majority' || (hosts.total > 0 && hosts.unknown > hosts.total / 2));
  const hostsNote = assets.isError || hosts?.stale ? { text: t('notes.previous'), tone: 'warn' as const }
    : hosts?.state === 'ok' && (hosts.bad + hosts.warn > 0 || hostsUnknownMajority)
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

  const unknown = state === 'denied' ? t('coverage.denied') : state === 'failed' ? null : state === 'loading' ? undefined : t('notes.unknownCount');
  const count = (value: number | undefined) => value === undefined || state === 'loading' || (!value && !stale && state === 'disconnected') ? unknown : value;
  const recorded = status.limited && state !== 'loading' && state !== 'disconnected' ? { text: t('notes.recorded') } : null;
  const previous = { text: t('notes.previous'), tone: 'warn' as const };
  let last: ReactNode;
  if (viewer) {
    const list = components.data;
    const down = list?.filter(component => component.status === 'down').length ?? 0;
    last = (
      <Tile
        to="#home-components" label={t('tiles.components')}
        value={list ? list.filter(component => component.status === 'ok').length : components.isError ? null : undefined} total={list?.length}
        note={components.isError ? previous : down > 0 ? { text: t('notes.down', { count: down }), tone: 'bad' } : null}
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
        to={showTodo ? '#home-todo' : undefined} label={t('tiles.todo')}
        value={todoValue}
        tone={typeof todoValue === 'number' && todoValue > 0 ? 'accent' : 'neutral'}
        note={
          todo.isError ? previous : failed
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
    <div className="grid grid-cols-2 overflow-hidden rounded-b-xl border-t border-line @[720px]:grid-cols-4 [&>*:nth-child(even)]:border-l [&>*:nth-child(n+3)]:border-t @[720px]:[&>*:nth-child(n+3)]:border-t-0 @[720px]:[&>*:nth-child(3)]:border-l [&>*]:border-line">
      <Tile
        to={state === 'denied' ? undefined : '/incidents'} label={t('tiles.incidents')}
        value={count(active?.total)}
        note={stale ? previous : active?.total === 0 ? recorded : p2 > 0 ? { text: t('notes.p2', { count: p2 }), tone: 'warn' } : null}
        tone={p1 > 0 ? 'bad' : p2 > 0 ? 'warn' : 'neutral'}
      />
      <Tile
        to={state === 'denied' ? undefined : '/incidents?view=alerts'} label={t('tiles.alerts')}
        value={count(alerts)}
        note={stale ? previous : alerts === 0 ? recorded : null}
        tone={alerts ? 'warn' : 'neutral'}
      />
      <Tile
        to={hostsTo} label={t('tiles.hosts')} value={hostValue} total={hosts?.state === 'ok' ? hosts.total : undefined}
        note={hostsNote}
        tone={hosts?.state === 'ok' ? (hosts.bad > 0 ? 'bad' : hosts.warn > 0 ? 'warn' : 'neutral') : 'neutral'}
      />
      {last}
    </div>
  );
}
