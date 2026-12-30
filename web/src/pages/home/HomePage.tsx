import { useIsFetching, useQueryClient } from '@tanstack/react-query';
import { ChevronRight, CircleAlert, CircleCheck, PlugZap, RefreshCw, TriangleAlert, Unplug } from 'lucide-react';
import { Suspense, useEffect } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useLocation } from 'react-router';
import { formatClock, formatRecent } from '../../lib/format';
import { useComponents, useMe, useTimezone } from '../../lib/session';
import { Button, buttonClass, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { useIngestStatus } from '../incidents/api';
import { useRestartSummary } from '../restarts/api';
import { useHomeAssets, useHomeChanges, useHomeIncidents, useHomeTodo } from './api';
import { AssetsPanel } from './AssetsPanel';
import { ChangesPanel } from './ChangesPanel';
import { ComponentsStrip } from './ComponentsStrip';
import { CurrentPanel, RecentResolved } from './CurrentPanel';
import { Dashboard } from './Dashboard';
import { panelLink, SkeletonRows } from './parts';
import { reading } from './readings';
import { byPriority, situation, type Situation } from './situation';
import { Tiles } from './Tiles';
import { TodoPanel } from './TodoPanel';
import './watch.css';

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
  const priority = state === 'active' && active?.items && active.items.length > 1 ? [...active.items].sort(byPriority)[0] : undefined;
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
    <div className="watch-summary">
      <div className="watch-condition" role="status">
        <Icon size={18} aria-hidden className={cx('mt-0.5 shrink-0', clear ? 'text-ok' : bad ? 'text-bad' : quiet ? 'text-muted' : 'text-warn')} />
        <div className="min-w-0 [overflow-wrap:anywhere]">
          <div className="flex flex-wrap items-baseline gap-x-4 gap-y-1">
            <h2 className="text-base font-semibold leading-6 tabular-nums">{label}</h2>
            {priority && (
              <Link to={`/incidents/${priority.id}`} state={{ from: `/?incident=${priority.id}` }}
                className={cx(panelLink, 'inline-flex min-w-0 max-w-full items-center gap-1 font-medium pointer-coarse:min-h-11')}>
                <span className="truncate">
                  {t('current.priority', { severity: priority.severity, id: priority.id })}
                  {(priority.object || priority.service) && ` · ${priority.object || priority.service}`}
                </span>
                <ChevronRight size={14} className="shrink-0" aria-hidden />
              </Link>
            )}
          </div>
          {issues.length > 0 && <p className="mt-1 text-[13px] leading-5 text-muted">{issues.join(' · ')}</p>}
        </div>
      </div>
      <div className="watch-actions">
        {state !== 'denied' && (
          <Link to="/incidents" className={cx(panelLink, 'inline-flex min-h-8 items-center pointer-coarse:min-h-11')}>
            {active && active.total > (active.items?.length ?? 0)
              ? t('current.preview', { shown: active.items?.length ?? 0, total: active.total })
              : t('incidents.all')}
          </Link>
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
  const { search, hash } = useLocation();
  const params = new URLSearchParams(search);
  const anchor = hash === '#home-todo' || hash === '#home-components' ? hash.slice(1) : '';
  return params.get('view') === 'watch' || params.has('incident') || anchor
    ? <Watch anchor={anchor} /> : <Dashboard />;
}

function Watch({ anchor }: { anchor: string }) {
  const { t } = useTranslation('home');
  const role = useMe().data?.role;
  const viewer = role !== 'admin' && role !== 'operator';
  const admin = role === 'admin';
  const timezone = useTimezone();
  const assets = useHomeAssets();
  const incidents = useHomeIncidents();
  const changes = useHomeChanges();
  const todo = useHomeTodo(!viewer);
  const restarts = useRestartSummary(24);
  const components = useComponents();
  const ingest = useIngestStatus();
  const status = situation(incidents, components, ingest, assets);
  const todoEmpty = !!todo.data && !todo.isError && !todo.data.items?.length && !todo.data.sources?.some(source => source.state === 'error');
  const client = useQueryClient();
  const fetching = useIsFetching({ queryKey: ['home'] }) + useIsFetching({ queryKey: ['system-components'] })
    + useIsFetching({ queryKey: ['incidents', 'ingest'] }) > 0 || restarts.isFetching;
  const refresh = () => {
    for (const queryKey of [['home'], ['system-components'], ['restarts', 'summary', 24], ['incidents', 'groups'], ['incidents', 'ingest']]) {
      void client.refetchQueries({ queryKey, type: 'active' });
    }
  };
  const failed = incidents.isError || components.isError || ingest.isError || restarts.isError || status.stale || incidents.data?.state === 'error'
    || status.active?.findings_state === 'error' || status.assetGap
    || changes.isError || changes.data?.sources?.some(s => s.state === 'error')
    || (!viewer && (todo.isError || todo.data?.sources?.some(s => s.state === 'error')));
  const updated = status.active && (status.active.lastSuccessAt ?? incidents.dataUpdatedAt);
  const items = status.active?.items ?? [];
  const showTodo = !viewer && !todoEmpty && reading(todo).state !== 'denied';
  useEffect(() => {
    if (anchor) document.getElementById(anchor)?.scrollIntoView({ block: 'nearest' });
  }, [anchor, showTodo]);
  return (
    <div className="watch-viewport home-enter h-full">
      <div className="watch-board">
        <header className="watch-heading">
          <div className="flex items-center gap-3">
            <h1>{t('title')}</h1>
            <Link className="home-switch" to="/">{t('dashboard.title')}</Link>
          </div>
          <Tooltip content={failed ? t('refresh.failedTip') : t('refresh.tip')}>
            <button
              type="button" onClick={refresh} aria-label={t('refresh.now')}
              aria-busy={fetching} disabled={fetching}
              className={cx('watch-refresh', failed ? 'text-warn' : 'text-muted')}
            >
              <RefreshCw size={14} aria-hidden className={fetching ? 'motion-safe:animate-spin' : undefined} />
              <span>
                {failed && <span>{t('refresh.failed')}</span>}
                {updated ? <span className="text-muted">{t('refresh.updated', { time: formatClock(updated, timezone), zone: timezone ?? '' })}</span>
                  : !failed && t('refresh.loading')}
              </span>
            </button>
          </Tooltip>
        </header>

        <Tiles status={status} incidentSource={reading(incidents, { stale: status.stale, lastSuccessAt: updated, missing: status.state === 'failed' })}
          assets={assets} todo={todo} components={components} restarts={restarts} viewer={viewer} showTodo={showTodo} />
        <div className="watch-streams">
          <section aria-label={t('current.title')}
            className={cx('watch-current @container', !showTodo && 'watch-wide')}>
            <Summary status={status} admin={admin} retry={refresh} />
            {status.known && (
              <Suspense fallback={<SkeletonRows rows={3} lead />}><CurrentPanel status={status} /></Suspense>
            )}
          </section>
          {showTodo && (
            <Suspense fallback={<div className="rounded-[var(--radius-panel)] border border-line bg-panel"><SkeletonRows rows={2} lead /></div>}>
              <TodoPanel id="home-todo" scrollHeight="fill" query={todo} activeFollowup={{
                awaitingReview: items.filter(item => item.finding?.status === 'awaiting_review').length,
                unassigned: items.filter(item => !item.assignee).length,
              }} />
            </Suspense>
          )}
          <AssetsPanel query={assets} admin={admin} />
          <Suspense fallback={<div className="rounded-[var(--radius-panel)] border border-line bg-panel"><SkeletonRows rows={2} /></div>}>
            <ChangesPanel query={changes} scrollHeight="fill" showTrend />
            {status.active && <RecentResolved />}
          </Suspense>
          <ComponentsStrip id="home-components" query={components} admin={admin} />
        </div>
      </div>
    </div>
  );
}
