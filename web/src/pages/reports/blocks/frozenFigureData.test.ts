import { expect, it } from 'vitest';
import { readFrozenFigure } from './frozenFigureData';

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
