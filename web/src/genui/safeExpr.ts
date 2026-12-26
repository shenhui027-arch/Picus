/**
 * Pure recursive-descent mathematical expression parser and evaluator for WhatIf simulations.
 * Zero eval / new Function; rejects arbitrary code, prototype access, and non-finite outputs.
 */

export const MAX_EXPR_LENGTH = 256;
const MAX_PARSE_DEPTH = 32;
const ALLOWED_EXPR_CHARS = /^[0-9a-zA-Z_+\-*/().,\s]+$/;

export const ALLOWED_EXPR_FUNCTIONS: ReadonlySet<string> = new Set([
  'min',
  'max',
  'clamp',
  'abs',
  'round',
  'floor',
  'ceil',
  'pow',
]);

type Token =
  | { type: 'number'; value: number }
  | { type: 'ident'; name: string }
  | { type: 'op'; op: '+' | '-' | '*' | '/' }
  | { type: 'lparen' }
  | { type: 'rparen' }
  | { type: 'comma' };

type ExprNode =
  | { kind: 'number'; value: number }
  | { kind: 'var'; name: string }
  | { kind: 'unary'; op: '+' | '-'; arg: ExprNode }
  | { kind: 'binary'; op: '+' | '-' | '*' | '/'; left: ExprNode; right: ExprNode }
  | { kind: 'call'; name: string; args: ExprNode[] };

function tokenize(expr: string): Token[] | null {
  const tokens: Token[] = [];
  let i = 0;
  const n = expr.length;
  while (i < n) {
    const ch = expr[i];
    if (ch === ' ' || ch === '\t' || ch === '\n' || ch === '\r') {
      i++;
      continue;
    }
    if ((ch >= '0' && ch <= '9') || ch === '.') {
      const start = i;
      let sawDigit = false;
      let sawDot = false;
      while (i < n) {
        const c = expr[i];
        if (c >= '0' && c <= '9') {
          sawDigit = true;
          i++;
        } else if (c === '.' && !sawDot) {
          sawDot = true;
          i++;
        } else {
          break;
        }
      }
      // Reject standalone "." or trailing dot like "1."
      if (!sawDigit || expr[i - 1] === '.') return null;
      // Reject malformed adjacent dot like "1.2.3"
      if (i < n && expr[i] === '.') return null;
      const value = Number(expr.slice(start, i));
      if (!Number.isFinite(value)) return null;
      tokens.push({ type: 'number', value });
      continue;
    }
    if ((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch === '_') {
      const start = i;
      i++;
      while (i < n) {
        const c = expr[i];
        if (
          (c >= 'a' && c <= 'z') ||
          (c >= 'A' && c <= 'Z') ||
          (c >= '0' && c <= '9') ||
          c === '_'
        ) {
          i++;
        } else {
          break;
        }
      }
      tokens.push({ type: 'ident', name: expr.slice(start, i) });
      continue;
    }
    if (ch === '+' || ch === '-' || ch === '*' || ch === '/') {
      tokens.push({ type: 'op', op: ch });
      i++;
      continue;
    }
    if (ch === '(') {
      tokens.push({ type: 'lparen' });
      i++;
      continue;
    }
    if (ch === ')') {
      tokens.push({ type: 'rparen' });
      i++;
      continue;
    }
    if (ch === ',') {
      tokens.push({ type: 'comma' });
      i++;
      continue;
    }
    return null;
  }
  return tokens;
}

function validArity(name: string, count: number): boolean {
  switch (name) {
    case 'abs':
    case 'floor':
    case 'ceil':
      return count === 1;
    case 'round':
      return count === 1 || count === 2;
    case 'pow':
      return count === 2;
    case 'clamp':
      return count === 3;
    case 'min':
    case 'max':
      return count >= 1;
    default:
      return false;
  }
}

function parseTokens(tokens: Token[]): ExprNode | null {
  if (tokens.length === 0) return null;
  let pos = 0;

  function peek(): Token | undefined {
    return tokens[pos];
  }

  function consume(): Token {
    return tokens[pos++];
  }

  function parseAddSub(depth: number): ExprNode | null {
    if (depth > MAX_PARSE_DEPTH) return null;
    let left = parseMulDiv(depth + 1);
    if (!left) return null;
    while (true) {
      const next = peek();
      if (next?.type === 'op' && (next.op === '+' || next.op === '-')) {
        consume();
        const right = parseMulDiv(depth + 1);
        if (!right) return null;
        left = { kind: 'binary', op: next.op, left, right };
      } else {
        break;
      }
    }
    return left;
  }

  function parseMulDiv(depth: number): ExprNode | null {
    if (depth > MAX_PARSE_DEPTH) return null;
    let left = parseUnary(depth + 1);
    if (!left) return null;
    while (true) {
      const next = peek();
      if (next?.type === 'op' && (next.op === '*' || next.op === '/')) {
        consume();
        const right = parseUnary(depth + 1);
        if (!right) return null;
        left = { kind: 'binary', op: next.op, left, right };
      } else {
        break;
      }
    }
    return left;
  }

  function parseUnary(depth: number): ExprNode | null {
    if (depth > MAX_PARSE_DEPTH) return null;
    const next = peek();
    if (next?.type === 'op' && (next.op === '+' || next.op === '-')) {
      consume();
      const arg = parseUnary(depth + 1);
      if (!arg) return null;
      return { kind: 'unary', op: next.op, arg };
    }
    return parsePrimary(depth + 1);
  }

  function parsePrimary(depth: number): ExprNode | null {
    if (depth > MAX_PARSE_DEPTH) return null;
    const tok = peek();
    if (!tok) return null;

    if (tok.type === 'number') {
      consume();
      return { kind: 'number', value: tok.value };
    }

    if (tok.type === 'lparen') {
      consume();
      const inner = parseAddSub(depth + 1);
      if (!inner || peek()?.type !== 'rparen') return null;
      consume();
      return inner;
    }

    if (tok.type === 'ident') {
      consume();
      if (peek()?.type === 'lparen') {
        if (!ALLOWED_EXPR_FUNCTIONS.has(tok.name)) return null;
        consume(); // '('
        const args: ExprNode[] = [];
        if (peek()?.type === 'rparen') {
          return null; // zero-argument calls are not permitted
        }
        while (true) {
          const arg = parseAddSub(depth + 1);
          if (!arg) return null;
          args.push(arg);
          if (peek()?.type === 'comma') {
            consume();
            continue;
          }
          break;
        }
        if (peek()?.type !== 'rparen') return null;
        consume(); // ')'
        if (!validArity(tok.name, args.length)) return null;
        return { kind: 'call', name: tok.name, args };
      }
      return { kind: 'var', name: tok.name };
    }

    return null;
  }

  const root = parseAddSub(0);
  if (!root || pos !== tokens.length) return null;
  return root;
}

function parseSafeExpr(expr: string): ExprNode | null {
  if (typeof expr !== 'string') return null;
  if (expr.length === 0 || expr.length > MAX_EXPR_LENGTH) return null;
  if (!expr.trim() || !ALLOWED_EXPR_CHARS.test(expr)) return null;
  const tokens = tokenize(expr);
  if (!tokens) return null;
  return parseTokens(tokens);
}

function checkIdentifiers(node: ExprNode, allowedVars: ReadonlySet<string>): boolean {
  switch (node.kind) {
    case 'number':
      return true;
    case 'var':
      return allowedVars.has(node.name);
    case 'unary':
      return checkIdentifiers(node.arg, allowedVars);
    case 'binary':
      return checkIdentifiers(node.left, allowedVars) && checkIdentifiers(node.right, allowedVars);
    case 'call':
      return ALLOWED_EXPR_FUNCTIONS.has(node.name) && node.args.every(arg => checkIdentifiers(arg, allowedVars));
  }
}

// Match Go's multiplication order at round() boundaries. Avoid bitwise
// operators here because they would truncate a large exponent to 32 bits.
function whatIfPow(base: number, exponent: number): number {
  if (!Number.isInteger(exponent)) return Math.pow(base, exponent);
  if (exponent < 0) {
    base = 1 / base;
    exponent = -exponent;
  }
  let result = 1;
  while (exponent > 0) {
    const half = Math.trunc(exponent / 2);
    if (exponent !== 2 * half) result *= base;
    exponent = half;
    if (exponent > 0) base *= base;
  }
  return result;
}

function evalNode(node: ExprNode, vars: Readonly<Record<string, number>>): number | null {
  switch (node.kind) {
    case 'number':
      return Number.isFinite(node.value) ? node.value : null;
    case 'var': {
      if (!Object.hasOwn(vars, node.name)) return null;
      const v = vars[node.name];
      return typeof v === 'number' && Number.isFinite(v) ? v : null;
    }
    case 'unary': {
      const v = evalNode(node.arg, vars);
      if (v === null) return null;
      const out = node.op === '-' ? -v : v;
      return Number.isFinite(out) ? out : null;
    }
    case 'binary': {
      const l = evalNode(node.left, vars);
      const r = evalNode(node.right, vars);
      if (l === null || r === null) return null;
      let out: number;
      switch (node.op) {
        case '+':
          out = l + r;
          break;
        case '-':
          out = l - r;
          break;
        case '*':
          out = l * r;
          break;
        case '/':
          if (r === 0) return null;
          out = l / r;
          break;
      }
      return Number.isFinite(out) ? out : null;
    }
    case 'call': {
      const values: number[] = [];
      for (const arg of node.args) {
        const v = evalNode(arg, vars);
        if (v === null) return null;
        values.push(v);
      }
      let out: number;
      switch (node.name) {
        case 'min':
          out = Math.min(...values);
          break;
        case 'max':
          out = Math.max(...values);
          break;
        case 'clamp': {
          const [x, lo, hi] = values;
          out = lo <= hi ? Math.min(hi, Math.max(lo, x)) : Math.min(lo, Math.max(hi, x));
          break;
        }
        case 'abs':
          out = Math.abs(values[0]);
          break;
        case 'round': {
          if (values.length === 1) {
            out = Math.round(values[0]);
          } else {
            const digits = Math.trunc(values[1]);
            if (digits < -10 || digits > 10) return null;
            const factor = Number(`1e${digits}`);
            out = Math.round(values[0] * factor) / factor;
          }
          break;
        }
        case 'floor':
          out = Math.floor(values[0]);
          break;
        case 'ceil':
          out = Math.ceil(values[0]);
          break;
        case 'pow':
          out = whatIfPow(values[0], values[1]);
          break;
        default:
          return null;
      }
      return Number.isFinite(out) ? out : null;
    }
  }
}

/** Validate syntax, bounds, allowed functions, and declared variable names without evaluating. */
export function validateSafeExpr(expr: string, allowedVars: ReadonlySet<string>): boolean {
  const ast = parseSafeExpr(expr);
  if (!ast) return false;
  return checkIdentifiers(ast, allowedVars);
}

/** Safely evaluate a declarative expression against a flat numeric variable map. Returns null on any error or non-finite result. */
export function evaluateSafeExpr(expr: string, vars: Readonly<Record<string, number>>): number | null {
  const ast = parseSafeExpr(expr);
  if (!ast) return null;
  const value = evalNode(ast, vars);
  return value === 0 ? 0 : value;
}
