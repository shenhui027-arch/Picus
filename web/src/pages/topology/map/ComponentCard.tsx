import { useContext } from 'react';
import { useTranslation } from 'react-i18next';
import { NodeMarks, nodeMark, RestartMark } from '../../restarts/RestartMark';
import type { MapComponent } from './api';
import { ComponentBadge } from './ComponentBadge';
import {
  CARD_CHROME_W,
  ENTRY_PILL_W,
  middleEllipsisToWidth,
  NEW_PILL_W,
  statusDotClass,
  statusDotShape,
} from './visual';

export interface ComponentCardProps {
  component: MapComponent;
  width: number;
  techLine: string;
  metricText?: string;
  reasonLabel?: string;
  selected?: boolean;
  onPath?: boolean;
  isNew?: boolean;
  hubInCount?: number;
  hubTone?: 'ok' | 'warn' | 'bad';
  showDeployDots?: boolean;
  hosts?: { id: number; name: string }[];
  onClick?: () => void;
}

/**
 * Unified component card (§4.3, §4.5): 44px height, 10px radius, 24px type badge on the left,
 * non-wrapping middle-ellipsized name, tabular secondary line, and right-aligned status dot.
 */
export function ComponentCard({
  component,
  width,
  techLine,
  metricText,
  reasonLabel,
  selected = false,
  onPath = false,
  isNew = false,
  hubInCount = 0,
  hubTone = 'ok',
  showDeployDots = false,
  hosts = [],
  onClick,
}: ComponentCardProps) {
  const { t } = useTranslation('topology');
  const restart = nodeMark(useContext(NodeMarks), component.node_ids);

  const isEntry = component.role === 'entry';
  const textBudget = Math.max(
    40,
    width - CARD_CHROME_W - (isEntry ? ENTRY_PILL_W : 0) - (isNew ? NEW_PILL_W : 0),
  );
  const displayName = middleEllipsisToWidth(component.name, textBudget, 13, 600);
  // At middle zoom the entry label and secondary line give way to a larger name.
  const compactName = middleEllipsisToWidth(component.name, width - CARD_CHROME_W - (isNew ? NEW_PILL_W : 0), 18, 600);

  const statusCls =
    component.status === 'bad'
      ? 'flow-card-bad'
      : component.status === 'warn'
        ? 'flow-card-warn'
        : '';
  const focusCls = selected ? 'flow-card-focus' : onPath ? 'flow-card-path' : '';

  const dotCls = statusDotClass(component.status);

  const secondary =
    metricText ||
    ((component.status === 'bad' || component.status === 'warn') && reasonLabel) ||
    techLine;
  const secondaryTone =
    !metricText && component.status === 'bad'
      ? 'text-bad-text font-medium'
      : !metricText && component.status === 'warn'
        ? 'text-warn font-medium'
        : metricText
          ? 'font-mono text-muted'
          : 'text-topo-sub';

  const hostIdSet = new Set(component.host_ids);
  const deployTotal = component.host_ids.length;
  const hubBadgeCls =
    hubTone === 'bad'
      ? 'border-bad/60 bg-bad-soft text-bad-text'
      : hubTone === 'warn'
        ? 'border-warn/50 bg-warn-soft text-warn'
        : 'border-line-strong bg-panel text-muted';

  return (
    <div className="flow-card-wrap">
      {component.instances >= 3 && (
        <span aria-hidden className="flow-card-stack translate-x-[5px] translate-y-[5px] opacity-45" />
      )}
      {component.instances >= 2 && (
        <span aria-hidden className="flow-card-stack translate-x-[2.5px] translate-y-[2.5px] opacity-75" />
      )}

      {hubInCount > 0 && (
        <span
          title={t('map.hubFoldedTip', { count: hubInCount })}
          className={`pointer-events-none absolute -left-1.5 top-1/2 z-10 inline-flex h-[18px] -translate-x-full -translate-y-1/2 items-center gap-0.5 rounded-full border px-1.5 font-mono text-[11px] font-semibold tabular-nums shadow-(--picus-shadow-node) ${hubBadgeCls}`}
        >
          <span aria-hidden className="text-[8px]">◀</span>
          {hubInCount}
        </span>
      )}

      <button
        type="button"
        onClick={onClick}
        title={restart ? undefined : component.fullName ?? component.name}
        aria-pressed={selected}
        className={`flow-card ${statusCls} ${focusCls}`}
      >
        <ComponentBadge component={component} />
        <span className="flow-card-text min-w-0 flex-1">
          <span className="flex min-w-0 items-center gap-1.5">
            <span className="flow-full-name min-w-0 flex-1 truncate text-[13px] font-semibold leading-[18px] text-fg">
              {displayName}
            </span>
            <span className="flow-compact-name hidden min-w-0 flex-1 truncate text-[18px] font-semibold leading-6 text-fg">
              {compactName}
            </span>
            {isEntry && (
              <span className="flow-entry-pill shrink-0 rounded border border-line-strong bg-panel-2 px-1 py-px text-[11px] font-medium leading-[13px] text-muted">
                {t('map.entryBadge')}
              </span>
            )}
            {isNew && (
              <span className="shrink-0 rounded border border-accent/50 bg-accent-soft px-1 py-px text-[11px] font-medium leading-[13px] text-accent-text">
                {t('presence.badge.new')}
              </span>
            )}
          </span>
          <span className="flow-card-sub flex min-w-0 items-center gap-1">
            <span className={`min-w-0 truncate text-[11px] leading-[14px] tabular-nums ${secondaryTone}`}>{secondary}</span>
            {restart && <RestartMark mark={restart} variant="inline" />}
            {showDeployDots && deployTotal > 0 && hosts.length > 0 && (
              <span aria-hidden className="flow-host-dots ml-auto flex min-w-0 items-center gap-[2px] overflow-hidden">
                {hosts.length <= 8 ? (
                  hosts.map(h => (
                    <span
                      key={h.id}
                      className={`size-[4px] min-w-px rounded-[1px] ${hostIdSet.has(h.id) ? 'bg-fg/80' : 'bg-line-strong/55'}`}
                    />
                  ))
                ) : (
                  <span className="truncate font-mono text-[11px] leading-none text-topo-sub tabular-nums">
                    {t('map.hostCount', { count: deployTotal })}
                  </span>
                )}
              </span>
            )}
          </span>
        </span>
        <span aria-hidden data-status-shape={statusDotShape(component.status)} className={`shrink-0 ${dotCls}`} />
      </button>
    </div>
  );
}
