import { memo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { SlidersHorizontal } from 'lucide-react';
import {
  Button,
  Popover,
  PopoverContent,
  PopoverTrigger,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  ToggleChips,
} from '../../../ui';
import type { MapComponent, MapSystem } from './api';

export type ComponentKind = MapComponent['kind'];
export const ALL_KINDS: ComponentKind[] = ['service', 'middleware', 'external', 'workload'];

// Radix registers closed options too. Populate the full list on first focus for
// keyboard typeahead, or on open for pointer users. Keep it mounted thereafter.
export const SystemPicker = memo(function SystemPicker({ systems, value, onChange, deferOptions = false }: {
  systems: MapSystem[];
  value: string;
  onChange: (value: string) => void;
  deferOptions?: boolean;
}) {
  const { t } = useTranslation('topology');
  const [ready, setReady] = useState(!deferOptions);
  const options = ready ? systems : systems.filter(sys => sys.id === value);
  return (
    <Select value={value} onValueChange={onChange} onOpenChange={open => { if (open) setReady(true); }}>
      <SelectTrigger onFocus={() => setReady(true)} aria-label={t('filter.application')} className="w-auto! max-w-[220px] border-line bg-panel">
        <span className="flex min-w-0 items-center gap-1.5">
          <span className="shrink-0 text-dim">{t('map.systemLabel')}</span>
          <span className="truncate"><SelectValue /></span>
        </span>
      </SelectTrigger>
      <SelectContent>
        <SelectItem value="all">{t('filter.all')}</SelectItem>
        {options.map(sys => (
          <SelectItem key={sys.id} value={sys.id}>{sys.name}</SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
});

export function DisplayOptions({ enabledKinds, setEnabledKinds, displayOverrides, width, children }: {
  enabledKinds: Set<ComponentKind>;
  setEnabledKinds: (next: Set<ComponentKind>) => void;
  displayOverrides: number;
  width: 'w-[240px]' | 'w-[248px]';
  children: ReactNode;
}) {
  const { t } = useTranslation('topology');
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button variant="secondary">
          <SlidersHorizontal size={14} aria-hidden />
          <span className="max-sm:sr-only">{t('filter.displayOptions')}</span>
          {displayOverrides > 0 && (
            <span className="rounded-full bg-accent-soft px-1.5 text-[11px] font-semibold tabular-nums text-accent-text">
              {displayOverrides}
            </span>
          )}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className={`flex ${width} flex-col gap-2.5 p-3`}>
        <div className="text-[11px] font-medium text-dim">{t('map.kindFilter')}</div>
        <ToggleChips<ComponentKind>
          size="sm"
          aria-label={t('map.kindFilter')}
          value={[...enabledKinds]}
          onChange={next => {
            if (next.length > 0) setEnabledKinds(new Set(next));
          }}
          options={ALL_KINDS.map(kind => ({
            value: kind,
            label: t(`kind.${kind}`),
          }))}
        />
        <div className="h-px bg-line" />
        {children}
      </PopoverContent>
    </Popover>
  );
}
