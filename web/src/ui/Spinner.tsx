import { Loader2 } from 'lucide-react';

/** The busy mark inside a button or beside a pending result. */
export function Spinner({ size = 14 }: { size?: number }) {
  return <Loader2 size={size} aria-hidden className="shrink-0 animate-spin" />;
}
