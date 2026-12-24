/**
 * Grammar-aware per-field security validation for VisualCanvas, mirroring
 * server/internal/genui/canvas_security.go. Keeps /canvas-sandbox.html hard
 * CSP isolation paired with zero-false-positive static validation across HTML
 * tags/attributes, CSS rules, and JS code.
 */

const FORBIDDEN_HTML_TAGS = new Set(['script', 'iframe', 'object', 'embed', 'link', 'meta', 'base']);

const URL_ATTRS = new Set([
  'src',
  'href',
  'xlink:href',
  'action',
  'formaction',
  'poster',
  'data',
  'srcset',
  'background',
]);

const SAFE_NAMESPACES = new Set([
  'http://www.w3.org/2000/svg',
  'http://www.w3.org/1999/xlink',
  'http://www.w3.org/1998/math/mathml',
]);

const SAFE_NAMESPACE_RE = /http:\/\/www\.w3\.org\/(?:2000\/svg|1999\/xlink|1998\/math\/mathml)($|["'\s;>])/g;
const SAFE_DATA_IMAGE_RE = /^data:image\/(?:png|jpeg|gif|webp);base64,[a-z0-9+/=\s]+$/i;
const SAFE_CSS_URL_RE = /^\s*(?:"#[A-Za-z_][A-Za-z0-9_:-]*"|'#[A-Za-z_][A-Za-z0-9_:-]*'|#[A-Za-z_][A-Za-z0-9_:-]*)\s*\)/i;
const CSS_COMMENT_RE = /\/\*[\s\S]*?\*\//g;
const PROTOCOL_RELATIVE_RE = /(?:^|[\s"'`(=,])\/\/(?:[a-z0-9-]+\.)+[a-z]{2,}|["'`]\s*\/\/[^\s"'`]+/;
const JS_FORBIDDEN_CI = [
  /(?:^|[^a-z0-9_$])fetch\s*\(/i,
  /(?:^|[^a-z0-9_$])import\s*\(/i,
  /(?:^|[^a-z0-9_$])eval\s*\(/i,
  /(?:^|[^a-z0-9_$])(?:xmlhttprequest|websocket|eventsource|localstorage|sessionstorage|indexeddb)\b/i,
  /(?:^|[^a-z0-9_$])navigator\s*\.\s*sendbeacon\b/i,
  /(?:^|[^a-z0-9_$])document\s*\.\s*cookie\b/i,
  /(?:^|[^a-z0-9_$])window\s*\.\s*(?:parent|top)\b/i,
  /(?:^|[^a-z0-9_$])(?:parent|top)\s*(?:\.|\[)/i,
];
const JS_FUNCTION_CTOR_RE = /(?:^|[^a-zA-Z0-9_$])Function\s*\(/;

function hasForbiddenCSSURL(lower: string): boolean {
  let offset = 0;
  while (offset < lower.length) {
    const idx = lower.indexOf('url(', offset);
    if (idx < 0) return false;
    const after = idx + 4;
    const match = SAFE_CSS_URL_RE.exec(lower.slice(after));
    if (!match) return true;
    offset = after + match[0].length;
  }
  return false;
}

export function isSafeCanvasCSS(raw: string): boolean {
  const lower = raw.replace(CSS_COMMENT_RE, ' ').toLowerCase();
  if (lower.includes('@import') || lower.includes('expression(')) return false;
  if (hasForbiddenCSSURL(lower)) return false;
  if (lower.includes('http://') || lower.includes('https://') || PROTOCOL_RELATIVE_RE.test(lower)) return false;
  return true;
}

function stripJSComments(src: string): string {
  let out = '';
  let quote = '';
  for (let i = 0; i < src.length; i++) {
    const ch = src[i];
    if (quote) {
      out += ch;
      if (ch === '\\' && i + 1 < src.length) {
        out += src[++i];
      } else if (ch === quote) {
        quote = '';
      }
      continue;
    }
    if (ch === "'" || ch === '"' || ch === '`') {
      quote = ch;
      out += ch;
      continue;
    }
    if (ch === '/' && i + 1 < src.length) {
      if (src[i + 1] === '/') {
        for (i += 2; i < src.length && src[i] !== '\n'; i++) {
          // skip line comment
        }
        if (i < src.length) out += '\n';
        continue;
      }
      if (src[i + 1] === '*') {
        for (i += 2; i + 1 < src.length && !(src[i] === '*' && src[i + 1] === '/'); i++) {
          // skip block comment
        }
        i++;
        out += ' ';
        continue;
      }
    }
    out += ch;
  }
  return out;
}

export function isSafeCanvasScript(raw: string): boolean {
  const cleaned = stripJSComments(raw);
  if (JS_FUNCTION_CTOR_RE.test(cleaned)) return false;
  if (JS_FORBIDDEN_CI.some(re => re.test(cleaned))) return false;
  const lower = cleaned.toLowerCase().replace(SAFE_NAMESPACE_RE, '$1');
  if (lower.includes('http://') || lower.includes('https://') || PROTOCOL_RELATIVE_RE.test(lower)) return false;
  return true;
}

function decodeBasicEntities(value: string): string {
  return value
    .replace(/&amp;/gi, '&')
    .replace(/&quot;/gi, '"')
    .replace(/&#39;|&apos;/gi, "'")
    .replace(/&lt;/gi, '<')
    .replace(/&gt;/gi, '>')
    .replace(/&#(\d+);/g, (_, dec) => String.fromCodePoint(Number(dec)))
    .replace(/&#x([0-9a-f]+);/gi, (_, hex) => String.fromCodePoint(parseInt(hex, 16)));
}

function isSafeHTMLAttr(key: string, rawVal: string): boolean {
  const val = decodeBasicEntities(rawVal).trim();
  if (key === 'xmlns' || key.startsWith('xmlns:')) {
    return SAFE_NAMESPACES.has(val.toLowerCase());
  }
  if (URL_ATTRS.has(key)) {
    return val === '' || val.startsWith('#') || SAFE_DATA_IMAGE_RE.test(val);
  }
  if (key === 'style') {
    return isSafeCanvasCSS(val);
  }
  if (key.startsWith('on') && key.length > 2) {
    return isSafeCanvasScript(val);
  }
  return true;
}

/** Scans HTML tags, attributes, and inline `<style>` blocks without false-positiving text nodes. */
export function isSafeCanvasHTML(raw: string): boolean {
  const n = raw.length;
  let i = 0;
  while (i < n) {
    const lt = raw.indexOf('<', i);
    if (lt < 0) break;
    // Skip HTML comments
    if (raw.startsWith('<!--', lt)) {
      const end = raw.indexOf('-->', lt + 4);
      i = end < 0 ? n : end + 3;
      continue;
    }
    // Closing tags, declarations
    if (raw[lt + 1] === '/' || raw[lt + 1] === '!' || raw[lt + 1] === '?') {
      const gt = raw.indexOf('>', lt + 2);
      i = gt < 0 ? n : gt + 1;
      continue;
    }
    // Opening tag name
    let j = lt + 1;
    while (j < n && /[A-Za-z0-9:-]/.test(raw[j])) j++;
    const tag = raw.slice(lt + 1, j).toLowerCase();
    if (!tag) {
      i = lt + 1;
      continue;
    }
    if (FORBIDDEN_HTML_TAGS.has(tag)) return false;
    // Scan tag attributes until '>'
    let selfClosing = false;
    while (j < n) {
      while (j < n && /\s/.test(raw[j])) j++;
      if (j >= n) break;
      if (raw[j] === '>') {
        j++;
        break;
      }
      if (raw[j] === '/' && raw[j + 1] === '>') {
        selfClosing = true;
        j += 2;
        break;
      }
      const keyStart = j;
      while (j < n && !/[\s=/>]/.test(raw[j])) j++;
      const key = raw.slice(keyStart, j).toLowerCase();
      while (j < n && /\s/.test(raw[j])) j++;
      let val = '';
      if (raw[j] === '=') {
        j++;
        while (j < n && /\s/.test(raw[j])) j++;
        if (raw[j] === '"' || raw[j] === "'") {
          const quote = raw[j++];
          const valStart = j;
          while (j < n && raw[j] !== quote) j++;
          val = raw.slice(valStart, j);
          if (j < n) j++;
        } else {
          const valStart = j;
          while (j < n && !/[\s>]/.test(raw[j])) j++;
          val = raw.slice(valStart, j);
        }
      }
      if (key && !isSafeHTMLAttr(key, val)) return false;
    }
    if (tag === 'style' && !selfClosing) {
      const closeRe = /<\/style\s*>/i;
      const rest = raw.slice(j);
      const match = closeRe.exec(rest);
      const cssBody = match ? rest.slice(0, match.index) : rest;
      if (!isSafeCanvasCSS(cssBody)) return false;
      i = match ? j + match.index + match[0].length : n;
      continue;
    }
    i = j;
  }
  return true;
}
