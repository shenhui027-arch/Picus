import { useIsFetching, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { formatClock } from '../../lib/format';
import { useComponents, useMe } from '../../lib/session';
import { Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { useTimezone } from '../incidents/time';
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
        <span aria-hidden className={cx('size-1.5 rounded-full', failed ? 'bg-warn' : 'bg-ok', fetching && 'home-pulse')} />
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
  const admin = role === 'admin';
  const assets = useHomeAssets();
  const incidents = useHomeIncidents();
  const changes = useHomeChanges();
  const todo = useHomeTodo(!viewer);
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

  return (
    <div className="@container">
      <div className="flex flex-col gap-4 px-7 py-5 @max-[520px]:px-4">
        <header className="flex items-center gap-3">
          <h1 className="min-w-0 flex-1 text-xl font-semibold leading-7">{t('title')}</h1>
          <Freshness at={updated} failed={failed} />
        </header>

        <Tiles
          incidents={incidents} assets={assets} todo={todo} components={components} viewer={viewer}
          onTodo={() => scrollTo('home-todo')} onComponents={() => scrollTo('home-components')}
        />

        {/* Two columns aligned to the top so CurrentPanel hugs its content and Asset health sits directly below it; one column on narrow screens, with what waits for me first. */}
        <div className="flex flex-col gap-4 @[1000px]:grid @[1000px]:grid-cols-[minmax(0,1fr)_360px] @[1000px]:items-start">
          <div className="contents @[1000px]:col-start-1 @[1000px]:flex @[1000px]:min-w-0 @[1000px]:flex-col @[1000px]:gap-4">
            <CurrentPanel query={incidents} className="order-2 @[1000px]:order-none" />
            <AssetsPanel query={assets} admin={admin} className="order-3 @[1000px]:order-none" />
          </div>
          <div className="contents @[1000px]:col-start-2 @[1000px]:flex @[1000px]:min-w-0 @[1000px]:flex-col @[1000px]:gap-4">
            {!viewer && <TodoPanel id="home-todo" query={todo} className="order-1 @[1000px]:order-none" />}
            <ChangesPanel query={changes} className="order-4 @[1000px]:order-none" />
          </div>
        </div>

        <ComponentsStrip id="home-components" query={components} admin={admin} />
      </div>
    </div>
  );
}
