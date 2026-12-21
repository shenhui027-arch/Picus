import * as docx from 'docx';
import { strFromU8, unzipSync } from 'fflate';
import { expect, it } from 'vitest';
import { createReportTranslator } from './reportDoc';
import { wordFigureFallback } from './wordFigureTable';

it('keeps the original category, series and point order in Word fallback tables for editable PowerPoint shapes', async () => {
  const t = createReportTranslator('en');
  const category = [
    { label: 'west', series: 'read', value: 24 }, { label: 'west', series: 'write', value: 0 },
    { label: 'east', series: 'read', value: 30 }, { label: 'east', series: 'write', value: 12 },
  ];
  const figures = [
    { kind: 'stacked_bar', categories: category, unit: 'count' },
    { kind: 'donut', slices: [{ key: 'pass', label: 'pass', value: 7 }, { label: 'pending', value: 2 }], unit: 'count' },
    { kind: 'scatter', points: [{ x: 1, y: 40, series: 'gateway' }, { x: 2, y: 14, series: 'gateway' }] },
    { kind: 'area', series: [{ label: 'queue', points: [[0, 3], [1000, 5]] }] },
  ];
  const children = figures.flatMap(data => wordFigureFallback(docx,
    { key: data.kind, type: 'chart', state: 'ok', width: 'full', data }, t, 'UTC', 8000));
  const file = await docx.Packer.toBlob(new docx.Document({ sections: [{ children }] }));
  const xml = strFromU8(unzipSync(new Uint8Array(await file.arrayBuffer()))['word/document.xml']);
  const tables = Array.from(xml.matchAll(/<w:tbl>([\s\S]*?)<\/w:tbl>/g), match => match[1].replace(/<[^>]+>/g, ''));
  expect(tables).toHaveLength(4);
  expect(tables[0]).toContain('westread24westwrite0eastread30eastwrite12');
  expect(tables[1]).toContain(t.tr('pages.inspection.pass') + '7pending2');
  expect(tables[2]).toContain('gateway140gateway214');
  expect(tables[3]).toContain('queue');
  expect(tables[3]).toContain('1970-01-01');
});
