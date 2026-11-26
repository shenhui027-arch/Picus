import { describe, expect, it, vi } from 'vitest';
import { buildReportDoc } from './reportDoc';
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
    expect(documentXml).toContain('F6F8FB');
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
});
