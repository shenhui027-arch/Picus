import { useSearchParams } from 'react-router';
import { LogsPage } from './LogsPage';
import { MetricsPage } from './MetricsPage';
import { TracesPage } from './TracesPage';

/** Unified telemetry exploration hub: metrics, logs, and traces sharing time and object context. */
export function ExplorePage() {
  const [params] = useSearchParams();
  const tab = params.get('tab');
  if (tab === 'logs') return <LogsPage />;
  if (tab === 'traces') return <TracesPage />;
  return <MetricsPage />;
}
