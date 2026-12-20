import { describe, expect, it } from 'vitest';
import { manualPrices, preparePricing } from './pricing';

const matched = {
  reference_price: { currency: 'USD', input: 1, output: 2, cache_read: 0, source: 'catalog', as_of: '2026-12-20', basis: 'off_peak' },
} as const;

describe('model pricing form', () => {
  it('never fills or submits catalog rates when saving unrelated edits', () => {
    const draft = manualPrices(matched);
    expect(draft).toEqual(manualPrices());
    expect(preparePricing(matched, draft)).toEqual({ mode: 'automatic', manual: false, patch: {}, error: null });
    expect(preparePricing({}, draft).mode).toBe('unpriced');
  });

  it('respects zero and partial overrides, and restores reference rates only after clearing currency too', () => {
    const model = { ...matched, price_currency: 'CNY', input_price_per_m: 0 } as const;
    const draft = manualPrices(model);
    expect(draft.input_price_per_m).toBe('0');
    expect(draft.output_price_per_m).toBe('');
    expect(preparePricing(model, draft).mode).toBe('manual');
    expect(preparePricing(model, { ...draft, input_price_per_m: '' }).mode).toBe('unpriced');
    const restored = preparePricing(model, manualPrices());
    expect(restored.mode).toBe('automatic');
    expect(restored.patch).toEqual({
      price_currency: null, input_price_per_m: null, output_price_per_m: null,
      cache_read_price_per_m: null, cache_write_price_per_m: null,
    });
  });

  it('rejects sub-micro rates instead of rounding them to zero or a different price', () => {
    const draft = { ...manualPrices(), price_currency: 'USD' } as const;
    for (const raw of ['0', '0.000001', '1.000001', '999999.999999']) {
      const result = preparePricing(matched, { ...draft, input_price_per_m: raw });
      expect(result.error).toBeNull();
      expect(result.patch).toMatchObject({ input_price_per_m: Number(raw) });
    }
    for (const raw of ['0.0000001', '1e-7', '1.1234567']) {
      expect(preparePricing(matched, { ...draft, input_price_per_m: raw }).error).toBe('invalid');
    }
  });

  it('requires a manual currency even when a reference currency exists', () => {
    const draft = { ...manualPrices(matched), cache_write_price_per_m: '0' };
    expect(preparePricing(matched, draft).error).toBe('currencyRequired');
    const result = preparePricing(matched, { ...draft, price_currency: 'EUR' });
    expect(result.error).toBeNull();
    expect(result.patch).toEqual({
      price_currency: 'EUR', input_price_per_m: null, output_price_per_m: null,
      cache_read_price_per_m: null, cache_write_price_per_m: 0,
    });
    expect(preparePricing(matched, { ...draft, price_currency: 'EUR', input_price_per_m: '-1' }).error).toBe('invalid');
  });
});
