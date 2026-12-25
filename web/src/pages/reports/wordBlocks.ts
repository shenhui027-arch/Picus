import { formatPercent } from '../../lib/format';
import {
  formatPercentLiteral,
  formatExportInstant,
  formatMetricValue,
  formatRelativePercent,
  formatChangeAmount,
  formatScore,
} from './format';
import { createReportTranslator, prepareDocTimelineEvents, type ReportTable } from './reportDoc';
import type {
  ActionListBlockData,
  CalloutBlockData,
  ChecklistBlockData,
  ComparisonBlockData,
  KvBlockData,
  LogExcerptBlockData,
  RankingBlockData,
  RcaCandidateItem,
  ResolvedBlock,
  ScorecardBlockData,
  StatsBlockData,
  TableBlockData,
  TextBlockData,
  TimelineBlockData,
  ValueRankingItem,
  WaterfallBlockData,
} from './types';
import { buildFrozenGenuiWordElements, formatFrozenGenuiTableForWord } from './wordFrozenBlocks';
import {
  buildPhaseTimeline,
  formatPhaseDuration,
  hasPhaseTimeline,
  isPostmortemPhase,
  resolveEventSourceKey,
  resolvePhaseEventLabel,
} from './blocks/phaseModel';
import {
  isActionItemOverdue,
  isPostmortemActionItemsTable,
  isPostmortemDisposalTable,
} from './blocks/postmortemTables';
import {
  type DocxModule,
  type DocxFileChild,
  MONO_FONT,
  INK_100,
  INK_70,
  INK_50,
  SURFACE_SUB,
  BRAND,
  OK,
  WARN,
  BAD,
  type StyledTableCellInput,
  buildStyledTable,
  inlineMarkdownRuns,
  toneHex,
} from './wordStyles';

export function formatTableBlockForWord(
  tbl: ReportTable,
  t: ReturnType<typeof createReportTranslator>,
  tz: string,
): { headers: string[]; rows: StyledTableCellInput[][]; rightAlignCols: Set<number>; colRatios?: number[]; note?: string } | null {
  const { block } = tbl;
  const { tr, lookup } = t;

  if (block.type === 'table') {
    const data = (block.data ?? {}) as TableBlockData;
    const columns = data.columns ?? [];
    const rows = data.rows ?? [];
    if (columns.length === 0 || rows.length === 0) return null;

    const isActionItems = isPostmortemActionItemsTable(block.key, columns);
    const isDisposal = isPostmortemDisposalTable(block.key, columns);

    const numericCols = new Set<number>();
    columns.forEach((col, idx) => {
      if (rows.some(row => typeof row[col.key] === 'number' || /^[-+−]?\d[\d.,]*(?:%| (?:ms|s|req\/s))?$/.test(String(row[col.key])))) {
        numericCols.add(idx);
      }
    });

    const headers = columns.map(col => {
      const pmHeader = isActionItems || isDisposal ? lookup(`pages.postmortem.columns.${col.key}`) : undefined;
      return pmHeader || col.label || lookup(`table.columns.${col.key}`) || col.key;
    });

    const formattedRows: StyledTableCellInput[][] = rows.map(row => {
      const rowStatus = typeof row.status === 'string' ? row.status.toLowerCase() : '';
      const rowSevere =
        rowStatus === 'down' || rowStatus === 'unhealthy' || rowStatus === 'fail' || rowStatus === 'bad';
      const rowWarn = rowStatus === 'degraded' || rowStatus === 'warn' || rowStatus === 'warning';

      return columns.map(col => {
        const val = row[col.key];
        const isMonoCol =
          col.key === 'device_name' ||
          col.key === 'host' ||
          col.key === 'service' ||
          col.key === 'mount' ||
          col.key === 'id';

        if (isActionItems && col.key === 'type' && (val === null || val === undefined || val === '')) {
          return { text: tr('pages.postmortem.noActionType'), color: INK_50 };
        }
        if (val === null || val === undefined || val === '') {
          return { text: '—', color: INK_50 };
        }
        if ((col.key === 'at' || (isDisposal && col.key === 'finished_at')) && (typeof val === 'number' || typeof val === 'string')) {
          return { text: formatExportInstant(val, tz) || '—' };
        }
        if (typeof val === 'number') {
          const highlight = (col.key === 'p99_seconds' || col.key === 'error_rate') && (rowSevere || rowWarn);
          const text =
            col.key === 'error_rate'
              ? formatMetricValue(val, val > 1 ? '%' : 'ratio')
              : col.key === 'p99_seconds'
                ? formatMetricValue(val, 's')
                : formatMetricValue(val);
          return {
            text,
            bold: highlight,
            color: highlight ? (rowSevere ? BAD : WARN) : INK_100,
          };
        }
        if (typeof val === 'boolean') {
          return { text: tr(val ? 'table.yes' : 'table.no'), color: val ? OK : INK_70 };
        }

        const str = formatPercentLiteral(String(val));
        const lower = str.toLowerCase();
        if (isActionItems && col.key === 'type') {
          return { text: lookup(`pages.postmortem.actionTypes.${lower}`) ?? str };
        }
        if (isActionItems && col.key === 'due') {
          const overdue = isActionItemOverdue(str, row.status, tz);
          return overdue
            ? { text: `${str} (${tr('pages.postmortem.overdue')})`, color: BAD, bold: true }
            : { text: str };
        }
        if (isDisposal && col.key === 'kind') {
          return { text: lookup(`pages.postmortem.disposalKinds.${lower}`) ?? str };
        }
        if (col.key === 'kind') {
          return { text: lookup(`kinds.${lower}`) ?? lookup(`table.values.${lower}`) ?? tr('table.values.unknown') };
        }
        if (col.key === 'template') {
          return { text: lookup(`templates.titles.${str}`) ?? str };
        }
        if (col.key === 'level') {
          return {
            text: lookup(`table.values.${lower}`) ?? tr('table.values.unknown'),
            color: toneHex(lower),
            bold: lower === 'error' || lower === 'fatal',
          };
        }
        if (col.key === 'status' || col.key === 'previous_status' || col.key === 'change' || col.key === 'severity') {
          const label =
            lookup(`table.values.${lower}`) ??
            lookup(`doc.statuses.${lower}`) ??
            lookup(`evidence.state.${lower}`) ??
            tr('table.values.unknown');
          return { text: label, color: toneHex(lower), bold: lower === 'fail' || lower === 'bad' || lower === 'critical' };
        }
        if (col.key === 'check_id') {
          return { text: lookup(`table.checks.${str}`) ?? str };
        }
        return { text: str, mono: isMonoCol };
      });
    });

    const note =
      block.truncated || (typeof data.total === 'number' && data.total > rows.length)
        ? tr('blocks.showingRows', { shown: rows.length, total: data.total ?? rows.length })
        : undefined;

    return { headers, rows: formattedRows, rightAlignCols: numericCols, note };
  }

  if (block.type === 'comparison') {
    const data = (block.data ?? {}) as ComparisonBlockData;
    const items = data.items ?? [];
    if (items.length === 0) return null;
    const headers = [
      tr('chart.table.metric'),
      tr('doc.table.before'),
      tr('doc.table.after'),
      tr('blocks.delta'),
    ];
    const formattedRows: StyledTableCellInput[][] = items.map(item => {
      const label =
        lookup(item.label_key ?? (item.label === '观测值' ? 'pages.metrics.observed' : '')) ??
        item.label ??
        '—';
      const beforeText =
        item.before.state === 'missing' || item.before.value === null || item.before.value === undefined
          ? '—'
          : formatMetricValue(item.before.value, item.before.unit, '—');
      const afterText =
        item.after.state === 'missing' || item.after.value === null || item.after.value === undefined
          ? '—'
          : formatMetricValue(item.after.value, item.after.unit, '—');
      const missingDelta = item.state === 'missing' || !Number.isFinite(item.delta) ||
        item.before.state === 'missing' || item.after.state === 'missing';
      const amount = missingDelta ? tr('blocks.unknown')
        : formatChangeAmount(item.delta!, item.after.unit || item.before.unit, tr('kpiCompare.ppUnit'));
      const deltaText = !missingDelta && Number.isFinite(item.change)
        ? formatRelativePercent(item.change!) + ' (' + amount + ')' : amount;
      return [
        { text: label },
        { text: beforeText, color: INK_70 },
        { text: afterText, bold: true },
        { text: deltaText, color: missingDelta ? INK_50 : toneHex(item.tone), bold: !missingDelta },
      ];
    });
    return {
      headers,
      rows: formattedRows,
      rightAlignCols: new Set([1, 2, 3]),
      colRatios: [34, 20, 20, 26],
    };
  }

  if (block.type === 'ranking') {
    const data = (block.data ?? {}) as RankingBlockData;
    const items = data.items ?? [];
    if (items.length === 0) return null;
    const isRca = data.verdict !== undefined || items.some(it => 'ranks' in it || 'object' in it);

    if (isRca) {
      const rcaItems = items as RcaCandidateItem[];
      const headers = [
        '#',
        tr('table.columns.object'),
        tr('table.columns.status'),
        tr('doc.appendix.colDetail'),
      ];
      const formattedRows: StyledTableCellInput[][] = rcaItems.map((item, idx) => {
        const statusKey =
          item.status === 'adopted' ? 'adopted' : item.status === 'excluded' ? 'excluded' : 'undecided';
        const statusColor = statusKey === 'adopted' ? BRAND : statusKey === 'undecided' ? WARN : INK_70;
        const cleanReason = (item.reason ?? '').replace(/\s*\[(?:E\d+|m\d+:E\d+)\]/g, '').trim();
        return [
          { text: String(idx + 1), color: INK_50 },
          { text: item.object || tr('blocks.unknown'), bold: statusKey === 'adopted', mono: true },
          { text: tr(`ranking.${statusKey}`), color: statusColor, bold: statusKey === 'adopted' },
          { text: cleanReason || '—', color: INK_70 },
        ];
      });
      return {
        headers,
        rows: formattedRows,
        rightAlignCols: new Set([0]),
        colRatios: [8, 28, 16, 48],
      };
    }

    const valItems = items as ValueRankingItem[];
    const headers = ['#', tr('table.columns.label'), tr('chart.table.value')];
    const formattedRows: StyledTableCellInput[][] = valItems.map((item, idx) => [
      { text: String(idx + 1), color: INK_50 },
      { text: item.label, mono: true },
      { text: formatMetricValue(item.value, item.unit), bold: idx === 0 },
    ]);
    return {
      headers,
      rows: formattedRows,
      rightAlignCols: new Set([0, 2]),
      colRatios: [10, 64, 26],
    };
  }

  if (block.type === 'visual_canvas' || block.type === 'compare_card' || block.type === 'what_if') {
    return formatFrozenGenuiTableForWord(tbl, t, tz, formatTableBlockForWord);
  }

  return null;
}

export function buildBlockElements(
  docx: DocxModule,
  block: ResolvedBlock,
  t: ReturnType<typeof createReportTranslator>,
  tz: string,
  contentWidthTwips: number,
): DocxFileChild[] {
  const { tr, lookup } = t;
  const out: DocxFileChild[] = [];
  const data = block.data ?? {};

  if (block.title && block.type !== 'callout') {
    out.push(
      new docx.Paragraph({
        heading: docx.HeadingLevel.HEADING_2,
        keepNext: true,
        children: [new docx.TextRun({ text: block.title })],
      }),
    );
  }

  if (block.type === 'timeline') {
    const tl = data as TimelineBlockData;
    const events = tl.events ?? [];
    if (events.length === 0) {
      out.push(new docx.Paragraph({ children: [new docx.TextRun({ text: tr('blocks.missingData'), color: INK_50 })] }));
      return out;
    }
    if (hasPhaseTimeline(events)) {
      const model = buildPhaseTimeline(events, 12);
      const phaseHeaders = model.segments.map(seg => tr(`pages.postmortem.phases.${seg.phase}`));
      const phaseCells: StyledTableCellInput[] = model.segments.map(seg => {
        if (!seg.present) {
          return { text: tr('pages.postmortem.phaseMissing'), color: INK_50 };
        }
        if (seg.durationMs !== null) {
          return { text: formatPhaseDuration(seg.durationMs, t.isEn), bold: true, color: INK_100 };
        }
        return { text: seg.firstAt !== null ? formatExportInstant(seg.firstAt, tz) || '—' : tr('pages.postmortem.phaseMissing'), color: INK_70 };
      });
      out.push(
        buildStyledTable(docx, {
          headers: phaseHeaders,
          rows: [phaseCells],
          contentWidthTwips,
        }),
      );
      if (model.nodes.length > 0) {
        const nodeRows: StyledTableCellInput[][] = model.nodes.map(ev => {
          const rawLabel = ev.label_key ? lookup(ev.label_key) ?? ev.label : ev.label;
          const eventText = resolvePhaseEventLabel(ev, rawLabel, key => tr(key));
          const phaseTag = isPostmortemPhase(ev.phase) ? `[${tr(`pages.postmortem.phases.${ev.phase}`)}] ` : '';
          const sourceText = tr(resolveEventSourceKey(ev.source));
          return [
            { text: formatExportInstant(ev.at, tz) || '—', color: INK_70 },
            { text: `${phaseTag}${eventText}`, color: INK_100 },
            { text: sourceText, color: INK_70 },
          ];
        });
        out.push(
          new docx.Paragraph({
            spacing: { before: 80, after: 0 },
            children: [],
          }),
          buildStyledTable(docx, {
            headers: [
              tr('pages.postmortem.columns.at'),
              tr('pages.postmortem.columns.event'),
              tr('pages.postmortem.columns.source'),
            ],
            rows: nodeRows,
            colRatios: [24, 58, 18],
            contentWidthTwips,
          }),
        );
      }
      if (model.omittedNodes > 0 || (tl.omitted ?? 0) > 0) {
        out.push(
          new docx.Paragraph({
            spacing: { before: 40, after: 40 },
            children: [
              new docx.TextRun({
                text: tr('timeline.omitted', { count: model.omittedNodes + (tl.omitted ?? 0) }),
                size: 17,
                color: INK_50,
              }),
            ],
          }),
        );
      }
      return out;
    }
    const fallback = tr('table.values.unknown');
    const resolved = events.map(ev => ({
      at: ev.at,
      kind: ev.kind,
      label:
        (ev.label_key ? lookup(ev.label_key) : undefined) ??
        ev.label ??
        lookup(`timeline.kinds.${ev.kind}`) ??
        fallback,
      ref: ev.ref,
    }));
    const { sameDay, date, rows } = prepareDocTimelineEvents(resolved, tz);
    if (sameDay && date) {
      out.push(
        new docx.Paragraph({
          spacing: { before: 20, after: 40 },
          children: [new docx.TextRun({ text: date, size: 17, color: INK_50 })],
        }),
      );
    }
    for (const row of rows) {
      const countTag = row.count > 1 ? ` ${tr('doc.timeline.repeatCount', { count: row.count })}` : '';
      out.push(
        new docx.Paragraph({
          spacing: { before: 20, after: 40 },
          children: [
            new docx.TextRun({ text: `${row.time}  `, size: 18, color: INK_70, bold: true }),
            new docx.TextRun({ text: `${row.label}${countTag}`, size: 19, color: INK_100 }),
          ],
        }),
      );
    }
    if ((tl.omitted ?? 0) > 0) {
      out.push(
        new docx.Paragraph({
          children: [new docx.TextRun({ text: tr('timeline.omitted', { count: tl.omitted }), size: 17, color: INK_50 })],
        }),
      );
    }
    return out;
  }

  if (block.type === 'kv') {
    const pairs = ((data as KvBlockData).pairs ?? []);
    if (pairs.length === 0) return out;
    const rows: StyledTableCellInput[][] = pairs.map(pair => {
      const label = (pair.label_key ? lookup(pair.label_key) : undefined) ?? pair.key ?? '—';
      const field = pair.field;
      let valText = '—';
      let mono = false;
      if (field && field.state !== 'missing' && field.value !== null && field.value !== undefined && field.value !== '') {
        if (field.pick === 'agreement' && typeof field.value === 'string') {
          valText = lookup(`agreement.${field.value}`) ?? field.value;
        } else if (typeof field.value === 'number') {
          valText = formatMetricValue(field.value, field.unit);
        } else {
          valText = formatPercentLiteral(String(field.value));
          mono = true;
        }
      } else if (pair.text) {
        valText = formatPercentLiteral(pair.text);
        mono = true;
      }
      return [
        { text: label, color: INK_70 },
        { text: valText, mono, color: valText === '—' ? INK_50 : INK_100 },
      ];
    });
    out.push(
      buildStyledTable(docx, {
        headers: [tr('table.columns.name'), tr('chart.table.value')],
        rows,
        colRatios: [34, 66],
        contentWidthTwips,
      }),
    );
    return out;
  }

  if (block.type === 'checklist') {
    const items = (data as ChecklistBlockData).items ?? [];
    if (items.length === 0) {
      out.push(new docx.Paragraph({ children: [new docx.TextRun({ text: tr('blocks.missingData'), color: INK_50 })] }));
      return out;
    }
    for (const item of items) {
      const result = item.result === 'pass' || item.result === 'fail' ? item.result : 'unknown';
      const refutation = block.key === 'verification';
      const badge = tr(`${refutation ? 'refutation' : 'checklist'}.${result}`);
      const text = (item.label_key ? lookup(item.label_key) : undefined) ?? item.text ?? '';
      if (!text.trim()) continue;
      out.push(
        new docx.Paragraph({
          spacing: { before: 20, after: 40 },
          children: [
            new docx.TextRun({
              text: `[${badge}] `,
              bold: true,
              size: 18,
              color: refutation ? (result === 'fail' ? WARN : INK_70) : result === 'pass' ? OK : result === 'fail' ? BAD : WARN,
            }),
            new docx.TextRun({ text: text.trim(), size: 19, color: result === 'unknown' ? INK_70 : INK_100 }),
            ...(item.refs ?? []).map(ref => new docx.TextRun({ text: ` [${ref}]`, size: 17, color: BRAND })),
          ],
        }),
      );
    }
    return out;
  }

  if (block.type === 'text') {
    const body = ((data as TextBlockData).body ?? '').trim();
    if (!body) return out;
    for (const rawLine of body.split(/\r?\n/)) {
      const line = rawLine.trim();
      if (!line) continue;
      if (line.startsWith('### ') || line.startsWith('## ') || line.startsWith('# ')) {
        const headingText = line.replace(/^#{1,3}\s+/, '').trim();
        out.push(
          new docx.Paragraph({
            heading: docx.HeadingLevel.HEADING_3,
            keepNext: true,
            children: [new docx.TextRun({ text: headingText })],
          }),
        );
      } else if (line.startsWith('- ') || line.startsWith('* ')) {
        out.push(
          new docx.Paragraph({
            bullet: { level: 0 },
            spacing: { before: 20, after: 40 },
            children: inlineMarkdownRuns(docx, line.slice(2).trim()),
          }),
        );
      } else {
        out.push(
          new docx.Paragraph({
            spacing: { before: 20, after: 60 },
            children: inlineMarkdownRuns(docx, line),
          }),
        );
      }
    }
    return out;
  }

  if (block.type === 'action_list') {
    const items = ((data as ActionListBlockData).items ?? []);
    if (items.length === 0) return out;
    for (const item of items) {
      const kind = item.kind === 'read_only' || item.kind === 'approval' ? item.kind : 'manual';
      out.push(
        new docx.Paragraph({
          spacing: { before: 20, after: 50 },
          children: [
            new docx.TextRun({
              text: `[${tr(`actions.kind.${kind}`)}] `,
              bold: true,
              size: 18,
              color: kind === 'read_only' ? OK : kind === 'approval' ? WARN : INK_70,
            }),
            new docx.TextRun({ text: item.title, size: 19, color: INK_100 }),
          ],
        }),
      );
    }
    out.push(
      new docx.Paragraph({
        spacing: { before: 20, after: 80 },
        children: [new docx.TextRun({ text: tr('actions.advisoryNotice'), size: 17, color: INK_50 })],
      }),
    );
    return out;
  }

  if (block.type === 'scorecard') {
    const sc = data as ScorecardBlockData;
    const scoreText = formatScore(sc.score, tr('scorecard.insufficient'));
    out.push(
      new docx.Paragraph({
        spacing: { before: 20, after: 60 },
        children: [
          new docx.TextRun({
            text: scoreText,
            bold: true,
            size: 28,
            color: typeof sc.score === 'number' ? (sc.score >= 85 ? OK : sc.score >= 60 ? WARN : BAD) : INK_50,
          }),
        ],
      }),
    );
    const dims = sc.dimensions ?? [];
    if (dims.length > 0) {
      out.push(
        buildStyledTable(docx, {
          headers: [tr('table.columns.category'), tr('chart.table.value')],
          rows: dims.map(d => [
            { text: lookup(`scorecard.dimensions.${d.key}`) ?? d.key },
            { text: formatPercent(d.score, 'percent') },
          ]),
          rightAlignCols: new Set([1]),
          colRatios: [65, 35],
          contentWidthTwips,
        }),
      );
    }
    return out;
  }

  if (block.type === 'waterfall') {
    const wf = data as WaterfallBlockData;
    const rows = wf.rows ?? [];
    if (rows.length === 0) {
      out.push(new docx.Paragraph({ children: [new docx.TextRun({ text: tr('blocks.missingData'), color: INK_50 })] }));
      return out;
    }
    const isRanges = wf.pick === 'ranges';
    out.push(
      buildStyledTable(docx, {
        headers: [tr('waterfall.operation'), tr('chart.table.value')],
        rows: rows.map(row => {
          const name = isRanges
            ? row.label || row.service || String(row.id ?? '')
            : [row.service, row.operation || row.label].filter(Boolean).join(' · ');
          const isBad = row.status === 'error' || row.status === 'bad';
          return [
            { text: name || '—', mono: true, color: isBad ? BAD : INK_100 },
            { text: formatMetricValue(row.duration_ms, 'ms'), color: isBad ? BAD : INK_100, bold: isBad },
          ];
        }),
        rightAlignCols: new Set([1]),
        colRatios: [76, 24],
        contentWidthTwips,
      }),
    );
    return out;
  }

  if (block.type === 'log_excerpt') {
    const le = data as LogExcerptBlockData;
    const lines = le.lines ?? [];
    if (lines.length === 0) {
      out.push(new docx.Paragraph({ children: [new docx.TextRun({ text: tr('blocks.missingData'), color: INK_50 })] }));
      return out;
    }
    for (const entry of lines) {
      const prefix = [
        entry.at !== undefined ? formatExportInstant(entry.at, tz) : '',
        entry.level ? (lookup(`table.values.${entry.level.toLowerCase()}`) ?? entry.level) : '',
        entry.service || entry.host || '',
      ]
        .filter(Boolean)
        .join(' · ');
      out.push(
        new docx.Paragraph({
          shading: { type: docx.ShadingType.CLEAR, fill: SURFACE_SUB },
          spacing: { before: 10, after: 20, line: 220 },
          children: [
            ...(prefix ? [new docx.TextRun({ text: `${prefix}  `, font: MONO_FONT, size: 16, color: INK_50 })] : []),
            new docx.TextRun({ text: entry.line ?? '', font: MONO_FONT, size: 16, color: INK_100 }),
          ],
        }),
      );
    }
    return out;
  }

  if (block.type === 'callout') {
    const c = data as CalloutBlockData;
    const color = toneHex(c.tone);
    if (block.title) {
      out.push(
        new docx.Paragraph({
          heading: docx.HeadingLevel.HEADING_3,
          keepNext: true,
          border: { left: { style: docx.BorderStyle.SINGLE, size: 18, color, space: 6 } },
          children: [new docx.TextRun({ text: block.title, color: INK_100 })],
        }),
      );
    }
    for (const pt of c.points ?? []) {
      out.push(
        new docx.Paragraph({
          bullet: { level: 0 },
          spacing: { before: 10, after: 40 },
          children: [new docx.TextRun({ text: pt, size: 19, color: INK_70 })],
        }),
      );
    }
    return out;
  }

  if (block.type === 'stats') {
    const items = ((data as StatsBlockData).items ?? []);
    if (items.length === 0) return out;
    out.push(
      buildStyledTable(docx, {
        headers: [tr('chart.table.metric'), tr('chart.table.value')],
        rows: items.map(it => [
          { text: (it.label_key ? lookup(it.label_key) : undefined) ?? it.label ?? it.pick },
          {
            text:
              it.state === 'missing' || it.value === null || it.value === undefined
                ? '—'
                : formatMetricValue(it.value, it.unit),
          },
        ]),
        rightAlignCols: new Set([1]),
        colRatios: [65, 35],
        contentWidthTwips,
      }),
    );
    return out;
  }

  if (block.type === 'visual_canvas' || block.type === 'compare_card' || block.type === 'what_if') {
    out.push(...buildFrozenGenuiWordElements(docx, block, t, tz, contentWidthTwips, formatTableBlockForWord));
    return out;
  }

  if (block.type === 'ranking') {
    const verdict = (data as RankingBlockData).verdict;
    const message = verdict === 'insufficient_evidence' ? 'pages.conclusion.insufficient_evidence' : 'blocks.missingData';
    out.push(
      new docx.Paragraph({
        spacing: { before: 20, after: 40 },
        children: [new docx.TextRun({ text: tr(message), size: 19, color: INK_50 })],
      }),
    );
    return out;
  }

  return out;
}
