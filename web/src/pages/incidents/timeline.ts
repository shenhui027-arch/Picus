import type { TFunction } from 'i18next';
import type { TimelineEntry } from './api';

/** A timeline line in the reader's language: the platform's line from its code, followed by what was
 * written with it; a line without a code, or with one this console does not know, is its text. */
export function timelineLine(entry: TimelineEntry, t: TFunction<'incidents'>): string {
  const line = entry.code ? t(`detail.timeline.code.${entry.code}`, { ...entry.params, defaultValue: '' }) : '';
  if (!line) return entry.text || entry.code || '';
  return entry.text ? t('detail.timeline.withText', { line, text: entry.text }) : line;
}
