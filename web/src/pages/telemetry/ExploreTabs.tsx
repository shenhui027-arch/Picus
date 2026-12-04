import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate, useSearchParams } from 'react-router';
import { PageHeader, Tabs, TabsList, TabsTrigger } from '../../ui';
import { useTelemetryConfig } from './common';
import { facetValue } from './logqlFacets';

export type ExploreTab = 'metrics' | 'logs' | 'traces';

export function exploreTabParams(params: URLSearchParams, activeTab: ExploreTab, nextTab: ExploreTab, serviceLabel = 'service_name'): URLSearchParams {
  const next = new URLSearchParams({ tab: nextTab });

  // Carry the shared time window across all three tabs.
  const range = params.get('range');
  const from = params.get('from');
  const to = params.get('to');
  if (from && to) {
    next.set('from', from);
    next.set('to', to);
  } else if (range) {
    next.set('range', range);
  }

  // The applied LogQL supplies the current facets when one is present.
  const rawQ = params.get('q');
  const host = activeTab === 'logs' && rawQ !== null ? facetValue(rawQ, 'host_name') : params.get('host');
  const service = activeTab === 'logs' && rawQ !== null ? facetValue(rawQ, serviceLabel, serviceLabel) : params.get('service');
  if (host) next.set('host', host);
  if (service) next.set('service', service);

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
 * so neither moves between tabs nor wraps under the filters. Rows that only some states need (active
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
  return (
    <div className="flex flex-col gap-2.5 border-b border-panel-2 px-4 pb-3 pt-5 md:px-7">
      <PageHeader title={t('explore.title')} actions={links} />
      <ExploreTabs activeTab={tab} />
      <div className="flex flex-col gap-2 md:flex-row md:items-start">
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">{query}</div>
        <div className="flex shrink-0 flex-wrap items-center gap-2">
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
  const [params] = useSearchParams();
  const serviceLabel = useTelemetryConfig().data?.loki_service_label;

  function switchTab(nextValue: string) {
    const nextTab = nextValue === 'logs' || nextValue === 'traces' ? nextValue : 'metrics';
    const next = exploreTabParams(params, activeTab, nextTab, serviceLabel);
    void navigate({ pathname: '/explore', search: `?${next.toString()}` });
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
