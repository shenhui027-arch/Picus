import { BarChart3, ChevronDown, ChevronUp, Siren, SlidersHorizontal } from 'lucide-react';
import { memo, useCallback, useEffect, useMemo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatClock, formatNumber, formatPercent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import {
  Ago, Button, Donut, EmptyState, HorizontalBarChart, LegendItem, MatrixHeatmapChart, MetricGauge, Pagination, PinnedPage, Popover, PopoverContent, PopoverTrigger, SearchBox, Segmented, Select, SelectContent, SelectGroup, SelectItem, SelectLabel,
  SelectTrigger, SelectValue, SkeletonRows, StackBar, Table, TabsContent, TBody, Td, Th, THead, ToggleChips, Tooltip, Tr, TrendComboChart,
  type ChartSegment, type MatrixHeatmapCell, type TrendSeries,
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

const FindingRow = memo(function FindingRow({
  finding,
  selected,
  showIncidentColumn,
  onOpenFinding,
}: {
  finding: Finding;
  selected: boolean;
  showIncidentColumn: boolean;
  onOpenFinding: (id: number) => void;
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
      onClick={() => onOpenFinding(finding.id)}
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
});

function FindingsSearchInput({
  q,
  resetTick,
  onCommit,
  label,
}: {
  q: string;
  resetTick: number;
  onCommit: (trimmed: string) => void;
  label: string;
}) {
  const [draft, setDraft] = useState(q);
  useEffect(() => {
    setDraft(q);
  }, [q, resetTick]);
  useEffect(() => {
    if (draft.trim() === q) return;
    const timer = window.setTimeout(() => onCommit(draft.trim()), searchDebounceMs);
    return () => window.clearTimeout(timer);
  }, [draft, q, onCommit]);
  return (
    <SearchBox
      value={draft}
      onChange={setDraft}
      label={label}
      placeholder={label}
      className="min-w-[170px] flex-1 sm:max-w-[240px] [&_input]:bg-panel"
    />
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

  const [searchResetTick, setSearchResetTick] = useState(0);
  const [insightsOpen, setInsightsOpen] = useState(false);
  const [insightView, setInsightView] = useState<'matrix' | 'trends'>('matrix');
  const [days, setDays] = useState<14 | 30>(14);
  const stats = useHostSecStats(days);
  const commitSearch = useCallback((trimmed: string) => {
    onUpdateParams({ q: trimmed || null, page: null }, true);
  }, [onUpdateParams]);
  const handleOpenFinding = useCallback((id: number) => {
    onUpdateParams({ finding: String(id) }, true);
  }, [onUpdateParams]);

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
    setSearchResetTick(n => n + 1);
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
  const trendYAxis = useMemo<[{ minInterval: number }, { name: string; minInterval: number }]>(
    () => [{ minInterval: 1 }, { name: t('charts.openSeries'), minInterval: 1 }],
    [t],
  );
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

  const compliance = stats.data?.compliance;
  const matrixRaw = stats.data?.host_category_matrix;
  const hasMatrixData = Boolean(matrixRaw && (matrixRaw.length > 0 || devices.length > 0));
  const hasScoreOrMatrix = Boolean(compliance || hasMatrixData);
  const activeInsightView = insightView === 'matrix' && !hasScoreOrMatrix ? 'trends' : insightView;

  const matrixModel = useMemo(() => {
    if (!matrixRaw) return null;
    const cellLookup = new Map<string, { open_count: number; max_level: Level | '' }>();
    const openByDevice = new Map<number, number>();
    const nameByDevice = new Map<number, string>();
    for (const d of devices) {
      nameByDevice.set(d.device_id, d.device_name);
      openByDevice.set(d.device_id, d.open.critical + d.open.high + d.open.medium + d.open.low);
    }
    for (const row of matrixRaw) {
      cellLookup.set(`${row.device_id}:${row.category}`, { open_count: row.open_count, max_level: row.max_level });
      if (!nameByDevice.has(row.device_id)) nameByDevice.set(row.device_id, row.device_name);
    }
    const statusByDevice = new Map(devices.map(d => [d.device_id, d.status]));
    const deviceList = Array.from(nameByDevice.entries())
      .map(([id, name]) => ({ id, name, open: openByDevice.get(id) ?? 0 }))
      .sort((a, b) => (b.open !== a.open ? b.open - a.open : a.name.localeCompare(b.name)))
      .slice(0, 12);
    if (deviceList.length === 0) return null;

    const xLabels = categories.map(cat => t(`category.${cat}`));
    const yLabels = deviceList.map(d => d.name);
    const cells: MatrixHeatmapCell[] = [];
    deviceList.forEach((dev, y) => {
      const scanned = statusByDevice.get(dev.id) === 'ok';
      categories.forEach((cat, x) => {
        const hit = cellLookup.get(`${dev.id}:${cat}`);
        if (hit) {
          cells.push({
            x,
            y,
            value: hit.open_count,
            detail: hit.max_level
              ? `${t('charts.maxLevel')}: ${t(`level.${hit.max_level}`)}`
              : undefined,
          });
        } else {
          // Real zero only when the host completed scanning; unscanned hosts remain null gaps.
          cells.push({ x, y, value: scanned ? 0 : null });
        }
      });
    });
    return { deviceList, xLabels, yLabels, cells };
  }, [devices, matrixRaw, t]);

  const hasStatsCharts = Boolean(stats.data);
  const showChartsPanel = devices.length > 0 || severityTotal > 0 || hasStatsCharts;

  const insightsBar = showChartsPanel ? (
    <section aria-label={t('charts.insights')} className="shrink-0 rounded-[10px] border border-line bg-panel px-3 py-2">
      <div className="flex flex-wrap items-center gap-x-5 gap-y-2">
        {devices.length > 0 && (
          <div className="flex items-center gap-2.5">
            <Donut
              subject={t('charts.scanCoverage')}
              segments={coverageSegments}
              size={46}
              thickness={5}
              center={
                <span
                  className="text-[10px] font-medium tabular-nums"
                  title={scannedRatio !== null ? formatPercent(scannedRatio) : undefined}
                >
                  {scannedRatio !== null ? `${Math.round(scannedRatio * 100)}%` : '—'}
                </span>
              }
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
          <div className="flex min-w-[160px] flex-1 flex-col gap-1">
            <div className="flex items-center justify-between gap-2 text-[11px]">
              <span className="font-medium text-muted">{t('charts.severityDist')}</span>
              <span className="tabular-nums text-dim">{formatNumber(severityTotal)}</span>
            </div>
            <StackBar subject={t('charts.severityDist')} segments={severitySegments} className="h-2" />
          </div>
        )}

        {compliance && compliance.score !== null && (
          <span className="hidden items-center gap-1.5 text-xs tabular-nums text-muted md:inline-flex">
            <span>{t('charts.complianceTitle')}</span>
            <span className="font-semibold text-fg">{Math.round(compliance.score)}</span>
          </span>
        )}

        <div className="ml-auto flex flex-wrap items-center gap-2">
          {insightsOpen && hasStatsCharts && hasScoreOrMatrix && (
            <Segmented<'matrix' | 'trends'>
              size="xs"
              label={t('charts.insights')}
              value={activeInsightView}
              onChange={setInsightView}
              options={[
                { value: 'matrix', label: t('charts.viewMatrix') },
                { value: 'trends', label: t('charts.viewTrends') },
              ]}
            />
          )}
          {insightsOpen && hasStatsCharts && activeInsightView === 'trends' && (
            <Segmented<'14' | '30'>
              size="xs"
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
        <div className="mt-3 border-t border-panel-2 pt-3">
          {activeInsightView === 'matrix' && hasScoreOrMatrix ? (
            <div className="grid grid-cols-1 gap-4 lg:grid-cols-[minmax(0,260px)_minmax(0,1fr)] lg:items-center">
              <div className="flex flex-col items-center gap-2 px-2 py-1 text-center lg:border-r lg:border-panel-2 lg:pr-4">
                <MetricGauge
                  value={compliance?.score ?? null}
                  min={0}
                  max={100}
                  size={112}
                  strokeWidth={8}
                  label={t('charts.complianceTitle')}
                  bands={[
                    { from: 0, to: 60, tone: 'bad' },
                    { from: 60, to: 85, tone: 'warn' },
                    { from: 85, to: 100, tone: 'ok' },
                  ]}
                  formatValue={v => String(Math.round(v))}
                />
                {compliance ? (
                  <>
                    <div className="text-[11px] tabular-nums text-muted">
                      {t('overview.scanned', {
                        scanned: formatNumber(compliance.scanned_hosts),
                        total: formatNumber(compliance.total_hosts),
                      })}
                    </div>
                    <div className="flex flex-wrap justify-center gap-x-2 gap-y-0.5 text-[11px] tabular-nums text-dim">
                      <span>{t('level.critical')} {formatNumber(compliance.critical_open)}</span>
                      <span>{t('level.high')} {formatNumber(compliance.high_open)}</span>
                      <span>{t('level.medium')} {formatNumber(compliance.medium_open)}</span>
                      <span>{t('level.low')} {formatNumber(compliance.low_open)}</span>
                    </div>
                    <div className="text-[11px] tabular-nums text-dim">
                      {t('charts.complianceExempt', {
                        accepted: formatNumber(compliance.accepted_count),
                        ignored: formatNumber(compliance.ignored_count),
                      })}
                    </div>
                    <p className="text-[10px] leading-4 text-dim">
                      {compliance.score === null ? t('charts.complianceNoScan') : t('charts.complianceFormula')}
                    </p>
                  </>
                ) : (
                  <p className="text-[11px] text-dim">{t('charts.complianceLegacy')}</p>
                )}
              </div>
              {matrixModel && (
                <MatrixHeatmapChart
                  sourceKey="security-host-category"
                  title={t('charts.matrixTitle')}
                  hint={t('charts.matrixHint')}
                  ariaLabel={t('charts.matrixTitle')}
                  xLabels={matrixModel.xLabels}
                  yLabels={matrixModel.yLabels}
                  cells={matrixModel.cells}
                  mode="continuous"
                  min={0}
                  showValues
                  height={Math.max(168, Math.min(240, matrixModel.yLabels.length * 24 + 80))}
                  onCellClick={(x, y) => {
                    const dev = matrixModel.deviceList[y];
                    const cat = categories[x];
                    if (!dev || !cat) return;
                    const same = deviceId === dev.id && category === cat;
                    onUpdateParams({
                      device: same ? null : String(dev.id),
                      category: same ? null : cat,
                      page: null,
                    });
                  }}
                />
              )}
            </div>
          ) : (
            <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
              <HorizontalBarChart
                sourceKey="security-affected-hosts"
                title={t('charts.affectedHosts')}
                ariaLabel={t('charts.affectedHosts')}
                items={affectedHosts}
                stackedSeries={stackedSeveritySeries}
                height={190}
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
                    yAxis={trendYAxis}
                    height={190}
                  />
                  <HorizontalBarChart
                    sourceKey="security-category-severity"
                    title={t('charts.categorySeverity')}
                    ariaLabel={t('charts.categorySeverity')}
                    items={categoryItems}
                    stackedSeries={stackedSeveritySeries}
                    height={190}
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
        </div>
      )}
    </section>
  ) : stats.isPending && !stats.data ? (
    <div role="status" aria-label={t('charts.insights')} className="ui-skeleton h-[46px] shrink-0 rounded-[10px] border border-line" />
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

      <FindingsSearchInput
        q={q}
        resetTick={searchResetTick}
        onCommit={commitSearch}
        label={t('filters.search')}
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
      scroll="none"
      header={<>{head}{filters}</>}
      scrollKey={`findings:${page}`}
    >
      <TabsContent value="findings" className="flex min-h-0 flex-1 flex-col gap-3 pt-0 md:overflow-y-auto">
        {insightsBar}
        <section className="ui-list flex min-h-[240px] flex-col overflow-hidden md:min-h-0 md:flex-1">
          <div className="ui-list-scroll relative overflow-x-auto md:min-h-0 md:flex-1 md:overflow-auto">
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
                        onOpenFinding={handleOpenFinding}
                      />
                    ))}
                  </TBody>
                </Table>
              </div>
            )}
          </div>
          {total > pageSize && (
            <div className="shrink-0">
              <Pagination
                page={page}
                pageSize={pageSize}
                total={total}
                onPage={next => onUpdateParams({ page: String(next) })}
              />
            </div>
          )}
        </section>
      </TabsContent>
    </PinnedPage>
  );
}
