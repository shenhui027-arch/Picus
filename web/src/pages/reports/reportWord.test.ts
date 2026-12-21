import { REPORT_PALETTE } from './layoutTokens';
import { describe, expect, it, vi } from 'vitest';
import { buildReportDoc, buildVersionExportDoc, createReportTranslator } from './reportDoc';
import { buildReportDocx, readPngDimensions } from './reportWord';
import type { PageSnapshot } from './types';

vi.mock('../../i18n', async () => ({
  default: (await import('i18next')).createInstance(),
}));

// Valid 1x1 transparent PNG (IHDR width=1, height=1).
const TINY_PNG_BYTES = new Uint8Array([
  0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
  0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
  0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
  0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
  0x89, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x44, 0x41,
  0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
  0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
  0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
  0x42, 0x60, 0x82,
]);

async function inflateRaw(compressed: Uint8Array): Promise<Uint8Array> {
  const copy = new Uint8Array(compressed.byteLength);
  copy.set(compressed);
  const stream = new Blob([copy]).stream().pipeThrough(new DecompressionStream('deflate-raw'));
  const buf = await new Response(stream).arrayBuffer();
  return new Uint8Array(buf);
}

/** Minimal ZIP reader using Web APIs so tests work in jsdom/vitest without Node builtins. */
async function unpackDocxEntries(blob: Blob): Promise<Map<string, Uint8Array>> {
  const bytes = new Uint8Array(await blob.arrayBuffer());
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const decoder = new TextDecoder();

  let eocdOffset = -1;
  for (let i = bytes.length - 22; i >= Math.max(0, bytes.length - 65558); i -= 1) {
    if (view.getUint32(i, true) === 0x06054b50) {
      eocdOffset = i;
      break;
    }
  }
  if (eocdOffset < 0) {
    throw new Error('Invalid zip: EOCD not found');
  }

  const totalEntries = view.getUint16(eocdOffset + 10, true);
  const centralDirOffset = view.getUint32(eocdOffset + 16, true);
  const entries = new Map<string, Uint8Array>();

  let offset = centralDirOffset;
  for (let idx = 0; idx < totalEntries; idx += 1) {
    if (view.getUint32(offset, true) !== 0x02014b50) {
      throw new Error('Invalid zip central directory header');
    }
    const method = view.getUint16(offset + 10, true);
    const compressedSize = view.getUint32(offset + 20, true);
    const nameLen = view.getUint16(offset + 28, true);
    const extraLen = view.getUint16(offset + 30, true);
    const commentLen = view.getUint16(offset + 32, true);
    const localHeaderOffset = view.getUint32(offset + 42, true);
    const name = decoder.decode(bytes.subarray(offset + 46, offset + 46 + nameLen));

    const localNameLen = view.getUint16(localHeaderOffset + 26, true);
    const localExtraLen = view.getUint16(localHeaderOffset + 28, true);
    const dataStart = localHeaderOffset + 30 + localNameLen + localExtraLen;
    const rawSlice = bytes.subarray(dataStart, dataStart + compressedSize);

    if (method === 0) {
      entries.set(name, new Uint8Array(rawSlice));
    } else if (method === 8) {
      entries.set(name, await inflateRaw(rawSlice));
    } else {
      throw new Error(`Unsupported zip compression method: ${method}`);
    }

    offset += 46 + nameLen + extraLen + commentLen;
  }

  return entries;
}

function makeMinimalSnapshot(language: 'zh-CN' | 'en'): PageSnapshot {
  const t0 = Date.parse('2026-11-25T13:45:00Z');
  const t1 = Date.parse('2026-11-25T13:55:00Z');
  const isEn = language === 'en';
  return {
    timezone: isEn ? 'UTC' : 'Asia/Shanghai',
    header: {
      title: isEn
        ? 'checkout P99 latency spiked to 7.8 s due to mysql RTT'
        : 'haproxy 到 mysql 往返延迟升高拖慢 ruoyi',
      summary: isEn
        ? 'checkout P99 reached 7.8 s while error rate remained 0%.'
        : 'ruoyi 的 P99 延迟升至 7.8 s，超出阈值 2 s。',
      verdict: 'root_cause',
      points: [
        isEn ? 'P99 peaked at 7.8 s [E1]' : 'P99 峰值达到 7.8 s [E1]',
      ],
      ...({
        status: isEn ? 'confirmed' : 'awaiting_review',
        object: isEn ? 'checkout' : 'ruoyi',
        impact: isEn ? '1 service · P99 3.9x threshold · 8 min' : '1 个服务 · P99 超阈值 3.9 倍 · 8 分钟',
        recommendations: [
          {
            text: isEn ? 'Remove netem rule on node-2' : '清理 node-2 上的 netem 规则',
            kind: 'approval',
            owner: 'oncall',
          },
        ],
        period: { start: '2026-11-25T13:48:00Z', end: '2026-11-25T13:56:00Z' },
        report_no: 'INC-84',
        generated_by: 'Picus',
        generated_at: '2026-11-25T15:11:00Z',
        classification: 'internal',
      } as Record<string, unknown>),
    },
    sources: [
      {
        ref: 'E1',
        kind: 'query_promql',
        min_role: 'viewer',
        ...({
          meta: {
            title: isEn ? 'checkout P99 latency' : 'ruoyi P99 延迟',
            datasource: 'prometheus',
            query: 'histogram_quantile(0.99, rate(http_duration_bucket[5m]))',
            window_start: '2026-11-25T13:45:00Z',
            window_end: '2026-11-25T13:55:00Z',
            step_seconds: 30,
            samples: 20,
          },
        } as Record<string, unknown>),
      },
    ],
    blocks: [
      {
        type: 'stats',
        key: 'metrics',
        width: 'full',
        state: 'ok',
        data: {
          items: [
            { label: isEn ? 'P99 Peak' : 'P99 峰值', ref: 'E1', pick: 'metric_peak', value: 7.8, unit: 's', state: 'ok' },
            { label: isEn ? 'Threshold' : '告警阈值', ref: 'E1', pick: 'metric_threshold', value: 2, unit: 's', state: 'ok' },
          ],
        },
      },
      {
        type: 'chart',
        key: 'signals',
        title: isEn ? 'P99 Trend' : 'P99 延迟趋势',
        width: 'full',
        state: 'ok',
        refs: ['E1'],
        ...({
          takeaway: isEn ? 'checkout P99 spiked to 7.8 s at 13:48' : 'ruoyi P99 在 21:48 跳升至 7.8 s',
        } as Record<string, unknown>),
        data: {
          kind: 'line',
          unit: 's',
          series: [
            {
              label: 'P99',
              unit: 's',
              points: [
                [t0, 0.2],
                [t0 + 180_000, 7.8],
                [t1, 0.25],
              ],
            },
          ],
        },
      },
      {
        type: 'table',
        key: 'services',
        title: isEn ? 'Affected services' : '受影响服务明细',
        width: 'full',
        state: 'ok',
        refs: ['E1'],
        ...({
          takeaway: isEn ? '1 of 2 services degraded' : '2 个服务中 1 个出现降级',
        } as Record<string, unknown>),
        data: {
          columns: [{ key: 'service' }, { key: 'status' }, { key: 'p99_seconds' }],
          rows: [
            { service: 'ruoyi', status: 'degraded', p99_seconds: 7.8 },
            { service: 'auth', status: 'healthy', p99_seconds: 0.12 },
          ],
        },
      },
      {
        type: 'text',
        key: 'notes',
        title: isEn ? 'Analysis notes' : '分析补充',
        width: 'full',
        state: 'ok',
        data: {
          body: isEn ? '### Root cause detail\n- Verified via trace' : '### 根因补充\n- 已通过调用链核实',
        },
      },
    ],
  };
}

describe('reportWord', () => {
  it('parses valid PNG IHDR dimensions and rejects invalid buffers', () => {
    expect(readPngDimensions(TINY_PNG_BYTES)).toEqual({ width: 1, height: 1 });
    expect(readPngDimensions(new Uint8Array([1, 2, 3]))).toBeNull();
    expect(readPngDimensions(new Uint8Array(24))).toBeNull();
  });

  it('builds a .docx with title, TOC field, Heading1-3 styles, captions, table styling, embedded PNG, and headers/footers', async () => {
    const doc = buildReportDoc(makeMinimalSnapshot('zh-CN'), 'general-analysis', 'zh-CN', 'Asia/Shanghai');
    const renderCalls: { id: string; widthPx: number }[] = [];

    const blob = await buildReportDocx(doc, {
      language: 'zh-CN',
      timezone: 'Asia/Shanghai',
      renderFigure: async (figureId, widthPx) => {
        renderCalls.push({ id: figureId, widthPx });
        return new Blob([TINY_PNG_BYTES], { type: 'image/png' });
      },
    });

    expect(renderCalls).toHaveLength(1);
    expect(renderCalls[0].id).toBe('signals');
    expect(renderCalls[0].widthPx).toBeGreaterThanOrEqual(1800);

    const entries = await unpackDocxEntries(blob);
    const decoder = new TextDecoder();

    const documentXml = decoder.decode(entries.get('word/document.xml'));
    const settingsXml = decoder.decode(entries.get('word/settings.xml'));
    const stylesXml = decoder.decode(entries.get('word/styles.xml'));

    // Cover, summary, headings, TOC, figure + table captions, appendix
    expect(documentXml).toContain(doc.cover.title);
    expect(documentXml).toContain('执行摘要');
    expect(documentXml).toContain('Heading1');
    expect(documentXml).toContain('Heading2');
    expect(documentXml).toContain('Heading3');
    expect(documentXml).toContain('TOC');
    expect(documentXml).toContain('1-3');
    expect(documentXml).toContain('图 1');
    expect(documentXml).toContain('7.8 s');
    expect(documentXml).toContain('表 1');
    expect(documentXml).toContain('附录 A');

    // Embedded PNG figure & table styling (header fill + right-aligned numbers)
    expect(documentXml).toContain('<w:drawing>');
    expect(documentXml).toContain('w:fill="' + REPORT_PALETTE.panel2.slice(1).toUpperCase() + '"');
    expect(documentXml).toContain('w:val="right"');
    expect(entries.has('word/media/image1.png')).toBe(true);

    // System fonts only, updateFields enabled
    expect(stylesXml).toContain('Calibri');
    expect(stylesXml).toContain('等线');
    expect(stylesXml).toContain('Microsoft YaHei');
    expect(settingsXml).toContain('updateFields');

    // Running header (title) and footer (classification + page numbers)
    const headerTexts = [...entries.entries()]
      .filter(([name]) => /^word\/header\d*\.xml$/.test(name))
      .map(([, data]) => decoder.decode(data))
      .join('\n');
    const footerTexts = [...entries.entries()]
      .filter(([name]) => /^word\/footer\d*\.xml$/.test(name))
      .map(([, data]) => decoder.decode(data))
      .join('\n');

    // The running header carries a shortened title.
    expect(headerTexts).toContain('haproxy 到 mysql 往返延迟升');
    expect(footerTexts).toContain('内部');
    expect(footerTexts).toContain('PAGE');
    expect(footerTexts).toContain('NUMPAGES');
  });

  it('keeps the report choice and the cited refutation visible without attributing a completed run to a reviewer', async () => {
    const doc = buildReportDoc({
      header: { title: 'Checkout', verdict: 'root_cause', confirmed_by: 'Old reviewer', ...{ status: 'done' } },
      sources: [],
      blocks: [
        { key: 'candidates', type: 'ranking', width: 'full', state: 'ok',
          data: { verdict: 'candidates', items: [{ object: 'pool', status: 'adopted' }] } },
        { key: 'verification', type: 'checklist', width: 'full', state: 'ok',
          data: { items: [{ text: 'Checked cache', result: 'fail', refs: ['E7'] }] } },
      ],
    }, 'rca-investigation', 'zh-CN', 'UTC');
    const blob = await buildReportDocx(doc, { language: 'zh-CN', timezone: 'UTC', renderFigure: async () => null });
    const xml = new TextDecoder().decode((await unpackDocxEntries(blob)).get('word/document.xml'));
    for (const label of ['调查已完成', '未经人工确认', '报告采纳', '已推翻', '[E7]']) expect(xml).toContain(label);
    expect(xml).not.toContain('Old reviewer');
  });

  it('prints the series table under a time-series figure, as the A4 view does', async () => {
    const doc = buildReportDoc(makeMinimalSnapshot('zh-CN'), 'general-analysis', 'zh-CN', 'Asia/Shanghai');
    const blob = await buildReportDocx(doc, {
      language: 'zh-CN',
      timezone: 'Asia/Shanghai',
      renderFigure: async () => ({
        png: new Blob([TINY_PNG_BYTES], { type: 'image/png' }),
        legend: [{ name: 'haproxy → mysql', last: '165 ms', peak: '3.42 s', avg: '1.22 s' }],
      }),
    });
    const documentXml = new TextDecoder().decode((await unpackDocxEntries(blob)).get('word/document.xml'));
    for (const text of ['序列', '当前', '峰值', '均值', '165 ms', '3.42 s', '1.22 s']) {
      expect(documentXml).toContain(text);
    }
  });

  it.each(['en', 'zh-CN', 'zh-TW'])('keeps native Word rows for unavailable figures with visible measurements only (%s)', async language => {
    const start = Date.parse('2026-12-10T00:00:15Z');
    const snapshot: PageSnapshot = {
      timezone: 'Asia/Taipei', header: { title: 'Checkout' },
      sources: [{ ref: 'E7', kind: 'query_promql', min_role: 'viewer', meta: { query: 'PRIVATE_QUERY' } }],
      blocks: [
        { type: 'chart', key: 'regular', width: 'full', state: 'ok', refs: ['E7'], data: {
          kind: 'line', unit: 'ms', explore_url: 'PRIVATE_URL', query: 'PRIVATE_QUERY', series: [
            { label: 'P99', labels: { host: 'PRIVATE_HOST' }, points: [[start, 380], [start + 60000, 158]] },
          ],
        } },
        { type: 'chart', key: 'bars', width: 'full', state: 'ok', refs: ['E7'], data: {
          kind: 'bar', unit: 'req/s', categories: [{ label: 'East', value: 85.75 }, { label: 'West', value: 56.125, key: 'PRIVATE_KEY' }],
        } },
        { type: 'chart', key: 'sparse', width: 'full', state: 'ok', truncated: true, data: {
          kind: 'area', series: [{ label: 'P95', unit: 'ms', points: [[start, 0], [start + 18125, null], [start + 190000, 41.9]] }],
        } },
        { type: 'sparkline', key: 'ordinal', width: 'full', state: 'ok', data: {
          time_x: false, series: [{ label: 'Ratio', unit: 'ratio', points: [[0, 0.3207], [1, 0]] }],
        } },
        { type: 'chart', key: 'missing', width: 'full', state: 'missing', data: {
          kind: 'bar', categories: [{ label: 'PRIVATE_HISTORICAL', value: 899 }] },
        },
      ],
    };
    const doc = buildVersionExportDoc({ id: 7, version: 2, language, status: 'published', snapshot, partial: true,
      timezone: 'America/Los_Angeles', exported_at: '2026-12-10T00:06:15Z' }, language, undefined, 'UTC', 'docx');
    const blob = await buildReportDocx(doc, {
      language, timezone: 'America/Los_Angeles',
      renderFigure: async key => {
        if (key === 'bars') throw new Error('PRIVATE_TOOL_ARGUMENTS');
        if (key === 'sparse') return {
          png: new Blob(['PRIVATE_NOT_AN_IMAGE']),
          legend: [{ name: 'PRIVATE_LEGEND', last: '999', peak: '999', avg: '999' }],
        };
        return null;
      },
    });
    const entries = await unpackDocxEntries(blob);
    const xml = new TextDecoder().decode(entries.get('word/document.xml'));
    const { tr } = createReportTranslator(language);
    const rows = [...xml.matchAll(/<w:tr\b[^>]*>([\s\S]*?)<\/w:tr>/g)].map(row =>
      [...row[1].matchAll(/<w:t\b[^>]*>([^<]*)<\/w:t>/g)].map(cell => cell[1]));
    expect(rows).toContainEqual(['P99', '2026-12-10 08:01:15', '158 ms']);
    expect(rows).toContainEqual(['West', '56.125 req/s']);
    expect(rows).toContainEqual(['P95', '2026-12-10 08:00:33.125', tr('blocks.missingShort')]);
    expect(rows).toContainEqual(['P95', '2026-12-10 08:00:15', '0 ms']);
    expect(rows).toContainEqual(['P95', '2026-12-10 08:03:25', '41.9 ms']);
    expect(rows).toContainEqual(['Ratio', '1', '32.07%']);
    expect(rows).toContainEqual(['Ratio', '2', '0.00%']);
    for (const key of ['export.imageMissing', 'blocks.truncated', 'export.partialData', 'blocks.missingData']) expect(xml).toContain(tr(key));
    expect(xml.match(/PRIVATE_\w+|America\/Los_Angeles/g)).toBeNull();
    expect(rows.flat().some(cell => cell.includes('1970-01-01'))).toBe(false);
    expect([...entries.keys()].some(key => key.startsWith('word/media/'))).toBe(false);
  });

  it('uses the active chart dimensions and omits private fields from non-native figure tables', async () => {
    const raw = [
      { kind: 'stacked_bar', categories: [{ label: 'Checkout', series: 'APAC', value: 10.25, unit: 'req/s' }] },
      { kind: 'donut', slices: [{ label: 'Payment', value: 3.25 }, { key: 'PRIVATE_LOOKUP_KEY', value: 6.75 }] },
      { kind: 'sankey', links: [{ from: 'Gateway', to: 'Inventory', value: 7.125, raw: 'PRIVATE_LINK' }] },
      { kind: 'heatmap', time_x: true, points: [{ x: Date.parse('2026-12-10T00:00:17Z'), y: '50–100', value: 8 }] },
      { kind: 'scatter', unit: 'ms', points: [{ label: 'Batch', x: 2.25, y: 9.125 }] },
      { kind: 'gauge', unit: 'ratio', field: { state: 'ok', value: 0.0375, original_value: 'PRIVATE_ORIGINAL' },
        threshold: { state: 'ok', value: 0.01 }, categories: [{ label: 'PRIVATE_UNUSED', value: 2 }] },
    ];
    const doc = buildReportDoc({
      header: { title: 'Review' }, sources: [], timezone: 'UTC',
      blocks: raw.map((data, i) => ({ key: 'chart-' + i, type: 'chart', state: 'ok', width: 'full', data })),
    }, 'general-analysis', 'en', 'UTC');
    const blob = await buildReportDocx(doc, { language: 'en', renderFigure: async () => null });
    const xml = new TextDecoder().decode((await unpackDocxEntries(blob)).get('word/document.xml'));
    const tables = [...xml.matchAll(/<w:tbl>([\s\S]*?)<\/w:tbl>/g)].map(match => match[1]).join('');
    const cells = [...tables.matchAll(/<w:t\b[^>]*>([^<]*)<\/w:t>/g)].map(match => match[1]);
    for (const text of ['Checkout', 'APAC', '10.25 req/s', 'Payment', '3.25', '6.75', 'Gateway', 'Inventory', '7.125',
      '2026-12-10 00:00:17', '50–100', '8', 'Batch', '2.25', '9.125 ms', '3.75%', '1.00%']) expect(cells, text).toContain(text);
    expect(xml.match(/PRIVATE_\w+/g)).toBeNull();
  });

  it('produces English .docx cleanly without Chinese text when renderFigure returns null', async () => {
    const doc = buildReportDoc(makeMinimalSnapshot('en'), 'general-analysis', 'en', 'UTC');
    const blob = await buildReportDocx(doc, {
      language: 'en',
      timezone: 'UTC',
      renderFigure: async () => null,
    });

    const entries = await unpackDocxEntries(blob);
    const documentXml = new TextDecoder().decode(entries.get('word/document.xml'));

    expect(documentXml).toContain('Executive summary');
    expect(documentXml).toContain('Contents');
    expect(documentXml).toContain('TOC');
    expect(documentXml).toContain('Figure 1');
    expect(documentXml).toContain('Table 1');
    expect(documentXml).toContain('Appendix A');
    // Only visible text matters; the East Asian font name (\u7b49\u7ebf) legitimately appears in run properties.
    const visibleText = [...documentXml.matchAll(/<w:t[^>]*>([^<]*)<\/w:t>/g)].map(m => m[1]).join('');
    expect(visibleText).not.toMatch(/[\u4e00-\u9fff]/);
    expect([...entries.keys()].some(k => k.startsWith('word/media/'))).toBe(false);
  });

  it.each([
    ['zh-CN', '参考拓扑（发布时）', '非故障现场', '采集时间'],
    ['zh-TW', '參考拓撲（釋出時）', '非故障現場', '採集時間'],
    ['en', 'Reference topology (at publication)', 'does not depict the incident', 'Captured'],
  ])('renders the reference topology title, note and capture time in Word for %s', async (language, title, note, captured) => {
    const ref = 'topology:incident-7';
    const snapshot: PageSnapshot = {
      header: { title: 'Checkout report' },
      sources: [{
        ref, kind: 'topology', min_role: 'viewer',
        meta: { kind: 'reference', captured_at: '2026-11-26T15:11:05.123456789Z' },
      }],
      blocks: [{
        key: 'topology', type: 'topology', title: 'Incident topology', width: 'full', state: 'ok', refs: [ref],
        data: {
          nodes: [{ id: '1', name: 'checkout' }, { id: '2', name: 'database' }],
          edges: [{ from: '1', to: '2', relation: 'calls' }],
        },
      }],
    };
    const doc = buildReportDoc(snapshot, 'rca-investigation', language, 'UTC');
    const blob = await buildReportDocx(doc, { language, timezone: 'UTC', renderFigure: async () => null });
    const entries = await unpackDocxEntries(blob);
    const xml = new TextDecoder().decode(entries.get('word/document.xml'));

    expect(xml).toContain(title);
    expect(xml).toContain(note);
    expect(xml).toContain(`${captured} 2026-11-26 15:11 (UTC)`);
    expect(xml).not.toContain('Incident topology');
  });

  it('exports the same neutral threshold decisions as the report document', async () => {
    const snapshot: PageSnapshot = {
      header: { title: 'Checkout latency', points: ['Measured latency [E2] [m1:E5]'] },
      sources: [],
      blocks: [{
        key: 'metrics', type: 'stats', width: 'full', state: 'ok',
        data: { items: [
          { label: 'Legacy peak', ref: 'old', pick: 'metric_peak', value: 7.8, unit: 's', state: 'ok' },
          { label: 'Legacy threshold', ref: 'old', pick: 'metric_threshold', value: 2, unit: 's', state: 'ok' },
          {
            label: 'Resolved peak', ref: 'new', pick: 'metric_peak', value: 9.2, unit: 's', state: 'ok',
            compare: { kind: 'threshold', ref: 'new', value: 3, unit: 's', delta: 6.2, direction: 'up', tone: 'info' },
          },
        ] },
      }],
    };
    const doc = buildReportDoc(snapshot, 'rca-investigation', 'en', 'UTC');
    const blob = await buildReportDocx(doc, { language: 'en', timezone: 'UTC', renderFigure: async () => null });
    const entries = await unpackDocxEntries(blob);
    const xml = new TextDecoder().decode(entries.get('word/document.xml'));
    expect(xml).toContain('Legacy threshold');
    expect(xml).toContain('E2, m1:E5');
    expect(xml).toContain('No recommendations provided');
    expect(xml).not.toContain('No action required');
    const peakRun = (value: string) => [...xml.matchAll(/<w:r>.*?<\/w:r>/g)].find(([run]) => run.includes('>' + value + '</w:t>'))?.[0];
    const neutral = 'w:val="' + REPORT_PALETTE.text.slice(1).toUpperCase() + '"';
    expect(peakRun('7.8 s')).toContain(neutral);
    expect(peakRun('9.2 s')).toContain(neutral);
  });

  it('exports postmortem phase bar, key nodes, action item labels, disposal kinds, missing timing copy and draft footer on every Word page', async () => {
    const t0 = Date.parse('2026-11-25T13:45:00Z');
    const pmSnap: PageSnapshot = {
      timezone: 'Asia/Shanghai',
      header: {
        title: '账务主库连接池阻塞复盘',
        summary: '连接池耗尽造成交易网关 P99 升至 3.42 s。',
        review: 'draft',
        footer_key: 'doc.cover.postmortemDraft',
        ...({
          status: 'draft',
          object: '交易网关',
          report_no: 'PM-18',
          generated_at: '2026-11-25T15:00:00Z',
        } as Record<string, unknown>),
      },
      sources: [{ ref: 'postmortem:18', kind: 'postmortem', min_role: 'viewer', source_id: 18 }],
      blocks: [
        {
          type: 'stats',
          key: 'metrics',
          width: 'one-third',
          state: 'ok',
          data: {
            items: [
              { label_key: 'pages.postmortem.duration', ref: 'postmortem:18', pick: 'duration_seconds', value: 600, unit: 's', state: 'ok' },
              { label_key: 'pages.postmortem.detect', ref: 'postmortem:18', pick: 'detect_seconds', value: null, unit: 's', state: 'missing' },
              { label_key: 'pages.postmortem.episodeRecover', ref: 'postmortem:18', pick: 'recover_seconds', value: 300, unit: 's', state: 'ok' },
            ],
          },
        },
        {
          type: 'kv', key: 'impact', width: 'one-third', state: 'ok',
          data: { pairs: [
            { label_key: 'pages.postmortem.episodeNumber', field: { ref: 'postmortem:18', pick: 'episode_number', value: 2, state: 'ok' } },
            { label_key: 'pages.postmortem.episodeCount', field: { ref: 'postmortem:18', pick: 'episode_count', value: 2, state: 'ok' } },
            { label_key: 'pages.postmortem.incidentSpan', field: { ref: 'postmortem:18', pick: 'incident_span_seconds', value: 2700, unit: 's', state: 'ok' } },
          ] },
        },
        {
          type: 'timeline',
          key: 'timeline',
          width: 'full',
          state: 'ok',
          data: {
            events: [
              { at: t0, kind: 'onset', phase: 'onset', source: 'alert', label: '慢查跃升' },
              { at: t0 + 180_000, kind: 'alert', phase: 'detect', source: 'alert', label: '告警触发' },
              { at: t0 + 360_000, kind: 'note', phase: 'mitigate', source: '', label: '人工切换流量' },
              { at: t0 + 600_000, kind: 'recovery', phase: 'recover', source: 'system', label: '延迟恢复' },
            ],
          },
        },
        {
          type: 'table',
          key: 'disposal',
          title_key: 'pages.postmortem.disposal',
          width: 'full',
          state: 'ok',
          data: {
            columns: [{ key: 'at' }, { key: 'kind' }, { key: 'title' }, { key: 'object' }, { key: 'status' }, { key: 'finished_at' }],
            rows: [{ at: t0 + 300_000, kind: 'approval', title: '释放空闲连接', object: '账务主库', status: 'succeeded', finished_at: t0 + 420_000 }],
          },
        },
        {
          type: 'table',
          key: 'action_items',
          title_key: 'pages.postmortem.actionItems',
          width: 'full',
          state: 'ok',
          data: {
            columns: [{ key: 'text' }, { key: 'type' }, { key: 'owner' }, { key: 'due' }, { key: 'status' }],
            rows: [{ text: '隔离离线任务连接池', type: '', owner: '平台运维', due: '2026-11-10', status: 'open' }],
          },
        },
      ],
    };

    const doc = buildReportDoc(pmSnap, 'incident-postmortem', 'zh-CN', 'Asia/Shanghai');
    const blob = await buildReportDocx(doc, {
      language: 'zh-CN',
      timezone: 'Asia/Shanghai',
      renderFigure: async () => null,
    });

    const entries = await unpackDocxEntries(blob);
    const decoder = new TextDecoder();
    const documentXml = decoder.decode(entries.get('word/document.xml'));
    const footerXmls = [...entries.entries()]
      .filter(([name]) => /^word\/footer\d*\.xml$/.test(name))
      .map(([, data]) => decoder.decode(data));

    expect(footerXmls.length).toBeGreaterThanOrEqual(2);
    for (const xml of footerXmls) {
      expect(xml).toContain('复盘草稿，待人工确认');
      expect(xml).toContain('PM-18');
    }

    expect(documentXml).toContain('草稿');
    expect(documentXml).toContain('缺少可靠的时间点');
    expect(documentXml).toContain('本轮恢复用时');
    expect(documentXml).toContain('>5 分钟</w:t>');
    expect(documentXml).toContain('发生轮数');
    expect(documentXml).toContain('首次告警至最终恢复');
    expect(documentXml).toContain('>45 分钟</w:t>');
    expect(documentXml).toContain('缺失');
    expect(documentXml).toContain('补充记录');
    expect(documentXml).toContain('审批动作');
    expect(documentXml).toContain('未分类');
    expect(documentXml).toContain('已逾期');
  });
});
