import { Layers, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate, useSearchParams } from 'react-router';
import { formatDateTime } from '../../lib/format';
import {
  Ago,
  Button,
  EmptyState,
  PageHeader,
  PinnedPage,
  Table,
  Tabs,
  TabsList,
  TabsTrigger,
  TBody,
  Td,
  Th,
  THead,
  ToggleChips,
  Tr,
} from '../../ui';
import { useTimezone } from '../incidents/time';
import { SkeletonRows } from '../mcp/parts';
import { useChangeSkills, type RevisionStatus } from './api';
import { ChangeRunListTab } from './ChangeRunListTab';
import { ExecutableBadge, FindingCountBadges, RevisionStatusBadge } from './parts';

type TopView = 'skills' | 'runs';
type StatusFilter = 'all' | RevisionStatus;
const statusFilters: StatusFilter[] = ['all', 'draft', 'published', 'archived'];

export function ChangeSkillListPage({ defaultView = 'skills' }: { defaultView?: TopView }) {
  const { t } = useTranslation('changeSkills');
  const { t: tRuns } = useTranslation('changeRuns');
  const { t: tc } = useTranslation('common');
  const navigate = useNavigate();
  const timezone = useTimezone();
  const [params, setParams] = useSearchParams();

  const view: TopView = defaultView === 'runs' || params.get('view') === 'runs' ? 'runs' : 'skills';
  const status = statusFilters.find(item => item === params.get('status')) ?? 'all';
  const rawChangeId = Number(params.get('change_id'));
  const changeId = Number.isInteger(rawChangeId) && rawChangeId > 0 ? rawChangeId : 0;

  const list = useChangeSkills(
    {
      status: status === 'all' ? '' : status,
      changeId,
    },
    view === 'skills',
  );

  function updateParams(changes: { status?: StatusFilter; change_id?: string | null }) {
    const next = new URLSearchParams(params);
    if (changes.status !== undefined) {
      if (changes.status === 'all') next.delete('status');
      else next.set('status', changes.status);
    }
    if (changes.change_id !== undefined) {
      if (changes.change_id === null) next.delete('change_id');
      else next.set('change_id', changes.change_id);
    }
    setParams(next);
  }

  function switchView(nextView: string) {
    if (nextView === 'runs') {
      void navigate('/change-skills/runs');
    } else {
      void navigate('/change-skills');
    }
  }

  const items = list.data?.items ?? [];

  return (
    <Tabs
      value={view}
      onValueChange={switchView}
      className="flex min-h-0 flex-col md:h-full"
    >
      <PinnedPage
        scroll="card"
        fill={view === 'skills' ? items.length > 0 : true}
        scrollKey={`${view}:${status}:${changeId}`}
        header={(
          <>
            <PageHeader
              title={t('title')}
              actions={
                <Link
                  to="/changes"
                  className="motion-fast inline-flex h-[34px] items-center rounded-lg border border-line-strong bg-panel px-3 text-[13px] font-medium text-fg transition-colors hover:bg-panel-2"
                >
                  {t('change.title')}
                </Link>
              }
            />
            <div className="flex flex-wrap items-center justify-between gap-2">
              <TabsList aria-label={t('title')}>
                <TabsTrigger value="skills">{tRuns('tabs.skills')}</TabsTrigger>
                <TabsTrigger value="runs">{tRuns('tabs.runs')}</TabsTrigger>
              </TabsList>
              {view === 'skills' && changeId > 0 && (
                <div className="inline-flex items-center gap-2 rounded-lg border border-line bg-panel px-2.5 py-1 text-xs">
                  <span className="text-muted">{t('list.filteredByChange', { id: changeId })}</span>
                  <button
                    type="button"
                    onClick={() => updateParams({ change_id: null })}
                    className="inline-flex items-center gap-1 font-medium text-accent-fg hover:text-accent-text"
                  >
                    <X size={12} aria-hidden />
                    {t('list.clearFilter')}
                  </button>
                </div>
              )}
            </div>
            {view === 'skills' && (
              <ToggleChips<StatusFilter>
                single
                aria-label={t('list.columns.status')}
                value={[status]}
                options={statusFilters.map(item => ({
                  value: item,
                  label: item === 'all' ? t('list.all') : t(`status.${item}`),
                }))}
                onChange={([picked]) => updateParams({ status: picked ?? 'all' })}
              />
            )}
          </>
        )}
      >
        {view === 'runs' ? (
          <ChangeRunListTab />
        ) : (
          <>
            {list.isPending && <SkeletonRows rows={5} />}
            {list.isError && !list.data && (
              <EmptyState
                tone="bad"
                title={t('list.loadFailed')}
                action={
                  <Button size="sm" onClick={() => void list.refetch()}>
                    {tc('retry')}
                  </Button>
                }
              >
                {list.error.message}
              </EmptyState>
            )}
            {list.data && items.length === 0 && (
              <EmptyState icon={<Layers size={18} strokeWidth={1.8} />} title={t('list.empty')} />
            )}
            {items.length > 0 && (
              <div className={`motion-fast transition-opacity ${list.isPlaceholderData ? 'opacity-60' : ''}`}>
                <Table className="min-w-[860px]">
                  <THead>
                    <Tr>
                      <Th>{t('list.columns.name')}</Th>
                      <Th>{t('list.columns.component')}</Th>
                      <Th>{t('list.columns.source')}</Th>
                      <Th>{t('list.columns.author')}</Th>
                      <Th>{t('list.columns.reviewer')}</Th>
                      <Th>{t('list.columns.updated')}</Th>
                      <Th>{t('list.columns.status')}</Th>
                    </Tr>
                  </THead>
                  <TBody>
                    {items.map(item => (
                      <Tr
                        key={item.id}
                        onClick={() => void navigate(`/change-skills/${item.id}`)}
                        className="motion-fast h-[60px] transition-colors"
                      >
                        <Td className="max-w-[320px]">
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span className="truncate font-medium text-fg">{item.title || item.skill_name}</span>
                            <span className="text-xs text-dim">{t('detail.revision', { revision: item.revision })}</span>
                            <ExecutableBadge executable={item.executable} />
                            <FindingCountBadges errors={item.error_count} warnings={item.warning_count} />
                          </div>
                          <p className="m-0 mt-0.5 truncate font-mono text-xs text-dim">{item.skill_name}</p>
                        </Td>
                        <Td className="whitespace-nowrap font-mono text-xs text-fg">{item.component || '—'}</Td>
                        <Td className="whitespace-nowrap">
                          {item.source_change_id ? (
                            <Link
                              to={`/changes/${item.source_change_id}`}
                              onClick={event => event.stopPropagation()}
                              className="text-accent-fg hover:underline"
                            >
                              {t('detail.sourceChange', { id: item.source_change_id })}
                            </Link>
                          ) : (
                            <span className="text-xs text-dim">{t('detail.sourcePurged')}</span>
                          )}
                        </Td>
                        <Td className="whitespace-nowrap text-fg">{item.author || '—'}</Td>
                        <Td className="whitespace-nowrap text-muted">{item.reviewer || '—'}</Td>
                        <Td className="whitespace-nowrap">
                          <Ago at={item.updated_at} timezone={timezone} />
                          {item.status === 'draft' && item.expires_at && (
                            <span className="block text-[11px] tabular-nums text-dim">
                              {t('list.expires', {
                                date: formatDateTime(item.expires_at, timezone, { month: 'short', day: 'numeric' }),
                              })}
                            </span>
                          )}
                        </Td>
                        <Td className="whitespace-nowrap">
                          <RevisionStatusBadge status={item.status} />
                        </Td>
                      </Tr>
                    ))}
                  </TBody>
                </Table>
              </div>
            )}
          </>
        )}
      </PinnedPage>
    </Tabs>
  );
}
