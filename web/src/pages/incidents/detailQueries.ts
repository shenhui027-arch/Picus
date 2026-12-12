import { api } from '../../lib/api';
import type { IncidentReports } from '../investigate/api';
import type { IncidentDetail } from './api';

// Start these reads alongside the authorized route chunk. A freshly prefetched response
// also serves both the header and panel when they mount. Live polling stays in their hooks.
export const incidentDetailQuery = (id: string) => ({
  queryKey: ['incidents', 'detail', id],
  queryFn: () => api<IncidentDetail>(`/incidents/${encodeURIComponent(id)}`),
  staleTime: 3000,
  retry: false,
});

export const incidentReportsQuery = (id: string) => ({
  queryKey: ['investigate', 'incident', id],
  queryFn: () => api<IncidentReports>(`/investigations/incident/${encodeURIComponent(id)}`),
  staleTime: 3000,
  retry: false,
});
