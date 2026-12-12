import { useLocation } from 'react-router';

/** Only list and home addresses may be carried through the incident detail chain. */
export interface IncidentOrigin {
  from: string;
}

export function isHomeOrigin(from: string): boolean {
  if (from === '/') return true;
  const match = /^\/\?incident=([1-9]\d*)$/.exec(from);
  return !!match && Number.isSafeInteger(Number(match[1]));
}

export function useIncidentOrigin(): IncidentOrigin | undefined {
  const { pathname, search, state } = useLocation();
  if (pathname === '/incidents') return { from: pathname + search };
  const from = (state as { from?: unknown } | null)?.from;
  return typeof from === 'string' && (from === '/incidents' || from.startsWith('/incidents?') || isHomeOrigin(from)) ? { from } : undefined;
}
