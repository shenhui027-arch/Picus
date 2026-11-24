import { useTranslation } from 'react-i18next';
import { useNavigate, useSearchParams } from 'react-router';
import { Tabs, TabsList, TabsTrigger } from '../../ui';
import { hostLogQuery, serviceLogQuery } from './links';
import { facetValue } from './logqlFacets';

export type ExploreTab = 'metrics' | 'logs' | 'traces';

export function ExploreTabs({ activeTab }: { activeTab: ExploreTab }) {
  const { t } = useTranslation('telemetry');
  const navigate = useNavigate();
  const [params] = useSearchParams();

  function switchTab(nextValue: string) {
    const nextTab = nextValue === 'logs' || nextValue === 'traces' ? nextValue : 'metrics';
    const next = new URLSearchParams();
    next.set('tab', nextTab);

    // Carry shared time window across all three explore tabs.
    const range = params.get('range');
    const from = params.get('from');
    const to = params.get('to');
    if (from && to) {
      next.set('from', from);
      next.set('to', to);
    } else if (range) {
      next.set('range', range);
    }

    // Preserve host/service context, extracting explicit matchers from LogQL when leaving logs.
    const rawQ = params.get('q') ?? '';
    const host = params.get('host') || (activeTab === 'logs' ? facetValue(rawQ, 'host_name') : '');
    const service = params.get('service') || (activeTab === 'logs' ? facetValue(rawQ, 'service_name') : '');
    if (host) next.set('host', host);
    if (service) next.set('service', service);

    if (nextTab === 'metrics') {
      const query = params.get('query');
      if (query) next.set('query', query);
    } else if (nextTab === 'logs') {
      const existingQ = params.get('q');
      if (existingQ) next.set('q', existingQ);
      else if (service) next.set('q', serviceLogQuery(service));
      else if (host) next.set('q', hostLogQuery(host));
    }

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
