import { z } from 'zod';

const status = z.enum(['ok', 'warn', 'bad', 'unknown']).optional();

export const diagramSchema = z.object({
  title: z.string().optional(),
  direction: z.enum(['LR', 'TB']).optional(),
  nodes: z.array(z.object({
    id: z.string().min(1), label: z.string().min(1), kind: z.string().optional(),
    sub: z.string().optional(), group: z.string().optional(), status,
  })).min(1).max(30),
  edges: z.array(z.object({
    from: z.string(), to: z.string(), label: z.string().optional(), dashed: z.boolean().optional(), status,
  })),
});

export function validDiagramLinks({ nodes, edges }: z.infer<typeof diagramSchema>) {
  const keys = new Set(nodes.map(node => node.id));
  return keys.size === nodes.length &&
    edges.every(edge => edge.from !== edge.to && keys.has(edge.from) && keys.has(edge.to)) &&
    new Set(edges.map(edge => JSON.stringify([edge.from, edge.to]))).size === edges.length;
}
