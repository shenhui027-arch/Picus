import type { ReactNode } from 'react';

export type Tone = 'ok' | 'warn' | 'bad' | 'info' | 'accent' | 'neutral';

const toneStyles: Record<Tone, string> = {
  ok: 'bg-ok-soft text-ok',
  warn: 'bg-warn-soft text-warn',
  bad: 'bg-bad-soft text-bad-text',
  info: 'bg-info-soft text-info',
  accent: 'bg-accent-soft text-accent-text',
  neutral: 'bg-panel-2 text-muted',
};

/** A small label. Pass the meaning (`tone`), never a color; the text carries the status itself. */
export function Badge({ tone = 'neutral', children }: { tone?: Tone; children: ReactNode }) {
  return <span className={`inline-block shrink-0 whitespace-nowrap rounded px-1.5 text-xs font-semibold leading-5 ${toneStyles[tone]}`}>{children}</span>;
}
