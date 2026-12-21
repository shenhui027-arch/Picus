import type { TFunction } from 'i18next';
import type { Coded } from '../../lib/coded';
import type { RcaSupportItem } from '../reports/types';

export interface CandidateMessages {
  id: string;
  change_what?: Coded[];
  supports?: Coded[][];
  against?: Coded[][];
}

export interface RankingMessages {
  candidates?: Record<string, CandidateMessages>;
  excluded?: { object: string; rule: string; messages: Coded[] }[];
}

type Translate = TFunction<'investigate', 'rca'>;

// Keep observations (including log templates and service names) opaque.
// Only the keys in the trusted locale template are substituted, once.
function sentence(t: Translate, message: Coded): string | undefined {
  if (!message || !/^[a-z_]+$/.test(message.code)) return;
  const template = t(`evidenceText.${message.code}`, { defaultValue: '', skipInterpolation: true });
  if (!template) return;
  let valid = true;
  const text = template.replace(/\{\{(\w+)\}\}/g, (_, key: string) => {
    const value = message.params?.[key];
    if (Array.isArray(value) && value.length && value.every(v => typeof v === 'string')) {
      const parts = key === 'issues' ? value.map(code =>
        /^quality_[a-z_]+$/.test(code) ? t(`evidenceText.${code}`, { defaultValue: '' }) : '',
      ) : value;
      if (parts.every(Boolean)) return parts.join(t('listSeparator'));
    }
    if (typeof value === 'number' && (key === 'share' || key === 'percent' || (message.code === 'trace_error' && key === 'normal'))) {
      return value.toFixed(1);
    }
    if (typeof value === 'string' || typeof value === 'number') return String(value);
    valid = false;
    return '';
  });
  return valid ? text : undefined;
}

export function evidenceText(t: Translate, parts: Coded[] | undefined): string | undefined {
  if (!Array.isArray(parts) || !parts.length) return;
  const text = parts.map(part => sentence(t, part));
  return text.every(Boolean) ? text.join('') : undefined;
}

// Each row can have a ranking prefix, the observation itself and a qualifier.
// A missing fragment must never silently drop a qualification from evidence.
export function evidenceRows(
  t: Translate, candidate: { id?: string; supports?: (RcaSupportItem | string)[]; against?: (RcaSupportItem | string)[] },
  side: 'supports' | 'against', messages?: CandidateMessages,
): (RcaSupportItem & { localized?: boolean })[] {
  const rows = candidate[side] ?? [];
  const localized = candidate.id && messages?.id === candidate.id ? messages[side] : undefined;
  return rows.map((value, i) => {
    const original = typeof value === 'string' ? { text: value } : value;
    const parts = Array.isArray(localized) && localized.length === rows.length ? localized[i] : undefined;
    const text = evidenceText(t, parts);
    return text ? { ...original, text, localized: true } : original;
  });
}
