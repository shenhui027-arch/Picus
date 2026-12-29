import { useTranslation } from 'react-i18next';
import { useLocation, useNavigate, useSearchParams } from 'react-router';
import { Tabs, TabsList, TabsTrigger } from '../../ui';
import { withParams } from './common';

export type KnowledgeTab = 'overview' | 'documents' | 'search' | 'repos';

export function KnowledgeTabs({ activeTab }: { activeTab: KnowledgeTab }) {
  const { t } = useTranslation('knowledge');
  const navigate = useNavigate();
  const [params] = useSearchParams();
  const focusTab = useLocation().state?.focusKnowledgeTab;

  function switchTab(nextTab: string) {
    let next: URLSearchParams;
    if (nextTab === 'overview') {
      next = new URLSearchParams();
    } else if (nextTab === 'repos') {
      next = new URLSearchParams({ tab: 'repos' });
    } else if (nextTab === 'search') {
      next = withParams(params, { tab: 'search', page: '', view: '' });
    } else {
      next = withParams(params, {
        tab: 'documents',
        q: '',
        doc: '',
        semantic: '',
        rerank: '',
        neighbors: '',
      });
    }
    const qs = next.toString();
    // Each section mounts its own header. Keep the arrow-key sequence on the newly mounted tab.
    const focusKnowledgeTab = document.activeElement?.matches('[role="tab"]:focus-visible');
    void navigate({ pathname: '/knowledge', search: qs ? `?${qs}` : '' }, { state: { focusKnowledgeTab } });
  }

  return (
    <Tabs value={activeTab} onValueChange={switchTab}>
      <TabsList aria-label={t('hubTitle')}>
        {(['overview', 'documents', 'search', 'repos'] as const).map(tab => (
          <TabsTrigger key={tab} value={tab} autoFocus={focusTab && tab === activeTab}>{t(`tabs.${tab}`)}</TabsTrigger>
        ))}
      </TabsList>
    </Tabs>
  );
}
