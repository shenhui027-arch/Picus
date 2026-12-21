import { POSTMORTEM_TIMING_PICKS } from './blocks/postmortemTables';
import type { ReportKpi, ReportSummary } from './reportDoc';
import { type PageSnapshotExt, type createTranslator, formatDocMetric, formatDurationSec } from './reportDocLocalization';
import type { ActionListBlockData, EvidenceRowData, ResolvedBlock, ResolvedField, StatsBlockData } from './types';

function kpiToneFromField(item: ResolvedField): ReportKpi['tone'] {
  if (item.state === 'missing' || item.value === null || item.value === undefined) return 'neutral';
  if (item.pick === 'gap_count' || item.pick === 'gaps') {
    return typeof item.value === 'number' && item.value > 0 ? 'warn' : 'ok';
  }
  if (item.pick === 'series.delta' && typeof item.value === 'number') {
    if (item.value === 0) return 'neutral';
    if (item.polarity === 'lower_better') return item.value > 0 ? 'bad' : 'ok';
    if (item.polarity === 'higher_better') return item.value > 0 ? 'ok' : 'bad';
  }
  return 'neutral';
}

export function buildKpis(
  kpiBlocks: ResolvedBlock[],
  t: ReturnType<typeof createTranslator>,
): ReportKpi[] {
  const kpis: ReportKpi[] = [];
  for (const block of kpiBlocks) {
    const items = ((block.data ?? {}) as StatsBlockData).items ?? [];
    if (items.length === 0) continue;

    // Single-series rollup stats block -> collapse into one KPI with peak & avg comparison.
    const last = items.find(i => i.pick === 'series.last');
    const rollup = items.some(i => i.pick === 'series.max' || i.pick === 'series.avg' || i.pick === 'series.delta');
    if (last && rollup && !items.some(i => i.compare)) {
      const peak = items.find(i => i.pick === 'series.max');
      const avg = items.find(i => i.pick === 'series.avg');
      const delta = items.find(i => i.pick === 'series.delta');
      // The series is the subject; "latest" is only which point of it the number is.
      const label = block.title || last.label || t.tr('blocks.defaultTitle.stats');
      const missing = last.state === 'missing' || last.value === null || last.value === undefined;
      const value = missing ? '—' : formatDocMetric(last.value, last.unit, t.isEn, '—', t.isTraditional);
      let compare = t.tr('doc.kpi.compareNone');
      if (missing) {
        compare = t.tr('doc.kpi.compareMissing');
      } else if (peak && avg && typeof peak.value === 'number' && typeof avg.value === 'number') {
        compare = t.tr('doc.kpi.comparePeakAvg', {
          peak: formatDocMetric(peak.value, peak.unit || last.unit, t.isEn, '—', t.isTraditional),
          avg: formatDocMetric(avg.value, avg.unit || last.unit, t.isEn, '—', t.isTraditional),
        });
      } else if (delta && typeof delta.value === 'number') {
        const sign = delta.value > 0 ? '+' : delta.value < 0 ? '' : '';
        compare = t.tr('doc.kpi.compareChange', {
          value: `${sign}${formatDocMetric(delta.value, delta.unit || last.unit, t.isEn, '—', t.isTraditional)}`,
        });
      }
      kpis.push({ label, value, compare, tone: kpiToneFromField(delta ?? last) });
      continue;
    }

    for (const item of items) {
      if (kpis.length >= 4) break;
      if (item.pick === 'metric_threshold' && items.some(i => (
        i.pick === 'metric_peak' && i.compare?.kind === 'threshold' && i.compare.ref === item.ref &&
        i.state !== 'missing' && i.value != null
      ))) continue;
      const missing = item.state === 'missing' || item.value === null || item.value === undefined;
      const label = item.label || block.title || t.tr('blocks.defaultTitle.stats');
      const value = missing ? '—' : POSTMORTEM_TIMING_PICKS.has(item.pick) && typeof item.value === 'number'
        ? formatDurationSec(item.value, t.isEn, t.isTraditional)
        : formatDocMetric(item.value, item.unit, t.isEn, '—', t.isTraditional);
      let compare = t.tr('doc.kpi.compareNone');
      let tone = kpiToneFromField(item);
      if (missing) {
        compare = POSTMORTEM_TIMING_PICKS.has(item.pick)
          ? t.tr('pages.postmortem.noReliableTime')
          : t.tr('doc.kpi.compareMissing');
      } else if (item.compare) {
        if (item.compare.kind === 'threshold') {
          compare = t.tr('doc.kpi.compareThreshold', {
            value: formatDocMetric(item.compare.value, item.compare.unit || item.unit, t.isEn, '—', t.isTraditional),
          });
        } else {
          const cmpLabel = t.tr(
            item.compare.label_key || `kpiCompare.${item.compare.kind}`,
            undefined,
            item.compare.kind,
          );
          compare = `${cmpLabel} ${formatDocMetric(item.compare.value, item.compare.unit || item.unit, t.isEn, '—', t.isTraditional)}`;
        }
        const resolvedTone = item.compare.tone;
        if (
          resolvedTone === 'ok' &&
          item.polarity === 'lower_better' &&
          typeof item.value === 'number' &&
          item.value > 0 &&
          item.compare.kind !== 'threshold' &&
          item.compare.kind !== 'target'
        ) {
          tone = 'neutral';
        } else {
          tone = resolvedTone === 'bad' || resolvedTone === 'ok' || resolvedTone === 'warn' ? resolvedTone : 'neutral';
        }
      } else if (item.pick === 'detect_seconds') {
        compare = t.tr('pages.postmortem.detectHint');
      } else if (item.pick === 'recover_seconds') {
        compare = t.tr('pages.postmortem.recoverHint');
      } else if (item.pick === 'duration_seconds') {
        compare =
          item.label_key === 'pages.postmortem.durationFromDetect'
            ? t.tr('pages.postmortem.durationFrom.detected')
            : t.tr('pages.postmortem.durationFrom.onset');
      } else if (item.pick === 'incident_duration_seconds') {
        compare = t.tr('doc.kpi.comparePeriod');
      }
      kpis.push({ label, value, compare, tone });
    }
    if (kpis.length >= 4) break;
  }
  return kpis.slice(0, 4);
}

type RecommendationRisk = ReportSummary['recommendations'][number]['risk'];

function mapRecommendationRisk(rawKind?: string): RecommendationRisk {
  switch ((rawKind ?? '').trim().toLowerCase()) {
    case 'read_only':
    case 'readonly':
      return 'read_only';
    case 'approval':
      return 'approval';
    case 'ticket':
      return 'ticket';
    case 'immediate':
      return 'immediate';
    case 'follow_up':
      return 'follow_up';
    case 'prevent':
      return 'prevent';
    case 'manual':
      return 'manual';
    default:
      return 'follow_up';
  }
}

export function buildRecommendations(
  snapshot: PageSnapshotExt,
  allBlocks: ResolvedBlock[],
): ReportSummary['recommendations'] {
  const recs: ReportSummary['recommendations'] = [];
  for (const r of snapshot.header.recommendations ?? []) {
    if (!r.text?.trim()) continue;
    recs.push({
      text: r.text.trim(),
      risk: mapRecommendationRisk(r.kind),
      ...(r.owner ? { owner: r.owner } : {}),
      ...(r.due ? { due: r.due } : {}),
    });
    if (recs.length >= 3) return recs;
  }
  for (const b of allBlocks) {
    if (b.type !== 'action_list' || !b.data) continue;
    const items = (b.data as ActionListBlockData).items ?? [];
    for (const item of items) {
      const text = item.title?.trim();
      if (!text || recs.some(rec => rec.text === text)) continue;
      recs.push({ text, risk: mapRecommendationRisk(item.kind) });
      if (recs.length >= 3) return recs;
    }
  }
  return recs;
}

export function formatEvidenceFindingPure(
  row: EvidenceRowData,
  t: ReturnType<typeof createTranslator>,
): string {
  if (row.finding_key) {
    const finding = t.resolveLabel(row.finding_key, row.finding, row.finding_params);
    if (finding) return finding;
  } else if (row.finding) {
    return row.finding;
  }
  if (row.observation) {
    const { label_key, label, label_params, value, unit, pick } = row.observation;
    return t.tr(pick === 'series.last' ? 'evidence.latest' : 'evidence.observation', {
      label: t.resolveLabel(label_key, label, label_params),
      value: formatDocMetric(value, unit, t.isEn, '—', t.isTraditional),
    });
  }
  if (row.observed_counts) {
    const parts: string[] = [];
    for (const key of ['series', 'logLines', 'errorLines', 'traces', 'errorTraces', 'restarts']) {
      const val = row.observed_counts[key];
      if (val !== undefined) {
        parts.push(t.tr(`evidence.counts.${key}`, { count: val, value: formatDocMetric(val, 'count', t.isEn, '—', t.isTraditional) }));
      }
    }
    if (parts.length > 0) return parts.join(' · ');
  }
  return row.summary || t.tr(row.state === 'empty' ? 'blocks.missingData' : 'evidence.noFinding');
}
