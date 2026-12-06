import { useIsFetching, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { formatClock } from '../../lib/format';
import { useComponents, useIsAdmin, useMe, useTimezone } from '../../lib/session';
import { StatusDot, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { useHomeAssets, useHomeChanges, useHomeIncidents, useHomeTodo } from './api';
import { AssetsPanel } from './AssetsPanel';
import { ChangesPanel } from './ChangesPanel';
import { ComponentsStrip } from './ComponentsStrip';
import { CurrentPanel } from './CurrentPanel';
import { Tiles } from './Tiles';
import { TodoPanel } from './TodoPanel';

/** When the page last heard back, and a dot that breathes while it is asking again; a click asks now. */
function Freshness({ at, failed }: { at: number; failed: boolean }) {
  const { t } = useTranslation('home');
  const client = useQueryClient();
  const timezone = useTimezone();
  const fetchingHome = useIsFetching({ queryKey: ['home'] });
  const fetchingComponents = useIsFetching({ queryKey: ['system-components'] });
  const fetchingRestarts = useIsFetching({ queryKey: ['restarts', 'summary', 24] });
  const fetching = fetchingHome + fetchingComponents + fetchingRestarts > 0;
  const refresh = () => {
    void client.refetchQueries({ queryKey: ['home'], type: 'active' });
    void client.refetchQueries({ queryKey: ['system-components'], type: 'active' });
    void client.refetchQueries({ queryKey: ['restarts', 'summary', 24], type: 'active' });
    void client.refetchQueries({ queryKey: ['incidents', 'groups'], type: 'active' });
  };
  return (
    <Tooltip content={failed ? t('refresh.failedTip') : t('refresh.tip')}>
      <button
        type="button" onClick={refresh} aria-label={t('refresh.now')}
        className="motion-fast inline-flex h-7 items-center gap-2 rounded-md px-2 text-xs tabular-nums text-dim transition-colors hover:bg-panel hover:text-muted"
      >
        <StatusDot tone={failed ? 'warn' : 'ok'} size="xs" pulse={fetching} />
        {at > 0 ? t('refresh.updated', { time: formatClock(at, timezone) }) : failed ? t('loadFailed') : t('refresh.loading')}
      </button>
    </Tooltip>
  );
}

/** The overview: how the estate is doing, what is on fire, what changed and what waits for me. Every block loads and fails on its own. */
export function HomePage() {
  const { t } = useTranslation('home');
  const role = useMe().data?.role;
  const viewer = role === 'viewer';
  const admin = useIsAdmin();
  const assets = useHomeAssets();
  const incidents = useHomeIncidents();
  const changes = useHomeChanges();
  const todo = useHomeTodo(!viewer);
  const todoEmpty = !!todo.data && (todo.data.items ?? []).length === 0 && !(todo.data.sources ?? []).some(source => source.state === 'error');
  const components = useComponents();

  const blocks = viewer ? [assets, incidents, changes] : [assets, incidents, changes, todo];
  const updated = Math.max(...blocks.map(block => block.dataUpdatedAt));
  const failed =
    blocks.some(block => block.isError) ||
    components.isError ||
    incidents.data?.state === 'error' ||
    incidents.data?.findings_state === 'error' ||
    !!incidents.data?.stale ||
    !!assets.data?.items.some(asset => asset.state === 'error' || asset.stale || asset.partial) ||
    !!changes.data?.sources?.some(source => source.state === 'error') ||
    (!viewer && !!todo.data?.sources?.some(source => source.state === 'error'));
  const scrollTo = (id: string) => {
    const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    document.getElementById(id)?.scrollIntoView({ behavior: reduce ? 'auto' : 'smooth', block: 'start' });
  };

  const activeIncidents = incidents.data?.state === 'ok' ? incidents.data : null;
  const activeItems = activeIncidents?.items ?? [];
  const activeFollowup = {
    awaitingReview: activeItems.filter(item => item.finding?.status === 'awaiting_review').length,
    unassigned: activeItems.filter(item => !item.assignee).length,
  };
  const componentsDown = components.data?.filter(c => c.status === 'down').length ?? 0;
  const todoCount = !viewer && todo.data
    ? (todo.data.actionable_total ??
      (todo.data.sources ?? []).filter(s => s.name !== 'requests').reduce((sum, s) => sum + s.total, 0))
    : 0;
  const p1Count = activeIncidents?.by_severity.P1 ?? 0;
  const incidentTotal = activeIncidents?.total ?? 0;
  const alertTotal = activeIncidents ? (activeIncidents.active_alert_total ?? activeIncidents.firing_alerts) : 0;

  let situation: { tone: 'bad' | 'warn' | 'ok'; text: string } | null = null;
  if (activeIncidents) {
    if (p1Count > 0) {
      situation = {
        tone: 'bad',
        text: [
          t('situation.critical', { count: p1Count }),
          todoCount > 0 && t('situation.todoSuffix', { count: todoCount }),
        ].filter(Boolean).join(' · '),
      };
    } else if (componentsDown > 0) {
      situation = {
        tone: 'bad',
        text: [
          t('situation.componentsDown', { count: componentsDown }),
          incidentTotal > 0 && t('situation.attention', { count: incidentTotal }),
        ].filter(Boolean).join(' · '),
      };
    } else if (incidentTotal > 0 || alertTotal > 0 || todoCount > 0) {
      situation = {
        tone: 'warn',
        text: [
          incidentTotal > 0 && t('situation.attention', { count: incidentTotal }),
          incidentTotal === 0 && alertTotal > 0 && t('current.firingTotal', { count: alertTotal }),
          todoCount > 0 && t('situation.todoSuffix', { count: todoCount }),
          activeFollowup.awaitingReview > 0 && t('situation.reviewSuffix', { count: activeFollowup.awaitingReview }),
        ].filter(Boolean).join(' · '),
      };
    } else if (role && !failed && components.isSuccess && (viewer || todo.isSuccess)) {
      situation = { tone: 'ok', text: t(viewer ? 'current.none' : 'situation.allClear') };
    }
  }

  return (
    <div className="@container">
      <div className="cascade flex flex-col gap-4 px-7 py-5 @max-[520px]:px-4">
        <header className="flex flex-wrap items-center gap-x-3 gap-y-2">
          <h1 className="text-xl font-semibold leading-7">{t('title')}</h1>
          {situation && (
            <span
              className={cx(
                'inline-flex max-w-full min-w-0 items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-medium',
                situation.tone === 'bad'
                  ? 'border-bad-line bg-bad-soft text-bad-text'
                  : situation.tone === 'warn'
                    ? 'border-warn/35 bg-warn-soft/35 text-warn'
                    : 'border-ok-line/60 bg-ok-soft/30 text-ok',
              )}
            >
              <StatusDot tone={situation.tone} size="xs" />
              <span className="truncate">{situation.text}</span>
            </span>
          )}
          <div className="ml-auto">
            <Freshness at={updated} failed={failed} />
          </div>
        </header>

        <Tiles
          incidents={incidents} assets={assets} todo={todo} components={components} viewer={viewer}
          onTodo={() => scrollTo('home-todo')} onComponents={() => scrollTo('home-components')}
        />

        {/* An empty to-do list is already the tile's 0; its column goes to the current issues. */}
        {/* Primary/secondary 12-column grid on desktop (5:4:3), two columns on medium viewports, single column on phones. */}
        <div
          className={cx(
            'grid grid-cols-1 gap-4 @[680px]:grid-cols-2',
            viewer ? '@[680px]:grid-cols-12' : '@[1100px]:grid-cols-12',
          )}
        >
          <CurrentPanel
            query={incidents}
            scrollHeight="lg"
            scrollAt="cq-md"
            className={viewer ? '@[680px]:col-span-7' : todoEmpty ? '@[680px]:col-span-2 @[1100px]:col-span-9' : '@[1100px]:col-span-5'}
          />
          {!viewer && !todoEmpty && (
            <TodoPanel
              id="home-todo"
              query={todo}
              activeFollowup={activeFollowup}
              scrollHeight="lg"
              scrollAt="cq-md"
              className="@[1100px]:col-span-4"
            />
          )}
          <ChangesPanel
            query={changes}
            scrollHeight="lg"
            scrollAt={!viewer ? 'cq-lg' : 'cq-md'}
            className={!viewer ? '@[680px]:col-span-2 @[1100px]:col-span-3' : '@[680px]:col-span-5'}
          />
        </div>

        <AssetsPanel query={assets} admin={admin} />

        <ComponentsStrip id="home-components" query={components} admin={admin} />
      </div>
    </div>
  );
}
