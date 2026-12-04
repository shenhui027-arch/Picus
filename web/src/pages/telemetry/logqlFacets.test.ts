import { describe, expect, it, vi } from 'vitest';
import { excludedValues, facetValue, toggleExclude, toggleFacet, withoutFacet } from './logqlFacets';

// links.ts reads the range presets from common.tsx, which boots i18n against a DOM this test does not have.
vi.mock('./common', () => ({ rangePresets: [] }));

const all = '{service_name=~".+"}';

it('filters the detected Loki service label in the stream selector', () => {
  const query = '{app=~".+", env="prod"} | detected_level="info"';
  const picked = toggleFacet(query, 'app', 'checkout', 'app');
  expect(picked).toBe('{app="checkout", env="prod"} | detected_level="info"');
  expect(facetValue(picked, 'app', 'app')).toBe('checkout');
  expect(withoutFacet(picked, 'app', 'app')).toBe('{env="prod"} | detected_level="info"');
});

describe('toggleFacet', () => {
  it('puts a stream label into the selector and toggles it off again', () => {
    const picked = toggleFacet(all, 'service_name', 'sshd');
    expect(picked).toBe('{service_name="sshd"}');
    expect(toggleFacet(picked, 'service_name', 'sshd')).toBe(all);
  });

  it('alternates on repeated clicks instead of piling filters up', () => {
    let query = all;
    const seen = [];
    for (let i = 0; i < 5; i++) {
      query = toggleFacet(query, 'detected_level', 'info');
      seen.push(query);
    }
    expect(seen).toEqual([`${all} | detected_level="info"`, all, `${all} | detected_level="info"`, all, `${all} | detected_level="info"`]);
  });

  it('replaces another value of the same label', () => {
    const query = toggleFacet(toggleFacet(all, 'service_name', 'sshd'), 'detected_level', 'info');
    expect(toggleFacet(query, 'service_name', 'loki')).toBe('{service_name="loki"} | detected_level="info"');
    expect(toggleFacet(query, 'detected_level', 'error')).toBe('{service_name="sshd"} | detected_level="error"');
  });

  it('keeps what the user wrote and folds the old pipe-style service filters in', () => {
    const query = '{service_name=~".+", env="prod"} |= "timeout" | json | service_name="sshd" | line_format "{{.msg}}" | service_name="sshd"';
    expect(facetValue(query, 'service_name')).toBe('sshd');
    expect(toggleFacet(query, 'service_name', 'loki')).toBe('{service_name="loki", env="prod"} |= "timeout" | json | line_format "{{.msg}}"');
    expect(toggleFacet(query, 'service_name', 'sshd')).toBe('{env="prod"} |= "timeout" | json | line_format "{{.msg}}"');
  });

  it('quotes values and ignores pipes inside strings', () => {
    const query = toggleFacet('{app="a|b"} |~ "x|y"', 'detected_level', 'say "hi"\\');
    expect(query).toBe('{app="a|b"} |~ "x|y" | detected_level="say \\"hi\\"\\\\"');
    expect(facetValue(query, 'detected_level')).toBe('say "hi"\\');
  });

  it('falls back to a stage when there is no selector to edit', () => {
    expect(toggleFacet('not logql', 'service_name', 'sshd')).toBe('not logql | service_name="sshd"');
  });
});

describe('withoutFacet', () => {
  it('leaves a non-empty selector behind', () => {
    expect(withoutFacet('{service_name="sshd"} | detected_level="info"', 'service_name')).toBe(`${all} | detected_level="info"`);
    expect(withoutFacet('{service_name="sshd"} | detected_level="info"', 'detected_level')).toBe('{service_name="sshd"}');
  });
});

describe('toggleExclude', () => {
  it('adds, lists and takes back an exclusion, dropping a pick of the same value', () => {
    const picked = '{service_name="cart"} | level="error"';
    const excluded = toggleExclude(picked, 'level', 'error');
    expect(excluded).toBe('{service_name="cart"} | level!="error"');
    expect(excludedValues(excluded, 'level')).toEqual(['error']);
    expect(toggleExclude(excluded, 'level', 'error')).toBe('{service_name="cart"}');
    expect(toggleExclude('{service_name="cart"}', 'service_name', 'cart')).toBe('{service_name=~".+"} | service_name!="cart"');
  });
});
