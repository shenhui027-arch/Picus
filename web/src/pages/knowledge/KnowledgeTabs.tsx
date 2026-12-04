import { useTranslation } from 'react-i18next';
import { useNavigate, useSearchParams } from 'react-router';
import { Tabs, TabsList, TabsTrigger } from '../../ui';
import { withParams } from './common';

export type KnowledgeTab = 'overview' | 'documents' | 'search' | 'repos';

export function KnowledgeTabs({ activeTab }: { activeTab: KnowledgeTab }) {
  const { t } = useTranslation('knowledge');
  const navigate = useNavigate();
  const [params] = useSearchParams();

  function switchTab(nextTab: string) {
    let next: URLSearchParams;
    if (nextTab === 'overview') {
      next = new URLSearchParams();
    } else if (nextTab === 'repos') {
      next = new URLSearchParams({ tab: 'repos' });
    } else if (nextTab === 'search') {
      next = withParams(params, { tab: 'search' });
    } else {
      next = withParams(params, {
        tab: 'documents',
        q: '',
        doc: '',
        semantic: '',
        neighbors: '',
      });
    }
    const qs = next.toString();
    void navigate({ pathname: '/knowledge', search: qs ? `?${qs}` : '' });
  }

  return (
    <Tabs value={activeTab} onValueChange={switchTab}>
      <TabsList aria-label={t('hubTitle')}>
        <TabsTrigger value="overview">{t('tabs.overview')}</TabsTrigger>
        <TabsTrigger value="documents">{t('tabs.documents')}</TabsTrigger>
        <TabsTrigger value="search">{t('tabs.search')}</TabsTrigger>
        <TabsTrigger value="repos">{t('tabs.repos')}</TabsTrigger>
      </TabsList>
    </Tabs>
  );
}
