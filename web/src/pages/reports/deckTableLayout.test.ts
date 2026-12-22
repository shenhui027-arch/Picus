import { strFromU8, unzipSync } from 'fflate';
import { describe, expect, it } from 'vitest';
import { cellInset, distributePixels } from './deckTableLayout';
import { box, measure, tableParts, type Sheet } from './pptxLayout';
import { buildPptx } from './reportPptx';
import type { VersionExport } from './types';

const frame = box(48, 176, 1184, 403);
const sum = (values: number[]) => values.reduce((a, b) => a + b, 0);

describe('PowerPoint table layout', () => {
  it('fits one-line action text before distributing spare width to short status cells', () => {
    const action = '复核回放结果及下游容量，再决定是否恢复原有连接上限。';
    const [page] = tableParts({
      headers: ['编号', '行动', '类型', '负责人', '截止日'], colRatios: [6, 40, 24, 15, 15],
      rows: [[{ text: '2' }, { text: action, bold: true }, { text: '需审批' }, { text: '平台组' }, { text: '2026-12-23' }]],
    }, frame, []);
    expect(page.rows[1][1].text).toBe(action);
    expect(page.widths[1]).toBeGreaterThanOrEqual(measure(action, page.size, { bold: true }) + cellInset);
    expect(sum(page.widths)).toBe(frame.w);
  });

  it('closes every column and row boundary at whole pixels and balances the last page', () => {
    const rows = Array.from({ length: 22 }, (_, i) =>
      [{ text: 'east-2-pod-' + (i + 1), mono: true }, { text: '2026-12-17 17:53:01.345' },
        { text: '32.07%' }, { text: '支付服務正常 / Checkout' }]);
    const parts = tableParts({ headers: ['Pod', '时间', '错误率', '说明'], rows, rightAlignCols: new Set([2]) }, frame, []);
    expect(parts.length).toBeGreaterThan(2);
    const counts = parts.map(p => p.rows.length);
    expect(Math.max(...counts) - Math.min(...counts)).toBeLessThanOrEqual(1);
    for (const part of parts) {
      expect(part.widths).toEqual(parts[0].widths);
      expect(part.widths.every(Number.isInteger)).toBe(true);
      expect(part.pos.x + sum(part.widths)).toBe(frame.x + frame.w);
      expect(part.heights[0]).toBe(parts[0].heights[0]);
      expect(part.right).toEqual([false, false, true, false]);
      expect(sum(part.heights)).toBe(part.pos.h);
      expect(part.pos.h).toBeLessThanOrEqual(frame.h);
      const extra = distributePixels(frame.h - part.pos.h, part.rows.slice(1).map(() => 1));
      expect(sum(extra) + part.pos.h).toBe(frame.h);
      expect(Math.max(...extra) - Math.min(...extra)).toBeLessThanOrEqual(1);
    }
    expect(parts.flatMap(p => p.rows.slice(1))).toEqual(rows);
  });

  it('uses the complete sheet only to size a preview, and preserves all oversized rows in order', () => {
    const description = 'checkout-節點-1234567890'.repeat(155) + 'END';
    const sheet: Sheet = {
      headers: ['编号', 'UTC', '延迟', '诊断摘要'],
      rows: [
        [{ text: 'A-1' }, { text: '2026-12-17 17:53:01' }, { text: '31.97 ms' }, { text: '正常' }],
        [{ text: 'A-2' }, { text: '2026-12-17 17:53:02' }, { text: '158.25 ms' }, { text: description, bold: true }],
      ],
    };
    const [preview] = tableParts({ headers: sheet.headers, rows: sheet.rows.slice(0, 1) }, frame, [], sheet);
    expect(preview.rows.slice(1)).toEqual([sheet.rows[0]]);
    const detail = tableParts(sheet, frame, []);
    expect(detail.length).toBeGreaterThan(2);
    expect(preview.widths[3]).toBeGreaterThan(preview.widths[1]);
    expect(preview.widths[1]).toBeGreaterThan(preview.widths[2]);
    const chunks = detail.flatMap(part => {
      expect([part.size, part.widths, part.heights[0]]).toEqual([preview.size, preview.widths, preview.heights[0]]);
      expect(part.pos.h).toBeLessThanOrEqual(frame.h);
      return part.rows.slice(1).filter(row => row[0].text === 'A-2').map(row => row[3]);
    });
    expect(chunks.map(c => c.text).join('').replaceAll('\n', '')).toBe(description);
    for (const cell of chunks) {
      expect(cell.bold).toBe(true);
      for (const line of cell.text.split('\n')) expect(measure(line, preview.size, cell) + cellInset).toBeLessThanOrEqual(preview.widths[3]);
    }
  });

  it('repeats the identifier on each horizontal continuation and defers its oversized heading once', () => {
    const title = '觀察窗口-'.repeat(120);
    const headers = [title, ...Array.from({ length: 13 }, (_, i) => 'Metric ' + i)];
    const overflow: string[] = [];
    const parts = tableParts({ headers, rows: [headers.map((_, i) => ({ text: 'value-' + i }))] }, frame, overflow);
    expect(parts.length).toBeGreaterThan(1);
    expect(overflow).toEqual(['#1  ' + title]);
    for (const part of parts) {
      expect(part.rows[0][0].text).toBe('#1');
      expect(part.rows[1][0].text).toBe('value-0');
      expect(part.widths[0]).toBe(parts[0].widths[0]);
    }
    expect(parts.flatMap(p => p.rows[0].slice(1).map(c => c.text))).toEqual(headers.slice(1));
  });

  it('uses the same baselines and row page breaks across horizontal panels of a wide table', () => {
    const headers = ['Key', ...Array.from({ length: 11 }, (_, i) => 'Measure ' + i)];
    const rows = Array.from({ length: 14 }, (_, r) => headers.map((_, c) =>
      ({ text: !c ? 'id-' + r : c === 3 && r % 4 === 2 ? '长字段压测'.repeat(23) : r + '/' + c })));
    const parts = tableParts({ headers, rows }, frame, []);
    const panels = parts.filter(p => p.rows[1][0].text === 'id-0').length;
    expect(panels).toBeGreaterThan(1);
    expect(parts.length).toBeGreaterThan(panels);
    for (let i = 0; i < parts.length; i += panels) {
      const key = (p: typeof parts[number]) => p.rows.map(row => row[0].text);
      for (const part of parts.slice(i, i + panels)) {
        expect(key(part)).toEqual(key(parts[i]));
        expect(part.heights).toEqual(parts[i].heights);
        expect(part.widths[0]).toBe(parts[i].widths[0]);
      }
    }
  });

  it('prints a long key-only continuation only once across all horizontal panels', () => {
    const headers = Array.from({ length: 12 }, (_, i) => 'Column ' + i);
    const key = '业务记录说明'.repeat(88);
    const row = headers.map((_, i) => ({ text: i ? 'x' + i : key }));
    const parts = tableParts({ headers, rows: [row] }, { ...frame, h: 400 }, []);
    const first = parts[0].rows[1][0].text;
    const rest = parts.filter(p => p.rows[1][0].text !== first);
    expect(rest.length).toBeGreaterThan(0);
    expect([first, ...rest.map(p => p.rows[1][0].text)].join('').replaceAll('\n', '')).toBe(key);
    expect(parts.flatMap(p => p.rows[1].slice(1).map(c => c.text).filter(Boolean))).toEqual(row.slice(1).map(c => c.text));
  });

  it('retains each 302-character ID in its own native cell in the preview and appendix', async () => {
    const id = 'long-id-' + 'aX00123'.repeat(42);
    const columns = Array.from({ length: 11 }, (_, i) => ({ key: 'col' + i, label: '欄位 ' + (i + 1) }));
    const rows = Array.from({ length: 7 }, (_, i) => Object.fromEntries(columns.map(({ key }, j) =>
      [key, i === 3 && j === 2 ? id : 'item-' + i + '-' + j])));
    const at = '2026-12-17T09:46:00Z';
    const report: VersionExport = {
      id: 73, version: 4, status: 'done', language: 'zh-TW', exported_at: at, timezone: 'UTC',
      snapshot: {
        timezone: 'Asia/Taipei', header: { title: '交易核對', generated_at: at, summary: '核查明細' }, sources: [],
        blocks: [{ type: 'table', key: 'data', width: 'full', state: 'ok', title: '交易', data: { columns, rows } }],
      },
    };
    const { blob } = await buildPptx(null, report, 'UTC', report.language);
    const slides = Object.entries(unzipSync(new Uint8Array(await blob.arrayBuffer())))
      .filter(([name]) => /^ppt\/slides\/slide\d+\.xml$/.test(name));
    const frames = slides.flatMap(([, bytes]) => Array.from(strFromU8(bytes).matchAll(/<p:graphicFrame>.*?<\/p:graphicFrame>/gs),
      ([xml]) => xml)).filter(xml => xml.includes('<a:tbl>') && xml.includes('item-'));
    const fixed = new Set<string>();
    const cells = frames.flatMap(xml => {
      const widths = Array.from(xml.matchAll(/<a:gridCol w="(\d+)"/g), ([, w]) => Number(w));
      expect(sum(widths)).toBe(Number(xml.match(/<a:ext cx="(\d+)"/)?.[1]));
      fixed.add([widths[0], xml.match(/<a:tr h="(\d+)"/)?.[1], xml.match(/<a:rPr [^>]*sz="(\d+)"/)?.[1]].join('/'));
      return Array.from(xml.matchAll(/<a:tc>.*?<\/a:tc>/gs), ([cell]) =>
        Array.from(cell.matchAll(/<a:t>(.*?)<\/a:t>/gs), ([, text]) => text).join(''));
    });
    expect(fixed.size).toBe(1);
    expect(cells.filter(value => value.includes('aX00123'))).toEqual([id, id]);
    expect(new Set(cells.filter(value => value.startsWith('item-')))).toEqual(
      new Set(rows.flatMap(row => Object.values(row)).filter(value => value !== id)));
  });
});
