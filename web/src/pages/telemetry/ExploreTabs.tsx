import { useTranslation } from 'react-i18next';
import { useNavigate, useSearchParams } from 'react-router';
import { Tabs, TabsList, TabsTrigger } from '../../ui';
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
