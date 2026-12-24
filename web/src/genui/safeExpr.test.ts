import { describe, expect, it } from 'vitest';
import { ALLOWED_EXPR_FUNCTIONS, evaluateSafeExpr, MAX_EXPR_LENGTH, validateSafeExpr } from './safeExpr';

describe('safeExpr', () => {
  it('evaluates arithmetic with standard precedence, associativity, unary ops and parentheses', () => {
    expect(evaluateSafeExpr('1 + 2 * 3', {})).toBe(7);
    expect(evaluateSafeExpr('(1 + 2) * 3', {})).toBe(9);
    expect(evaluateSafeExpr('10 - 3 - 2', {})).toBe(5);
    expect(evaluateSafeExpr('20 / 5 / 2', {})).toBe(2);
    expect(evaluateSafeExpr('-5 + 8', {})).toBe(3);
    expect(evaluateSafeExpr('--5 + +2', {})).toBe(7);
    expect(evaluateSafeExpr('-(2 + 3) * 4', {})).toBe(-20);
    expect(evaluateSafeExpr('.5 + 1.25', {})).toBe(1.75);
  });

  it('resolves numeric variables and supports all whitelisted functions', () => {
    const vars = { qps: 1200, replicas: 4, latency_ms: 25, load: -3.7 };
    expect(evaluateSafeExpr('qps / replicas', vars)).toBe(300);
    expect(evaluateSafeExpr('min(qps, 1000, replicas * 400)', vars)).toBe(1000);
    expect(evaluateSafeExpr('max(replicas, 2, 10)', vars)).toBe(10);
    expect(evaluateSafeExpr('clamp(qps / replicas, 0, 250)', vars)).toBe(250);
    expect(evaluateSafeExpr('clamp(-10, 0, 100)', vars)).toBe(0);
    expect(evaluateSafeExpr('abs(load)', vars)).toBe(3.7);
    expect(evaluateSafeExpr('round(load)', vars)).toBe(-4);
    expect(evaluateSafeExpr('round(10 / 3, 2)', vars)).toBe(3.33);
    expect(evaluateSafeExpr('floor(3.9)', vars)).toBe(3);
    expect(evaluateSafeExpr('ceil(3.1)', vars)).toBe(4);
    expect(evaluateSafeExpr('pow(2, replicas)', vars)).toBe(16);
    expect(
      evaluateSafeExpr('clamp(round(qps * latency_ms / (replicas * 1000) * 10, 1), 0, 100)', vars),
    ).toBe(75);
    expect([...ALLOWED_EXPR_FUNCTIONS].sort()).toEqual([
      'abs',
      'ceil',
      'clamp',
      'floor',
      'max',
      'min',
      'pow',
      'round',
    ]);
  });

  it('returns null gracefully on division by zero, non-finite results, or missing variables', () => {
    expect(evaluateSafeExpr('10 / 0', {})).toBeNull();
    expect(evaluateSafeExpr('qps / (replicas - 4)', { qps: 100, replicas: 4 })).toBeNull();
    expect(evaluateSafeExpr('pow(10, 400)', {})).toBeNull();
    expect(evaluateSafeExpr('pow(-1, 0.5)', {})).toBeNull();
    expect(evaluateSafeExpr('missing_var + 1', { a: 1 })).toBeNull();
    expect(evaluateSafeExpr('a + 1', { a: Number.NaN })).toBeNull();
    expect(evaluateSafeExpr('a + 1', { a: Number.POSITIVE_INFINITY })).toBeNull();
  });

  it('rejects prototype keys, unsafe syntax, disallowed functions, and malformed expressions', () => {
    const vars = new Set(['a', 'b']);
    const unsafe = [
      '',
      '   ',
      'eval(1)',
      'Function("return 1")',
      'window.alert(1)',
      'a; b',
      'a ? 1 : 2',
      'a["b"]',
      'sin(a)',
      'min()',
      'abs(a, b)',
      'pow(a)',
      'clamp(a, 0)',
      '(a + b',
      'a + b)',
      '1.2.3',
      '1. + 2',
      '.',
      'a b',
      'toString',
      'constructor',
      '__proto__',
      'a + unknown_key',
      '('.repeat(40) + '1' + ')'.repeat(40),
      'a + '.repeat(70) + 'b',
    ];
    for (const expr of unsafe) {
      expect(validateSafeExpr(expr, vars), `validateSafeExpr(${JSON.stringify(expr)})`).toBe(false);
      expect(evaluateSafeExpr(expr, { a: 1, b: 2 }), `evaluateSafeExpr(${JSON.stringify(expr)})`).toBeNull();
    }
    expect(MAX_EXPR_LENGTH).toBe(256);
    expect(validateSafeExpr('clamp((a + b) / 2, 0, 100)', vars)).toBe(true);
  });
});
