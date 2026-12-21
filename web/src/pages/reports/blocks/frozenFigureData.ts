import { diagramSchema, validDiagramLinks } from '../../../genui/diagramData';
import { isObject } from '../../../genui/format';
import type { DiagramProps } from '../../../genui/host';
import { readOperation, type Operation } from '../../../genui/OperationFigure';
import type { TableBlockData } from '../types';

export type FrozenFigure =
  | { component: 'OpsView'; operation: Operation }
  | ({ component: 'Diagram' | 'Topology' } & DiagramProps)
  | { component: 'Steps' | 'Timeline' | 'KeyValue' | 'Stat' };

// The canonical table, shared by selections and exports, must still identify
// every displayed mark. An old or incomplete snapshot falls back to its table.
export function readFrozenFigure(data: TableBlockData): FrozenFigure | undefined {
  const figure = (data as { figure?: unknown })?.figure;
  const { columns, rows } = data ?? {};
  if (!isObject(figure) || !columns?.length || !rows?.length || !rows.every(isObject) ||
    !columns.every((c, i) => c.key === 'c' + (i + 1))) return;
  const matches = (...names: string[]) => columns.length === names.length && names.every((name, i) => columns[i].label === name);
  const component = figure.component;
  switch (component) {
    case 'OpsView': {
      const op = readOperation(figure.operation);
      if (!op || op.items.length !== rows.length) return;
      const visible = new Set(columns.map(c => c.label));
      if (!op.items.every((item, i) => {
        const details = rows[i].c6;
        return Object.keys(item).every(key => visible.has(key) || (visible.has('details') && typeof details === 'string' &&
          details.split(' · ').some(part => part.startsWith(key + '='))));
      })) return;
      return { component, operation: op };
    }
    case 'Diagram':
    case 'Topology': {
      if (!matches('type', 'id', 'label', 'from', 'to', 'details')) return;
      const graph = diagramSchema.safeParse(figure);
      if (!graph.success || !validDiagramLinks(graph.data)) return;
      const { nodes, edges, direction } = graph.data;
      if (rows.length !== nodes.length + edges.length ||
        !nodes.every((node, i) => rows[i].c1 === 'node' && rows[i].c2 === node.id && rows[i].c3 === node.label) ||
        !edges.every((edge, i) => {
          const row = rows[nodes.length + i];
          return row.c1 === 'edge' && row.c4 === edge.from && row.c5 === edge.to && (row.c3 ?? '') === (edge.label ?? '');
        })) return;
      return { component, nodes, edges, direction };
    }
    case 'Steps': if (matches('state', 'title', 'detail')) return { component }; break;
    case 'Timeline': if (matches('time', 'title', 'detail', 'tone')) return { component }; break;
    case 'KeyValue': if (matches('label', 'value')) return { component }; break;
    case 'Stat': if (matches('label', 'value', 'unit', 'tone') && rows.length === 1) return { component }; break;
  }
}
