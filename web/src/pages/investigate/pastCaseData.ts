import type { Step } from '../assistant/types';

export interface PastCase {
  kind: 'confirmed' | 'rejected' | 'postmortem';
  title: string;
  incident_id: number;
  report_id?: number;
  matched: string[];
  lesson?: string;
  content?: string;
}

/** The history cases a similar_incidents call gave the model; none when it found nothing (a concluded call) or cannot be read. */
export function pastCasesOf(step: Pick<Step, 'status' | 'concluded' | 'result'> | null | undefined): PastCase[] {
  if (!step || step.status !== 'ok' || step.concluded) return [];
  const mark = step.result.indexOf('）：\n');
  const body = mark >= 0 ? step.result.slice(mark + 3) : step.result;
  try {
    const parsed = JSON.parse(body) as { cases?: PastCase[] };
    return Array.isArray(parsed.cases) ? parsed.cases : [];
  } catch {
    return [];
  }
}
