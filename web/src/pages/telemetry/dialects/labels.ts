import type { TFunction } from 'i18next';
import type { MetricObject } from '../metricsApi';
import type { Capability, DialectSeries } from './api';

/** A capability's name: the panel names the metrics page already uses, the root-cause ones their own. */
export function capabilityTitle(t: TFunction, object: MetricObject, c: Pick<Capability, 'id' | 'use' | 'title'>): string {
  const defaultValue = c.title || c.id;
  if (c.use === 'rca') return t(`dialects.rca.${c.id}`, { defaultValue });
  return object === 'host' ? t(`metrics.panels.${c.id}`, { defaultValue }) : t(`metrics.objectPanels.${object}.${c.id}`, { defaultValue });
}

/** A built-in metric's meaning in the reader's language; one a site added reads as it was written. */
export const seriesMeaning = (t: TFunction, s: DialectSeries) => t(`meaning.${s.name}`, { defaultValue: s.meaning });

/** What a role's label picks out, in the reader's words; an unknown role reads as its name. */
export const roleName = (t: TFunction, role: string) => t(`dialects.roles.${role}`, { defaultValue: role });
