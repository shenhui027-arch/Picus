import { expect, it } from 'vitest';
import { isExportedCanvasSummary, isTableOnlyFrozenFigure, readFrozenFigure } from './frozenFigureData';

const columns = (...names: string[]) => names.map((label, i) => ({ key: 'c' + (i + 1), label }));

it('restores static nodes and edges only in the order of the authorized report rows', () => {
  const data = {
    columns: columns('type', 'id', 'label', 'from', 'to', 'details'),
    rows: [{ c1: 'node', c2: 'a', c3: 'Gateway' }, { c1: 'node', c2: 'b', c3: 'DB' },
      { c1: 'edge', c3: 'write', c4: 'a', c5: 'b' }],
    figure: { component: 'Topology', direction: 'LR',
      nodes: [{ id: 'a', label: 'Gateway' }, { id: 'b', label: 'DB' }], edges: [{ from: 'a', to: 'b', label: 'write' }] },
  };
  expect(readFrozenFigure(data)).toEqual(data.figure);
  expect(readFrozenFigure({ ...data, rows: [...data.rows].reverse() })).toBeUndefined();
  expect(readFrozenFigure({ ...data, columns: data.columns.slice(1) })).toBeUndefined();
  data.figure.edges[0].to = 'a';
  expect(readFrozenFigure(data)).toBeUndefined();
});

it('keeps an operation tied to the complete column projection and rejects hidden fields', () => {
  const data = {
    columns: columns('service', 'duration_ms'), rows: [{ c1: 'api', c2: 0 }],
    figure: { component: 'OpsView', operation: { kind: 'trace', tool: 'get_trace', ref: 'E8',
      captured_at: '2025-01-01T00:00:00Z', items: [{ service: 'api', duration_ms: 0 }] } },
  };
  expect(readFrozenFigure(data)).toEqual(data.figure);
  expect(readFrozenFigure({ ...data, columns: data.columns.slice(1) })).toBeUndefined();
  expect(readFrozenFigure({ ...data, rows: [{ c1: 'masked', c2: 0 }] })).toBeUndefined();
  Object.assign(data.figure.operation.items[0], { secret: 'hidden' });
  expect(readFrozenFigure(data)).toBeUndefined();
  expect(readFrozenFigure({ columns: data.columns, rows: data.rows })).toBeUndefined();
});

it('restores frozen VisualCanvas only when summary rows match and the canvas spec is safe', () => {
  const data = {
    columns: columns('field', 'value'),
    rows: [
      { c1: 'title', c2: '熔断状态机' },
      { c1: 'subtitle', c2: '半开探测' },
      { c1: 'caption', c2: '示意说明' },
    ],
    figure: {
      component: 'VisualCanvas',
      title: '熔断状态机',
      subtitle: '半开探测',
      caption: '示意说明',
      height: 280,
      html: '<svg viewBox="0 0 100 40"><rect class="svg-box c-blue" width="100" height="40"/></svg>',
      css: '.svg-box { stroke-width: 2; }',
      script: 'document.querySelector("rect")?.setAttribute("data-ok","1");',
    },
  };
  expect(readFrozenFigure(data)).toEqual(data.figure);
  expect(readFrozenFigure({ ...data, rows: data.rows.slice(0, 1) })).toBeUndefined();
  expect(readFrozenFigure({ ...data, rows: [{ c1: 'title', c2: '篡改标题' }, ...data.rows.slice(1)] })).toBeUndefined();
  expect(readFrozenFigure({ ...data, figure: { ...data.figure, html: '<script>alert(1)</script>' } })).toBeUndefined();
  expect(readFrozenFigure({ ...data, figure: { ...data.figure, css: 'body{background:url(https://evil.example)}' } })).toBeUndefined();
  expect(readFrozenFigure({ ...data, figure: { ...data.figure, script: 'fetch("/api")' } })).toBeUndefined();
  expect(readFrozenFigure({ ...data, figure: { component: 'VisualCanvas' } })).toBeUndefined();

  expect(isExportedCanvasSummary({ component: 'VisualCanvas' })).toBe(true);
  expect(isExportedCanvasSummary(data.figure)).toBe(false);
  expect(isTableOnlyFrozenFigure({ component: 'CompareCard' })).toBe(true);
  expect(isTableOnlyFrozenFigure({ component: 'WhatIf' })).toBe(true);
  expect(isTableOnlyFrozenFigure(data.figure)).toBe(false);
});
