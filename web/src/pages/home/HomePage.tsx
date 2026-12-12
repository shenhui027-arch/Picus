import { useIsFetching, useQueryClient } from '@tanstack/react-query';
import { CircleAlert, CircleCheck, PlugZap, RefreshCw, TriangleAlert, Unplug } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatClock, formatRecent } from '../../lib/format';
import { useComponents, useMe, useTimezone } from '../../lib/session';
import { Button, buttonClass, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { useIngestStatus } from '../incidents/api';
import { useHomeAssets, useHomeChanges, useHomeIncidents, useHomeTodo } from './api';
import { AssetsPanel } from './AssetsPanel';
import { ChangesPanel } from './ChangesPanel';
import { ComponentsStrip } from './ComponentsStrip';
import { CurrentPanel, RecentResolved } from './CurrentPanel';
import { panelLink, SkeletonRows } from './parts';
import { situation, type Situation } from './situation';
import { Tiles } from './Tiles';
import { TodoPanel } from './TodoPanel';

function Summary({ status, admin, retry }: { status: Situation; admin: boolean; retry: () => void }) {
  const { t } = useTranslation('home');
  const timezone = useTimezone();
  const { state, active, alerts, missing, down, webhook, unknown, pending } = status;
  if (state === 'loading') return <SkeletonRows rows={1} lead />;
  const issues = [
    ...status.affected.map(asset => t('coverage.affected', { kind: t(`assets.kinds.${asset.kind}`), count: asset.bad + asset.warn })),
    status.assetGap && t('assets.incomplete'),
    webhook === false && state !== 'disconnected' && t('coverage.webhook'),
    missing.length > 0 && t('coverage.missing', { names: missing.map(name => t(`components.role.${name}`)).join(t('todo.listSeparator')) }),
    down.length > 0 && t('coverage.down', { names: down.join(t('todo.listSeparator')) }),
    active?.findings_state === 'error' && t('incidents.findingsFailed'),
    unknown && t('coverage.unknown'),
    pending && t('coverage.checking'),
    !admin && state === 'disconnected' && t('coverage.askAdmin'),
  ].filter(Boolean);
  const p1 = active?.by_severity.P1 ?? 0;
  let label: string;
  if (state === 'active') {
    label = p1 ? t('situation.critical', { count: p1 })
      : active?.total ? t('situation.attention', { count: active.total }) : t('current.firingTotal', { count: alerts });
  } else if (state === 'empty' && status.affected.length) {
    label = t('coverage.assets');
  } else if (state === 'stale' && active?.lastSuccessAt) {
    label = t('coverage.staleAt', { time: formatRecent(active.lastSuccessAt, timezone) });
  } else if (state === 'disconnected' && webhook !== false) {
    label = t('coverage.unconfirmed');
  } else {
    label = t(`coverage.${state}`);
  }
  const bad = (state === 'active' && (p1 > 0 || !active?.total)) || status.affected.some(a => a.bad > 0);
  const clear = state === 'empty' && !status.affected.length;
  const quiet = state === 'disconnected' || state === 'denied';
  const Icon = clear ? CircleCheck : bad ? CircleAlert : quiet ? Unplug : TriangleAlert;
  const retryable = state === 'failed' || state === 'stale' || unknown || status.assetGap || active?.findings_state === 'error';
  const setup = admin && state !== 'denied' && (missing.length > 0 || down.length > 0 || webhook === false);
  const instructions = webhook === false && !missing.includes('Alertmanager');
  return (
    <div className="flex flex-wrap items-center gap-x-5 gap-y-3 px-4 py-3.5 @[720px]:px-5">
      <div className="flex min-w-0 flex-[1_1_24rem] items-start gap-3" role="status">
        <Icon size={21} aria-hidden className={cx('mt-0.5 shrink-0', clear ? 'text-ok' : bad ? 'text-bad' : quiet ? 'text-muted' : 'text-warn')} />
        <div className="min-w-0 [overflow-wrap:anywhere]">
          <h2 className="text-lg font-semibold leading-6 tabular-nums">{label}</h2>
          {issues.length > 0 && <p className={cx('mt-1 text-[13px] leading-5', state === 'disconnected' ? 'text-muted' : 'text-warn')}>{issues.join(' · ')}</p>}
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        {state !== 'denied' && (
          <Link to="/incidents" className={cx(panelLink, 'inline-flex min-h-8 items-center pointer-coarse:min-h-11')}>{t('incidents.all')}</Link>
        )}
        {retryable && <Button onClick={retry} className="pointer-coarse:min-h-11">{t('retry')}</Button>}
        {setup && (
          <Link
            className={cx(buttonClass({ variant: state === 'disconnected' ? 'primary' : 'secondary' }), 'pointer-coarse:min-h-11')}
            to={instructions ? '/incidents?view=alerts' : '/settings/datasources'}
          >
            <PlugZap size={15} aria-hidden />
            {instructions ? t('coverage.instructions') : t('coverage.configure')}
          </Link>
        )}
      </div>
    </div>
  );
}

export function HomePage() {
  const { t } = useTranslation('home');
  const role = useMe().data?.role;
  const viewer = role !== 'admin' && role !== 'operator';
  const admin = role === 'admin';
  const timezone = useTimezone();
  const assets = useHomeAssets();
  const incidents = useHomeIncidents();
  const changes = useHomeChanges();
  const todo = useHomeTodo(!viewer);
  const components = useComponents();
  const ingest = useIngestStatus();
  const status = situation(incidents, components, ingest, assets);
  const todoEmpty = !!todo.data && !todo.isError && !todo.data.items?.length && !todo.data.sources?.some(source => source.state === 'error');
  const client = useQueryClient();
  const fetching = useIsFetching({ queryKey: ['home'] }) + useIsFetching({ queryKey: ['system-components'] })
    + useIsFetching({ queryKey: ['incidents', 'ingest'] }) > 0;
  const refresh = () => {
    for (const queryKey of [['home'], ['system-components'], ['restarts', 'summary', 24], ['incidents', 'groups'], ['incidents', 'ingest']]) {
      void client.refetchQueries({ queryKey, type: 'active' });
    }
  };
  const failed = incidents.isError || components.isError || ingest.isError || status.stale || incidents.data?.state === 'error'
    || status.active?.findings_state === 'error' || status.assetGap
    || changes.isError || changes.data?.sources?.some(s => s.state === 'error')
    || (!viewer && (todo.isError || todo.data?.sources?.some(s => s.state === 'error')));
  const updated = status.active && (status.active.lastSuccessAt ?? incidents.dataUpdatedAt);
  const items = status.active?.items ?? [];
  const showTodo = !viewer && !todoEmpty;

  return (
    <div className="@container">
      <div className="flex flex-col gap-4 px-7 py-5 @max-[520px]:px-4">
        <header className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
          <h1 className="text-xl font-semibold leading-7">{t('title')}</h1>
          <Tooltip content={failed ? t('refresh.failedTip') : t('refresh.tip')}>
            <button
              type="button" onClick={refresh} aria-label={t('refresh.now')}
              className={cx('motion-fast -mr-2 inline-flex min-h-8 items-center gap-2 rounded-md px-2 text-xs tabular-nums transition-colors hover:bg-panel-2 pointer-coarse:min-h-11', failed ? 'text-warn' : 'text-muted')}
            >
              <RefreshCw size={14} aria-hidden className={fetching ? 'motion-safe:animate-spin' : undefined} />
              <span>
                {failed && t('refresh.failed')}
                {updated ? (failed ? ' · ' : '') + t('refresh.updated', { time: formatClock(updated, timezone), zone: timezone ?? '' })
                  : !failed && t('refresh.loading')}
              </span>
            </button>
          </Tooltip>
        </header>

        <section aria-label={t('current.title')} className="min-w-0 rounded-xl border border-line bg-panel">
          <Summary status={status} admin={admin} retry={refresh} />
          {status.known && <CurrentPanel status={status} />}
          <Tiles status={status} assets={assets} todo={todo} components={components} viewer={viewer} showTodo={showTodo} />
        </section>

        <div className="grid grid-cols-1 items-start gap-4 @[840px]:grid-cols-[minmax(0,7fr)_minmax(0,4fr)]">
          <div className="flex min-w-0 flex-col gap-4">
            {showTodo && <TodoPanel id="home-todo" query={todo} activeFollowup={{
              awaitingReview: items.filter(item => item.finding?.status === 'awaiting_review').length,
              unassigned: items.filter(item => !item.assignee).length,
            }} />}
            <AssetsPanel query={assets} admin={admin} />
          </div>
          <div className="flex min-w-0 flex-col gap-4">
            <ChangesPanel query={changes} limit={5} />
            {status.active && items.length + (status.active.unmerged_alerts?.length ?? 0) <= 3 && <RecentResolved />}
          </div>
        </div>
        <ComponentsStrip id="home-components" query={components} admin={admin} />
      </div>
    </div>
  );
}
