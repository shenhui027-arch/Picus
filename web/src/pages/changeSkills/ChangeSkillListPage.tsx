import { BarChart3, ChevronDown, ChevronUp, Layers, X } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate, useSearchParams } from 'react-router';
import { formatDateTime } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import {
  Ago,
  Button,
  buttonClass,
  EmptyState,
  PageHeader,
  PinnedPage,
  Segmented,
  SkeletonRows,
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
import { useChangeSkills, type RevisionStatus } from './api';
import { ChangeRunListTab, ChangeRunStatsPanel, runStatusFilters, type RunFilter } from './ChangeRunListTab';
import { ExecutableBadge, FindingCountBadges, RevisionStatusBadge } from './parts';
import { useChangeRuns } from './runsApi';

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

  const [runStatus, setRunStatus] = useState<RunFilter>('all');
  const [runStatsOpen, setRunStatsOpen] = useState(false);

  const list = useChangeSkills(
    {
      status: status === 'all' ? '' : status,
      changeId,
    },
    view === 'skills',
  );
  const runsList = useChangeRuns(
    { status: runStatus === 'all' ? '' : runStatus },
    view === 'runs',
  );
  const allRunsList = useChangeRuns({}, view === 'runs' && runStatus !== 'all');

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
  const runItems = runsList.data?.items ?? [];
  const runChartItems = (runStatus === 'all' ? runsList.data?.items : allRunsList.data?.items) ?? [];

  return (
    <Tabs
      value={view}
      onValueChange={switchView}
      className="flex min-h-0 flex-col md:h-full"
    >
      <PinnedPage
        scroll={view === 'runs' ? 'page' : 'card'}
        fill={view === 'skills' ? items.length > 0 : runItems.length > 0}
        scrollKey={`${view}:${status}:${runStatus}:${changeId}`}
        header={(
          <>
            <PageHeader
              title={t('title')}
              actions={
                <Link
                  to="/changes"
                  className={buttonClass()}
                >
                  {t('change.title')}
                </Link>
              }
            />
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line">
              <TabsList aria-label={t('title')} className="border-b-0">
                <TabsTrigger value="skills">{tRuns('tabs.skills')}</TabsTrigger>
                <TabsTrigger value="runs">{tRuns('tabs.runs')}</TabsTrigger>
              </TabsList>
              {view === 'skills' && changeId > 0 && (
                <div className="mb-1 inline-flex items-center gap-2 rounded-lg border border-line bg-panel px-2.5 py-1 text-xs">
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
            {view === 'skills' ? (
              <div className="pt-0.5">
                <Segmented<StatusFilter>
                  value={status}
                  onChange={picked => updateParams({ status: picked })}
                  label={t('list.columns.status')}
                  options={statusFilters.map(item => ({
                    value: item,
                    label: item === 'all' ? t('list.all') : t(`status.${item}`),
                  }))}
                />
              </div>
            ) : (
              <div className="flex flex-wrap items-center gap-2 pt-0.5">
                <ToggleChips<RunFilter>
                  single
                  aria-label={tRuns('list.columns.status')}
                  value={[runStatus]}
                  options={runStatusFilters.map(item => ({
                    value: item,
                    label: item === 'all' ? tRuns('list.all') : tRuns(`status.${item}`),
                  }))}
                  onChange={([picked]) => setRunStatus(picked ?? 'all')}
                />
                {runChartItems.length > 0 && (
                  <Button
                    size="sm"
                    variant="ghost"
                    className="ml-auto shrink-0"
                    aria-expanded={runStatsOpen}
                    onClick={() => setRunStatsOpen(v => !v)}
                  >
                    <BarChart3 size={14} aria-hidden />
                    <span>{tRuns('charts.dailyTrend')}</span>
                    {runStatsOpen ? <ChevronUp size={14} aria-hidden /> : <ChevronDown size={14} aria-hidden />}
                  </Button>
                )}
              </div>
            )}
          </>
        )}
      >
        {view === 'runs' ? (
          <div className="flex flex-col gap-3">
            {runStatsOpen && runChartItems.length > 0 && (
              <ChangeRunStatsPanel items={runChartItems} />
            )}
            <section className="ui-list overflow-x-auto">
              <ChangeRunListTab status={runStatus} showControls={false} />
            </section>
          </div>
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
