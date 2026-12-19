import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import '../../ui/chart/echartsBar';
import { EChart } from '../../ui/chart/EChart';
import type { EChartsCoreOption } from '../../ui/chart/echartsCore';
import { readChartTheme, seriesColor } from '../../ui/chart/theme';
import { usePaletteKey } from '../../ui/useColorMode';
import {
  isFullRepo,
  type FacetValue,
  type KnowledgeDailyPoint,
  type KnowledgeDocument,
  type KnowledgeSources,
  type KnowledgeStatsCounts,
  type Repo,
  type RepoSummary,
} from './api';

function localDayKey(date: Date): string {
  const y = date.getFullYear();
  const m = String(date.getMonth() + 1).padStart(2, '0');
  const d = String(date.getDate()).padStart(2, '0');
  return `${y}-${m}-${d}`;
}

function shortDateLabel(ymd: string): string {
  return ymd.length >= 10 ? ymd.slice(5) : ymd;
}

/**
 * Fallback derivation when talking to an older backend that omits `daily`.
 * Returns null if not every document is loaded, so partial trends are never fabricated.
 */
export function deriveDailyFromLoaded(
  docs: KnowledgeDocument[],
  totalDocs: number,
  repos: (Repo | RepoSummary)[],
  days: number,
  now = new Date(),
): { baseline: KnowledgeStatsCounts; daily: KnowledgeDailyPoint[]; bySource: KnowledgeSources } | null {
  if (totalDocs > docs.length) return null;
  const todayStart = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const windowStart = new Date(todayStart);
  windowStart.setDate(windowStart.getDate() - (days - 1));
  const windowStartMs = windowStart.getTime();

  const daily: KnowledgeDailyPoint[] = [];
  const byDate = new Map<string, KnowledgeDailyPoint>();
  for (let i = 0; i < days; i++) {
    const day = new Date(windowStart);
    day.setDate(windowStart.getDate() + i);
    const date = localDayKey(day);
    const point: KnowledgeDailyPoint = { date, documents: 0, chunks: 0, embedded_chunks: 0, repos: 0 };
    daily.push(point);
    byDate.set(date, point);
  }

  const baseline: KnowledgeStatsCounts = { documents: 0, chunks: 0, embedded_chunks: 0, repos: 0 };
  const bySource: KnowledgeSources = { manual: 0, case: 0, repo: 0 };

  for (const doc of docs) {
    if (doc.incident_id != null) bySource.case += 1;
    else if (doc.repo_id != null) bySource.repo += 1;
    else bySource.manual += 1;

    const ts = Date.parse(doc.imported_at);
    if (!Number.isFinite(ts)) continue;
    if (ts < windowStartMs) {
      baseline.documents += 1;
      baseline.chunks += doc.chunks;
    } else {
      const point = byDate.get(localDayKey(new Date(ts)));
      if (point) {
        point.documents += 1;
        point.chunks += doc.chunks;
      }
    }
  }

  for (const repo of repos) {
    if (!isFullRepo(repo)) continue;
    const ts = Date.parse(repo.created_at);
    if (!Number.isFinite(ts)) continue;
    if (ts < windowStartMs) {
      baseline.repos += 1;
    } else {
      const point = byDate.get(localDayKey(new Date(ts)));
      if (point) point.repos += 1;
    }
  }

  return { baseline, daily, bySource };
}

export function KnowledgeGrowthChart({
  days,
  mode,
  baseline,
  daily,
  showEmbedded,
  showRepos,
  height = 240,
}: {
  days: 14 | 30 | 90;
  mode: 'cumulative' | 'daily';
  baseline: KnowledgeStatsCounts;
  daily: KnowledgeDailyPoint[];
  showEmbedded: boolean;
  showRepos: boolean;
  height?: number;
}) {
  const { t } = useTranslation('knowledge');
  const paletteKey = usePaletteKey();

  const option = useMemo<EChartsCoreOption>(() => {
    const theme = readChartTheme();
    const dates = daily.map(point => shortDateLabel(point.date));
    const docColor = theme.accent;
    const chunkColor = seriesColor(theme, 1);
    const embedColor = theme.ok;
    const repoColor = theme.warn;

    const docLabel = t('overview.series.documents');
    const chunkLabel = t('overview.series.chunks');
    const embedLabel = t('overview.series.embedded');
    const repoLabel = t('overview.series.repos');

    let docValues: number[];
    let chunkValues: number[];
    let embedValues: number[];
    let repoValues: number[];

    if (mode === 'cumulative') {
      let accDocs = baseline.documents;
      let accChunks = baseline.chunks;
      let accEmbedded = baseline.embedded_chunks;
      let accRepos = baseline.repos;
      docValues = [];
      chunkValues = [];
      embedValues = [];
      repoValues = [];
      for (const point of daily) {
        accDocs += point.documents;
        accChunks += point.chunks;
        accEmbedded += point.embedded_chunks;
        accRepos += point.repos;
        docValues.push(accDocs);
        chunkValues.push(accChunks);
        embedValues.push(accEmbedded);
        repoValues.push(accRepos);
      }
    } else {
      docValues = daily.map(point => point.documents);
      chunkValues = daily.map(point => point.chunks);
      embedValues = daily.map(point => point.embedded_chunks);
      repoValues = daily.map(point => point.repos);
    }

    const showDots = days <= 14;
    const series: Record<string, unknown>[] = [];

    if (mode === 'cumulative') {
      series.push(
        {
          name: docLabel,
          type: 'line',
          yAxisIndex: 0,
          smooth: 0.25,
          showSymbol: showDots,
          symbolSize: 5,
          z: 4,
          data: docValues,
          lineStyle: { width: 2.5, color: docColor },
          itemStyle: { color: docColor },
          areaStyle: { color: docColor, opacity: 0.14 },
        },
        {
          name: chunkLabel,
          type: 'line',
          yAxisIndex: 1,
          smooth: 0.25,
          showSymbol: showDots,
          symbolSize: 5,
          z: 5,
          data: chunkValues,
          lineStyle: { width: 2, type: [5, 4], color: chunkColor },
          itemStyle: { color: chunkColor },
        },
      );
      if (showEmbedded) {
        series.push({
          name: embedLabel,
          type: 'line',
          yAxisIndex: 1,
          smooth: 0.25,
          showSymbol: false,
          data: embedValues,
          lineStyle: { width: 1.75, type: 'dashed', color: embedColor },
          itemStyle: { color: embedColor },
        });
      }
      if (showRepos) {
        series.push({
          name: repoLabel,
          type: 'line',
          yAxisIndex: 0,
          smooth: 0.25,
          showSymbol: showDots,
          symbolSize: 4,
          data: repoValues,
          lineStyle: { width: 1.75, color: repoColor },
          itemStyle: { color: repoColor },
        });
      }
    } else {
      series.push(
        {
          name: docLabel,
          type: 'bar',
          yAxisIndex: 0,
          barMaxWidth: 18,
          data: docValues,
          itemStyle: { color: docColor, borderRadius: [3, 3, 0, 0] },
        },
        {
          name: chunkLabel,
          type: 'line',
          yAxisIndex: 1,
          smooth: 0.2,
          showSymbol: showDots,
          symbolSize: 5,
          data: chunkValues,
          lineStyle: { width: 2, color: chunkColor },
          itemStyle: { color: chunkColor },
        },
      );
      if (showEmbedded) {
        series.push({
          name: embedLabel,
          type: 'line',
          yAxisIndex: 1,
          smooth: 0.2,
          showSymbol: false,
          data: embedValues,
          lineStyle: { width: 1.75, type: 'dashed', color: embedColor },
          itemStyle: { color: embedColor },
        });
      }
      if (showRepos) {
        series.push({
          name: repoLabel,
          type: 'line',
          yAxisIndex: 0,
          smooth: 0.2,
          showSymbol: true,
          symbolSize: 5,
          data: repoValues,
          lineStyle: { width: 1.75, color: repoColor },
          itemStyle: { color: repoColor },
        });
      }
    }

    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      tooltip: {
        trigger: 'axis',
        backgroundColor: theme.panel,
        borderColor: theme.lineStrong,
        borderWidth: 1,
        textStyle: { color: theme.text, fontSize: 12 },
        axisPointer: {
          type: mode === 'daily' ? 'shadow' : 'line',
          lineStyle: { color: theme.lineStrong, type: 'dashed' },
          shadowStyle: { color: theme.panel2, opacity: 0.35 },
        },
      },
      legend: {
        bottom: 0,
        itemWidth: 12,
        itemHeight: 8,
        itemGap: 16,
        textStyle: { color: theme.muted, fontSize: 12 },
      },
      grid: { top: 28, left: 40, right: 44, bottom: 52, containLabel: false },
      xAxis: {
        type: 'category',
        data: dates,
        boundaryGap: mode === 'daily',
        axisLine: { lineStyle: { color: theme.line } },
        axisTick: { show: false },
        axisLabel: { color: theme.dim, fontSize: 11, hideOverlap: true },
      },
      yAxis: [
        {
          type: 'value',
          name: docLabel,
          nameTextStyle: { color: theme.dim, fontSize: 11, align: 'left', padding: [0, 0, 2, -6] },
          minInterval: 1,
          axisLine: { show: false },
          axisTick: { show: false },
          axisLabel: { color: theme.dim, fontSize: 11 },
          splitLine: { lineStyle: { color: theme.line, type: 'dashed' } },
        },
        {
          type: 'value',
          name: chunkLabel,
          nameTextStyle: { color: theme.dim, fontSize: 11, align: 'right', padding: [0, -6, 2, 0] },
          minInterval: 1,
          axisLine: { show: false },
          axisTick: { show: false },
          axisLabel: { color: theme.dim, fontSize: 11 },
          splitLine: { show: false },
        },
      ],
      series,
    };
    // paletteKey triggers theme re-read when toggling Light/Dark or CSS token overrides.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [baseline, daily, days, mode, paletteKey, showEmbedded, showRepos, t]);

  return <EChart key={mode} option={option} height={height} ariaLabel={t('overview.trendTitle')} />;
}

export function ServiceCoverageChart({
  items,
  onSelectService,
}: {
  items: FacetValue[];
  onSelectService: (service: string) => void;
}) {
  const { t } = useTranslation('knowledge');
  const paletteKey = usePaletteKey();
  const top = useMemo(() => items.slice(0, 8), [items]);

  const option = useMemo<EChartsCoreOption>(() => {
    const theme = readChartTheme();
    const reversed = [...top].reverse();
    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      tooltip: {
        trigger: 'axis',
        axisPointer: { type: 'shadow', shadowStyle: { color: theme.panel2, opacity: 0.35 } },
        backgroundColor: theme.panel,
        borderColor: theme.lineStrong,
        borderWidth: 1,
        textStyle: { color: theme.text, fontSize: 12 },
      },
      grid: { top: 8, left: 100, right: 32, bottom: 10, containLabel: false },
      xAxis: {
        type: 'value',
        minInterval: 1,
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: { show: false },
        splitLine: { lineStyle: { color: theme.line, type: 'dashed' } },
      },
      yAxis: {
        type: 'category',
        data: reversed.map(item => item.value),
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: { color: theme.muted, fontSize: 11, width: 88, overflow: 'truncate' },
      },
      series: [
        {
          name: t('overview.docUnit'),
          type: 'bar',
          barMaxWidth: 16,
          data: reversed.map(item => item.count),
          itemStyle: { color: theme.accent, borderRadius: [0, 3, 3, 0] },
          label: { show: true, position: 'right', color: theme.text, fontSize: 11 },
        },
      ],
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [paletteKey, t, top]);

  if (top.length === 0) {
    return (
      <div className="flex min-h-[196px] flex-col items-center justify-center gap-2 px-4 py-6 text-center text-[13px] text-muted">
        <span>{t('overview.noServiceCoverage')}</span>
        <Link to="/knowledge?tab=documents" className="text-xs font-medium text-accent-fg hover:underline">
          {t('overview.allDocs')}
        </Link>
      </div>
    );
  }

  return (
    <EChart
      option={option}
      height={208}
      className="cursor-pointer"
      ariaLabel={t('overview.distTabs.services')}
      onMark={(_series, dataIndex) => {
        const reversedIndex = top.length - 1 - dataIndex;
        const target = top[reversedIndex];
        if (target) onSelectService(target.value);
      }}
    />
  );
}
