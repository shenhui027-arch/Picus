import { ChevronDown, ChevronUp, EyeOff } from 'lucide-react';
import { memo, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { IconButton } from '../../../ui';
import type { MapComponent } from './api';
import { ComponentList } from './ComponentList';
import { compare, ORPHAN_REASONS, type FlowProjection, type OrphanReason } from './flowModel';
import { STATUS_RANK } from './visual';

const OrphanList = memo(function OrphanList({ items, reason, onSelectNode }: {
  items: MapComponent[];
  reason: OrphanReason;
  onSelectNode: (id: number) => void;
}) {
  const { t } = useTranslation('topology');
  const sorted = useMemo(() => [...items].sort((a, b) => STATUS_RANK[b.status] - STATUS_RANK[a.status] || compare(a.name, b.name)), [items]);
  return (
    <ComponentList
      items={sorted}
      label={t(`map.orphanReason.${reason}`)}
      detail={comp => comp.family || t(`kind.${comp.kind}`)}
      onSelect={comp => {
        if (comp.node_ids.length > 0) onSelectNode(comp.node_ids[0]);
      }}
    />
  );
});

export function FlowOrphanTray({ groups, totalOrphans, width, onSelectNode }: {
  groups: FlowProjection['trayGroups'];
  totalOrphans: number;
  width: number;
  onSelectNode: (id: number) => void;
}) {
  const { t } = useTranslation('topology');
  const [trayOpen, setTrayOpen] = useState(false);
  if (totalOrphans === 0) return null;

  const compactTray = width < 1024;
  return (
    <div className={`absolute left-4 flex max-h-[calc(100%-5rem)] flex-col ${width < 640 ? 'bottom-14' : 'bottom-4'} ${compactTray || trayOpen ? 'max-w-[calc(100%-2rem)]' : 'max-w-[calc(100%-22rem)]'} ${trayOpen ? 'z-30' : 'z-20'}`}>
      {!trayOpen ? (
        <div className="flex items-center gap-1.5 rounded-xl border border-line-strong bg-panel/95 px-2.5 py-1.5 shadow-float backdrop-blur-sm">
          <button
            type="button"
            aria-expanded={false}
            onClick={() => setTrayOpen(true)}
            className="motion-fast inline-flex items-center gap-1.5 rounded-md px-1 py-0.5 text-xs font-medium text-fg transition-colors hover:bg-panel-2"
          >
            <EyeOff size={13} aria-hidden className="text-muted" />
            <span>{t('map.orphanTitle')}</span>
            <span className="rounded bg-panel-2 px-1.5 py-px font-mono text-[11px] font-semibold tabular-nums text-fg">
              {totalOrphans}
            </span>
          </button>
          <IconButton
            size="sm"
            label={t('flow.unobservedExpand')}
            onClick={() => setTrayOpen(true)}
          >
            <ChevronUp size={14} aria-hidden />
          </IconButton>
        </div>
      ) : (
        <div className="topo-fade-in flex max-h-[min(400px,52vh)] w-[390px] max-w-full flex-col overflow-hidden rounded-xl border border-line-strong bg-panel shadow-modal">
          <div className="flex items-center justify-between gap-2 border-b border-line px-3 py-2">
            <div className="flex items-center gap-2">
              <EyeOff size={14} aria-hidden className="text-muted" />
              <span className="text-xs font-semibold text-fg">{t('map.orphanTitle')}</span>
              <span className="rounded bg-panel-2 px-1.5 py-px font-mono text-[11px] font-semibold tabular-nums text-fg">
                {totalOrphans}
              </span>
            </div>
            <IconButton
              size="sm"
              aria-expanded={true}
              label={t('flow.unobservedCollapse')}
              onClick={() => setTrayOpen(false)}
            >
              <ChevronDown size={14} aria-hidden />
            </IconButton>
          </div>
          <div className="min-h-0 flex-1 space-y-2.5 overflow-y-auto p-2.5">
            {ORPHAN_REASONS.map(reason => {
              const items = groups.get(reason) ?? [];
              if (items.length === 0) return null;
              return (
                <div key={reason}>
                  <div className="mb-1 flex items-center justify-between gap-2 px-1">
                    <span className="text-[11px] font-semibold text-muted">
                      {t(`map.orphanReason.${reason}`)} ({items.length})
                    </span>
                    {reason === 'not_traced' && (
                      <Link to="/settings/edge" className="text-[11px] text-accent-fg hover:underline">
                        {t('map.orphanActionTrace')}
                      </Link>
                    )}
                  </div>
                  <OrphanList reason={reason} items={items} onSelectNode={onSelectNode} />
                </div>
              );
            })}
          </div>
        </div>
      )}
    </div>
  );
}
