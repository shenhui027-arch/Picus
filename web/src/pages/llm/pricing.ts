import type { Model, PriceCurrency } from './api';

export const priceFields = [
  { name: 'input_price_per_m', reference: 'input', label: 'input' },
  { name: 'output_price_per_m', reference: 'output', label: 'output' },
  { name: 'cache_read_price_per_m', reference: 'cache_read', label: 'cacheRead' },
  { name: 'cache_write_price_per_m', reference: 'cache_write', label: 'cacheWrite' },
] as const;

type Rate = typeof priceFields[number]['name'];
type Pricing = Pick<Model, Rate | 'price_currency' | 'reference_price'>;
type Draft = Record<Rate, string> & { price_currency: PriceCurrency | '' };

// Never put a catalog value in a control, even when a manual field is blank.
export function manualPrices(model: Pricing = {}): Draft {
  return {
    price_currency: model.price_currency ?? '',
    input_price_per_m: String(model.input_price_per_m ?? ''),
    output_price_per_m: String(model.output_price_per_m ?? ''),
    cache_read_price_per_m: String(model.cache_read_price_per_m ?? ''),
    cache_write_price_per_m: String(model.cache_write_price_per_m ?? ''),
  };
}

export function preparePricing(model: Pricing, draft: Draft) {
  const patch: Pick<Model, Rate | 'price_currency'> = { price_currency: draft.price_currency || null };
  let changed = (model.price_currency ?? null) !== patch.price_currency;
  let invalid = false;
  let hasRate = false;
  for (const { name } of priceFields) {
    const raw = draft[name].trim();
    const value = raw === '' ? null : Number(raw);
    if (value !== null) {
      hasRate = true;
      if (!Number.isFinite(value) || value < 0 || value > 999_999.999999 || Math.round(value * 1e6) / 1e6 !== value) invalid = true;
    }
    if ((model[name] ?? null) !== value) changed = true;
    patch[name] = value;
  }
  const error = invalid ? 'invalid' : hasRate && !draft.price_currency ? 'currencyRequired' : null;
  const manual = hasRate || !!draft.price_currency;
  const mode = hasRate ? 'manual' : !manual && model.reference_price ? 'automatic' : 'unpriced';
  return { patch: changed ? patch : {}, error, manual, mode } as const;
}
