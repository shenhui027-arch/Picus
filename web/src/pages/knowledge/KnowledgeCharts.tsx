import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { HorizontalBarChart, TrendComboChart, type TrendSeries } from '../../ui';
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
  const dates = useMemo(() => daily.map(point => shortDateLabel(point.date)), [daily]);

  const series = useMemo<TrendSeries[]>(() => {
    const docLabel = t('overview.series.documents');
    const chunkLabel = t('overview.series.chunks');
    const embedLabel = t('overview.series.embedded');
    const repoLabel = t('overview.series.repos');
    const showDots = days <= 14;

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

    const result: TrendSeries[] = mode === 'cumulative'
      ? [
          { name: docLabel, type: 'line', yAxisIndex: 0, tone: 'accent', data: docValues, area: true, lineWidth: 2.5, z: 4, showSymbol: showDots },
          { name: chunkLabel, type: 'line', yAxisIndex: 1, tone: 'info', data: chunkValues, dashed: true, lineWidth: 2, z: 5, showSymbol: showDots },
        ]
      : [
          { name: docLabel, type: 'bar', yAxisIndex: 0, tone: 'accent', data: docValues, barMaxWidth: 18 },
          { name: chunkLabel, type: 'line', yAxisIndex: 1, tone: 'info', data: chunkValues, lineWidth: 2, showSymbol: showDots },
        ];

    if (showEmbedded) {
      result.push({ name: embedLabel, type: 'line', yAxisIndex: 1, tone: 'ok', data: embedValues, dashed: true, lineWidth: 1.75, showSymbol: false });
    }
    if (showRepos) {
      result.push({ name: repoLabel, type: 'line', yAxisIndex: 0, tone: 'warn', data: repoValues, lineWidth: 1.75, showSymbol: mode === 'daily' || showDots });
    }
    return result;
  }, [baseline, daily, days, mode, showEmbedded, showRepos, t]);

  return (
    <TrendComboChart
      sourceKey={`knowledge-growth-${mode}-${days}`}
      dates={dates}
      series={series}
      yAxis={[
        { name: t('overview.series.documents'), minInterval: 1 },
        { name: t('overview.series.chunks'), minInterval: 1 },
      ]}
      boundaryGap={mode === 'daily'}
      height={height}
      ariaLabel={t('overview.trendTitle')}
    />
  );
}

export function ServiceCoverageChart({
  items,
  onSelectService,
}: {
  items: FacetValue[];
  onSelectService: (service: string) => void;
}) {
  const { t } = useTranslation('knowledge');
  const barItems = useMemo(
    () => items.slice(0, 8).map(item => ({ key: item.value, label: item.value, value: item.count })),
    [items],
  );

  if (barItems.length === 0) {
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
    <HorizontalBarChart
      sourceKey="knowledge-services"
      items={barItems}
      height={208}
      unit={t('overview.docUnit')}
      ariaLabel={t('overview.distTabs.services')}
      onItemClick={service => onSelectService(service)}
    />
  );
}
