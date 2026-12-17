import { describe, expect, it } from 'vitest';
import { contextBreakdown } from './ContextPanel';
import type { Usage } from './types';

const usage: Usage = {
  input_tokens: 2300, output_tokens: 254, context_tokens: 1000, context_window: 4000,
  parts: { history: 300, system: 400, tool_results: 200, tools: 100 },
  truncated_history: false,
};

describe('conversation context', () => {
  it.each([0, 1, 2, 3])('keeps each measured part when integer division loses %i tokens', delta => {
    const result = contextBreakdown({ ...usage, context_tokens: 1000 + delta }, 4000);
    expect(result.used).toBe(1000 + delta);
    expect(result.remaining).toBe(3000 - delta);
    expect(Object.fromEntries(result.parts.map(({ key, value }) => [key, value]))).toEqual(usage.parts);
  });

  it.each([999, 1004])('omits contradictory parts without dropping the reported total of %i', context_tokens => {
    expect(contextBreakdown({ ...usage, context_tokens }, 4000)).toEqual({
      used: context_tokens, remaining: 4000 - context_tokens, parts: [],
    });
  });

  it('keeps missing usage, unknown capacity and a smaller selected model distinct', () => {
    expect(contextBreakdown(undefined, 4000)).toEqual({ used: undefined, remaining: undefined, parts: [] });
    expect(contextBreakdown({ ...usage, context_tokens: 0, parts: null }, 4000).remaining).toBeUndefined();
    expect(contextBreakdown(usage, 0).remaining).toBeUndefined();
    expect(contextBreakdown(usage, 500).remaining).toBe(0);
  });
});
