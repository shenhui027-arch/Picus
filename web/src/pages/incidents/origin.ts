import { useLocation } from 'react-router';

/** Router state carried from the incident list into detail pages. */
export interface IncidentOrigin {
  from: string;
}

/**
 * Where "back" on an incident detail page should lead: the list address, filters and page
 * included, that the reader left. On the list it is the current address; on a detail page it
 * is what the list handed over, carried along from incident to incident. Undefined for a
 * reader who arrived another way (a notification link, the home page).
 */
export function useIncidentOrigin(): IncidentOrigin | undefined {
  const { pathname, search, state } = useLocation();
  if (pathname === '/incidents') return { from: pathname + search };
  const from = (state as { from?: unknown } | null)?.from;
  return typeof from === 'string' && (from === '/incidents' || from.startsWith('/incidents?')) ? { from } : undefined;
}
