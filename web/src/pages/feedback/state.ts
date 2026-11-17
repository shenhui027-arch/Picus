/** One person's word on a reply or a report; mirrors the server's JSON. */
export interface Feedback {
  id: number;
  message_id?: number;
  report_id?: number;
  useful: boolean;
  correction: string;
  created_at: string;
  updated_at: string;
}

export type Rating = 'useful' | 'not_useful';

/** The server's limit on a correction, in characters (code points). */
export const MAX_CORRECTION = 1000;

export function ratingOf(feedback: Feedback | null | undefined): Rating | null {
  if (!feedback) return null;
  return feedback.useful ? 'useful' : 'not_useful';
}

/** What a click on a thumb does: the rating already given is taken back, the other one replaces it. */
export function clickResult(current: Rating | null, clicked: Rating): 'take' | Rating {
  return current === clicked ? 'take' : clicked;
}

/** The length of a correction as the server counts it: code points of the trimmed text. */
export function correctionLength(text: string): number {
  return [...text.trim()].length;
}

/** Feedback by the reply it is on. */
export function byMessage(items: readonly Feedback[] | undefined): Map<number, Feedback> {
  const map = new Map<number, Feedback>();
  for (const item of items ?? []) if (item.message_id !== undefined) map.set(item.message_id, item);
  return map;
}

/**
 * What submitting the correction box sends: "not useful" with the correction, or nothing when it is
 * already what was given (an edit that changed nothing).
 */
export function correctionToSend(current: Feedback | null | undefined, text: string): { useful: false; correction: string } | null {
  const correction = text.trim();
  if (current && !current.useful && current.correction === correction) return null;
  return { useful: false, correction };
}
