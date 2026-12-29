import { blockQuality, exportPlan, projectExportBlock, type ExportFormat } from './exportPlan';
import {
  chartWindow,
  dateParts,
  evidenceBreakdown,
  formatExportInstant,
  resolveExportTimezone,
} from './format';
import { cleanReportConclusion, extractEvidenceRefText, investigationVerdictKey } from './labels';
import { buildKpis, buildRecommendations, formatEvidenceFindingPure } from './reportDocFacts';
import { buildReportSources, buildSourceLine } from './reportSources';
import { buildDocSections, remainingCallout } from './reportDocSections';
import type {
  CalloutBlockData,
  ChartBlockData,
  ChecklistBlockData,
  EvidenceBlockData,
  KvBlockData,
  PageSnapshot,
  ResolvedBlock,
  StatsBlockData,
  TableBlockData,
  VersionExport,
} from './types';
import {
  type PageSnapshotExt,
  KNOWN_TEMPLATE_KEYS,
  createTranslator,
  formatDocMetric,
  formatPeriodPair,
  localizeBlocksPure,
  inferTemplateKey,
} from './reportDocLocalization';

export {
  type DocTimelineRow,
  type SectionSpec,
  TEMPLATE_SECTIONS,
  createReportTranslator,
  formatDocMetric,
  prepareDocTimelineEvents,
} from './reportDocLocalization';

/**
 * The report document model (docs/设计/报告体系重设计.md §4.1): a pure projection of a page
 * snapshot into the cover, executive summary, numbered sections and appendices
 * shared by the A4 document and offline HTML.
 */

export interface ReportDoc {
  cover: ReportCover;
  summary: ReportSummary;
  sections: ReportSection[];
  appendices: ReportAppendix[];
  meta: ReportMeta;
}

export interface ReportCover {
  kind: string; // report type label, e.g. 事件报告 / 健康日报
  title: string; // Short title for bounded slide and running-header slots.
  fullTitle?: string;
  object: string; // what the report is about
  period?: { start: string; end: string };
  reportNo: string;
  version: string;
  timestamp: { kind: 'generated' | 'published'; value: string }; // with timezone
  generatedBy: string;
  confirmedBy?: string;
  confirmedAt?: string;
  review?: 'draft' | 'confirmed';
  reviewLabel?: string;
  status: string; // translated, never a raw enum
  classification: string;
}

export function reportConfirmation(cover: ReportCover): string {
  return [cover.review === 'confirmed' && cover.reviewLabel, cover.confirmedBy, cover.confirmedAt].filter(Boolean).join(' · ');
}

export interface ReportSummary {
  conclusion: string; // one sentence, ≤ 60 chars (zh)
  points: ReportPoint[]; // 2–3, each "assertion + number + (figure/table/evidence ref)"
  impact: string; // "scope · degree · duration"; unknown parts written as "—（…）"
  evidenceReview?: string;
  openGap?: string;
  recommendations: {
    text: string;
    risk: 'read_only' | 'approval' | 'ticket' | 'immediate' | 'follow_up' | 'prevent' | 'manual';
    owner?: string;
    due?: string;
  }[];
  kpis: ReportKpi[]; // 3–4, each with a comparison
}

export interface ReportPoint {
  text: string;
  refs?: string[]; // Evidence IDs, or the localized figure label for a generated point.
  figureNumber?: number;
}

export interface ReportKpi {
  label: string;
  value: string; // formatted with unit
  compare: string; // "阈值 2 s" / "较上期 −3" — required
  tone: 'ok' | 'warn' | 'bad' | 'neutral';
}

export type ReportSectionItem =
  | { kind: 'figure'; figure: ReportFigure }
  | { kind: 'table'; table: ReportTable }
  | { kind: 'block'; block: ResolvedBlock; source?: string };

export interface ReportSection {
  navigationTitle?: string; // The report template's label spans all figures in this section.
  number: string; // "1", "1.1"
  title: string; // an assertion, not a noun
  lead: string[]; // ≤ 3 sentences
  figures: ReportFigure[];
  tables: ReportTable[];
  blocks: ResolvedBlock[]; // other blocks rendered as is (text, lists, evidence rows)
  items?: ReportSectionItem[];
}

export interface ReportFigure {
  svg?: { svg: string; width: number; height: number };
  number: number; // 图 N, numbered across the document
  caption: string; // assertive takeaway
  subcaption?: string; // object · metric · window
  source: string; // "来源：Prometheus · 来源见附录 A-3"
  block: ResolvedBlock; // the chart block to render
}

export interface ReportTable {
  number: number; // 表 N
  caption: string;
  source?: string;
  block: ResolvedBlock;
}

export interface ReportAppendix {
  letter: 'A' | 'B' | 'C' | 'D';
  title: string; // A 数据来源与口径 · B 证据清单 · C 局限与未确认项 · D 调查过程/修订记录
  items: { id: string; title: string; body: string; window?: string; refs?: string[] }[]; // id: "A-1"
}

export interface ReportMeta {
  purpose?: 'review' | 'investigation';
  manifest?: ReturnType<typeof exportPlan>;
  header: string;
  footer: string;
  aiUnconfirmed: boolean;
  footerNotice?: string;
  timezone?: string;
  figures: { number: number; caption: string }[];
  tables: { number: number; caption: string }[];
}

function compressTitle(raw: string, maxChars: number): string {
  const clean = raw.replace(/\s+/g, ' ').trim();
  if (clean.length <= maxChars) return clean;
  const limit = Math.min(clean.length - 1, maxChars);
  const isDigit = (ch: string) => ch >= '0' && ch <= '9';
  let bestSentence = -1;
  let bestClause = -1;
  for (let i = 8; i <= limit; i += 1) {
    const ch = clean[i];
    if (ch === '。' || ch === '；' || ch === ';') {
      bestSentence = i;
    } else if (ch === '，' || ch === '：') {
      bestClause = i;
    } else if ((ch === ',' || ch === ':') && !(isDigit(clean[i - 1] ?? '') && isDigit(clean[i + 1] ?? ''))) {
      bestClause = i;
    }
  }
  if (bestSentence >= 8) return clean.slice(0, bestSentence).trim();
  if (bestClause >= 8) return clean.slice(0, bestClause).trim();
  return `${clean.slice(0, maxChars - 1).trim()}…`;
}

function deriveReportNo(snapshot: PageSnapshotExt, resolvedKey: string, generatedIso: string | undefined, tz: string, exportId = 0): string {
  if (snapshot.header.report_no) return snapshot.header.report_no;
  // The fallback cover number is presentation only, not part of the source snapshot.
  if (exportId > 0) {
    const prefix = resolvedKey === 'incident-postmortem' ? 'PM' : resolvedKey === 'rca-investigation' ? 'INC' : 'RPT';
    return prefix + '-' + exportId;
  }
  const prefix =
    resolvedKey === 'incident-postmortem'
      ? 'PM'
      : resolvedKey === 'rca-investigation'
        ? 'INC'
      : resolvedKey === 'daily-health-brief'
        ? 'DLY'
        : resolvedKey === 'monthly-ops-review'
          ? 'MTH'
          : resolvedKey === 'scheduled-inspection'
          ? 'INS'
          : resolvedKey === 'capacity-forecast' || resolvedKey === 'capacity-waterline'
            ? 'CAP'
            : resolvedKey === 'security-posture'
              ? 'SEC'
              : 'RPT';
  for (const src of snapshot.sources) {
    if (src.source_id && src.source_id > 0) {
      return `${prefix}-${src.source_id}`;
    }
  }
  if (generatedIso) {
    const p = dateParts(generatedIso, tz);
    if (p) return `${prefix}-${p.compactDate}`;
  }
  return `${prefix}-0001`;
}

// Older snapshots can still carry placeholders for blocks the reader cannot see.
// Keep the same visible order in the document, its quality notes and its manifest.
export function visibleSnapshot(snapshot: PageSnapshot, partial?: boolean) {
  const allowed = partial ? new Set((snapshot.sources ?? []).map(source => source.ref)) : undefined;
  const visible = (refs?: string[]) => !allowed || !refs || refs.every(ref => allowed.has(ref));
  const blocks = (snapshot.blocks ?? []).filter(
    block => !block.hidden && block.state !== 'hidden' && visible(block.refs),
  );
  const headerVisible = visible(snapshot.header.refs);
  return { headerVisible, snapshot: { ...snapshot, header: headerVisible ? snapshot.header : { title: '' }, blocks } };
}

/* ---------- Main pure builder ---------- */

export function buildVersionExportDoc(
  data: VersionExport,
  language: string,
  templateKey?: string,
  siteTimezone?: string,
  format: ExportFormat = 'pdf',
): ReportDoc {
  const { snapshot, headerVisible } = visibleSnapshot(data.snapshot, data.partial);
  const manifest = exportPlan({ ...data, snapshot }, format, siteTimezone);
  const { status, object, version } = data;
  const resolvedKey = inferTemplateKey(snapshot, templateKey || data.template_key || '');
  const enrichedSnapshot: PageSnapshotExt = {
    ...snapshot,
    header: {
      ...snapshot.header,
      status,
      object: headerVisible ? object : undefined,
      version,
    },
  };
  return buildReportDoc(
    enrichedSnapshot,
    resolvedKey,
    language,
    manifest.zone,
    data.published_at,
    manifest,
  );
}

/** Builds the document from a snapshot. Pure; language picks labels; timezone formats times. */
export function buildReportDoc(
  snapshot: PageSnapshot,
  templateKey: string,
  language: string,
  timezone: string,
  publishedAt?: string,
  manifest?: ReportMeta['manifest'],
): ReportDoc {
  const snap = (manifest ? snapshot : visibleSnapshot(snapshot).snapshot) as PageSnapshotExt;
  const tz = resolveExportTimezone(snap.timezone, timezone);
  const t = createTranslator(language, tz);
  const resolvedKey = inferTemplateKey(snap, templateKey);

  const localizedBlocks = localizeBlocksPure((snap.blocks ?? []).map(projectExportBlock), snap, t);

  // 1. Appendix A: 1:1 with snapshot.sources (built first so figures/tables can cite A-N).
  const { sourceRefToEntry, appendixAItems } = buildReportSources(snap, t, tz);

  // 2. Partition blocks into summary KPIs, appendices (B/C/D), and body candidates.
  // The template's catalog blurb ("what this report covers") is not a finding: it never stands in for a conclusion.
  const catalogSummary = t.tr(`templates.summaries.${resolvedKey}`, undefined, '');
  const headerSummary = cleanReportConclusion(
    t.resolveLabel(snap.header.summary_key, snap.header.summary),
    snap.warnings,
  ).trim();
  const rawSummary = headerSummary && headerSummary !== catalogSummary ? headerSummary : '';
  // Select the displayed conclusion before deciding which callout details the body still needs.
  const kind = t.tr(`doc.kinds.${resolvedKey}`, undefined, t.tr(`templates.titles.${resolvedKey}`, undefined, t.tr('doc.kinds.default')));
  const investigation = resolvedKey === 'rca-investigation' || (resolvedKey !== 'incident-postmortem' && Boolean(snap.header.verdict));
  const lowerStatus = snap.header.status?.trim().toLowerCase() ?? '';
  const isInconclusive = lowerStatus === 'inconclusive' || snap.header.verdict === 'inconclusive';

  // Only promote an explicit conclusion or a leading callout. Observations between charts belong with their evidence.
  const leading = localizedBlocks.find(b => b.state !== 'missing' && b.type !== 'stats');
  const firstCallout = localizedBlocks.find(b => b.type === 'callout' && b.state !== 'missing' &&
    (b.key === 'conclusion' || b.key === 'summary')) ?? (leading?.type === 'callout' ? leading : undefined);
  const calloutPoint = (firstCallout?.data as CalloutBlockData | undefined)?.points?.find(point => point.trim());
  const rawCalloutTitle = firstCallout?.title?.trim() ?? '';
  const meaningfulCalloutTitle =
    rawCalloutTitle &&
    rawCalloutTitle !== t.tr('blocks.defaultTitle.callout') &&
    rawCalloutTitle !== t.tr('pages.conclusion.title')
      ? rawCalloutTitle
      : '';
  const calloutConclusion =
    isInconclusive && meaningfulCalloutTitle === t.tr('pages.conclusion.insufficient_evidence')
      ? t.tr('doc.cover.inconclusiveTitle')
      : meaningfulCalloutTitle;

  const genericTitleKeys = new Set(['pages.report.title', 'pages.inspection.title', 'pages.postmortem.summary']);
  const genericTitleTexts = new Set([
    kind,
    t.tr('pages.report.title'),
    t.tr('pages.inspection.title'),
    t.tr('pages.postmortem.summary'),
    t.tr('kinds.investigation'),
    t.tr('kinds.postmortem'),
    t.tr('kinds.inspection'),
    t.tr('kinds.brief'),
    t.tr('kinds.conversation'),
    t.tr(`templates.titles.${resolvedKey}`),
    t.tr('doc.kinds.default'),
  ]);
  const rawHeaderTitle =
    !snap.header.title?.trim() && snap.header.title_key && genericTitleKeys.has(snap.header.title_key)
      ? ''
      : cleanReportConclusion(t.resolveLabel(snap.header.title_key, snap.header.title), snap.warnings).trim();
  const meaningfulHeaderTitle =
    rawHeaderTitle && !KNOWN_TEMPLATE_KEYS.has(rawHeaderTitle) && !genericTitleTexts.has(rawHeaderTitle)
      ? rawHeaderTitle
      : '';
  const rawHeadline = cleanReportConclusion(snap.header.headline ?? '', snap.warnings).trim();

  // The cover names the report; conclusions belong on the summary page, not in the title.
  const fullTitle = meaningfulHeaderTitle || kind;
  const coverTitle = compressTitle(fullTitle, t.isEn ? 72 : 30);

  const conclusionText =
    rawSummary ||
    rawHeadline ||
    calloutPoint ||
    calloutConclusion ||
    coverTitle;

  const points: ReportPoint[] = [];
  for (const rawPt of snap.header.points ?? []) {
    const cleaned = cleanReportConclusion(rawPt, snap.warnings).trim();
    const point = extractEvidenceRefText(cleaned);
    if (point.text) points.push(point);
    if (points.length >= 3) break;
  }
  const recommendations = buildRecommendations(snap, localizedBlocks);
  const shown = [extractEvidenceRefText(conclusionText), ...points, ...recommendations.map(r => extractEvidenceRefText(r.text))];
  if (calloutConclusion === conclusionText && meaningfulCalloutTitle) shown.push({ text: meaningfulCalloutTitle });
  if (snap.header.impact?.trim()) shown.push(extractEvidenceRefText(snap.header.impact.trim()));

  const kpiBlocks: ResolvedBlock[] = [];
  const evidenceBlocks: ResolvedBlock[] = [];
  const gapBlocks: ResolvedBlock[] = [];
  const processBlocks: ResolvedBlock[] = [];
  const bodyBlocks: ResolvedBlock[] = [];

  let acceptLeadingStats = true;
  for (const block of localizedBlocks) {
    if (block.type === 'evidence') {
      evidenceBlocks.push(block);
      acceptLeadingStats = false;
      continue;
    }
    if (block.key === 'gaps' && block.type === 'checklist') {
      gapBlocks.push(block);
      acceptLeadingStats = false;
      continue;
    }
    if (block.key === 'process' && block.type === 'stats') {
      processBlocks.push(block);
      acceptLeadingStats = false;
      continue;
    }
    if (block.type === 'callout') {
      const remaining = remainingCallout(block, shown, t);
      if (remaining) {
        bodyBlocks.push(remaining);
        acceptLeadingStats = false;
      }
      continue;
    }
    const isPrimaryStatsKey =
      block.type === 'stats' &&
      (block.key === 'metrics' ||
        block.key === 'counts' ||
        block.key === 'quantiles' ||
        block.key === 'severity' ||
        /-metrics-\d+$/.test(block.key));
    if (block.type === 'stats' && (acceptLeadingStats || isPrimaryStatsKey)) {
      kpiBlocks.push(block);
      continue;
    }
    acceptLeadingStats = false;
    bodyBlocks.push(block);
  }

  // 3. Build numbered sections with continuous Figure N and Table N numbering.
  const { sections, metaFigures, metaTables } = buildDocSections(bodyBlocks, resolvedKey, sourceRefToEntry, t, tz);
  // Retain the public citation for unnumbered blocks without exporting the source registry.
  for (const section of sections) for (const item of section.items ?? []) {
    if (item.kind === 'block' && item.block.refs?.length) {
      item.source = buildSourceLine(item.block.refs, sourceRefToEntry, t, tz);
    }
  }

  // 4. Cover fields.
  const impactKv = bodyBlocks.find(b => b.key === 'impact' && b.type === 'kv');
  const kvObject = ((impactKv?.data as KvBlockData | undefined)?.pairs ?? []).find(
    p => p.field?.pick === 'object',
  )?.field?.value;
  const subjectObject = localizedBlocks.find(b => b.subject?.object)?.subject?.object;
  const coverObject =
    snap.header.object?.trim() ||
    (typeof kvObject === 'string' && kvObject.trim()) ||
    subjectObject ||
    '—';

  // Period: explicit header.period -> min/max source windows -> chart windows.
  let periodStart = snap.header.period?.start;
  let periodEnd = snap.header.period?.end;
  if (!periodStart || !periodEnd) {
    let minMs = Infinity;
    let maxMs = -Infinity;
    for (const src of snap.sources ?? []) {
      const a = src.meta?.window_start ? Date.parse(src.meta.window_start) : NaN;
      const b = src.meta?.window_end ? Date.parse(src.meta.window_end) : NaN;
      if (Number.isFinite(a)) minMs = Math.min(minMs, a);
      if (Number.isFinite(b)) maxMs = Math.max(maxMs, b);
    }
    if (!Number.isFinite(minMs) || !Number.isFinite(maxMs)) {
      for (const b of localizedBlocks) {
        if ((b.type === 'chart' || b.type === 'sparkline') && b.data) {
          const cd = b.data as ChartBlockData;
          const window = chartWindow(cd.window);
          if (window) {
            minMs = Math.min(minMs, window[0]);
            maxMs = Math.max(maxMs, window[1]);
          } else if (cd.coverage?.observed) {
            minMs = Math.min(minMs, cd.coverage.observed[0]);
            maxMs = Math.max(maxMs, cd.coverage.observed[1]);
          }
        }
      }
    }
    if (Number.isFinite(minMs) && Number.isFinite(maxMs) && minMs <= maxMs) {
      periodStart = new Date(minMs).toISOString();
      periodEnd = new Date(maxMs).toISOString();
    }
  }
  const period = formatPeriodPair(periodStart, periodEnd, tz);

  const generatedIso = snap.header.generated_at;
  const generatedStamp = formatExportInstant(generatedIso, tz);
  const publishedStamp = generatedStamp ? '' : formatExportInstant(publishedAt, tz);
  const timestamp: ReportCover['timestamp'] = {
    kind: publishedStamp ? 'published' : 'generated',
    value: `${generatedStamp || publishedStamp || t.tr('table.values.unknown')} (${tz})`,
  };

  const reportNo = deriveReportNo(snap, resolvedKey, generatedIso, tz, manifest?.id);
  const version = `v${snap.header.version ?? 1}`;
  // Postmortems carry their own review. A finished run and an adopted candidate
  // say nothing about the review of the frozen investigation version.
  const review: ReportCover['review'] = !investigation && (snap.header.review === 'draft' || snap.header.review === 'confirmed')
    ? snap.header.review : undefined;
  const reviewLabel = review ? t.tr(`doc.cover.review.${review}`) : undefined;
  const confirmed = review ? review === 'confirmed' : lowerStatus === 'confirmed' && !isInconclusive;
  const confirmedBy = confirmed ? snap.header.confirmed_by?.trim() || undefined : undefined;
  const confirmedStamp = confirmed ? formatExportInstant(snap.header.confirmed_at, tz) : '';
  const confirmedAt = confirmedStamp ? `${confirmedStamp} (${tz})` : undefined;
  const generatedBy = snap.header.generated_by?.trim() || t.tr('doc.cover.generatedByDefault');
  const classification = t.classificationLabel(snap.header.classification);
  const verdictKey = investigation && investigationVerdictKey(snap.header.verdict, lowerStatus);
  const completed = investigation && (lowerStatus === 'done' || lowerStatus === 'completed');
  const effectiveStatus = reviewLabel ?? (completed
    ? t.tr('detail.investigationComplete')
    : verdictKey ? t.tr(verdictKey) : t.statusLabel(lowerStatus || (investigation ? 'unknown' : undefined)));

  let footerNotice: string | undefined;
  if (review === 'draft') {
    footerNotice = t.tr(snap.header.footer_key || 'doc.cover.postmortemDraft', undefined, t.tr('doc.cover.postmortemDraft'));
  } else if (!confirmed && investigation && (lowerStatus === 'rejected' || isInconclusive)) {
    footerNotice = verdictKey ? t.tr(verdictKey) : t.statusLabel(lowerStatus);
  } else if (!confirmed && lowerStatus === 'awaiting_review') {
    footerNotice = t.tr('doc.cover.aiUnconfirmed');
  } else if (!confirmed && investigation) {
    footerNotice = t.tr('doc.cover.unreviewed');
    if (completed && verdictKey) footerNotice = `${t.tr(verdictKey)} · ${footerNotice}`;
  }

  const cover: ReportCover = {
    kind,
    title: coverTitle,
    ...(coverTitle !== fullTitle && { fullTitle }),
    object: coverObject,
    ...(period ? { period } : {}),
    reportNo,
    version,
    timestamp,
    generatedBy,
    ...(confirmedBy ? { confirmedBy } : {}),
    ...(confirmedAt ? { confirmedAt } : {}),
    ...(review ? { review, reviewLabel } : {}),
    status: effectiveStatus,
    classification,
  };

  // 5. Executive Summary.
  if (points.length === 0) {
    for (const fig of sections.flatMap(section => section.figures)) {
      if (points.length >= 3) break;
      if (fig.block.state === 'missing') continue;
      const figRef = t.tr('doc.figure.prefix', { number: fig.number });
      const note = fig.block.refs?.map(ref => sourceRefToEntry.get(ref)?.frozenNote).find(Boolean);
      points.push({ text: note ? [fig.caption, note].join(' · ') : fig.caption, refs: [figRef], figureNumber: fig.number });
    }
  }

  if (investigation && points.length === 0) {
    for (const block of evidenceBlocks) {
      const rows = (block.data as EvidenceBlockData | undefined)?.rows ?? [];
      for (const row of rows) {
        if (points.length >= 2) break;
        if (row.state !== 'abnormal' || !(row.finding?.trim() || row.finding_key || row.observation)) continue;
        const text = formatEvidenceFindingPure(row, t);
        if (text !== conclusionText && !points.some(point => point.text === text)) {
          points.push({ text, refs: [row.ref] });
        }
      }
    }
  }

  const kpis = buildKpis(kpiBlocks, t);
  let impact = snap.header.impact?.trim() || '';
  if (!impact && investigation) impact = t.tr('doc.summary.impactUnknown');
  if (!impact) {
    const parts: string[] = [];
    if (coverObject && coverObject !== '—') parts.push(coverObject);
    for (const kpi of kpis.slice(0, 2)) {
      if (kpi.value !== '—') parts.push(`${kpi.label} ${kpi.value}`);
    }
    impact = parts.length > 0 ? parts.join(' · ') : t.tr('doc.summary.impactUnknown');
  }

  // Keep limitations visible on the cover even when the findings are grouped in the appendix.
  const evidenceReview: string[] = [];
  let openGap: string | undefined;
  if (investigation) {
    const evidence = evidenceBlocks.find(block => block.key === 'evidence') ?? evidenceBlocks[0];
    const data = evidence?.data as EvidenceBlockData | undefined;
    for (const { state, count } of evidenceBreakdown(data)) {
      evidenceReview.push(`${t.tr(`evidence.state.${state}`)} ${count}`);
    }
    if (!data?.rows?.length) evidenceReview.push(t.tr('detail.noEvidenceRows'));
    const open = gapBlocks.flatMap(block => (block.data as ChecklistBlockData | undefined)?.items ?? [])
      .filter(item => item.result !== 'pass');
    const count = Math.max(open.length, snap.header.gap_count ?? 0);
    if (count) evidenceReview.push(t.tr('detail.gapBadge', { count }));
    if (isInconclusive) {
      for (const item of open) {
        const text = item.label_key ? t.resolveLabel(item.label_key, item.text, item.label_params) : item.text;
        if (text?.trim()) {
          openGap = text.trim();
          break;
        }
      }
    }
  }

  const summary: ReportSummary = {
    conclusion: conclusionText,
    points,
    impact,
    ...(evidenceReview.length ? { evidenceReview: evidenceReview.join(' · ') } : {}),
    ...(openGap && { openGap }),
    recommendations,
    kpis,
  };

  // 6. Appendices B, C, D.
  const appendices: ReportAppendix[] = [];
  if (appendixAItems.length > 0) {
    appendices.push({ letter: 'A', title: t.tr('doc.appendix.A'), items: appendixAItems });
  }

  const appendixBItems: ReportAppendix['items'] = [];
  let normalCount = 0;
  let emptyCount = 0;
  const normalRefs: string[] = [];
  const emptyRefs: string[] = [];
  for (const evBlock of evidenceBlocks) {
    const rows = ((evBlock.data ?? {}) as EvidenceBlockData).rows ?? [];
    for (const row of rows) {
      const refs = [...new Set([row.ref, ...(row.refs ?? [])].filter(Boolean))];
      const count = row.count ?? (refs.length || 1);
      const normState = (row.state ?? '').trim().toLowerCase();
      if (normState === 'normal') {
        normalCount += count;
        normalRefs.push(...refs);
        continue;
      }
      if (normState === 'empty' || normState === 'no_data' || normState === 'nodata') {
        emptyCount += count;
        emptyRefs.push(...refs);
        continue;
      }
      const hasFinding = Boolean(
        row.finding_key ||
          row.finding?.trim() ||
          row.observation ||
          row.observed_counts ||
          row.summary?.trim(),
      );
      const stateLabel = t.evidenceStateLabel(row.state, hasFinding);
      appendixBItems.push({
        id: row.ref || `B-${appendixBItems.length + 1}`,
        title: `${t.toolLabel(row.tool)} · ${stateLabel}`,
        body: formatEvidenceFindingPure(row, t),
        refs,
      });
    }
  }
  if (normalCount > 0) {
    appendixBItems.push({
      id: `B-${appendixBItems.length + 1}`,
      title: t.tr('evidence.state.normal'),
      body: [t.tr('doc.appendix.normalFolded', { count: normalCount }), normalRefs.join(', ')].filter(Boolean).join(' · '),
      refs: normalRefs,
    });
  }
  if (emptyCount > 0) {
    appendixBItems.push({
      id: `B-${appendixBItems.length + 1}`,
      title: t.tr('evidence.state.empty'),
      body: [t.tr('doc.appendix.emptyFolded', { count: emptyCount }), emptyRefs.join(', ')].filter(Boolean).join(' · '),
      refs: emptyRefs,
    });
  }
  if (appendixBItems.length > 0) {
    appendices.push({ letter: 'B', title: t.tr('doc.appendix.B'), items: appendixBItems });
  }

  const appendixCItems: ReportAppendix['items'] = [];
  if (manifest?.partial) {
    appendixCItems.push({ id: 'C-1', title: t.tr('doc.appendix.warningTitle'), body: t.tr('export.partial') });
  }
  if (footerNotice) {
    appendixCItems.push({
      id: `C-${appendixCItems.length + 1}`,
      title: t.tr('doc.appendix.unconfirmedTitle'),
      body: lowerStatus === 'awaiting_review' && !review && !isInconclusive ? t.tr('doc.appendix.unconfirmedNote') : footerNotice,
    });
  }
  for (const gapBlock of gapBlocks) {
    const items = ((gapBlock.data ?? {}) as ChecklistBlockData).items ?? [];
    for (const item of items) {
      const text = item.label_key
        ? t.resolveLabel(item.label_key, item.text, item.label_params)
        : item.text || '';
      if (!text.trim()) continue;
      appendixCItems.push({
        id: `C-${appendixCItems.length + 1}`,
        title: t.tr('doc.appendix.gapTitle'),
        body: text.trim(),
      });
    }
  }
  const seenWarnings = new Set<string>();
  for (const w of snap.warnings ?? []) {
    if (!w.code || seenWarnings.has(w.code)) continue;
    seenWarnings.add(w.code);
    const msg = t.tr(`warnings.${w.code}`, undefined, t.tr('warnings.generic'));
    appendixCItems.push({
      id: `C-${appendixCItems.length + 1}`,
      title: t.tr('doc.appendix.warningTitle'),
      body: msg,
    });
  }
  for (const [index, b] of localizedBlocks.entries()) {
    const quality = manifest?.blocks[index] ?? blockQuality(b);
    const source = snap.blocks[index];
    const refs = (b.refs ?? []).map(ref => sourceRefToEntry.get(ref)?.publicRef).filter(Boolean);
    const label = [b.title || t.tr('blocks.defaultTitle.' + b.type), ...refs].join(' · ');
    if (b.type === 'table' && b.state !== 'missing' && (source.data as TableBlockData | undefined)?.figure) {
      const image = sections.some(section => section.figures.some(fig => fig.block === b && fig.svg));
      appendixCItems.push({
        id: 'C-' + (appendixCItems.length + 1),
        title: t.tr(image ? 'export.staticFigure' : 'export.tableFallback'),
        body: label,
      });
    }
    if (manifest?.issues.some(issue => issue.blockKey === b.key && issue.issue === 'private')) {
      appendixCItems.push({ id: 'C-' + (appendixCItems.length + 1), title: t.tr('export.omitted'), body: label });
    }
    if (quality.state === 'missing' || quality.partial) {
      appendixCItems.push({
        id: 'C-' + (appendixCItems.length + 1),
        title: t.tr(quality.state === 'missing' ? 'blocks.missingData' : 'export.partialData'),
        body: label,
      });
    }
    if (quality.truncated) {
      appendixCItems.push({
        id: `C-${appendixCItems.length + 1}`,
        title: t.tr('doc.appendix.truncatedTitle'),
        body: t.tr('doc.appendix.truncatedNote', { title: b.title || t.tr(`blocks.defaultTitle.${b.type}`) }),
      });
    }
  }
  if (appendixCItems.length > 0) {
    appendices.push({ letter: 'C', title: t.tr('doc.appendix.C'), items: appendixCItems });
  }

  const appendixDItems: ReportAppendix['items'] = [];
  for (const proc of processBlocks) {
    const items = ((proc.data ?? {}) as StatsBlockData).items ?? [];
    for (const item of items) {
      const label = t.resolveLabel(item.label_key, item.label, item.label_params) || proc.title || t.tr('doc.appendix.D');
      const unit = item.pick === 'duration_ms' ? 'ms' : item.unit || 'count';
      const val =
        item.state === 'missing' || item.value === null || item.value === undefined
          ? '—'
          : formatDocMetric(item.value, unit, t.isEn, '—', t.isTraditional);
      appendixDItems.push({
        id: `D-${appendixDItems.length + 1}`,
        title: label,
        body: val,
      });
    }
  }
  if (appendixDItems.length > 0) {
    appendices.push({ letter: 'D', title: t.tr('doc.appendix.D'), items: appendixDItems });
  }

  // 7. Running header / footer metadata.
  const shortHeaderTitle = compressTitle(coverTitle, t.isEn ? 48 : 22);
  const footerTimeKey = timestamp.kind === 'published' ? 'doc.meta.publishedFooter' : 'doc.meta.generatedFooter';
  const footerParts = [
    'Picus',
    reportNo,
    version,
    t.tr(footerTimeKey, { time: timestamp.value }),
    ...(footerNotice ? [footerNotice] : []),
  ];

  const meta: ReportMeta = {
    ...(resolvedKey === 'incident-postmortem' ? { purpose: 'review' as const }
      : investigation ? { purpose: 'investigation' as const } : {}),
    ...(manifest && { manifest }),
    header: `${shortHeaderTitle} · ${classification} · ${effectiveStatus}`,
    footer: footerParts.join(' · '),
    aiUnconfirmed: Boolean(footerNotice),
    ...(footerNotice ? { footerNotice } : {}),
    timezone: tz,
    figures: metaFigures,
    tables: metaTables,
  };

  return { cover, summary, sections, appendices, meta };
}

function sanitizePart(raw: string, maxLen: number): string {
  return raw
    .replace(/[\\/:*?"<>|\u0000-\u001f]+/g, '-')
    .replace(/\s+/g, '-')
    .replace(/-+/g, '-')
    .replace(/^-|-$/g, '')
    .slice(0, maxLen);
}

/** Formats export filename as `报告类型-对象-日期` (with version suffix). */
export function formatExportFileName(doc: ReportDoc, ext = 'html'): string {
  const kind = sanitizePart(doc.cover.kind, 32) || 'report';
  const rawObj = doc.cover.object && doc.cover.object !== '—' ? sanitizePart(doc.cover.object, 32) : '';
  const datePattern = /(\d{4})-(\d{2})-(\d{2})/;
  const dateMatch = doc.cover.period?.end.match(datePattern)
    ?? doc.cover.period?.start.match(datePattern)
    ?? doc.cover.timestamp.value.match(datePattern);
  const dateStr = dateMatch ? `${dateMatch[1]}${dateMatch[2]}${dateMatch[3]}` : '';
  const ver = sanitizePart(doc.cover.version, 12);
  const parts = [kind, rawObj, dateStr, ver].filter(Boolean);
  return `${parts.join('-')}.${ext}`;
}
