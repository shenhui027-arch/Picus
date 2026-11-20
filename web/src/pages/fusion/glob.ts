/**
 * Go's path.Match, for previewing rule name patterns as the server reads them: `*` any run of
 * characters but `/`, `?` one such character, `[abc]`, `[a-z]`, `[^x]` a class, `\` escapes.
 * Returns null for a malformed pattern (the server refuses it too).
 */
export function globMatch(pattern: string, name: string): boolean | null {
  const re = globRegExp(pattern);
  return re ? re.test(name) : null;
}

/** Whether the server would take the pattern. */
export function validGlob(pattern: string): boolean {
  return pattern.trim() !== '' && globRegExp(pattern) !== null;
}

const BACKSLASH = '\\';
const cache = new Map<string, RegExp | null>();
const escape = (c: string) => c.replace(/[.*+?^${}()|[\]\\/-]/g, '\\$&');

function globRegExp(pattern: string): RegExp | null {
  if (cache.has(pattern)) return cache.get(pattern)!;
  const re = compile(pattern);
  cache.set(pattern, re);
  return re;
}

function compile(pattern: string): RegExp | null {
  let out = '^';
  let i = 0;
  while (i < pattern.length) {
    const c = pattern[i];
    if (c === '*') { out += '[^/]*'; i++; continue; }
    if (c === '?') { out += '[^/]'; i++; continue; }
    if (c === BACKSLASH) {
      if (i + 1 >= pattern.length) return null;
      out += escape(pattern[i + 1]);
      i += 2;
      continue;
    }
    if (c === '[') {
      // As Go: a range is one character or lo-hi, each possibly escaped; '-' and ']' cannot start one.
      i++;
      let negate = false;
      if (pattern[i] === '^') { negate = true; i++; }
      const ranges: string[] = [];
      const char = (): string | null => {
        const ch = pattern[i];
        if (ch === undefined || ch === '-' || ch === ']') return null;
        if (ch === BACKSLASH) {
          i++;
          if (i >= pattern.length) return null;
        }
        return pattern[i++];
      };
      let closed = false;
      while (i < pattern.length) {
        if (pattern[i] === ']' && ranges.length > 0) { closed = true; i++; break; }
        const lo = char();
        if (lo === null) return null;
        let hi = lo;
        if (pattern[i] === '-') {
          i++;
          const h = char();
          if (h === null || h < lo) return null;
          hi = h;
        }
        ranges.push(lo === hi ? escape(lo) : `${escape(lo)}-${escape(hi)}`);
      }
      if (!closed) return null;
      // Go's class never matches the separator.
      out += negate ? `[^${ranges.join('')}/]` : `(?:(?!/)[${ranges.join('')}])`;
      continue;
    }
    out += escape(c);
    i++;
  }
  try {
    return new RegExp(`${out}$`);
  } catch {
    return null;
  }
}
