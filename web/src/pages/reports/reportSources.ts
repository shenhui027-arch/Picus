import { formatExportInstant, frozenWhatIf } from './format';
import type { ReportAppendix } from './reportDoc';
import { type createTranslator, formatDurationSec, formatPeriodPair } from './reportDocLocalization';
import type { PageSnapshot, SnapshotSource, WhatIfBlockData } from './types';

function datasourceDisplayName(src: SnapshotSource, t: ReturnType<typeof createTranslator>): string {
  const ds = src.meta?.datasource?.toLowerCase();
  if (ds === 'prometheus') return t.tr('doc.appendix.datasources.prometheus');
  if (ds === 'loki') return t.tr('doc.appendix.datasources.loki');
  if (ds === 'tempo') return t.tr('doc.appendix.datasources.tempo');
  if (ds === 'edge') return t.tr('doc.appendix.datasources.edge');
  if (ds === 'platform') return t.tr('doc.appendix.datasources.platform');
  if (src.kind === 'query_promql') return t.tr('doc.appendix.datasources.prometheus');
  if (src.kind.includes('log')) return t.tr('doc.appendix.datasources.loki');
  if (src.kind.includes('trace')) return t.tr('doc.appendix.datasources.tempo');
  if (src.kind === 'get_restarts') return t.tr('doc.appendix.datasources.edge');
  return t.toolLabel(src.kind);
}

export function buildSourceLine(
  refs: string[] | undefined,
  sourceMap: Map<string, { id: string; src: SnapshotSource }>,
  t: ReturnType<typeof createTranslator>,
  tz: string,
): string {
  const seenDs: string[] = [];
  const appendixIds: string[] = [];
  let stepSec: number | undefined;
  for (const ref of refs ?? []) {
    const entry = sourceMap.get(ref);
    if (!entry) continue;
    const ds = datasourceDisplayName(entry.src, t);
    if (ds && !seenDs.includes(ds)) seenDs.push(ds);
    if (!appendixIds.includes(entry.id)) appendixIds.push(entry.id);
    if (!stepSec && entry.src.meta?.step_seconds) stepSec = entry.src.meta.step_seconds;
  }
  const sourceLabel = seenDs.length > 0 ? seenDs.join(' · ') : t.tr('table.values.unknown');
  const parts: string[] = [t.tr('doc.figure.sourcePrefix', { source: sourceLabel })];
  if (stepSec && stepSec > 0) {
    parts.push(t.tr('doc.figure.stepNote', { step: formatDurationSec(stepSec, t.isEn, t.isTraditional) }));
  }
  parts.push(t.tr('doc.figure.timezoneNote', { tz }));
  if (appendixIds.length > 0) {
    parts.push(t.tr('doc.figure.appendixRef', { id: appendixIds.join(', ') }));
  }
  return parts.join(' · ');
}

// The appendix is an allowlist. Free-form query text, source titles,
// custom connector names, identities and tool arguments stay out of files.
export function buildReportSources(snap: PageSnapshot, t: ReturnType<typeof createTranslator>, tz: string) {
  const sourceRefToEntry = new Map<string, { id: string; src: SnapshotSource; publicRef?: string }>();
  // Older show_ui snapshots counted the provenance row in their sample metadata.
  // Read the saved scenario without changing the archived source or its fallback table.
  const scenarios = new Map<string, ReturnType<typeof frozenWhatIf>>();
  for (const block of snap.blocks ?? []) {
    if (block.type === 'what_if' && block.data && block.refs?.length === 1) {
      scenarios.set(block.refs[0], frozenWhatIf(block.data as WhatIfBlockData));
    }
  }
  const appendixAItems: ReportAppendix['items'] = (snap.sources ?? []).map((src, idx) => {
    const id = `A-${idx + 1}`;
    const ds = datasourceDisplayName(src, t);
    const meta = src.meta;
    const title = ds || t.toolLabel(src.kind);
    const refPattern = /^(?:m[1-9]\d*:)?E[1-9]\d*$/;
    const publicRef = refPattern.test(src.ref) ? src.ref
      : src.kind === 'show_ui' && meta?.title && refPattern.test(meta.title) ? meta.title : undefined;
    sourceRefToEntry.set(src.ref, { id, src, publicRef });
    const period = formatPeriodPair(meta?.window_start, meta?.window_end, tz);
    const windowStr = period ? `${period.start}–${period.end}` : undefined;
    const bodyParts: string[] = [t.toolLabel(src.kind)];
    if (meta?.step_seconds && meta.step_seconds > 0) {
      bodyParts.push(t.tr('doc.appendix.stepLabel', { step: formatDurationSec(meta.step_seconds, t.isEn, t.isTraditional) }));
    }
    const scenario = src.kind === 'show_ui' && (!meta?.datasource || meta.datasource === 'platform')
      ? scenarios.get(src.ref) : undefined;
    if (scenario) {
      if (scenario.controls.length) bodyParts.push(`${t.tr('frozenGenui.whatIf.parametersTitle')} ${scenario.controls.length}`);
      if (scenario.metrics.length) bodyParts.push(`${t.tr('frozenGenui.whatIf.outputsTitle')} ${scenario.metrics.length}`);
    } else if (meta?.samples !== undefined && meta.samples >= 0) {
      bodyParts.push(t.tr('doc.appendix.samplesLabel', { count: meta.samples }));
    }
    if (meta?.fetched_at || meta?.captured_at) {
      const fetched = formatExportInstant(meta.fetched_at || meta.captured_at, tz);
      if (fetched) bodyParts.push(t.tr('doc.appendix.fetchedLabel', { time: `${fetched} (${tz})` }));
    }
    return {
      id,
      title: publicRef ? [publicRef, title].join(' · ') : title,
      body: bodyParts.join(' · '),
      window: windowStr,
      refs: [src.ref],
    };
  });
  return { sourceRefToEntry, appendixAItems };
}
