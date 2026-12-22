import { lazyRetry as lazy } from '../ErrorBoundary';
import type { SurfaceViews } from '../../genui/host';

// Load Picus-specific data clients only when the surface actually uses them.
export const consoleViews: SurfaceViews = {
  Trace: lazy(() => import('./TraceLink')),
  Chart: lazy(async () => ({ default: (await import('./ChartView')).ChartView })),
  Diagram: lazy(async () => ({ default: (await import('./diagrams')).DiagramView })),
  Topology: lazy(async () => ({ default: (await import('./diagrams')).TopologyView })),
  Timeline: lazy(async () => ({ default: (await import('./incidents')).TimelineView })),
  IncidentCard: lazy(async () => ({ default: (await import('./incidents')).IncidentCardView })),
};
