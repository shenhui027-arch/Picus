import { useState, type ReactNode } from 'react';
import { Activity, ChevronDown, ChevronRight, Database, FileText, Gauge } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Count, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, Popover, PopoverContent, PopoverTrigger, StatusPill, Tooltip, type Tone } from '../../ui';
import { compareInstanceIdentity, componentAbnormal, componentRoleOrder, groupComponents, instancesByName, type NamedInstances } from './components';
import { InstrumentationButton } from './InstrumentationDrawer';
import { metricsHref, quoted, scopedLogsHref } from './links';
import { useComponentInstanceDetails, type ComponentCounts, type ComponentRole, type LivenessCheck, type ServiceComponent } from './servicesApi';

export const componentsAnchor = 'service-components';

/**
 * Animates a collapsible group of rows using grid-rows while keeping `role="presentation"` on the
 * wrappers so ARIA `role="table"` > `role="rowgroup"` > `role="row"` stays valid.
 */
function Expand({ open, id, children }: { open: boolean; id?: string; children: ReactNode }) {
  const [opened, setOpened] = useState(open);
  if (open && !opened) setOpened(true);
  return (
    <div
      id={id}
      role="presentation"
      inert={!open}
      className={`motion-base grid transition-[grid-template-rows,opacity] ${open ? 'grid-rows-[1fr] opacity-100' : 'grid-rows-[0fr] opacity-0'}`}
    >
      <div role="presentation" className="min-h-0 overflow-hidden">{opened && children}</div>
    </div>
  );
}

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
          {component.liveness === 'unknown' ? <span className="text-xs text-dim">{label}</span> : <StatusPill tone={livenessTones[component.liveness]}>{label}</StatusPill>}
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

function Places({ places }: { places: ServiceComponent['places'] }) {
  if (places.length === 0) return <span className="text-dim">—</span>;
  const shown = places.slice(0, maxShownPlaces);
  const more = places.length - shown.length;
  return (
    <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
      {shown.map(place => (
        place.device_id ? (
          <Link key={place.name} to={`/devices/hosts/${place.device_id}`} className="motion-fast truncate font-mono text-xs text-fg transition-colors hover:text-accent-fg">{place.name}</Link>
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
      {component.runtime && <span className="text-[11px] text-dim">{t(`services.components.runtime.${component.runtime}`)}</span>}
    </span>
  );
}

const iconLink = 'motion-fast inline-flex size-7 items-center justify-center rounded-md text-dim transition-colors hover:bg-panel-2 hover:text-fg';

function InstanceMenuItems({ instances }: { instances: NamedInstances['instances'] }) {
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
        <Link to={`/devices/middleware/${id}`}>
          {identity && <span className="min-w-0 break-all">{identity}</span>}
          <span className="shrink-0 text-xs tabular-nums text-muted">#{id}</span>
        </Link>
      </DropdownMenuItem>
    );
  });
}

function InstanceChip({ group: { name, instances }, monitor = false }: { group: NamedInstances; monitor?: boolean }) {
  const { t } = useTranslation('telemetry');
  const Icon = monitor ? Gauge : Database;
  const hint = t(monitor ? 'services.components.monitorsHint' : 'services.components.middleware');
  const label = <><Icon size={11} aria-hidden />{monitor ? t('services.components.monitors', { name }) : name}</>;
  const className = `motion-fast inline-flex items-center gap-1 rounded px-1.5 font-mono text-[11px] ${monitor
    ? 'border border-line text-muted leading-[16px] transition-colors hover:border-line-strong hover:text-fg'
    : 'bg-accent-soft text-accent-text leading-[18px] transition-[filter] hover:brightness-125'}`;

  if (instances.length === 1) {
    return (
      <Tooltip content={hint}>
        <Link to={`/devices/middleware/${instances[0].id}`} className={className}>{label}</Link>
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

function Row({ component, seconds, quiet = false }: { component: ServiceComponent; seconds: number; quiet?: boolean }) {
  const { t } = useTranslation('telemetry');
  const abnormal = componentAbnormal(component);
  return (
    <div role="row" className={`grid min-h-10 items-center border-t border-panel-2 py-1 pl-4 pr-2 ${columns} ${abnormal ? 'bg-bad-soft/40 shadow-[inset_2px_0_0_var(--color-bad)]' : ''}`}>
      <div role="cell" className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
        <span className={`truncate font-mono text-[13px] ${abnormal ? 'font-semibold text-fg' : quiet ? 'text-muted' : 'text-fg/90'}`}>{component.name}</span>
        {component.environment === 'demo' && <StatusPill tone="info">{t('common.demo')}</StatusPill>}
        {instancesByName(component.middleware).map(group => <InstanceChip key={`middleware:${group.name}`} group={group} />)}
        {component.monitors?.length
          ? instancesByName(component.monitors).map(group => <InstanceChip key={`monitor:${group.name}`} group={group} monitor />)
          : component.monitors_kind?.map(kind => (
              <Tooltip key={`k${kind}`} content={t('services.components.monitorsHint')}>
                <span className="inline-flex items-center gap-1 rounded border border-line px-1.5 font-mono text-[11px] leading-[16px] text-muted">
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
            <Link to={metricsHref(`up{job=${quoted(component.name)}}`, seconds)} aria-label={t('services.components.metrics')} className={iconLink}><Activity size={14} aria-hidden /></Link>
          </Tooltip>
        )}
        {component.evidence.includes('logs') && (
          <Tooltip content={t('services.components.logs')}>
            <Link to={scopedLogsHref({ service: component.name }, seconds)} aria-label={t('services.components.logs')} className={iconLink}><FileText size={14} aria-hidden /></Link>
          </Tooltip>
        )}
      </div>
    </div>
  );
}

// Literal class names so Tailwind can see them; the header and every group share the columns.
const columns = 'grid-cols-[minmax(200px,1.5fr)_minmax(150px,1fr)_88px_minmax(150px,1.1fr)_64px] gap-x-3';

const defaultVisibleComponents = 10;

const roleDefaults: Record<ComponentRole, { open: boolean; quiet: boolean }> = {
  application: { open: true, quiet: false },
  middleware: { open: true, quiet: false },
  observability: { open: false, quiet: true },
  system: { open: false, quiet: true },
};

const secondaryRoles: readonly Exclude<ComponentRole, 'application'>[] = ['middleware', 'observability', 'system'];

function RoleGroup({
  role,
  items,
  open,
  searching,
  seconds,
  controlsId,
  onToggle,
  headless = false,
}: {
  /** No header row: the section title already names this group and nothing sits above it. */
  headless?: boolean;
  role: ComponentRole;
  items: ServiceComponent[];
  open: boolean;
  searching: boolean;
  seconds: number;
  controlsId: string;
  onToggle: () => void;
}) {
  const { t } = useTranslation('telemetry');
  const [showAll, setShowAll] = useState(false);
  const { open: defaultOpen, quiet } = roleDefaults[role];
  const capped = defaultOpen && !searching && !showAll && items.length > defaultVisibleComponents;
  const shownItems = capped ? items.slice(0, defaultVisibleComponents) : items;

  return (
    <div role="rowgroup">
      {!headless && <div role="row" className="border-t border-panel-2 bg-bg/35">
        <div role="cell" aria-colspan={5}>
          <button
            type="button"
            aria-expanded={open}
            aria-controls={controlsId}
            onClick={onToggle}
            className="motion-fast flex w-full items-center gap-2 py-2 pl-4 pr-2 text-left text-xs font-medium text-muted transition-colors hover:bg-panel-2 hover:text-fg"
          >
            <ChevronRight size={13} aria-hidden className={`motion-base transition-transform ${open ? 'rotate-90' : ''}`} />
            <span>{t(`services.components.groups.${role}`)}</span>
            {role === 'middleware' && <span className="font-normal text-dim">· {t('services.components.groups.middlewareHint')}</span>}
            <Count value={items.length} className={quiet ? 'text-dim' : 'rounded bg-panel-2 px-1.5 text-[11px] font-semibold leading-4 text-muted'} />
          </button>
        </div>
      </div>}
      <Expand open={headless || open} id={controlsId}>
        {shownItems.map(item => (
          <Row key={JSON.stringify([item.environment, item.name])} component={item} seconds={seconds} quiet={quiet} />
        ))}
        {defaultOpen && !searching && items.length > defaultVisibleComponents && (
          <div role="row" className="border-t border-panel-2">
            <div role="cell" aria-colspan={5} className="px-4 py-2">
              <button
                type="button"
                onClick={() => setShowAll(prev => !prev)}
                className="text-xs font-medium text-accent-fg hover:text-accent-text"
              >
                {showAll
                  ? t('services.components.collapseRest')
                  : t('services.components.showRest', { count: items.length - defaultVisibleComponents })}
              </button>
            </div>
          </div>
        )}
      </Expand>
    </div>
  );
}

/**
 * Discovered programs without span metrics, grouped by role: failed liveness pinned on top,
 * applications needing tracing and middleware open by default, observability and host system
 * components collapsed behind one click unless matched by search.
 */
export function ServiceComponents({ items, counts, search, onlyAbnormal, seconds, openSignal = 0 }: { items: ServiceComponent[]; counts: ComponentCounts; search: string; onlyAbnormal: boolean; seconds: number; openSignal?: number }) {
  const { t } = useTranslation('telemetry');
  const [open, setOpen] = useState<boolean | null>(null);
  const [lastSignal, setLastSignal] = useState(openSignal);
  if (openSignal !== lastSignal) {
    setLastSignal(openSignal);
    setOpen(true);
  }
  const [groupOpen, setGroupOpen] = useState<Partial<Record<ComponentRole, boolean>>>({});
  const groups = groupComponents(items, { search, onlyAbnormal });
  const searching = search.trim() !== '';
  const matched = groups.abnormal.length + componentRoleOrder.reduce((sum, role) => sum + groups[role].length, 0);
  const shown = open ?? true;
  const applicationCount = counts.roles.application;
  const abnormal = counts.down + counts.partial;
  const otherRoleCounts = secondaryRoles.map(role => ({ role, value: counts.roles[role] })).filter(entry => entry.value > 0);
  const panel = `${componentsAnchor}-list`;

  let body: ReactNode;
  if (matched === 0) body = <p className="border-t border-panel-2 px-4 py-6 text-center text-[13px] text-muted">{t('services.components.noMatch')}</p>;
  else {
    body = (
      <div className="overflow-x-auto">
        <div role="table" aria-label={t('services.components.label')} className="min-w-[760px] text-[13px] leading-5">
          <div role="row" className={`grid border-t border-panel-2 pl-4 pr-2 py-2 text-xs text-muted ${columns}`}>
            <span role="columnheader">{t('services.components.table.component')}</span>
            <span role="columnheader">{t('services.components.table.evidence')}</span>
            <span role="columnheader">{t('services.components.table.liveness')}</span>
            <span role="columnheader">{t('services.components.table.places')}</span>
            <span role="columnheader" className="sr-only">{t('services.components.table.links')}</span>
          </div>
          {groups.abnormal.length > 0 && (
            <div role="rowgroup">
              <div role="row" className="border-t border-panel-2 bg-bad-soft/20">
                <div role="cell" aria-colspan={5} className="flex items-center gap-2 py-2 pl-4 pr-2 text-xs font-medium text-bad-text">
                  <span aria-hidden className="size-1.5 rounded-full bg-bad" />
                  <span>{t('services.components.groups.abnormal')}</span>
                  <Count value={groups.abnormal.length} className="rounded bg-bad-soft px-1.5 text-[11px] font-semibold leading-4 text-bad-text" />
                </div>
              </div>
              {groups.abnormal.map(item => (
                <Row key={JSON.stringify([item.environment, item.name])} component={item} seconds={seconds} />
              ))}
            </div>
          )}
          {componentRoleOrder.map(role => {
            const list = groups[role];
            if (list.length === 0) return null;
            const roleShown = groupOpen[role] ?? (roleDefaults[role].open || (searching && list.length > 0));
            return (
              <RoleGroup
                key={role}
                role={role}
                items={list}
                open={roleShown}
                searching={searching}
                seconds={seconds}
                controlsId={`${panel}-${role}`}
                onToggle={() => setGroupOpen(prev => ({ ...prev, [role]: !roleShown }))}
                headless={role === 'application' && groups.abnormal.length === 0}
              />
            );
          })}
        </div>
      </div>
    );
  }

  return (
    <section id={componentsAnchor} className={`scroll-mt-4 rounded-[10px] border bg-panel ${abnormal > 0 ? 'border-bad-line' : 'border-line'}`}>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2 py-2 pl-2 pr-3">
        <button
          type="button" aria-expanded={shown} aria-controls={panel}
          onClick={() => setOpen(!shown)}
          className="motion-fast group flex min-w-0 items-center gap-2 rounded-md px-2 py-1 text-left transition-colors hover:bg-panel-2"
        >
          <ChevronRight size={15} aria-hidden className={`motion-base shrink-0 text-muted transition-transform ${shown ? 'rotate-90' : ''}`} />
          <span className="text-sm font-semibold">{t('services.components.title')}</span>
          <Count value={applicationCount} className={`rounded bg-panel-2 px-1.5 text-xs font-semibold leading-5 ${applicationCount > 0 ? 'text-fg' : 'text-dim'}`} />
        </button>
        {(abnormal > 0 || otherRoleCounts.length > 0) && (
          <span className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs">
            {abnormal > 0 && (
              <span className="inline-flex items-center gap-1.5 text-bad-text">
                <span aria-hidden className="size-1.5 rounded-full bg-bad" />
                {t('services.components.counts.abnormal')}
                <Count value={abnormal} className="font-semibold" />
              </span>
            )}
            {otherRoleCounts.map((entry, idx) => (
              <span key={entry.role} className="inline-flex items-center gap-1.5 text-dim">
                {(abnormal > 0 || idx > 0) && <span aria-hidden className="mr-1.5 text-line-strong">·</span>}
                {t(`services.components.counts.${entry.role}`)}
                <Count value={entry.value} className="font-medium text-muted" />
              </span>
            ))}
          </span>
        )}
        <span className="ml-auto"><InstrumentationButton /></span>
      </div>
      <Expand open={shown} id={panel}>{body}</Expand>
    </section>
  );
}
