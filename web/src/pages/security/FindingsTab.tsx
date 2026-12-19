import { BarChart3, ChevronDown, ChevronUp, Siren, SlidersHorizontal } from 'lucide-react';
import { useEffect, useMemo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatClock, formatNumber, formatPercent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import {
  Ago, Button, Donut, EmptyState, HorizontalBarChart, LegendItem, Pagination, PinnedPage, Popover, PopoverContent, PopoverTrigger, SearchBox, Segmented, Select, SelectContent, SelectGroup, SelectItem, SelectLabel,
  SelectTrigger, SelectValue, SkeletonRows, StackBar, Table, TabsContent, TBody, Td, Th, THead, ToggleChips, Tooltip, Tr, TrendComboChart,
  type ChartSegment, type TrendSeries,
} from '../../ui';
import { cx } from '../../ui/cx';
import {
  categories, useFindings, useHostSecStats, useRules, validLevels,
  type Category, type Finding, type FindingStatus, type Level, type LevelCounts, type OverviewDevice,
} from './api';
import { CategoryLabel, LevelBadge, levelTone, useRuleText } from './parts';

const pageSize = 50;
const searchDebounceMs = 300;
export const validStatuses: (FindingStatus | 'all')[] = ['open', 'accepted', 'ignored', 'fixed', 'all'];

function FindingRow({
  finding,
  selected,
  showIncidentColumn,
  onOpen,
}: {
  finding: Finding;
  selected: boolean;
  showIncidentColumn: boolean;
  onOpen: () => void;
}) {
  const { t } = useTranslation('security');
  const ruleText = useRuleText();
  const timezone = useTimezone();
  const stop = (event: { stopPropagation: () => void }) => event.stopPropagation();
  const { title } = ruleText(finding.rule_id, finding.category);
  const firstDiffers = finding.first_seen_at !== finding.last_seen_at;

  return (
    <Tr
      selected={selected}
      aria-selected={selected}
      onClick={onOpen}
      className={cx('motion-fast transition-colors', finding.status !== 'open' && 'opacity-60')}
    >
      <Td className="w-[1%] whitespace-nowrap">
        <LevelBadge level={finding.level} />
      </Td>
      <Td className="w-full min-w-[220px] max-w-0">
        <span className="block truncate font-medium text-fg">{title}</span>
        <span className="block truncate text-xs text-muted">{finding.summary}</span>
      </Td>
      <Td className="w-[1%] whitespace-nowrap">
        <CategoryLabel category={finding.category} />
      </Td>
      <Td className="w-[1%] whitespace-nowrap">
        <Link
          to={`/devices/hosts/${finding.device_id}`}
          onClick={stop}
          className="motion-fast inline-block max-w-[180px] truncate rounded font-mono text-[13px] text-accent-fg transition-colors hover:text-accent-text hover:underline"
        >
          {finding.device_name}
        </Link>
      </Td>
      <Td className="w-[1%] whitespace-nowrap text-right tabular-nums">
        {firstDiffers ? (
          <Tooltip content={`${t('columns.firstSeen')}: ${formatClock(finding.first_seen_at, timezone, true)}`}>
            <span tabIndex={0} data-row-tooltip="" className="inline-flex cursor-help rounded-sm underline decoration-line-strong decoration-dotted underline-offset-2">
              <Ago at={finding.last_seen_at} timezone={timezone} />
            </span>
          </Tooltip>
        ) : (
          <Ago at={finding.last_seen_at} timezone={timezone} />
        )}
      </Td>
      {showIncidentColumn && (
        <Td className="w-[1%] whitespace-nowrap text-right">
          {finding.incident_id !== null ? (
            <Tooltip content={t('columns.incidentLink', { id: finding.incident_id })}>
              <Link
                to={`/incidents/${finding.incident_id}`}
                aria-label={t('columns.incidentLink', { id: finding.incident_id })}
                onClick={stop}
                className="motion-fast inline-grid size-7 place-items-center rounded-md text-accent-fg transition-[background-color,color,transform] hover:bg-panel-2 hover:text-accent-text active:scale-95"
              >
                <Siren size={15} aria-hidden />
              </Link>
            </Tooltip>
          ) : null}
        </Td>
      )}
    </Tr>
  );
}

const shortDay = (ymd: string) => (ymd.length >= 10 ? ymd.slice(5) : ymd);

interface FindingsTabProps {
  head: ReactNode;
  devices: OverviewDevice[];
  openCounts?: LevelCounts;
  status: FindingStatus | 'all';
  category?: Category;
  level?: Level;
  deviceId: number | null;
  rule?: string;
  q: string;
  page: number;
  findingId: number | null;
  onUpdateParams: (changes: Record<string, string | null>, replace?: boolean) => void;
}

export function FindingsTab({
  head,
  devices,
  openCounts,
  status,
  category,
  level,
  deviceId,
  rule,
  q,
  page,
  findingId,
  onUpdateParams,
}: FindingsTabProps) {
  const { t } = useTranslation('security');
  const ruleText = useRuleText();
  const rules = useRules();

  const [draft, setDraft] = useState(q);
  const [insightsOpen, setInsightsOpen] = useState(false);
  const [days, setDays] = useState<14 | 30>(14);
  const stats = useHostSecStats(days);
  useEffect(() => setDraft(q), [q]);
  useEffect(() => {
    if (draft.trim() === q) return;
    const timer = window.setTimeout(() => {
      onUpdateParams({ q: draft.trim() || null, page: null }, true);
    }, searchDebounceMs);
    return () => window.clearTimeout(timer);
  }, [draft, q, onUpdateParams]);

  const findings = useFindings({
    deviceId: deviceId ?? undefined,
    status,
    category,
    level,
    rule,
    q: q || undefined,
    limit: pageSize,
    offset: (page - 1) * pageSize,
  });

  const total = findings.data?.total ?? 0;
  const counts = findings.data?.counts;
  const settled = Boolean(findings.data) && !findings.isPlaceholderData;
  const lastPage = Math.max(1, Math.ceil(total / pageSize));

  useEffect(() => {
    if (settled && page > lastPage) {
      onUpdateParams({ page: lastPage === 1 ? null : String(lastPage) }, true);
    }
  }, [settled, page, lastPage, onUpdateParams]);

  const ruleItems = useMemo(() => rules.data?.items ?? [], [rules.data]);
  const groupedRules = useMemo(
    () =>
      categories
        .map(cat => ({ category: cat, items: ruleItems.filter(item => item.category === cat) }))
        .filter(group => group.items.length > 0),
    [ruleItems],
  );
  const ruleKnown = !rule || ruleItems.some(item => item.id === rule);

  const clearFilters = () => {
    setDraft('');
    onUpdateParams({
      status: null,
      category: null,
      level: null,
      device: null,
      rule: null,
      q: null,
      page: null,
    });
  };

  const items = findings.data?.items ?? [];
  const hasIncidentLinks = items.some(item => item.incident_id !== null);
  const secondaryFilterCount = Number(Boolean(category)) + Number(Boolean(level)) + Number(deviceId !== null) + Number(Boolean(rule));
  const isCleanOpen = status === 'open' && deviceId === null && !category && !level && !rule && !q;
  const hasAnyFilter = !isCleanOpen;

  const effectiveCounts = useMemo<LevelCounts>(() => {
    if (openCounts) return openCounts;
    const totalLevels: LevelCounts = { critical: 0, high: 0, medium: 0, low: 0 };
    for (const d of devices) {
      totalLevels.critical += d.open.critical;
      totalLevels.high += d.open.high;
      totalLevels.medium += d.open.medium;
      totalLevels.low += d.open.low;
    }
    return totalLevels;
  }, [openCounts, devices]);

  const severitySegments = useMemo<ChartSegment[]>(
    () =>
      validLevels.map(lvl => ({
        value: effectiveCounts[lvl],
        tone: levelTone[lvl],
        label: t(`level.${lvl}`),
      })),
    [effectiveCounts, t],
  );

  const coverageSegments = useMemo<ChartSegment[]>(() => {
    let ok = 0;
    let warn = 0;
    let failed = 0;
    let rest = 0;
    for (const d of devices) {
      if (d.status === 'ok') ok += 1;
      else if (d.status === 'edge_outdated') warn += 1;
      else if (d.status === 'failed') failed += 1;
      else rest += 1;
    }
    return [
      { value: ok, tone: 'ok', label: t('scan.ok') },
      { value: warn, tone: 'warn', label: t('scan.edge_outdated') },
      { value: failed, tone: 'bad', label: t('scan.failed') },
      { value: rest, tone: 'neutral', label: t('scan.pending') },
    ];
  }, [devices, t]);

  const scannedRatio = devices.length > 0 ? devices.filter(d => d.status === 'ok').length / devices.length : null;
  const severityTotal = effectiveCounts.critical + effectiveCounts.high + effectiveCounts.medium + effectiveCounts.low;

  const affectedHosts = useMemo(
    () =>
      devices
        .map(d => ({
          key: String(d.device_id),
          label: d.device_name,
          total: d.open.critical + d.open.high + d.open.medium + d.open.low,
          values: [d.open.critical, d.open.high, d.open.medium, d.open.low],
        }))
        .filter(item => item.total > 0)
        .sort((a, b) => b.total - a.total || a.label.localeCompare(b.label))
        .slice(0, 8),
    [devices],
  );

  const stackedSeveritySeries = useMemo(
    () => validLevels.map(lvl => ({ name: t(`level.${lvl}`), tone: levelTone[lvl] })),
    [t],
  );

  const trendDates = useMemo(() => (stats.data?.daily ?? []).map(p => shortDay(p.date)), [stats.data]);
  const trendSeries = useMemo<TrendSeries[]>(() => {
    const daily = stats.data?.daily ?? [];
    if (!daily.length) return [];
    return [
      { name: t('charts.newSeries'), type: 'bar', yAxisIndex: 0, tone: 'warn', data: daily.map(p => p.new_count), barMaxWidth: 16 },
      { name: t('charts.closedSeries'), type: 'bar', yAxisIndex: 0, tone: 'ok', data: daily.map(p => p.closed_count), barMaxWidth: 16 },
      { name: t('charts.openSeries'), type: 'line', yAxisIndex: 1, tone: 'bad', data: daily.map(p => p.open_snapshot), lineWidth: 2, showSymbol: days <= 14 },
    ];
  }, [days, stats.data, t]);

  const categoryItems = useMemo(
    () =>
      (stats.data?.by_category ?? []).map(entry => ({
        key: entry.category,
        label: t(`category.${entry.category}`),
        values: [entry.critical, entry.high, entry.medium, entry.low],
      })),
    [stats.data, t],
  );

  const hasStatsCharts = Boolean(stats.data);
  const showChartsPanel = devices.length > 0 || severityTotal > 0 || hasStatsCharts;

  const insightsBar = showChartsPanel ? (
    <section className="rounded-[10px] border border-line bg-panel px-3 py-2">
      <div className="flex flex-wrap items-center gap-x-5 gap-y-2">
        {devices.length > 0 && (
          <div className="flex items-center gap-2.5">
            <Donut
              subject={t('charts.scanCoverage')}
              segments={coverageSegments}
              size={40}
              thickness={5}
              center={<span className="text-[10px] tabular-nums">{scannedRatio !== null ? formatPercent(scannedRatio) : '—'}</span>}
            />
            <div className="flex flex-col gap-0.5">
              <span className="text-[11px] font-medium text-muted">{t('charts.scanCoverage')}</span>
              <div className="flex flex-wrap items-center gap-x-2.5 gap-y-0.5">
                {coverageSegments.filter(s => s.value > 0).map(s => <LegendItem key={s.label} segment={s} />)}
              </div>
            </div>
          </div>
        )}

        {severityTotal > 0 && (
          <div className="flex min-w-[180px] flex-1 flex-col gap-1">
            <div className="flex items-center justify-between gap-2 text-[11px]">
              <span className="font-medium text-muted">{t('charts.severityDist')}</span>
              <span className="tabular-nums text-dim">{formatNumber(severityTotal)}</span>
            </div>
            <StackBar subject={t('charts.severityDist')} segments={severitySegments} className="h-2" />
          </div>
        )}

        <div className="ml-auto flex items-center gap-2">
          {insightsOpen && hasStatsCharts && (
            <Segmented<'14' | '30'>
              label={t('charts.dailyTrend')}
              value={String(days) as '14' | '30'}
              onChange={v => setDays(v === '30' ? 30 : 14)}
              options={[
                { value: '14', label: t('charts.days14') },
                { value: '30', label: t('charts.days30') },
              ]}
            />
          )}
          <Button size="sm" variant="ghost" aria-expanded={insightsOpen} onClick={() => setInsightsOpen(v => !v)}>
            <BarChart3 size={14} aria-hidden />
            <span>{t('charts.insights')}</span>
            {insightsOpen ? <ChevronUp size={14} aria-hidden /> : <ChevronDown size={14} aria-hidden />}
          </Button>
        </div>
      </div>

      {insightsOpen && (
        <div className="mt-3 grid max-h-[340px] grid-cols-1 gap-4 overflow-y-auto border-t border-panel-2 pt-3 lg:grid-cols-3">
          <HorizontalBarChart
            sourceKey="security-affected-hosts"
            title={t('charts.affectedHosts')}
            ariaLabel={t('charts.affectedHosts')}
            items={affectedHosts}
            stackedSeries={stackedSeveritySeries}
            height={210}
            onItemClick={key =>
              onUpdateParams({
                device: deviceId === Number(key) ? null : key,
                page: null,
              })
            }
          />
          {hasStatsCharts && (
            <>
              <TrendComboChart
                sourceKey={`security-daily-${days}`}
                title={t('charts.dailyTrend')}
                ariaLabel={t('charts.dailyTrend')}
                dates={trendDates}
                series={trendSeries}
                yAxis={[{ minInterval: 1 }, { name: t('charts.openSeries'), minInterval: 1 }]}
                height={210}
              />
              <HorizontalBarChart
                sourceKey="security-category-severity"
                title={t('charts.categorySeverity')}
                ariaLabel={t('charts.categorySeverity')}
                items={categoryItems}
                stackedSeries={stackedSeveritySeries}
                height={210}
                onItemClick={key =>
                  onUpdateParams({
                    category: category === key ? null : key,
                    page: null,
                  })
                }
              />
            </>
          )}
        </div>
      )}
    </section>
  ) : null;

  const selectControls = (compact: boolean) => (
    <>
      <Select
        value={category ?? 'all'}
        onValueChange={value => onUpdateParams({ category: value === 'all' ? null : value, page: null })}
      >
        <SelectTrigger aria-label={t('filters.category')} className={compact ? '!h-8 w-auto min-w-[104px] max-w-[150px] bg-panel text-[13px]' : 'w-full bg-panel'}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="all">{t('filters.allCategories')}</SelectItem>
          {categories.map(cat => (
            <SelectItem key={cat} value={cat}>{t(`category.${cat}`)}</SelectItem>
          ))}
        </SelectContent>
      </Select>

      <Select
        value={level ?? 'all'}
        onValueChange={value => onUpdateParams({ level: value === 'all' ? null : value, page: null })}
      >
        <SelectTrigger aria-label={t('filters.level')} className={compact ? '!h-8 w-auto min-w-[104px] max-w-[160px] bg-panel text-[13px]' : 'w-full bg-panel'}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="all">{t('filters.allLevels')}</SelectItem>
          {validLevels.map(lvl => (
            <SelectItem key={lvl} value={lvl}>{t(`level.${lvl}`)}</SelectItem>
          ))}
        </SelectContent>
      </Select>

      <Select
        value={deviceId !== null ? String(deviceId) : 'all'}
        onValueChange={value => onUpdateParams({ device: value === 'all' ? null : value, page: null })}
      >
        <SelectTrigger aria-label={t('filters.device')} className={compact ? '!h-8 w-auto min-w-[116px] max-w-[200px] bg-panel text-[13px]' : 'w-full bg-panel'}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="all">{t('filters.allDevices')}</SelectItem>
          {devices.map(device => (
            <SelectItem key={device.device_id} value={String(device.device_id)}>{device.device_name}</SelectItem>
          ))}
          {deviceId !== null && !devices.some(device => device.device_id === deviceId) && (
            <SelectItem value={String(deviceId)}>#{deviceId}</SelectItem>
          )}
        </SelectContent>
      </Select>

      <Select
        value={rule ?? 'all'}
        onValueChange={value => onUpdateParams({ rule: value === 'all' ? null : value, page: null })}
      >
        <SelectTrigger aria-label={t('filters.rule')} className={compact ? '!h-8 w-auto min-w-[128px] max-w-[230px] bg-panel text-[13px]' : 'w-full bg-panel'}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="all">{t('filters.allRules')}</SelectItem>
          {groupedRules.map(group => (
            <SelectGroup key={group.category}>
              <SelectLabel>{t(`category.${group.category}`)}</SelectLabel>
              {group.items.map(item => (
                <SelectItem key={item.id} value={item.id}>
                  {ruleText(item.id, item.category).title}
                </SelectItem>
              ))}
            </SelectGroup>
          ))}
          {rule && !ruleKnown && (
            <SelectItem value={rule}>{ruleText(rule).title}</SelectItem>
          )}
        </SelectContent>
      </Select>
    </>
  );

  const filters = (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1.5">
      <ToggleChips
        single
        aria-label={t('filters.status')}
        value={[status]}
        options={validStatuses.map(value => {
          const count = counts
            ? value === 'all'
              ? counts.open + counts.accepted + counts.ignored + counts.fixed
              : counts[value]
            : undefined;
          return {
            value,
            label: (
              <span className="inline-flex items-center gap-1.5">
                <span>{t(`status.${value}`)}</span>
                {count !== undefined && (
                  <span className="text-xs tabular-nums opacity-75">{formatNumber(count)}</span>
                )}
              </span>
            ),
          };
        })}
        onChange={([next]) => onUpdateParams({ status: next, page: null })}
      />

      <SearchBox
        value={draft}
        onChange={setDraft}
        label={t('filters.search')}
        placeholder={t('filters.search')}
        className="min-w-[170px] flex-1 sm:max-w-[240px] [&_input]:bg-panel"
      />

      <div className="sm:hidden">
        <Popover>
          <PopoverTrigger asChild>
            <Button size="sm" variant={secondaryFilterCount > 0 ? 'primary' : 'secondary'}>
              <SlidersHorizontal size={13} aria-hidden />
              <span>{t('filters.moreFilters')}</span>
              {secondaryFilterCount > 0 && <span className="tabular-nums">{secondaryFilterCount}</span>}
            </Button>
          </PopoverTrigger>
          <PopoverContent align="end" className="flex w-72 flex-col gap-2 p-3">
            {selectControls(false)}
            {hasAnyFilter && (
              <Button size="sm" variant="ghost" onClick={clearFilters}>
                {t('filters.clear')}
              </Button>
            )}
          </PopoverContent>
        </Popover>
      </div>

      <div className="hidden sm:flex sm:flex-wrap sm:items-center sm:gap-1.5">
        {selectControls(true)}
        {hasAnyFilter && (
          <Button size="sm" variant="ghost" onClick={clearFilters}>
            {t('filters.clear')}
          </Button>
        )}
      </div>
    </div>
  );

  return (
    <PinnedPage
      scroll="card"
      fill={total > pageSize}
      header={<>{head}{insightsBar}{filters}</>}
      footer={total > pageSize && (
        <Pagination
          page={page}
          pageSize={pageSize}
          total={total}
          onPage={next => onUpdateParams({ page: String(next) })}
        />
      )}
      scrollKey={`findings:${page}`}
    >
      <TabsContent value="findings" className="pt-0">
        {findings.isPending && (
          <div role="status" aria-label={t('common:loading')}><SkeletonRows rows={5} /></div>
        )}
        {findings.isError && !findings.data && (
          <EmptyState
            tone="bad"
            title={t('empty.failed')}
            action={<Button size="sm" onClick={() => void findings.refetch()}>{t('common:retry')}</Button>}
          >
            {findings.error.message}
          </EmptyState>
        )}
        {findings.data && items.length === 0 && (
          <div className="page-enter">
            <EmptyState
              title={isCleanOpen ? t('empty.clean') : t('empty.none')}
              action={hasAnyFilter ? <Button size="sm" onClick={clearFilters}>{t('filters.clear')}</Button> : undefined}
            />
          </div>
        )}
        {items.length > 0 && (
          <div className={cx('motion-fast transition-opacity', findings.isPlaceholderData && 'opacity-60')}>
            <Table className="min-w-[680px]">
              <THead>
                <Tr className="whitespace-nowrap">
                  <Th>{t('columns.level')}</Th>
                  <Th>{t('columns.finding')}</Th>
                  <Th>{t('columns.category')}</Th>
                  <Th>{t('columns.device')}</Th>
                  <Th className="text-right">{t('columns.lastSeen')}</Th>
                  {hasIncidentLinks && <Th className="text-right">{t('columns.incident')}</Th>}
                </Tr>
              </THead>
              <TBody>
                {items.map(item => (
                  <FindingRow
                    key={item.id}
                    finding={item}
                    selected={item.id === findingId}
                    showIncidentColumn={hasIncidentLinks}
                    onOpen={() => onUpdateParams({ finding: String(item.id) }, true)}
                  />
                ))}
              </TBody>
            </Table>
          </div>
        )}
      </TabsContent>
    </PinnedPage>
  );
}
