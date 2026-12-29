import { expect, it } from 'vitest';
import { linkedSearchModels, searchLinkParams, searchPath } from './api';

it('keeps the selected model permissions on filtered searches and every page', () => {
  const filters = { q: 'disk & logs', type: 'manual', service: 'database', environment: 'test', neighbors: true } as const;
  for (const [models, semantic, rerank] of [
    ['site', null, null],
    ['vector', null, 'false'],
    ['rerank', 'false', null],
    ['local', 'false', 'false'],
  ] as const) {
    for (const page of [1, 2]) {
      const { searchParams } = new URL(searchPath(filters, models, page), 'https://picus.invalid');
      expect(linkedSearchModels('site', searchParams)).toBe(models);
      expect(linkedSearchModels('local', searchParams)).toBe('local');
      expect(searchParams.get('semantic')).toBe(semantic);
      expect(searchParams.get('rerank')).toBe(rerank);
      expect(searchParams.get('q')).toBe(filters.q);
      expect(searchParams.get('service')).toBe(filters.service);
      expect(searchParams.get('neighbors')).toBe('true');
      expect(searchParams.get('page')).toBe(String(page));
    }
  }
});

it('allows links to narrow a saved choice without enabling a model', () => {
  expect(linkedSearchModels('vector', new URLSearchParams('semantic=false'))).toBe('local');
  expect(linkedSearchModels('rerank', new URLSearchParams('rerank=false'))).toBe('local');
  expect(linkedSearchModels('local', new URLSearchParams('semantic=true&rerank=true'))).toBe('local');
});

it('keeps a local search local when a query from another entry point is copied', () => {
  const filters = 'tab=search&q=disk&type=manual&service=db&environment=test&neighbors=1&doc=7';
  for (const suffix of ['', '&semantic=true&rerank=true']) {
    const incoming = new URLSearchParams(filters + suffix);
    const models = linkedSearchModels('local', incoming);
    const link = searchLinkParams(incoming, models);
    expect(link.toString()).toBe(filters + '&semantic=false&rerank=false');
    expect(linkedSearchModels('site', link)).toBe('local');
    expect(searchLinkParams(link, models)).toBe(link);
    expect(incoming.toString()).toBe(filters + suffix);
  }
  const empty = new URLSearchParams('tab=search');
  expect(searchLinkParams(empty, 'local')).toBe(empty);
});
