import type { TFunction } from 'i18next';
import { formatDuration } from '../../lib/format';
import { formatSpan } from '../investigate/format';
import { reasonText } from '../llm/api';
import type { Retry } from './types';

/** The params of the line that says a model call is about to be sent again (`notices.model_retry`); an empty answer is worded as such. */
export function retryParams({ attempt, max, wait_ms: waitMS, empty }: Retry): Record<string, string | number> {
  const params: Record<string, string | number> = { attempt, max, seconds: Math.max(1, Math.round(waitMS / 1000)) };
  // i18next reads `context` from the options: notices.model_retry_empty.
  if (empty) params.context = 'empty';
  return params;
}

/** What the retries of a failed model call came to, from its params: how many were made, or the wait the service asked for that was not waited out. */
export function retriesText(t: TFunction<'assistant'>, params: Record<string, string | number>): string {
  const { retries, retry_after_s: asked, retry_cap_s: cap } = params;
  // Whole minutes read as "1 分钟", not "1 分 0 秒".
  const span = (seconds: number) => (seconds >= 60 && seconds % 60 === 0 ? formatDuration(seconds * 1000) : formatSpan(seconds * 1000));
  if (typeof asked === 'number' && typeof cap === 'number') return t('message.retryTooLong', { asked: span(asked), max: span(cap) });
  if (typeof retries === 'number' && retries > 0) return t('message.retried', { count: retries });
  return '';
}

/**
 * A failure worded from its code and params: an `llm.` code as on the models page, any other by `word`,
 * followed by what the retries came to. `fallback`, the server's own wording, stands when the code is
 * not one this console words; it already says what the retries came to.
 */
export function failureText(
  tLlm: TFunction<'llm'>,
  t: TFunction<'assistant'>,
  code: string,
  params: Record<string, string | number>,
  fallback: string,
  word: (code: string) => string,
): string {
  const worded = code.startsWith('llm.') ? reasonText(tLlm, { code: code.slice(4), params }, fallback) : code ? word(code) : fallback;
  return worded === fallback ? worded : worded + retriesText(t, params);
}
