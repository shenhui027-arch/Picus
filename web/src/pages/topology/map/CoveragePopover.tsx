import { memo, useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Activity } from 'lucide-react';
import { Popover, PopoverContent, PopoverTrigger } from '../../../ui';
import { reasonText } from '../format';
import type { MapComponent, MapView } from './api';
import { ComponentList } from './ComponentList';

type CoverageProps = {
  components: MapComponent[];
  onSelect: (key: string) => void;
  view: 'flow' | 'arch' | 'deploy';
};

export function CoveragePopover({ coverage, components, onSelect, view }: CoverageProps & { coverage: MapView['coverage'] }) {
  const { t } = useTranslation('topology');
  return (
    <Popover>
      <PopoverTrigger asChild>
        <button
          type="button"
          className={`motion-fast inline-flex h-8 items-center gap-1.5 rounded-lg border border-line bg-panel px-2.5 text-xs text-muted transition-colors hover:border-line-strong hover:text-fg${view === 'flow' ? ' max-sm:order-2' : ''}`}
        >
          <Activity size={13} aria-hidden className="text-dim" />
          <span className="tabular-nums">
            {t('map.coverage', { withHealth: coverage.with_health, total: coverage.total })}
          </span>
        </button>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-80 p-3">
        <div className="mb-2 flex items-center justify-between gap-2">
          <span className="text-xs font-semibold text-fg">{t('map.coverageTitle')}</span>
          <span className="font-mono text-[11px] tabular-nums text-dim">
            {coverage.with_health}/{coverage.total}
          </span>
        </div>
        <CoverageList components={components} onSelect={onSelect} view={view} />
      </PopoverContent>
    </Popover>
  );
}

const CoverageList = memo(function CoverageList({ components, onSelect, view }: CoverageProps) {
  const { t } = useTranslation('topology');
  const unknownComps = useMemo(() => components
    .filter(c => c.status === 'unknown')
    .sort((a, b) => a.name < b.name ? -1 : a.name > b.name ? 1 : 0), [components]);
  if (!unknownComps.length) return <p className="text-xs text-muted">{t('map.coverageAllKnown')}</p>;
  const detail = (comp: MapComponent) => comp.reason ? reasonText(comp.reason) : t('map.coverageUnknown');
  return view === 'flow' ? (
    <ComponentList
      scroll
      items={unknownComps}
      label={t('map.coverageTitle')}
      onSelect={comp => onSelect(comp.key)}
      detail={detail}
    />
  ) : (
    <ul className="m-0 flex max-h-60 list-none flex-col gap-1 overflow-y-auto p-0">
      {unknownComps.map(comp => (
        <li key={comp.key}>
          <button
            type="button"
            onClick={() => onSelect(comp.key)}
            className="flex w-full items-center justify-between gap-2 rounded-md px-2 py-1 text-left text-xs transition-colors hover:bg-panel-2"
          >
            <span className="min-w-0 flex-1 truncate font-mono text-fg" title={comp.fullName}>{comp.name}</span>
            <span className="shrink-0 text-[11px] text-dim">{detail(comp)}</span>
          </button>
        </li>
      ))}
    </ul>
  );
});
