import { useLayoutEffect, useRef, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ChevronDown, ChevronUp, GitBranch, X } from 'lucide-react';
import { IconButton, StatusDot } from '../../../ui';
import { tracesHref } from '../../telemetry/links';
import type { MapComponent } from './api';
import { UserBadge } from './ComponentBadge';
import { linkMetricsText } from './FlowNodes';
import type { PathCrumb } from './pathMode';

/** Narrow viewports (<640px) collapse the auto-opened path banner behind a compact toggle pill. */
export function shouldCollapsePathBar(viewportWidth: number, expanded: boolean): boolean {
  return viewportWidth > 0 && viewportWidth < 640 && !expanded;
}

export interface FlowPathBarProps {
  barRef: RefObject<HTMLDivElement | null>;
  focusKey: string;
  crumbs: readonly PathCrumb[];
  rawCompByKey: ReadonlyMap<string, MapComponent>;
  hasPathEntry: boolean;
  tcpOnlyGraph: boolean;
  stackPathMetrics: boolean;
  isNarrowViewport: boolean;
  compact: boolean;
  activeForkCrumb: PathCrumb | null;
  entryServiceName?: string;
  seconds?: number;
  interval?: { from: number; to: number };
  viewportWidth: number;
  forkChoices: ReadonlyMap<string, string>;
  onSelectKey: (key: string) => void;
  onSelectFork: (crumbKey: string, targetKey: string) => void;
  onExpand: () => void;
  onCollapse: () => void;
  onExit: () => void;
}

/** Path Mode breadcrumb bar with compact mobile pill toggle (<640px) and fork switcher. */
export function FlowPathBar({
  barRef,
  focusKey,
  crumbs,
  rawCompByKey,
  hasPathEntry,
  tcpOnlyGraph,
  stackPathMetrics,
  isNarrowViewport,
  compact,
  activeForkCrumb,
  entryServiceName,
  seconds,
  interval,
  viewportWidth,
  forkChoices,
  onSelectKey,
  onSelectFork,
  onExpand,
  onCollapse,
  onExit,
}: FlowPathBarProps) {
  const { t } = useTranslation('topology');
  const pathStrip = useRef<HTMLDivElement>(null);

  // Keep the active hop in view when the inspector resizes the map. Scroll only
  // the path strip, so selecting a node never shifts the canvas or the page.
  useLayoutEffect(() => {
    const strip = pathStrip.current;
    const current = strip?.querySelector<HTMLElement>('[aria-current="step"]');
    if (!strip || !current) return;
    const left = current.offsetLeft;
    const right = left + current.offsetWidth;
    if (left < strip.scrollLeft) strip.scrollLeft = left;
    else if (right > strip.scrollLeft + strip.clientWidth) strip.scrollLeft = right - strip.clientWidth;
  }, [focusKey, viewportWidth, crumbs.length, forkChoices, compact]);

  const focusedComp = rawCompByKey.get(focusKey);
  const focusCrumbIdx = crumbs.findIndex(c => c.key === focusKey);

  if (compact) {
    return (
      <div
        ref={barRef}
        data-path-bar="compact"
        className={`topo-fade-in absolute left-3 right-3 z-30 flex items-center gap-1.5 rounded-full border border-line-strong bg-panel/95 py-1 pl-2 pr-1 shadow-float backdrop-blur-sm ${
          tcpOnlyGraph ? 'top-12' : 'top-3'
        }`}
      >
        <button
          type="button"
          aria-expanded={false}
          onClick={onExpand}
          className="motion-fast flex min-w-0 flex-1 items-center gap-1.5 rounded-full px-1 py-0.5 text-left transition-colors hover:bg-panel-2/70"
        >
          <span className="shrink-0 rounded-full bg-accent-soft px-1.5 py-0.5 text-[11px] font-semibold text-accent-text">
            {t('map.pathLabel')}
          </span>
          {(focusedComp?.status === 'bad' || focusedComp?.status === 'warn') && (
            <StatusDot tone={focusedComp.status} size="xs" />
          )}
          <span className="min-w-0 flex-1 truncate text-xs font-medium text-fg">
            {focusedComp?.name ?? focusKey}
          </span>
          <span className="shrink-0 font-mono text-[11px] tabular-nums text-dim">
            {Math.max(1, focusCrumbIdx + 1)}/{crumbs.length}
          </span>
          <ChevronDown size={13} aria-hidden className="shrink-0 text-muted" />
        </button>
        <IconButton size="sm" label={t('map.exitPathMode')} onClick={onExit} className="shrink-0">
          <X size={14} aria-hidden />
        </IconButton>
      </div>
    );
  }

  return (
    <div
      ref={barRef}
      data-path-bar="expanded"
      className={`topo-fade-in absolute left-4 right-4 z-30 flex flex-col gap-1 rounded-xl border border-line-strong bg-panel/95 px-3 py-1.5 sm:px-3.5 sm:py-2 shadow-float backdrop-blur-sm ${
        tcpOnlyGraph ? 'top-12' : 'top-3'
      }`}
    >
      <div className="flex min-w-0 items-center gap-2">
        <span className="shrink-0 rounded bg-accent-soft px-1.5 py-0.5 text-[11px] font-semibold text-accent-text">
          {t('map.pathLabel')}
        </span>
        <div ref={pathStrip} className="relative flex min-w-0 flex-1 items-center gap-2 overflow-x-auto pr-2">
          {hasPathEntry ? (
            <span className="inline-flex shrink-0 items-center gap-1 rounded-full border border-dashed border-line-strong px-2 py-0.5 text-[11px] text-muted">
              <UserBadge />
              {t('map.userNode')}
            </span>
          ) : (
            <span className="shrink-0 text-[11px] text-muted">{t('map.entryPathMissing')}</span>
          )}
          {crumbs.map((crumb, idx) => {
            const comp = rawCompByKey.get(crumb.key);
            const isCur = crumb.key === focusKey;
            const hopMetric = crumb.rps !== undefined
              ? linkMetricsText({ rps: crumb.rps, p95_ms: crumb.p95Ms })
              : idx > 0
                ? t('map.hopConnected')
                : '';
            return (
              <div key={crumb.key} className={stackPathMetrics && hopMetric ? 'grid shrink-0 grid-cols-[auto_auto] items-center justify-items-center gap-x-1.5' : 'flex shrink-0 items-center gap-1.5'}>
                {(idx > 0 || hasPathEntry) && <span aria-hidden className="row-span-2 text-dim">›</span>}
                {hopMetric && (
                  <span className="col-start-2 row-start-2 font-mono text-[11px] tabular-nums text-dim">{hopMetric}</span>
                )}
                <button
                  type="button"
                  aria-current={isCur ? 'step' : undefined}
                  title={comp?.fullName}
                  onClick={() => onSelectKey(crumb.key)}
                  className={`motion-fast col-start-2 row-start-1 inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-xs font-medium transition-colors ${
                    isCur
                      ? 'border-accent bg-accent-soft text-accent-text'
                      : 'border-line bg-panel-2/60 text-fg hover:border-line-strong'
                  }`}
                >
                  {(comp?.status === 'bad' || comp?.status === 'warn') && (
                    <StatusDot tone={comp.status} size="xs" />
                  )}
                  <span>{comp?.name ?? crumb.key}</span>
                </button>
              </div>
            );
          })}
        </div>
        {isNarrowViewport && (
          <IconButton size="sm" label={t('map.pathLabel')} aria-expanded={true} onClick={onCollapse} className="shrink-0">
            <ChevronUp size={14} aria-hidden />
          </IconButton>
        )}
        <IconButton size="sm" label={t('map.exitPathMode')} onClick={onExit} className="shrink-0">
          <X size={14} aria-hidden />
        </IconButton>
      </div>

      {(activeForkCrumb || entryServiceName) && (
        <div className="flex flex-wrap items-center gap-2 border-t border-panel-2 pt-1.5 text-xs">
          {activeForkCrumb && (
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-[11px] text-dim">
                {t('map.forkAfter', { name: rawCompByKey.get(activeForkCrumb.key)?.name ?? activeForkCrumb.key })}
              </span>
              {activeForkCrumb.forks.map(targetKey => {
                const targetComp = rawCompByKey.get(targetKey);
                const chosen = crumbs.some(c => c.key === targetKey);
                return (
                  <button
                    key={targetKey}
                    type="button"
                    title={targetComp?.fullName}
                    onClick={() => onSelectFork(activeForkCrumb.key, targetKey)}
                    className={`motion-fast rounded-md border px-2 py-0.5 text-[11px] transition-colors ${
                      chosen
                        ? 'border-accent bg-accent-soft text-accent-text'
                        : 'border-line text-muted hover:border-line-strong hover:text-fg'
                    }`}
                  >
                    {targetComp?.name ?? targetKey}
                  </button>
                );
              })}
            </div>
          )}
          {entryServiceName && (
            <Link
              to={tracesHref(entryServiceName, seconds, interval)}
              className="motion-fast ml-auto inline-flex items-center gap-1 rounded-md border border-line-strong bg-panel-2/70 px-2 py-0.5 text-[11px] font-medium text-fg transition-colors hover:bg-panel-2"
            >
              <GitBranch size={12} aria-hidden />
              {t('map.viewPathTrace')}
            </Link>
          )}
        </div>
      )}
    </div>
  );
}
