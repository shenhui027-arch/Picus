import { X } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { useSearchParams } from 'react-router';
import { useIsAdmin } from '../../lib/session';
import {
  Button, PageHeader, PinnedPage, Segmented, Select, SelectContent, SelectItem,
  SelectTrigger, SelectValue, Switch, Tabs, TabsContent, TabsList, TabsTrigger,
} from '../../ui';
import { AiEfficacyTab } from './AiEfficacyTab';
import {
  defaultBrowserTimezone, usageDaysOptions, useUsageDashboard,
  type AiAnalyticsDays, type UsageDays, type UsageKind, type UsageMetric,
  type UsageQueryParams, type UsageSort, type UsageTab,
} from './api';
import { TokenUsageTab } from './TokenUsageTab';

const VALID_DAYS = new Set<number>([7, 14, 30, 90]);
const VALID_KINDS = new Set<string>(['chat', 'investigation', 'workflow', 'compaction']);
const VALID_SORTS = new Set<string>(['tokens', 'cost', 'duration', 'steps', 'cache_hit']);

/** `/usage`: flagship dual-tab Token & Billing + AI Investigation Efficacy analytics hub. */
export function UsagePage() {
  const { t } = useTranslation('usage');
  const isAdmin = useIsAdmin();
  const [searchParams, setSearchParams] = useSearchParams();
  const tz = useMemo(() => defaultBrowserTimezone(), []);

  const tab: UsageTab = searchParams.get('tab') === 'ai' ? 'ai' : 'token';
  const rawDays = Number(searchParams.get('days'));
  const days: UsageDays = VALID_DAYS.has(rawDays) ? (rawDays as UsageDays) : 14;
  const metric: UsageMetric = searchParams.get('metric') === 'cost' ? 'cost' : 'tokens';
  const rawKind = searchParams.get('kind') ?? '';
  const kind: UsageKind = VALID_KINDS.has(rawKind) ? (rawKind as UsageKind) : '';
  const model = searchParams.get('model') ?? '';
  const user = isAdmin ? (searchParams.get('user') ?? '') : '';
  const includeSystem = isAdmin ? searchParams.get('sys') !== '0' : false;
  const selectedDate = searchParams.get('date') ?? '';
  const rawSort = searchParams.get('sort') ?? 'tokens';
  const sort: UsageSort = VALID_SORTS.has(rawSort) ? (rawSort as UsageSort) : 'tokens';

  const queryParams: UsageQueryParams = { days, tz, kind, model, user, includeSystem };

  // Reuse cached dashboard options query when on Token tab to populate model/user selectors honestly.
  const optionsQuery = useUsageDashboard({ ...queryParams, kind: '', model: '', user: '' }, tab === 'token');
  const modelOptions = useMemo(
    () => (optionsQuery.data?.by_model ?? []).map(m => m.model),
    [optionsQuery.data],
  );
  const userOptions = useMemo(
    () => (optionsQuery.data?.by_user ?? []).map(u => ({
      value: u.key,
      label: u.actor_type === 'human' ? u.username : t(`actors.${u.actor_type}`, { defaultValue: u.username }),
    })),
    [optionsQuery.data, t],
  );

  const updateParams = (patch: Record<string, string | null>) => {
    const next = new URLSearchParams(searchParams);
    for (const [k, v] of Object.entries(patch)) {
      if (v === null || v === '') next.delete(k);
      else next.set(k, v);
    }
    setSearchParams(next, { replace: true });
  };

  const activeChips: { key: string; label: string; clear: () => void }[] = [];
  if (kind) activeChips.push({ key: 'kind', label: `${t('filters.kind')}: ${t(`kinds.${kind}`, { defaultValue: kind })}`, clear: () => updateParams({ kind: null }) });
  if (model) activeChips.push({ key: 'model', label: `${t('filters.model')}: ${model}`, clear: () => updateParams({ model: null }) });
  if (user) activeChips.push({ key: 'user', label: `${t('filters.user')}: ${userOptions.find(o => o.value === user)?.label ?? user}`, clear: () => updateParams({ user: null }) });
  if (selectedDate) activeChips.push({ key: 'date', label: `${t('filters.date')}: ${selectedDate}`, clear: () => updateParams({ date: null }) });
  if (isAdmin && !includeSystem) activeChips.push({ key: 'sys', label: t('filters.systemExcluded'), clear: () => updateParams({ sys: null }) });

  const aiDays: AiAnalyticsDays = days === 90 ? 30 : days;

  return (
    <Tabs
      value={tab}
      onValueChange={next => updateParams({ tab: next === 'ai' ? 'ai' : null })}
      className="h-full"
    >
      <PinnedPage
        scrollKey={`${tab}-${days}`}
        header={(
          <div className="flex flex-col gap-3">
            <PageHeader
              title={t('title')}
              actions={(
                <Segmented
                  size="sm"
                  label={t('filters.daysLabel')}
                  value={String(days)}
                  onChange={v => updateParams({ days: v === '14' ? null : v, date: null })}
                  options={usageDaysOptions.map(d => ({ value: String(d), label: t('filters.days', { count: d }) }))}
                />
              )}
            />
            <TabsList aria-label={t('tabsLabel')}>
              <TabsTrigger value="token">{t('tabs.token')}</TabsTrigger>
              <TabsTrigger value="ai">{t('tabs.ai')}</TabsTrigger>
            </TabsList>

            {tab === 'token' && (
              <div className="flex flex-col gap-2">
                <div className="flex flex-wrap items-center gap-2">
                  <Segmented
                    size="sm"
                    label={t('filters.metricLabel')}
                    value={metric}
                    onChange={v => updateParams({ metric: v === 'cost' ? 'cost' : null })}
                    options={[
                      { value: 'tokens', label: t('filters.metricTokens') },
                      { value: 'cost', label: t('filters.metricCost') },
                    ]}
                  />

                  <Select value={kind || '__all__'} onValueChange={v => updateParams({ kind: v === '__all__' ? null : v })}>
                    <SelectTrigger aria-label={t('filters.kind')} className="!h-8 !w-auto min-w-[116px]">
                      <SelectValue>{kind ? t(`kinds.${kind}`, { defaultValue: kind }) : t('filters.allKinds')}</SelectValue>
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="__all__">{t('filters.allKinds')}</SelectItem>
                      {(['chat', 'investigation', 'workflow', 'compaction'] as const).map(k => (
                        <SelectItem key={k} value={k}>{t(`kinds.${k}`)}</SelectItem>
                      ))}
                    </SelectContent>
                  </Select>

                  <Select value={model || '__all__'} onValueChange={v => updateParams({ model: v === '__all__' ? null : v })}>
                    <SelectTrigger aria-label={t('filters.model')} className="!h-8 !w-auto max-w-[220px] min-w-[128px]">
                      <SelectValue>{model || t('filters.allModels')}</SelectValue>
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="__all__">{t('filters.allModels')}</SelectItem>
                      {modelOptions.map(m => (
                        <SelectItem key={m} value={m}>{m}</SelectItem>
                      ))}
                    </SelectContent>
                  </Select>

                  {isAdmin && (
                    <>
                      <Select value={user || '__all__'} onValueChange={v => updateParams({ user: v === '__all__' ? null : v })}>
                        <SelectTrigger aria-label={t('filters.user')} className="!h-8 !w-auto max-w-[200px] min-w-[120px]">
                          <SelectValue>
                            {user ? (userOptions.find(o => o.value === user)?.label ?? user) : t('filters.allUsers')}
                          </SelectValue>
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value="__all__">{t('filters.allUsers')}</SelectItem>
                          {userOptions.map(u => (
                            <SelectItem key={u.value} value={u.value}>{u.label}</SelectItem>
                          ))}
                        </SelectContent>
                      </Select>

                      <label className="ml-1 inline-flex cursor-pointer items-center gap-1.5 text-xs text-muted">
                        <Switch
                          checked={includeSystem}
                          onCheckedChange={checked => updateParams({ sys: checked ? null : '0' })}
                        />
                        <span>{t('filters.includeSystem')}</span>
                      </label>
                    </>
                  )}
                </div>

                {activeChips.length > 0 && (
                  <div className="flex flex-wrap items-center gap-1.5">
                    {activeChips.map(chip => (
                      <button
                        key={chip.key}
                        type="button"
                        onClick={chip.clear}
                        className="motion-fast inline-flex h-6 items-center gap-1 rounded-full border border-line-strong bg-panel-2 px-2.5 text-xs text-fg transition-colors hover:border-dim"
                      >
                        <span className="max-w-[220px] truncate">{chip.label}</span>
                        <X size={12} aria-hidden className="text-dim" />
                      </button>
                    ))}
                    <Button
                      size="sm"
                      variant="ghost"
                      className="!h-6 !px-2 text-xs"
                      onClick={() => updateParams({ kind: null, model: null, user: null, date: null, sys: null })}
                    >
                      {t('filters.clearAll')}
                    </Button>
                  </div>
                )}
              </div>
            )}
          </div>
        )}
      >
        <TabsContent value="token" className="pt-0">
          <TokenUsageTab
            params={queryParams}
            metric={metric}
            isAdmin={isAdmin}
            selectedDate={selectedDate}
            sort={sort}
            onSelectDate={d => updateParams({ date: d || null })}
            onSelectModel={m => updateParams({ model: m || null })}
            onSelectUser={u => updateParams({ user: u || null })}
            onSelectKind={k => updateParams({ kind: k || null })}
            onChangeSort={s => updateParams({ sort: s === 'tokens' ? null : s })}
          />
        </TabsContent>

        <TabsContent value="ai" className="pt-0">
          <AiEfficacyTab days={aiDays} tz={tz} clampedFrom90={days === 90} />
        </TabsContent>
      </PinnedPage>
    </Tabs>
  );
}
