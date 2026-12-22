import { formatExportInstant, formatMetricValue, formatScore, parseSafeInlineMarkdown } from './format';
import { isPostmortemPhase, resolveEventSourceKey, resolvePhaseEventLabel } from './blocks/phaseModel';
import { createReportTranslator, type ReportAppendix, type ReportSummary, type ReportTable } from './reportDoc';
import type {
  ActionListBlockData, CalloutBlockData, ChecklistBlockData, KvBlockData, LogExcerptBlockData,
  ResolvedBlock, ScorecardBlockData, StatsBlockData, TextBlockData, TimelineBlockData, WaterfallBlockData,
} from './types';
import { formatTableBlockForWord } from './wordBlocks';
import { BAD, BRAND, INK_70, OK, WARN, toneHex } from './wordStyles';
import type { Sheet } from './pptxLayout';

export type Translator = ReturnType<typeof createReportTranslator>;

export function plain(value: string) {
  return parseSafeInlineMarkdown(value).map(token => token.kind === 'link' ? token.label : token.text).join('');
}

export function references(ids?: string[]) {
  return (ids ?? []).filter(id => /^(?:(?:m\d+:)?E\d+|[A-D]-\d+)$/.test(id)).join(', ');
}

export function appendixSheet(app: ReportAppendix, { tr }: Translator): Sheet {
  const source = app.letter === 'A', evidence = app.letter === 'B';
  const window = source && app.items.some(i => i.window);
  const columns = ['colId', source ? 'colSource' : evidence ? 'colStatus' : 'colItem',
    source ? 'colMeta' : evidence ? 'colFinding' : 'colDetail'];
  if (window) columns.push('colWindow');
  return {
    dense: true,
    headers: columns.map(k => tr('doc.appendix.' + k)),
    colRatios: window ? [9, 24, 38, 29] : [9, 29, 62],
    rows: app.items.map(item => [
      { text: item.id, color: BRAND, bold: true }, { text: item.title, bold: true },
      { text: plain(item.body) || '—' }, ...(window ? [{ text: item.window || '—', color: INK_70 }] : []),
    ]),
  };
}

export function actionSheet(items: ReportSummary['recommendations'], { tr }: Translator): Sheet {
  const owner = items.some(i => i.owner), due = items.some(i => i.due);
  const fields = ['actionColIndex', 'actionColText', 'actionColKind'];
  if (owner) fields.push('actionColOwner');
  if (due) fields.push('actionColDue');
  return {
    headers: fields.map(k => tr('deck.' + k)),
    colRatios: [6, 77 - Number(owner) * 15 - Number(due) * 15, 17, ...(owner ? [15] : []), ...(due ? [15] : [])],
    rows: items.map((item, i) => [
      { text: String(i + 1), color: BRAND, bold: true }, { text: plain(item.text), bold: true },
      { text: tr('doc.summary.risk.' + item.risk), color: item.risk === 'approval' ? WARN : INK_70 },
      ...(owner ? [{ text: item.owner || '—' }] : []), ...(due ? [{ text: item.due || '—' }] : []),
    ]),
    note: tr('actions.advisoryNotice'),
  };
}

export function blockSheet(table: ReportTable, t: Translator, zone: string): Sheet | null {
  const shared = formatTableBlockForWord(table, t, zone);
  if (shared) return shared;
  const { tr, lookup } = t;
  const { block } = table;
  const data = block.data ?? {};
  const labels = [tr('chart.table.metric'), tr('chart.table.value')];

  if (block.type === 'timeline') {
    const rows = timelineRows(block, t, zone);
    return {
      headers: [tr('table.columns.at'), tr('doc.appendix.colDetail')],
      colRatios: [40, 60],
      rows: rows.map(row => [{ text: row.time, color: row.color, bold: true }, { text: row.body }]),
      note: tr('doc.figure.timezoneNote', { tz: zone }),
    };
  }
  if (block.type === 'stats' || block.type === 'kv') {
    const pairs = block.type === 'kv' ? (data as KvBlockData).pairs ?? []
      : ((data as StatsBlockData).items ?? []).map(field => ({ key: field.label || field.pick, field } as const));
    return {
      headers: labels, colRatios: [45, 55],
      rows: pairs.map(pair => [
        { text: ('label_key' in pair && pair.label_key ? lookup(pair.label_key) : '') || pair.key || '—' },
        { text: pair.field ? pair.field.state === 'missing' ? '—' : formatMetricValue(pair.field.value, pair.field.unit)
          : 'text' in pair && pair.text ? plain(pair.text) : '—', bold: true },
      ]),
    };
  }
  if (block.type === 'scorecard') {
    const score = data as ScorecardBlockData;
    return {
      headers: labels, rightAlignCols: new Set([1]),
      rows: [
        [{ text: tr('blocks.defaultTitle.scorecard') }, { text: formatScore(score.score, tr('scorecard.insufficient')), bold: true }],
        ...(score.dimensions ?? []).map(row => [
          { text: lookup('scorecard.dimensions.' + row.key) ?? row.key },
          { text: row.score == null ? '—' : formatMetricValue(row.score, '%') },
        ]),
      ],
    };
  }
  if (block.type === 'waterfall') {
    const waterfall = data as WaterfallBlockData;
    return {
      headers: [tr('waterfall.operation'), tr('chart.table.value')], rightAlignCols: new Set([1]), colRatios: [72, 28],
      rows: (waterfall.rows ?? []).map(r => [
        { text: waterfall.pick === 'ranges' ? r.label || r.service || String(r.id ?? '—')
          : [r.service, r.operation || r.label].filter(Boolean).join(' · ') || '—', color: toneHex(r.status) },
        { text: formatMetricValue(r.duration_ms, 'ms'), bold: true },
      ]),
      note: waterfall.partial ? tr('export.partialData') : undefined,
    };
  }
  if (block.type === 'checklist' || block.type === 'action_list') {
    const actions = block.type === 'action_list';
    return {
      headers: [tr(actions ? 'deck.actionColKind' : 'table.columns.status'),
        tr(actions ? 'deck.actionColText' : 'doc.appendix.colItem'), tr('blocks.reference')],
      colRatios: [20, 64, 16],
      rows: actions ? ((data as ActionListBlockData).items ?? []).map(item => [
        { text: lookup('actions.kind.' + item.kind) || tr('actions.kind.manual'), color: item.kind === 'approval' ? WARN : INK_70 },
        { text: plain(item.title) }, { text: references(item.refs) || '—', color: BRAND },
      ]) : ((data as ChecklistBlockData).items ?? []).map(item => {
        const result = item.result === 'pass' || item.result === 'fail' ? item.result : 'unknown';
        const group = block.key === 'verification' ? 'refutation.' : 'checklist.';
        return [
          { text: tr(group + result), color: result === 'pass' ? OK : result === 'fail' ? BAD : WARN, bold: true },
          { text: item.label_key ? tr(item.label_key, item.label_params, item.text || '—') : item.text || '—' },
          { text: references(item.refs) || '—', color: BRAND },
        ];
      }),
      note: actions ? tr('actions.advisoryNotice') : undefined,
    };
  }
  return null;
}

export function timelineRows(block: ResolvedBlock, { tr, lookup }: Translator, zone: string) {
  const data = (block.data ?? {}) as TimelineBlockData;
  return (data.events ?? []).map(event => {
    const raw = event.label_key ? tr(event.label_key, event.label_params, event.label || '') : event.label;
    const phase = isPostmortemPhase(event.phase) ? tr('pages.postmortem.phases.' + event.phase) : '';
    const label = phase ? resolvePhaseEventLabel(event, raw, tr)
      : raw || lookup('timeline.kinds.' + event.kind) || tr('blocks.unknown');
    const description = [phase && raw ? phase : '', label, event.source ? tr(resolveEventSourceKey(event.source)) : '']
      .filter(Boolean).join(' · ');
    const reference = event.ref && references([event.ref]);
    return {
      at: event.at, time: formatExportInstant(event.at, zone) || '—',
      description, reference, body: [description, reference].filter(Boolean).join(' · '),
      color: ['alert', 'alert_fired', 'onset'].includes(event.kind) ? BAD :
        ['recover', 'resolved'].includes(event.kind) ? OK : BRAND,
    };
  });
}

export function narrative(block: ResolvedBlock, t: Translator, zone: string): string[] {
  const data = block.data ?? {};
  if (block.type === 'text') return ((data as TextBlockData).body ?? '').split(/\r?\n/).map(s => plain(s.replace(/^#{1,3}\s+/, '')));
  if (block.type === 'callout') return ((data as CalloutBlockData).points ?? []).map(plain);
  if (block.type === 'log_excerpt') return ((data as LogExcerptBlockData).lines ?? []).map(entry => [
    entry.at === undefined ? '' : formatExportInstant(entry.at, zone),
    entry.level && (t.lookup('table.values.' + entry.level.toLowerCase()) || entry.level), entry.service || entry.host, entry.line,
  ].filter(Boolean).join('  '));
  return [];
}
