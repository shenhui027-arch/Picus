import { createContext, memo, useContext, useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Activity, ChevronDown, ChevronRight, Cpu, Database, FileText, Gauge, TriangleAlert, Workflow, type LucideIcon } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link, useSearchParams } from 'react-router';
import { useAssetJump } from '../devices/AssetReturn';
import { serviceEntriesQuery } from '../devices/api';
import { serviceContext } from './serviceContext';
import { defaultRangeSeconds } from './query';
import { Count, Dialog, DialogContent, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, Pagination, Popover, PopoverContent, PopoverTrigger, SearchBox, StackBar, StatusPill, Tooltip, type Tone } from '../../ui';
import { compareInstanceIdentity, componentAbnormal, componentRoleOrder, componentServiceId, groupComponents, instancesByName, type NamedInstances } from './components';
import { metricsHref, observationWindow, quoted, scopedLogsHref } from './links';
import { useComponentInstanceDetails, type ComponentCounts, type ComponentRole, type LivenessCheck, type ServiceComponent } from './servicesApi';

const livenessTones: Record<ServiceComponent['liveness'], Tone> = { up: 'ok', partial: 'warn', down: 'bad', unknown: 'neutral' };
const checkClasses: Record<LivenessCheck['state'], string> = { ok: 'text-muted', fail: 'text-bad', unknown: 'text-dim' };

/** Liveness of a component; the popover lists what it was judged from. An unknown one is quiet text, not a badge. */
function Liveness({ component }: { component: ServiceComponent }) {
  const { t } = useTranslation('telemetry');
  const checkText = (check: LivenessCheck) =>
    [
      t(`services.liveness.check.${check.kind}.${check.state}`, { instance: check.instance, port: check.port }),
      check.process,
      check.host,
      check.reason && t(`services.liveness.reason.${check.reason}`),
    ].filter(Boolean).join(' · ');
  const label = t(`services.liveness.${component.liveness}`);
  return (
    <Popover>
      <PopoverTrigger asChild>
        <button type="button" aria-label={`${label} · ${t('services.liveness.evidence')}`} className="motion-fast -mx-1 rounded px-1 text-left transition-colors hover:bg-panel-2">
          <StatusPill tone={livenessTones[component.liveness]}>{label}</StatusPill>
        </button>
      </PopoverTrigger>
      <PopoverContent className="w-80">
        <ul className="flex flex-col gap-1.5">
          {component.checks.map((check, index) => (
            <li key={index} className={`break-words leading-5 ${checkClasses[check.state]}`}>{checkText(check)}</li>
          ))}
        </ul>
      </PopoverContent>
    </Popover>
  );
}

const maxShownPlaces = 2;
const ComponentSearch = createContext('');

function Places({ places }: { places: ServiceComponent['places'] }) {
  const search = useContext(ComponentSearch);
  if (places.length === 0) return <span className="text-dim">—</span>;
  const shown = places.slice(0, maxShownPlaces);
  const more = places.length - shown.length;
  return (
    <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
      {shown.map(place => (
        place.device_id ? (
          <Link key={place.name} to={`/devices/hosts/${place.device_id}${search}`} className="motion-fast truncate font-mono text-xs text-fg transition-colors hover:text-accent-fg">{place.name}</Link>
        ) : (
          <span key={place.name} className="truncate font-mono text-xs text-muted">{place.name}</span>
        )
      ))}
      {more > 0 && (
        <Tooltip content={places.map(place => place.name).join(', ')}>
          <span className="rounded bg-panel-2 px-1 text-[11px] leading-4 text-muted">+{more}</span>
        </Tooltip>
      )}
    </span>
  );
}

function Evidence({ component }: { component: ServiceComponent }) {
  const { t } = useTranslation('telemetry');
  return (
    <span className="flex flex-wrap items-center gap-1">
      {component.evidence.map(kind => (
        <span key={kind} className="rounded border border-line px-1.5 text-[11px] leading-[18px] text-muted">{t(`services.components.evidence.${kind}`)}</span>
      ))}
      {component.runtime && <span className="rounded border border-line px-1.5 text-[11px] leading-[18px] text-muted">{t(`services.components.runtime.${component.runtime}`)}</span>}
    </span>
  );
}

const iconLink = 'motion-fast inline-flex size-7 items-center justify-center rounded-md text-dim transition-colors hover:bg-panel-2 hover:text-fg';

function InstanceMenuItems({ instances }: { instances: NamedInstances['instances'] }) {
  const search = useContext(ComponentSearch);
  const details = useComponentInstanceDetails(instances);
  const identified = instances.map((instance, index) => {
    const detail = details[index].data?.instance;
    return { ...instance, host: detail?.host?.name || instance.host, address: detail?.address || instance.address };
  });
  // Keep links in ID order during the initial lookup so responses do not move rows one by one.
  if (details.every(detail => !detail.isPending)) identified.sort(compareInstanceIdentity);

  return identified.map(({ id, host, address }) => {
    const identity = [host, address].filter(Boolean).join(' · ');
    return (
      <DropdownMenuItem key={id} asChild className="justify-between font-mono">
        <Link to={`/devices/middleware/${id}${search}`}>
          {identity && <span className="min-w-0 break-all">{identity}</span>}
          <span className="shrink-0 text-xs tabular-nums text-muted">#{id}</span>
        </Link>
      </DropdownMenuItem>
    );
  });
}

function InstanceChip({ group: { name, instances }, monitor = false }: { group: NamedInstances; monitor?: boolean }) {
  const { t } = useTranslation('telemetry');
  const search = useContext(ComponentSearch);
  const Icon = monitor ? Gauge : Database;
  const hint = t(monitor ? 'services.components.monitorsHint' : 'services.components.middleware');
  const label = <><Icon size={11} aria-hidden />{monitor ? t('services.components.monitors', { name }) : name}</>;
  const className = `motion-fast inline-flex items-center gap-1 rounded px-1.5 font-mono text-[11px] leading-[18px] ${monitor
    ? 'border border-line text-muted transition-colors hover:border-line-strong hover:text-fg'
    : 'bg-accent-soft text-accent-text transition-[filter] hover:brightness-125'}`;

  if (instances.length === 1) {
    return (
      <Tooltip content={hint}>
        <Link to={`/devices/middleware/${instances[0].id}${search}`} className={className}>{label}</Link>
      </Tooltip>
    );
  }

  return (
    <DropdownMenu>
      <Tooltip content={hint}>
        <DropdownMenuTrigger asChild>
          <button type="button" className={className}>
            {label}
            <span className="tabular-nums opacity-70">×{instances.length}</span>
            <ChevronDown size={10} aria-hidden />
          </button>
        </DropdownMenuTrigger>
      </Tooltip>
      <DropdownMenuContent align="start" className="max-w-72">
        <div role="presentation" className="max-h-60 overflow-y-auto">
          <InstanceMenuItems instances={instances} />
        </div>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function Row({ component, time, jump, serviceId }: { component: ServiceComponent; time: ReturnType<typeof observationWindow>; jump: ReturnType<typeof useAssetJump>; serviceId?: number }) {
  const { seconds = defaultRangeSeconds, interval } = time;
  const { t } = useTranslation('telemetry');
  const search = useContext(ComponentSearch);
  const abnormal = componentAbnormal(component);
  const name = <span className={`truncate font-mono text-[13px] ${abnormal ? 'font-semibold text-fg' : 'text-fg/90'}`}>{component.name}</span>;
  return (
    <div role="row" className={`grid min-h-10 items-center border-t border-panel-2 py-1 pl-4 pr-2 ${columns} ${abnormal ? 'bg-bad-soft/40 shadow-[inset_2px_0_0_var(--color-bad)]' : ''}`}>
      <div role="cell" className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
        {serviceId ? <Link to={`/services/${serviceId}${search}`} className="inline-flex min-w-0 hover:underline">{name}</Link> : name}
        {component.environment === 'demo' && <StatusPill tone="info">{t('common.demo')}</StatusPill>}
        {instancesByName(component.middleware).map(group => <InstanceChip key={`middleware:${group.name}`} group={group} />)}
        {component.monitors?.length
          ? instancesByName(component.monitors).map(group => <InstanceChip key={`monitor:${group.name}`} group={group} monitor />)
          : component.monitors_kind?.map(kind => (
              <Tooltip key={`k${kind}`} content={t('services.components.monitorsHint')}>
                <span className="inline-flex items-center gap-1 rounded border border-line px-1.5 font-mono text-[11px] leading-[18px] text-muted">
                  <Gauge size={11} aria-hidden />
                  {t('services.components.monitors', { name: kind })}
                </span>
              </Tooltip>
            ))}
        {component.role === 'middleware' && component.middleware.length === 0 && !component.monitors?.length && !component.monitors_kind?.length && (
          <Tooltip content={t('services.components.middlewareObservedHint')}>
            <span className="inline-flex items-center gap-1 rounded border border-line px-1.5 text-[11px] leading-[18px] text-dim">
              <Database size={10} aria-hidden />
              {t('services.components.middlewareObserved')}
            </span>
          </Tooltip>
        )}
      </div>
      <div role="cell"><Evidence component={component} /></div>
      <div role="cell"><Liveness component={component} /></div>
      <div role="cell" className="min-w-0"><Places places={component.places} /></div>
      <div role="cell" className="flex justify-end">
        {component.evidence.includes('scrape') && (
          <Tooltip content={t('services.components.metrics')}>
            <Link state={jump} to={metricsHref(`up{job=${quoted(component.name)}}`, seconds, interval)} aria-label={t('services.components.metrics')} className={iconLink}><Activity size={14} aria-hidden /></Link>
          </Tooltip>
        )}
        {component.evidence.includes('logs') && (
          <Tooltip content={t('services.components.logs')}>
            <Link state={jump} to={scopedLogsHref({ service: component.name, environment: component.environment, ...interval }, seconds)} aria-label={t('services.components.logs')} className={iconLink}><FileText size={14} aria-hidden /></Link>
          </Tooltip>
        )}
      </div>
    </div>
  );
}

// Literal class names so Tailwind can see them; the header and every row share the columns.
const columns = 'grid-cols-[minmax(200px,1.5fr)_minmax(150px,1fr)_88px_minmax(150px,1.1fr)_64px] gap-x-3';

/** A category: one card on the page, one list in a dialog. `abnormal` gathers failed liveness across roles. */
type Category = 'abnormal' | ComponentRole;

const categoryIcons: Record<Category, LucideIcon> = {
  abnormal: TriangleAlert,
  application: Workflow,
  middleware: Database,
  observability: Gauge,
  system: Cpu,
};

/** Above this many rows the dialog offers its own filter. */
const filterFrom = 8;
const pageSize = 25;

function ComponentTable({ items }: { items: ServiceComponent[] }) {
  const [params] = useSearchParams();
  // Only the open dialog needs the identity index. An exact namespace query would miss scoped matches.
  const nodes = useQuery({ ...serviceEntriesQuery([]), enabled: true });
  const search = serviceContext(params).toString();
  const time = observationWindow(params);
  const jump = useAssetJump();
  const { t } = useTranslation('telemetry');
  return (
    <div className="-mx-4 overflow-x-auto">
      <div role="table" aria-label={t('services.components.label')} className="min-w-[760px] text-[13px] leading-5">
        <div role="row" className={`sticky top-0 z-[1] grid bg-panel py-2 pl-4 pr-2 text-xs text-muted ${columns}`}>
          <span role="columnheader">{t('services.components.table.component')}</span>
          <span role="columnheader">{t('services.components.table.evidence')}</span>
          <span role="columnheader">{t('services.components.table.liveness')}</span>
          <span role="columnheader">{t('services.components.table.places')}</span>
          <span role="columnheader" className="sr-only">{t('services.components.table.links')}</span>
        </div>
        <div role="rowgroup">
          <ComponentSearch.Provider value={search ? `?${search}` : ''}>
            {items.map(item => <Row key={JSON.stringify([item.environment, item.name])} component={item} time={time} jump={jump}
              serviceId={componentServiceId(item, nodes.data?.items ?? [])} />)}
          </ComponentSearch.Provider>
        </div>
      </div>
    </div>
  );
}

function CategoryDialog({ category, items, onClose }: { category: Category | null; items: ServiceComponent[]; onClose: () => void }) {
  const { t } = useTranslation('telemetry');
  const [filter, setFilter] = useState('');
  const [page, setPage] = useState(1);
  // Keep the last category while the dialog animates out.
  const [shown, setShown] = useState(category);
  if (category && category !== shown) {
    setShown(category);
    setFilter('');
    setPage(1);
  }
  const list = useMemo(() => filter.trim() ? groupComponentsFlat(items, filter) : items, [items, filter]);
  const current = Math.min(page, Math.max(1, Math.ceil(list.length / pageSize)));
  return (
    <Dialog open={category !== null} onOpenChange={next => { if (!next) onClose(); }}>
      {shown && (
        <DialogContent
          size="xl"
          title={(
            <span className="flex items-center gap-2">
              {t(`services.components.groups.${shown}`)}
              <Count value={items.length} className="rounded bg-panel-2 px-1.5 text-xs font-semibold leading-5 text-muted" />
            </span>
          )}
        >
          {items.length > filterFrom && (
            <SearchBox value={filter} onChange={value => { setFilter(value); setPage(1); }} label={t('services.components.filter')} placeholder={t('services.components.filter')} className="max-w-72" />
          )}
          {list.length === 0
            ? <p className="py-6 text-center text-[13px] text-muted">{t('services.components.noMatch')}</p>
            : <ComponentTable key={current} items={list.slice((current - 1) * pageSize, current * pageSize)} />}
          {list.length > pageSize && (
            <div className="-mx-4 shrink-0">
              <Pagination jump page={current} pageSize={pageSize} total={list.length} onPage={setPage} />
            </div>
          )}
        </DialogContent>
      )}
    </Dialog>
  );
}

const groupComponentsFlat = (items: ServiceComponent[], search: string) => {
  const groups = groupComponents(items, { search });
  return [...groups.abnormal, ...componentRoleOrder.flatMap(role => groups[role])];
};

const previewNames = 3;

function CategoryCell({ category, items, total, onOpen }: { category: Category; items: ServiceComponent[]; total: number; onOpen: () => void }) {
  const { t } = useTranslation('telemetry');
  const Icon = categoryIcons[category];
  const counts = { down: 0, partial: 0, up: 0, unknown: 0 };
  for (const item of items) counts[item.liveness]++;
  const abnormal = counts.down + counts.partial;
  const alarm = category === 'abnormal';
  const empty = items.length === 0;
  const names = items.slice(0, previewNames).map(item => item.name);
  const more = items.length - names.length;
  return (
    <button
      type="button"
      disabled={empty}
      onClick={onOpen}
      aria-haspopup="dialog"
      className={`motion-fast group flex min-w-0 flex-col justify-between gap-1 px-3 py-2.5 text-left transition-colors disabled:opacity-45 ${alarm ? 'bg-bad-soft/40 enabled:hover:bg-bad-soft/60' : 'enabled:hover:bg-panel-2'}`}
    >
      <span className="flex items-center gap-1.5 text-xs">
        <Icon size={12} aria-hidden className={alarm || abnormal > 0 ? 'text-bad-text' : 'text-dim'} />
        <span className={`truncate ${alarm ? 'font-medium text-bad-text' : 'text-muted'}`}>{t(`services.components.groups.${category}`)}</span>
        {!alarm && abnormal > 0 && (
          <span className="inline-flex items-center gap-1 font-semibold tabular-nums text-bad-text">
            <span aria-hidden className="size-1.5 rounded-full bg-bad" />
            {abnormal}
          </span>
        )}
        <ChevronRight size={13} aria-hidden className="motion-fast ml-auto shrink-0 text-dim opacity-0 transition-[opacity,transform] group-enabled:group-hover:translate-x-0.5 group-enabled:group-hover:opacity-100" />
      </span>
      <span className="flex items-center gap-2.5">
        <span className="flex items-baseline gap-1">
          <Count value={items.length} className={`text-xl font-semibold leading-7 tabular-nums ${alarm ? 'text-bad-text' : 'text-fg'}`} />
          {items.length !== total && <span className="text-xs tabular-nums text-dim">/{total}</span>}
        </span>
        <StackBar subject={t(`services.components.groups.${category}`)} className="min-w-8 flex-1" segments={[
          { label: t('services.liveness.down'), value: counts.down, tone: 'bad' },
          { label: t('services.liveness.partial'), value: counts.partial, tone: 'warn' },
          { label: t('services.liveness.up'), value: counts.up, tone: 'ok' },
          { label: t('services.liveness.unknown'), value: counts.unknown, tone: 'neutral' },
        ]} />
      </span>
      <span className="block truncate font-mono text-[11px] leading-4 text-dim">
        {names.length > 0 ? names.join(', ') : '—'}
        {more > 0 && <span className="font-sans"> +{more}</span>}
      </span>
    </button>
  );
}

/**
 * Discovered programs without span metrics, one cell per category in the page's summary band so
 * none sinks below a long list: failed liveness first when there is any, then each role. A cell
 * opens its full list in a dialog.
 */
export const ServiceComponents = memo(function ServiceComponents({ items, counts, search, onlyAbnormal }: { items: ServiceComponent[]; counts: ComponentCounts; search: string; onlyAbnormal: boolean }) {
  const { t } = useTranslation('telemetry');
  const [open, setOpen] = useState<Category | null>(null);
  const groups = groupComponents(items, { search, onlyAbnormal });
  // A role's cell counts its failed members too, pinned first in its list.
  const lists: Record<Category, ServiceComponent[]> = {
    abnormal: groups.abnormal,
    application: [], middleware: [], observability: [], system: [],
  };
  for (const role of componentRoleOrder) lists[role] = [...groups.abnormal.filter(item => item.role === role), ...groups[role]];
  const abnormalTotal = counts.down + counts.partial;
  const shownCategories: Category[] = [
    ...(abnormalTotal > 0 ? ['abnormal' as const] : []),
    ...componentRoleOrder.filter(role => counts.roles[role] > 0),
  ];

  return (
    <section aria-label={t('services.components.label')} className={`grid grid-cols-[repeat(auto-fit,minmax(160px,1fr))] gap-px overflow-hidden rounded-[10px] border bg-line ${abnormalTotal > 0 ? 'border-bad-line' : 'border-line'}`}>
      {shownCategories.map(category => (
        <div key={category} className="grid bg-panel">
          <CategoryCell
            category={category}
            items={lists[category]}
            total={category === 'abnormal' ? abnormalTotal : counts.roles[category]}
            onOpen={() => setOpen(category)}
          />
        </div>
      ))}
      <CategoryDialog category={open} items={open ? lists[open] : []} onClose={() => setOpen(null)} />
    </section>
  );
});
