import type { TFunction } from 'i18next';
import type { SeriesCaps } from './api';

/** A series' meaning in the console's language: a built-in one by its key, one a site added in its own words. */
export function seriesMeaning(series: SeriesCaps, t: TFunction<'telemetry'>): string {
  return series.meaning_key ? t(`meaning.${series.meaning_key}`, { defaultValue: series.meaning }) : series.meaning;
}
