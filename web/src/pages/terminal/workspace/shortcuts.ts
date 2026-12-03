/**
 * Workspace shortcuts: all Alt+Shift+<key> (Option+Shift on a Mac), which neither the browser nor
 * the usual shells claim. Matched on `event.code`, so a keyboard layout or Option's special
 * characters do not change them.
 */

export type Command =
  | 'newTab' | 'close' | 'nextTab' | 'prevTab' | 'splitRight' | 'splitDown' | 'focusNext'
  | 'maximize' | 'search' | 'files' | 'palette' | 'broadcast' | 'fontUp' | 'fontDown' | 'fontReset' | `tab${1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9}`;

/** In the order the help lists them; `label` is the key as printed. */
export const bindings: { command: Command; code: string; label: string }[] = [
  { command: 'newTab', code: 'KeyT', label: 'T' },
  { command: 'close', code: 'KeyW', label: 'W' },
  { command: 'nextTab', code: 'BracketRight', label: ']' },
  { command: 'prevTab', code: 'BracketLeft', label: '[' },
  { command: 'splitRight', code: 'Backslash', label: '\\' },
  { command: 'splitDown', code: 'Minus', label: '-' },
  { command: 'focusNext', code: 'KeyO', label: 'O' },
  { command: 'maximize', code: 'KeyZ', label: 'Z' },
  { command: 'search', code: 'KeyF', label: 'F' },
  { command: 'files', code: 'KeyE', label: 'E' },
  { command: 'palette', code: 'KeyP', label: 'P' },
  { command: 'broadcast', code: 'KeyB', label: 'B' },
  { command: 'fontUp', code: 'Period', label: '.' },
  { command: 'fontDown', code: 'Comma', label: ',' },
  { command: 'fontReset', code: 'Digit0', label: '0' },
];

const byCode = new Map<string, Command>(bindings.map(binding => [binding.code, binding.command]));
for (let index = 1; index <= 9; index++) byCode.set(`Digit${index}`, `tab${index}` as Command);

/** The command a key press means, or null. */
export function commandOf(event: KeyboardEvent): Command | null {
  if (!event.altKey || !event.shiftKey || event.ctrlKey || event.metaKey) return null;
  return byCode.get(event.code) ?? null;
}

export const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent);

/** "Alt+Shift+T" or "⌥⇧T". */
export function keyLabel(key: string): string {
  return isMac ? `⌥⇧${key}` : `Alt+Shift+${key}`;
}
