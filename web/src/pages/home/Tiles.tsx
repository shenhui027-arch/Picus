import type { UseQueryResult } from '@tanstack/react-query';
import { Activity, Bell, CircleAlert, ListChecks, Server, type LucideIcon } from 'lucide-react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { useTimezone, type ComponentStatus } from '../../lib/session';
import { Count, StackBar, Swap, Tooltip, type ChartSegment } from '../../ui';
import { cx } from '../../ui/cx';
import type { useRestartSummary } from '../restarts/api';
import { todoBreakdown, type HomeAssets, type HomeTodo } from './api';
import { reading, readingDetail, type Reading } from './readings';
import type { Situation } from './situation';

type Note = { text: string; tone?: 'bad' | 'warn' | 'quiet'; inline?: boolean } | null;
const noteColor = { bad: 'text-bad-text', warn: 'text-warn', quiet: 'text-muted' };

const ink = { bad: 'text-bad-text', warn: 'text-warn', accent: 'text-accent-text', neutral: 'text-fg' };

function Tile({ to, icon: Icon, label, value, total, note, tone = 'neutral', bar, source, restarts }: {
  to?: string;
  label: string;
  icon: LucideIcon;
  value: number | string | null | undefined;
  total?: number;
  note?: Note;
  tone?: keyof typeof ink;
  bar?: ChartSegment[];
  source: Reading;
  restarts?: Reading;
}) {
  const { t } = useTranslation('home');
  const timezone = useTimezone();
  const detailTime = readingDetail(source, t, timezone);
  const restartDetail = restarts && [t('dashboard.restarts'), readingDetail(restarts, t, timezone)].join(' · ');
  if (source.state === 'denied') {
    value = t('refresh.denied');
    note = null;
    bar = undefined;
    tone = 'neutral';
  }
  // Keep data quality warnings visible. The breakdown belongs to the whole tile.
  const warning = value === null ? t('loadFailed') : note?.inline ? note.text : null;
  const detail = typeof value === 'number' && note && !note.inline ? note : null;
  const hasBar = Boolean(bar?.some(seg => seg.value > 0));
  const body = (
    <>
      <span className="watch-metric-name" aria-busy={source.busy || restarts?.busy}>
        {label}
        <Icon size={16} aria-hidden className="shrink-0" />
      </span>
      <span className="flex min-w-0 flex-col gap-1.5">
        <span className="flex min-w-0 flex-wrap items-baseline gap-x-2">
          {value === undefined ? <span aria-hidden className="ui-skeleton my-1 h-6 w-12 rounded" />
            : typeof value === 'string' ? <span className="text-sm font-medium leading-8 text-muted">{value}</span>
            : <span className={cx('watch-number', ink[tone])}>
              {value === null ? '—' : <Count value={value} />}
              {total !== undefined && value !== null && <span className="text-sm font-normal text-muted"> / <Count value={total} /></span>}
            </span>}
          {warning && <Swap token={warning} className="text-xs text-warn">{warning}</Swap>}
          {restarts?.failed && <span className="text-xs text-warn">{t('refresh.restartFailed')}</span>}
        </span>
        {hasBar && <StackBar segments={bar!} />}
        <span className="sr-only">{detailTime}{restartDetail && ` · ${restartDetail}`}</span>
      </span>
    </>
  );
  const frame = 'watch-tile motion-fast transition-colors focus-visible:-outline-offset-2';
  const tile = !to ? <div className={frame} data-tone={tone} tabIndex={0}>{body}</div>
    : to.startsWith('#') ? <a href={to} className={frame} data-tone={tone}>{body}</a>
    : <Link to={to} className={frame} data-tone={tone}>{body}</Link>;
  return (
    <Tooltip content={<>
      {detail && <span className={noteColor[detail.tone ?? 'quiet']}>{detail.text}</span>}
      <span className="block">{detailTime}</span>
      {restartDetail && <span className="block">{restartDetail}</span>}
    </>}>
      {tile}
    </Tooltip>
  );
}

export function Tiles({ status, incidentSource, assets, todo, components, restarts, viewer, showTodo }: {
  status: Situation;
  incidentSource: Reading;
  restarts: ReturnType<typeof useRestartSummary>;
  assets: UseQueryResult<HomeAssets>;
  todo: UseQueryResult<HomeTodo>;
  components: UseQueryResult<ComponentStatus[]>;
  viewer: boolean;
  showTodo: boolean;
}) {
  const { t } = useTranslation(['home', 'restarts']);
  // Objects that restarted abnormally in the last day: a quiet note on the hosts, never a tile of its own.
  const restarted = restarts.data?.objects?.filter(object => object.abnormal > 0).length;

  const { active, alerts, stale, state } = status;
  const p1 = active?.by_severity.P1 ?? 0;
  const p2 = active?.by_severity.P2 ?? 0;

  const hosts = assets.data?.items.find(asset => asset.kind === 'hosts');
  const hostValue = hosts ? (hosts.state === 'ok' ? hosts.ok + hosts.warn : hosts.state === 'absent' ? t('assets.absent') : null) : assets.isError ? null : undefined;
  const hostsTo = hosts?.state === 'absent' ? '/settings/edge' : hosts && hosts.warn + hosts.bad > 0 ? '/devices?health=abnormal' : '/devices';
  const hostsUnknownMajority = hosts?.state === 'ok' && (hosts.health === 'unknown_majority' || (hosts.total > 0 && hosts.unknown > hosts.total / 2));
  const previous = { text: t('notes.previous'), inline: true };
  const hostsNote = assets.isError || hosts?.stale ? previous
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
      : !restarts.isError && restarted
        ? { text: t('restarts:home.note', { count: restarted }), tone: 'warn' as const }
        : null;

  const unknown = state === 'denied' ? t('coverage.denied') : state === 'failed' ? null : state === 'loading' ? undefined : t('notes.unknownCount');
  const count = (value: number | undefined) => value === undefined || state === 'loading' || (!value && !stale && state === 'disconnected') ? unknown : value;
  const recorded = status.limited && state !== 'loading' && state !== 'disconnected' ? { text: t('notes.recorded') } : null;
  let last: ReactNode;
  if (viewer) {
    const list = components.data;
    const down = list?.filter(component => component.status === 'down').length ?? 0;
    last = (
      <Tile
        to="#home-components" icon={Activity} label={t('tiles.components')} source={reading(components)}
        value={list ? list.filter(component => component.status === 'ok').length : components.isError ? null : undefined} total={list?.length}
        note={components.isError ? previous : down > 0 ? { text: t('notes.down', { count: down }), tone: 'bad' } : null}
        tone={down > 0 ? 'bad' : 'neutral'}
      />
    );
  } else {
    const sources = todo.data?.sources ?? [];
    const breakdown = todoBreakdown(sources);
    const actionableTotal = breakdown.reduce((sum, source) => sum + source.total, 0);
    const failed = sources.some(source => source.state === 'error')
      || (todo.data?.actionable_total != null && todo.data.actionable_total !== actionableTotal);
    const detail = breakdown.map(({ name, total }) => `${t(`todo.sources.${name}`)} ${total}`).join(' · ');
    const hasP1Todo = todo.data?.items?.some(item => (item.kind === 'unclaimed' || item.kind === 'mine') && item.severity === 'P1');
    const todoValue = todo.data ? (todo.data.actionable_total ?? actionableTotal) : todo.isError ? null : undefined;
    const todoTone = { approvals: 'accent', incidents: 'bad', terminal: 'warn', requests: 'neutral', inspections: 'info' } as const;
    const todoBar: ChartSegment[] = breakdown.map(({ name, total }) => ({
      label: t(`todo.sources.${name}`),
      value: total,
      tone: todoTone[name],
    }));
    last = (
      <Tile
        to={showTodo ? '#home-todo' : undefined} icon={ListChecks} label={t('tiles.todo')}
        value={todoValue} source={reading(todo, { partial: failed })}
        tone={typeof todoValue === 'number' && todoValue > 0 ? 'accent' : 'neutral'}
        bar={todoBar}
        note={
          todo.isError ? previous : failed
            ? { text: t('notes.partial'), inline: true }
            : detail ? { text: detail, tone: hasP1Todo ? 'bad' : 'quiet' } : null
        }
      />
    );
  }

  const severityBar: ChartSegment[] = active && !stale
    ? [
        { label: 'P1', value: active.by_severity.P1 ?? 0, tone: 'bad' },
        { label: 'P2', value: active.by_severity.P2 ?? 0, tone: 'warn' },
        { label: 'P3', value: active.by_severity.P3 ?? 0, tone: 'info' },
        { label: 'P4', value: active.by_severity.P4 ?? 0, tone: 'neutral' },
      ]
    : [];

  return (
    <div className="watch-metrics">
      <Tile
        to={state === 'denied' ? undefined : '/incidents'} icon={CircleAlert} label={t('tiles.incidents')}
        value={count(active?.total)} source={incidentSource}
        bar={severityBar}
        note={stale ? previous : active?.total === 0 ? recorded
          : p1 > 0 ? { text: t('notes.p1', { count: p1 }), tone: 'bad' }
          : p2 > 0 ? { text: t('notes.p2', { count: p2 }), tone: 'warn' } : null}
        tone={p1 > 0 ? 'bad' : p2 > 0 ? 'warn' : 'neutral'}
      />
      <Tile
        to={state === 'denied' ? undefined : '/incidents?view=alerts'} icon={Bell} label={t('tiles.alerts')}
        value={count(alerts)} source={incidentSource}
        note={stale ? previous : alerts === 0 ? recorded : null}
        tone={alerts ? 'warn' : 'neutral'}
      />
      <Tile
        to={hostsTo} icon={Server} label={t('tiles.hosts')} value={hostValue} total={hosts?.state === 'ok' ? hosts.total : undefined}
        source={reading(assets, { stale: hosts?.stale, lastSuccessAt: hosts?.lastSuccessAt, missing: hosts?.state === 'error' })}
        restarts={reading(restarts)}
        note={hostsNote}
        tone={hosts?.state === 'ok' ? (hosts.bad > 0 ? 'bad' : hosts.warn > 0 ? 'warn' : 'neutral') : 'neutral'}
      />
      {last}
    </div>
  );
}
