import { describe, expect, it } from 'vitest';
import { highlight } from './highlight';

const kinds = (code: string, lang?: string) => highlight(code, lang).filter(t => t.kind).map(t => `${t.kind}:${t.text}`);

describe('highlight', () => {
  it('marks SQL words, strings, numbers and comments', () => {
    expect(kinds("SELECT pid FROM t WHERE state = 'active' LIMIT 5 -- slow", 'sql')).toEqual([
      'keyword:SELECT', 'keyword:FROM', 'keyword:WHERE', "string:'active'", 'keyword:LIMIT', 'number:5', 'comment:-- slow',
    ]);
  });

  it('marks PromQL functions and durations', () => {
    expect(kinds('sum by (instance) (rate(x[5m]))', 'promql')).toEqual(['keyword:sum', 'keyword:by', 'keyword:rate', 'number:5m']);
  });

  it('keeps the text whole and leaves a # inside a word alone', () => {
    const code = 'curl http://a/b#frag # fetch';
    expect(highlight(code, 'bash').map(t => t.text).join('')).toBe(code);
    expect(kinds(code, 'bash')).toEqual(['keyword:curl', 'comment:# fetch']);
  });

  it('marks YAML keys', () => {
    expect(kinds('replicas: 3', 'yaml')).toEqual(['keyword:replicas', 'number:3']);
  });
});
