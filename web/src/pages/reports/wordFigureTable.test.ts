import * as docx from 'docx';
import { strFromU8, unzipSync } from 'fflate';
import { describe, expect, it } from 'vitest';
import { createReportTranslator } from './reportDocLocalization';
import type { ResolvedBlock, TopologyBlockData } from './types';
import { topologyDirectory } from './topologyDirectory';
import { wordFigureFallback } from './wordFigureTable';

const t = createReportTranslator('en');
const gateway = 'checkout-gateway-with-a-complete-public-display-name';
const data: TopologyBlockData = {
  center: 'PRIVATE_FOCUS', path: '/PRIVATE_PATH',
  nodes: [
    { id: 'PRIVATE_GATEWAY', name: gateway, kind: 'PRIVATE_KIND', status: 'healthy', presence: { detail: 'PRIVATE_EXTRA' } },
    { id: 'PRIVATE_FOCUS', name: 'Payments', subtype: 'PRIVATE_SUBTYPE', status: 'degraded' },
    { id: 838571, name: 'Ledger', status: 'DOWN' },
    { id: 'PRIVATE_OTHER', name: 'Idle worker', status: 'PRIVATE_STATUS' },
  ],
  edges: [
    { from: 'PRIVATE_FOCUS', to: '838571', relation: 'writes', state: 'critical' },
    { from: 'PRIVATE_GATEWAY', to: 'PRIVATE_FOCUS', relation: 'calls', state: 'up' },
    { from: '838571', to: 'PRIVATE_GATEWAY', relation: 'replicates to' },
    { from: 'PRIVATE_OTHER', to: 'PRIVATE_DENIED', relation: 'PRIVATE_RELATION', state: 'down' },
  ],
};

describe('editable topology directory', () => {
  it('keeps snapshot node numbering, edge direction, focus, health and isolated visible nodes', () => {
    const before = structuredClone(data);
    const sheet = topologyDirectory(data, t)!;
    expect(sheet.headers).toEqual(['From node', 'Relation', 'To node', 'Relation status']);
    expect(sheet.rows.map(row => row.map(cell => cell.text))).toEqual([
      ['N2 · Payments · Warn · Focus', 'writes', 'N3 · Ledger · Abnormal', 'Abnormal'],
      ['N1 · ' + gateway + ' · Normal', 'calls', 'N2 · Payments · Warn', 'Normal'],
      ['N3 · Ledger · Abnormal', 'replicates to', 'N1 · ' + gateway + ' · Normal', 'Unknown'],
      ['N4 · Idle worker · Unknown', '—', '—', '—'],
    ]);
    expect(JSON.stringify(sheet)).not.toMatch(/PRIVATE_|838571/);
    expect(data).toEqual(before);
  });

  it('prefers a center ID to a name, marks a unique name and never guesses between duplicate names or IDs', () => {
    const nodes = [{ id: 1, name: '2' }, { id: '2', name: 'Billing' }, { id: '3', name: 'Billing' }];
    const marks = (center: string) => topologyDirectory({ center, nodes }, t)!.rows
      .flatMap(row => row.filter(c => c.text.includes('Focus')).map(c => c.text));
    expect(marks('2')).toEqual(['N2 · Billing · Unknown · Focus']);
    expect(marks('Billing')).toEqual([]);
    expect(marks('PRIVATE_DENIED')).toEqual([]);
    nodes[0].name = 'Gateway';
    expect(marks('Gateway')).toEqual(['N1 · Gateway · Unknown · Focus']);
    nodes.push({ id: '1', name: 'Archive' });
    expect(marks('1')).toEqual([]);
    const sheet = topologyDirectory({ nodes, edges: [
      { from: '1', to: '2', relation: 'PRIVATE_AMBIGUOUS' },
      { from: '2', to: '3' },
    ] }, t)!;
    expect(sheet.rows.map(row => row.map(cell => cell.text))).toEqual([
      ['N2 · Billing · Unknown', '—', 'N3 · Billing · Unknown', 'Unknown'],
      ['N1 · Gateway · Unknown', '—', '—', '—'],
      ['N4 · Archive · Unknown', '—', '—', '—'],
    ]);
  });

  it('does not substitute an ID for an unavailable public name or infer an endpoint by its name', () => {
    const hidden = { id: 'PRIVATE_NO_NAME', name: ' ', status: 'critical' };
    expect(topologyDirectory({ nodes: [hidden] }, t)).toBeUndefined();
    const sheet = topologyDirectory({ nodes: [hidden, { id: 'PRIVATE_OK', name: 'Alpha' }], edges: [
      { from: 'PRIVATE_OK', to: hidden.id, relation: 'PRIVATE_LINK' },
      { from: 'Alpha', to: 'PRIVATE_OK', relation: 'PRIVATE_ALIAS' },
    ] }, t)!;
    expect(sheet.rows.map(row => row.map(cell => cell.text))).toEqual([['N1 · Alpha · Unknown', '—', '—', '—']]);
  });

  it.each([
    ['zh-CN', ['调用', '读取', '写入', '连接', '部署于']],
    ['zh-TW', ['呼叫', '讀取', '寫入', '連線', '部署於']],
    ['en', ['calls', 'reads', 'writes', 'connects to', 'runs on']],
  ] as const)('localizes only the five public relation names and keeps custom relation text in %s', (language, names) => {
    const relations = ['calls', 'reads', 'writes', 'talks_to', 'runs_on', '转发到'];
    const sheet = topologyDirectory({ nodes: data.nodes!.slice(0, 2), edges: relations.map(relation =>
      ({ from: 'PRIVATE_GATEWAY', to: 'PRIVATE_FOCUS', relation })) }, createReportTranslator(language))!;
    expect(sheet.headers).toHaveLength(4);
    expect(sheet.headers.every(label => !!label && !label.startsWith('deck.'))).toBe(true);
    expect(sheet.rows.map(row => row[1].text)).toEqual([...names, '转发到']);
  });

  it('writes the same four-column table to Word and leaves hidden or missing blocks out', async () => {
    const block: ResolvedBlock = { key: 'paths', type: 'topology', state: 'ok', width: 'full', data };
    const children = wordFigureFallback(docx, block, t, 'UTC', 10000);
    for (const state of ['hidden', 'missing'] as const) {
      expect(wordFigureFallback(docx, { ...block, state }, t, 'UTC', 10000)).toHaveLength(1);
    }
    const blob = await docx.Packer.toBlob(new docx.Document({ sections: [{ children }] }));
    const xml = strFromU8(unzipSync(new Uint8Array(await blob.arrayBuffer()))['word/document.xml']);
    const rows = [...xml.matchAll(/<w:tr>.*?<\/w:tr>/gs)].map(([row]) =>
      [...row.matchAll(/<w:t\b[^>]*>([^<]*)<\/w:t>/g)].map(match => match[1]));
    const sheet = topologyDirectory(data, t)!;
    expect(rows).toEqual([sheet.headers, ...sheet.rows.map(row => row.map(c => c.text))]);
    expect(xml).not.toMatch(/PRIVATE_|838571/);
  });
});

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
    { kind: 'gauge', unit: '%', field: { state: 'ok', value: 0 }, thresholds: [{ value: 61.5 }, { value: 78 }] },
  ];
  const children = figures.flatMap(data => wordFigureFallback(docx,
    { key: data.kind, type: 'chart', state: 'ok', width: 'full', data }, t, 'UTC', 8000));
  const file = await docx.Packer.toBlob(new docx.Document({ sections: [{ children }] }));
  const xml = strFromU8(unzipSync(new Uint8Array(await file.arrayBuffer()))['word/document.xml']);
  const tables = Array.from(xml.matchAll(/<w:tbl>([\s\S]*?)<\/w:tbl>/g), match => match[1].replace(/<[^>]+>/g, ''));
  expect(tables).toHaveLength(5);
  expect(tables[0]).toContain('westread24westwrite0eastread30eastwrite12');
  expect(tables[1]).toContain(t.tr('pages.inspection.pass') + '7pending2');
  expect(tables[2]).toContain('gateway140gateway214');
  expect(tables[3]).toContain('queue');
  expect(tables[3]).toContain('1970-01-01');
  expect(tables[4]).toMatch(/0\.00%.*61\.50%.*78\.00%/);
});
