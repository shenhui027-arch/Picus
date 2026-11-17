/**
 * Remote paths are bytes, not text: a name on the device may be in GBK or any other encoding. In the
 * console a path stays a string, in which every byte that is not part of a UTF-8 character is the
 * code point 0xF700 + byte (U+F780 to U+F7FF, private use). A real character of that range is kept
 * as its three bytes the same way, so the mapping goes both ways for every path.
 */

const escapeBase = 0xf700;
const isEscape = (code: number) => code >= escapeBase + 0x80 && code <= escapeBase + 0xff;
const utf8 = new TextEncoder();

/** The console's string for a path of bytes. */
export function fromBytes(bytes: Uint8Array): string {
  let out = '';
  for (let i = 0; i < bytes.length;) {
    const [code, size] = decodeOne(bytes, i);
    if (code < 0 || isEscape(code)) {
      for (let k = 0; k < (code < 0 ? 1 : size); k++) out += String.fromCharCode(escapeBase + bytes[i + k]);
    } else {
      out += String.fromCodePoint(code);
    }
    i += code < 0 ? 1 : size;
  }
  return out;
}

/** The bytes of a console path string. */
export function toBytes(path: string): Uint8Array {
  const out: number[] = [];
  for (const char of path) {
    const code = char.codePointAt(0)!;
    if (isEscape(code)) out.push(code - escapeBase);
    else out.push(...utf8.encode(char));
  }
  return Uint8Array.from(out);
}

/** A path or name as the server sends it: the text, and its bytes (base64) when they are not UTF-8. */
export function fromWire(text: string, raw?: string | null): string {
  if (raw) return fromBytes(Uint8Array.from(atob(raw), c => c.charCodeAt(0)));
  for (const char of text) if (isEscape(char.codePointAt(0)!)) return fromBytes(utf8.encode(text));
  return text;
}

/** The path as a query parameter value: each byte percent-encoded as it is. */
export function toQuery(path: string): string {
  let out = '';
  for (const char of path) {
    const code = char.codePointAt(0)!;
    out += isEscape(code) ? `%${(code - escapeBase).toString(16).toUpperCase().padStart(2, '0')}` : encodeURIComponent(char);
  }
  return out;
}

const hasEscape = (path: string) => [...path].some(char => isEscape(char.codePointAt(0)!));
const asHex = (path: string) => [...path].map(char => { const code = char.codePointAt(0)!; return isEscape(code) ? `\\x${(code - escapeBase).toString(16).toUpperCase()}` : char; }).join('');

let gb: TextDecoder | null | undefined;

/**
 * A name for people. A name whose bytes are not UTF-8 is shown in GB18030 when it reads as such (the
 * usual case on older Chinese systems), else with each such byte as \xNN. Apply to one path element.
 */
export function displayName(name: string): string {
  if (!hasEscape(name)) return name;
  if (gb === undefined) { try { gb = new TextDecoder('gb18030', { fatal: true }); } catch { gb = null; } }
  if (gb) { try { return gb.decode(toBytes(name)); } catch { /* not GB18030 either */ } }
  return asHex(name);
}

/** A whole path for people, element by element. */
export function displayPath(path: string): string {
  return hasEscape(path) ? path.split('/').map(displayName).join('/') : path;
}

/** The path as typed in the path field: bytes that are not UTF-8 as \xNN and a backslash doubled, so parseTyped reads it back exactly. */
export function editablePath(path: string): string {
  return [...path].map(char => (char === '\\' ? '\\\\' : asHex(char))).join('');
}

/** Reads a typed path: \xNN (80 to FF, either case) is that byte, \\ a backslash; any other backslash stays as typed. */
export function parseTyped(text: string): string {
  return text.replace(/\\(\\|x[89a-f][0-9a-f])/gi, (_, what: string) => (what === '\\' ? '\\' : String.fromCharCode(escapeBase + parseInt(what.slice(1), 16))));
}

/** Decodes the UTF-8 character at i: its code point and length, or -1 when the bytes there are not one. */
function decodeOne(b: Uint8Array, i: number): [number, number] {
  const c = b[i];
  if (c < 0x80) return [c, 1];
  const cont = (k: number) => i + k < b.length && (b[i + k] & 0xc0) === 0x80;
  if (c >= 0xc2 && c <= 0xdf && cont(1)) return [((c & 0x1f) << 6) | (b[i + 1] & 0x3f), 2];
  if (c >= 0xe0 && c <= 0xef && cont(1) && cont(2)) {
    const code = ((c & 0x0f) << 12) | ((b[i + 1] & 0x3f) << 6) | (b[i + 2] & 0x3f);
    if (code >= 0x800 && (code < 0xd800 || code > 0xdfff)) return [code, 3];
  }
  if (c >= 0xf0 && c <= 0xf4 && cont(1) && cont(2) && cont(3)) {
    const code = ((c & 0x07) << 18) | ((b[i + 1] & 0x3f) << 12) | ((b[i + 2] & 0x3f) << 6) | (b[i + 3] & 0x3f);
    if (code >= 0x10000 && code <= 0x10ffff) return [code, 4];
  }
  return [-1, 1];
}
