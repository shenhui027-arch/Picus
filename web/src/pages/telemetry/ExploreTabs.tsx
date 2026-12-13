import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate, useSearchParams } from 'react-router';
import { useAssetReturn } from '../devices/AssetReturn';
import { useExploreOrigin } from './exploreNavigation';
import { PageHeader, Tabs, TabsList, TabsTrigger } from '../../ui';
import { fixedRange, useTelemetryConfig } from './common';
import { facetValue } from './logqlFacets';

export type ExploreTab = 'metrics' | 'logs' | 'traces';

export function exploreTabParams(params: URLSearchParams, activeTab: ExploreTab, nextTab: ExploreTab, serviceLabel = 'service_name'): URLSearchParams {
  const next = new URLSearchParams({ tab: nextTab });

  // Carry the shared time window across all three tabs.
  const range = params.get('range');
  const fixed = fixedRange(params.get('from'), params.get('to'));
  if (fixed) {
    next.set('from', String(fixed.start));
    next.set('to', String(fixed.end));
  } else if (range) {
    next.set('range', range);
  }

  // The applied LogQL supplies the current facets when one is present.
  const rawQ = params.get('q');
  const explicit = activeTab === 'logs' && rawQ !== null;
  const facet = (label: string) => facetValue(rawQ ?? '', label, label);
  const host = explicit ? facet('host_name') : params.get('host');
  const service = explicit ? facet(serviceLabel) : params.get('service');
  if (host) next.set('host', host);
  if (service) {
    next.set('service', service);
    const namespace = explicit ? facet('service_namespace') : params.get('namespace');
    const environment = explicit ? facet('deployment_environment_name') ?? facet('deployment_environment') : params.get('environment');
    if (namespace) next.set('namespace', namespace);
    if (environment) next.set('environment', environment);
    if (nextTab === 'traces' && (namespace || environment)) next.set('service_scope', '1');
  }

  if (nextTab === 'metrics') {
    const query = params.get('query');
    const upper = params.get('upper');
    const unit = params.get('unit');
    const title = params.get('title');
    if (query) next.set('query', query);
    if (upper) next.set('upper', upper);
    if (unit) next.set('unit', unit);
    if (title) next.set('title', title);
  } else if (nextTab === 'logs' && rawQ !== null) {
    next.set('q', rawQ);
  }
  return next;
}

/**
 * The header all three tabs share: the title with its quiet links, the tabs, then one query bar —
 * what to look for on the left, the time window and the button that runs it fixed at the right end,
 * wrapping the action group as a unit on narrow screens. Rows that only some states need (active
 * filters, a scope warning) go below it.
 */
export function ExploreHeader({
  tab,
  links,
  query,
  range,
  run,
  children,
}: {
  tab: ExploreTab;
  links?: ReactNode;
  query: ReactNode;
  range?: ReactNode;
  run: ReactNode;
  children?: ReactNode;
}) {
  const { t } = useTranslation('telemetry');
  const back = useAssetReturn();
  return (
    <div className="@container flex min-w-0 flex-col gap-2.5 border-b border-line px-4 pb-3 pt-4 md:px-7">
      {back}
      <PageHeader title={t('explore.title')} actions={links} className="[&>div:first-child]:basis-auto" />
      <ExploreTabs activeTab={tab} />
      <div className="flex flex-wrap items-start gap-2">
        <div className={tab === 'traces'
          ? 'grid min-w-0 flex-[1_1_33rem] grid-cols-2 gap-2 @[34rem]:flex @[34rem]:flex-wrap @[34rem]:items-center'
          : 'flex min-w-0 flex-[1_1_18rem] flex-wrap items-center gap-2'}>{query}</div>
        <div className="ml-auto flex min-w-0 max-w-full flex-wrap items-center gap-2 @max-sm:w-full @max-sm:[&>button:first-child]:flex-1">
          {range}
          {run}
        </div>
      </div>
      {children}
    </div>
  );
}

export function ExploreTabs({ activeTab }: { activeTab: ExploreTab }) {
  const { t } = useTranslation('telemetry');
  const navigate = useNavigate();
  const origin = useExploreOrigin();
  const [params] = useSearchParams();
  const serviceLabel = useTelemetryConfig().data?.loki_service_label;

  function switchTab(nextValue: string) {
    const nextTab = nextValue === 'logs' || nextValue === 'traces' ? nextValue : 'metrics';
    const next = exploreTabParams(params, activeTab, nextTab, serviceLabel);
    void navigate({ pathname: '/explore', search: `?${next.toString()}` }, { state: origin });
  }

  return (
    <Tabs value={activeTab} onValueChange={switchTab}>
      <TabsList aria-label={t('explore.title')}>
        <TabsTrigger value="metrics">{t('explore.tabs.metrics')}</TabsTrigger>
        <TabsTrigger value="logs">{t('explore.tabs.logs')}</TabsTrigger>
        <TabsTrigger value="traces">{t('explore.tabs.traces')}</TabsTrigger>
      </TabsList>
    </Tabs>
  );
}
